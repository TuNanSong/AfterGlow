function formatICSDateUTC(date: Date): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  return (
    `${date.getUTCFullYear()}` +
    `${pad(date.getUTCMonth() + 1)}` +
    `${pad(date.getUTCDate())}T` +
    `${pad(date.getUTCHours())}` +
    `${pad(date.getUTCMinutes())}` +
    `${pad(date.getUTCSeconds())}Z`
  );
}

function escapeICSText(text: string): string {
  return text
    .replace(/\\/g, "\\\\")
    .replace(/\r\n|\r|\n/g, "\\n")
    .replace(/,/g, "\\,")
    .replace(/;/g, "\\;");
}

/** RFC 5545 Section 3.1 content line folding at 75 UTF-8 octets without splitting multi-byte code points. */
function foldICSLine(line: string): string {
  const encoder = new TextEncoder();
  if (encoder.encode(line).byteLength <= 75) return line;
  const out: string[] = [];
  let current = "";
  let currentBytes = 0;
  let limit = 75;
  for (const ch of line) {
    const chBytes = encoder.encode(ch).byteLength;
    if (currentBytes + chBytes > limit && current.length > 0) {
      out.push(current);
      current = ` ${ch}`;
      currentBytes = 1 + chBytes;
      limit = 75;
    } else {
      current += ch;
      currentBytes += chBytes;
    }
  }
  if (current) out.push(current);
  return out.join("\r\n");
}

export interface CheckinCalendarOptions {
  ownerName: string;
  checkinUrl: string;
  lastAliveUTC: string;
  heartbeatIntervalSec: number;
  snoozeUntilUTC?: string;
  now?: Date;
}

/**
 * Generates an RFC 5545 recurring .ics calendar reminder synced to the owner's heartbeat cycle.
 * Works natively with Apple Calendar (Mac / iPhone), Google Calendar, and Outlook.
 */
export function buildCheckinCalendarICS(opts: CheckinCalendarOptions): string {
  const now = opts.now ?? new Date();
  const baseStart = opts.lastAliveUTC ? new Date(opts.lastAliveUTC) : now;
  const intervalSec = Math.max(3600, opts.heartbeatIntervalSec || 30 * 86400);
  const normalDeadlineMs = (Number.isNaN(baseStart.getTime()) ? now.getTime() : baseStart.getTime()) + intervalSec * 1000;
  const snoozeMs = opts.snoozeUntilUTC ? Date.parse(opts.snoozeUntilUTC) : NaN;
  const effectiveDeadlineMs = Number.isFinite(snoozeMs) && snoozeMs > normalDeadlineMs ? snoozeMs : normalDeadlineMs;

  // Remind 2 days ahead for cycles >= 7 days, otherwise 25% before deadline.
  const leadMs = intervalSec >= 7 * 86400 ? 2 * 86400 * 1000 : Math.floor((intervalSec * 1000) / 4);
  let firstReminder = new Date(effectiveDeadlineMs - leadMs);
  if (firstReminder.getTime() < now.getTime() + 5 * 60 * 1000) {
    const lead = Math.max(1000, Math.min(15 * 60 * 1000, (effectiveDeadlineMs - now.getTime()) / 2));
    firstReminder = new Date(now.getTime() + lead);
  }
  const eventEnd = new Date(firstReminder.getTime() + 15 * 60 * 1000);

  // Repeat slightly shorter than heartbeat so reminders always arrive ahead of deadline
  let rrule: string;
  if (intervalSec < 86400) {
    const intervalHours = Math.max(1, Math.floor((intervalSec / 3600) * 0.85));
    rrule = `RRULE:FREQ=HOURLY;INTERVAL=${intervalHours}`;
  } else {
    const intervalDays = Math.max(1, Math.floor((intervalSec / 86400) * 0.85));
    rrule = `RRULE:FREQ=DAILY;INTERVAL=${intervalDays}`;
  }
  const summary = `AfterGlow 平安签到提醒（${opts.ownerName || "本人"}）`;
  const desc = [
    "请在浏览器中打开链接，报平安。",
    opts.checkinUrl,
    "",
    "周期变更或行程延期后，请替换这份日历提醒。",
  ].join("\n");

  const uid = `afterglow-checkin-${Math.floor(now.getTime() / 1000)}@afterglow.local`;
  const lines = [
    "BEGIN:VCALENDAR",
    "VERSION:2.0",
    "PRODID:-//AfterGlow//Digital Legacy Check-in Reminder//ZH",
    "CALSCALE:GREGORIAN",
    "METHOD:PUBLISH",
    "X-WR-CALNAME:AfterGlow 平安签到",
    "BEGIN:VEVENT",
    `UID:${uid}`,
    `DTSTAMP:${formatICSDateUTC(now)}`,
    `DTSTART:${formatICSDateUTC(firstReminder)}`,
    `DTEND:${formatICSDateUTC(eventEnd)}`,
    rrule,
    `SUMMARY:${escapeICSText(summary)}`,
    `DESCRIPTION:${escapeICSText(desc)}`,
    `LOCATION:${escapeICSText(opts.checkinUrl)}`,
    `URL:${opts.checkinUrl}`,
    "BEGIN:VALARM",
    "ACTION:DISPLAY",
    `DESCRIPTION:${escapeICSText(summary)}`,
    firstReminder.getTime() - now.getTime() > 30 * 60 * 1000 ? "TRIGGER:-PT30M" : "TRIGGER:PT0S",
    "END:VALARM",
    "END:VEVENT",
    "END:VCALENDAR",
  ];

  return lines.map(foldICSLine).join("\r\n") + "\r\n";
}
