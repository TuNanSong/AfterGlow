import { useEffect, useState } from "react";
import type { PulseState } from "../types";
import { cx, nextCheckinDeadline } from "../lib/utils";

// A rounded display is paired with the exact local deadline. Only the last
// minute needs second-level updates. Do not make an idle tab tick at 1 Hz.
export function remainingParts(ms: number, reduce = false) {
  if (!Number.isFinite(ms)) return { big: "—", unit: "待更新" };
  if (ms <= 0) return { big: "到期", unit: "" };
  const unit = ms >= 86400000 ? 86400000 : ms >= 3600000 ? 3600000 : ms >= 60000 || reduce ? 60000 : 1000;
  const label = unit === 86400000 ? "天" : unit === 3600000 ? "小时" : unit === 60000 ? "分" : "秒";
  const count = unit < 60000 || ms < 60000 ? Math.ceil(ms / unit) : Math.round(ms / unit);
  return { big: String(count), unit: label };
}

export function effectiveDeadlineISO(pulse: PulseState): string {
  const normal = nextCheckinDeadline(pulse.last_alive_utc, pulse.heartbeat_interval_sec);
  const normalMs = normal ? Date.parse(normal) : NaN;
  const snoozeMs = pulse.snooze_until_utc ? Date.parse(pulse.snooze_until_utc) : NaN;
  if (Number.isFinite(snoozeMs) && (!Number.isFinite(normalMs) || snoozeMs > normalMs)) {
    return pulse.snooze_until_utc!;
  }
  return normal;
}

