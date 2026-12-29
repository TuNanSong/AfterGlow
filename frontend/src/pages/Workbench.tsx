import "./workbench.css";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { Link, useLocation, useNavigate, useOutletContext } from "react-router-dom";
import {
  ArrowDownToLine, ArrowUpRight, Check, Clock3, Cloud, Fingerprint, FlaskConical, Inbox, KeyRound,
  Laptop, LockKeyholeOpen, Mail, Play, RefreshCw, RotateCcw, Save, Server, ShieldCheck,
  SlidersHorizontal, Smartphone, Trash2, Zap,
} from "lucide-react";
import { api, saveBlob } from "../lib/api";
import { bestUnitForSeconds, policyTimeDisplay, policyTimeSeconds, type TimeUnit } from "../lib/policyTime";
import { cx, errorMessage, formatDate, formatDuration, pulseLabels, registerSettingsDraftGuard, useAsyncData } from "../lib/utils";
import { enablePasskeyVaultWrap, getPasskeyContextIssue, isWebAuthnSupported, registerPasskey } from "../lib/webauthn";
import type { AuthPriority, DebugMail, DeploymentMode, PasskeyItem, PolicyInput, PulseOverview, PulseState } from "../types";
import { useAuth } from "../components/AuthContext";
import { DeviceSessionsCard } from "../components/DeviceSessionsCard";
import { resetDebugClock, resetLabel } from "../components/debugClock";
import { VaultUnlock } from "../components/VaultUnlock";
import { useToast } from "../components/Toast";
import {
  Badge, Button, Disclosure, EmptyState, ErrorState, Field, FieldGroup, Loading, Modal, Notice,
  PageHeader, SectionTitle, StatusDot,
} from "../components/ui";

const DAY = 86400;
const MAX_POLICY_SECONDS = 315360000;

const soloLightPreset: PolicyInput = {
  heartbeat_interval_sec: 14 * DAY,
  warning_duration_sec: 5 * DAY,
  grace_duration_sec: 7 * DAY,
  verification_timeout_sec: 14 * DAY,
  objection_duration_sec: 2 * DAY,
  max_passive_streak_sec: 30 * DAY,
  required_witness_quorum: 0,
  confirm_no_witness_risk: false,
  solo_mode: true,
  max_tick_gap_sec: 3600,
  max_clock_jump_sec: DAY,
  provider_outage_pause_sec: 2 * DAY,
};

const productionPreset: PolicyInput = {
  heartbeat_interval_sec: 30 * DAY,
  warning_duration_sec: 7 * DAY,
  grace_duration_sec: 7 * DAY,
  verification_timeout_sec: 30 * DAY,
  objection_duration_sec: 2 * DAY,
  max_passive_streak_sec: 30 * DAY,
  required_witness_quorum: 1,
  confirm_no_witness_risk: false,
  max_tick_gap_sec: 3600,
  max_clock_jump_sec: DAY,
  provider_outage_pause_sec: 2 * DAY,
};

const debugPreset: PolicyInput = {
  heartbeat_interval_sec: 3600,
  warning_duration_sec: 1800,
  grace_duration_sec: 1800,
  verification_timeout_sec: 7200,
  objection_duration_sec: 1800,
  max_passive_streak_sec: 7200,
  required_witness_quorum: 1,
  confirm_no_witness_risk: false,
  max_tick_gap_sec: 600,
  max_clock_jump_sec: 3600,
  provider_outage_pause_sec: 900,
};

type NumericPolicyKey = Exclude<keyof PolicyInput, "confirm_no_witness_risk" | "solo_mode" | "deployment_mode">;
type PolicyDraft = Record<NumericPolicyKey, string> & {
  confirm_no_witness_risk: boolean;
  deployment_mode: DeploymentMode;
};

const AUTH_PRIORITY_LABELS: Record<AuthPriority, string> = {
  PASSKEY_FIRST: "通行密钥优先",
  BALANCED: "同时显示",
  PASSWORD_FIRST: "密码优先",
};

const DEPLOYMENT_MODE_OPTIONS: Array<{
  id: DeploymentMode;
  icon: typeof Cloud;
  title: string;
  desc: string;
}> = [
  { id: "DUAL_CORE", icon: Cloud, title: "云端 + Mac", desc: "云端计时，Mac 负责本机交接。" },
  { id: "MAC_STANDALONE", icon: Laptop, title: "仅 Mac", desc: "允许休眠，唤醒后先预警。" },
  { id: "CLOUD_ONLY", icon: Server, title: "仅云端", desc: "云端计时并发送邮件。" },
];

function choiceStyle(selected: boolean, caution = false) {
  return cx("ag-choice", selected && "is-active", caution && "is-caution");
}

interface PolicyFieldDefinition {
  key: NumericPolicyKey;
  label: string;
  group: "schedule" | "checkin" | "protection";
}

const policyFields: PolicyFieldDefinition[] = [
  { key: "heartbeat_interval_sec", label: "签到周期", group: "schedule" },
  { key: "warning_duration_sec", label: "预警等待时长", group: "schedule" },
  { key: "grace_duration_sec", label: "冷静确认期", group: "schedule" },
  { key: "required_witness_quorum", label: "所需见证人数", group: "schedule" },
  { key: "verification_timeout_sec", label: "见证核实时限", group: "schedule" },
  { key: "objection_duration_sec", label: "最终异议窗口", group: "schedule" },
  { key: "max_passive_streak_sec", label: "本人签到间隔上限", group: "checkin" },
  { key: "max_tick_gap_sec", label: "最大调度间隔", group: "protection" },
  { key: "max_clock_jump_sec", label: "最大时钟跳变", group: "protection" },
  { key: "provider_outage_pause_sec", label: "邮件故障保护窗口", group: "protection" },
];

function defaultUnitsForPolicy(policy: PolicyInput): Record<NumericPolicyKey, TimeUnit> {
  return {
    heartbeat_interval_sec: bestUnitForSeconds(policy.heartbeat_interval_sec),
    warning_duration_sec: bestUnitForSeconds(policy.warning_duration_sec),
    grace_duration_sec: bestUnitForSeconds(policy.grace_duration_sec),
    verification_timeout_sec: bestUnitForSeconds(policy.verification_timeout_sec),
    objection_duration_sec: bestUnitForSeconds(policy.objection_duration_sec),
    max_passive_streak_sec: bestUnitForSeconds(policy.max_passive_streak_sec),
    required_witness_quorum: "seconds",
    max_tick_gap_sec: bestUnitForSeconds(policy.max_tick_gap_sec),
    max_clock_jump_sec: bestUnitForSeconds(policy.max_clock_jump_sec),
    provider_outage_pause_sec: bestUnitForSeconds(policy.provider_outage_pause_sec),
  };
}

function defaultDisplayForPolicy(policy: PolicyInput, units: Record<NumericPolicyKey, TimeUnit>): Record<NumericPolicyKey, string> {
  const out = {} as Record<NumericPolicyKey, string>;
  for (const f of policyFields) {
    const val = policy[f.key];
    if (f.key === "required_witness_quorum") {
      out[f.key] = String(val);
    } else {
      out[f.key] = policyTimeDisplay(val, units[f.key]);
    }
  }
  return out;
}

const advanceOptions = [
  { label: "+30 分钟", seconds: 1800 },
  { label: "+1 小时", seconds: 3600 },
  { label: "+7 天", seconds: 7 * DAY },
  { label: "+30 天", seconds: 30 * DAY },
];

