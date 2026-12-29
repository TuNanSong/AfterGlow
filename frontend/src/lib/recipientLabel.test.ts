import { describe, expect, it } from "vitest";
import { recipientLabelError } from "./recipientLabel";

describe("recipient label size before creating a card", () => {
  it("does not allow an empty name", () => {
    expect(recipientLabelError("  　")).toBe("请填写称呼。");
  });
  it("checks the trimmed UTF-8 length used by the server", () => {
    const name = "夏".repeat(85) + "a";
    expect(recipientLabelError("  " + name + "  ")).toBe("");
    expect(recipientLabelError(name + "b")).toMatch(/256 字节/);
    expect(recipientLabelError("𠀋".repeat(64))).toBe("");
    expect(recipientLabelError("𠀋".repeat(65))).toMatch(/256 字节/);
  });
});
