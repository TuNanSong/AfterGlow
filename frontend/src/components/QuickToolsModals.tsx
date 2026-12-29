import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { Link } from "react-router-dom";
import { isDeviceLocal } from "../lib/handoff";
import { CalendarPlus, Plane, QrCode, Smartphone, X } from "lucide-react";
import { api, saveBlob } from "../lib/api";
import { buildCheckinCalendarICS } from "../lib/calendarIcs";
import { createIdempotencyKey, errorMessage, formatDate, nextCheckinDeadline } from "../lib/utils";
import type { PulseState } from "../types";
import { useAuth } from "./AuthContext";
import { useToast } from "./Toast";
import { Badge, Button, Field, Modal, Notice, SecretDisplay } from "./ui";

export function QuickCheckinQRModal({
  open,
  onClose,
  pulse,
}: {
  open: boolean;
  onClose: () => void;
  pulse: PulseState;
}) {
  const { profile, bootstrap } = useAuth();
  const { toast } = useToast();
  const [qrDataUrl, setQrDataUrl] = useState("");
  const checkinUrl = typeof window !== "undefined" ? new URL("/quick-checkin", window.location.origin).toString() : "";
  const sameDevice = typeof window === "undefined" || isDeviceLocal(window.location.hostname);
  const [qrFailed, setQrFailed] = useState(false);
  const passkeyReady = Boolean(bootstrap?.passkey_available);

  useEffect(() => {
    setQrDataUrl("");
    setQrFailed(false);
    if (!open || !passkeyReady || !checkinUrl || sameDevice) return;
    let alive = true;
    import("qrcode").then(({ default: QRCode }) => QRCode.toDataURL(checkinUrl, {
      errorCorrectionLevel: "M",
      margin: 2,
      width: 320,
      color: { dark: "#171923", light: "#ffffff" },
    }))
      .then((url) => { if (alive) setQrDataUrl(url); })
      .catch(() => { if (alive) setQrFailed(true); });
    return () => { alive = false; };
  }, [open, checkinUrl, sameDevice, passkeyReady]);

  function downloadCalendar() {
    const ics = buildCheckinCalendarICS({
      ownerName: profile?.display_name ?? "本人",
      checkinUrl: passkeyReady ? checkinUrl : new URL("/", window.location.origin).toString(),
      lastAliveUTC: pulse.last_alive_utc,
      heartbeatIntervalSec: pulse.heartbeat_interval_sec,
      snoozeUntilUTC: pulse.snooze_until_utc,
    });
    saveBlob(ics, "AfterGlow-平安签到提醒.ics", "text/calendar;charset=utf-8");
    toast("日历文件已生成");
  }

  return (
    <Modal
      open={open}
      onClose={onClose}
      title="快速报平安"
    >
      <div className="space-y-4">
        {passkeyReady ? (
          <div className="flex flex-col items-center rounded-[10px] border border-black/10 bg-[#f2ede4]/65 p-5 text-center">
          {sameDevice || qrFailed ? (
            <p className="text-[13px] text-[#4a4e5c]">{sameDevice ? "本机地址仅限这台设备使用。" : "二维码生成失败，请复制下方网址。"}</p>
          ) : <>
          <div className="rounded-[10px] border border-[var(--color-border,rgba(20,22,31,0.11))] bg-white p-3 shadow-xs">
            {qrDataUrl ? (
              <img src={qrDataUrl} alt="快速报平安二维码" className="h-44 w-44" />
            ) : (
              <div className="flex h-44 w-44 items-center justify-center text-xs text-[var(--color-ink-muted,#646875)]">
                <QrCode size={22} className="animate-pulse" />
              </div>
            )}
          </div>
          <div className="mt-3 flex items-center gap-1.5 text-xs font-semibold text-[var(--color-ink,#14161f)]">
            <Smartphone size={14} className="text-[var(--color-ink,#14161f)]" />用手机相机扫码
          </div>
          </>}
          <Link
            to="/quick-checkin"
            onClick={onClose}
            className="mt-3 inline-flex min-h-11 items-center gap-1 text-sm font-medium text-[var(--color-ink,#14161f)] underline underline-offset-4 hover:opacity-80"
          >
            打开快速报平安 →
          </Link>
          </div>
        ) : (
          <div className="rounded-[10px] border border-black/10 px-4 py-3">
            <p className="text-sm text-[#4a4e5c]">绑定通行密钥后，可免登录报平安。</p>
            <Link to="/settings#passkey" onClick={onClose} className="mt-1 inline-flex min-h-11 items-center text-sm font-medium underline underline-offset-4">绑定通行密钥</Link>
          </div>
        )}
        {passkeyReady && !sameDevice && <SecretDisplay label="快捷网址" value={checkinUrl} />}

        <div className="rounded-[10px] border border-[var(--color-border-strong,rgba(20,22,31,0.2))] bg-[var(--color-surface-subtle,#f2ede4)]/60 p-4">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="min-w-0 flex-1">
              <div className="text-xs font-semibold text-[var(--color-ink,#14161f)]">日历提醒</div>
              <div className="mt-0.5 text-[11px] leading-5 text-[var(--color-ink-secondary,#4a4e5c)]">
                {sameDevice && "本机地址仅限此设备。"}按周期提前提醒，延期后请重新导入。
              </div>
            </div>
            <Button size="sm" onClick={downloadCalendar} disabled={pulse.status !== "ACTIVE" || pulse.heartbeat_interval_sec < 3600}>
              <CalendarPlus size={14} />导出 .ics
            </Button>
          </div>
          {pulse.status !== "ACTIVE" ? <p className="mt-1 text-xs text-[#8c4516]">请先恢复正常守护。</p> : pulse.heartbeat_interval_sec < 3600 && <p className="mt-1 text-xs text-[#8c4516]">周期不足一小时，暂不支持日历提醒。</p>}
        </div>
      </div>
    </Modal>
  );
}

