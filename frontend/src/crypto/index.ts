import { argon2id } from "hash-wasm";

/** A byte array containing key material or encoded data. */
export type Bytes = Uint8Array;
export type JSONValue =
  | null
  | boolean
  | number
  | string
  | JSONValue[]
  | { [key: string]: JSONValue };

export const KEY_SIZE = 32;
export const ARGON2ID_SALT_SIZE = 32;
export const AES_GCM_NONCE_SIZE = 12;
export const AES_GCM_TAG_SIZE = 16;
export const BUNDLE_SCHEMA_VERSION = "afterglow.bundle.v1";
export const CRYPTO_SUITE_V1 = "ag-v1";
export const WRAP_MODE_CLAIM_KEY_V1 = "claim_key_v1";
export const BUNDLE_SIG_DOMAIN = "afterglow-bundle-sig-v1";
export const CLAIM_KEY_PREFIX = "AGCK1";
export const RECOVERY_CODE_PREFIX = "AGRC1";
export const RECOVERY_PREFIX = RECOVERY_CODE_PREFIX;
export type PaperKeyPrefix = typeof CLAIM_KEY_PREFIX | typeof RECOVERY_CODE_PREFIX;
export const MAX_PAYLOAD_CIPHERTEXT_SIZE = 32 * 1024 * 1024;
export const MAX_BUNDLE_JSON_BYTES = 36 * 1024 * 1024;
export const MAX_RECIPIENT_LABEL_BYTES = 256;

const ED25519_PKCS8_PREFIX = hexToBytes("302e020100300506032b657004220420");
const CROCKFORD_ALPHABET = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";
const BASE64URL_ALPHABET =
  "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_";
const MAX_CANONICAL_DEPTH = 16;
const MAX_CANONICAL_KEYS = 64;
const SAFE_ID = /^[A-Za-z0-9_-]{1,64}$/;
const CLAIM_KEY_ID = /^[0-9a-f]{16}$/;
const RFC3339_UTC_SECONDS = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$/;
const textEncoder = new TextEncoder();
const fatalTextDecoder = new TextDecoder("utf-8", { fatal: true });

export class CryptoError extends Error {
  readonly code: string;

  constructor(code: string, message: string, options?: ErrorOptions) {
    super(message, options);
    this.name = "CryptoError";
    this.code = code;
  }
}

function error(code: string, message: string): never {
  throw new CryptoError(code, message);
}

function requireLength(value: Bytes, length: number, name: string): void {
  if (!(value instanceof Uint8Array) || value.byteLength !== length) {
    error(
      "INVALID_LENGTH",
      `${name} must be a ${length}-byte Uint8Array (got ${value?.byteLength ?? "invalid"})`,
    );
  }
}

function arrayBuffer(value: Bytes): ArrayBuffer {
  const copy = new Uint8Array(value.byteLength);
  copy.set(value);
  return copy.buffer;
}

function webCrypto(): Crypto {
  if (!globalThis.crypto?.subtle) {
    error("CRYPTO_UNAVAILABLE", "Web Crypto is unavailable in this environment");
  }
  return globalThis.crypto;
}

/** Encode a string as UTF-8. */
export function utf8(value: string): Uint8Array {
  return textEncoder.encode(value);
}

export const utf8Bytes = utf8;
export const encodeUTF8 = utf8;

/** Decode UTF-8, rejecting malformed byte sequences. */
export function utf8Decode(value: Bytes): string {
  try {
    return fatalTextDecoder.decode(arrayBuffer(value));
  } catch (cause) {
    throw new CryptoError("INVALID_UTF8", "Invalid UTF-8 bytes", { cause });
  }
}

export const decodeUTF8 = utf8Decode;

/** Lowercase, unspaced hexadecimal encoding. */
export function bytesToHex(value: Bytes): string {
  let out = "";
  for (const byte of value) out += byte.toString(16).padStart(2, "0");
  return out;
}

/** Strict hexadecimal decoding; accepts either letter case, but no prefix or whitespace. */
export function hexToBytes(value: string): Uint8Array {
  if (
    typeof value !== "string" ||
    value.length % 2 !== 0 ||
    !/^[0-9a-fA-F]*$/.test(value)
  ) {
    error("INVALID_HEX", "Hex input must have an even length and contain only hex digits");
  }
  const out = new Uint8Array(value.length / 2);
  for (let i = 0; i < out.length; i++) {
    out[i] = Number.parseInt(value.slice(i * 2, i * 2 + 2), 16);
  }
  return out;
}

export function concatBytes(...parts: Bytes[]): Uint8Array {
  const length = parts.reduce((sum, part) => {
    if (!(part instanceof Uint8Array)) error("INVALID_BYTES", "Expected a Uint8Array");
    return sum + part.byteLength;
  }, 0);
  if (!Number.isSafeInteger(length)) error("TOO_LARGE", "Combined byte length is too large");
  const out = new Uint8Array(length);
  let offset = 0;
  for (const part of parts) {
    out.set(part, offset);
    offset += part.byteLength;
  }
  return out;
}

/** Constant-time comparison for equally sized public identifiers, tags, or hashes. */
export function equalBytes(a: Bytes, b: Bytes): boolean {
  if (a.byteLength !== b.byteLength) return false;
  let difference = 0;
  for (let i = 0; i < a.byteLength; i++) difference |= a[i] ^ b[i];
  return difference === 0;
}

/** Strict no-pad RFC 4648 section 5 Base64URL encoding. */
export function encodeBase64URL(value: Bytes): string {
  if (!(value instanceof Uint8Array)) error("INVALID_BYTES", "Expected a Uint8Array");
  let out = "";
  let accumulator = 0;
  let bits = 0;
  for (const byte of value) {
    accumulator = (accumulator << 8) | byte;
    bits += 8;
    while (bits >= 6) {
      bits -= 6;
      out += BASE64URL_ALPHABET[(accumulator >>> bits) & 0x3f];
    }
    accumulator &= (1 << bits) - 1;
  }
  if (bits > 0) out += BASE64URL_ALPHABET[(accumulator << (6 - bits)) & 0x3f];
  return out;
}

/**
 * Strict no-pad Base64URL decoding. Standard Base64 characters, whitespace,
 * padding, impossible lengths, and non-zero unused trailing bits are rejected.
 */
export function decodeBase64URL(value: string): Uint8Array {
  if (typeof value !== "string" || !/^[A-Za-z0-9_-]*$/.test(value)) {
    error("INVALID_BASE64URL", "Invalid unpadded Base64URL characters");
  }
  const remainder = value.length % 4;
  if (remainder === 1) error("INVALID_BASE64URL", "Invalid Base64URL length");
  if (value.length > 0) {
    const last = BASE64URL_ALPHABET.indexOf(value[value.length - 1]);
    if ((remainder === 2 && (last & 0x0f) !== 0) || (remainder === 3 && (last & 0x03) !== 0)) {
      error("INVALID_BASE64URL", "Non-canonical Base64URL trailing bits");
    }
  }
  const out = new Uint8Array(Math.floor((value.length * 6) / 8));
  let accumulator = 0;
  let bits = 0;
  let offset = 0;
  for (const char of value) {
    accumulator = (accumulator << 6) | BASE64URL_ALPHABET.indexOf(char);
    bits += 6;
    if (bits >= 8) {
      bits -= 8;
      out[offset++] = (accumulator >>> bits) & 0xff;
    }
    accumulator &= (1 << bits) - 1;
  }
  return out;
}

