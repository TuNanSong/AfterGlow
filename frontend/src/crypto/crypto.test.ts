import { describe, expect, it } from "vitest";
import vectors from "../../../docs/test-vectors/crypto_v1_vectors.json";
import {
  AES_GCM_NONCE_SIZE,
  BUNDLE_SIG_DOMAIN,
  CLAIM_KEY_PREFIX,
  DEFAULT_ARGON2ID_PARAMS,
  RECOVERY_CODE_PREFIX,
  bytesToHex,
  bundleSigningBytes,
  canonicalJSONBytes,
  canonicalJSONString,
  computeClaimKeyID,
  computePublicKeyFingerprint,
  concatBytes,
  crc16CcittFalse,
  createSignedBundle,
  decodeBase64URL,
  decodePaperKey,
  decryptOwnerItemPayload,
  decryptSignedBundle,
  deriveArgon2idKey,
  deriveClaimEncKey,
  deriveDualFactorRecoveryKEK,
  deriveRecoverySubkeys,
  encodeBase64URL,
  encodePaperKey,
  encryptItemPayload,
  equalBytes,
  generateOwnerSignKeyPair,
  hexToBytes,
  importOwnerSignPrivateKey,
  lenPrefix,
  openWrappedDEKOwner,
  ownerSignPublicKeyFromSeed,
  parseSignedBundleStrict,
  randomBytes,
  randomUUID,
  rfc3339UtcSeconds,
  signBundleManifest,
  unwrapKeyWithKEK,
  utf8,
  utf8Decode,
  validateAndVerifySignedBundle,
  wrapDEKForOwner,
  wrapDEKForRecipient,
  wrapKeyWithKEK,
  type BundleCreateParams,
  type SignedBundle,
} from "./index";

const ownerSeed = hexToBytes(vectors.owner_ed25519_seed_hex);
const ownerPublicKey = decodeBase64URL(vectors.owner_sign_pub_b64url);
const wrongOwnerPublicKey = decodeBase64URL(vectors.wrong_owner_pub_b64url);
const claimKey = hexToBytes(vectors.claim_key_hex);
const recoveryCode = hexToBytes(vectors.recovery_code_hex);
const goldenDEK = Uint8Array.from({ length: 32 }, (_, i) => 0x90 + i);
const payloadNonce = hexToBytes("0102030405060708090a0b0c");
const wrapNonce = hexToBytes("1112131415161718191a1b1c");
const goldenBundle = vectors.signed_bundle as unknown as SignedBundle;

function cloneBundle(bundle: SignedBundle = goldenBundle): SignedBundle {
  return structuredClone(bundle);
}

function goldenParams(): BundleCreateParams {
  const manifest = goldenBundle.manifest;
  return {
    bundleID: manifest.bundle_id,
    releaseID: manifest.release_id,
    isDrill: manifest.is_drill,
    itemID: manifest.item_id,
    itemVersion: manifest.item_version,
    createdAt: manifest.created_at,
    recipientID: manifest.recipient_id,
    recipientLabel: manifest.recipient_label,
    ownerSeed,
    claimKey,
    plaintext: vectors.plaintext_utf8,
    dek: goldenDEK,
    payloadNonce,
    wrapNonce,
  };
}

describe("deterministic byte encodings", () => {
  it("round-trips bytes, hex, UTF-8, and strict no-pad Base64URL", () => {
    const raw = concatBytes(utf8("afterglow-strict-b64url-test-"), new Uint8Array([0, 255]));
    expect(bytesToHex(hexToBytes("00aAFf"))).toBe("00aaff");
    expect(utf8Decode(utf8("愿你平安 🔐"))).toBe("愿你平安 🔐");
    const encoded = encodeBase64URL(raw);
    expect(encoded).not.toMatch(/[=+/]/);
    expect(decodeBase64URL(encoded)).toEqual(raw);
    expect(encodeBase64URL(decodeBase64URL(encoded))).toBe(encoded);
    expect(decodeBase64URL("")).toEqual(new Uint8Array());
    expect(utf8Decode(new Uint8Array([0xf0, 0x9f, 0x94, 0x90]))).toBe("🔐");
  });

  it.each([
    "Zg=",
    "Zg==",
    "abc+def",
    "abc/def",
    "abc def",
    "abc\ndef",
    "AB",
    "A",
    "***",
  ])("rejects invalid or non-canonical Base64URL %j", (encoded) => {
    expect(() => decodeBase64URL(encoded)).toThrow();
  });

  it("rejects malformed hex and UTF-8", () => {
    for (const invalid of ["0", "0x00", "00 ", "gg", "00\n"]) {
      expect(() => hexToBytes(invalid)).toThrow();
    }
    expect(() => utf8Decode(new Uint8Array([0xff]))).toThrow();
  });

  it("length-prefixes strings and bytes with unambiguous uint32-be lengths", () => {
    expect(bytesToHex(lenPrefix("ab", new Uint8Array([0x63])))).toBe("0000000261620000000163");
    expect(lenPrefix("ab", "c")).not.toEqual(lenPrefix("a", "bc"));
    expect(lenPrefix()).toEqual(new Uint8Array());
  });

  it("matches CRC-16/CCITT-FALSE's standard check value", () => {
    expect(crc16CcittFalse(utf8("123456789"))).toBe(0x29b1);
  });
});

