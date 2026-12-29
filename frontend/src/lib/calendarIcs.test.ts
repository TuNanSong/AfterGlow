import { describe, expect, it } from "vitest";
import { buildCheckinCalendarICS } from "./calendarIcs";

describe("buildCheckinCalendarICS", () => {
  it("generates a valid RFC 5545 recurring calendar event with URL and VALARM", () => {
    const ics = buildCheckinCalendarICS({
      ownerName: "林先生",
      checkinUrl: "https://afterglow.example.com/quick-checkin",
      lastAliveUTC: "2026-12-20T00:00:00Z",
      heartbeatIntervalSec: 30 * 86400,
      now: new Date("2026-12-23T06:00:00Z"),
    });
    expect(ics).toContain("BEGIN:VCALENDAR\r\n");
    expect(ics).toContain("BEGIN:VEVENT\r\n");
    expect(ics).toContain("RRULE:FREQ=DAILY;INTERVAL=25\r\n");
    expect(ics).toContain("URL:https://afterglow.example.com/quick-checkin\r\n");
    expect(ics).toContain("BEGIN:VALARM\r\n");
    expect(ics).toContain("END:VCALENDAR\r\n");
  });

  it("honors active snooze_until_utc when computing first reminder timestamp", () => {
    const ics = buildCheckinCalendarICS({
      ownerName: "林先生",
      checkinUrl: "https://afterglow.example.com/quick-checkin",
      lastAliveUTC: "2026-12-20T00:00:00Z",
      heartbeatIntervalSec: 14 * 86400,
      snoozeUntilUTC: "2027-02-01T00:00:00Z",
      now: new Date("2026-12-23T06:00:00Z"),
    });
    // 2 days before 2027-02-01T00:00:00Z is 2027-01-30T00:00:00Z
    expect(ics).toContain("DTSTART:20270130T000000Z\r\n");
  });

  it("uses FREQ=HOURLY for sub-day policies and folds long UTF-8 lines at 75 octets", () => {
    const ics = buildCheckinCalendarICS({
      ownerName: "超长中文名字测试者",
      checkinUrl: "https://afterglow.example.com/quick-checkin",
      lastAliveUTC: "2026-12-23T00:00:00Z",
      heartbeatIntervalSec: 4 * 3600,
      now: new Date("2026-12-23T01:00:00Z"),
    });
    expect(ics).toContain("RRULE:FREQ=HOURLY;INTERVAL=3\r\n");
    const encoder = new TextEncoder();
    for (const line of ics.split("\r\n")) {
      expect(encoder.encode(line).byteLength).toBeLessThanOrEqual(75);
    }
  });

  it("schedules the alarm before an imminent deadline without a past trigger", () => {
    const ics = buildCheckinCalendarICS({
      ownerName: "林先生",
      checkinUrl: "https://afterglow.example.com/",
      lastAliveUTC: "2026-12-23T00:00:00Z",
      heartbeatIntervalSec: 3600,
      now: new Date("2026-12-23T00:56:00Z"),
    });
    expect(ics).toContain("DTSTART:20261223T005800Z");
    expect(ics).toContain("TRIGGER:PT0S");
  });

  it("escapes lone carriage returns to prevent ICS property injection", () => {
    const ics = buildCheckinCalendarICS({
      ownerName: "Alice\rATTENDEE:mailto:evil@example.com",
      checkinUrl: "https://afterglow.example.com/quick-checkin",
      lastAliveUTC: "2026-12-20T00:00:00Z",
      heartbeatIntervalSec: 14 * 86400,
      now: new Date("2026-12-23T06:00:00Z"),
    });
    expect(ics).not.toMatch(/\r(?!\n)/);
    expect(ics).not.toContain("\r\nATTENDEE:");
  });
});
