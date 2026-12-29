import { it, describe, expect } from "vitest";
import { makeLetter, openLetter, phrases } from "./letter";
import { parseSignedBundleStrict } from "../crypto";

describe("standalone family practice", () => {
  it("produces a new, interoperable drill, with no embedded answer or production recipient", async () => {
    const a = await makeLetter();
    const b = await makeLetter();
    expect(a.fingerprint).not.toEqual(b.fingerprint);
    expect(a.paperKey).not.toEqual(b.paperKey);
    const payload = JSON.stringify(a.bundle);
    const bundle = parseSignedBundleStrict(payload);
    expect(bundle.manifest.is_drill).toBe(true);
    expect(bundle.manifest.recipient_id).toBe("sample-family");
    expect(payload).not.toContain(a.paperKey);
    const { message, phrase } = await openLetter({ ...a, bundle });
    expect(message).toContain("蓝色硬盘");
    expect(phrases).toContain(phrase);
    expect(payload).not.toContain(phrase);
  });
  it("does not open a formal delivery or a sample with another card", async () => {
    const a = await makeLetter();
    const b = await makeLetter();
    await expect(openLetter({ ...a, paperKey: b.paperKey })).rejects.toThrow();
    a.bundle.manifest.is_drill = false;
    await expect(openLetter(a)).rejects.toThrow("仅供样信");
  });
});