export const base64URLEncode = encodeBase64URL;
export const base64URLDecode = decodeBase64URL;

/** Concatenate uint32-big-endian length-prefixed UTF-8 or binary fields. */
export function lenPrefix(...fields: (string | Bytes)[]): Uint8Array {
  const parts = fields.map((field) => (typeof field === "string" ? utf8(field) : field));
  let total = 0;
  for (const part of parts) {
    if (!(part instanceof Uint8Array)) error("INVALID_BYTES", "Length-prefixed fields must be strings or bytes");
    if (part.byteLength > 0xffffffff) error("FIELD_TOO_LARGE", "Field exceeds uint32 length");
    total += 4 + part.byteLength;
  }
  if (!Number.isSafeInteger(total)) error("TOO_LARGE", "Length-prefixed value is too large");
  const out = new Uint8Array(total);
  let offset = 0;
  for (const part of parts) {
    const length = part.byteLength;
    out[offset] = length >>> 24;
    out[offset + 1] = (length >>> 16) & 0xff;
    out[offset + 2] = (length >>> 8) & 0xff;
    out[offset + 3] = length & 0xff;
    offset += 4;
    out.set(part, offset);
    offset += length;
  }
  return out;
}

function assertValidString(value: string): void {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code >= 0xd800 && code <= 0xdbff) {
      if (i + 1 >= value.length) error("INVALID_UNICODE", "String contains a lone high surrogate");
      const low = value.charCodeAt(++i);
      if (low < 0xdc00 || low > 0xdfff) error("INVALID_UNICODE", "String contains a lone high surrogate");
    } else if (code >= 0xdc00 && code <= 0xdfff) {
      error("INVALID_UNICODE", "String contains a lone low surrogate");
    }
  }
}

function canonicalString(value: string): string {
  assertValidString(value);
  // ECMAScript JSON.stringify has the RFC 8785 escaping required here. In
  // particular it leaves U+2028/U+2029, non-BMP characters, <, >, and & intact.
  return JSON.stringify(value);
}

function canonicalize(value: unknown, depth: number, ancestors: Set<object>): string {
  if (depth > MAX_CANONICAL_DEPTH) error("CANONICAL_LIMIT", "Canonical JSON nesting exceeds 16 levels");
  if (value === null) return "null";
  switch (typeof value) {
    case "boolean":
      return value ? "true" : "false";
    case "string":
      return canonicalString(value);
    case "number":
      if (!Number.isFinite(value) || !Number.isInteger(value)) {
        error("UNSUPPORTED_NUMBER", "Canonical JSON forbids floating-point and non-finite numbers");
      }
      if (!Number.isSafeInteger(value)) {
        error("UNSUPPORTED_NUMBER", "Canonical JSON integer exceeds the safe JSON range");
      }
      return Object.is(value, -0) ? "0" : String(value);
    case "object": {
      if (ancestors.has(value)) error("CYCLE", "Canonical JSON cannot contain cycles");
      ancestors.add(value);
      try {
        if (Array.isArray(value)) {
          const elements: string[] = [];
          for (let i = 0; i < value.length; i++) {
            if (!Object.hasOwn(value, i)) error("UNSUPPORTED_JSON", "Sparse arrays are not canonical JSON values");
            elements.push(canonicalize(value[i], depth + 1, ancestors));
          }
          return `[${elements.join(",")}]`;
        }
        const prototype = Object.getPrototypeOf(value);
        if (prototype !== Object.prototype && prototype !== null) {
          error("UNSUPPORTED_JSON", "Only plain JSON objects are supported");
        }
        const record = value as Record<string, unknown>;
        const keys = Object.keys(record);
        if (keys.length > MAX_CANONICAL_KEYS) error("CANONICAL_LIMIT", "Canonical JSON object exceeds 64 keys");
        for (const key of keys) {
          assertValidString(key);
          for (let i = 0; i < key.length; i++) {
            const code = key.charCodeAt(i);
            if (code < 0x20 || code > 0x7e) {
              error("NON_ASCII_KEY", "Canonical JSON object keys must be printable ASCII");
            }
          }
        }
        keys.sort();
        return `{${keys.map((key) => `${canonicalString(key)}:${canonicalize(record[key], depth + 1, ancestors)}`).join(",")}}`;
      } finally {
        ancestors.delete(value);
      }
    }
    default:
      return error("UNSUPPORTED_JSON", `Unsupported canonical JSON type: ${typeof value}`);
  }
}

/** RFC 8785/JCS-compatible deterministic JSON for the ag-v1 integer-only subset. */
export function canonicalJSONBytes(value: JSONValue | unknown): Uint8Array {
  return utf8(canonicalize(value, 0, new Set<object>()));
}

export function canonicalJSONString(value: JSONValue | unknown): string {
  return canonicalize(value, 0, new Set<object>());
}

/** CRC-16/CCITT-FALSE: poly 0x1021, init 0xffff, no reflection/final XOR. */
export function crc16CcittFalse(value: Bytes): number {
  let crc = 0xffff;
  for (const byte of value) {
    crc ^= byte << 8;
    for (let bit = 0; bit < 8; bit++) {
      crc = (crc & 0x8000) !== 0 ? ((crc << 1) ^ 0x1021) & 0xffff : (crc << 1) & 0xffff;
    }
  }
  return crc;
}

function normalizePaperPrefix(prefix: string): string {
  if (typeof prefix !== "string" || prefix.length < 1 || prefix.length > 16 || !/^[A-Za-z0-9]+$/.test(prefix)) {
    error("INVALID_PAPER_KEY", "Paper-key prefix must be 1-16 ASCII alphanumeric characters");
  }
  return prefix.toUpperCase();
}

function crockfordValue(char: string): number {
  const upper = char.toUpperCase();
  if (upper === "I" || upper === "L") return 1;
  if (upper === "O") return 0;
  return CROCKFORD_ALPHABET.indexOf(upper);
}

/** Encode a 32-byte key as a checksummed, grouped Crockford Base32 paper key. */
export function encodePaperKey(prefix: PaperKeyPrefix, key: Bytes): string {
  requireLength(key, KEY_SIZE, "Paper key");
  const normalized = normalizePaperPrefix(prefix);
  const crcInput = concatBytes(utf8(`${normalized}:`), key);
  const crc = crc16CcittFalse(crcInput);
  const payload = concatBytes(key, new Uint8Array([crc >>> 8, crc & 0xff]));
  let raw = "";
  let accumulator = 0;
  let bits = 0;
  for (const byte of payload) {
    accumulator = (accumulator << 8) | byte;
    bits += 8;
    while (bits >= 5) {
      bits -= 5;
      raw += CROCKFORD_ALPHABET[(accumulator >>> bits) & 0x1f];
    }
    accumulator &= (1 << bits) - 1;
  }
  if (bits > 0) raw += CROCKFORD_ALPHABET[(accumulator << (5 - bits)) & 0x1f];
  const groups = raw.match(/.{1,5}/g) ?? [];
  return `${normalized}-${groups.join("-")}`;
}