describe("canonical JSON ag-v1 subset", () => {
  it("sorts ASCII keys recursively and preserves RFC 8785 string escaping", () => {
    const special = "A\u2028B\u2029C<>\"&\\/\t\n\x01🔐";
    const first = { b: 2, a: special, c: { z: true, m: [1, "x"] } };
    const second = { c: { m: [1, "x"], z: true }, a: special, b: 2 };
    const canonical = canonicalJSONString(first);
    expect(canonical).toBe(canonicalJSONString(second));
    expect(canonical).toContain("A\u2028B\u2029C<>\\\"&");
    expect(canonical).not.toContain("\\u2028");
    expect(canonical).not.toContain("\\u2029");
    expect(canonical).not.toContain("\\u003c");
    expect(canonical).toContain("\\t\\n\\u0001");
    expect(canonical).toContain("🔐");
    expect(utf8Decode(canonicalJSONBytes(first))).toBe(canonical);
  });

  it("rejects floats, non-safe integers, lone surrogates, non-ASCII keys, and non-JSON values", () => {
    for (const number of [1.25, Number.NaN, Number.POSITIVE_INFINITY, 2 ** 53, -(2 ** 53)]) {
      expect(() => canonicalJSONBytes({ value: number })).toThrow();
    }
    expect(() => canonicalJSONBytes({ value: "\ud800" })).toThrow();
    expect(() => canonicalJSONBytes({ value: "\udfff" })).toThrow();
    expect(() => canonicalJSONBytes({ "键": 1 })).toThrow();
    expect(() => canonicalJSONBytes({ value: undefined })).toThrow();
    expect(() => canonicalJSONBytes({ value: 1n })).toThrow();
    expect(() => canonicalJSONBytes(new Date())).toThrow();
    const sparse = new Array(1);
    expect(() => canonicalJSONBytes(sparse)).toThrow();
    const cyclic: Record<string, unknown> = {};
    cyclic.self = cyclic;
    expect(() => canonicalJSONBytes(cyclic)).toThrow();
  });
});

