import { describe, expect, it } from "vitest";
import {
  formatDuration,
  formatHumanTime,
  generatePassphrase,
  hasUnsavedSettingsDraft,
  hasUnsavedVaultDraft,
  nextCheckinDeadline,
  randomSecret,
  registerSettingsDraftGuard,
  registerVaultDraftGuard,
} from "./utils";

describe("passphrase and secret generators", () => {
  it("generates high-entropy passphrases satisfying setup length rules", () => {
    const samples = new Set<string>();
    for (let i = 0; i < 32; i += 1) {
      const phrase = generatePassphrase();
      expect(phrase.length).toBeGreaterThanOrEqual(36);
      expect(phrase).toMatch(/^[a-z]+(?:-[a-z]+){5}-[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}$/);
      samples.add(phrase);
    }
    expect(samples.size).toBe(32);
  });

  it("generates exact-length unambiguous secrets", () => {
    const s = randomSecret(32);
    expect(s).toHaveLength(32);
    expect(s).toMatch(/^[A-HJ-NP-Za-km-z2-9]{32}$/);
  });

  it("formats durations and deadlines deterministically", () => {
    expect(formatDuration(86400 * 30)).toBe("30 天");
    expect(formatDuration(3600)).toBe("1 小时");
    expect(formatDuration(1800)).toBe("30 分钟");
    expect(formatDuration(90)).toBe("90 秒");
    expect(nextCheckinDeadline("2026-01-01T00:00:00Z", 3600)).toBe("2026-01-01T01:00:00Z");
  });

  it("formats human-friendly timestamps and manages draft guards cleanly", () => {
    expect(formatHumanTime("2026-12-24T04:11:31Z", "2026-12-24T05:00:00Z")).toMatch(/^今天 \d{2}:\d{2}$/);
    expect(formatHumanTime("2026-12-20T04:11:31Z", "2026-12-24T05:00:00Z")).toMatch(/^12月20日 \d{2}:\d{2}$/);
    expect(hasUnsavedVaultDraft()).toBe(false);
    const unsubVault = registerVaultDraftGuard(() => true);
    expect(hasUnsavedVaultDraft()).toBe(true);
    unsubVault();
    expect(hasUnsavedVaultDraft()).toBe(false);

    expect(hasUnsavedSettingsDraft()).toBe(false);
    const unsubSettings = registerSettingsDraftGuard(() => true);
    expect(hasUnsavedSettingsDraft()).toBe(true);
    unsubSettings();
    expect(hasUnsavedSettingsDraft()).toBe(false);
  });
});
