import { afterEach, describe, expect, it, vi } from "vitest";
import {
  generateKillSwitchCardPDF,
  generateOwnerRecoveryPDF,
  generateRecipientKeyPDF,
  generateWitnessLetterPDF,
} from "./pdf";

afterEach(() => vi.unstubAllGlobals());

// Inspect the real template's canvas text before PDF compression. Synthetic
// advances are deliberately wide to exercise wrapping on fallback fonts.
function captureText() {
  const rows: Array<{ value: string; x: number; y: number; width: number }> = [];
  const advance = (value: string) => Array.from(value).reduce((w, c) => w + (c.charCodeAt(0) > 127 ? 9 : 6), 0);
  const nop = () => {};
  const gradient = () => ({ addColorStop: nop });
  const ctx = {
    scale: nop, beginPath: nop, moveTo: nop, lineTo: nop, arc: nop, arcTo: nop, closePath: nop,
    fill: nop, stroke: nop, strokeRect: nop, fillRect: nop, save: nop, restore: nop, clip: nop,
    resetTransform: nop, createLinearGradient: gradient, createRadialGradient: gradient,
    measureText: (value: string) => ({ width: advance(value) }),
    fillText(value: string, x: number, y: number) { rows.push({ value, x, y, width: advance(value) }); },
  };
  vi.stubGlobal("CompressionStream", undefined);
  vi.stubGlobal("document", {
    createElement: () => ({ getContext: () => ctx, toDataURL: () => "data:image/jpeg;base64,AA==" }),
  });
  return rows;
}

const longEmail = "patient-reader-".repeat(4) + "@" + "local-example.".repeat(9) + "invalid";
const longName = "核对收件人姓名".repeat(7) + "尾字";
const owner = { ownerName: "测试持卡人", ownerEmail: longEmail, ownerPub: "X".repeat(43), fingerprint: "0011223344556677" };
const grouped = "-ABCDE".repeat(11);
const codeWithDashes = "TEST--B-2-Y--j--Axk7-CD_-p-X9-ABABCDE-test";
const dense = (codeWithDashes + "  见证样本").repeat(5);

describe("paper transcription", () => {
  it.each([
    ["recipient", "AGCK1" + grouped, (claimPaper: string) => generateRecipientKeyPDF({
      ...owner, recipientLabel: longName, recipientEmail: longEmail, claimKeyId: "AB123456", claimPaper,
    })],
    ["recovery", "AGRC1" + grouped, (recoveryCode: string) => generateOwnerRecoveryPDF({ ...owner, recoveryCode })],
    ["witness", dense, (passphrase: string) => generateWitnessLetterPDF({
      ...owner, witnessName: longName, witnessEmail: longEmail, passphrase,
    })],
    ["cancellation", codeWithDashes, (killSwitchCode: string) => generateKillSwitchCardPDF({ ...owner, killSwitchCode })],
  ] as const)("prints every character of the %s code and address", async (type, payload, render) => {
    const rows = captureText();
    await render(payload);
    const heading = rows.filter(row => row.x === 56 && row.y >= 125 && row.y <= 195);
    const text = heading.map(row => row.value).join("");
    expect(text).toContain(longEmail);
    if (type === "recipient" || type === "witness") expect(text).toContain(longName);
    expect(heading.every(row => row.x + row.width < 476)).toBe(true);
    const code = rows.filter(row => row.x >= 221 && row.x <= 223 && row.y > 245 && row.y < 380);
    expect(code.map(row => row.value).join("")).toBe(payload);
    expect(code.every(row => row.x + row.width <= 527)).toBe(true);
  });

  it("explains what a password-bearing card exposes", async () => {
    const rows = captureText();
    await generateOwnerRecoveryPDF({ ...owner, recoveryCode: "AGRC1" + grouped, loginPassword: "example", vaultPassword: "sample" });
    const text = rows.map(row => row.value).join("");
    expect(text).toContain("本卡含明文密码");
    expect(text).toContain("持卡人可能进入账号或信匣");
    expect(text).not.toContain("也打不开私密信匣");
  });

  it("never silently drops characters that cannot fit in a password field", async () => {
    captureText();
    await expect(generateOwnerRecoveryPDF({
      ...owner, recoveryCode: "AGRC1" + grouped, loginPassword: "Z".repeat(240),
    })).rejects.toThrow("无法完整排印");
  });
});
