import { ContactAddress } from "../components/ContactAddress";
import { recipientHints } from "../lib/recipientIdentity";
import { presentHealthItem } from "../lib/healthReport";
import { useEffect, useRef, useState } from "react";
import type { FormEvent, KeyboardEvent, ReactNode } from "react";
import {
  Activity, Anchor as AnchorIcon, BookOpenCheck, CheckCircle2, ChevronDown, ChevronRight,
  CircleX, Cloud, Database, FileCheck2, KeyRound, Landmark, Link2, Mail, Plus,
  RefreshCw, ScrollText, Server, ShieldCheck, Split, Trash2, TriangleAlert, UserRound,
} from "lucide-react";
import { useAuth } from "../components/AuthContext";
import { BackupVerifierModal } from "../components/BackupVerifierModal";
import { ShamirCardModal } from "../components/ShamirCardModal";
import { useToast } from "../components/Toast";
import { VaultUnlock } from "../components/VaultUnlock";
import {
  Badge, Button, Disclosure, EmptyState, ErrorState, Field, Loading, Modal, Notice,
  SecretDisplay, SectionTitle, StatusDot,
} from "../components/ui";
import {
  computeClaimKeyID, createSignedBundle, encodeBase64URL, lenPrefix, randomBytes,
  randomUUID, unwrapKeyWithKEK, utf8,
} from "../crypto";
import { useLocation, useSearchParams, Link } from "react-router-dom";
import { resolveRehearsalSelection, type RehearsalSelection } from "./rehearsalSelection";
import { api, downloadFile, isUncertainNetworkError, ApiError } from "../lib/api";
import { rehearsalState } from "../lib/handoff";
import { cx, errorMessage, formatDate, registerSettingsDraftGuard, useAsyncData } from "../lib/utils";
import type {
  Anchor, AuditData, ChecklistItem, HealthReport, InfraRenewalMeta, KeyWrapEnvelope,
  OutboxItem, Recipient, Rehearsal, HandoffSummary,
} from "../types";

type GovernanceTab = "checklist" | "health" | "rehearsals" | "anchors" | "audit" | "outbox";
type BadgeTone = "green" | "amber" | "red" | "neutral" | "blue";
type ChecklistDraft = Pick<ChecklistItem, "status" | "notes">;

interface AnchorFormState {
  label: string;
  kind: Anchor["kind"];
  endpointURL: string;
  sharedSecret: string;
}

interface ConfirmationState {
  rehearsal: Rehearsal;
}

const tabs = [
  { id: "checklist" as const, label: "待办清单", icon: BookOpenCheck },
  { id: "health" as const, label: "系统体检", icon: Activity },
  { id: "rehearsals" as const, label: "亲友演练", icon: FileCheck2 },
  { id: "anchors" as const, label: "外部核验", icon: AnchorIcon },
  { id: "audit" as const, label: "操作日志", icon: ScrollText },
  { id: "outbox" as const, label: "发件记录", icon: Mail },
];

const checklistStatusLabels: Record<ChecklistItem["status"], string> = {
  NOT_STARTED: "未开始",
  IN_PROGRESS: "办理中",
  CONFIGURED: "已完成",
  NOT_APPLICABLE: "不适用",
};

const providerLabels: Record<string, string> = {
  Apple: "苹果生态",
  Google: "谷歌账号",
  "Password Manager": "密码管理器",
  Legal: "法律与公证",
  Finance: "银行与金融",
  Cloud: "云端与备份",
};

function localizeProvider(raw: string): string {
  return providerLabels[raw] ?? raw;
}

const anchorKindLabels: Record<Anchor["kind"], string> = {
  VPS_WATCHDOG: "独立服务器",
  FREE_EDGE: "边缘节点",
  OBJECT_STORAGE: "对象存储",
  LOCAL_MOCK: "本地测试",
};

const outboxStatusLabels: Record<string, string> = {
  PENDING: "等待发送",
  IN_FLIGHT: "发送中",
  ACCEPTED_BY_PROVIDER: "服务商已受理",
  SENT_AFTER_CANCEL: "撤销后发出",
  FAILED_RETRYING: "重试中",
  DEAD_LETTER: "发送失败",
  CANCELLED: "已取消",
};

function checklistTone(status: ChecklistItem["status"]): BadgeTone {
  if (status === "CONFIGURED") return "green";
  if (status === "IN_PROGRESS") return "amber";
  return "neutral";
}

function checklistIcon(key: string): ReactNode {
  if (key === "apple_legacy") return <Cloud size={18} />;
  if (key === "google_inactive") return <ShieldCheck size={18} />;
  if (key === "password_manager") return <KeyRound size={18} />;
  if (key === "legal_will") return <Landmark size={18} />;
  return <BookOpenCheck size={18} />;
}

function anchorIcon(kind: Anchor["kind"]): ReactNode {
  if (kind === "VPS_WATCHDOG") return <Server size={18} />;
  if (kind === "FREE_EDGE") return <Cloud size={18} />;
  if (kind === "OBJECT_STORAGE") return <Database size={18} />;
  return <Link2 size={18} />;
}

function healthItemTone(status: HealthReport["items"][number]["status"]): BadgeTone {
  if (status === "OK") return "green";
  if (status === "WARN") return "amber";
  return "red";
}

function healthItemIcon(status: HealthReport["items"][number]["status"]): ReactNode {
  if (status === "OK") return <CheckCircle2 size={18} />;
  if (status === "WARN") return <TriangleAlert size={18} />;
  return <CircleX size={18} />;
}

function outboxTone(status: string): BadgeTone {
  if (status === "ACCEPTED_BY_PROVIDER") return "green";
  if (["DEAD_LETTER", "SENT_AFTER_CANCEL"].includes(status)) return "red";
  if (["PENDING", "IN_FLIGHT", "FAILED_RETRYING"].includes(status)) return "amber";
  return "neutral";
}

function ReceiptBadge({ item }: { item: OutboxItem }) {
  if (item.status === "ACCEPTED_BY_PROVIDER" && item.provider_message_id?.startsWith("mock-")) {
    return <Badge tone="neutral">模拟邮箱</Badge>;
  }
  return <Badge tone={outboxTone(item.status)}>{outboxStatusLabels[item.status] ?? item.status}</Badge>;
}

function emptyAnchorForm(): AnchorFormState {
  return { label: "", kind: "VPS_WATCHDOG", endpointURL: "", sharedSecret: "" };
}

function claimOwnerAAD(): Uint8Array {
  return lenPrefix(utf8("afterglow-claim-key-owner-v1"));
}

function formatAuditPayload(raw: string): string {
  try {
    return JSON.stringify(JSON.parse(raw) as unknown, null, 2);
  } catch {
    return raw;
  }
}

