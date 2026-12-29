import { describe, expect, it } from "vitest";
import { currentDraft, leavesEditor } from "./navigationGuard";
import { registerSettingsDraftGuard, registerVaultDraftGuard } from "./utils";

describe("leaving a draft", () => {
  const page = (url: string) => new URL(url, "http://localhost");
  it.each([
    ["/settings", "/settings?tab=general#passkey", false],
    ["/settings?tab=unrecognized", "/settings", false],
    ["/settings?tab=security&section=health", "/settings?tab=security&section=rehearsals", false],
    ["/settings", "/settings?tab=security", true],
    ["/settings?tab=deploy", "/settings", true],
    ["/settings", "/workbench", true],
    ["/people", "/people?tab=recipients", false],
    ["/people", "/people?tab=witnesses", true],
    ["/vault", "/vault#here", false],
    ["/vault", "/public-legacy", true],
    ["/public-legacy", "/vault", true],
  ])("from %s to %s", (from, to, changes) => {
    expect(leavesEditor(page(from), page(to))).toBe(changes);
  });
  it("reads current state synchronously and frees guards on unmount", () => {
    let dirty = false;
    const off = registerSettingsDraftGuard(() => dirty);
    const close = registerVaultDraftGuard(() => true);
    try {
      expect(currentDraft()).toBe("vault");
      close();
      expect(currentDraft()).toBeUndefined();
      dirty = true;
      expect(currentDraft()).toBe("settings");
    } finally {
      off();
      close();
    }
    expect(currentDraft()).toBeUndefined();
  });
});