/** Decode a paper key, normalizing human aliases but enforcing length, padding, prefix, and CRC. */
export function decodePaperKey(expectedPrefix: PaperKeyPrefix, formatted: string): Uint8Array {
  const normalized = normalizePaperPrefix(expectedPrefix);
  if (typeof formatted !== "string") error("INVALID_PAPER_KEY", "Paper key must be a string");
  const cleaned = formatted.trim();
  for (let i = 0; i < cleaned.length; i++) {
    if (cleaned.charCodeAt(i) >= 0x80) error("INVALID_PAPER_KEY", "Paper key must contain ASCII only");
  }
  const upper = cleaned.toUpperCase();
  const head = `${normalized}-`;
  if (!upper.startsWith(head)) error("INVALID_PAPER_KEY", `Expected paper-key prefix ${normalized}`);
  const symbols: number[] = [];
  for (const char of upper.slice(head.length)) {
    if (char === "-" || char === " " || char === "\t" || char === "\n" || char === "\r") continue;
    const value = crockfordValue(char);
    if (value < 0) error("INVALID_PAPER_KEY", `Invalid Crockford Base32 character ${JSON.stringify(char)}`);
    symbols.push(value);
  }
  if (symbols.length !== 55) error("INVALID_PAPER_KEY", `Expected 55 Base32 symbols, got ${symbols.length}`);
  if ((symbols[54] & 0x07) !== 0) error("INVALID_PAPER_KEY", "Non-zero Base32 padding bits");
  const decoded = new Uint8Array(34);
  let accumulator = 0;
  let bits = 0;
  let offset = 0;
  for (const symbol of symbols) {
    accumulator = (accumulator << 5) | symbol;
    bits += 5;
    if (bits >= 8) {
      bits -= 8;
      decoded[offset++] = (accumulator >>> bits) & 0xff;
    }
    accumulator &= (1 << bits) - 1;
  }
  const key = decoded.slice(0, 32);
  const expectedCRC = crc16CcittFalse(concatBytes(utf8(`${normalized}:`), key));
  const actualCRC = (decoded[32] << 8) | decoded[33];
  if (actualCRC !== expectedCRC) {
    key.fill(0);
    error("INVALID_CHECKSUM", "Paper-key CRC-16 checksum mismatch");
  }
  decoded.fill(0);
  return key;
}

export const encodeClaimPaperKey = (key: Bytes): string => encodePaperKey(CLAIM_KEY_PREFIX, key);
export const decodeClaimPaperKey = (formatted: string): Uint8Array => decodePaperKey(CLAIM_KEY_PREFIX, formatted);
export const encodeRecoveryPaperKey = (key: Bytes): string => encodePaperKey(RECOVERY_CODE_PREFIX, key);
export const decodeRecoveryPaperKey = (formatted: string): Uint8Array => decodePaperKey(RECOVERY_CODE_PREFIX, formatted);
export const encodeClaimKey = encodeClaimPaperKey;
export const decodeClaimKey = decodeClaimPaperKey;
export const encodeRecoveryCode = encodeRecoveryPaperKey;
export const decodeRecoveryCode = decodeRecoveryPaperKey;

/** CSPRNG bytes; calls getRandomValues in spec-compliant chunks. */
export function randomBytes(length: number): Uint8Array {
  if (!Number.isSafeInteger(length) || length <= 0) error("INVALID_LENGTH", "Random byte length must be a positive safe integer");
  const out = new Uint8Array(length);
  for (let offset = 0; offset < length; offset += 65536) {
    webCrypto().getRandomValues(out.subarray(offset, Math.min(offset + 65536, length)));
  }
  return out;
}

/** RFC 4122 UUIDv4, using the native implementation when available. */
export function randomUUID(): string {
  if (typeof globalThis.crypto?.randomUUID === "function") return globalThis.crypto.randomUUID();
  const bytes = randomBytes(16);
  bytes[6] = (bytes[6] & 0x0f) | 0x40;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;
  const hex = bytesToHex(bytes);
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}

/** Format a valid date as UTC RFC 3339 with seconds (fractions are truncated). */
export function rfc3339UtcSeconds(value: Date | string | number = new Date()): string {
  const date = value instanceof Date ? value : new Date(value);
  if (Number.isNaN(date.getTime())) error("INVALID_TIMESTAMP", "Invalid timestamp");
  const iso = date.toISOString();
  if (!/^\d{4}-/.test(iso)) error("INVALID_TIMESTAMP", "Timestamp year is outside the RFC 3339 range");
  return iso.replace(/\.\d{3}Z$/, "Z");
}

export interface Argon2idParams {
  memory_kib: number;
  time: number;
  threads: number;
}

export const DEFAULT_ARGON2ID_PARAMS: Readonly<Argon2idParams> = Object.freeze({
  memory_kib: 65536,
  time: 3,
  threads: 1,
});

export function defaultArgon2idParams(): Argon2idParams {
  return { ...DEFAULT_ARGON2ID_PARAMS };
}

function validateArgon2idParams(params: Argon2idParams): void {
  if (
    !params ||
    !Number.isInteger(params.memory_kib) ||
    !Number.isInteger(params.time) ||
    !Number.isInteger(params.threads) ||
    params.memory_kib < 65536 ||
    params.memory_kib > 262144 ||
    params.time < 3 ||
    params.time > 10 ||
    params.threads < 1 ||
    params.threads > 4
  ) {
    error("INVALID_KDF_PARAMS", "Argon2id parameters are outside the ag-v1 security/resource bounds");
  }
}

/** Derive a 32-byte key with Argon2id (hash-wasm), enforcing the ag-v1 bounds. */
export async function deriveArgon2idKey(
  passphrase: string | Bytes,
  salt: Bytes,
  params: Argon2idParams = DEFAULT_ARGON2ID_PARAMS,
): Promise<Uint8Array> {
  const password = typeof passphrase === "string" ? utf8(passphrase) : passphrase;
  if (password.byteLength === 0) error("EMPTY_PASSPHRASE", "Passphrase must not be empty");
  requireLength(salt, ARGON2ID_SALT_SIZE, "Argon2id salt");
  validateArgon2idParams(params);
  const derived = (await argon2id({
    password,
    salt,
    parallelism: params.threads,
    iterations: params.time,
    memorySize: params.memory_kib,
    hashLength: KEY_SIZE,
    outputType: "binary",
  })) as Uint8Array;
  requireLength(derived, KEY_SIZE, "Argon2id output");
  return new Uint8Array(derived);
}

async function hkdf32Bytes(ikm: Bytes, salt: Bytes, info: string): Promise<Uint8Array> {
  const subtle = webCrypto().subtle;
  const key = await subtle.importKey("raw", arrayBuffer(ikm), "HKDF", false, ["deriveBits"]);
  const bits = await subtle.deriveBits(
    { name: "HKDF", hash: "SHA-256", salt: arrayBuffer(salt), info: arrayBuffer(utf8(info)) },
    key,
    256,
  );
  return new Uint8Array(bits);
}

async function hkdf32(ikm: Bytes, salt: string, info: string): Promise<Uint8Array> {
  return hkdf32Bytes(ikm, utf8(salt), info);
}

/** Derive the 32-byte AES-256-GCM wrapping key from a 32-byte WebAuthn PRF output and 32-byte credential salt. */
export async function derivePasskeyKEK(prfOutput: Bytes, prfSalt: Bytes): Promise<Uint8Array> {
  requireLength(prfOutput, KEY_SIZE, "WebAuthn PRF output");
  requireLength(prfSalt, ARGON2ID_SALT_SIZE, "WebAuthn PRF salt");
  return hkdf32Bytes(prfOutput, prfSalt, "afterglow-passkey-kek-v1");
}

