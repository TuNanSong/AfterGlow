import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import vm from "node:vm";
import { fileURLToPath } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const htmlPath = path.join(__dirname, "assets", "afterglow-decrypt.html");
const vectorPath = path.resolve(__dirname, "..", "..", "..", "docs", "test-vectors", "crypto_v1_vectors.json");

const html = fs.readFileSync(htmlPath, "utf8");
const scriptMatch = html.match(/<script>([\s\S]*?)<\/script>/);
assert.ok(scriptMatch, "Could not extract inline <script> from afterglow-decrypt.html");

const sandbox = {
  globalThis: null,
  crypto: globalThis.crypto,
  TextEncoder,
  TextDecoder,
  Uint8Array,
  Int8Array,
  DataView,
  Number,
  Object,
  Array,
  String,
  Error,
  JSON,
  Math,
  Date,
  Set,
  Map,
  RegExp
};
sandbox.globalThis = sandbox;
vm.runInNewContext(scriptMatch[1], sandbox, { filename: "afterglow-decrypt.html" });

const core = sandbox.__afterglowDecryptCore;
assert.ok(core, "__afterglowDecryptCore was not exported");

const vec = JSON.parse(fs.readFileSync(vectorPath, "utf8"));

// 1. Paper keys (ClaimKey + RecoveryCode) & HKDF subkeys must match Go byte-for-byte
const decodedClaim = core.decodePaperKey("AGCK1", vec.claim_key_paper);
assert.equal(Buffer.from(decodedClaim).toString("hex"), vec.claim_key_hex, "claim key hex mismatch");
assert.equal(await core.computeClaimKeyID(decodedClaim), vec.claim_key_id, "claim_key_id mismatch");

const claimEncKey = await core.hkdfDeriveRawBits(decodedClaim, core.HKDF_CLAIM_SALT, core.HKDF_CLAIM_INFO);
assert.equal(Buffer.from(claimEncKey).toString("hex"), vec.claim_enc_key_hex, "claim_enc_key_hex mismatch");

const decodedRec = core.decodePaperKey("AGRC1", vec.recovery_code_paper);
assert.equal(Buffer.from(decodedRec).toString("hex"), vec.recovery_code_hex, "recovery_code_hex mismatch");
const recAuth = await core.hkdfDeriveRawBits(decodedRec, core.HKDF_REC_SALT, core.HKDF_REC_AUTH_INFO);
const recKEK = await core.hkdfDeriveRawBits(decodedRec, core.HKDF_REC_SALT, core.HKDF_REC_KEK_INFO);
assert.equal(Buffer.from(recAuth).toString("hex"), vec.recovery_auth_key_hex, "recovery_auth_key_hex mismatch");
assert.equal(Buffer.from(recKEK).toString("hex"), vec.recovery_kek_hex, "recovery_kek_hex mismatch");

// Owner public key short fingerprint must match Go
assert.equal(await core.computePublicKeyFingerprint(vec.owner_sign_pub_b64url), vec.owner_pub_fingerprint_hex, "owner pub fingerprint mismatch");

// Lowercase prefix normalization & non-ASCII Unicode folding rejection
assert.equal(Buffer.from(core.decodePaperKey("agck1", vec.claim_key_paper)).toString("hex"), vec.claim_key_hex);
assert.throws(() => core.decodePaperKey("AGCK1", "AGCK1-ﬁ" + vec.claim_key_paper.slice(7)), /非 ASCII/);

// Single-character typo must fail CRC-16
const chars = vec.claim_key_paper.split("");
chars[chars.length - 2] = chars[chars.length - 2] === "A" ? "B" : "A";
assert.throws(() => core.decodePaperKey("AGCK1", chars.join("")), /CRC-16|非法/);

// 2. Valid Go-generated signed bundle (containing U+2028, U+2029, non-BMP emoji, <>&") must verify and decrypt
const result = await core.verifyAndDecryptBundle(vec.owner_sign_pub_b64url, vec.claim_key_paper, vec.signed_bundle);
assert.equal(result.plaintext, vec.plaintext_utf8, "decrypted plaintext mismatch");
assert.equal(result.manifest.is_drill, true);
assert.ok(result.manifest.recipient_label.includes("\u2028"), "U+2028 roundtrip lost");

