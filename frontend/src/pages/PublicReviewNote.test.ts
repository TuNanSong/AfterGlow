import { describe, expect, it } from "vitest";
import { reviewNoteTooLong } from "./PublicReviewNote";

describe("public review notes", () => {
  it("preserves the previous textarea limit without clipping the end", () => {
    expect(reviewNoteTooLong("")).toBe(false);
    expect(reviewNoteTooLong("信".repeat(170))).toBe(false);
    expect(reviewNoteTooLong("信".repeat(170) + "。")).toBe(true);
    expect(reviewNoteTooLong("a".repeat(171))).toBe(true);
  });

  it("uses the same UTF-16 units as the former native maxlength", () => {
    expect(reviewNoteTooLong("🌿".repeat(85))).toBe(false);
    expect(reviewNoteTooLong("🌿".repeat(85) + "。")).toBe(true);
  });
});