const SNOOZE_PRESETS = [
  { days: 7, label: "+7 天", desc: "短途出差 / 露营" },
  { days: 14, label: "+14 天", desc: "长途旅行 / 休假" },
  { days: 30, label: "+30 天", desc: "深度离线 / 休养" },
];

export function TravelSnoozeModal({
  open,
  onClose,
  pulse,
  serverTimeUTC,
  onUpdated,
}: {
  open: boolean;
  onClose: () => void;
  pulse: PulseState;
  serverTimeUTC?: string;
  onUpdated: (updated: PulseState) => void;
}) {
  const { toast } = useToast();
  const [days, setDays] = useState("14");
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (open) {
      setDays("14");
      setReason(pulse.snooze_reason || "");
      setError("");
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  const rawNum = Number(days);
  const daysValid = Number.isInteger(rawNum) && rawNum >= 1 && rawNum <= 60;
  const serverNowMs = serverTimeUTC && Number.isFinite(Date.parse(serverTimeUTC)) ? Date.parse(serverTimeUTC) : Date.now();
  const normalDeadlineStr = nextCheckinDeadline(pulse.last_alive_utc, pulse.heartbeat_interval_sec);
  const normalMs = normalDeadlineStr ? Date.parse(normalDeadlineStr) : NaN;
  const existingSnoozeMs = pulse.snooze_until_utc ? Date.parse(pulse.snooze_until_utc) : NaN;
  let baseMs = serverNowMs;
  if (Number.isFinite(normalMs) && normalMs > baseMs) baseMs = normalMs;
  if (Number.isFinite(existingSnoozeMs) && existingSnoozeMs > baseMs) baseMs = existingSnoozeMs;
  const maxCapMs = serverNowMs + (pulse.heartbeat_interval_sec + 60 * 86400) * 1000;
  const targetMs = daysValid ? Math.min(baseMs + rawNum * 86400 * 1000, maxCapMs) : NaN;
  const previewDeadline = Number.isFinite(targetMs) ? new Date(targetMs).toISOString() : "";
  const hasActiveSnooze = Boolean(Number.isFinite(existingSnoozeMs) && existingSnoozeMs > serverNowMs);

  const snoozeIdemKeyRef = useRef<string | null>(null);

  async function submit(event: FormEvent) {
    event.preventDefault();
    const n = Number(days);
    if (!Number.isInteger(n) || n < 1 || n > 60) {
      return setError("延期天数须为 1 至 60 之间的整数");
    }
    const idemKey = snoozeIdemKeyRef.current ?? (snoozeIdemKeyRef.current = createIdempotencyKey("snz"));
    setBusy(true);
    setError("");
    try {
      const updated = await api<PulseState>("/api/v1/pulse/snooze", {
        method: "POST",
        idempotencyKey: idemKey,
        body: JSON.stringify({ extra_days: n, reason: reason.trim() }),
      });
      snoozeIdemKeyRef.current = null;
      onUpdated(updated);
      toast(`已延期至 ${formatDate(updated.snooze_until_utc, false)}`);
      onClose();
    } catch (reasonErr) {
      setError(errorMessage(reasonErr));
    } finally {
      setBusy(false);
    }
  }

  async function clearSnooze() {
    setBusy(true);
    setError("");
    try {
      const updated = await api<PulseState>("/api/v1/pulse/snooze", { method: "DELETE" });
      onUpdated(updated);
      toast("已取消延期");
      onClose();
    } catch (reasonErr) {
      setError(errorMessage(reasonErr));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Modal
      open={open}
      onClose={() => { if (!busy) onClose(); }}
      title="行程延期"
      description="报平安后恢复原周期。"
    >
      <form onSubmit={submit} className="space-y-4">
        {hasActiveSnooze && (
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-[8px] border border-[var(--color-warm-border,#eed7be)] bg-[var(--color-warm-soft,#fbf2e8)] px-3.5 py-3 text-xs text-[var(--color-warm-text,#8c4516)]">
            <div>
              <div className="font-semibold">已延期至 {formatDate(pulse.snooze_until_utc)}</div>
              {pulse.snooze_reason && <div className="mt-0.5 opacity-85">备注：{pulse.snooze_reason}</div>}
            </div>
            <Button type="button" size="sm" variant="secondary" loading={busy} onClick={() => void clearSnooze()}>
              <X size={13} />取消延期
            </Button>
          </div>
        )}

        <div className="grid grid-cols-3 gap-2">
          {SNOOZE_PRESETS.map((p) => (
            <button
              key={p.days}
              type="button"
              onClick={() => setDays(String(p.days))}
              className={`rounded-[8px] border px-3 py-2.5 text-left transition ${
                Number(days) === p.days
                  ? "border-[var(--color-ink,#14161f)] bg-[var(--color-surface-subtle,#f2ede4)] text-[var(--color-ink,#14161f)]"
                  : "border-[var(--color-border,rgba(20,22,31,0.11))] bg-[#fffefb] text-[var(--color-ink-secondary,#4a4e5c)] hover:border-[rgba(20,22,31,0.28)]"
              }`}
            >
              <div className="text-sm font-semibold">{p.label}</div>
              <div className="mt-0.5 text-[11px] opacity-80">{p.desc}</div>
            </button>
          ))}
        </div>

        <div className="grid gap-3 sm:grid-cols-[120px_1fr]">
          <Field label="延长天数" hint="1 ~ 60 天" required>
            <input
              className="input mono"
              type="number"
              min={1}
              max={60}
              value={days}
              onChange={(e) => setDays(e.target.value)}
              required
            />
          </Field>
          <Field label="备注（可选）">
            <input
              className="input"
              maxLength={80}
              value={reason}
              onChange={(e) => setReason(e.target.value)}
              placeholder="例如，出差"
            />
          </Field>
        </div>

        <div className="flex flex-wrap items-center justify-between gap-2 rounded-[8px] border border-[var(--color-border,rgba(20,22,31,0.11))] bg-[var(--color-surface-subtle,#f2ede4)]/65 px-4 py-3 text-xs">
          <span className="text-[var(--color-ink-secondary,#4a4e5c)]">下次提醒</span>
          {previewDeadline ? (
            <Badge tone="ink">{formatDate(previewDeadline)}</Badge>
          ) : (
            <Badge tone="red">请输入 1~60 的整数天数</Badge>
          )}
        </div>

        {error && <Notice tone="red">{error}</Notice>}

        <div className="flex justify-end gap-2 pt-1">
          <Button type="button" variant="secondary" disabled={busy} onClick={onClose}>取消</Button>
          <Button type="submit" loading={busy} disabled={pulse.status !== "ACTIVE" || !daysValid}>
            <Plane size={14} />{hasActiveSnooze ? "继续延期" : "确认延期"}
          </Button>
        </div>
      </form>
    </Modal>
  );
}