/** Deterministic AEAD AAD for wrapping Owner_Vault_KEK under a Passkey PRF KEK. */
export function buildPasskeyVaultKEKAAD(credentialID: string): Uint8Array {
  if (typeof credentialID !== "string" || credentialID.length === 0) {
    error("INVALID_CREDENTIAL_ID", "Credential ID must not be empty");
  }
  return lenPrefix("afterglow-passkey-vault-kek-v1", credentialID);
}

export interface RecoverySubkeys {
  /** Sent to the server for recovery authentication. */
  recoveryAuthKey: Uint8Array;
  /** Local-only key encryption key; never send this value. */
  recoveryKEK: Uint8Array;
}

export async function deriveRecoverySubkeys(recoveryCode: Bytes): Promise<RecoverySubkeys> {
  requireLength(recoveryCode, KEY_SIZE, "Recovery code");
  const [recoveryAuthKey, recoveryKEK] = await Promise.all([
    hkdf32(recoveryCode, "afterglow-rec-v1", "recovery-auth-v1"),
    hkdf32(recoveryCode, "afterglow-rec-v1", "recovery-kek-v1"),
  ]);
  return { recoveryAuthKey, recoveryKEK };
}

/**
 * B1 Split-Factor Cryptography: cryptographically binds the local recovery KEK to the
 * separately stored Kill Switch code via HKDF-SHA256, so stealing BOTH the server DB AND
 * the offline Recovery Card PDF still mathematically cannot unwrap Owner_Vault_KEK.
 */
export async function deriveDualFactorRecoveryKEK(
  recoveryKEK: Bytes,
  killSwitchCode: string,
): Promise<Uint8Array> {
  requireLength(recoveryKEK, KEY_SIZE, "Recovery KEK");
  const normalized = killSwitchCode.trim();
  if (normalized.length < 16) {
    error("WEAK_KILL_SWITCH", "Kill switch code must be at least 16 characters");
  }
  const ksDigest = await sha256(concatBytes(utf8("afterglow-ks-salt-v1"), utf8(normalized)));
  return hkdf32Bytes(recoveryKEK, ksDigest, "afterglow-b1-split-recovery-kek-v1");
}

export async function deriveClaimEncKey(claimKey: Bytes): Promise<Uint8Array> {
  requireLength(claimKey, KEY_SIZE, "Claim key");
  return hkdf32(claimKey, "afterglow-claim-v1", "dek-wrap-v1");
}

async function sha256(value: Bytes): Promise<Uint8Array> {
  return new Uint8Array(await webCrypto().subtle.digest("SHA-256", arrayBuffer(value)));
}

export async function computeClaimKeyID(claimKey: Bytes): Promise<string> {
  requireLength(claimKey, KEY_SIZE, "Claim key");
  const digest = await sha256(concatBytes(utf8("afterglow-claim-id-v1"), claimKey));
  return bytesToHex(digest.subarray(0, 8));
}

export async function computePublicKeyFingerprint(publicKey: Bytes): Promise<string> {
  requireLength(publicKey, KEY_SIZE, "Ed25519 public key");
  const digest = await sha256(publicKey);
  return bytesToHex(digest.subarray(0, 8));
}

export interface OwnerSignKeyPair {
  /** Raw 32-byte Ed25519 seed; encrypt this for WrappedSignPriv_Owner. */
  seed: Uint8Array;
  /** Raw 32-byte Ed25519 public key. */
  publicKey: Uint8Array;
  /** Alias useful at API encoding call sites. */
  publicKeyBytes: Uint8Array;
  privateKey: CryptoKey;
  privateCryptoKey: CryptoKey;
  publicCryptoKey: CryptoKey;
}

/** Import a raw 32-byte Ed25519 seed using the RFC 8410 PKCS8 prefix. */
export async function importOwnerSignPrivateKey(seed: Bytes, extractable = true): Promise<CryptoKey> {
  requireLength(seed, KEY_SIZE, "Ed25519 seed");
  return webCrypto().subtle.importKey(
    "pkcs8",
    arrayBuffer(concatBytes(ED25519_PKCS8_PREFIX, seed)),
    { name: "Ed25519" },
    extractable,
    ["sign"],
  );
}

export async function importOwnerSignPublicKey(publicKey: Bytes): Promise<CryptoKey> {
  requireLength(publicKey, KEY_SIZE, "Ed25519 public key");
  return webCrypto().subtle.importKey("raw", arrayBuffer(publicKey), { name: "Ed25519" }, false, ["verify"]);
}

async function publicKeyFromPrivate(privateKey: CryptoKey): Promise<Uint8Array> {
  let jwk: JsonWebKey;
  try {
    jwk = await webCrypto().subtle.exportKey("jwk", privateKey);
  } catch (cause) {
    throw new CryptoError(
      "PUBLIC_KEY_REQUIRED",
      "An extractable private key or explicit ownerSignPublicKey is required",
      { cause },
    );
  }
  if (jwk.kty !== "OKP" || jwk.crv !== "Ed25519" || typeof jwk.x !== "string") {
    error("INVALID_KEY", "CryptoKey is not an Ed25519 private key");
  }
  const publicKey = decodeBase64URL(jwk.x);
  requireLength(publicKey, KEY_SIZE, "Ed25519 public key");
  return publicKey;
}

export async function ownerSignPublicKeyFromSeed(seed: Bytes): Promise<Uint8Array> {
  const privateKey = await importOwnerSignPrivateKey(seed, true);
  return publicKeyFromPrivate(privateKey);
}

export async function generateOwnerSignKeyPair(): Promise<OwnerSignKeyPair> {
  const seed = randomBytes(KEY_SIZE);
  const privateKey = await importOwnerSignPrivateKey(seed, true);
  const publicKey = await publicKeyFromPrivate(privateKey);
  const publicCryptoKey = await importOwnerSignPublicKey(publicKey);
  return {
    seed,
    publicKey,
    publicKeyBytes: publicKey,
    privateKey,
    privateCryptoKey: privateKey,
    publicCryptoKey,
  };
}

export interface KeyWrapEnvelope {
  nonce_b64url: string;
  ciphertext_b64url: string;
}

export interface AESGCMSealed {
  nonce: Uint8Array;
  /** Ciphertext followed by the 16-byte GCM authentication tag. */
  ciphertext: Uint8Array;
}

export async function sealAES256GCM(
  key: Bytes,
  plaintext: Bytes,
  aad: Bytes = new Uint8Array(),
  nonce: Bytes = randomBytes(AES_GCM_NONCE_SIZE),
): Promise<AESGCMSealed> {
  requireLength(key, KEY_SIZE, "AES-256-GCM key");
  requireLength(nonce, AES_GCM_NONCE_SIZE, "AES-GCM nonce");
  const cryptoKey = await webCrypto().subtle.importKey("raw", arrayBuffer(key), "AES-GCM", false, ["encrypt"]);
  const ciphertext = await webCrypto().subtle.encrypt(
    {
      name: "AES-GCM",
      iv: arrayBuffer(nonce),
      additionalData: arrayBuffer(aad),
      tagLength: 128,
    },
    cryptoKey,
    arrayBuffer(plaintext),
  );
  return { nonce: new Uint8Array(nonce), ciphertext: new Uint8Array(ciphertext) };
}

