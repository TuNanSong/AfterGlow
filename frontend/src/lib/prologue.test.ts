import { describe, expect, it } from "vitest";
import { isWelcomeEntry } from "./prologue";

describe("first visit", () => {
  it("only considers ordinary entry pages", () => {
    for (const p of ["/", "/login", "/setup", "/login/", "/setup/"]) expect(isWelcomeEntry(p, null)).toBe(true);
    expect(isWelcomeEntry("/login", { from: "/" })).toBe(true);
  });

  it("does not lose the opening when the landing page includes a query or fragment", () => {
    expect(isWelcomeEntry("/login", { from: "/?from=invite" })).toBe(true);
    expect(isWelcomeEntry("/setup", { from: "/#intro" })).toBe(true);
  });

  it("keeps task links and the resulting login or setup redirect clear", () => {
    for (const path of ["/notifications", "/agents", "/people?tab=recipients", "/settings?tab=security&section=rehearsals", "/settings#passkey", "/vault"]) {
      expect(isWelcomeEntry(path, null)).toBe(false);
      expect(isWelcomeEntry("/login", { from: path })).toBe(false);
      expect(isWelcomeEntry("/setup", { from: path })).toBe(false);
    }
  });

  it("never covers emergency routes or sample letters", () => {
    for (const path of ["/kill-switch", "/verify", "/recover", "/quick-checkin", "/practice"]) {
      expect(isWelcomeEntry(path, null)).toBe(false);
    }
  });
});