export function PulseRing({
  pulse,
  serverTimeUTC,
  pulsing = false,
  hasSnooze = false,
}: {
  pulse: PulseState;
  serverTimeUTC?: string;
  pulsing?: boolean;
  hasSnooze?: boolean;
}) {
  const [tick, setTick] = useState(0);
  const [anchor, setAnchor] = useState<{ serverMs: number; wallMs: number }>(() => {
    const parsed = serverTimeUTC ? Date.parse(serverTimeUTC) : NaN;
    const nowWall = Date.now();
    return { serverMs: Number.isFinite(parsed) ? parsed : nowWall, wallMs: nowWall };
  });

  useEffect(() => {
    const parsed = serverTimeUTC ? Date.parse(serverTimeUTC) : NaN;
    const nowWall = Date.now();
    setAnchor({ serverMs: Number.isFinite(parsed) ? parsed : nowWall, wallMs: nowWall });
  }, [serverTimeUTC]);

  const isHealthy = pulse.status === "ACTIVE";
  const isDanger = ["PAUSED_ANOMALY", "REVIEW_REQUIRED", "RELEASING", "RELEASE_SUBMITTED"].includes(pulse.status);
  const reducedMotion =
    typeof window !== "undefined" &&
    typeof window.matchMedia === "function" &&
    window.matchMedia("(prefers-reduced-motion: reduce)").matches;

  const elapsedSinceAnchor = isHealthy && tick >= 0 ? Math.max(0, Date.now() - anchor.wallMs) : 0;
  const nowMs = anchor.serverMs + elapsedSinceAnchor;

  const deadlineISO = effectiveDeadlineISO(pulse);
  const deadlineMs = deadlineISO ? Date.parse(deadlineISO) : NaN;
  const lastAliveMs = pulse.last_alive_utc ? Date.parse(pulse.last_alive_utc) : NaN;

  const totalWindowMs =
    Number.isFinite(deadlineMs) && Number.isFinite(lastAliveMs) && deadlineMs > lastAliveMs
      ? deadlineMs - lastAliveMs
      : Math.max(1, pulse.heartbeat_interval_sec * 1000);
  const remainingMs = Number.isFinite(deadlineMs) ? Math.max(0, deadlineMs - nowMs) : NaN;
  const secondsVisible = remainingMs < 60000 && !reducedMotion;
  const countdown = isHealthy && remainingMs > 0;
  useEffect(() => {
    if (!countdown) return;
    const tickNow = () => { if (document.visibilityState === "visible") setTick(t => t + 1); };
    const timer = window.setInterval(tickNow, secondsVisible ? 1000 : 15000);
    document.addEventListener("visibilitychange", tickNow);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", tickNow);
    };
  }, [countdown, secondsVisible]);


  const ratio = isHealthy && Number.isFinite(remainingMs)
    ? Math.max(0.24, Math.min(1, remainingMs / totalWindowMs))
    : isDanger
      ? 0.22
      : 0.34;

  const stateNames = {
    UNINITIALIZED: "待设置", ACTIVE: "", WARNING: "已逾期", GRACE: "冷静期",
    VERIFICATION: "核实中", OBJECTION_WINDOW: "异议期", REVIEW_REQUIRED: "待复核",
    PAUSED_ANOMALY: "已暂停", RELEASING: "交付中", RELEASE_SUBMITTED: "已提交",
  } satisfies Record<PulseState["status"], string>;
  const parts = isHealthy ? remainingParts(remainingMs, reducedMotion) : { big: stateNames[pulse.status], unit: "" };
  const date = new Date(deadlineMs);
  const deadline = Number.isFinite(deadlineMs)
    ? (date.getMonth()+1) + " 月 " + date.getDate() + " 日 " + String(date.getHours()).padStart(2,"0") + ":" + String(date.getMinutes()).padStart(2,"0")
    : "";
  const label = isHealthy ? (hasSnooze ? "已延期" : "距下次提醒") : "当前状态";

  const fillGradient = isHealthy
    ? "radial-gradient(ellipse 84% 64% at 50% 98%, rgba(255, 250, 238, 0.96) 0%, rgba(253, 224, 152, 0.62) 40%, transparent 80%), linear-gradient(180deg, rgba(59, 130, 246, 0.22) 0%, rgba(124, 107, 245, 0.24) 38%, rgba(245, 158, 11, 0.40) 76%, rgba(253, 164, 175, 0.42) 100%)"
    : isDanger
      ? "radial-gradient(ellipse 84% 64% at 50% 98%, rgba(255, 245, 245, 0.92) 0%, rgba(252, 165, 165, 0.42) 45%, transparent 80%), linear-gradient(180deg, rgba(185, 28, 28, 0.14) 0%, rgba(220, 38, 38, 0.24) 100%)"
      : "radial-gradient(ellipse 84% 64% at 50% 98%, rgba(255, 250, 238, 0.95) 0%, rgba(253, 210, 128, 0.56) 44%, transparent 80%), linear-gradient(180deg, rgba(217, 132, 42, 0.18) 0%, rgba(217, 119, 6, 0.30) 100%)";

  const isNumericBig = /^\d+$/.test(parts.big);

  return (
    <div className="relative flex w-full flex-col items-center select-none">
      {/* Subtle ambient sunrise aura behind the arch */}
      <div
        aria-hidden="true"
        className="pointer-events-none absolute -top-6 h-[290px] w-full max-w-[420px] rounded-full opacity-70"
        style={{
          background: isHealthy
            ? "radial-gradient(circle at 50% 62%, rgba(248, 206, 136, 0.32), rgba(222, 198, 170, 0.14) 48%, transparent 72%)"
            : isDanger
              ? "radial-gradient(circle at 50% 62%, rgba(248, 113, 113, 0.22), transparent 70%)"
              : "radial-gradient(circle at 50% 62%, rgba(245, 158, 11, 0.24), transparent 70%)",
        }}
      />
      <div
        className={cx(
          "relative z-10 flex h-[242px] w-[190px] flex-col items-center justify-center overflow-hidden rounded-t-[95px] border border-b-0 border-[rgba(20,22,31,0.12)] bg-[#fffefb] shadow-[inset_0_1px_0_rgba(255,255,255,0.95),0_30px_64px_-38px_rgba(36,42,74,0.24)] sm:h-[268px] sm:w-[212px] sm:rounded-t-[106px]",
        )}
      >
        {/* Dynamic dawn-spectrum light column with mist-feathered upper horizon */}
        <div
          aria-hidden="true"
          className={cx(
            "pointer-events-none absolute inset-x-0 bottom-0 transition-[height] duration-[900ms] ease-[cubic-bezier(0.22,1,0.36,1)]",
            pulsing && "arch-pulse-wave",
          )}
          style={{
            height: `${Math.round(ratio * 100)}%`,
            background: fillGradient,
            WebkitMaskImage: ratio < 0.96 ? "linear-gradient(to bottom, transparent 0%, black 22%)" : undefined,
            maskImage: ratio < 0.96 ? "linear-gradient(to bottom, transparent 0%, black 22%)" : undefined,
          }}
        />
        {/* Recessed architectural inner archway rim */}
        <div
          aria-hidden="true"
          className="pointer-events-none absolute inset-[6px] bottom-0 rounded-t-[89px] border border-b-0 border-[rgba(20,22,31,0.08)] sm:rounded-t-[100px]"
        />
        <div className="relative z-10 flex flex-col items-center px-2 pt-4 text-center" role="timer" aria-live="off">
          <span className="text-[13px] font-medium tracking-[0.06em] text-[#393c4a]">{label}</span>
          <div className="mt-2.5 flex items-baseline gap-1 text-[#14161f]">
            <span className={cx("tabular-nums", isNumericBig ? "font-brand text-[64px] leading-none tracking-[-0.035em] sm:text-[74px]" : "font-serif-cn text-[34px] font-medium sm:text-[38px]")}>{parts.big}</span>
            {parts.unit && <span className="text-[15px] font-medium">{parts.unit}</span>}
          </div>
          {isHealthy && deadline && <time dateTime={deadlineISO} className="mt-3 text-[12.5px] tabular-nums text-[#393c4a]">{deadline}</time>}
        </div>
      </div>
      {/* Signature Horizon Hairline with warm sunrise center spill */}
      <div className="relative z-10 flex w-full max-w-[580px] flex-col items-center">
        <div
          aria-hidden="true"
          className="h-px w-full"
          style={{
            background:
              "linear-gradient(90deg, transparent 0%, rgba(20, 22, 31, 0.22) 20%, rgba(200, 109, 45, 0.36) 50%, rgba(20, 22, 31, 0.22) 80%, transparent 100%)",
          }}
        />
        <div
          aria-hidden="true"
          className={cx(
            "h-4 w-[240px] opacity-45 blur-md",
            pulsing && "horizon-warm-bloom",
          )}
          style={{
            background: isHealthy
              ? "radial-gradient(ellipse at 50% 0%, rgba(251, 191, 96, 0.55), transparent 72%)"
              : "radial-gradient(ellipse at 50% 0%, rgba(217, 119, 6, 0.35), transparent 72%)",
          }}
        />
      </div>
    </div>
  );
}
