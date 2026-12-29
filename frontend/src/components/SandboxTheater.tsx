import { useEffect, useState } from "react";
import type { ReactNode } from "react";
import { CheckCircle2, Clock3, ExternalLink, Play, RotateCcw, ShieldCheck } from "lucide-react";
import { api } from "../lib/api";
import { errorMessage, pulseLabels } from "../lib/utils";
import type { DebugMail, PublicReleaseSimulationResult, PulseOverview, PulseState } from "../types";
import { Badge, Button, Modal, Notice } from "./ui";
import { effectiveDeadlineISO } from "./PulseRing";
import { canCheckInAfterReset, resetDebugClock, resetLabel } from "./debugClock";
import { useToast } from "./Toast";

function Step({ number, title, done, children }: {
  number: number;
  title: string;
  done: boolean;
  children: ReactNode;
}) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 py-3">
      <div className="flex items-center gap-2.5 text-[13px] font-medium text-[#14161f]">
        {done
          ? <CheckCircle2 size={20} className="text-[#1e5f42]" aria-label="已完成" />
          : <span className="tabular-nums text-center text-xs text-[#646875] w-5">{number}</span>}
        {title}
      </div>
      {children}
    </div>
  );
}

export function SandboxTheaterModal({
  open,
  onClose,
  onStateChanged,
}: {
  open: boolean;
  onClose: () => void;
  onStateChanged: () => void;
}) {
  const { toast } = useToast();
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [lastPulse, setLastPulse] = useState<PulseState | null>(null);
  const [mails, setMails] = useState<DebugMail[]>([]);
  const [pubSim, setPubSim] = useState<PublicReleaseSimulationResult | null>(null);
  const [clockDirty, setClockDirty] = useState(false);
  const [confirmCloseDirty, setConfirmCloseDirty] = useState(false);
  const [warningSeen, setWarningSeen] = useState(false);
  const [checkedIn, setCheckedIn] = useState(false);
  const [resetDone, setResetDone] = useState(false);
  const [progress, setProgress] = useState("");
  const disabled = Boolean(busy) || !lastPulse;
  const canCheckIn = canCheckInAfterReset(lastPulse?.status);

  useEffect(() => {
    if (!open) return;
    let active = true;
    setLastPulse(null);
    setClockDirty(false);
    setWarningSeen(false);
    setCheckedIn(false);
    setResetDone(false);
    setError("");
    setMails([]);
    setPubSim(null);
    setConfirmCloseDirty(false);
    api<PulseOverview>("/api/v1/pulse/status")
      .then((overview) => {
        if (!active) return;
        if (!overview.debug_mode) throw new Error("调试模式未开启。");
        setLastPulse(overview.pulse);
        setWarningSeen(overview.pulse.status === "WARNING");
        setClockDirty(Boolean(overview.clock_offset_sec));
      })
      .catch((reason) => { if (active) setError(errorMessage(reason)); });
    return () => { active = false; };
  }, [open]);

  async function runStep1Warning() {
    setBusy("step1");
    setError("");
    setConfirmCloseDirty(false);
    try {
      const overview = await api<PulseOverview>("/api/v1/pulse/status");
      if (!overview.debug_mode) throw new Error("调试模式未开启。");
      let pulse = overview.pulse;
      setLastPulse(pulse);
      if (pulse.status !== "ACTIVE") throw new Error("请先报平安，再开始演练。");
      const now = Date.parse(overview.server_time_utc);
      const due = Date.parse(effectiveDeadlineISO(pulse));
      const remaining = Math.max(1, Math.ceil((due - now) / 1000) + 1);
      // Each request supports 200 ticks. A larger tick triggers the downtime
      // guard, so split the request instead of stretching the tick interval.
      const step = Math.floor(Math.min(pulse.max_tick_gap_sec, pulse.max_clock_jump_sec) * 0.95);
      if (!Number.isFinite(remaining) || !Number.isFinite(step) || step < 1) throw new Error("无法确认截止时间，请核对签到周期。");
      if (remaining > 365 * 86400) throw new Error("截止时间超过一年，请先选用短周期测试。");
      setResetDone(false);
      setCheckedIn(false);
      setWarningSeen(false);
      setMails([]);
      setPubSim(null);
      const batch = step * 180;
      for (let elapsed = 0; elapsed < remaining && pulse.status === "ACTIVE"; elapsed += batch) {
        const seconds = Math.min(batch, remaining - elapsed);
        setProgress(`${Math.floor(elapsed / batch) + 1} / ${Math.ceil(remaining / batch)}`);
        setClockDirty(true);
        const result = await api<{ pulse: PulseState }>("/api/v1/debug/advance-clock", {
          method: "POST",
          body: JSON.stringify({ seconds, auto_step_sec: Math.min(step, seconds) }),
        });
        pulse = result.pulse;
        setLastPulse(pulse);
      }
      if (pulse.status === "ACTIVE") {
        const result = await api<{ pulse: PulseState }>("/api/v1/debug/tick", { method: "POST" });
        pulse = result.pulse;
        setLastPulse(pulse);
      }
      if (pulse.status !== "WARNING") {
        throw new Error(`当前为「${pulseLabels[pulse.status]}」，未进入预警。请归零后重试。`);
      }
      setWarningSeen(true);
      const inbox = await api<DebugMail[]>("/api/v1/debug/mailbox");
      setMails((inbox ?? []).filter((mail) => Date.parse(mail.received_utc) >= Date.parse(pulse.stage_entered_utc)).slice(0, 3));
    } catch (reason) {
      setError(errorMessage(reason));
    } finally {
      setProgress("");
      setBusy("");
      onStateChanged();
    }
  }

  async function runStep2Checkin() {
    setBusy("step2");
    setError("");
    setConfirmCloseDirty(false);
    try {
      const updated = await api<PulseState>("/api/v1/pulse/checkin", { method: "POST" });
      setLastPulse(updated);
      if (updated.status !== "ACTIVE") throw new Error(`签到后仍处于「${pulseLabels[updated.status]}」。`);
      setCheckedIn(true);
      onStateChanged();
      toast("已报平安");
    } catch (reason) {
      setError(errorMessage(reason));
    } finally {
      setBusy("");
    }
  }

  async function runStep3PublicPreview() {
    setBusy("step3");
    setError("");
    setConfirmCloseDirty(false);
    setPubSim(null);
    try {
      setPubSim(await api<PublicReleaseSimulationResult>("/api/v1/debug/simulate-public-release", {
        method: "POST",
        body: JSON.stringify({ dry_run: true }),
      }));
    } catch (reason) {
      setError(errorMessage(reason));
    } finally {
      setBusy("");
    }
  }

  async function runStep4Reset(): Promise<boolean> {
    if (!lastPulse || busy || !clockDirty) return false;
    setBusy("step4");
    setError("");
    try {
      const result = await resetDebugClock(lastPulse.status);
      setClockDirty(false);
      setConfirmCloseDirty(false);
      if (result.kind === "incomplete") {
        setError(result.message);
        return false;
      }
      if (result.pulse) setLastPulse(result.pulse);
      setResetDone(true);
      toast(result.message);
      return true;
    } catch (reason) {
      setError(errorMessage(reason));
      return false;
    } finally {
      setBusy("");
      onStateChanged();
    }
  }

  function requestClose() {
    if (busy) return;
    if (clockDirty && !confirmCloseDirty) {
      setConfirmCloseDirty(true);
      return;
    }
    setConfirmCloseDirty(false);
    onClose();
  }

  return (
    <Modal
      open={open}
      onClose={requestClose}
      medium
      title="演练沙箱"
      description="仅限测试库，会写入记录。"
      footer={
        <div className="space-y-2">
          {clockDirty && (
            <p role="status" className="text-xs leading-5 text-[#8c4516]">
              {confirmCloseDirty ? "直接关闭将保留快进时间。" : "时钟已快进。"}
              {canCheckIn ? "归零会同时签到，保留演练记录。" : "仅归零时钟，当前状态不变。"}
            </p>
          )}
          <div className="flex flex-wrap items-center justify-end gap-2">
            {clockDirty && (
              <Button size="sm" onClick={() => void runStep4Reset().then((ok) => { if (ok) onClose(); })} disabled={disabled}>
                归零并关闭
              </Button>
            )}
            <Button size="sm" variant="secondary" onClick={requestClose} disabled={Boolean(busy)}>
              {confirmCloseDirty ? "仍要关闭" : "关闭演练"}
            </Button>
          </div>
        </div>
      }
    >
      <div className="flex flex-wrap items-center justify-between gap-2 pb-3 text-xs text-[#646875]" role="status">
        <span>{progress ? `正在快进 ${progress}` : "当前状态"}</span>
        {lastPulse && <Badge tone={lastPulse.status === "ACTIVE" ? "green" : "amber"}>{pulseLabels[lastPulse.status]}</Badge>}
      </div>
      <div className="grid gap-1 [&>div]:rounded-[10px] [&>div]:px-3 [&>div:nth-child(odd)]:bg-[var(--paper)]">
        <Step number={1} title="超时预警" done={warningSeen}>
          <Button size="sm" onClick={() => void runStep1Warning()} loading={busy === "step1"} disabled={disabled || lastPulse?.status !== "ACTIVE" || clockDirty}>
            <Clock3 size={13} />快进至预警
          </Button>
        </Step>
        {mails.length > 0 && (
          <div className="space-y-1 py-2 text-xs leading-5 text-[#4a4e5c]">
            {mails.map((m) => <p key={m.id} className="[overflow-wrap:anywhere]">{m.subject} · {m.to_email}</p>)}
          </div>
        )}
        <Step number={2} title="撤回预警" done={checkedIn}>
          <Button size="sm" variant="success" onClick={() => void runStep2Checkin()} loading={busy === "step2"} disabled={disabled || !canCheckIn || lastPulse?.status === "ACTIVE"}>
            <ShieldCheck size={13} />报平安
          </Button>
        </Step>
        <Step number={3} title="公开纪念页" done={Boolean(pubSim)}>
          <Button size="sm" variant="secondary" onClick={() => void runStep3PublicPreview()} loading={busy === "step3"} disabled={disabled}>
            <Play size={13} />运行预演
          </Button>
        </Step>
        {pubSim && (
          <div className="flex flex-wrap items-center justify-between gap-2 py-2 text-xs leading-5 text-[#4a4e5c]">
            <span>已排期 {pubSim.posts?.length ?? 0} 篇 · 同步任务 {pubSim.external_jobs_queued ?? 0} 项</span>
            <a href="/api/v1/public-posts/memorial-preview" target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 font-medium text-[#14161f] hover:underline">
              查看纪念页 <ExternalLink size={12} />
            </a>
          </div>
        )}
        <Step number={4} title="结束演练" done={resetDone}>
          <Button size="sm" variant="secondary" onClick={() => void runStep4Reset()} loading={busy === "step4"} disabled={disabled || !clockDirty}>
            <RotateCcw size={13} />{resetLabel(lastPulse?.status)}
          </Button>
        </Step>
      </div>
      {error && <Notice tone="red">{error}</Notice>}
    </Modal>
  );
}
