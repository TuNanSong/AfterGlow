import type { HandoffSummary, PulseOverview, PulseState, PulseStatus, Rehearsal } from "../types";

export const DRILL_PATH = "/settings?tab=security&section=rehearsals";

/** Match the engine's GRACE branch, including policies set before solo mode existed. */
export function deliveryStages(pulse?: Pick<PulseState, "required_witness_quorum" | "allow_no_witness_release">): PulseStatus[] {
  const stages: PulseStatus[] = ["ACTIVE", "WARNING", "GRACE"];
  if (pulse && pulse.required_witness_quorum === 0) {
    if (!pulse.allow_no_witness_release) return [...stages, "PAUSED_ANOMALY"];
  } else {
    stages.push("VERIFICATION");
  }
  return [...stages, "OBJECTION_WINDOW", "RELEASING", "RELEASE_SUBMITTED"];
}

export function rehearsalState(run: Rehearsal) {
  const state = run.delivery_status;
  const status = (label: string, tone: "green" | "amber" | "red" | "neutral", confirm = false) => ({
    label, tone, confirm, pending: ["PENDING","IN_FLIGHT","FAILED_RETRYING"].includes(state) && run.status === "SENT",
  });
  if (state === "SENT_AFTER_CANCEL") return status("撤销时已在途，请联系对方", "red");
  if (run.status === "CONFIRMED") {
    if (run.mock) return status("模拟核对完成", "neutral");
    if (state !== "ACCEPTED_BY_PROVIDER" || !run.current_recipient) return status("历史记录，需重新演练", "neutral");
    return status("暗号已核对", "green");
  }
  if (state === "CANCELLED") return status("已取消，请重新演练", "neutral");
  if (state === "DEAD_LETTER") return status("发送失败，请检查发件记录", "red");
  if (!state || state === "UNKNOWN") return status("投递状态待核实", "amber");
  if (run.status === "FAILED" || !run.current_recipient) return status("收信资料已变更，需重新演练", "amber");
  if (state === "PENDING") return status("已排队", "amber");
  if (state === "IN_FLIGHT") return status("发送中", "amber");
  if (state === "FAILED_RETRYING") return status("稍后自动重试", "amber");
  if (state === "ACCEPTED_BY_PROVIDER" && run.can_confirm) {
    return status(run.mock ? "已存入模拟邮箱" : "服务商已受理，待回报", "amber", true);
  }
  return status("投递状态待核实", "amber");
}

export function handoffSteps(h: HandoffSummary, overview: PulseOverview) {
  const required = overview.pulse.required_witness_quorum;
  const short = Math.max(0, required - overview.active_witness_count);
  const steps: Array<{ label: string; done: boolean; to: string; detail: string; action?: "person" | "witness" | "letter" }> = [
    { label: "添加收信人", action: "person", done: h.people > 0, to: "/people",
      detail: h.people ? "已添加 " + h.people + " 位亲友" : "想好交给谁，先和对方商量一下。" },
    { label: "写一封信", action: "letter", done: h.assigned > 0, to: "/vault",
      detail: h.assigned ? "已有 " + h.assigned + " 位收信人" : "写好后，选一位收信人。" },
    { label: "导出纸卡", done: h.assigned > 0 && h.cards === h.assigned, to: "/people",
      detail: h.assigned ? h.cards + " / " + h.assigned + " 位已导出，请亲手交给对方。" : "一人一卡，和密文分开保管" },
  ];
  if (required > 0) {
    steps.splice(1, 0, { label: "安排见证", action: "witness", done: short === 0, to: "/people?tab=witnesses",
      detail: short ? "还需 " + short + " 位见证人帮你核实情况。" : "见证人数已满足设定" });
  }
  steps.push({ label: "核对演练暗号", done: !h.mock_mail && h.assigned > 0 && h.confirmed === h.assigned, to: DRILL_PATH,
    detail: h.mock_mail ? "这是模拟演练，亲友不会收到邮件。" : h.assigned ? "近一年，已有 " + h.confirmed + " / " + h.assigned + " 位核对暗号。" : "先用演练包试收，不发送正式信件" });
  return steps;
}

export function isDeviceLocal(hostname: string) {
  const name = hostname.trim().toLowerCase().replace(/\.$/,"");
  return name === "localhost" || name.endsWith(".localhost") || /^127(?:\.\d{1,3}){3}$/.test(name) || /^\[::ffff:7f[0-9a-f]{2}:[0-9a-f]{1,4}\]$/.test(name)
    || ["0.0.0.0", "[::1]", "::1", "[::]"].includes(name);
}
