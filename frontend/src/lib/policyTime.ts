export const UNIT_FACTORS = {
  days: 86400,
  hours: 3600,
  minutes: 60,
  seconds: 1,
} as const;
export type TimeUnit = keyof typeof UNIT_FACTORS;

export function bestUnitForSeconds(sec: number): TimeUnit {
  if (sec > 0 && sec % UNIT_FACTORS.days === 0) return "days";
  if (sec > 0 && sec % UNIT_FACTORS.hours === 0) return "hours";
  if (sec > 0 && sec % UNIT_FACTORS.minutes === 0) return "minutes";
  return "seconds";
}

// State is stored in whole seconds. Six decimals give a maximum error of
// 0.0432 s even for days, so parsing the displayed value recreates the state.
export function policyTimeDisplay(seconds: number, unit: TimeUnit): string {
  if (!Number.isSafeInteger(seconds)) return "";
  return String(Number((seconds / UNIT_FACTORS[unit]).toFixed(6)));
}

export function policyTimeSeconds(input: string, unit: TimeUnit): string {
  if (!input.trim()) return "";
  const value = Math.round(Number(input) * UNIT_FACTORS[unit]);
  return Number.isSafeInteger(value) ? String(value) : "";
}