describe("Crockford Base32 paper keys", () => {
  it("exactly matches both repository paper-key vectors", () => {
    expect(encodePaperKey(CLAIM_KEY_PREFIX, claimKey)).toBe(vectors.claim_key_paper);
    expect(decodePaperKey(CLAIM_KEY_PREFIX, vectors.claim_key_paper)).toEqual(claimKey);
    expect(encodePaperKey(RECOVERY_CODE_PREFIX, recoveryCode)).toBe(vectors.recovery_code_paper);
    expect(decodePaperKey(RECOVERY_CODE_PREFIX, vectors.recovery_code_paper)).toEqual(recoveryCode);
  });

  it("accepts relaxed ASCII grouping/case and Crockford human aliases", () => {
    const relaxed = vectors.claim_key_paper.toLowerCase().replaceAll("-", " ").replace("agck1 ", "agck1-");
    expect(decodePaperKey(CLAIM_KEY_PREFIX, relaxed)).toEqual(claimKey);
    const aliasBody = `${CLAIM_KEY_PREFIX}-${vectors.claim_key_paper
      .slice(CLAIM_KEY_PREFIX.length + 1)
      .replaceAll("0", "O")
      .replaceAll("1", "I")
      .replaceAll("L", "I")}`;
    expect(decodePaperKey(CLAIM_KEY_PREFIX, aliasBody)).toEqual(claimKey);
    expect(decodePaperKey("agck1" as typeof CLAIM_KEY_PREFIX, vectors.claim_key_paper)).toEqual(claimKey);
  });

  it("rejects prefix confusion, Unicode folding, bad lengths, padding, and checksum typos", () => {
    expect(() => decodePaperKey(RECOVERY_CODE_PREFIX, vectors.claim_key_paper)).toThrow();
    expect(() => decodePaperKey(CLAIM_KEY_PREFIX, `AGCK1-ﬁ${vectors.claim_key_paper.slice(7)}`)).toThrow();
    expect(() => decodePaperKey(CLAIM_KEY_PREFIX, vectors.claim_key_paper.slice(0, -1))).toThrow();
    expect(() => decodePaperKey(CLAIM_KEY_PREFIX, `${vectors.claim_key_paper}A`)).toThrow();
    expect(() => decodePaperKey(CLAIM_KEY_PREFIX, `${vectors.claim_key_paper.slice(0, -1)}9`)).toThrow();
    const corruptAt = 10;
    const replacement = vectors.claim_key_paper[corruptAt] === "A" ? "B" : "A";
    const corrupted = `${vectors.claim_key_paper.slice(0, corruptAt)}${replacement}${vectors.claim_key_paper.slice(corruptAt + 1)}`;
    expect(() => decodePaperKey(CLAIM_KEY_PREFIX, corrupted)).toThrow();
    expect(() => encodePaperKey(CLAIM_KEY_PREFIX, new Uint8Array(31))).toThrow();
  });
});

describe("repository KDF and identity vectors", () => {
  it("derives claim encryption key, claim ID, recovery subkeys, and public fingerprint", async () => {
    expect(bytesToHex(await deriveClaimEncKey(claimKey))).toBe(vectors.claim_enc_key_hex);
    expect(await computeClaimKeyID(claimKey)).toBe(vectors.claim_key_id);
    const recovery = await deriveRecoverySubkeys(recoveryCode);
    expect(bytesToHex(recovery.recoveryAuthKey)).toBe(vectors.recovery_auth_key_hex);
    expect(bytesToHex(recovery.recoveryKEK)).toBe(vectors.recovery_kek_hex);
    expect(recovery.recoveryAuthKey).not.toEqual(recovery.recoveryKEK);
    // B1 split-factor KEK binds recoveryKEK mathematically to the separately stored Kill Switch code
    const splitA = await deriveDualFactorRecoveryKEK(recovery.recoveryKEK, "AGKS-correct-factor-two-123456");
    const splitB = await deriveDualFactorRecoveryKEK(recovery.recoveryKEK, "AGKS-wrong-factor-two-99999999");
    expect(splitA).not.toEqual(recovery.recoveryKEK);
    expect(splitA).not.toEqual(splitB);
    const wrapped = await wrapKeyWithKEK(splitA, claimKey, lenPrefix(utf8("afterglow-vault-kek-v1")));
    expect(await unwrapKeyWithKEK(splitA, wrapped, lenPrefix(utf8("afterglow-vault-kek-v1")))).toEqual(claimKey);
    await expect(unwrapKeyWithKEK(splitB, wrapped, lenPrefix(utf8("afterglow-vault-kek-v1")))).rejects.toThrow();
    await expect(deriveDualFactorRecoveryKEK(recovery.recoveryKEK, "short")).rejects.toThrow();
    expect(await ownerSignPublicKeyFromSeed(ownerSeed)).toEqual(ownerPublicKey);
    expect(encodeBase64URL(ownerPublicKey)).toBe(vectors.owner_sign_pub_b64url);
    expect(await computePublicKeyFingerprint(ownerPublicKey)).toBe(vectors.owner_pub_fingerprint_hex);
  });

  it("rejects invalid root key sizes", async () => {
    await expect(deriveClaimEncKey(new Uint8Array(31))).rejects.toThrow();
    await expect(deriveRecoverySubkeys(new Uint8Array(31))).rejects.toThrow();
    await expect(computeClaimKeyID(new Uint8Array(31))).rejects.toThrow();
    await expect(computePublicKeyFingerprint(new Uint8Array(31))).rejects.toThrow();
    await expect(ownerSignPublicKeyFromSeed(new Uint8Array(31))).rejects.toThrow();
  });

  it("matches an independently generated Argon2id m=65536,t=3,p=1 vector", async () => {
    const salt = Uint8Array.from({ length: 32 }, (_, i) => i);
    const derived = await deriveArgon2idKey("password", salt, DEFAULT_ARGON2ID_PARAMS);
    // Independently generated with Go x/crypto/argon2.IDKey using the same inputs.
    expect(bytesToHex(derived)).toBe("8af46d62904bdbb312b5afff66d4262db02e8a9863c34b940c8b0ad9b0031198");
  }, 30_000);

  it("enforces Argon2id salt, passphrase, and resource bounds", async () => {
    const salt = new Uint8Array(32);
    await expect(deriveArgon2idKey("", salt, DEFAULT_ARGON2ID_PARAMS)).rejects.toThrow();
    await expect(deriveArgon2idKey("password", new Uint8Array(31), DEFAULT_ARGON2ID_PARAMS)).rejects.toThrow();
    const invalid = [
      { memory_kib: 16384, time: 3, threads: 1 },
      { memory_kib: 500000, time: 3, threads: 1 },
      { memory_kib: 65536, time: 2, threads: 1 },
      { memory_kib: 65536, time: 99, threads: 1 },
      { memory_kib: 65536, time: 3, threads: 0 },
      { memory_kib: 65536, time: 3, threads: 16 },
    ];
    for (const params of invalid) {
      await expect(deriveArgon2idKey("password", salt, params)).rejects.toThrow();
    }
  });
});

