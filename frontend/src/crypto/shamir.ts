import {
  concatBytes,
  crc16CcittFalse,
  CryptoError,
  decodeBase64URL,
  encodeBase64URL,
  KEY_SIZE,
  randomBytes,
  utf8,
} from "./index";

export const SHAMIR_PREFIX = "AGSH1";
const MIN_THRESHOLD = 2;
const MAX_SHARES = 7;

export interface ShamirShare {
  index: number;
  threshold: number;
  total: number;
  formatted: string;
}

// GF(256) multiplication with AES irreducible polynomial x^8 + x^4 + x^3 + x + 1 (0x11b)
function gfMul(a: number, b: number): number {
  let x = a & 0xff;
  let y = b & 0xff;
  let p = 0;
  for (let i = 0; i < 8; i++) {
    if ((y & 1) !== 0) p ^= x;
    const hi = (x & 0x80) !== 0;
    x = (x << 1) & 0xff;
    if (hi) x ^= 0x1b;
    y >>>= 1;
  }
  return p;
}

function gfPow(base: number, exp: number): number {
  let result = 1;
  let b = base & 0xff;
  let e = exp;
  while (e > 0) {
    if ((e & 1) !== 0) result = gfMul(result, b);
    b = gfMul(b, b);
    e >>>= 1;
  }
  return result;
}

function gfInv(a: number): number {
  if ((a & 0xff) === 0) {
    throw new CryptoError("SHAMIR_DIV_ZERO", "GF(256) division by zero");
  }
  return gfPow(a, 254);
}

function evalPoly(coeffs: Uint8Array, x: number): number {
  let acc = 0;
  for (let i = coeffs.length - 1; i >= 0; i--) {
    acc = gfMul(acc, x) ^ coeffs[i];
  }
  return acc;
}

/**
 * Split a 32-byte secret key into `total` checksummed Shamir shares requiring any `threshold` shares to reconstruct.
 * Information-theoretically secure: any `threshold - 1` shares reveal zero bits of the secret.
 */
export function splitSecret32(secret: Uint8Array, total: number, threshold: number): ShamirShare[] {
  if (!(secret instanceof Uint8Array) || secret.byteLength !== KEY_SIZE) {
    throw new CryptoError("INVALID_LENGTH", "Shamir secret must be exactly 32 bytes");
  }
  if (!Number.isInteger(threshold) || !Number.isInteger(total) || threshold < MIN_THRESHOLD || total < threshold || total > MAX_SHARES) {
    throw new CryptoError("INVALID_SHAMIR_PARAMS", `Threshold must satisfy 2 <= M <= N <= ${MAX_SHARES}`);
  }

  const ys: Uint8Array[] = Array.from({ length: total }, () => new Uint8Array(KEY_SIZE));
  const coeffs = new Uint8Array(threshold);

  try {
    for (let byteIdx = 0; byteIdx < KEY_SIZE; byteIdx++) {
      coeffs[0] = secret[byteIdx];
      const rnd = randomBytes(threshold - 1);
      coeffs.set(rnd, 1);
      rnd.fill(0);

      for (let shareIdx = 0; shareIdx < total; shareIdx++) {
        ys[shareIdx][byteIdx] = evalPoly(coeffs, shareIdx + 1);
      }
    }
  } finally {
    coeffs.fill(0);
  }

  return ys.map((yBytes, idx) => {
    const shareIndex = idx + 1;
    const header = `${SHAMIR_PREFIX}-${threshold}of${total}-${shareIndex}`;
    const crc = crc16CcittFalse(concatBytes(utf8(`${header}:`), yBytes));
    const packed = concatBytes(yBytes, new Uint8Array([crc >>> 8, crc & 0xff]));
    const formatted = `${header}-${encodeBase64URL(packed)}`;
    yBytes.fill(0);
    packed.fill(0);
    return {
      index: shareIndex,
      threshold,
      total,
      formatted,
    };
  });
}

interface ParsedShare {
  index: number;
  threshold: number;
  total: number;
  y: Uint8Array;
}

export function parseShamirShare(raw: string): ParsedShare {
  const cleaned = raw.trim();
  const match = /^AGSH1-([2-7])of([2-7])-([1-7])-([A-Za-z0-9_-]+)$/.exec(cleaned);
  if (!match) {
    throw new CryptoError("INVALID_SHAMIR_SHARE", "分片格式无效，应以 AGSH1-MofN-序号- 开头");
  }
  const threshold = Number(match[1]);
  const total = Number(match[2]);
  const index = Number(match[3]);
  if (threshold > total || index < 1 || index > total) {
    throw new CryptoError("INVALID_SHAMIR_SHARE", "分片门限或序号超出合法范围");
  }
  const packed = decodeBase64URL(match[4]);
  if (packed.byteLength !== KEY_SIZE + 2) {
    throw new CryptoError("INVALID_SHAMIR_SHARE", "分片密文长度无效");
  }
  const y = packed.slice(0, KEY_SIZE);
  const actualCRC = (packed[KEY_SIZE] << 8) | packed[KEY_SIZE + 1];
  const header = `${SHAMIR_PREFIX}-${threshold}of${total}-${index}`;
  const expectedCRC = crc16CcittFalse(concatBytes(utf8(`${header}:`), y));
  if (actualCRC !== expectedCRC) {
    y.fill(0);
    throw new CryptoError("INVALID_CHECKSUM", `第 ${index} 号分片校验和错误，请检查是否抄写有误`);
  }
  return { index, threshold, total, y };
}

/**
 * Reconstruct a 32-byte secret key from at least `threshold` distinct valid Shamir shares using Lagrange interpolation at x=0.
 */
export function combineShares32(formattedShares: string[]): Uint8Array {
  const cleaned = formattedShares.map((s) => s.trim()).filter(Boolean);
  if (cleaned.length < MIN_THRESHOLD) {
    throw new CryptoError("INSUFFICIENT_SHARES", `至少需要提供 ${MIN_THRESHOLD} 份分片`);
  }

  const parsed = cleaned.map(parseShamirShare);
  const { threshold, total } = parsed[0];
  const seen = new Set<number>();
  for (const s of parsed) {
    if (s.threshold !== threshold || s.total !== total) {
      throw new CryptoError("MISMATCHED_SHARES", "不同门限方案的分片无法混合合成");
    }
    if (seen.has(s.index)) {
      throw new CryptoError("DUPLICATE_SHARE", `分片 #${s.index} 重复，请提供不同的分片`);
    }
    seen.add(s.index);
  }
  if (parsed.length < threshold) {
    throw new CryptoError("INSUFFICIENT_SHARES", `该方案需要至少 ${threshold} 份不同分片（当前仅提供 ${parsed.length} 份）`);
  }

  const selected = parsed.slice(0, threshold);
  const out = new Uint8Array(KEY_SIZE);

  try {
    for (let byteIdx = 0; byteIdx < KEY_SIZE; byteIdx++) {
      let secretByte = 0;
      for (let i = 0; i < selected.length; i++) {
        const xi = selected[i].index;
        let num = 1;
        let den = 1;
        for (let j = 0; j < selected.length; j++) {
          if (i === j) continue;
          const xj = selected[j].index;
          num = gfMul(num, xj); // (0 ^ xj) in GF(256)
          den = gfMul(den, xi ^ xj);
        }
        const lagrange = gfMul(num, gfInv(den));
        secretByte ^= gfMul(selected[i].y[byteIdx], lagrange);
      }
      out[byteIdx] = secretByte;
    }
    return out;
  } finally {
    for (const p of parsed) p.y.fill(0);
  }
}