export async function openAES256GCM(
  key: Bytes,
  nonce: Bytes,
  ciphertext: Bytes,
  aad: Bytes = new Uint8Array(),
): Promise<Uint8Array> {
  requireLength(key, KEY_SIZE, "AES-256-GCM key");
  requireLength(nonce, AES_GCM_NONCE_SIZE, "AES-GCM nonce");
  if (ciphertext.byteLength < AES_GCM_TAG_SIZE) error("CIPHERTEXT_TOO_SHORT", "Ciphertext is shorter than the GCM tag");
  const cryptoKey = await webCrypto().subtle.importKey("raw", arrayBuffer(key), "AES-GCM", false, ["decrypt"]);
  try {
    const plaintext = await webCrypto().subtle.decrypt(
      {
        name: "AES-GCM",
        iv: arrayBuffer(nonce),
        additionalData: arrayBuffer(aad),
        tagLength: 128,
      },
      cryptoKey,
      arrayBuffer(ciphertext),
    );
    return new Uint8Array(plaintext);
  } catch (cause) {
    throw new CryptoError("DECRYPTION_FAILED", "AES-GCM authentication or decryption failed", { cause });
  }
}

/** Wrap a 32-byte secret key with AES-256-GCM and explicit domain-separated AAD. */
export async function wrapKeyWithKEK(
  kek: Bytes,
  plaintext: Bytes,
  aad: Bytes,
  nonce?: Bytes,
): Promise<KeyWrapEnvelope> {
  requireLength(kek, KEY_SIZE, "KEK");
  requireLength(plaintext, KEY_SIZE, "Secret key");
  const sealed = await sealAES256GCM(kek, plaintext, aad, nonce);
  return {
    nonce_b64url: encodeBase64URL(sealed.nonce),
    ciphertext_b64url: encodeBase64URL(sealed.ciphertext),
  };
}

export async function unwrapKeyWithKEK(
  kek: Bytes,
  envelope: KeyWrapEnvelope,
  aad: Bytes,
): Promise<Uint8Array> {
  requireLength(kek, KEY_SIZE, "KEK");
  if (!envelope || typeof envelope !== "object") error("INVALID_ENVELOPE", "Invalid key-wrap envelope");
  const nonce = decodeBase64URL(envelope.nonce_b64url);
  const ciphertext = decodeBase64URL(envelope.ciphertext_b64url);
  requireLength(nonce, AES_GCM_NONCE_SIZE, "AES-GCM nonce");
  requireLength(ciphertext, KEY_SIZE + AES_GCM_TAG_SIZE, "Wrapped key ciphertext");
  const plaintext = await openAES256GCM(kek, nonce, ciphertext, aad);
  requireLength(plaintext, KEY_SIZE, "Unwrapped key");
  return plaintext;
}

export interface WrappedDEK {
  mode: "claim_key_v1";
  claim_key_id: string;
  nonce_b64url: string;
  ciphertext_b64url: string;
}

export interface EncryptedPayload {
  nonce_b64url: string;
  ciphertext_b64url: string;
  aad_b64url: string;
  ciphertext_sha256_b64url: string;
}

export interface BundleManifest {
  schema_version: "afterglow.bundle.v1";
  crypto_suite: "ag-v1";
  bundle_id: string;
  release_id: string;
  is_drill: boolean;
  item_id: string;
  item_version: number;
  created_at: string;
  owner_sign_pub_b64url: string;
  recipient_id: string;
  recipient_label: string;
  wrapped_dek: WrappedDEK;
  payload: EncryptedPayload;
}

export interface SignedBundle {
  manifest: BundleManifest;
  owner_signature_b64url: string;
}

export function buildPayloadAAD(schemaVersion: string, itemID: string, itemVersion: number): Uint8Array {
  return lenPrefix(schemaVersion, itemID, String(itemVersion), "payload");
}

export function buildRecipientWrapAAD(
  itemID: string,
  itemVersion: number,
  recipientID: string,
  claimKeyID: string,
): Uint8Array {
  return lenPrefix(itemID, String(itemVersion), recipientID, claimKeyID);
}

export function buildOwnerWrapAAD(itemID: string, itemVersion: number): Uint8Array {
  return lenPrefix(itemID, String(itemVersion), "owner");
}

/** Encrypt one item payload with an existing DEK (useful for multi-recipient records). */
export async function encryptItemPayload(
  dek: Bytes,
  itemID: string,
  itemVersion: number,
  plaintext: Bytes | string,
  schemaVersion: string = BUNDLE_SCHEMA_VERSION,
  nonce?: Bytes,
): Promise<EncryptedPayload> {
  requireLength(dek, KEY_SIZE, "DEK");
  const plaintextBytes = typeof plaintext === "string" ? utf8(plaintext) : plaintext;
  if (plaintextBytes.byteLength > MAX_PAYLOAD_CIPHERTEXT_SIZE - AES_GCM_TAG_SIZE) {
    error("BUNDLE_TOO_LARGE", "Plaintext exceeds the 32 MiB ciphertext limit");
  }
  const aad = buildPayloadAAD(schemaVersion, itemID, itemVersion);
  const sealed = await sealAES256GCM(dek, plaintextBytes, aad, nonce);
  const hash = await sha256(sealed.ciphertext);
  return {
    nonce_b64url: encodeBase64URL(sealed.nonce),
    ciphertext_b64url: encodeBase64URL(sealed.ciphertext),
    aad_b64url: encodeBase64URL(aad),
    ciphertext_sha256_b64url: encodeBase64URL(hash),
  };
}

export async function wrapDEKForOwner(
  ownerVaultKEK: Bytes,
  itemID: string,
  itemVersion: number,
  dek: Bytes,
  nonce?: Bytes,
): Promise<KeyWrapEnvelope> {
  return wrapKeyWithKEK(ownerVaultKEK, dek, buildOwnerWrapAAD(itemID, itemVersion), nonce);
}

export async function openWrappedDEKOwner(
  ownerVaultKEK: Bytes,
  itemID: string,
  itemVersion: number,
  envelope: KeyWrapEnvelope,
): Promise<Uint8Array> {
  return unwrapKeyWithKEK(ownerVaultKEK, envelope, buildOwnerWrapAAD(itemID, itemVersion));
}

/** Wrap an existing DEK for one recipient, producing the manifest wrapped_dek object. */
export async function wrapDEKForRecipient(
  claimKey: Bytes,
  itemID: string,
  itemVersion: number,
  recipientID: string,
  dek: Bytes,
  nonce?: Bytes,
): Promise<WrappedDEK> {
  requireLength(dek, KEY_SIZE, "DEK");
  const claimKeyID = await computeClaimKeyID(claimKey);
  const claimEncKey = await deriveClaimEncKey(claimKey);
  try {
    const envelope = await wrapKeyWithKEK(
      claimEncKey,
      dek,
      buildRecipientWrapAAD(itemID, itemVersion, recipientID, claimKeyID),
      nonce,
    );
    return { mode: WRAP_MODE_CLAIM_KEY_V1, claim_key_id: claimKeyID, ...envelope };
  } finally {
    claimEncKey.fill(0);
  }
}

export function bundleSigningBytes(manifest: BundleManifest): Uint8Array {
  return concatBytes(utf8(BUNDLE_SIG_DOMAIN), canonicalJSONBytes(manifest));
}

export async function signBundleManifest(
  ownerSignPrivateKey: CryptoKey | Bytes,
  manifest: BundleManifest,
): Promise<string> {
  const privateKey =
    ownerSignPrivateKey instanceof Uint8Array
      ? await importOwnerSignPrivateKey(ownerSignPrivateKey, false)
      : ownerSignPrivateKey;
  const signature = await webCrypto().subtle.sign(
    "Ed25519",
    privateKey,
    arrayBuffer(bundleSigningBytes(manifest)),
  );
  return encodeBase64URL(new Uint8Array(signature));
}