interface ConsoleOutletContext {
  refreshOverview: () => Promise<void>;
  overview: PulseOverview | null;
  overviewError: string;
  applyPulse: (pulse: PulseState | null, clock?: Pick<PulseOverview, "server_time_utc" | "clock_offset_sec">) => void;
}

interface DebugAdvanceResponse {
  pulse: PulseState;
  server_time_utc: string;
  clock_offset_sec: number;
}

interface DebugTickResponse {
  pulse: PulseState;
  outbox_dispatched: number;
  server_time_utc: string;
}

function policyFromPulse(pulse: PulseState): PolicyInput {
  return {
    deployment_mode: pulse.deployment_mode ?? "DUAL_CORE",
    heartbeat_interval_sec: pulse.heartbeat_interval_sec,
    warning_duration_sec: pulse.warning_duration_sec,
    grace_duration_sec: pulse.grace_duration_sec,
    verification_timeout_sec: pulse.verification_timeout_sec,
    objection_duration_sec: pulse.objection_duration_sec,
    max_passive_streak_sec: pulse.max_passive_streak_sec,
    required_witness_quorum: pulse.required_witness_quorum,
    confirm_no_witness_risk: pulse.required_witness_quorum === 0 && pulse.allow_no_witness_release,
    max_tick_gap_sec: pulse.max_tick_gap_sec,
    max_clock_jump_sec: pulse.max_clock_jump_sec,
    provider_outage_pause_sec: pulse.provider_outage_pause_sec,
  };
}

function policyToDraft(policy: PolicyInput): PolicyDraft {
  return {
    deployment_mode: policy.deployment_mode ?? "DUAL_CORE",
    heartbeat_interval_sec: String(policy.heartbeat_interval_sec),
    warning_duration_sec: String(policy.warning_duration_sec),
    grace_duration_sec: String(policy.grace_duration_sec),
    verification_timeout_sec: String(policy.verification_timeout_sec),
    objection_duration_sec: String(policy.objection_duration_sec),
    max_passive_streak_sec: String(policy.max_passive_streak_sec),
    required_witness_quorum: String(policy.required_witness_quorum),
    confirm_no_witness_risk: policy.confirm_no_witness_risk,
    max_tick_gap_sec: String(policy.max_tick_gap_sec),
    max_clock_jump_sec: String(policy.max_clock_jump_sec),
    provider_outage_pause_sec: String(policy.provider_outage_pause_sec),
  };
}

function draftToPolicy(draft: PolicyDraft): PolicyInput {
  return {
    deployment_mode: draft.deployment_mode,
    heartbeat_interval_sec: Number(draft.heartbeat_interval_sec),
    warning_duration_sec: Number(draft.warning_duration_sec),
    grace_duration_sec: Number(draft.grace_duration_sec),
    verification_timeout_sec: Number(draft.verification_timeout_sec),
    objection_duration_sec: Number(draft.objection_duration_sec),
    max_passive_streak_sec: Number(draft.max_passive_streak_sec),
    required_witness_quorum: Number(draft.required_witness_quorum),
    confirm_no_witness_risk: draft.confirm_no_witness_risk,
    solo_mode: Number(draft.required_witness_quorum) === 0 && draft.confirm_no_witness_risk,
    max_tick_gap_sec: Number(draft.max_tick_gap_sec),
    max_clock_jump_sec: Number(draft.max_clock_jump_sec),
    provider_outage_pause_sec: Number(draft.provider_outage_pause_sec),
  };
}

type PolicyIssue = { key: NumericPolicyKey | "confirm_no_witness_risk"; message: string };

function validatePolicyDraft(draft: PolicyDraft): PolicyIssue | null {
  for (const field of policyFields) {
    const raw = draft[field.key].trim();
    const value = Number(raw);
    if (!raw || !Number.isSafeInteger(value)) return { key: field.key, message: `${field.label}须为整数` };
    if (field.key === "required_witness_quorum") {
      if (value < 0 || value > 10) return { key: field.key, message: "所需见证人数须在 0 到 10 之间" };
    } else {
      const minimum = field.key === "max_clock_jump_sec" ? 300 : 60;
      if (value < minimum || value > MAX_POLICY_SECONDS) {
        return { key: field.key, message: `${field.label}须在 ${minimum} 秒至 10 年之间` };
      }
    }
  }
  const tickGap = Number(draft.max_tick_gap_sec);
  const clockJump = Number(draft.max_clock_jump_sec);
  if (tickGap > clockJump) {
    return { key: "max_tick_gap_sec", message: "最大调度间隔不能大于最大时钟跳变" };
  }
  const maxAllowedJump = draft.deployment_mode === "MAC_STANDALONE" ? 30 * DAY : 7 * DAY;
  if (clockJump > maxAllowedJump) {
    return {
      key: "max_clock_jump_sec",
      message: draft.deployment_mode === "MAC_STANDALONE"
        ? "本机休眠容忍模式下，最大时钟跳变上限为 30 天"
        : "7×24 云端模式下，最大时钟跳变上限为 7 天",
    };
  }
  if (Number(draft.required_witness_quorum) === 0 && !draft.confirm_no_witness_risk) {
    return { key: "confirm_no_witness_risk", message: "请先勾选无见证人的风险确认。" };
  }
  return null;
}

function mailActions(body: string) {
  const actions: Array<{ path: "/quick-checkin" | "/verify"; token: string }> = [];
  const seen = new Set<string>();
  const pattern = /(?:\/quick-checkin|\/verify)#token=([A-Za-z0-9_-]+)/g;
  for (const match of body.matchAll(pattern)) {
    const path = match[0].startsWith("/verify") ? "/verify" as const : "/quick-checkin" as const;
    const token = match[1];
    const key = `${path}:${token}`;
    if (!seen.has(key)) {
      seen.add(key);
      actions.push({ path, token });
    }
  }
  return actions;
}

function formatOffset(seconds: number) {
  if (seconds === 0) return "无偏移";
  return `${seconds > 0 ? "+" : "−"}${formatDuration(Math.abs(seconds))}`;
}

function presetForMode(preset: PolicyInput, mode: DeploymentMode): PolicyInput {
  return {
    ...preset,
    deployment_mode: mode,
    max_clock_jump_sec: mode === "MAC_STANDALONE" && preset !== debugPreset ? 30 * DAY : preset.max_clock_jump_sec,
  };
}

function matchesPolicyFields(draft: PolicyDraft, policy: PolicyInput) {
  return policyFields.every(({ key }) => draft[key].trim() !== "" && Number(draft[key]) === policy[key]);
}

function matchesPolicy(draft: PolicyDraft, policy: PolicyInput) {
  return draft.deployment_mode === (policy.deployment_mode ?? "DUAL_CORE") &&
    draft.confirm_no_witness_risk === policy.confirm_no_witness_risk &&
    matchesPolicyFields(draft, policy);
}

function detectPolicyPreset(draft: PolicyDraft): "standard" | "solo" | "custom" {
  const matches = (preset: PolicyInput) => matchesPolicyFields(draft, presetForMode(preset, draft.deployment_mode));
  if (matches(productionPreset)) return "standard";
  if (matches(soloLightPreset)) return "solo";
  return "custom";
}