describe("owner Ed25519 keys and golden signed bundle", () => {
  it("imports the PKCS8 seed, reproduces the golden signature, and verifies it", async () => {
    const privateKey = await importOwnerSignPrivateKey(ownerSeed);
    expect(privateKey.type).toBe("private");
    expect(await signBundleManifest(privateKey, goldenBundle.manifest)).toBe(goldenBundle.owner_signature_b64url);
    const signingBytes = bundleSigningBytes(goldenBundle.manifest);
    expect(utf8Decode(signingBytes.subarray(0, utf8(BUNDLE_SIG_DOMAIN).length))).toBe(BUNDLE_SIG_DOMAIN);
    await expect(validateAndVerifySignedBundle(ownerPublicKey, goldenBundle)).resolves.toBeUndefined();
  });

  it("generates useful raw seed/public bytes and native CryptoKeys", async () => {
    const pair = await generateOwnerSignKeyPair();
    expect(pair.seed).toHaveLength(32);
    expect(pair.publicKey).toHaveLength(32);
    expect(pair.publicKeyBytes).toBe(pair.publicKey);
    expect(pair.privateKey.type).toBe("private");
    expect(pair.privateCryptoKey).toBe(pair.privateKey);
    expect(pair.publicCryptoKey.type).toBe("public");
    expect(await ownerSignPublicKeyFromSeed(pair.seed)).toEqual(pair.publicKey);
  });

  it("deterministically recreates every golden bundle field with injected DEK/nonces", async () => {
    const created = await createSignedBundle(goldenParams());
    expect(created.signedBundle).toEqual(goldenBundle);
    expect(created.wrappedDEKOwner).toBeNull();
    const wrapped = await wrapDEKForRecipient(
      claimKey,
      goldenBundle.manifest.item_id,
      goldenBundle.manifest.item_version,
      goldenBundle.manifest.recipient_id,
      goldenDEK,
      wrapNonce,
    );
    expect(wrapped).toEqual(goldenBundle.manifest.wrapped_dek);
  });

  it("decrypts the committed golden bundle and verifies strict JSON parsing", async () => {
    const plaintext = await decryptSignedBundle(ownerPublicKey, claimKey, goldenBundle);
    expect(utf8Decode(plaintext)).toBe(vectors.plaintext_utf8);
    const raw = JSON.stringify(goldenBundle);
    expect(parseSignedBundleStrict(raw)).toEqual(goldenBundle);
    await expect(decryptSignedBundle(ownerPublicKey, claimKey, utf8(raw))).resolves.toEqual(plaintext);
  });

  it("rejects the committed tampered bundle and wrong-owner/wrong-claim paths", async () => {
    await expect(
      decryptSignedBundle(ownerPublicKey, claimKey, vectors.tampered_bundle as unknown as SignedBundle),
    ).rejects.toMatchObject({ code: "INVALID_SIGNATURE" });
    await expect(decryptSignedBundle(wrongOwnerPublicKey, claimKey, goldenBundle)).rejects.toMatchObject({
      code: "OWNER_PUBLIC_KEY_MISMATCH",
    });
    await expect(decryptSignedBundle(ownerPublicKey, recoveryCode, goldenBundle)).rejects.toMatchObject({
      code: "CLAIM_KEY_ID_MISMATCH",
    });
  });

  it("verifies signatures before decoding an invalid large payload field", async () => {
    const invalid = cloneBundle();
    invalid.owner_signature_b64url = encodeBase64URL(new Uint8Array(64).fill(0xaa));
    invalid.manifest.payload.ciphertext_b64url = "!!!not-base64!!!";
    await expect(validateAndVerifySignedBundle(ownerPublicKey, invalid)).rejects.toMatchObject({
      code: "INVALID_SIGNATURE",
    });
  });

  it("supports cross-implementation re-signing with another owner key", async () => {
    const wrongSeed = new Uint8Array(32).fill(0x22);
    expect(encodeBase64URL(await ownerSignPublicKeyFromSeed(wrongSeed))).toBe(vectors.wrong_owner_pub_b64url);
    const reSigned = cloneBundle();
    reSigned.manifest.owner_sign_pub_b64url = vectors.wrong_owner_pub_b64url;
    reSigned.owner_signature_b64url = await signBundleManifest(wrongSeed, reSigned.manifest);
    await expect(validateAndVerifySignedBundle(wrongOwnerPublicKey, reSigned)).resolves.toBeUndefined();
    await expect(decryptSignedBundle(wrongOwnerPublicKey, claimKey, reSigned)).resolves.toEqual(
      utf8(vectors.plaintext_utf8),
    );
    await expect(validateAndVerifySignedBundle(ownerPublicKey, reSigned)).rejects.toMatchObject({
      code: "OWNER_PUBLIC_KEY_MISMATCH",
    });
  });

  it("detects authenticated payload hash and AAD changes even after re-signing", async () => {
    const hashTamper = cloneBundle();
    const ciphertext = decodeBase64URL(hashTamper.manifest.payload.ciphertext_b64url);
    ciphertext[0] ^= 1;
    hashTamper.manifest.payload.ciphertext_b64url = encodeBase64URL(ciphertext);
    hashTamper.owner_signature_b64url = await signBundleManifest(ownerSeed, hashTamper.manifest);
    await expect(validateAndVerifySignedBundle(ownerPublicKey, hashTamper)).rejects.toMatchObject({
      code: "PAYLOAD_HASH_MISMATCH",
    });

    const aadTamper = cloneBundle();
    const aad = decodeBase64URL(aadTamper.manifest.payload.aad_b64url);
    aad[aad.length - 1] ^= 1;
    aadTamper.manifest.payload.aad_b64url = encodeBase64URL(aad);
    aadTamper.owner_signature_b64url = await signBundleManifest(ownerSeed, aadTamper.manifest);
    await expect(validateAndVerifySignedBundle(ownerPublicKey, aadTamper)).rejects.toMatchObject({
      code: "PAYLOAD_AAD_MISMATCH",
    });
  });
});