export interface BundleCreateParams {
  bundleID: string;
  releaseID: string;
  isDrill: boolean;
  itemID: string;
  itemVersion: number;
  createdAt: Date | string | number;
  recipientID: string;
  recipientLabel: string;
  /** Raw owner seed is the convenient UI/API path; a CryptoKey or seed is also accepted here. */
  ownerSeed?: Bytes;
  ownerSignPrivateKey?: CryptoKey | Bytes;
  /** Required only when the private CryptoKey is non-extractable. */
  ownerSignPublicKey?: Bytes;
  claimKey: Bytes;
  plaintext: Bytes | string;
  includeOwnerWrap?: boolean;
  ownerVaultKEK?: Bytes;
  /** Deterministic test/replay inputs. Omit in normal operation. */
  dek?: Bytes;
  payloadNonce?: Bytes;
  wrapNonce?: Bytes;
  ownerWrapNonce?: Bytes;
}

export interface CreatedItemGrant {
  signedBundle: SignedBundle;
  wrappedDEKOwner: KeyWrapEnvelope | null;
}

function validateItemFields(id: string, version: number): void {
  if (!SAFE_ID.test(id) || !Number.isSafeInteger(version) || version <= 0) {
    error("INVALID_BUNDLE_FIELD", "Invalid item ID or item version");
  }
}

function validateCreateMetadata(params: BundleCreateParams): void {
  if (
    !SAFE_ID.test(params.bundleID) ||
    !SAFE_ID.test(params.releaseID) ||
    !SAFE_ID.test(params.recipientID) ||
    typeof params.isDrill !== "boolean" ||
    typeof params.recipientLabel !== "string" ||
    utf8(params.recipientLabel).byteLength > MAX_RECIPIENT_LABEL_BYTES
  ) {
    error("INVALID_BUNDLE_FIELD", "Invalid bundle metadata");
  }
  assertValidString(params.recipientLabel);
  validateItemFields(params.itemID, params.itemVersion);
}

export async function createSignedBundle(params: BundleCreateParams): Promise<CreatedItemGrant> {
  validateCreateMetadata(params);
  const createdAt = rfc3339UtcSeconds(params.createdAt);
  assertRFC3339UtcSeconds(createdAt);
  const dek = params.dek ?? randomBytes(KEY_SIZE);
  requireLength(dek, KEY_SIZE, "DEK");
  requireLength(params.claimKey, KEY_SIZE, "Claim key");
  if (params.includeOwnerWrap) requireLength(params.ownerVaultKEK as Bytes, KEY_SIZE, "Owner vault KEK");
  const seed = params.ownerSeed ??
    (params.ownerSignPrivateKey instanceof Uint8Array ? params.ownerSignPrivateKey : undefined);
  const privateKey = seed
    ? await importOwnerSignPrivateKey(seed, true)
    : params.ownerSignPrivateKey instanceof Uint8Array
      ? await importOwnerSignPrivateKey(params.ownerSignPrivateKey, true)
      : params.ownerSignPrivateKey;
  if (!privateKey) error("INVALID_KEY", "ownerSeed or ownerSignPrivateKey is required");
  const publicKey = params.ownerSignPublicKey ?? (await publicKeyFromPrivate(privateKey));
  requireLength(publicKey, KEY_SIZE, "Owner Ed25519 public key");

  try {
    const payload = await encryptItemPayload(
      dek,
      params.itemID,
      params.itemVersion,
      params.plaintext,
      BUNDLE_SCHEMA_VERSION,
      params.payloadNonce,
    );
    const wrappedDEK = await wrapDEKForRecipient(
      params.claimKey,
      params.itemID,
      params.itemVersion,
      params.recipientID,
      dek,
      params.wrapNonce,
    );
    const wrappedDEKOwner = params.includeOwnerWrap
      ? await wrapDEKForOwner(
          params.ownerVaultKEK as Bytes,
          params.itemID,
          params.itemVersion,
          dek,
          params.ownerWrapNonce,
        )
      : null;
    const manifest: BundleManifest = {
      schema_version: BUNDLE_SCHEMA_VERSION,
      crypto_suite: CRYPTO_SUITE_V1,
      bundle_id: params.bundleID,
      release_id: params.releaseID,
      is_drill: params.isDrill,
      item_id: params.itemID,
      item_version: params.itemVersion,
      created_at: createdAt,
      owner_sign_pub_b64url: encodeBase64URL(publicKey),
      recipient_id: params.recipientID,
      recipient_label: params.recipientLabel,
      wrapped_dek: wrappedDEK,
      payload,
    };
    const ownerSignature = await signBundleManifest(privateKey, manifest);
    const signedBundle = { manifest, owner_signature_b64url: ownerSignature };
    // Fail immediately if callers accidentally mix a public key and private key.
    await validateAndVerifySignedBundle(publicKey, signedBundle);
    return { signedBundle, wrappedDEKOwner };
  } finally {
    // Only wipe an internally generated DEK; caller-owned injected keys remain caller-owned.
    if (!params.dek) dek.fill(0);
  }
}

class StrictJSONParser {
  private offset = 0;

  constructor(private readonly source: string) {}

  parse(): unknown {
    this.whitespace();
    if (this.offset === this.source.length) error("INVALID_JSON", "Empty JSON document");
    const result = this.value(0);
    this.whitespace();
    if (this.offset !== this.source.length) error("INVALID_JSON", "Trailing tokens after JSON document");
    return result;
  }

  private whitespace(): void {
    while (this.offset < this.source.length && /[ \t\n\r]/.test(this.source[this.offset])) this.offset++;
  }

  private value(depth: number): unknown {
    if (depth > MAX_CANONICAL_DEPTH) error("CANONICAL_LIMIT", "JSON nesting exceeds 16 levels");
    this.whitespace();
    const char = this.source[this.offset];
    if (char === '"') return this.string();
    if (char === "{") return this.object(depth);
    if (char === "[") return this.array(depth);
    if (char === "t" && this.source.slice(this.offset, this.offset + 4) === "true") {
      this.offset += 4;
      return true;
    }
    if (char === "f" && this.source.slice(this.offset, this.offset + 5) === "false") {
      this.offset += 5;
      return false;
    }
    if (char === "n" && this.source.slice(this.offset, this.offset + 4) === "null") {
      this.offset += 4;
      return null;
    }
    return this.number();
  }

  private string(): string {
    const start = this.offset++;
    while (this.offset < this.source.length) {
      const code = this.source.charCodeAt(this.offset);
      if (code < 0x20) error("INVALID_JSON", "Unescaped control character in JSON string");
      if (code === 0x22) {
        this.offset++;
        const raw = this.source.slice(start, this.offset);
        const parsed = JSON.parse(raw) as string;
        assertValidString(parsed);
        return parsed;
      }
      if (code === 0x5c) {
        const escaped = this.source[this.offset + 1];
        if (escaped === "u") {
          if (!/^[0-9a-fA-F]{4}$/.test(this.source.slice(this.offset + 2, this.offset + 6))) {
            error("INVALID_JSON", "Invalid Unicode escape");
          }
          this.offset += 6;
        } else {
          if (!'"\\/bfnrt'.includes(escaped ?? "")) error("INVALID_JSON", "Invalid JSON string escape");
          this.offset += 2;
        }
      } else {
        this.offset++;
      }
    }
    return error("INVALID_JSON", "Unterminated JSON string");
  }