export default function Workbench() {
  const { profile, bootstrap, vault, refreshProfile, refreshBootstrap } = useAuth();
  const { toast } = useToast();
  const navigate = useNavigate();
  const location = useLocation();
  const { overview: data, overviewError, refreshOverview, applyPulse } = useOutletContext<ConsoleOutletContext>();
  const passkeys = useAsyncData(signal => api<PasskeyItem[]>("/api/v1/auth/passkeys", { signal }), []);
  // Bootstrap is only a sizing hint. Display the count from the current list.
  const passkeyRows = Math.min(10, passkeys.data?.length ?? bootstrap?.passkey_count ?? 0);
  const hasPasskeys = passkeyRows > 0;
  const [priorityBusy, setPriorityBusy] = useState(false);
  const [priorityError, setPriorityError] = useState("");
  const currentAuthPriority: AuthPriority = profile?.auth_priority ?? bootstrap?.auth_priority ?? "PASSKEY_FIRST";
  const b1SplitEnabled = profile?.recovery_require_kill_switch ?? bootstrap?.recovery_require_kill_switch ?? true;
  const debugMode = data?.debug_mode === true;
  const mailbox = useAsyncData(
    () => debugMode ? api<DebugMail[]>("/api/v1/debug/mailbox") : Promise.resolve([]),
    [debugMode],
  );

  const [draft, setDraft] = useState<PolicyDraft>(() => policyToDraft(productionPreset));
  const [fieldUnits, setFieldUnits] = useState<Record<NumericPolicyKey, TimeUnit>>(() => defaultUnitsForPolicy(productionPreset));
  const [fieldDisplay, setFieldDisplay] = useState<Record<NumericPolicyKey, string>>(() =>
    defaultDisplayForPolicy(productionPreset, defaultUnitsForPolicy(productionPreset)),
  );
  const [savedPolicy, setSavedPolicy] = useState<PolicyInput | null>(null);
  const policyDirty = savedPolicy !== null && !matchesPolicy(draft, savedPolicy);
  const [policySaving, setPolicySaving] = useState(false);
  const [policyError, setPolicyError] = useState<string | PolicyIssue>("");
  const issue = typeof policyError === "string" ? null : policyError;
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const firstTimeField = useRef<HTMLInputElement>(null);

  function editSchedule() {
    setAdvancedOpen(true);
    requestAnimationFrame(() => firstTimeField.current?.focus());
  }
  const [customSeconds, setCustomSeconds] = useState("3600");
  const [autoStepSec, setAutoStepSec] = useState("");
  const [debugBusy, setDebugBusy] = useState("");
  const [debugError, setDebugError] = useState("");
  const [passkeyLabel, setPasskeyLabel] = useState("");
  const defaultPasskeyPlaceholder = (() => {
    if (typeof navigator === "undefined") return "我的设备";
    const ua = navigator.userAgent;
    if (/iPhone/i.test(ua)) return "我的 iPhone";
    if (/iPad/i.test(ua)) return "我的 iPad";
    if (/Macintosh|Mac OS/i.test(ua)) return "我的 Mac";
    if (/Android/i.test(ua)) return "我的手机";
    return "我的设备";
  })();
  const policyDirtyRef = useRef(policyDirty);
  policyDirtyRef.current = policyDirty;
  useEffect(() => registerSettingsDraftGuard(() => policyDirtyRef.current), []);
  const [passkeyBusy, setPasskeyBusy] = useState("");
  const [passkeyError, setPasskeyError] = useState("");
  const passkeySection = useRef<HTMLElement>(null);
  const passkeyHighlighted = location.hash === "#passkey";
  const [justBoundPasskey, setJustBoundPasskey] = useState(false);
  const [deletePasskeyTarget, setDeletePasskeyTarget] = useState<PasskeyItem | null>(null);
  const [unlockModalForPRF, setUnlockModalForPRF] = useState(false);
  const [pendingPRFTarget, setPendingPRFTarget] = useState<PasskeyItem | null>(null);
  const passkeyIssue = getPasskeyContextIssue();

  const hasOverview = Boolean(data);
  const pulse = data?.pulse;
  const policyLocked = Boolean(overviewError) || pulse?.status !== "ACTIVE";
  const activePreset = detectPolicyPreset(draft);

  useLayoutEffect(() => {
    const section = passkeySection.current;
    if (!passkeyHighlighted || !hasOverview || !section) return;
    // Finish the deep link before painting. A delayed smooth scroll can
    // keep moving the next page if the user switches tabs immediately.
    section.focus({ preventScroll: true });
    section.scrollIntoView({ behavior: "instant", block: "start" });
  }, [passkeyHighlighted, location.key, hasOverview]);

  function syncPolicyForm(policy: PolicyInput) {
    const units = defaultUnitsForPolicy(policy);
    setDraft(policyToDraft(policy));
    setFieldUnits(units);
    setFieldDisplay(defaultDisplayForPolicy(policy, units));
  }

  useLayoutEffect(() => {
    if (!pulse || policyDirty) return;
    const next = policyFromPulse(pulse);
    // A clock tick or a successful poll must not reset the user's display units.
    if (savedPolicy && matchesPolicy(policyToDraft(savedPolicy), next)) return;
    setSavedPolicy(next);
    syncPolicyForm(next);
  }, [pulse, policyDirty, savedPolicy]);

  useEffect(() => {
    if (vault && pendingPRFTarget) {
      const target = pendingPRFTarget;
      setPendingPRFTarget(null);
      void upgradePasskeyPRF(target);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [vault, pendingPRFTarget]);

  async function updateAuthPriority(next: AuthPriority) {
    if (next === currentAuthPriority || priorityBusy) return;
    setPriorityBusy(true);
    setPriorityError("");
    try {
      await api("/api/v1/auth/security-policy", {
        method: "PATCH",
        body: JSON.stringify({ auth_priority: next }),
      });
      await Promise.all([refreshProfile(), refreshBootstrap()]);
      toast(`已切换为「${AUTH_PRIORITY_LABELS[next]}」`);
    } catch (reason) {
      setPriorityError(errorMessage(reason));
    } finally {
      setPriorityBusy(false);
    }
  }

  async function bindPasskey(event: FormEvent) {
    event.preventDefault();
    const resolvedLabel = passkeyLabel.trim() || defaultPasskeyPlaceholder;
    if (new TextEncoder().encode(resolvedLabel).length > 64) {
      setPasskeyError("设备名称过长，请缩短至 64 字节以内（约 21 个汉字）。");
      event.currentTarget.querySelector("input")?.focus();
      return;
    }
    setPasskeyBusy("register");
    setPasskeyError("");
    try {
      const reg = await registerPasskey(resolvedLabel, vault?.kek ?? null);
      setPasskeyLabel("");
      setJustBoundPasskey(true);
      passkeys.reload();
      await refreshBootstrap();
      void refreshOverview();
      if (reg.prf_enabled) {
        toast("已绑定，可用于解锁信匣");
      } else if (vault && reg.prf_supported_by_authenticator && reg.prf_salt_b64url) {
        toast("已绑定，可继续启用信匣解锁");
      } else {
        toast("已绑定，可用于登录和签到");
      }
    } catch (reason) {
      const message = errorMessage(reason);
      setPasskeyError(message);
      toast(message, "error");
    } finally {
      setPasskeyBusy("");
    }
  }

  async function upgradePasskeyPRF(item: PasskeyItem) {
    if (!vault) {
      setPendingPRFTarget(item);
      setUnlockModalForPRF(true);
      return;
    }
    if (!item.prf_salt_b64url) {
      return setPasskeyError("密钥版本较旧，请移除后重新绑定");
    }
    setPasskeyBusy(`prf:${item.id}`);
    setPasskeyError("");
    try {
      await enablePasskeyVaultWrap(item.id, item.prf_salt_b64url, item.transports, vault.kek);
      passkeys.reload();
      toast(`「${item.label}」已启用信匣解锁`);
    } catch (reason) {
      const message = errorMessage(reason);
      setPasskeyError(message);
      toast(message, "error");
    } finally {
      setPasskeyBusy("");
    }
  }

  async function removePasskey() {
    if (!deletePasskeyTarget) return;
    const target = deletePasskeyTarget;
    setPasskeyBusy(`delete:${target.id}`);
    setPasskeyError("");
    try {
      await api(`/api/v1/auth/passkeys/${encodeURIComponent(target.id)}`, { method: "DELETE" });
      setDeletePasskeyTarget(null);
      setJustBoundPasskey(false);
      passkeys.reload();
      await refreshBootstrap();
      void refreshOverview();
      toast(`已移除通行密钥「${target.label}」`);
    } catch (reason) {
      const message = errorMessage(reason);
      setPasskeyError(message);
      toast(message, "error");
    } finally {
      setPasskeyBusy("");
    }
  }

  function updatePolicyValue(key: NumericPolicyKey, value: string) {
    setDraft((current) => ({
      ...current,
      [key]: value,
      ...(key === "required_witness_quorum" && Number(value) > 0 ? { confirm_no_witness_risk: false } : {}),
    }));
    setPolicyError("");
  }

  function selectDeploymentMode(mode: DeploymentMode) {
    if (policyLocked || policySaving || mode === draft.deployment_mode) return;
    const prevIsMac = draft.deployment_mode === "MAC_STANDALONE";
    const nextIsMac = mode === "MAC_STANDALONE";
    if (prevIsMac === nextIsMac) {
      setDraft((current) => ({ ...current, deployment_mode: mode }));
    } else {
      const nextJump = nextIsMac ? 30 * DAY : DAY;
      const nextGap = 3600;
      const jumpUnit = bestUnitForSeconds(nextJump);
      const gapUnit = bestUnitForSeconds(nextGap);
      setDraft((current) => ({
        ...current,
        deployment_mode: mode,
        max_tick_gap_sec: String(nextGap),
        max_clock_jump_sec: String(nextJump),
      }));
      setFieldUnits((current) => ({
        ...current,
        max_tick_gap_sec: gapUnit,
        max_clock_jump_sec: jumpUnit,
      }));
      setFieldDisplay((current) => ({
        ...current,
        max_tick_gap_sec: policyTimeDisplay(nextGap, gapUnit),
        max_clock_jump_sec: policyTimeDisplay(nextJump, jumpUnit),
      }));
    }
    setPolicyError("");
  }

  function applyPreset(preset: PolicyInput, label: string) {
    if (policyLocked || policySaving) return;
    const next = presetForMode(preset, draft.deployment_mode);
    if (matchesPolicy(draft, next)) return;
    syncPolicyForm(next);
    setPolicyError("");
    if (savedPolicy && matchesPolicy(policyToDraft(savedPolicy), next)) return;
    toast(`已选${label}，保存后生效`);
  }

  async function savePolicy(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!policyDirty || policySaving) return;
    const validation = validatePolicyDraft(draft);
    if (validation) {
      const invalid = event.currentTarget.elements.namedItem(validation.key);
      if (validation.key !== "confirm_no_witness_risk") setAdvancedOpen(true);
      setPolicyError(validation);
      requestAnimationFrame(() => {
        if (invalid instanceof HTMLInputElement && invalid.isConnected) {
          invalid.focus({ preventScroll: true });
          invalid.scrollIntoView({ block: "center", behavior: "instant" });
        }
      });
      return;
    }
    if (overviewError) return setPolicyError("请先刷新状态");
    if (policyLocked) return setPolicyError("仅在平安在线状态下允许修改设置");
    setPolicySaving(true);
    setPolicyError("");
    try {
      const updated = await api<PulseState>("/api/v1/pulse/policy", {
        method: "PUT",
        body: JSON.stringify(draftToPolicy(draft)),
      });
      applyPulse(updated);
      const next = policyFromPulse(updated);
      setSavedPolicy(next);
      syncPolicyForm(next);
      toast("签到周期已保存");
    } catch (reason) {
      setPolicyError(errorMessage(reason));
    } finally {
      setPolicySaving(false);
    }
  }

  async function advanceClock(seconds: number, operation: string) {
    const step = autoStepSec.trim() ? Number(autoStepSec) : 0;
    if (!Number.isSafeInteger(seconds) || seconds <= 0 || seconds > 365 * DAY) return setDebugError("推进时长须在 1 秒至 365 天之间");
    if (!Number.isSafeInteger(step) || step < 0) return setDebugError("分步间隔须为正整数");
    if (step > 0 && Math.floor(seconds / step) > 200) return setDebugError("分步次数不能超过 200 步");
    setDebugBusy(operation);
    setDebugError("");
    try {
      const result = await api<DebugAdvanceResponse>("/api/v1/debug/advance-clock", {
        method: "POST",
        body: JSON.stringify({ seconds, ...(step > 0 ? { auto_step_sec: step } : {}) }),
      });
      applyPulse(result.pulse, { server_time_utc: result.server_time_utc, clock_offset_sec: result.clock_offset_sec });
      mailbox.reload();
      toast(`已推进 ${formatDuration(seconds)} · ${pulseLabels[result.pulse.status]}`);
    } catch (reason) {
      const message = errorMessage(reason);
      setDebugError(message);
      toast(message, "error");
    } finally {
      setDebugBusy("");
    }
  }

  async function runTick() {
    setDebugBusy("tick");
    setDebugError("");
    try {
      const result = await api<DebugTickResponse>("/api/v1/debug/tick", { method: "POST" });
      applyPulse(result.pulse, { server_time_utc: result.server_time_utc });
      mailbox.reload();
      toast(`已检查，处理了 ${result.outbox_dispatched} 封邮件`);
    } catch (reason) {
      const message = errorMessage(reason);
      setDebugError(message);
      toast(message, "error");
    } finally {
      setDebugBusy("");
    }
  }

  async function resetClock() {
    if (!pulse || !data?.clock_offset_sec || debugBusy || overviewError) return;
    setDebugBusy("reset");
    setDebugError("");
    try {
      const result = await resetDebugClock(pulse.status);
      applyPulse(result.pulse, result.clock);
      if (result.kind === "checked-in") toast(result.message);
      else setDebugError(result.message);
    } catch (reason) {
      setDebugError(errorMessage(reason));
      void refreshOverview();
    } finally {
      setDebugBusy("");
    }
  }

  function downloadAttachment(mail: DebugMail) {
    if (!mail.attachment_json) return;
    const filename = mail.attachment_name.trim().replace(/[\\/]/g, "_") || `afterglow-${mail.id}.agbundle.json`;
    saveBlob(mail.attachment_json, filename, "application/json;charset=utf-8");
    toast(`已下载 ${filename}`);
  }

  const mails = mailbox.data ?? [];

  function renderField(field: PolicyFieldDefinition) {
    const numericValue = Number(draft[field.key]);
    const error = issue?.key === field.key ? issue.message : undefined;
    const inputProps = {
      name: field.key,
      "aria-invalid": error ? true : undefined,
      "aria-describedby": error ? "policy-input-error" : undefined,
    };
    const feedback = error && (
      <p id="policy-input-error" role="alert" className="text-xs leading-5 text-[#9f2a26]">{error}</p>
    );
    if (field.key === "required_witness_quorum") {
      return (
        <div key={field.key} className="space-y-1.5">
          <Field label={field.label} required>
            <input
              {...inputProps}
              aria-label={field.label}
              className="input mono"
              type="number"
              inputMode="numeric"
              min={0}
              max={10}
              step={1}
              value={draft[field.key]}
              onChange={(event) => updatePolicyValue(field.key, event.target.value)}
              disabled={policyLocked || policySaving}
              required
            />
          </Field>
          {feedback}
        </div>
      );
    }

    const unit = fieldUnits[field.key] ?? bestUnitForSeconds(Number.isFinite(numericValue) && numericValue > 0 ? numericValue : 3600);
    const displayValue = fieldDisplay[field.key] ?? (draft[field.key] ? policyTimeDisplay(numericValue, unit) : "");

    const hint = numericValue > 0 && unit !== bestUnitForSeconds(numericValue)
      ? `折合 ${formatDuration(numericValue)}`
      : undefined;
    return (
      <FieldGroup key={field.key} label={field.label} hint={hint} required>
        <div className="flex gap-1.5">
          <input
            className="input mono min-w-0 flex-1"
            {...inputProps}
            ref={field.key === "heartbeat_interval_sec" ? firstTimeField : undefined}
            aria-label={`${field.label}数值`}
            type="number"
            inputMode="decimal"
            min={0}
            step="any"
            value={displayValue}
            onChange={(event) => {
              const rawText = event.target.value;
              setFieldDisplay((current) => ({ ...current, [field.key]: rawText }));
              updatePolicyValue(field.key, policyTimeSeconds(rawText, unit));
            }}
            disabled={policyLocked || policySaving}
            required
          />
          <select
            className="input w-20 shrink-0 px-2.5"
            aria-label={`${field.label}单位`}
            value={unit}
            disabled={policyLocked || policySaving}
            onChange={(event) => {
              const nextUnit = event.target.value as TimeUnit;
              setFieldUnits((current) => ({ ...current, [field.key]: nextUnit }));
              const converted = draft[field.key] ? policyTimeDisplay(numericValue, nextUnit) : "";
              setFieldDisplay((current) => ({ ...current, [field.key]: converted }));
            }}
          >
            <option value="days">天</option>
            <option value="hours">小时</option>
            <option value="minutes">分钟</option>
            {(debugMode || unit === "seconds") && <option value="seconds">秒</option>}
          </select>
        </div>
        {feedback}
      </FieldGroup>
    );
  }

  return (
    <div className="page-enter space-y-8">
      <PageHeader
        title="常规与周期"
        summary={data && pulse ? (
          <>
            <span>每 {formatDuration(pulse.heartbeat_interval_sec)} 签到</span>
            {b1SplitEnabled && <StatusDot tone="green">双钥保护</StatusDot>}
          </>
        ) : !overviewError ? <span aria-hidden="true" className="h-[18px] w-32 rounded bg-[#ede8de]" /> : undefined}
      />

      {!data && !overviewError && (
        <div role="status">
          <span className="sr-only">正在读取设置</span>
          <div aria-hidden="true">
            <SectionTitle title="通行密钥" action={<span className="h-4 w-20 rounded bg-[#ede8de]" />} />
            <div className="card h-48 p-4 sm:h-36 sm:p-5">
              <div className="h-4 w-28 rounded bg-[#ede8de]" />
              <div className="mt-2 h-11 rounded-[8px] bg-[#f9f6f0]" />
            </div>
          </div>
        </div>
      )}
      {overviewError && <ErrorState message={data ? overviewError : "无法加载最新状态"} retry={() => void refreshOverview()} />}

      {data && pulse && (
        <div className="space-y-10">
          {/* 通行密钥与登录偏好 */}
          <section
            id="passkey"
            ref={passkeySection}
            aria-label="通行密钥"
            tabIndex={-1}
            className="scroll-mt-20 space-y-5"
          >
            <SectionTitle
              title="通行密钥"
              action={passkeys.data && !passkeys.error ? (
                <StatusDot className="min-w-[5.5rem]" tone={passkeys.data.length > 0 ? "green" : "neutral"}>
                  已绑定 {passkeys.data.length} / 10
                </StatusDot>
              ) : (
                <StatusDot className="min-w-[5.5rem]">{passkeys.error ? "未能同步" : "同步中…"}</StatusDot>
              )}
            />

            {justBoundPasskey && (
              <div className="modal-enter flex flex-wrap items-center justify-between gap-3 rounded-[10px] border border-[#bddfce] bg-[#edf6f1]/75 px-4 py-3 text-xs text-[#1e5f42]">
                <span className="font-serif-cn text-[13.5px] font-medium">
                  已绑定通行密钥。
                </span>
                <div className="flex items-center gap-2">
                  <Button type="button" size="sm" onClick={() => navigate("/vault")}>
                    写信
                  </Button>
                  <Button type="button" size="sm" variant="secondary" onClick={() => navigate("/")}>
                    返回此刻
                  </Button>
                </div>
              </div>
            )}

            {!isWebAuthnSupported() ? (
              <Notice tone="amber" title="浏览器不支持通行密钥">
                请尝试 Safari、Chrome 或 Edge。
              </Notice>
            ) : passkeyIssue?.kind === "loopback_ip" ? (
              <Notice tone="neutral" title="绑定通行密钥需使用本地域名">
                <div className="space-y-2.5">
                  <a
                    href={passkeyIssue.localhostUrl}
                    className="inline-flex h-9 items-center gap-1.5 rounded-[8px] border border-[var(--color-border,rgba(20,22,31,0.11))] bg-[#fffefb] px-3.5 text-xs font-semibold text-[var(--color-ink,#14161f)] transition hover:bg-[var(--color-surface-subtle,#f2ede4)]"
                  >
                    <Fingerprint size={14} />用 localhost 打开
                  </a>
                </div>
              </Notice>
            ) : passkeyIssue?.kind === "lan_or_http" ? (
              <Notice tone="amber" title="当前地址不支持通行密钥">
                本机用 localhost，远程用 HTTPS 域名。仍可用密码登录。
              </Notice>
            ) : (
              <div className={cx("grid items-start gap-5", hasPasskeys && "lg:grid-cols-[minmax(0,0.88fr)_minmax(0,1.12fr)]")}>
                <form
                  onSubmit={bindPasskey}
                  className={cx(
                    "card grid items-end gap-3 p-4 sm:p-5",
                    !hasPasskeys && "sm:grid-cols-[1fr_auto]",
                    passkeyHighlighted && "passkey-warm-highlight",
                  )}
                >
                  <Field label="设备名称（可选）">
                    <input
                      className="input"
                      value={passkeyLabel}
                      onChange={(e) => { setPasskeyLabel(e.target.value); setPasskeyError(""); }}
                      maxLength={64}
                      placeholder={defaultPasskeyPlaceholder}
                    />
                  </Field>
                  {vault ? (
                    <p className={cx("text-xs leading-5 text-[#1e5f42]", !hasPasskeys && "sm:col-span-2 sm:row-start-2")}>
                      设备支持时将同时启用信匣解锁。
                    </p>
                  ) : (
                    <p className={cx("text-xs leading-5 text-[var(--color-ink-secondary,#4a4e5c)]", !hasPasskeys && "sm:col-span-2 sm:row-start-2")}>
                      如需用通行密钥解锁信匣，请先
                      <button
                        type="button"
                        onClick={() => { setPendingPRFTarget(null); setUnlockModalForPRF(true); }}
                        className="ag-text-hit mx-1 font-medium text-[var(--color-ink,#14161f)] underline underline-offset-4"
                      >
                        解锁信匣
                      </button>
                      再绑定。
                    </p>
                  )}
                  <Button
                    type="submit"
                    size="md"
                    variant={hasPasskeys ? "secondary" : "primary"}
                    className="w-full"
                    loading={passkeyBusy === "register"}
                    disabled={Boolean(passkeyBusy)}
                  >
                    <Fingerprint size={16} />绑定这台设备
                  </Button>
                </form>

                {passkeys.loading && !passkeys.data ? hasPasskeys && (
                  <div aria-hidden="true" className="card px-4 sm:px-5">
                    {Array.from({ length: passkeyRows }, (_, index) => (
                      <div key={index} className="h-[131px] py-4 sm:h-[123px]">
                        <div className="h-4 w-36 rounded bg-[#ede8de]" />
                        <div className="mt-3 h-3.5 w-3/4 rounded bg-[#ede8de]" />
                      </div>
                    ))}
                  </div>
                ) : passkeys.error ? (
                  <ErrorState message={`设备加载失败，${passkeys.error}`} retry={passkeys.reload} />
                ) : passkeys.data?.length ? (
                  <ul className="card px-4 sm:px-5">
                    {(passkeys.data ?? []).map((item) => (
                      <li key={item.id} className="space-y-2.5 py-4 text-xs">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <span className="[overflow-wrap:anywhere] text-[14px] font-medium text-[var(--color-ink,#14161f)]">{item.label}</span>
                          <StatusDot tone={item.prf_enabled ? "green" : "neutral"}>
                            {item.prf_enabled ? "可解锁信匣" : "登录与签到"}
                          </StatusDot>
                        </div>
                        <div className="tabular-nums flex flex-wrap items-center gap-x-4 gap-y-1 text-[11.5px] text-[var(--color-ink-muted,#646875)]">
                          <span>绑定 {formatDate(item.created_utc, false)}</span>
                          <span>{item.last_used_utc ? `上次使用 ${formatDate(item.last_used_utc, false)}` : "尚未使用"}</span>
                        </div>
                        <div className="flex flex-wrap items-center gap-2 pt-0.5">
                          <Button
                            type="button"
                            size="sm"
                            variant="secondary"
                            loading={passkeyBusy === `prf:${item.id}`}
                            disabled={Boolean(passkeyBusy)}
                            onClick={() => void upgradePasskeyPRF(item)}
                          >
                            <LockKeyholeOpen size={13} />
                            {item.prf_enabled ? "更新信匣解锁" : "启用信匣解锁"}
                          </Button>
                          <Button
                            type="button"
                            size="sm"
                            variant="ghost"
                            className="text-[#9f2a26] hover:bg-[#fdf1f0] hover:text-[#9f2a26]"
                            disabled={Boolean(passkeyBusy)}
                            onClick={() => { setPasskeyError(""); setDeletePasskeyTarget(item); }}
                          >
                            <Trash2 size={14} />移除
                          </Button>
                        </div>
                      </li>
                    ))}
                  </ul>
                ) : null}
              </div>
            )}
            {passkeyError && <ErrorState message={passkeyError} />}

            <div className="ag-preference">
              <div className="ag-preference-label" id="login-preference">登录偏好</div>
              <div className="ag-choice-set grid-cols-3" role="group" aria-labelledby="login-preference">
                {(Object.keys(AUTH_PRIORITY_LABELS) as AuthPriority[]).map((id) => (
                  <button
                    key={id}
                    type="button"
                    aria-pressed={currentAuthPriority === id}
                    disabled={priorityBusy}
                    onClick={() => void updateAuthPriority(id)}
                    className={choiceStyle(currentAuthPriority === id)}
                  >
                    {AUTH_PRIORITY_LABELS[id]}
                  </button>
                ))}
              </div>
              {priorityError && <ErrorState message={priorityError} />}
            </div>
          </section>

          <form onSubmit={savePolicy} onInvalidCapture={() => setAdvancedOpen(true)} className="space-y-5">
            <SectionTitle
              title="运行方式"
              action={
                (pulse.deployment_mode ?? "DUAL_CORE") !== draft.deployment_mode ? (
                  <span className="text-xs text-[var(--color-ink-muted)]">
                    当前使用 {DEPLOYMENT_MODE_OPTIONS.find((option) => option.id === (pulse.deployment_mode ?? "DUAL_CORE"))?.title}
                  </span>
                ) : undefined
              }
            />

            {policyLocked && <Notice tone="amber">{overviewError ? "刷新状态后可保存。" : pulse.status === "PAUSED_ANOMALY" ? "请回「此刻」核查暂停原因。" : "请先回「此刻」核对状态，再修改周期。"}</Notice>}

            <div className="ag-runtime-options" role="group" aria-label="运行方式">
              {DEPLOYMENT_MODE_OPTIONS.map(({ id, title, desc, icon: Icon }) => {
                const selected = draft.deployment_mode === id;
                return (
                  <button
                    key={id}
                    type="button"
                    aria-label={title}
                    aria-describedby={`mode-description-${id}`}
                    aria-pressed={selected}
                    disabled={policyLocked || policySaving}
                    onClick={() => selectDeploymentMode(id)}
                  >
                    <span className="ag-runtime-title">
                      <Icon size={16} strokeWidth={1.7} aria-hidden="true" />
                      {title}
                      {selected && <span className="ag-runtime-check" aria-hidden="true"><Check size={12} strokeWidth={2.5} /></span>}
                    </span>
                    <span id={`mode-description-${id}`} className="ag-runtime-copy">{desc}</span>
                  </button>
                );
              })}
            </div>
            {draft.deployment_mode === "CLOUD_ONLY" && (data.active_executor_agent_count ?? 0) > 0 && (
              <Notice tone="amber">
                {data.active_executor_agent_count} 台 Mac 仍可执行交接。如需停用，请到「Mac 伴侣」吊销令牌。
              </Notice>
            )}
            {draft.deployment_mode === "MAC_STANDALONE" && Number(draft.required_witness_quorum) > 0 && (
              <Notice tone="amber">
                请确认 {draft.required_witness_quorum} 位见证人能远程打开本机核实页。
              </Notice>
            )}
            {draft.deployment_mode === "MAC_STANDALONE" && (
              <Disclosure
                summary="Mac 开机自启"
                className="ag-guide"
              >
                <div className="mt-2 space-y-2 pb-1 text-xs leading-5 text-[var(--color-ink-secondary,#4a4e5c)]">
                  <p>在 Mac 终端运行，默认仅监听本机。</p>
                  <pre className="mono overflow-x-auto rounded-[6px] border border-[var(--color-border,rgba(20,22,31,0.1))] bg-[var(--color-canvas,#f9f6f0)] p-2.5 text-[11px] text-[var(--color-ink,#14161f)]">
{`mkdir -p ~/.afterglow/data ~/.afterglow/logs && chmod 700 ~/.afterglow ~/.afterglow/data ~/.afterglow/logs
afterglow --print-launchd > ~/Library/LaunchAgents/io.afterglow.server.plist
chmod 600 ~/Library/LaunchAgents/io.afterglow.server.plist
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/io.afterglow.server.plist`}
                  </pre>
                  <p>长期合盖时可设置定时唤醒。断电期间本机无法守望。</p>
                </div>
              </Disclosure>
            )}

            <div className="ag-preference">
              <div className="ag-preference-label" id="checkin-preset">签到方案</div>
              <div className="ag-choice-set grid-cols-3" role="group" aria-labelledby="checkin-preset">
                <button
                  type="button"
                  aria-pressed={activePreset === "standard"}
                  disabled={policyLocked || policySaving}
                  onClick={() => { setAdvancedOpen(false); applyPreset(productionPreset, "亲友见证"); }}
                  className={choiceStyle(activePreset === "standard")}
                >
                  <span>亲友见证 <span className="block sm:inline">30 天</span></span>
                </button>
                <button
                  type="button"
                  aria-pressed={activePreset === "solo"}
                  disabled={policyLocked || policySaving}
                  onClick={() => { setAdvancedOpen(false); applyPreset(soloLightPreset, "独居守护"); }}
                  className={choiceStyle(activePreset === "solo", true)}
                >
                  <span>独居守护 <span className="block sm:inline">14 天</span></span>
                </button>
                <button
                  type="button"
                  aria-expanded={advancedOpen}
                  aria-controls="advanced-policy-fields"
                  aria-pressed={activePreset === "custom"}
                  disabled={policyLocked || policySaving}
                  onClick={editSchedule}
                  className={choiceStyle(activePreset === "custom")}
                >
                  <SlidersHorizontal size={14} className="hidden shrink-0 sm:block" aria-hidden="true" />
                  自定义
                </button>
              </div>
            </div>

            {Number(draft.required_witness_quorum) === 0 && (
              <label className="flex cursor-pointer items-start gap-2.5 rounded-[8px] border border-[var(--color-warm-border,#eed7be)] bg-[var(--color-warm-soft,#fbf2e8)]/55 p-3.5 text-xs text-[var(--color-ink,#14161f)]">
                <input
                  type="checkbox"
                  className="mt-0.5 h-4 w-4 shrink-0 accent-[var(--color-ink,#14161f)]"
                  name="confirm_no_witness_risk"
                  aria-invalid={issue?.key === "confirm_no_witness_risk" || undefined}
                  aria-describedby={issue?.key === "confirm_no_witness_risk" ? "policy-risk-error" : undefined}
                  checked={draft.confirm_no_witness_risk}
                  onChange={(event) => { setDraft((current) => ({ ...current, confirm_no_witness_risk: event.target.checked })); setPolicyError(""); }}
                  disabled={policyLocked || policySaving}
                />
                <span>我了解无见证人时可能误发，并会设置手机提醒。</span>
              </label>
            )}

            {issue?.key === "confirm_no_witness_risk" && (
              <p role="alert" id="policy-risk-error" className="text-xs leading-5 text-[#9f2a26]">{issue.message}</p>
            )}

            <Disclosure
              id="advanced-policy-fields"
              summary="高级时间设置"
              open={advancedOpen}
              onOpenChange={setAdvancedOpen}
              className="ag-guide ag-time-details"
            >
              <div className="space-y-6 pt-2">
                <div className="ag-policy-schedule grid min-w-0 items-end gap-x-5 gap-y-4 sm:grid-cols-2" role="group" aria-label="签到与见证">
                  {policyFields.filter((field) => field.group === "schedule").map(renderField)}
                </div>

                <div className="ag-passive-limit" role="group" aria-label="自动续期">
                  {policyFields.filter((field) => field.group === "checkin").map(renderField)}
                  <div className="ag-choice-set grid-cols-4" role="group" aria-label="常用间隔">
                    {[15, 30, 60, 90].map((days) => {
                      const sec = days * DAY;
                      const active = Number(draft.max_passive_streak_sec) === sec;
                      return (
                        <button
                          key={days}
                          type="button"
                          aria-pressed={active}
                          disabled={policyLocked || policySaving}
                          onClick={() => {
                            updatePolicyValue("max_passive_streak_sec", String(sec));
                            setFieldUnits((cur) => ({ ...cur, max_passive_streak_sec: "days" }));
                            setFieldDisplay((cur) => ({ ...cur, max_passive_streak_sec: String(days) }));
                          }}
                          className={choiceStyle(active)}
                        >
                          {days} 天
                        </button>
                      );
                    })}
                  </div>
                  <p className="text-xs leading-5 text-[#646875] sm:col-span-2">自动续期后仍需本人签到。</p>
                </div>

                <div className="space-y-3">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <h3 className="text-sm font-semibold text-[var(--color-ink)]">计时保护</h3>
                    {debugMode && (
                      <Button type="button" size="sm" variant="secondary" onClick={() => applyPreset(debugPreset, "测试 1 小时")} disabled={policyLocked || policySaving}>
                        <FlaskConical size={14} />测试 1 小时
                      </Button>
                    )}
                  </div>
                  <p className="text-xs leading-5 text-[#646875]">
                    当前{(pulse.runtime_profile ?? (pulse.deployment_mode === "MAC_STANDALONE" ? "DESKTOP_SLEEP_TOLERANT" : "SERVER_24X7")) === "DESKTOP_SLEEP_TOLERANT"
                      ? "允许本机休眠" : "按云端连续运行计时"}，时钟跳变上限 {formatDuration(pulse.max_clock_jump_sec)}。
                  </p>
                  <div className="ag-timing-protection">
                    {policyFields.filter((field) => field.group === "protection").map(renderField)}
                  </div>
                </div>
              </div>
            </Disclosure>

            {typeof policyError === "string" && policyError && <ErrorState message={policyError} />}

            <div className="flex flex-wrap items-center justify-between gap-3 pt-1">
              <Link to="/notifications" className="inline-flex min-h-11 items-center gap-1.5 text-xs font-medium text-[var(--color-ink-secondary,#4a4e5c)] transition hover:text-[var(--color-ink,#14161f)] hover:underline underline-offset-4">
                <Smartphone size={14} />手机提醒<ArrowUpRight size={13} />
              </Link>
              <div className="ml-auto flex items-center gap-2 sm:gap-3">
                {policyDirty && (
                  <Button type="button" variant="ghost" size="sm" disabled={policySaving} onClick={() => {
                    syncPolicyForm(savedPolicy);
                    setPolicyError("");
                    toast("已还原为保存的设置");
                  }}>还原</Button>
                )}
                <Button type="submit" size="md" variant={policyDirty ? "primary" : "secondary"} loading={policySaving} disabled={policyLocked || !policyDirty}>
                  <Save size={15} />保存设置
                </Button>
              </div>
            </div>
          </form>

          <DeviceSessionsCard />

          {/* 调试工作台（仅 debug_mode 展示） */}
          {debugMode && (
            <Disclosure summary="演练时钟与模拟收件箱" meta={<Badge tone="amber">DEBUG</Badge>} className="ag-guide">
              <div className="mb-4">
                <Notice tone="amber">仅限测试库，会写入记录。时钟归零不会撤销操作。</Notice>
              </div>
              <div className="grid gap-5 lg:grid-cols-[0.78fr_1.22fr]">
                <div className="rounded-[10px] border border-[var(--color-border,rgba(20,22,31,0.11))] bg-[#fffefb] p-4">
                  <div className="flex items-center gap-1.5 text-xs text-[var(--color-ink-muted,#646875)]"><Clock3 size={14} />模拟时间</div>
                  <div className="tabular-nums mt-1.5 text-base font-semibold text-[var(--color-ink,#14161f)]">{formatDate(data.server_time_utc)}</div>
                  <div className="mt-2 flex items-center justify-between text-xs text-[var(--color-ink-muted,#646875)]">
                    <span>当前偏移</span>
                    <StatusDot tone={data.clock_offset_sec ? "amber" : "neutral"}>{formatOffset(data.clock_offset_sec ?? 0)}</StatusDot>
                  </div>
                  <div className="mt-4 grid grid-cols-2 gap-2">
                    <Button variant="secondary" size="sm" onClick={() => void runTick()} loading={debugBusy === "tick"} disabled={Boolean(debugBusy)}>
                      <Play size={13} />检查状态
                    </Button>
                    <Button variant="secondary" size="sm" onClick={() => void resetClock()} loading={debugBusy === "reset"} disabled={Boolean(debugBusy || overviewError) || !data.clock_offset_sec}>
                      <RotateCcw size={13} />{resetLabel(pulse.status)}
                    </Button>
                  </div>
                </div>

                <div className="space-y-3">
                  <p className="text-xs leading-5 text-[#646875]">单步快进超过 {formatDuration(pulse.max_clock_jump_sec)} 可能触发时钟保护。</p>
                  <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                    {advanceOptions.map((option) => (
                      <Button key={option.seconds} variant="secondary" size="sm" onClick={() => void advanceClock(option.seconds, `advance:${option.seconds}`)} loading={debugBusy === `advance:${option.seconds}`} disabled={Boolean(debugBusy)}>
                        <Zap size={13} />{option.label}
                      </Button>
                    ))}
                  </div>
                  <div className="grid items-end gap-2.5 sm:grid-cols-[1fr_1fr_auto]">
                    <Field label="自定义推进（秒）">
                      <input className="input mono" type="number" min={1} max={365 * DAY} step={1} value={customSeconds} onChange={(event) => setCustomSeconds(event.target.value)} disabled={Boolean(debugBusy)} required />
                    </Field>
                    <Field label="分步间隔（可选）">
                      <input className="input mono" type="number" min={1} step={1} value={autoStepSec} onChange={(event) => setAutoStepSec(event.target.value)} placeholder="留空直接推进" disabled={Boolean(debugBusy)} />
                    </Field>
                    <Button size="md" variant="secondary" onClick={() => void advanceClock(Number(customSeconds), "advance:custom")} loading={debugBusy === "advance:custom"} disabled={Boolean(debugBusy)}>
                      推进
                    </Button>
                  </div>
                </div>
              </div>
              {debugError && <ErrorState message={debugError} />}

              <div className="space-y-3 pt-2">
                <div className="flex items-center justify-between gap-2">
                  <div className="text-xs font-semibold text-[var(--color-ink,#14161f)]">模拟收件箱</div>
                  <Button variant="ghost" size="sm" onClick={mailbox.reload} loading={mailbox.loading}><RefreshCw size={13} />刷新</Button>
                </div>
                {mailbox.loading && !mailbox.data ? (
                  <Loading />
                ) : mailbox.error ? (
                  <ErrorState message={`模拟收件箱加载失败：${mailbox.error}`} retry={mailbox.reload} />
                ) : mails.length === 0 ? (
                  <EmptyState title="暂无测试邮件" icon={<Inbox size={20} />} />
                ) : (
                  <div className="card px-4 sm:px-5">
                    {mails.map((mail) => {
                      const actions = mailActions(mail.body_text);
                      return (
                        <details key={mail.id} className="group">
                          <summary className="flex cursor-pointer list-none items-center gap-3 py-3.5 transition hover:bg-[var(--color-surface-subtle,#f2ede4)]/35">
                            <Mail size={15} className="shrink-0 text-[var(--color-ink-muted,#646875)]" />
                            <span className="min-w-0 flex-1">
                              <span className="block truncate text-xs font-medium text-[var(--color-ink,#14161f)]">{mail.subject || "（无主题）"}</span>
                              <span className="block truncate text-[11px] text-[var(--color-ink-muted,#646875)]">{mail.to_email} · {formatDate(mail.received_utc)}</span>
                            </span>
                            <ArrowUpRight size={14} className="shrink-0 text-[var(--color-ink-muted,#646875)] transition group-open:rotate-90" />
                          </summary>
                          <div className="pb-4 pl-7">
                            <pre className="scrollbar-thin max-h-72 overflow-auto whitespace-pre-wrap break-words rounded-[8px] border border-[var(--color-border,rgba(20,22,31,0.1))] bg-[#fffefb] p-3.5 font-sans text-xs leading-6 text-[var(--color-ink-secondary,#4a4e5c)]">
                              {mail.body_text || "（无正文）"}
                            </pre>
                            {(actions.length > 0 || mail.attachment_json) && (
                              <div className="mt-3 flex flex-wrap gap-2">
                                {actions.map((action, index) => (
                                  <Button key={`${action.path}:${index}`} size="sm" variant={action.path === "/quick-checkin" ? "success" : "secondary"} onClick={() => navigate({ pathname: action.path, hash: `#token=${encodeURIComponent(action.token)}` })}>
                                    {action.path === "/quick-checkin" ? <ShieldCheck size={14} /> : <KeyRound size={14} />}
                                    {action.path === "/quick-checkin" ? "打开快速报平安" : "打开见证核实"}
                                  </Button>
                                ))}
                                {mail.attachment_json && (
                                  <Button size="sm" variant="secondary" onClick={() => downloadAttachment(mail)}>
                                    <ArrowDownToLine size={14} />下载附件
                                  </Button>
                                )}
                              </div>
                            )}
                          </div>
                        </details>
                      );
                    })}
                  </div>
                )}
              </div>
            </Disclosure>
          )}
        </div>
      )}

      <Modal open={deletePasskeyTarget !== null} onClose={() => { if (!passkeyBusy) setDeletePasskeyTarget(null); }} title="确认移除通行密钥？">
        {deletePasskeyTarget && (
          <div className="space-y-4">
            <p className="text-sm leading-6 text-[var(--color-ink-secondary,#4a4e5c)]">
              移除后，「{deletePasskeyTarget.label}」不能再用于登录、签到或解锁信匣。主密码和恢复码仍有效。
            </p>
            {passkeyError && <ErrorState message={passkeyError} />}
            <div className="flex justify-end gap-2">
              <Button variant="secondary" onClick={() => setDeletePasskeyTarget(null)} disabled={Boolean(passkeyBusy)}>取消</Button>
              <Button variant="danger" onClick={() => void removePasskey()} loading={passkeyBusy === `delete:${deletePasskeyTarget.id}`}>确认移除</Button>
            </div>
          </div>
        )}
      </Modal>

      <Modal open={unlockModalForPRF} onClose={() => { setUnlockModalForPRF(false); setPendingPRFTarget(null); }} title="解锁信匣">
        <div className="space-y-3">
          <p className="text-xs leading-5 text-[var(--color-ink-muted,#646875)]">首次启用通行密钥解锁，请先输入信匣主密码。</p>
          <VaultUnlock
            compact
            onUnlocked={() => {
              setUnlockModalForPRF(false);
              if (!pendingPRFTarget) {
                toast("信匣已解锁，可以绑定设备了");
              }
            }}
          />
        </div>
      </Modal>
    </div>
  );
}