describe("owner-item and KEK wrapping", () => {
  it("round-trips owner DEK and payload, with AAD and key isolation", async () => {
    const ownerKEK = Uint8Array.from({ length: 32 }, (_, i) => 0xa0 + (i % 32));
    const ownerWrapNonce = hexToBytes("2122232425262728292a2b2c");
    const created = await createSignedBundle({
      ...goldenParams(),
      includeOwnerWrap: true,
      ownerVaultKEK: ownerKEK,
      ownerWrapNonce,
    });
    expect(created.signedBundle).toEqual(goldenBundle);
    expect(created.wrappedDEKOwner).not.toBeNull();
    const ownerWrap = created.wrappedDEKOwner!;
    await expect(
      openWrappedDEKOwner(ownerKEK, goldenBundle.manifest.item_id, 1, ownerWrap),
    ).resolves.toEqual(goldenDEK);
    await expect(
      decryptOwnerItemPayload(
        ownerKEK,
        goldenBundle.manifest.item_id,
        1,
        ownerWrap,
        goldenBundle.manifest.payload,
      ),
    ).resolves.toEqual(utf8(vectors.plaintext_utf8));
    await expect(openWrappedDEKOwner(ownerKEK, goldenBundle.manifest.item_id, 2, ownerWrap)).rejects.toThrow();
    await expect(
      openWrappedDEKOwner(new Uint8Array(32).fill(7), goldenBundle.manifest.item_id, 1, ownerWrap),
    ).rejects.toThrow();
  });

  it("uses explicit AAD for generic KEK wrapping and strict envelope lengths", async () => {
    const kek = new Uint8Array(32).fill(0x31);
    const secret = new Uint8Array(32).fill(0x42);
    const aad = lenPrefix("afterglow-vault-kek-v1");
    const nonce = new Uint8Array(AES_GCM_NONCE_SIZE).fill(0x19);
    const envelope = await wrapKeyWithKEK(kek, secret, aad, nonce);
    await expect(unwrapKeyWithKEK(kek, envelope, aad)).resolves.toEqual(secret);
    await expect(unwrapKeyWithKEK(kek, envelope, lenPrefix("other"))).rejects.toThrow();
    await expect(
      unwrapKeyWithKEK(kek, { ...envelope, nonce_b64url: "AA" }, aad),
    ).rejects.toThrow();
    await expect(wrapKeyWithKEK(kek, new Uint8Array(31), aad)).rejects.toThrow();
  });

  it("encrypts item payloads deterministically and exposes interoperable owner wrapping", async () => {
    const payload = await encryptItemPayload(
      goldenDEK,
      goldenBundle.manifest.item_id,
      1,
      vectors.plaintext_utf8,
      goldenBundle.manifest.schema_version,
      payloadNonce,
    );
    expect(payload).toEqual(goldenBundle.manifest.payload);
    const ownerWrap = await wrapDEKForOwner(
      new Uint8Array(32).fill(0x53),
      goldenBundle.manifest.item_id,
      1,
      goldenDEK,
      new Uint8Array(12).fill(0x24),
    );
    expect(decodeBase64URL(ownerWrap.ciphertext_b64url)).toHaveLength(48);
  });
});