  private object(depth: number): Record<string, unknown> {
    this.offset++;
    this.whitespace();
    const result: Record<string, unknown> = {};
    const seen = new Set<string>();
    if (this.source[this.offset] === "}") {
      this.offset++;
      return result;
    }
    while (this.offset < this.source.length) {
      if (this.source[this.offset] !== '"') error("INVALID_JSON", "JSON object key must be a string");
      const key = this.string();
      if (seen.has(key)) error("DUPLICATE_KEY", `Duplicate JSON object key ${JSON.stringify(key)}`);
      seen.add(key);
      if (seen.size > MAX_CANONICAL_KEYS) error("CANONICAL_LIMIT", "JSON object exceeds 64 keys");
      this.whitespace();
      if (this.source[this.offset++] !== ":") error("INVALID_JSON", "Expected colon after object key");
      const value = this.value(depth + 1);
      Object.defineProperty(result, key, { value, enumerable: true, configurable: true, writable: true });
      this.whitespace();
      const delimiter = this.source[this.offset++];
      if (delimiter === "}") return result;
      if (delimiter !== ",") error("INVALID_JSON", "Expected comma or closing brace");
      this.whitespace();
    }
    return error("INVALID_JSON", "Unterminated JSON object");
  }

  private array(depth: number): unknown[] {
    this.offset++;
    this.whitespace();
    const result: unknown[] = [];
    if (this.source[this.offset] === "]") {
      this.offset++;
      return result;
    }
    while (this.offset < this.source.length) {
      result.push(this.value(depth + 1));
      this.whitespace();
      const delimiter = this.source[this.offset++];
      if (delimiter === "]") return result;
      if (delimiter !== ",") error("INVALID_JSON", "Expected comma or closing bracket");
    }
    return error("INVALID_JSON", "Unterminated JSON array");
  }

  private number(): number {
    const match = /^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?/.exec(this.source.slice(this.offset));
    if (!match) error("INVALID_JSON", "Expected a JSON value");
    if (/[.eE]/.test(match[0])) error("UNSUPPORTED_NUMBER", "Floating-point numbers are forbidden");
    const value = Number(match[0]);
    if (!Number.isSafeInteger(value)) error("UNSUPPORTED_NUMBER", "JSON integer exceeds the safe range");
    this.offset += match[0].length;
    return value;
  }
}

function assertExactObject(
  value: unknown,
  keys: readonly string[],
  name: string,
): asserts value is Record<string, unknown> {
  if (value === null || typeof value !== "object" || Array.isArray(value)) {
    error("INVALID_BUNDLE_FIELD", `${name} must be an object`);
  }
  const actual = Object.keys(value).sort();
  const expected = [...keys].sort();
  if (actual.length !== expected.length || actual.some((key, i) => key !== expected[i])) {
    error("UNKNOWN_BUNDLE_FIELD", `${name} has missing, unknown, or unexpected fields`);
  }
}

function assertBundleShape(bundle: unknown): asserts bundle is SignedBundle {
  assertExactObject(bundle, ["manifest", "owner_signature_b64url"], "bundle");
  const root = bundle as Record<string, unknown>;
  if (typeof root.owner_signature_b64url !== "string") error("INVALID_BUNDLE_FIELD", "Invalid owner signature");
  assertExactObject(
    root.manifest,
    [
      "schema_version",
      "crypto_suite",
      "bundle_id",
      "release_id",
      "is_drill",
      "item_id",
      "item_version",
      "created_at",
      "owner_sign_pub_b64url",
      "recipient_id",
      "recipient_label",
      "wrapped_dek",
      "payload",
    ],
    "manifest",
  );
  const manifest = root.manifest as Record<string, unknown>;
  for (const key of [
    "schema_version",
    "crypto_suite",
    "bundle_id",
    "release_id",
    "item_id",
    "created_at",
    "owner_sign_pub_b64url",
    "recipient_id",
    "recipient_label",
  ]) {
    if (typeof manifest[key] !== "string") error("INVALID_BUNDLE_FIELD", `manifest.${key} must be a string`);
  }
  if (typeof manifest.is_drill !== "boolean" || typeof manifest.item_version !== "number") {
    error("INVALID_BUNDLE_FIELD", "Invalid manifest field types");
  }
  assertExactObject(
    manifest.wrapped_dek,
    ["mode", "claim_key_id", "nonce_b64url", "ciphertext_b64url"],
    "wrapped_dek",
  );
  assertExactObject(
    manifest.payload,
    ["nonce_b64url", "ciphertext_b64url", "aad_b64url", "ciphertext_sha256_b64url"],
    "payload",
  );
  for (const nested of [manifest.wrapped_dek, manifest.payload] as Record<string, unknown>[]) {
    for (const value of Object.values(nested)) {
      if (typeof value !== "string") error("INVALID_BUNDLE_FIELD", "Encrypted envelope fields must be strings");
    }
  }
}

/** Parse strict ag-v1 JSON: UTF-8, no duplicates/unknown fields/floats/lone surrogates/trailing data. */
export function parseSignedBundleStrict(raw: string | Bytes): SignedBundle {
  const source =
    typeof raw === "string"
      ? raw
      : (() => {
          if (raw.byteLength > MAX_BUNDLE_JSON_BYTES) error("BUNDLE_TOO_LARGE", "Bundle JSON exceeds 36 MiB");
          return utf8Decode(raw);
        })();
  if (utf8(source).byteLength > MAX_BUNDLE_JSON_BYTES) error("BUNDLE_TOO_LARGE", "Bundle JSON exceeds 36 MiB");
  const parsed = new StrictJSONParser(source).parse();
  assertBundleShape(parsed);
  return parsed;
}

function assertRFC3339UtcSeconds(value: string): void {
  if (!RFC3339_UTC_SECONDS.test(value)) error("INVALID_TIMESTAMP", "created_at must be RFC 3339 UTC seconds");
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime()) || parsed.toISOString().replace(/\.\d{3}Z$/, "Z") !== value) {
    error("INVALID_TIMESTAMP", "created_at is not a real calendar timestamp");
  }
}

function validateManifestMetadata(manifest: BundleManifest): void {
  if (manifest.schema_version !== BUNDLE_SCHEMA_VERSION) error("UNSUPPORTED_SCHEMA", "Unsupported bundle schema");
  if (manifest.crypto_suite !== CRYPTO_SUITE_V1) error("UNSUPPORTED_SUITE", "Unsupported crypto suite");
  if (
    !SAFE_ID.test(manifest.bundle_id) ||
    !SAFE_ID.test(manifest.release_id) ||
    !SAFE_ID.test(manifest.item_id) ||
    !SAFE_ID.test(manifest.recipient_id) ||
    !Number.isSafeInteger(manifest.item_version) ||
    manifest.item_version <= 0
  ) {
    error("INVALID_BUNDLE_FIELD", "Invalid bundle IDs or item version");
  }
  if (utf8(manifest.recipient_label).byteLength > MAX_RECIPIENT_LABEL_BYTES) {
    error("INVALID_BUNDLE_FIELD", "Recipient label exceeds 256 UTF-8 bytes");
  }
  assertValidString(manifest.recipient_label);
  assertRFC3339UtcSeconds(manifest.created_at);
  if (manifest.wrapped_dek.mode !== WRAP_MODE_CLAIM_KEY_V1) error("UNSUPPORTED_WRAP_MODE", "Unsupported DEK wrap mode");
  if (!CLAIM_KEY_ID.test(manifest.wrapped_dek.claim_key_id)) error("INVALID_BUNDLE_FIELD", "Invalid claim_key_id");
  const maxB64Length = Math.floor((MAX_PAYLOAD_CIPHERTEXT_SIZE + 2) / 3) * 4;
  if (manifest.payload.ciphertext_b64url.length > maxB64Length) error("BUNDLE_TOO_LARGE", "Payload ciphertext is too large");
}

