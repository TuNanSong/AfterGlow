import { presentHealthItem } from "../lib/healthReport";
import { useEffect, useState } from "react";
import type { FormEvent } from "react";
import { Link, useOutletContext } from "react-router-dom";
import {
  Activity,
  ArrowUpRight,
  Check,
  FlaskConical,
  ShieldAlert,
  ShieldCheck,
} from "lucide-react";
import { api, downloadFile } from "../lib/api";
import {
  cx,
  errorMessage,
  formatDate,
  formatDuration,
  formatHumanTime,
  pulseLabels,
  useAsyncData,
} from "../lib/utils";
import type { HealthReport, PulseOverview, PulseState, PulseStatus } from "../types";
import { useAuth } from "../components/AuthContext";
import { BackupVerifierModal } from "../components/BackupVerifierModal";
import { PulseRing } from "../components/PulseRing";
import { deliveryStages } from "../lib/handoff";
import { activeTravelUntil, isRecentCheckin } from "../lib/useOwnerCheckin";
import type { OwnerCheckin } from "../lib/useOwnerCheckin";
import "./dashboard.css";
import { HandoffGuide } from "../components/HandoffGuide";
import { QuickCheckinQRModal, TravelSnoozeModal } from "../components/QuickToolsModals";
import { SandboxTheaterModal } from "../components/SandboxTheater";
import { useToast } from "../components/Toast";
import {
  Badge,
  Button,
  Card,
  Disclosure,
  ErrorState,
  Field,
  Loading,
  Modal,
  Notice,
  StatusDot,
} from "../components/ui";

const stageDescriptions: Record<PulseStatus, string> = {
  UNINITIALIZED: "完成设置后开始按周期守望。",
  ACTIVE: "等待下次确认。",
  WARNING: "已过提醒时间。现在报平安，重新计时。",
  GRACE: "报平安可结束冷静期。",
  VERIFICATION: "正在请见证人核实。现在报平安可以中止交接。",
  OBJECTION_WINDOW: "请尽快报平安，停止交付。",
  REVIEW_REQUIRED: "存在争议或异常，已转入人工复核，不会自动交付。",
  RELEASING: "正在按既定心愿寄出，无法撤回。",
  RELEASE_SUBMITTED: "交付已提交，请逐项核对结果。",
  PAUSED_ANOMALY: "检测到异常，自动流程已暂停，核查后可恢复。",
};

interface ConsoleOutletContext {
  refreshOverview: () => Promise<void>;
  overview: PulseOverview | null;
  overviewError: string;
  applyPulse: (pulse: PulseState) => void;
  checkin: OwnerCheckin;
  requestCheckin: () => void;
}

function getTimeGreeting(name?: string) {
  const hour = new Date().getHours();
  const base =
    hour < 5 ? "夜深了" : hour < 11 ? "早上好" : hour < 14 ? "中午好" : hour < 18 ? "下午好" : hour < 20 ? "傍晚好" : "晚上好";
  const trimmed = name?.trim();
  return trimmed ? `${base}，${trimmed}` : base;
}

function aliveSourceLabel(source: string) {
  if (!source) return "暂无记录";
  if (source.startsWith("passive:")) return `自动报平安 · ${source.slice("passive:".length)}`;
  const labels: Record<string, string> = {
    web_console: "网页确认",
    owner_setup: "初始设置",
    quick_checkin_link: "快捷链接",
    passkey_biometric: "触控ID / 面容ID",
    kill_switch: "紧急撤回",
    anomaly_resolve: "异常解除",
  };
  return labels[source] ?? source;
}

function healthTone(status: HealthReport["overall_status"]): "green" | "amber" | "red" {
  if (status === "HEALTHY") return "green";
  if (status === "DEGRADED") return "amber";
  return "red";
}

function healthLabel(status: HealthReport["overall_status"]) {
  return status === "HEALTHY" ? "正常" : status === "DEGRADED" ? "需关注" : "异常";
}

function healthItemLabel(status: HealthReport["items"][number]["status"]) {
  return status === "OK" ? "正常" : status === "WARN" ? "注意" : "失败";
}

