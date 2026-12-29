import { describe, expect, it } from "vitest";
import { authDestination } from "./authDestination";
import { DRILL_PATH } from "./handoff";

describe("return after sign-in and setup", () => {
  it("retains the drill tab, settings anchor and other protected paths", () => {
    for (const from of [DRILL_PATH, "/settings#passkey", "/people?tab=witnesses", "/vault/", "/?tab=recent#draft"]) {
      expect(authDestination({ from })).toBe(from);
    }
  });

  it("keeps malformed, public and authentication routes out of the return path", () => {
    expect(authDestination(null)).toBe("/");
    for (const from of [123, "/login?next=/vault", "/setup#account", "/verify", "/quick-checkin", "/recover", "/kill-switch", "/practice", "//example.org", "https://example.org"]) {
      expect(authDestination({ from })).toBe("/");
    }
  });
});