/** Verify expected owner, signature, all encodings, AAD binding, and ciphertext hash. */
export async function validateAndVerifySignedBundle(
  expectedOwnerPublicKey: Bytes,
  bundle: SignedBundle | string | Bytes,
): Promise<void> {
  requireLength(expectedOwnerPublicKey, KEY_SIZE, "Expected owner public key");
  const parsed = typeof bundle === "string" || bundle instanceof Uint8Array ? parseSignedBundleStrict(bundle) : bundle;
  assertBundleShape(parsed);
  const manifest = parsed.manifest;
  validateManifestMetadata(manifest);
  const embeddedPublicKey = decodeBase64URL(manifest.owner_sign_pub_b64url);
  if (!equalBytes(embeddedPublicKey, expectedOwnerPublicKey)) {
    error("OWNER_PUBLIC_KEY_MISMATCH", "Bundle owner public key does not match the expected paper-card key");
  }
  const signature = decodeBase64URL(parsed.owner_signature_b64url);
  requireLength(signature, 64, "Ed25519 signature");
  const publicKey = await importOwnerSignPublicKey(expectedOwnerPublicKey);
  const valid = await webCrypto().subtle.verify(
    "Ed25519",
    publicKey,
    arrayBuffer(signature),
    arrayBuffer(bundleSigningBytes(manifest)),
  );
  if (!valid) error("INVALID_SIGNATURE", "Owner Ed25519 signature verification failed");

  // Deliberately decode/hash the large untrusted payload only after signature verification.
  const wrapNonce = decodeBase64URL(manifest.wrapped_dek.nonce_b64url);
  requireLength(wrapNonce, AES_GCM_NONCE_SIZE, "Wrapped DEK nonce");
  const wrappedCiphertext = decodeBase64URL(manifest.wrapped_dek.ciphertext_b64url);
  requireLength(wrappedCiphertext, KEY_SIZE + AES_GCM_TAG_SIZE, "Wrapped DEK ciphertext");
  const payloadNonce = decodeBase64URL(manifest.payload.nonce_b64url);
  requireLength(payloadNonce, AES_GCM_NONCE_SIZE, "Payload nonce");
  const payloadCiphertext = decodeBase64URL(manifest.payload.ciphertext_b64url);
  if (payloadCiphertext.byteLength < AES_GCM_TAG_SIZE) error("CIPHERTEXT_TOO_SHORT", "Payload is shorter than its GCM tag");
  if (payloadCiphertext.byteLength > MAX_PAYLOAD_CIPHERTEXT_SIZE) error("BUNDLE_TOO_LARGE", "Payload exceeds 32 MiB");
  const payloadAAD = decodeBase64URL(manifest.payload.aad_b64url);
  const expectedAAD = buildPayloadAAD(manifest.schema_version, manifest.item_id, manifest.item_version);
  if (!equalBytes(payloadAAD, expectedAAD)) error("PAYLOAD_AAD_MISMATCH", "Payload AAD does not match manifest metadata");
  const claimedHash = decodeBase64URL(manifest.payload.ciphertext_sha256_b64url);
  requireLength(claimedHash, 32, "Payload SHA-256");
  if (!equalBytes(claimedHash, await sha256(payloadCiphertext))) {
    error("PAYLOAD_HASH_MISMATCH", "Payload ciphertext SHA-256 mismatch");
  }
}

export const verifySignedBundle = validateAndVerifySignedBundle;

/** Verify first, then unwrap the DEK with the claim key and authenticate/decrypt the payload. */
export async function decryptSignedBundle(
  expectedOwnerPublicKey: Bytes,
  claimKey: Bytes,
  bundle: SignedBundle | string | Bytes,
): Promise<Uint8Array> {
  const parsed = typeof bundle === "string" || bundle instanceof Uint8Array ? parseSignedBundleStrict(bundle) : bundle;
  await validateAndVerifySignedBundle(expectedOwnerPublicKey, parsed);
  const manifest = parsed.manifest;
  requireLength(claimKey, KEY_SIZE, "Claim key");
  const claimKeyID = await computeClaimKeyID(claimKey);
  if (!equalBytes(utf8(claimKeyID), utf8(manifest.wrapped_dek.claim_key_id))) {
    error("CLAIM_KEY_ID_MISMATCH", "Claim key does not match this bundle");
  }
  const claimEncKey = await deriveClaimEncKey(claimKey);
  let dek: Uint8Array | undefined;
  try {
    dek = await openAES256GCM(
      claimEncKey,
      decodeBase64URL(manifest.wrapped_dek.nonce_b64url),
      decodeBase64URL(manifest.wrapped_dek.ciphertext_b64url),
      buildRecipientWrapAAD(
        manifest.item_id,
        manifest.item_version,
        manifest.recipient_id,
        manifest.wrapped_dek.claim_key_id,
      ),
    );
    requireLength(dek, KEY_SIZE, "DEK");
    return await openAES256GCM(
      dek,
      decodeBase64URL(manifest.payload.nonce_b64url),
      decodeBase64URL(manifest.payload.ciphertext_b64url),
      decodeBase64URL(manifest.payload.aad_b64url),
    );
  } catch (cause) {
    if (cause instanceof CryptoError && !["DECRYPTION_FAILED"].includes(cause.code)) throw cause;
    throw new CryptoError("DECRYPTION_FAILED", "Bundle authenticated decryption failed", { cause });
  } finally {
    claimEncKey.fill(0);
    dek?.fill(0);
  }
}

/** Owner-side decryption for vault item records (same payload and owner-wrap contracts). */
export async function decryptOwnerItemPayload(
  ownerVaultKEK: Bytes,
  itemID: string,
  itemVersion: number,
  wrappedDEKOwner: KeyWrapEnvelope,
  payload: EncryptedPayload,
): Promise<Uint8Array> {
  validateItemFields(itemID, itemVersion);
  const nonce = decodeBase64URL(payload.nonce_b64url);
  const ciphertext = decodeBase64URL(payload.ciphertext_b64url);
  const aad = decodeBase64URL(payload.aad_b64url);
  const hash = decodeBase64URL(payload.ciphertext_sha256_b64url);
  requireLength(nonce, AES_GCM_NONCE_SIZE, "Payload nonce");
  requireLength(hash, 32, "Payload SHA-256");
  if (!equalBytes(aad, buildPayloadAAD(BUNDLE_SCHEMA_VERSION, itemID, itemVersion))) {
    error("PAYLOAD_AAD_MISMATCH", "Owner item payload AAD mismatch");
  }
  if (!equalBytes(hash, await sha256(ciphertext))) error("PAYLOAD_HASH_MISMATCH", "Owner item payload hash mismatch");
  const dek = await openWrappedDEKOwner(ownerVaultKEK, itemID, itemVersion, wrappedDEKOwner);
  try {
    return await openAES256GCM(dek, nonce, ciphertext, aad);
  } finally {
    dek.fill(0);
  }
}