export default function Dashboard() {
  const { toast } = useToast();
  const { bootstrap, profile } = useAuth();
  const { overview: data, overviewError, refreshOverview, applyPulse: applyUpdatedPulse, checkin, requestCheckin } = useOutletContext<ConsoleOutletContext>();
  const health = useAsyncData(signal => api<HealthReport[]>("/api/v1/health/reports", { signal }));

  const [archPulsing, setArchPulsing] = useState(false);
  const [resolutionNote, setResolutionNote] = useState("");
  const [resolving, setResolving] = useState(false);
  const [resolveError, setResolveError] = useState("");
  const [downloading, setDownloading] = useState(false);
  const [downloadError, setDownloadError] = useState("");
  const [selectedReport, setSelectedReport] = useState<HealthReport | null>(null);
  const [theaterOpen, setTheaterOpen] = useState(false);
  const [qrModalOpen, setQrModalOpen] = useState(false);
  const [snoozeModalOpen, setSnoozeModalOpen] = useState(false);
  const [verifyBackupOpen, setVerifyBackupOpen] = useState(false);

  function refreshAll() {
    health.reload();
    void refreshOverview();
  }

  useEffect(() => {
    if (!checkin.receipt) {
      setArchPulsing(false);
      return;
    }
    setResolutionNote("");
    setArchPulsing(true);
    const end = window.setTimeout(() => setArchPulsing(false), 1400);
    return () => window.clearTimeout(end);
  }, [checkin.receipt]);

  async function resolveAnomaly(event: FormEvent) {
    event.preventDefault();
    const trimmed = resolutionNote.trim();
    if (!trimmed) return setResolveError("请填写排查处理说明");
    if (new TextEncoder().encode(trimmed).length > 512) return setResolveError("说明请控制在 170 字以内");
    setResolving(true);
    setResolveError("");
    try {
      const updated = await api<PulseState>("/api/v1/pulse/anomaly-resolve", {
        method: "POST",
        body: JSON.stringify({ resolution_note: trimmed }),
      });
      applyUpdatedPulse(updated);
      setResolutionNote("");
      toast("已解除异常暂停");
    } catch (reason) {
      const message = errorMessage(reason);
      setResolveError(message);
      toast(message, "error");
    } finally {
      setResolving(false);
    }
  }

  async function downloadDecryptor() {
    setDownloading(true);
    setDownloadError("");
    try {
      await downloadFile("/api/v1/vault/offline-decryptor?download=1", "afterglow-decrypt.html");
      toast("已请求下载解密器");
    } catch (reason) {
      const message = errorMessage(reason);
      setDownloadError(message);
      toast(message, "error");
    } finally {
      setDownloading(false);
    }
  }

  const pulse = data?.pulse;
  const mainStages = deliveryStages(pulse);
  const currentIndex = pulse
    ? pulse.status === "REVIEW_REQUIRED"
      ? mainStages.indexOf("VERIFICATION")
      : pulse.status === "PAUSED_ANOMALY"
        ? Math.max(0, mainStages.indexOf("WARNING"))
        : mainStages.indexOf(pulse.status)
    : -1;
  const recent = Boolean(checkin.receipt || (!overviewError && !checkin.error && pulse && data && isRecentCheckin(pulse, data.server_time_utc)));
  const serverNowMs =
    data?.server_time_utc && Number.isFinite(Date.parse(data.server_time_utc))
      ? Date.parse(data.server_time_utc)
      : Date.now();
  const snoozeUntilMs = pulse?.snooze_until_utc ? Date.parse(pulse.snooze_until_utc) : NaN;
  const hasActiveSnooze = Boolean(activeTravelUntil(pulse, data?.server_time_utc));

  useEffect(() => {
    if (!hasActiveSnooze || !Number.isFinite(snoozeUntilMs)) return;
    const delay = snoozeUntilMs - serverNowMs + 1500;
    if (delay <= 0 || delay > 2147483000) return;
    const id = window.setTimeout(() => {
      void refreshOverview();
    }, delay);
    return () => window.clearTimeout(id);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [hasActiveSnooze, snoozeUntilMs, serverNowMs, refreshOverview]);

  const checkinLabel = pulse?.status === "ACTIVE" ? (recent && !hasActiveSnooze ? "再次报平安" : "报平安") :
    pulse?.status === "WARNING" || pulse?.status === "GRACE" ? "立即报平安" : "报平安并撤回";
  const reports = health.data ?? [];
  const decryptorHash = bootstrap?.offline_decryptor_sha256;
  return (
    <div className="page-enter daily-page">
      {!overviewError && !data && <Loading />}
      {overviewError && <ErrorState message={data ? overviewError : "无法加载最新状态"} retry={refreshAll} />}

      {data && pulse && (
        <>
          {/* Anomaly pause gate (only when needed) */}
          {pulse.status === "PAUSED_ANOMALY" && (
            <Card className="mb-8 border-[#efc7c5] bg-[#fdf1f0]/60">
              <div className="grid gap-6 lg:grid-cols-2">
                <div className="space-y-3">
                  <div className="flex items-center gap-2.5 text-[#9f2a26]">
                    <ShieldAlert size={19} />
                    <h2 className="font-serif-cn text-[18px] font-medium">系统已安全暂停</h2>
                  </div>
                  <p className="text-xs leading-6 text-[#4a4e5c]">
                    自动流程已暂停，核查原因并说明后即可恢复正常运行。
                  </p>
                  <div className="rounded-[8px] border border-[#efc7c5] bg-[#fffefb] px-3.5 py-2.5 text-xs">
                    <div className="font-medium text-[#9f2a26]">暂停原因</div>
                    <code className="mono mt-1 block break-words text-[#4a4e5c]">
                      {pulse.anomaly_reason || "请前往安全体检页查看日志"}
                    </code>
                  </div>
                </div>
                <form onSubmit={resolveAnomaly} className="space-y-3">
                  <Field label="排查与处理说明" required>
                    <textarea
                      className="input min-h-24"
                      value={resolutionNote}
                      onChange={(event) => setResolutionNote(event.target.value)}
                      maxLength={170}
                      placeholder="简述已确认的原因与处理结果（最多 170 字）"
                      required
                    />
                  </Field>
                  {resolveError && <ErrorState message={resolveError} />}
                  <Button type="submit" variant="danger" loading={resolving}>
                    <ShieldCheck size={15} />
                    解除暂停并恢复正常
                  </Button>
                </form>
              </div>
            </Card>
          )}

          <div className={cx("daily-spread", pulse.status !== "ACTIVE" && "daily-priority")}>
            <section className={cx("daily-moment", pulse.status === "ACTIVE" && !hasActiveSnooze && "daily-normal")} aria-labelledby="daily-greeting">
              <PulseRing
                pulse={pulse}
                serverTimeUTC={data.server_time_utc}
                pulsing={archPulsing}
                hasSnooze={hasActiveSnooze}
              />

              <div className="daily-note">
                <h1 id="daily-greeting" className="font-serif-cn">
                  {getTimeGreeting(profile?.display_name)}
                </h1>

                {(hasActiveSnooze || pulse.status !== "ACTIVE") && (
                  <p className="daily-urgency">
                    {hasActiveSnooze && pulse.status === "ACTIVE"
                      ? "延期至 " + formatDate(pulse.snooze_until_utc, false) + (pulse.snooze_reason ? " · " + pulse.snooze_reason : "")
                      : stageDescriptions[pulse.status]}
                  </p>
                )}

                <div className="daily-record" role="status" aria-atomic="true">
                  {recent && !hasActiveSnooze ? (
                    <p className="daily-receipt">
                      <Check size={17} strokeWidth={1.9} aria-hidden="true" />
                      <time dateTime={pulse.last_alive_utc} title={aliveSourceLabel(pulse.last_alive_source)}>
                        {formatHumanTime(pulse.last_alive_utc, data.server_time_utc)} 已报平安
                      </time>
                    </p>
                  ) : (
                    <p>
                      {(overviewError || checkin.error) && "上次记录 "}
                      <time dateTime={pulse.last_alive_utc}>{formatHumanTime(pulse.last_alive_utc, data.server_time_utc)}</time>
                      {" "}{pulse.last_alive_source === "owner_setup" ? "开始守望" : aliveSourceLabel(pulse.last_alive_source)}
                    </p>
                  )}
                  {checkin.error && !overviewError && <p className="daily-unconfirmed">{checkin.error}</p>}
                  {pulse.status === "ACTIVE" && !hasActiveSnooze && !recent && !overviewError && !checkin.error && (
                    <p>每 {formatDuration(pulse.heartbeat_interval_sec)} 提醒一次</p>
                  )}
                </div>

                {pulse.status === "RELEASING" || pulse.status === "RELEASE_SUBMITTED" ? (
                  <Link to="/settings?tab=security&section=outbox" className="mt-5 mb-4 inline-flex min-h-12 items-center rounded-[var(--radius-control)] bg-[#14161f] px-6 text-[15px] font-medium text-white hover:bg-[#262a3a]">
                    查看发件记录
                  </Link>
                ) : checkin.available && (
                <div className={cx("daily-actions", recent && !hasActiveSnooze && "daily-resting")}>
                  <Button
                    size="lg"
                    variant={pulse.status !== "ACTIVE" ? "success" : recent && !hasActiveSnooze ? "ghost" : "primary"}
                    className="daily-submit"
                    title={recent ? "再次报平安会重新计时" : undefined}
                    disabled={checkin.needsRead ? checkin.offline : !checkin.canSubmit}
                    onClick={checkin.needsRead ? checkin.recheck : requestCheckin}
                    loading={checkin.pending}
                  >
                    {checkin.needsRead ? (checkin.pending ? "核对中" : "核对记录") : checkinLabel}
                  </Button>

                  <div className="daily-secondary">
                    <button
                      type="button"
                      disabled={pulse.status !== "ACTIVE" || checkin.pending || checkin.needsRead || checkin.offline}
                      title={pulse.status !== "ACTIVE" ? "仅在正常守护状态下可设置行程延期" : undefined}
                      onClick={() => setSnoozeModalOpen(true)}
                      className="disabled:opacity-40"
                    >
                      行程延期
                    </button>
                    <span aria-hidden="true" className="text-[rgba(20,22,31,0.32)]">·</span>
                    <button
                      type="button"
                      title="快速报平安网址与二维码"
                      onClick={() => setQrModalOpen(true)}
                    >
                      快捷入口
                    </button>
                  </div>
                </div>
                )}

                {pulse.required_witness_quorum > 0 && (pulse.status === "VERIFICATION" || pulse.status === "OBJECTION_WINDOW") && (
                  <div className="mt-5 w-full max-w-lg text-left">
                    <Notice tone="amber" title="当前见证核实进度">
                      确认 {data.current_round_confirmed} / {pulse.required_witness_quorum} 人 · 否决{" "}
                      {data.current_round_vetoed} 人。本人可报平安撤回。
                    </Notice>
                  </div>
                )}
              </div>
            </section>

          <HandoffGuide overview={data} />
          </div>

          <section className="daily-resources">
            <div className="grid gap-7 md:grid-cols-2 md:gap-12">
              {/* Left: Offline Decryptor & Backup */}
              <div className="min-w-0">
                <h2 className="font-serif-cn text-lg font-medium">离线解密工具</h2>
                <p className="mt-1.5 text-[12.5px] leading-5 text-[#4a4e5c]">
                  备好密文、纸卡和解密器，断网也能读。
                </p>
                <div className="mt-3 flex flex-wrap items-center gap-x-5 gap-y-2 text-[12.5px] font-medium text-[#14161f]">
                  <a
                    href="/api/v1/vault/offline-decryptor"
                    target="_blank"
                    rel="noopener noreferrer"
                    className="inline-flex min-h-9 items-center gap-1 underline-offset-4 transition hover:underline hover:text-[#14161f]"
                  >
                    在线预览
                    <ArrowUpRight size={13} />
                  </a>
                  <button
                    type="button"
                    disabled={downloading}
                    onClick={() => void downloadDecryptor()}
                    className="inline-flex min-h-9 items-center underline-offset-4 transition hover:underline hover:text-[#14161f] disabled:opacity-45"
                  >
                    {downloading ? "下载中…" : "下载解密器"}
                  </button>
                  <button
                    type="button"
                    onClick={() => setVerifyBackupOpen(true)}
                    className="inline-flex min-h-9 items-center underline-offset-4 transition hover:underline hover:text-[#14161f]"
                  >
                    校验备份
                  </button>
                </div>
                {downloadError && <div className="mt-3"><ErrorState message={downloadError} /></div>}
                {decryptorHash && (
                  <Disclosure
                    summary="SHA-256 校验值"
                    className="mt-2"
                    summaryClassName="min-h-[34px] text-[12px] text-[#646875]"
                  >
                    <code className="mono mt-1 block break-all text-[11.5px] text-[#4a4e5c]">
                      {decryptorHash}
                    </code>
                  </Disclosure>
                )}
              </div>

              {/* Right: Quiet Protection Status & Recent Health */}
              <div className="min-w-0">
                <div className="flex items-center justify-between gap-2">
                  <h2 className="font-serif-cn text-lg font-medium">运行与体检</h2>
                  <Link
                    to="/settings?tab=security&section=health"
                    className="ag-text-hit text-[12px] text-[#646875] transition hover:text-[#14161f]"
                  >
                    全部记录 →
                  </Link>
                </div>
                {health.error ? (
                  <div className="mt-2.5">
                    <ErrorState message={`体检加载失败：${health.error}`} retry={health.reload} />
                  </div>
                ) : health.loading && !health.data ? <Loading /> : reports.length > 0 ? (
                  <div className="mt-2 grid gap-1">
                    {reports.slice(0, 2).map((report) => {
                      const okCount = report.items.filter((item) => item.status === "OK").length;
                      return (
                        <button
                          type="button"
                          key={report.id}
                          onClick={() => setSelectedReport(report)}
                          className="flex min-h-9 w-full items-center justify-between gap-3 py-1.5 text-left text-xs transition hover:text-[#14161f]"
                        >
                          <span className="inline-flex items-center gap-2 text-[#4a4e5c]">
                            <Activity size={13} className="text-[#646875]" />
                            <span className="tabular-nums">{formatDate(report.checked_utc, false)}</span>
                            <span className="text-[#646875]">({okCount}/{report.items.length})</span>
                          </span>
                          <StatusDot tone={healthTone(report.overall_status)}>
                            {healthLabel(report.overall_status)}
                          </StatusDot>
                        </button>
                      );
                    })}
                  </div>
                ) : (
                  <Link className="mt-1 inline-flex items-center gap-1.5 text-[13px] text-[var(--color-warm-text)]" to="/settings?tab=security&section=health">做一次安全体检 <ArrowUpRight size={14} /></Link>
                )}
                {data.debug_mode && (
                  <div className="mt-4">
                    <button
                      type="button"
                      onClick={() => setTheaterOpen(true)}
                      className="inline-flex min-h-9 items-center gap-1.5 text-xs font-medium text-[#8c4516] transition hover:underline"
                    >
                      <FlaskConical size={13} />
                      演练沙箱（调试）
                    </button>
                  </div>
                )}
              </div>
            </div>

            {/* Only show the stages that the configured policy can enter. */}
            <Disclosure
              defaultOpen={pulse.status !== "ACTIVE"}
              summary="交付流程"
              meta={<span className="text-[12px] text-[#646875]">{pulseLabels[pulse.status]}</span>}
              className="ag-guide mt-5"
            >
              <div className="mt-3 pb-1">
                <ol className="grid grid-cols-2 gap-x-4 gap-y-2 sm:grid-cols-4 lg:flex lg:gap-2">
                  {mainStages.map((status, index) => {
                    const isCurrent = status === pulse.status;
                    const isDone = currentIndex > -1 && index < currentIndex;
                    return (
                      <li
                        key={status}
                        aria-current={isCurrent ? "step" : undefined}
                        className={cx(
                          "flex min-h-9 flex-1 items-center gap-1.5 text-xs",
                          isCurrent && "font-semibold text-[#14161f]",
                          isDone && "text-[#1e5f42]",
                          !isCurrent && !isDone && "text-[#646875]",
                        )}
                      >
                        <span className={cx("font-brand inline-flex size-6 shrink-0 items-center justify-center rounded-full text-[11px]", isCurrent ? "bg-[#14161f] text-white" : isDone ? "bg-[#edf6f1]" : "bg-[var(--paper-inset)]")}>
                          {isDone ? <Check size={12} /> : `0${index + 1}`}
                        </span>
                        <span>{pulseLabels[status]}</span>
                      </li>
                    );
                  })}
                </ol>
              </div>
            </Disclosure>
          </section>
        </>
      )}

      <SandboxTheaterModal
        open={theaterOpen}
        onClose={() => setTheaterOpen(false)}
        onStateChanged={refreshAll}
      />

      {pulse && (
        <>
          <QuickCheckinQRModal
            open={qrModalOpen}
            onClose={() => setQrModalOpen(false)}
            pulse={pulse}
          />
          <TravelSnoozeModal
            open={snoozeModalOpen}
            onClose={() => setSnoozeModalOpen(false)}
            pulse={pulse}
            serverTimeUTC={data?.server_time_utc}
            onUpdated={applyUpdatedPulse}
          />
        </>
      )}

      <BackupVerifierModal
        open={verifyBackupOpen}
        onClose={() => setVerifyBackupOpen(false)}
      />

      <Modal
        open={selectedReport !== null}
        onClose={() => setSelectedReport(null)}
        title="体检详情"
        description={selectedReport ? formatDate(selectedReport.checked_utc) : undefined}
        wide
      >
        {selectedReport && (
          <div className="grid gap-1 [&>div]:rounded-lg [&>div]:px-2 [&>div:nth-child(even)]:bg-[var(--paper)]">
            {selectedReport.items.map(presentHealthItem).map((item) => (
              <div key={item.key} className="py-3.5 first:pt-0 last:pb-0">
                <div className="flex items-center justify-between gap-3">
                  <span className="text-sm font-medium text-[#14161f]">{item.label}</span>
                  <Badge tone={item.status === "OK" ? "green" : item.status === "WARN" ? "amber" : "red"}>
                    {healthItemLabel(item.status)}
                  </Badge>
                </div>
                {item.details && <p className="mt-1.5 text-xs leading-5 text-[#4a4e5c]">{item.details}</p>}
              </div>
            ))}
          </div>
        )}
      </Modal>
    </div>
  );
}
