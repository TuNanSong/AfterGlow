import { api, ApiError } from "../lib/api";
import type { PulseOverview, PulseState, PulseStatus } from "../types";

export function canCheckInAfterReset(status?: PulseStatus): boolean {
  return status === "ACTIVE" || status === "WARNING" || status === "GRACE" ||
    status === "VERIFICATION" || status === "OBJECTION_WINDOW" || status === "REVIEW_REQUIRED";
}

export function resetLabel(status?: PulseStatus): string {
  return canCheckInAfterReset(status) ? "归零并签到" : "仅归零时钟";
}

type ResetClock = Required<Pick<PulseOverview, "server_time_utc" | "clock_offset_sec">>;
type ResetResult = {
  clock: ResetClock;
  pulse: PulseState | null;
  kind: "checked-in" | "clock-only" | "incomplete";
  message: string;
};

// Clock reset and check-in are separate writes. Never claim a check-in until
// the server confirms ACTIVE. A protected state still permits clearing the offset.
export async function resetDebugClock(status: PulseStatus): Promise<ResetResult> {
  const clock = await api<ResetClock>("/api/v1/debug/reset-clock", { method: "POST" });
  if (clock?.clock_offset_sec !== 0 || !Number.isFinite(Date.parse(clock.server_time_utc))) {
    throw new Error("时钟归零未确认，请刷新后核对。");
  }
  if (!canCheckInAfterReset(status)) {
    const message = status === "PAUSED_ANOMALY"
      ? "时钟已归零。请回「此刻」核查暂停原因。"
      : status === "UNINITIALIZED"
        ? "时钟已归零，请先完成初始化。"
        : "时钟已归零，已开始的交付无法撤回。";
    return { clock, pulse: null, kind: "clock-only", message };
  }
  let message = "时钟已归零，签到未确认。请回「此刻」核对状态。";
  try {
    const pulse = await api<PulseState>("/api/v1/pulse/checkin", { method: "POST" });
    if (pulse?.status === "ACTIVE") {
      return { clock, pulse, kind: "checked-in", message: "已归零并签到，演练记录保留。" };
    }
  } catch (reason) {
    if (reason instanceof ApiError && reason.code === "ANOMALY_REQUIRES_RESOLVE") {
      message = "时钟已归零，签到未完成。请回「此刻」核查暂停原因。";
    } else if (reason instanceof ApiError && reason.code === "ALREADY_RELEASED") {
      message = "时钟已归零，交付已开始，无法撤回。请回「此刻」查看。";
    }
  }
  return { clock, pulse: null, kind: "incomplete", message };
}
