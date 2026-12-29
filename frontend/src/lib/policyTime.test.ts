import { describe, expect, it } from "vitest";
import { bestUnitForSeconds, policyTimeDisplay, policyTimeSeconds } from "./policyTime";

describe("policy time input and unit selection", () => {
  it("does not round one minute down to zero days", () => {
    expect(policyTimeDisplay(60, "days")).toBe("0.000694");
    expect(policyTimeSeconds("0.000694", "days")).toBe("60");
    expect(policyTimeDisplay(300, "minutes")).toBe("5");
    expect(policyTimeSeconds("1.5", "hours")).toBe("5400");
  });
  it("round trips displayed values in each unit through the 10-year limit", () => {
    for (const seconds of [1, 59, 60, 61, 90, 300, 3601, 86399, 86400, 30 * 86400, 315359999, 315360000]) {
      for (const unit of ["seconds", "minutes", "hours", "days"] as const) {
        const display = policyTimeDisplay(seconds, unit);
        expect(policyTimeSeconds(display, unit)).toBe(String(seconds));
      }
    }
  });
  it("picks whole units when possible and keeps an empty input empty", () => {
    expect([86400, 7200, 120, 90].map(bestUnitForSeconds)).toEqual(["days","hours","minutes","seconds"]);
    expect(policyTimeSeconds("", "days")).toBe("");
    expect(policyTimeSeconds("1e90", "minutes")).toBe("");
    expect(policyTimeDisplay(Number.NaN, "hours")).toBe("");
  });
});