// 3. Tampered manifest must fail Ed25519 signature verification
await assert.rejects(
  () => core.verifyAndDecryptBundle(vec.owner_sign_pub_b64url, vec.claim_key_paper, vec.tampered_bundle),
  /Ed25519 来源签名验证失败/
);

// 4. Wrong expected Owner public key (compromised server forgery) must be blocked
await assert.rejects(
  () => core.verifyAndDecryptBundle(vec.wrong_owner_pub_b64url, vec.claim_key_paper, vec.signed_bundle),
  /公钥不匹配/
);

// 5. Signature MUST fail BEFORE payload decoding/hashing on bad signature + invalid payload
const badSigBadPayload = structuredClone(vec.signed_bundle);
badSigBadPayload.owner_signature_b64url = "A".repeat(86);
badSigBadPayload.manifest.payload.ciphertext_b64url = "!!!not-base64!!!";
await assert.rejects(
  () => core.verifyAndDecryptBundle(vec.owner_sign_pub_b64url, vec.claim_key_paper, badSigBadPayload),
  /Ed25519 来源签名验证失败/
);

// 6. Malformed structure, unknown fields, invalid calendar date, lone surrogate, and filename sanitization tests
await assert.rejects(
  () => core.verifyAndDecryptBundle("", vec.claim_key_paper, vec.signed_bundle),
  /先填写/
);

const missingPayload = structuredClone(vec.signed_bundle);
delete missingPayload.manifest.payload;
await assert.rejects(
  () => core.verifyAndDecryptBundle(vec.owner_sign_pub_b64url, vec.claim_key_paper, missingPayload),
  /缺少必需字段 manifest\.payload/
);

const extraField = structuredClone(vec.signed_bundle);
extraField.manifest._extra = 1;
await assert.rejects(
  () => core.verifyAndDecryptBundle(vec.owner_sign_pub_b64url, vec.claim_key_paper, extraField),
  /未知字段/
);

const badDate = structuredClone(vec.signed_bundle);
badDate.manifest.created_at = "2026-02-30T15:00:00Z";
await assert.rejects(
  () => core.verifyAndDecryptBundle(vec.owner_sign_pub_b64url, vec.claim_key_paper, badDate),
  /时间戳无效/
);
assert.equal(core.isValidRFC3339UTC("2026-99-99T99:99:99Z"), false);
assert.equal(core.isValidRFC3339UTC("2024-02-29T23:59:59Z"), true);
assert.equal(core.isValidRFC3339UTC("2025-02-29T00:00:00Z"), false);

assert.throws(() => core.canonicalJSON({ a: "\ud800" }), /孤立代理项/);
assert.throws(() => core.canonicalJSON({ "键": 1 }), /ASCII/);
assert.throws(() => core.canonicalJSON({ v: 1.5 }), /浮点数/);

// Strict JSON parser must reject duplicate keys, float literals (1.0), and lone surrogate escapes
assert.throws(() => core.parseJSONStrictNoDupKeys('{"a":1,"a":2}'), /重复 JSON 字段/);
assert.throws(() => core.parseJSONStrictNoDupKeys('{"manifest":{"item_version":1.0}}'), /浮点字面量/);
assert.throws(() => core.parseJSONStrictNoDupKeys('{"a":"\\ud800"}'), /孤立代理项/);
assert.deepEqual(core.parseJSONStrictNoDupKeys(JSON.stringify(vec.signed_bundle)), vec.signed_bundle);

assert.equal(core.sanitizeDownloadFilename("../../evil\n.exe"), "afterglow-evilexe.txt");
assert.equal(core.sanitizeDownloadFilename("../../../"), "afterglow-bundle.txt");
assert.equal(core.sanitizeDownloadFilename("00000000-0000-4000-8000-000000000101"), "afterglow-00000000-0000-4000-8000-000000000101.txt");

console.log("CROSS_LANGUAGE_INTEROP_OK: Go <-> Web Crypto (Node 22 / Browser) verified 100% (including U+2028/U+2029, recovery subkeys, signature-first order, and malformed bundle matrix).");
