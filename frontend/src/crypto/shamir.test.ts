import { describe, expect, it } from "vitest";
import { encodePaperKey, equalBytes, randomBytes } from "./index";
import { combineShares32, splitSecret32 } from "./shamir";

describe("Shamir GF(256) 32-byte threshold sharing", () => {
  it("reconstructs exact 32-byte secret from any 2-of-3 subset", () => {
    const secret = randomBytes(32);
    const shares = splitSecret32(secret, 3, 2);
    expect(shares).toHaveLength(3);

    const pairs = [
      [shares[0].formatted, shares[1].formatted],
      [shares[0].formatted, shares[2].formatted],
      [shares[1].formatted, shares[2].formatted],
    ];
    for (const pair of pairs) {
      const recovered = combineShares32(pair);
      expect(equalBytes(recovered, secret)).toBe(true);
      expect(encodePaperKey("AGCK1", recovered)).toBe(encodePaperKey("AGCK1", secret));
    }
  });

  it("reconstructs exact 32-byte secret from any 3-of-5 subset and rejects insufficient or tampered shares", () => {
    const secret = randomBytes(32);
    const shares = splitSecret32(secret, 5, 3);
    expect(shares).toHaveLength(5);

    const recovered = combineShares32([shares[4].formatted, shares[1].formatted, shares[2].formatted]);
    expect(equalBytes(recovered, secret)).toBe(true);

    // Only 2 shares for a 3-of-5 scheme must fail
    expect(() => combineShares32([shares[0].formatted, shares[1].formatted])).toThrow();

    // Duplicate share must fail
    expect(() => combineShares32([shares[0].formatted, shares[0].formatted, shares[2].formatted])).toThrow();

    // Single-character tamper caught by CRC-16
    const raw = shares[0].formatted;
    const lastChar = raw[raw.length - 1] === "A" ? "B" : "A";
    const tampered = raw.slice(0, -1) + lastChar;
    expect(() => combineShares32([tampered, shares[1].formatted, shares[2].formatted])).toThrow();
  });
});