describe("strict signed-bundle JSON", () => {
  const raw = JSON.stringify(goldenBundle);

  it("rejects unknown fields, duplicate keys, trailing tokens, floats, and lone surrogates", () => {
    const extra = raw.replace('"is_drill":true', '"is_drill":true,"_extra":1');
    expect(() => parseSignedBundleStrict(extra)).toThrow();
    const duplicate = raw.replace('"is_drill":true', '"is_drill":true,"is_drill":false');
    expect(() => parseSignedBundleStrict(duplicate)).toThrow();
    expect(() => parseSignedBundleStrict(`${raw} null`)).toThrow();
    const float = raw.replace('"item_version":1', '"item_version":1.0');
    expect(() => parseSignedBundleStrict(float)).toThrow();
    expect(() => parseSignedBundleStrict('{"manifest":{"recipient_label":"\\ud800"}}')).toThrow();
    expect(() => parseSignedBundleStrict(new Uint8Array([0xff]))).toThrow();
    expect(() => parseSignedBundleStrict("{}")).toThrow();
  });

  it("rejects non-canonical Base64URL inside an otherwise validly signed shape", async () => {
    const invalid = cloneBundle();
    invalid.manifest.wrapped_dek.nonce_b64url += "=";
    // Re-signing gets past signature verification so the strict field decoder is exercised.
    invalid.owner_signature_b64url = await signBundleManifest(ownerSeed, invalid.manifest);
    await expect(validateAndVerifySignedBundle(ownerPublicKey, invalid)).rejects.toThrow();
  });
});

describe("random and time helpers", () => {
  it("uses CSPRNG lengths and RFC 4122/RFC 3339 formats", () => {
    expect(randomBytes(32)).toHaveLength(32);
    expect(randomBytes(32)).not.toEqual(randomBytes(32));
    expect(() => randomBytes(0)).toThrow();
    expect(randomUUID()).toMatch(/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/);
    expect(rfc3339UtcSeconds("2026-12-22T15:00:00.987Z")).toBe("2026-12-22T15:00:00Z");
    expect(rfc3339UtcSeconds(new Date("2026-12-22T15:00:00Z"))).toBe("2026-12-22T15:00:00Z");
    expect(() => rfc3339UtcSeconds("not-a-date")).toThrow();
  });

  it("provides a real constant-time byte equality result", () => {
    expect(equalBytes(new Uint8Array([1, 2]), new Uint8Array([1, 2]))).toBe(true);
    expect(equalBytes(new Uint8Array([1, 2]), new Uint8Array([1, 3]))).toBe(false);
    expect(equalBytes(new Uint8Array([1]), new Uint8Array([1, 0]))).toBe(false);
  });
});
