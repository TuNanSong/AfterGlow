import { describe, expect, it } from "vitest";
import { buildSinglePagePdf, formatFingerprintGrouped, splitKeyLines } from "./pdf";

describe("PDF engine", () => {
  it("builds a valid PDF 1.4 document with exact xref offsets and UTF-16BE Chinese title", () => {
    const fakeDeflated = new Uint8Array([0x78, 0x9c, 0x03, 0x00, 0x00, 0x00, 0x00, 0x01]);
    const pdf = buildSinglePagePdf({
      widthPx: 100,
      heightPx: 141,
      imageBytes: fakeDeflated,
      filter: "FlateDecode",
      title: "AfterGlow 数字遗产访问密钥",
    });

    const text = new TextDecoder("latin1").decode(pdf);
    expect(text.startsWith("%PDF-1.4\n")).toBe(true);
    expect(text.includes("/MediaBox [0 0 595.28 841.89]")).toBe(true);
    expect(text.includes("/Filter /FlateDecode")).toBe(true);
    expect(text.includes("/Title <FEFF")).toBe(true);
    expect(text.trimEnd().endsWith("%%EOF")).toBe(true);

    // Verify startxref points directly to "xref\n"
    const match = text.match(/startxref\n(\d+)\n%%EOF/);
    expect(match).not.toBeNull();
    const xrefOffset = Number(match![1]);
    expect(text.slice(xrefOffset, xrefOffset + 5)).toBe("xref\n");

    // Verify every object offset listed in xref starts with "<id> 0 obj\n"
    const xrefSection = text.slice(xrefOffset);
    const entries = [...xrefSection.matchAll(/^(\d{10}) 00000 n /gm)];
    expect(entries.length).toBe(6);
    entries.forEach((entry, idx) => {
      const offset = Number(entry[1]);
      expect(text.slice(offset, offset + `${idx + 1} 0 obj\n`.length)).toBe(`${idx + 1} 0 obj\n`);
    });
  });

  it("splits long access keys cleanly into balanced lines", () => {
    const key = "AGCK1-KE61P-VVHKJ-N9J2T-JESX1-J914A-0P1YP-CWBA9-C4T4V-55EZ7-0Y8BJ-AK9A8";
    const lines = splitKeyLines(key);
    expect(lines.length).toBe(2);
    expect(lines.join("-")).toBe(key);
  });

  it("groups short fingerprints into 4-char blocks for easy verbal check", () => {
    expect(formatFingerprintGrouped("698dc333a253d519")).toBe("698d c333 a253 d519");
  });
});
