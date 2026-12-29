import { describe, expect, it } from "vitest";
import { activeTravelUntil, canCheckIn, isRecentCheckin, sameCheckin } from "./useOwnerCheckin";
import type { PulseStatus } from "../types";

const base = {
  status: "ACTIVE" as const,
  last_alive_utc: new Date(2026, 11, 28, 10, 15).toISOString(),
  last_alive_source: "web_console",
  heartbeat_interval_sec: 86_400,
};
const now = new Date(2026, 11, 28, 10, 20).toISOString();

describe("owner check-in state", () => {
  it("matches an authoritative receipt by timestamp as well as epoch", () => {
    const active = { state_epoch: 2, last_alive_utc: base.last_alive_utc, last_alive_source: "web_console" };
    expect(sameCheckin(active, active)).toBe(true);
    expect(sameCheckin(active, { ...active, last_alive_utc: now })).toBe(false);
    expect(sameCheckin(active, { ...active, state_epoch: 3 })).toBe(false);
    expect(sameCheckin(active, { ...active, last_alive_source: "owner_setup" })).toBe(false);
    expect(sameCheckin(active)).toBe(false);
  });
  it.each(["web_console", "quick_checkin_link", "passkey_biometric"])("accepts explicit proof via %s", source => {
    expect(isRecentCheckin({ ...base, last_alive_source: source }, now)).toBe(true);
  });
  it.each(["owner_setup", "passive:mac", "anomaly_resolve", ""])("does not affirm an owner check-in from %s", source => {
    expect(isRecentCheckin({ ...base, last_alive_source: source }, now)).toBe(false);
  });
  it("keeps the main action available around midnight, near a deadline or with invalid time", () => {
    const then = new Date(2026, 11, 28, 23, 59).toISOString();
    const next = new Date(2026, 11, 29, 0, 1).toISOString();
    expect(isRecentCheckin({ ...base, last_alive_utc: then }, next)).toBe(false);
    expect(isRecentCheckin({ ...base, heartbeat_interval_sec: 400 }, now)).toBe(false);
    expect(isRecentCheckin({ ...base, heartbeat_interval_sec: 401 }, now)).toBe(true);
    expect(isRecentCheckin(base, "invalid")).toBe(false);
    expect(isRecentCheckin({ ...base, last_alive_utc: next }, now)).toBe(false);
    expect(isRecentCheckin({ ...base, status: "WARNING" }, now)).toBe(false);
  });
  it("requires travel confirmation only for an active future extension", () => {
    const snoozed = { ...base, snooze_until_utc: now };
    expect(activeTravelUntil(snoozed, base.last_alive_utc)).toBe(now);
    expect(activeTravelUntil(snoozed, now)).toBe("");
    expect(activeTravelUntil({ ...snoozed, snooze_until_utc: "invalid" }, now)).toBe("");
    expect(activeTravelUntil({ ...snoozed, status: "GRACE" }, base.last_alive_utc)).toBe("");
    expect(activeTravelUntil(undefined, now)).toBe("");
  });
  it("restricts the palette and dashboard to the same reversible states", () => {
    const allowed: PulseStatus[] = ["ACTIVE", "WARNING", "GRACE", "VERIFICATION", "OBJECTION_WINDOW", "REVIEW_REQUIRED"];
    const blocked: PulseStatus[] = ["UNINITIALIZED", "PAUSED_ANOMALY", "RELEASING", "RELEASE_SUBMITTED"];
    for (const status of allowed) expect(canCheckIn({ status })).toBe(true);
    for (const status of blocked) expect(canCheckIn({ status })).toBe(false);
    expect(canCheckIn()).toBe(false);
  });
});