export default function Governance() {
  const { vault } = useAuth();
  const { toast } = useToast();
  const [search, setSearch] = useSearchParams();
  const chosen = tabs.find(t => t.id === search.get("section")) ?? tabs[0];
  const activeTab = chosen.id;
  function setActiveTab(section: GovernanceTab) {
    const next = new URLSearchParams(search);
    next.set("tab", "security");
    next.set("section", section);
    setSearch(next);
  }

  // Only fetch the selected panel. Aborting a background read on navigation
  // does not cancel a user-initiated write or throw away unresolved drafts.
  const checklistQuery = useAsyncData(signal => api<ChecklistItem[]>("/api/v1/checklist/official", {signal}), [], activeTab === "checklist");
  const anchorsQuery = useAsyncData(signal => api<Anchor[]>("/api/v1/anchors", {signal}), [], activeTab === "anchors");
  const healthQuery = useAsyncData(signal => api<HealthReport[]>("/api/v1/health/reports", {signal}), [], activeTab === "health");
  const renewalQuery = useAsyncData(signal => api<InfraRenewalMeta>("/api/v1/health/infra-renewal", {signal}), [], activeTab === "health");
  const recipientsQuery = useAsyncData(signal => api<Recipient[]>("/api/v1/recipients", {signal}), [], activeTab === "rehearsals");
  const rehearsalsQuery = useAsyncData(signal => api<Rehearsal[]>("/api/v1/rehearsals", {signal}), [], activeTab === "rehearsals");
  const handoff = useAsyncData(signal => api<HandoffSummary>("/api/v1/health/handoff", {signal}), [], activeTab === "rehearsals");
  const auditQuery = useAsyncData(signal => api<AuditData>("/api/v1/audit/events", {signal}), [], activeTab === "audit");
  const outboxQuery = useAsyncData(signal => api<OutboxItem[]>("/api/v1/outbox", {signal}), [], activeTab === "outbox");

  const [checklistDrafts, setChecklistDrafts] = useState<Record<string, ChecklistDraft>>({});
  const [expandedTask, setExpandedTask] = useState<string | null>(null);
  const [checklistBusy, setChecklistBusy] = useState("");
  const [checklistErrors, setChecklistErrors] = useState<Record<string, string>>({});

  const [anchorOpen, setAnchorOpen] = useState(false);
  const [watchdogGuideOpen, setWatchdogGuideOpen] = useState(false);
  const [shamirToolOpen, setShamirToolOpen] = useState(false);
  const [backupVerifierOpen, setBackupVerifierOpen] = useState(false);
  const [fullAuditBusy, setFullAuditBusy] = useState(false);
  const [anchorForm, setAnchorForm] = useState<AnchorFormState>(emptyAnchorForm);
  const [anchorBusy, setAnchorBusy] = useState(false);
  const [anchorError, setAnchorError] = useState("");
  const [syncBusy, setSyncBusy] = useState(false);
  const [deleteAnchorTarget, setDeleteAnchorTarget] = useState<Anchor | null>(null);

  const [healthBusy, setHealthBusy] = useState(false);
  const [healthError, setHealthError] = useState("");
  const [selectedReportID, setSelectedReportID] = useState("");
  const [renewalForm, setRenewalForm] = useState<InfraRenewalMeta>({
    domain_name: "",
    domain_expires_date: "",
    domain_auto_renew: false,
    server_provider: "",
    server_expires_date: "",
    server_auto_renew: false,
    notes: "",
  });
  const [savedRenewal, setSavedRenewal] = useState<InfraRenewalMeta | null>(null);
  const renewalDirty = savedRenewal !== null &&
    (Object.keys(renewalForm) as (keyof InfraRenewalMeta)[]).some(key => renewalForm[key] !== savedRenewal[key]);
  const [renewalBusy, setRenewalBusy] = useState(false);
  const [renewalError, setRenewalError] = useState("");

  useEffect(() => {
    if (renewalQuery.data && !savedRenewal) {
      const initial = {
        domain_name: renewalQuery.data.domain_name || (typeof window !== "undefined" && !["localhost", "127.0.0.1"].includes(window.location.hostname) ? window.location.hostname : ""),
        domain_expires_date: renewalQuery.data.domain_expires_date || "",
        domain_auto_renew: Boolean(renewalQuery.data.domain_auto_renew),
        server_provider: renewalQuery.data.server_provider || "",
        server_expires_date: renewalQuery.data.server_expires_date || "",
        server_auto_renew: Boolean(renewalQuery.data.server_auto_renew),
        notes: renewalQuery.data.notes || "",
      };
      setRenewalForm(initial);
      setSavedRenewal(initial);
    }
  }, [renewalQuery.data, savedRenewal]);

  function updateRenewalField(patch: Partial<InfraRenewalMeta>) {
    setRenewalError("");
    setRenewalForm((cur) => ({ ...cur, ...patch }));
  }

  async function saveInfraRenewal(event: FormEvent) {
    event.preventDefault();
    if (renewalQuery.loading || renewalQuery.error || !renewalQuery.data) return;
    setRenewalBusy(true);
    setRenewalError("");
    let saved: InfraRenewalMeta;
    try {
      saved = await api<InfraRenewalMeta>("/api/v1/health/infra-renewal", {
        method: "PUT",
        body: JSON.stringify(renewalForm),
      });
      setRenewalForm(saved);
      setSavedRenewal(saved);
      renewalQuery.setData(saved);
    } catch (reason) {
      const message = errorMessage(reason);
      setRenewalError(message);
      toast(message, "error");
      setRenewalBusy(false);
      return;
    }
    try {
      const report = await api<HealthReport>("/api/v1/health/run", { method: "POST" });
      setSelectedReportID(report.id);
      healthQuery.reload();
      toast("续费日期已保存并完成复查体检");
    } catch (reason) {
      const message = `续费日期已保存，但自动复查体检失败：${errorMessage(reason)}`;
      setRenewalError(message);
      toast(message, "error");
    } finally {
      setRenewalBusy(false);
    }
  }

  const location = useLocation();
  const [requestedRecipient] = useState<string | null>(() => {
    if (activeTab !== "rehearsals" || !Object.hasOwn(location.state ?? {}, "rehearsalRecipientID")) return null;
    return typeof location.state.rehearsalRecipientID === "string" ? location.state.rehearsalRecipientID : "";
  });
  const [drillSelection, setDrillSelection] = useState<RehearsalSelection | null>(null);
  const drillRecipientID = drillSelection?.id ?? "";
  const [consentedTarget, setConsentedTarget] = useState("");
  const [drillBusy, setDrillBusy] = useState(false);
  const [drillError, setDrillError] = useState("");
  const [confirmation, setConfirmation] = useState<ConfirmationState | null>(null);
  const [confirmationCode, setConfirmationCode] = useState("");
  const [confirmationBusy, setConfirmationBusy] = useState(false);
  const [confirmationError, setConfirmationError] = useState("");

  const checklist = checklistQuery.data ?? [];
  const anchors = anchorsQuery.data ?? [];
  const reports = healthQuery.data ?? [];
  const rehearsals = rehearsalsQuery.data ?? [];
  const outbox = outboxQuery.data ?? [];
  const tabRefs = useRef<Array<HTMLButtonElement | null>>([]);
  const hasDirtyChecklistRef = useRef(false);
  hasDirtyChecklistRef.current = renewalDirty || checklist.some((item) => {
    const draft = checklistDrafts[item.key];
    return Boolean(draft && (draft.status !== item.status || draft.notes !== item.notes));
  });
  useEffect(() => registerSettingsDraftGuard(() => hasDirtyChecklistRef.current), []);
  const activeRecipients = recipientsQuery.data?.filter((recipient) => recipient.status === "ACTIVE" && recipient.recipient_kind !== "AGENT") ?? [];
  const latestReport = reports[0];
  const selectedReport = reports.find((report) => report.id === selectedReportID) ?? latestReport;
  const drillHints = recipientHints(activeRecipients);
  const drillRecipient = activeRecipients.find(item => item.id === drillRecipientID);
  const targetKey = drillRecipient?.email ? JSON.stringify([drillRecipient.id, drillRecipient.email, drillRecipient.claim_key_id]) : "";
  const hasConsent = Boolean(targetKey && handoff.data && (handoff.data.mock_mail || consentedTarget === targetKey));
  const pendingDrills = rehearsals.some(run => rehearsalState(run).pending);
  const refreshDrills = rehearsalsQuery.reload;
  useEffect(() => {
    if (activeTab !== "rehearsals" || !pendingDrills) return;
    const update = () => { if (document.visibilityState === "visible") refreshDrills(); };
    const first = window.setTimeout(update, 1800);
    const timer = window.setInterval(update, 15000);
    document.addEventListener("visibilitychange", update);
    return () => {
      window.clearTimeout(first);
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", update);
    };
  }, [pendingDrills, activeTab, refreshDrills]);
  useEffect(() => { setConsentedTarget(""); }, [targetKey, activeTab, handoff.data?.mock_mail, Boolean(vault)]);
  const enabledAnchors = anchors.filter((anchor) => anchor.enabled).length;

  useEffect(() => {
    const recipients = recipientsQuery.data;
    if (activeTab !== "rehearsals" || !recipients || recipientsQuery.loading || recipientsQuery.error) return;
    setDrillSelection(current => resolveRehearsalSelection(current, requestedRecipient, recipients));
  }, [activeTab, requestedRecipient, recipientsQuery.data, recipientsQuery.loading, recipientsQuery.error]);

  function updateChecklistDraft(item: ChecklistItem, patch: Partial<ChecklistDraft>) {
    if (checklistErrors[item.key]) setChecklistErrors(current => ({ ...current, [item.key]: "" }));
    setChecklistDrafts((current) => ({
      ...current,
      [item.key]: { ...(current[item.key] ?? { status: item.status, notes: item.notes }), ...patch },
    }));
  }

  async function saveChecklist(item: ChecklistItem) {
    const draft = checklistDrafts[item.key] ?? { status: item.status, notes: item.notes };
    setChecklistBusy(item.key);
    setChecklistErrors(current => ({ ...current, [item.key]: "" }));
    try {
      await api<{ updated: boolean }>(`/api/v1/checklist/official/${encodeURIComponent(item.key)}`, {
        method: "PUT",
        body: JSON.stringify(draft),
      });
      const now = new Date().toISOString();
      checklistQuery.setData((current) => current?.map((entry) => entry.key === item.key ? { ...entry, ...draft, last_reviewed_utc: now, updated_utc: now } : entry) ?? current);
      setChecklistDrafts((current) => { const next = { ...current }; delete next[item.key]; return next; });
      toast(`已保存「${item.title}」`);
    } catch (reason) {
      setChecklistErrors(current => ({ ...current, [item.key]: errorMessage(reason) }));
    } finally {
      setChecklistBusy("");
    }
  }

  async function createAnchor(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const label = anchorForm.label.trim();
    const endpointURL = anchorForm.endpointURL.trim();
    if (!label || !endpointURL) return setAnchorError("请填写名称和地址");
    setAnchorBusy(true);
    setAnchorError("");
    try {
      await api<{ id: string }>("/api/v1/anchors", {
        method: "POST",
        body: JSON.stringify({ label, kind: anchorForm.kind, endpoint_url: endpointURL, shared_secret: anchorForm.sharedSecret }),
      });
      setAnchorOpen(false);
      setAnchorForm(emptyAnchorForm());
      anchorsQuery.reload();
      toast("核验节点已添加");
    } catch (reason) {
      setAnchorError(errorMessage(reason));
    } finally {
      setAnchorBusy(false);
    }
  }

  async function syncAnchors() {
    setSyncBusy(true);
    setAnchorError("");
    try {
      const result = await api<{ synced: boolean; total: number; succeeded: number }>("/api/v1/anchors/sync", { method: "POST", body: "{}" });
      if (result.synced) toast("同步完成");
      else if (result.total > 0) setAnchorError(`已同步 ${result.succeeded} / ${result.total} 个节点，请检查其余节点。`);
      else setAnchorError("暂无启用的核验节点。");
    } catch (reason) {
      setAnchorError(errorMessage(reason));
    } finally {
      anchorsQuery.reload();
      auditQuery.reload();
      setSyncBusy(false);
    }
  }

  async function deleteAnchor() {
    if (!deleteAnchorTarget) return;
    setAnchorBusy(true);
    setAnchorError("");
    try {
      await api<{ deleted: boolean }>(`/api/v1/anchors/${encodeURIComponent(deleteAnchorTarget.id)}`, { method: "DELETE" });
      toast(`已删除「${deleteAnchorTarget.label}」`);
      setDeleteAnchorTarget(null);
      anchorsQuery.reload();
    } catch (reason) {
      setAnchorError(errorMessage(reason));
    } finally {
      setAnchorBusy(false);
    }
  }

  async function runHealthCheck() {
    setHealthBusy(true);
    setHealthError("");
    try {
      const report = await api<HealthReport>("/api/v1/health/run", { method: "POST", timeoutMs: 60000, body: "{}" });
      healthQuery.setData((current) => [report, ...(current ?? []).filter((entry) => entry.id !== report.id)].slice(0, 10));
      setSelectedReportID(report.id);
      auditQuery.reload();
      toast(report.overall_status === "HEALTHY" ? "体检完成，一切正常" : "体检完成，请查看提醒项", report.overall_status === "CRITICAL" ? "error" : "success");
    } catch (reason) {
      setHealthError(errorMessage(reason));
    } finally {
      setHealthBusy(false);
    }
  }

  async function runFullAuditCheck() {
    setFullAuditBusy(true);
    try {
      const full = await api<AuditData>("/api/v1/audit/events?full=1");
      auditQuery.setData(full);
      toast(full.chain_valid ? `全链深度校验通过（共 ${full.chain_max_seq} 条记录完好）` : "警告：审计链校验发现异常！", full.chain_valid ? "success" : "error");
    } catch (reason) {
      toast(errorMessage(reason), "error");
    } finally {
      setFullAuditBusy(false);
    }
  }

  async function downloadSample(run: Rehearsal) {
    try {
      await downloadFile("/api/v1/rehearsals/" + encodeURIComponent(run.id) + "/sample", "afterglow-drill-" + run.id.slice(0, 8) + ".agbundle.json");
    } catch (reason) {
      toast(errorMessage(reason), "error");
    }
  }

  function openConfirmation(rehearsal: Rehearsal) {
    setConfirmation({ rehearsal });
    setConfirmationCode("");
    setConfirmationError("");
  }

  function closeConfirmation() {
    if (confirmationBusy) return;
    setConfirmation(null);
    setConfirmationCode("");
    setConfirmationError("");
  }

  async function createDrill(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const recipient = drillRecipient;
    if (!vault) return setDrillError("请先解锁私密信匣");
    if (!recipient) return setDrillError("请选择接收人。");
    if (drillBusy || !hasConsent || !handoff.data || handoff.error) return;
    setDrillBusy(true);
    setDrillError("");
    let claimKey: Uint8Array | null = null;
    try {
      const envelope = JSON.parse(recipient.wrapped_claim_key_owner_json) as KeyWrapEnvelope;
      claimKey = await unwrapKeyWithKEK(vault.kek, envelope, claimOwnerAAD());
      const unwrappedClaimKeyID = await computeClaimKeyID(claimKey);
      if (unwrappedClaimKeyID !== recipient.claim_key_id) throw new Error("密钥信息已更新，请刷新重试");
      const expectedCode = `AGDRILL-${encodeBase64URL(randomBytes(24))}`;
      const created = await createSignedBundle({
        bundleID: randomUUID(), releaseID: randomUUID(), itemID: randomUUID(),
        isDrill: true, itemVersion: 1, createdAt: new Date(),
        recipientID: recipient.id, recipientLabel: recipient.label,
        ownerSeed: vault.ownerSeed, ownerSignPublicKey: vault.ownerPublicKey,
        claimKey,
        plaintext: [
          "AfterGlow · 收信演练", "",
          `接收人：${recipient.label}`, `核验暗号：${expectedCode}`, "",
          "请向发起人回报暗号，勿发送纸卡或密钥。",
        ].join("\n"),
        includeOwnerWrap: false,
      });
      const rehearsal = await api<Rehearsal>("/api/v1/rehearsals", {
        method: "POST",
        body: JSON.stringify({
          recipient_id: recipient.id, expected_email: recipient.email,
          expected_mock: handoff.data.mock_mail, expected_code: expectedCode, drill_bundle: created.signedBundle,
        }),
      });
      rehearsalsQuery.setData((current) => [rehearsal, ...(current ?? []).filter((entry) => entry.id !== rehearsal.id)]);
      rehearsalsQuery.reload();
      recipientsQuery.reload();
      outboxQuery.reload();
      auditQuery.reload();
      toast(rehearsalState(rehearsal).label);
    } catch (reason) {
      const uncertain = isUncertainNetworkError(reason) || (reason instanceof ApiError && reason.code === "REHEARSAL_COMMITTED");
      setDrillError(uncertain ? "提交结果待核实，请先刷新记录，避免重复发送。" : errorMessage(reason));
      refreshDrills();
      recipientsQuery.reload();
      handoff.reload();
    } finally {
      setConsentedTarget("");
      claimKey?.fill(0);
      setDrillBusy(false);
    }
  }

  async function confirmRehearsal(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!confirmation || !confirmationCode.trim()) return;
    const target = confirmation.rehearsal;
    setConfirmationBusy(true);
    setConfirmationError("");
    try {
      await api<{ confirmed: boolean }>(`/api/v1/rehearsals/${encodeURIComponent(target.id)}/confirm`, {
        method: "POST",
        body: JSON.stringify({ code: confirmationCode.trim() }),
      });
      const confirmedAt = new Date().toISOString();
      rehearsalsQuery.setData((current) => current?.map((entry) => entry.id === target.id ? { ...entry, status: "CONFIRMED", can_confirm: false, confirmed_utc: confirmedAt } : entry) ?? current);
      setConfirmation(null);
      setConfirmationCode("");
      rehearsalsQuery.reload();
      recipientsQuery.reload();
      auditQuery.reload();
      toast(target.mock ? "模拟核对完成" : "暗号已核对");
    } catch (reason) {
      setConfirmationError(errorMessage(reason));
    } finally {
      setConfirmationBusy(false);
    }
  }

  return (
    <div className="page-enter space-y-6">
      <h1 className="sr-only">安全体检 · {chosen.label}</h1>
      <div className="flex items-center justify-between gap-2 sm:hidden has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-offset-4">
        <label className="relative inline-flex min-h-11 cursor-pointer items-center gap-2">
          <span className="font-serif-cn text-[25px] font-medium">{chosen.label}</span>
          <ChevronDown aria-hidden="true" size={18}/>
          <select aria-label="切换体检分区" className="absolute inset-0 h-full w-full cursor-pointer opacity-0" value={activeTab} onChange={event => setActiveTab(event.target.value as GovernanceTab)}>
            {tabs.map(tab => <option key={tab.id} value={tab.id}>{tab.label}</option>)}
          </select>
        </label>
      </div>
      <div className="hidden min-w-0 sm:block">
        <div
          className="ag-switcher"
          role="tablist"
          aria-label="安全体检分区"
        >
          {tabs.map((tab, idx) => {
            const selected = activeTab === tab.id;
            const onKey = (e: KeyboardEvent<HTMLButtonElement>) => {
              let nextIdx = -1;
              if (e.key === "ArrowRight") nextIdx = (idx + 1) % tabs.length;
              else if (e.key === "ArrowLeft") nextIdx = (idx - 1 + tabs.length) % tabs.length;
              else if (e.key === "Home") nextIdx = 0;
              else if (e.key === "End") nextIdx = tabs.length - 1;
              if (nextIdx !== -1) {
                e.preventDefault();
                setActiveTab(tabs[nextIdx].id);
                tabRefs.current[nextIdx]?.focus();
              }
            };
            return (
              <button
                key={tab.id}
                ref={(el) => { tabRefs.current[idx] = el; }}
                id={`gov-tab-${tab.id}`}
                type="button"
                role="tab"
                aria-selected={selected}
                aria-controls={selected ? `gov-panel-${tab.id}` : undefined}
                tabIndex={selected ? 0 : -1}
                onClick={() => setActiveTab(tab.id)}
                onKeyDown={onKey}
              >
                {tab.label}
              </button>
            );
          })}
        </div>
      </div>

      {activeTab === "checklist" && (
        <section id="gov-panel-checklist" role="tabpanel" aria-labelledby="gov-tab-checklist" className="space-y-4">
          {checklistQuery.loading && !checklistQuery.data ? (
            <Loading />
          ) : checklistQuery.error ? (
            <ErrorState message={checklistQuery.error} retry={checklistQuery.reload} />
          ) : (
            <div className="grid items-stretch gap-3 sm:gap-5 lg:grid-cols-2">
              {checklist.map((item, index) => {
                const draft = checklistDrafts[item.key] ?? { status: item.status, notes: item.notes };
                const dirty = draft.status !== item.status || draft.notes !== item.notes;
                const expanded = expandedTask === item.key;
                const busy = checklistBusy === item.key;
                const error = checklistErrors[item.key];
                const tone = checklistTone(item.status);
                return (
                  <article key={item.key} className="card flex min-w-0 flex-col gap-4 p-4 sm:p-5">
                    <div className="relative space-y-1.5 pr-7 sm:pr-0">
                      <div className="flex items-center justify-between gap-2">
                        <span className="inline-flex items-center gap-1.5 text-xs text-[var(--color-ink-muted,#646875)]">
                          <span className="shrink-0 text-[var(--color-ink-secondary,#4a4e5c)]">{checklistIcon(item.key)}</span>
                          <span>{localizeProvider(item.provider)}</span>
                        </span>
                        <StatusDot className="shrink-0" tone={error ? "red" : dirty ? "amber" : tone === "blue" ? "ink" : tone}>
                          {error ? "保存失败" : dirty ? "待保存" : checklistStatusLabels[item.status]}
                        </StatusDot>
                      </div>
                      <h3 className="break-words text-sm font-semibold leading-snug text-[var(--color-ink,#14161f)] sm:min-h-[2.75rem]">
                        <span className="hidden sm:inline">{item.title}</span>
                        <button
                          type="button"
                          aria-expanded={expanded}
                          aria-controls={`task-form-${index}`}
                          className="block w-full text-left before:absolute before:inset-0 sm:hidden"
                          onClick={() => setExpandedTask(expanded ? null : item.key)}
                        >
                          {item.title}
                          <ChevronDown aria-hidden="true" size={17} className={cx("absolute right-0 top-1/2 -translate-y-1/2 text-ink-muted", expanded && "rotate-180")} />
                        </button>
                      </h3>
                    </div>
                    <div id={`task-form-${index}`} className={cx("flex-1 flex-col gap-4 sm:flex", expanded ? "flex" : "hidden")}>
                      <Field label="办理状态">
                        <select disabled={busy} className="input" value={draft.status} onChange={(event) => updateChecklistDraft(item, { status: event.target.value as ChecklistItem["status"] })}>
                          {(Object.keys(checklistStatusLabels) as ChecklistItem["status"][]).map((status) => (
                            <option key={status} value={status}>{checklistStatusLabels[status]}</option>
                          ))}
                        </select>
                      </Field>
                      <Field label="备注">
                        <textarea disabled={busy} className="input min-h-20" value={draft.notes} onChange={(event) => updateChecklistDraft(item, { notes: event.target.value })} placeholder="记录办理位置或联系人（勿填写密码）" />
                      </Field>
                      {error && <ErrorState message={error} />}
                      <div className="mt-auto flex items-center justify-between gap-2 text-xs text-[var(--color-ink-muted,#646875)]">
                        <span>上次更新：{formatDate(item.last_reviewed_utc)}</span>
                        <Button size="sm" className="shrink-0" variant={dirty ? "primary" : "secondary"} loading={busy} disabled={checklistBusy !== "" || !dirty} onClick={() => void saveChecklist(item)}>
                          保存
                        </Button>
                      </div>
                    </div>
                  </article>
                );
              })}
            </div>
          )}
        </section>
      )}

      {activeTab === "health" && (
        <section id="gov-panel-health" role="tabpanel" aria-labelledby="gov-tab-health" className="tab-panel-enter space-y-5">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <h2 className="font-serif-cn text-base font-medium text-[var(--color-ink,#14161f)]">系统体检报告</h2>
            {selectedReport && (
              <Button size="sm" loading={healthBusy} onClick={() => void runHealthCheck()}>
                <Activity size={14} />立即体检
              </Button>
            )}
          </div>
          {healthError && <ErrorState message={healthError} />}

          <Disclosure summary="域名与服务器续费" meta={renewalDirty ? "未保存" : renewalQuery.error ? "待检查" : ""} className="ag-guide">
          <form onSubmit={saveInfraRenewal} className="space-y-4 pt-2">
            <div className="flex flex-wrap items-start justify-between gap-2">
              <div>
                <p className="mt-0.5 text-xs leading-5 text-[var(--color-ink-muted,#646875)]">
                  按填写的日期提醒，请自行核对续费状态。
                </p>
              </div>
              <div className="ml-auto flex items-center gap-2">
                {renewalDirty && (
                  <Button variant="ghost" size="sm" disabled={renewalBusy} onClick={() => {
                    setRenewalForm(savedRenewal);
                    setRenewalError("");
                  }}>还原</Button>
                )}
                <Button
                  type="submit"
                  size="sm"
                  variant={renewalDirty ? "primary" : "secondary"}
                  loading={renewalBusy}
                  disabled={renewalQuery.loading || Boolean(renewalQuery.error) || !renewalQuery.data}
                >
                  保存并复查
                </Button>
              </div>
            </div>
            {renewalQuery.error && (
              <ErrorState
                message={`续费记录加载失败（为防止空白覆盖已有数据已锁定保存）：${renewalQuery.error}`}
                retry={renewalQuery.reload}
              />
            )}
            {renewalError && <ErrorState message={renewalError} />}
            <fieldset disabled={renewalQuery.loading || Boolean(renewalQuery.error) || !renewalQuery.data || renewalBusy} className="grid gap-3 disabled:opacity-60 sm:grid-cols-2">
              <div className="space-y-2.5 rounded-[8px] border border-[rgba(20,22,31,0.09)] bg-[#f9f6f0]/65 p-3.5">
                <Field label="自有域名" hint="例如 afterglow.example.com">
                  <input
                    className="input mono"
                    maxLength={120}
                    value={renewalForm.domain_name}
                    onChange={(e) => updateRenewalField({ domain_name: e.target.value })}
                    placeholder="afterglow.example.com"
                  />
                </Field>
                <Field label="域名到期日">
                  <input
                    type="date"
                    className="input mono"
                    value={renewalForm.domain_expires_date}
                    onChange={(e) => updateRenewalField({ domain_expires_date: e.target.value })}
                  />
                </Field>
                <label className="flex cursor-pointer items-center gap-2 text-xs text-[#4a4e5c]">
                  <input
                    type="checkbox"
                    className="h-4 w-4 accent-[#14161f]"
                    checked={renewalForm.domain_auto_renew}
                    onChange={(e) => updateRenewalField({ domain_auto_renew: e.target.checked })}
                  />
                  <span>已开启域名自动续费 / 多年预付</span>
                </label>
              </div>

              <div className="space-y-2.5 rounded-[8px] border border-[rgba(20,22,31,0.09)] bg-[#f9f6f0]/65 p-3.5">
                <Field label="云服务器商" hint="例如 腾讯云轻量 / 阿里云">
                  <input
                    className="input"
                    maxLength={100}
                    value={renewalForm.server_provider}
                    onChange={(e) => updateRenewalField({ server_provider: e.target.value })}
                    placeholder="腾讯云轻量应用服务器"
                  />
                </Field>
                <Field label="服务器到期日">
                  <input
                    type="date"
                    className="input mono"
                    value={renewalForm.server_expires_date}
                    onChange={(e) => updateRenewalField({ server_expires_date: e.target.value })}
                  />
                </Field>
                <label className="flex cursor-pointer items-center gap-2 text-xs text-[#4a4e5c]">
                  <input
                    type="checkbox"
                    className="h-4 w-4 accent-[#14161f]"
                    checked={renewalForm.server_auto_renew}
                    onChange={(e) => updateRenewalField({ server_auto_renew: e.target.checked })}
                  />
                  <span>已开启服务器自动续费 / 多年预付</span>
                </label>
              </div>
            </fieldset>
          </form>
          </Disclosure>
          {healthQuery.loading && reports.length === 0 ? (
            <Loading />
          ) : healthQuery.error ? (
            <ErrorState message={healthQuery.error} retry={healthQuery.reload} />
          ) : !selectedReport ? (
            <div className="card px-4 py-6">
              <EmptyState icon={<Activity size={22} />} title="暂无体检记录" description="检查发信、节点、接收人与时钟。" action={<Button loading={healthBusy} onClick={() => void runHealthCheck()}>开始体检</Button>} />
            </div>
          ) : (
            <div className="space-y-4">
              {reports.length > 1 && (
                <div className="scrollbar-thin flex gap-2 overflow-x-auto pb-1">
                  {reports.map((report) => (
                    <button key={report.id} type="button" onClick={() => setSelectedReportID(report.id)} className={cx("min-w-max rounded-[8px] border px-3 py-1.5 text-left text-xs transition", report.id === selectedReport.id ? "border-[var(--color-ink,#14161f)] bg-[#fffefb] font-medium text-[var(--color-ink,#14161f)]" : "border-[var(--color-border,rgba(20,22,31,0.11))] bg-transparent text-[var(--color-ink-secondary,#4a4e5c)] hover:border-[var(--color-border-strong,rgba(20,22,31,0.22))]")}>
                      <span className="tabular-nums block">{formatDate(report.checked_utc)}</span>
                    </button>
                  ))}
                </div>
              )}
              <div className="grid gap-4 sm:grid-cols-2">
                {selectedReport.items.map(presentHealthItem).map((item) => (
                  <div key={item.key} className="card p-4">
                    <div className="flex items-center justify-between gap-2">
                      <span className={cx("rounded-lg p-1.5", item.status === "OK" && "bg-[#edf6f1] text-[#1e5f42]", item.status === "WARN" && "bg-[var(--color-warm-soft,#fbf2e8)] text-[var(--color-warm-text,#8c4516)]", item.status === "FAIL" && "bg-[#fdf1f0] text-[#9f2a26]")}>
                        {healthItemIcon(item.status)}
                      </span>
                      <StatusDot tone={healthItemTone(item.status) === "blue" ? "ink" : healthItemTone(item.status) as "green" | "amber" | "red"}>
                        {item.status === "OK" ? "正常" : item.status === "WARN" ? "注意" : "异常"}
                      </StatusDot>
                    </div>
                    <h3 className="mt-3 text-sm font-semibold text-[var(--color-ink,#14161f)]">{item.label}</h3>
                    <p className="mt-1 text-xs leading-5 text-[var(--color-ink-secondary,#4a4e5c)]">{item.details}</p>
                  </div>
                ))}
              </div>
            </div>
          )}
        </section>
      )}

      {activeTab === "rehearsals" && (
        <section id="gov-panel-rehearsals" role="tabpanel" aria-labelledby="gov-tab-rehearsals" className="grid items-start gap-5 lg:grid-cols-[minmax(292px,0.86fr)_minmax(0,1.14fr)]">
          <div className="space-y-4 card p-4 sm:p-5">
            <h2 className="font-serif-cn flex min-h-9 items-center text-[18px] font-medium text-[var(--color-ink,#14161f)]">收信演练</h2>
            <p className="text-xs leading-5 text-[var(--color-ink-secondary,#4a4e5c)]">{handoff.data?.mock_mail ? "仅本机模拟，不计入亲友演练。" : "只寄演练包。请对方用纸卡解密，回报暗号。"}</p>
            {drillError && <Notice tone="red">{drillError}</Notice>}
            {drillSelection?.unavailable && (
              <p role="status" className="text-[13px] leading-5 text-[#8c4516]">
                {activeRecipients.length ? "这位亲友已不可选，请重新选择。" : "这位亲友已不可选。"}
              </p>
            )}
            {handoff.error ? (
              <ErrorState message={handoff.error} retry={handoff.reload} />
            ) : !handoff.data || (recipientsQuery.loading && !recipientsQuery.data) ? (
              <Loading />
            ) : recipientsQuery.error ? (
              <ErrorState message={`接收人列表加载失败：${recipientsQuery.error}`} retry={recipientsQuery.reload} />
            ) : activeRecipients.length === 0 ? (
              <Link to="/people" className="inline-flex min-h-11 items-center gap-2 text-sm underline"><UserRound size={16} />添加收信人</Link>
            ) : !vault ? (
              <VaultUnlock compact />
            ) : (
              <form onSubmit={createDrill} className="space-y-4">
                <Field label="选择接收人" className="min-w-0" required>
                  <select className="input min-w-0 max-w-full" required disabled={drillBusy} aria-describedby={drillRecipient ? "drill-target" : undefined} value={drillRecipientID} onChange={(event) => {
                    setConsentedTarget("");
                    setDrillError("");
                    setDrillSelection({ id: event.target.value, unavailable: false });
                  }}>
                    <option value="" disabled>请选择</option>
                    {activeRecipients.map(recipient => {
                      const hint = drillHints.get(recipient.id);
                      const name = Array.from(recipient.label);
                      const label = hint && name.length > 5 ? name.slice(0, 5).join("") + "…" : recipient.label;
                      return <option key={recipient.id} value={recipient.id}>{hint ? label + " · " + hint.short : label}</option>;
                    })}
                  </select>
                </Field>
                {drillRecipient && (
                  <p id="drill-target" aria-live="polite" className="flex flex-wrap gap-x-2 text-[13px] leading-5 text-[#4a4e5c] [overflow-wrap:anywhere]">
                    <bdi>{drillRecipient.label}</bdi><ContactAddress value={drillRecipient.email} className="min-w-0" />
                  </p>
                )}
                {!handoff.data.mock_mail && <label className="flex min-h-11 items-center gap-2 text-[13px]">
                  <input type="checkbox" required disabled={!targetKey || drillBusy} checked={hasConsent} onChange={e => setConsentedTarget(e.target.checked ? targetKey : "")} />
                  对方已同意接收演练邮件
                </label>}
                <Button type="submit" className="w-full" loading={drillBusy} disabled={!drillRecipientID || !hasConsent}>{handoff.data.mock_mail ? "模拟发信" : "发送演练包"}</Button>
              </form>
            )}
          </div>

          <div className="card space-y-4 p-4 sm:p-5">
            <div className="flex min-h-9 items-center justify-between gap-2">
              <h2 className="font-serif-cn text-[18px] font-medium text-[#14161f]">演练记录</h2>
              <Button size="sm" variant="secondary" onClick={refreshDrills} loading={rehearsalsQuery.loading}><RefreshCw size={14}/>刷新</Button>
            </div>
            {rehearsalsQuery.loading && !rehearsalsQuery.data ? (
              <Loading />
            ) : rehearsalsQuery.error ? (
              <ErrorState message={rehearsalsQuery.error} retry={rehearsalsQuery.reload} />
            ) : rehearsals.length === 0 ? (
              <EmptyState icon={<FileCheck2 size={21} />} title="暂无演练记录" />
            ) : (
              <ul className="grid gap-2">
                {rehearsals.map((rehearsal) => {
                  const state = rehearsalState(rehearsal);
                  return (
                  <li key={rehearsal.id} className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2 rounded-[10px] bg-[var(--paper)] p-3.5">
                    <div className="min-w-0 basis-full">
                      <div className="flex flex-wrap items-center gap-2.5">
                        <span className="break-all text-sm font-medium text-[var(--color-ink,#14161f)]">{rehearsal.recipient_label}</span>
                        <StatusDot tone={state.tone}>
                          {state.label}
                        </StatusDot>
                      </div>
                      <div className="mt-1 break-all text-xs text-[#646875]">{rehearsal.target_email} · {formatDate(rehearsal.created_utc)}</div>
                      {rehearsal.next_retry_utc && <div className="mt-1 text-xs text-[#646875]">重试时间 {formatDate(rehearsal.next_retry_utc)}</div>}
                    </div>
                    {rehearsal.mock && state.confirm && handoff.data?.debug_mailbox && (
                      <Button size="sm" variant="secondary" onClick={() => void downloadSample(rehearsal)}>下载模拟包</Button>
                    )}
                    {state.confirm && (
                      <Button size="sm" variant="secondary" onClick={() => openConfirmation(rehearsal)}>核对暗号</Button>
                    )}
                  </li>
                );})}
              </ul>
            )}
          </div>
        </section>
      )}

      {activeTab === "anchors" && (
        <section id="gov-panel-anchors" role="tabpanel" aria-labelledby="gov-tab-anchors" className="space-y-5">
          <SectionTitle
            title="外部核验节点"
            description="只核对记录完整性，不备份信件。"
            action={
              <div className="flex flex-wrap gap-2">
                <Button size="sm" variant="secondary" loading={syncBusy} disabled={enabledAnchors === 0} onClick={() => void syncAnchors()}>
                  <RefreshCw size={13} />立即同步
                </Button>
                {anchors.length > 0 && (
                  <Button size="sm" onClick={() => { setAnchorForm(emptyAnchorForm()); setAnchorError(""); setAnchorOpen(true); }}>
                    <Plus size={14} />添加节点
                  </Button>
                )}
              </div>
            }
          />

          {anchorError && <ErrorState message={anchorError} />}
          {anchorsQuery.loading && !anchorsQuery.data ? (
            <Loading />
          ) : anchorsQuery.error ? (
            <ErrorState message={anchorsQuery.error} retry={anchorsQuery.reload} />
          ) : anchors.length === 0 ? (
            <div className="card px-4 py-6">
              <EmptyState icon={<AnchorIcon size={21} />} title="暂无核验节点" description="仅添加你控制的服务。" action={<Button onClick={() => setAnchorOpen(true)}><Plus size={14} />添加节点</Button>} />
            </div>
          ) : (
            <div className="grid gap-4 lg:grid-cols-2">
              {anchors.map((anchor) => (
                <div key={anchor.id} className="space-y-3 card p-4 sm:p-5">
                  <div className="flex items-start gap-3">
                    <span className={cx("mt-0.5", anchor.last_error ? "text-[#9f2a26]" : "text-[#1e5f42]")}>{anchorIcon(anchor.kind)}</span>
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <h3 className="text-sm font-semibold text-[var(--color-ink,#14161f)]">{anchor.label}</h3>
                        <span className="text-[11px] text-[var(--color-ink-muted,#646875)]">· {anchorKindLabels[anchor.kind]}</span>
                      </div>
                      <div className="mono mt-1 break-all text-xs text-[var(--color-ink-muted,#646875)]">{anchor.endpoint_url}</div>
                    </div>
                    <button type="button" className="rounded-lg p-1.5 text-[var(--color-ink-muted,#646875)] hover:bg-[#fdf1f0] hover:text-[#9f2a26]" onClick={() => { setAnchorError(""); setDeleteAnchorTarget(anchor); }} aria-label={`删除 ${anchor.label}`}>
                      <Trash2 size={15} />
                    </button>
                  </div>
                  <div className="text-xs text-[var(--color-ink-muted,#646875)]">上次同步：{formatDate(anchor.last_sync_utc)}</div>
                  {anchor.last_error && <Notice tone="red">{anchor.last_error}</Notice>}
                </div>
              ))}
            </div>
          )}

          <Disclosure className="ag-guide" summary="离线与部署工具">
            <div className="mt-3 flex flex-wrap gap-2">
              <Button size="sm" variant="secondary" onClick={() => setBackupVerifierOpen(true)}>
                <FileCheck2 size={13} />校验备份
              </Button>
              <Button size="sm" variant="secondary" onClick={() => setShamirToolOpen(true)}>
                <Split size={13} />拆分或还原纸卡
              </Button>
              <Button size="sm" variant="secondary" onClick={() => setWatchdogGuideOpen(true)}>
                <Cloud size={13} />边缘节点模板
              </Button>
            </div>
          </Disclosure>
        </section>
      )}

      {activeTab === "audit" && (
        <section id="gov-panel-audit" role="tabpanel" aria-labelledby="gov-tab-audit" className="space-y-4">
          {auditQuery.loading && !auditQuery.data ? (
            <Loading />
          ) : auditQuery.error ? (
            <ErrorState message={auditQuery.error} retry={auditQuery.reload} />
          ) : auditQuery.data ? (
            <>
              <div className="flex flex-wrap items-center justify-between gap-2">
                <StatusDot tone={auditQuery.data.chain_valid ? "green" : "red"}>
                  {auditQuery.data.chain_valid ? `日志校验通过 · #${auditQuery.data.chain_max_seq}` : "日志链校验异常"}
                </StatusDot>
                <div className="flex flex-wrap items-center gap-2">
                  <Button size="sm" variant="secondary" onClick={auditQuery.reload}><RefreshCw size={13} />刷新</Button>
                  <Button size="sm" variant="secondary" loading={fullAuditBusy} onClick={() => void runFullAuditCheck()}>
                    <ShieldCheck size={13} />完整复核
                  </Button>
                </div>
              </div>
              {auditQuery.data.events.length === 0 ? (
                <EmptyState icon={<ScrollText size={21} />} title="暂无操作日志" />
              ) : (
                <div className="card grid gap-1 p-2">
                  {auditQuery.data.events.map((event) => (
                    <details key={event.seq} className="group min-w-0 rounded-[10px] even:bg-[var(--paper)] open:bg-[var(--paper-inset)]">
                      <summary className="flex cursor-pointer list-none items-center gap-3 rounded-[10px] px-3 py-3.5 transition hover:bg-[var(--color-surface-subtle,#f2ede4)]/35">
                        <span className="mono w-10 shrink-0 text-[11px] font-medium text-[var(--color-ink-muted,#646875)]">#{event.seq}</span>
                        <div className="min-w-0 flex-1">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="mono text-xs font-medium text-[var(--color-ink,#14161f)]">{event.event_type}</span>
                            <span className="text-[11px] text-[var(--color-ink-muted,#646875)]">· {event.actor_type}</span>
                          </div>
                          <div className="tabular-nums mt-0.5 text-[11px] text-[var(--color-ink-muted,#646875)]">{formatDate(event.created_utc)}</div>
                        </div>
                        <ChevronRight size={15} className="shrink-0 text-[var(--color-ink-muted,#646875)] transition-transform group-open:rotate-90" />
                      </summary>
                      <div className="pb-4 pl-12">
                        <pre className="scrollbar-thin max-h-56 overflow-auto whitespace-pre-wrap break-all rounded-[8px] border border-[var(--color-border,rgba(20,22,31,0.1))] bg-[#fffefb] p-3 font-mono text-[11px] leading-5 text-[var(--color-ink-secondary,#4a4e5c)]">
                          {formatAuditPayload(event.payload_canonical_json)}
                        </pre>
                      </div>
                    </details>
                  ))}
                </div>
              )}
            </>
          ) : null}
        </section>
      )}

      {activeTab === "outbox" && (
        <section id="gov-panel-outbox" role="tabpanel" aria-labelledby="gov-tab-outbox" className="space-y-4">
          <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-[#646875]"><span>最近 100 条</span><Button size="sm" variant="secondary" onClick={outboxQuery.reload} loading={outboxQuery.loading}><RefreshCw size={13} />刷新</Button></div>
          {outboxQuery.loading && !outboxQuery.data ? (
            <Loading />
          ) : outboxQuery.error ? (
            <ErrorState message={outboxQuery.error} retry={outboxQuery.reload} />
          ) : outbox.length === 0 ? (
            <div className="card px-4 py-6">
              <EmptyState icon={<Mail size={21} />} title="暂无发件记录" />
            </div>
          ) : (
            <div className="card p-2">
              {/* Mobile stacked list */}
              <ul className="grid gap-1 md:hidden">
                {outbox.map((item) => (
                  <li key={item.id} className="min-w-0 space-y-1.5 rounded-[10px] p-3 text-xs even:bg-[var(--paper)]">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex items-center gap-2">
                        <ReceiptBadge item={item} />
                        {item.attempt_count > 1 && <span className="text-[11px] text-[#646875]">第 {item.attempt_count} 次</span>}
                      </div>
                      <span className="tabular-nums text-[11px] text-[var(--color-ink-muted,#646875)]">{formatDate(item.accepted_utc || item.created_utc)}</span>
                    </div>
                    <div className="font-medium text-[var(--color-ink,#14161f)]">{item.subject}</div>
                    <div className="break-all text-[var(--color-ink-secondary,#4a4e5c)]">{item.target_email}</div>
                    {item.last_error && (
                      <div className="break-all text-[11.5px] text-[#9f2a26]">失败原因：{item.last_error}</div>
                    )}
                  </li>
                ))}
              </ul>
              {/* Desktop table */}
              <div className="hidden overflow-x-auto md:block">
                <table className="w-full border-collapse text-left text-xs">
                  <thead>
                    <tr className="font-medium text-[var(--color-ink-muted,#646875)]">
                      <th className="px-3 py-3">状态</th>
                      <th className="px-4 py-3">主题</th>
                      <th className="px-4 py-3">收件人</th>
                      <th className="px-3 py-3 text-right">时间</th>
                    </tr>
                  </thead>
                  <tbody>
                    {outbox.map((item) => (
                      <tr key={item.id} className="odd:bg-[var(--paper)] hover:bg-[var(--paper-inset)]">
                        <td className="rounded-l-lg px-3 py-3.5 align-top">
                          <div className="flex flex-col items-start gap-1">
                            <ReceiptBadge item={item} />
                            {item.attempt_count > 1 && <span className="text-[11px] text-[#646875]">尝试 {item.attempt_count} 次</span>}
                          </div>
                        </td>
                        <td className="px-4 py-3.5 align-top">
                          <div className="font-medium text-[var(--color-ink,#14161f)]">{item.subject}</div>
                          {item.last_error && (
                            <div className="mt-1 break-all text-[11.5px] font-normal text-[#9f2a26]">失败原因：{item.last_error}</div>
                          )}
                        </td>
                        <td className="px-4 py-3.5 align-top text-[var(--color-ink-secondary,#4a4e5c)]">{item.target_email}</td>
                        <td className="tabular-nums rounded-r-lg px-3 py-3.5 text-right align-top text-[var(--color-ink-muted,#646875)]">{formatDate(item.accepted_utc || item.created_utc)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </div>
          )}
        </section>
      )}

      <BackupVerifierModal
        open={backupVerifierOpen}
        onClose={() => setBackupVerifierOpen(false)}
      />

      <ShamirCardModal
        open={shamirToolOpen}
        onClose={() => setShamirToolOpen(false)}
        label="应急恢复码 / 解密钥匙"
        prefix="AGRC1"
      />

      <Modal open={watchdogGuideOpen} onClose={() => setWatchdogGuideOpen(false)} title="边缘节点模板" wide>
        <div className="space-y-4 text-xs leading-6 text-[var(--color-ink-secondary,#4a4e5c)]">
          <Notice tone="neutral" title="Cloudflare Workers">
            节点记录状态序号与日志链头，供启动时核查是否回退。
          </Notice>
          <SecretDisplay
            label="在项目根目录执行"
            value={`cd deploy/watchdog\nnpx wrangler kv namespace create AFTERGLOW_ANCHOR_KV\n# 将返回的 KV id 填入 wrangler.toml 后设置高熵密钥并上线：\nnpx wrangler secret put ANCHOR_SECRET\nnpx wrangler deploy`}
          />
          <p>
            部署后添加<strong>边缘节点</strong>，填写服务地址和相同的 <code className="mono">ANCHOR_SECRET</code>。
          </p>
          <div className="flex justify-end">
            <Button variant="secondary" onClick={() => setWatchdogGuideOpen(false)}>关闭</Button>
          </div>
        </div>
      </Modal>

      <Modal open={anchorOpen} onClose={() => { if (!anchorBusy) setAnchorOpen(false); }} title="添加核验节点">
        <form onSubmit={createAnchor} className="space-y-4">
          <Field label="节点名称" required>
            <input className="input" required autoFocus value={anchorForm.label} onChange={(event) => setAnchorForm((c) => ({ ...c, label: event.target.value }))} placeholder="例如：备用服务器" />
          </Field>
          <Field label="类型" required>
            <select className="input" value={anchorForm.kind} onChange={(event) => setAnchorForm((c) => ({ ...c, kind: event.target.value as Anchor["kind"] }))}>
              {(["VPS_WATCHDOG", "FREE_EDGE", "OBJECT_STORAGE"] as Anchor["kind"][]).map((kind) => (
                <option key={kind} value={kind}>{anchorKindLabels[kind]}</option>
              ))}
            </select>
          </Field>
          <Field label="同步地址 URL" required>
            <input className="input mono" required spellCheck={false} value={anchorForm.endpointURL} onChange={(event) => setAnchorForm((c) => ({ ...c, endpointURL: event.target.value }))} placeholder="https://afterglow-watchdog.example.workers.dev" />
          </Field>
          <Field label="共享密钥（可选）">
            <input className="input mono" type="password" value={anchorForm.sharedSecret} onChange={(event) => setAnchorForm((c) => ({ ...c, sharedSecret: event.target.value }))} />
          </Field>
          {anchorError && <Notice tone="red">{anchorError}</Notice>}
          <div className="flex justify-end gap-2">
            <Button type="button" variant="secondary" disabled={anchorBusy} onClick={() => setAnchorOpen(false)}>取消</Button>
            <Button type="submit" loading={anchorBusy}>保存</Button>
          </div>
        </form>
      </Modal>

      <Modal open={deleteAnchorTarget !== null} onClose={() => { if (!anchorBusy) setDeleteAnchorTarget(null); }} title="确认删除节点？">
        {deleteAnchorTarget && (
          <div className="space-y-4">
            <p className="text-sm text-[var(--color-ink-secondary,#4a4e5c)]">删除后将不再向「{deleteAnchorTarget.label}」同步状态备份。</p>
            {anchorError && <Notice tone="red">{anchorError}</Notice>}
            <div className="flex justify-end gap-2">
              <Button variant="secondary" disabled={anchorBusy} onClick={() => setDeleteAnchorTarget(null)}>取消</Button>
              <Button variant="danger" loading={anchorBusy} onClick={() => void deleteAnchor()}>确认删除</Button>
            </div>
          </div>
        )}
      </Modal>

      <Modal open={confirmation !== null} onClose={closeConfirmation} title="核对演练暗号">
        {confirmation && (
          <form onSubmit={confirmRehearsal} className="space-y-4">
            <div className="break-all text-[13px] leading-5 text-[#4a4e5c]">
              <bdi>{confirmation.rehearsal.recipient_label}</bdi> · <bdi dir="ltr">{confirmation.rehearsal.target_email}</bdi>
              <p className="mt-1 text-xs">{formatDate(confirmation.rehearsal.created_utc)}</p>
            </div>
            <Field label="接收人回报的暗号" required>
              <input className="input mono" required autoFocus autoComplete="off" autoCapitalize="none" autoCorrect="off" spellCheck={false} value={confirmationCode} onChange={(event) => setConfirmationCode(event.target.value)} placeholder="AGDRILL-…" />
            </Field>
            {confirmationError && <Notice tone="red">{confirmationError}</Notice>}
            <div className="flex justify-end gap-2">
              <Button type="button" variant="secondary" disabled={confirmationBusy} onClick={closeConfirmation}>稍后</Button>
              <Button type="submit" variant="success" loading={confirmationBusy} disabled={!confirmationCode.trim()}>核对</Button>
            </div>
          </form>
        )}
      </Modal>
    </div>
  );
}
