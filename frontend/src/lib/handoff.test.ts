import { describe, expect, it } from "vitest";
import type { HandoffSummary, PulseOverview, PulseState, Rehearsal } from "../types";
import { deliveryStages, DRILL_PATH, handoffSteps, isDeviceLocal, rehearsalState } from "./handoff";
import { effectiveDeadlineISO, remainingParts } from "../components/PulseRing";

const summary: HandoffSummary = {
  people: 2, assigned: 1, cards: 1, confirmed: 1, accepted_channels: 1, mock_mail: false, debug_mailbox: false,
};
const overview = {
  active_witness_count: 1, pulse: { required_witness_quorum: 1, allow_no_witness_release: false },
} as PulseOverview;

const run = {
  status: "SENT", mock: false, current_recipient: true, can_confirm: true, delivery_status: "ACCEPTED_BY_PROVIDER",
} as Rehearsal;

describe("recipient delivery", () => {
  it("treats queueing, retry and acceptance as different states", () => {
    for (const delivery_status of ["PENDING","IN_FLIGHT","FAILED_RETRYING"]) {
      expect(rehearsalState({...run, delivery_status})).toMatchObject({pending:true,confirm:false});
    }
    expect(rehearsalState(run)).toMatchObject({pending:false, confirm:true, tone:"amber"});
    expect(rehearsalState({...run, can_confirm:false}).confirm).toBe(false);
    expect(rehearsalState({...run, mock:true})).toMatchObject({label:"已存入模拟邮箱"});
  });
  it("never shows a confirmation button after withdrawal, change or ambiguous delivery", () => {
    for (const delivery_status of ["UNKNOWN","","DEAD_LETTER","SENT_AFTER_CANCEL","CANCELLED","FUTURE_STATUS"]) {
      expect(rehearsalState({...run, delivery_status})).toMatchObject({pending:false, confirm:false});
    }
    expect(rehearsalState({...run, current_recipient:false}).confirm).toBe(false);
    expect(rehearsalState({...run, status:"FAILED"}).confirm).toBe(false);
  });
  it("reserves green for confirmed handoff to the current recipient", () => {
    const confirmed = {...run,status:"CONFIRMED" as const};
    expect(rehearsalState(confirmed).tone).toBe("green");
    expect(rehearsalState({...confirmed, mock:true}).tone).toBe("neutral");
    expect(rehearsalState({...confirmed, current_recipient:false}).tone).toBe("neutral");
    expect(rehearsalState({...confirmed, delivery_status:"SENT_AFTER_CANCEL"}).tone).toBe("red");
  });
  it("counts only assigned recipients and requires a real drill", () => {
    expect(handoffSteps(summary,overview).every(s=>s.done)).toBe(true);
    expect(handoffSteps({...summary,mock_mail:true},overview).find(s=>!s.done)?.to).toBe(DRILL_PATH);
    expect(handoffSteps({...summary,assigned:0,cards:0,confirmed:0},overview).filter(s=>!s.done)).toHaveLength(3);
    expect(handoffSteps(summary,{...overview,active_witness_count:0}).find(s=>!s.done)?.to).toContain("witnesses");
  });
  it("does not promise witness review on an explicitly unassisted plan", () => {
    const solo = { ...overview.pulse, required_witness_quorum:0, allow_no_witness_release:true };
    expect(deliveryStages(overview.pulse)).toContain("VERIFICATION");
    expect(deliveryStages(solo)).toEqual(["ACTIVE","WARNING","GRACE","OBJECTION_WINDOW","RELEASING","RELEASE_SUBMITTED"]);
    expect(deliveryStages({...solo,allow_no_witness_release:false}).at(-1)).toBe("PAUSED_ANOMALY");
    expect(handoffSteps(summary,{...overview,pulse:solo})).toHaveLength(4);
  });
});

describe("reminder timing and local-only links", () => {
  it("uses the later of cycle and travel extension", () => {
    const pulse = { last_alive_utc:"2026-12-28T06:05:00Z", heartbeat_interval_sec:30*86400 } as PulseState;
    expect(effectiveDeadlineISO(pulse)).toBe("2027-01-27T06:05:00Z");
    expect(effectiveDeadlineISO({...pulse,snooze_until_utc:"2026-12-29T06:05:00Z"})).toBe(effectiveDeadlineISO(pulse));
    expect(effectiveDeadlineISO({...pulse,snooze_until_utc:"2027-02-01T06:05:00Z"})).toBe("2027-02-01T06:05:00Z");
    expect(effectiveDeadlineISO({...pulse,snooze_until_utc:"invalid"})).toBe(effectiveDeadlineISO(pulse));
  });
  it("does not add a day for a few seconds or show zero before expiry", () => {
    expect(remainingParts(30*86400000-5000)).toEqual({big:"30",unit:"天"});
    expect(remainingParts(86401000)).toEqual({big:"1",unit:"天"});
    expect(remainingParts(3601000)).toEqual({big:"1",unit:"小时"});
    expect(remainingParts(1)).toEqual({big:"1",unit:"秒"});
    expect(remainingParts(1,true)).toEqual({big:"1",unit:"分"});
    expect(remainingParts(0).big).toBe("到期");
    expect(remainingParts(NaN).unit).toBe("待更新");
  });
  it("warns on device-local QR destinations only", () => {
    for (const host of ["127.0.0.1","127.1.1.1","[::1]","[::ffff:7f00:1]","Localhost.","test.localhost","0.0.0.0"]) expect(isDeviceLocal(host)).toBe(true);
    for (const host of ["127.example.org","192.168.1.1","afterglow.example.com"]) expect(isDeviceLocal(host)).toBe(false);
  });
});
