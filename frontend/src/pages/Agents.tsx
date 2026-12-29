import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { FormEvent, KeyboardEvent } from "react";
import { useOutletContext } from "react-router-dom";
import { Bot, Laptop, Trash2 } from "lucide-react";
import { api, isUncertainNetworkError } from "../lib/api";
import { copyText, errorMessage, useAsyncData } from "../lib/utils";
import { computeClaimKeyID, encodePaperKey, randomBytes, randomUUID, wrapKeyWithKEK } from "../crypto";
import type {
  AgentActionKind, AgentDirective, AgentDirectivesResponse, AgentEndpoint,
  AgentRole, AgentWebhookDelivery, PassiveToken, PolicyInput, PulseOverview, Recipient, RegisteredAgentResult,
} from "../types";
import { useAuth } from "../components/AuthContext";
import { useToast } from "../components/Toast";
import {
  Button, Disclosure, ErrorState, Modal, PageHeader, SecretDisplay, StatusDot,
} from "../components/ui";
import {
  STRONG_RECHECK_PRESETS,
  buildAIPrompt, buildInstallerScript, buildPairingCode, claimOwnerAAD,
  isAgentRecentlyOnline, validateAllowedRootsInput,
} from "./agents/constants";
import type { IssuedBundle } from "./agents/constants";
import { buildCapabilities } from "./agents/capabilities";
import { IssuedBanner } from "./agents/IssuedBanner";
import { AgentWizardModal } from "./agents/AgentWizardModal";
import { AgentTabsContent } from "./agents/AgentTabsContent";
import { WatchNav } from "../components/SectionNav";
import "./agents/agents.css";

interface ConsoleOutletContext {
  refreshOverview: () => Promise<void>;
  overview: PulseOverview | null;
}

export default function Agents() {
  const { profile, vault } = useAuth();
  const { toast } = useToast();
  const outlet = useOutletContext<ConsoleOutletContext | null>();
  const agentsQuery = useAsyncData(() => api<AgentEndpoint[]>("/api/v1/agents"), []);
  const directivesQuery = useAsyncData(() => api<AgentDirectivesResponse>("/api/v1/agent-directives"), []);
  const recipientsQuery = useAsyncData(() => api<Recipient[]>("/api/v1/recipients"), []);
  const passiveTokensQuery = useAsyncData(() => api<PassiveToken[]>("/api/v1/passive-tokens"), []);
  const viewTabRefs = useRef<Array<HTMLButtonElement | null>>([]);
  const issuedRef = useRef<HTMLDivElement | null>(null);
  const copyPromptTimerRef = useRef<number | null>(null);
  const copyPairingTimerRef = useRef<number | null>(null);

  // Polling may receive a new heartbeat before the next overview refresh.
  const serverTime = outlet?.overview?.server_time_utc;
  const serverOffset = useMemo(() => {
    const sampledAt = Date.parse(serverTime ?? "");
    return Number.isFinite(sampledAt) ? sampledAt - Date.now() : 0;
  }, [serverTime]);
  const serverNowMs = Date.now() + serverOffset;

  const [wizardOpen, setWizardOpen] = useState(false);
  const [setupMode, setSetupMode] = useState<"mcp" | "executor">("executor");
  const [label, setLabel] = useState("我的 MacBook");
  const [role, setRole] = useState<AgentRole>("EXECUTOR");
  const [recipientMode, setRecipientMode] = useState<"auto_create" | "existing" | "none">("auto_create");
  const [boundRecipientID, setBoundRecipientID] = useState("");
  const [webhookURL, setWebhookURL] = useState("");
  const [ttlDays, setTTLDays] = useState("365");
  const [allowedRoots, setAllowedRoots] = useState("$HOME/Desktop/AfterglowSafeZone");
  const [allowedActions, setAllowedActions] = useState<AgentActionKind[]>(["pulse_read", "tandem_reminder", "handover_package", "media_export"]);
  const [enablePassiveKeepalive, setEnablePassiveKeepalive] = useState(true);
  const [strongRecheckDays, setStrongRecheckDays] = useState<number>(0);
  const [strongRecheckTouched, setStrongRecheckTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const [dryRunBusyId, setDryRunBusyId] = useState("");
  const [actionError, setActionError] = useState("");
  const [issued, setIssued] = useState<IssuedBundle | null>(null);
  const [pollExpired, setPollExpired] = useState(false);
  const [pollNonce, setPollNonce] = useState(0);
  const [confirmDismissIssued, setConfirmDismissIssued] = useState(false);
  const [includeSecretsInPrompt, setIncludeSecretsInPrompt] = useState(false);
  const [copiedPrompt, setCopiedPrompt] = useState(false);
  const [copiedPairingCode, setCopiedPairingCode] = useState(false);
  const [revokeTarget, setRevokeTarget] = useState<AgentEndpoint | null>(null);
  const [activeTab, setActiveTab] = useState<"agents" | "mcp-guide" | "directives" | "webhooks">("agents");

  useEffect(() => () => {
    if (copyPromptTimerRef.current !== null) window.clearTimeout(copyPromptTimerRef.current);
    if (copyPairingTimerRef.current !== null) window.clearTimeout(copyPairingTimerRef.current);
  }, []);

  const currentPolicyMaxPassiveSec = outlet?.overview?.pulse?.max_passive_streak_sec ?? 0;
  const currentPolicyMaxPassiveDays = useMemo(() => {
    if (typeof currentPolicyMaxPassiveSec === "number" && currentPolicyMaxPassiveSec >= 86400 && currentPolicyMaxPassiveSec % 86400 === 0) {
      return Math.round(currentPolicyMaxPassiveSec / 86400);
    }
    return null;
  }, [currentPolicyMaxPassiveSec]);
  const displayStrongDays = currentPolicyMaxPassiveDays ?? 30;

  const agents = agentsQuery.data ?? [];
  const activeAgents = useMemo(() => agents.filter((a) => {
    if (a.status !== "ACTIVE" || a.revoked_utc) return false;
    const exp = Date.parse(a.expires_utc);
    return !Number.isFinite(exp) || exp > serverNowMs;
  }), [agents, serverNowMs]);
  const activeAgentIDSet = useMemo(() => new Set(activeAgents.map((a) => a.id)), [activeAgents]);
  const activeMacPassiveTokens = useMemo(() => (passiveTokensQuery.data ?? []).filter((t) => {
    if (t.revoked_utc || t.source_kind !== "MAC_DAEMON") return false;
    const exp = Date.parse(t.expires_utc);
    if (Number.isFinite(exp) && exp <= serverNowMs) return false;
    return t.agent_id ? activeAgentIDSet.has(t.agent_id) : true;
  }), [passiveTokensQuery.data, serverNowMs, activeAgentIDSet]);

  const activeExecutors = useMemo(() => activeAgents.filter((a) => a.role === "EXECUTOR"), [activeAgents]);
  const directives: AgentDirective[] = directivesQuery.data?.directives ?? [];
  const webhooks: AgentWebhookDelivery[] = directivesQuery.data?.webhooks ?? [];
  const activeAgentRecipients = useMemo(
    () => (recipientsQuery.data ?? []).filter((r) => r.status === "ACTIVE" && r.recipient_kind === "AGENT"),
    [recipientsQuery.data],
  );
  const statusSyncFailed = Boolean(agentsQuery.error || directivesQuery.error);
  const otherPanelError = activeTab !== "agents" && agentsQuery.error
    ? `设备状态未同步。${agentsQuery.error}`
    : activeTab !== "directives" && activeTab !== "webhooks" && directivesQuery.error
      ? `回执和投递记录未同步。${directivesQuery.error}`
      : "";
  const statusSyncLoading = (agentsQuery.loading && !agentsQuery.data) || (directivesQuery.loading && !directivesQuery.data);
  const anyRecentlyOnline = activeAgents.some((a) => isAgentRecentlyOnline(a.last_seen_utc, serverNowMs));

  const recipientMap = useMemo(() => new Map((recipientsQuery.data ?? []).map((r) => [r.id, r])), [recipientsQuery.data]);
  const agentMap = useMemo(() => new Map(agents.map((a) => [a.id, a])), [agents]);

  const capabilities = useMemo(
    () => buildCapabilities({
      activeAgents,
      activeExecutors,
      passiveAgentIds: new Set(activeMacPassiveTokens.map((t) => t.agent_id ?? "")),
      hasMacPassiveToken: activeMacPassiveTokens.length > 0,
      currentPolicyMaxPassiveDays,
      directives,
      passiveTokensFailed: Boolean(passiveTokensQuery.error || !passiveTokensQuery.data),
      recipientMap,
      serverNowMs,
      statusSyncFailed,
      statusSyncLoading,
    }),
    [activeAgents, activeExecutors, activeMacPassiveTokens, currentPolicyMaxPassiveDays, directives, passiveTokensQuery.error, passiveTokensQuery.data, recipientMap, serverNowMs, statusSyncFailed, statusSyncLoading],
  );

  const configurableCaps = capabilities.filter((c) => c.phase !== "强制约束");
  const systemGuardrails = capabilities.filter((c) => c.phase === "强制约束");
  const liveIssuedAgent = issued ? agentMap.get(issued.endpoint.id) : undefined;
  const issuedConnected = Boolean(!agentsQuery.error && liveIssuedAgent && activeAgentIDSet.has(liveIssuedAgent.id)
    && isAgentRecentlyOnline(liveIssuedAgent.last_seen_utc, serverNowMs));
  const hasActiveDirective = directives.some((d) => d.status === "PENDING" || d.status === "CLAIMED" || d.status === "RUNNING");

  useEffect(() => {
    if (!issued || issuedConnected) {
      setPollExpired(false);
      return;
    }
    setPollExpired(false);
    let polls = 0;
    const timer = window.setInterval(() => {
      if (document.hidden) return;
      polls += 1;
      if (polls > 40) {
        window.clearInterval(timer);
        setPollExpired(true);
        return;
      }
      agentsQuery.reload();
      directivesQuery.reload();
    }, 4500);
    return () => window.clearInterval(timer);
  }, [issued, issuedConnected, pollNonce, agentsQuery.reload, directivesQuery.reload]);

  useEffect(() => {
    if (!hasActiveDirective || (issued && !issuedConnected && !pollExpired)) return;
    let polls = 0;
    const timer = window.setInterval(() => {
      if (document.hidden) return;
      polls += 1;
      if (polls > 30) {
        window.clearInterval(timer);
        return;
      }
      directivesQuery.reload();
    }, 5000);
    return () => window.clearInterval(timer);
  }, [hasActiveDirective, issued, issuedConnected, pollExpired, directivesQuery.reload]);

  const refreshAll = useCallback(() => {
    agentsQuery.reload();
    directivesQuery.reload();
    recipientsQuery.reload();
    passiveTokensQuery.reload();
    void outlet?.refreshOverview();
  }, [agentsQuery, directivesQuery, recipientsQuery, passiveTokensQuery, outlet]);

  function applyWizardMode(mode: "mcp" | "executor", resetLabel = false) {
    setActionError("");
    setSetupMode(mode);
    if (mode === "mcp") {
      setRole("COMPANION");
      if (resetLabel || label === "我的 MacBook" || label === "我的 MacBook 死后执行器") setLabel("我的 AI 助手");
      setAllowedActions(["pulse_read", "tandem_reminder"]);
      setRecipientMode("none");
      setBoundRecipientID("");
    } else {
      setRole("EXECUTOR");
      if (resetLabel || label === "我的 AI 助手" || label === "我的 AI 助手 & Mac 提醒伴侣") setLabel("我的 MacBook");
      setAllowedActions(["pulse_read", "tandem_reminder", "handover_package", "media_export"]);
      if (activeAgentRecipients.length > 0) {
        setRecipientMode("existing");
        setBoundRecipientID(activeAgentRecipients[0].id);
      } else {
        setRecipientMode("auto_create");
        setBoundRecipientID("");
      }
    }
  }

  useEffect(() => {
    if (issued) issuedRef.current?.focus();
  }, [issued]);

  function openScenarioWizard(mode: "mcp" | "executor") {
    setTTLDays("365");
    setWebhookURL("");
    setAllowedRoots("$HOME/Desktop/AfterglowSafeZone");
    setEnablePassiveKeepalive(mode === "executor");
    const matchedPreset =
      currentPolicyMaxPassiveDays && STRONG_RECHECK_PRESETS.some((p) => p.days === currentPolicyMaxPassiveDays)
        ? currentPolicyMaxPassiveDays
        : 0;
    setStrongRecheckDays(matchedPreset);
    setStrongRecheckTouched(false);
    applyWizardMode(mode, true);
    setWizardOpen(true);
  }

  function toggleAction(key: AgentActionKind) {
    setAllowedActions((prev) => (prev.includes(key) ? prev.filter((item) => item !== key) : [...prev, key]));
  }

  async function submitWizard(event: FormEvent) {
    event.preventDefault();
    const days = Number(ttlDays);
    if (!label.trim()) return setActionError("请填写名称");
    // The service counts UTF-8 bytes. Check before issuing a device key.
    if (new TextEncoder().encode(label.trim()).byteLength > 128) {
      return setActionError("设备名称过长，请缩短至 128 字节以内（约 42 个汉字）。");
    }
    if (!Number.isInteger(days) || days < 1 || days > 1825) return setActionError("有效期须为 1 至 1825 天");
    if (allowedActions.length === 0) return setActionError("请至少选择一项权限");
    if (role === "EXECUTOR") {
      const rootsErr = validateAllowedRootsInput(allowedRoots);
      if (rootsErr) return setActionError(rootsErr);
    }
    if (role === "EXECUTOR" && recipientMode === "auto_create" && !vault) {
      return setActionError("请先解锁信匣，再生成本机钥匙。");
    }

    setBusy(true);
    setActionError("");
    let finalRecipientID = role === "EXECUTOR" && recipientMode === "existing" ? boundRecipientID : "";
    let autoCreatedRecipientID = "";
    let generatedClaimPaper: string | undefined;

    try {
      if (role === "EXECUTOR" && recipientMode === "auto_create" && vault) {
        const claimKey = randomBytes(32);
        try {
          generatedClaimPaper = encodePaperKey("AGCK1", claimKey);
          const claimKeyID = await computeClaimKeyID(claimKey);
          const wrapped = await wrapKeyWithKEK(vault.kek, claimKey, claimOwnerAAD());
          const createdRcpt = await api<{ id: string }>("/api/v1/recipients", {
            method: "POST",
            body: JSON.stringify({
              id: randomUUID(),
              label: `${label.trim()}（专属解密钥匙）`,
              email: "",
              recipient_kind: "AGENT",
              claim_key_id: claimKeyID,
              wrapped_claim_key_owner_json: JSON.stringify(wrapped),
            }),
          });
          finalRecipientID = createdRcpt.id;
          autoCreatedRecipientID = createdRcpt.id;
        } finally {
          claimKey.fill(0);
        }
      }

      const res = await api<RegisteredAgentResult>("/api/v1/agents", {
        method: "POST",
        body: JSON.stringify({
          label: label.trim(),
          role,
          bound_recipient_id: finalRecipientID,
          webhook_url: webhookURL.trim(),
          allowed_actions: allowedActions,
          ttl_days: days,
        }),
      });

      let issuedPassiveToken: string | undefined;
      let effectiveStrongDays = displayStrongDays;
      const warnings: string[] = [];

      if (role === "EXECUTOR" && enablePassiveKeepalive) {
        if (strongRecheckTouched && strongRecheckDays > 0) {
          try {
            const freshOverview = await api<PulseOverview>("/api/v1/pulse/status");
            const pulse = freshOverview?.pulse;
            const desiredSec = strongRecheckDays * 86400;
            if (!pulse) {
              warnings.push("未读取到本人签到间隔上限，已保留原设置。");
            } else if (pulse.max_passive_streak_sec === desiredSec) {
              effectiveStrongDays = strongRecheckDays;
            } else if (pulse.status !== "ACTIVE") {
              warnings.push(`当前无法修改本人签到间隔上限，已保留原设置。`);
            } else {
              const isSoloMode = pulse.required_witness_quorum === 0 && pulse.allow_no_witness_release;
              const policyBody: PolicyInput = {
                deployment_mode: pulse.deployment_mode ?? "DUAL_CORE",
                heartbeat_interval_sec: pulse.heartbeat_interval_sec,
                warning_duration_sec: pulse.warning_duration_sec,
                grace_duration_sec: pulse.grace_duration_sec,
                verification_timeout_sec: pulse.verification_timeout_sec,
                objection_duration_sec: pulse.objection_duration_sec,
                max_passive_streak_sec: desiredSec,
                required_witness_quorum: pulse.required_witness_quorum,
                confirm_no_witness_risk: isSoloMode,
                solo_mode: isSoloMode,
                max_tick_gap_sec: pulse.max_tick_gap_sec,
                max_clock_jump_sec: pulse.max_clock_jump_sec,
                provider_outage_pause_sec: pulse.provider_outage_pause_sec,
              };
              await api("/api/v1/pulse/policy", { method: "PUT", body: JSON.stringify(policyBody) });
              effectiveStrongDays = strongRecheckDays;
            }
          } catch (policyErr) {
            warnings.push(`本人签到间隔上限未更新。${errorMessage(policyErr)}`);
          }
        }

        try {
          const passiveTTLDays = Math.min(365, Math.max(days, effectiveStrongDays + 7));
          const passiveResp = await api<{ bearer_token: string }>("/api/v1/passive-tokens", {
            method: "POST",
            body: JSON.stringify({
              label: `${label.trim()}（Mac 自动续期）`,
              source_kind: "MAC_DAEMON",
              agent_id: res.endpoint.id,
              ttl_days: passiveTTLDays,
            }),
          });
          issuedPassiveToken = passiveResp.bearer_token;
        } catch (passiveErr) {
          warnings.push(`自动续期未开启。${errorMessage(passiveErr)}`);
        }
      }

      const partialWarning = warnings.length > 0 ? warnings.join(" ") : undefined;
      setWizardOpen(false);
      setWebhookURL("");
      setConfirmDismissIssued(false);
      setIncludeSecretsInPrompt(false);
      setIssued({
        ...res,
        passiveToken: issuedPassiveToken,
        strongRecheckDays: effectiveStrongDays,
        partialWarning,
        claimPaper: generatedClaimPaper,
        allowedRoots: allowedRoots.trim(),
        setupMode,
      });
      refreshAll();
      toast(
        partialWarning
          ? "配置已生成，部分设置未完成"
          : "配置已生成",
        partialWarning ? "error" : "success",
      );
    } catch (reason) {
      if (autoCreatedRecipientID && !isUncertainNetworkError(reason)) {
        await api(`/api/v1/recipients/${encodeURIComponent(autoCreatedRecipientID)}`, { method: "DELETE" }).catch(() => undefined);
      } else if (autoCreatedRecipientID && isUncertainNetworkError(reason)) {
        refreshAll();
      }
      const msg = isUncertainNetworkError(reason)
        ? `${errorMessage(reason)}。请先核对设备列表，再决定是否重试。`
        : errorMessage(reason);
      setActionError(msg);
      toast(msg, "error");
    } finally {
      setBusy(false);
    }
  }

  async function triggerDryRun(agent: AgentEndpoint) {
    setDryRunBusyId(agent.id);
    setActionError("");
    try {
      await api<AgentDirective>(`/api/v1/agents/${encodeURIComponent(agent.id)}/dry-run`, {
        method: "POST",
        body: JSON.stringify({}),
      });
      directivesQuery.reload();
      setActiveTab("directives");
      viewTabRefs.current[2]?.focus();
      toast(`已发送试跑请求，等待「${agent.label}」回执`);
    } catch (reason) {
      const msg = errorMessage(reason);
      setActionError(msg);
      toast(msg, "error");
    } finally {
      setDryRunBusyId("");
    }
  }

  async function confirmRevoke() {
    if (!revokeTarget) return;
    setBusy(true);
    setActionError("");
    try {
      await api(`/api/v1/agents/${encodeURIComponent(revokeTarget.id)}`, { method: "DELETE" });
      if (issued?.endpoint.id === revokeTarget.id) {
        setIssued(null);
        setConfirmDismissIssued(false);
      }
      toast(`已吊销「${revokeTarget.label}」`);
      setRevokeTarget(null);
      refreshAll();
    } catch (reason) {
      const msg = errorMessage(reason);
      setActionError(msg);
      toast(msg, "error");
    } finally {
      setBusy(false);
    }
  }

  const origin = typeof window !== "undefined" ? window.location.origin : "http://127.0.0.1:8080";
  const ownerSignPub = profile?.owner_sign_pub_b64url ?? "";

  const aiPrompt = useMemo(() => (issued ? buildAIPrompt({
    origin,
    label: issued.endpoint.label,
    role: issued.endpoint.role,
    allowedActions: issued.endpoint.allowed_actions,
    bearerToken: issued.bearer_token,
    passiveToken: issued.passiveToken,
    ownerSignPub,
    webhookSecret: issued.webhook_secret,
    claimPaper: issued.claimPaper,
    allowedRoots: issued.allowedRoots,
    strongRecheckDays: issued.strongRecheckDays,
    setupMode: issued.setupMode,
    includeSecrets: includeSecretsInPrompt,
  }) : ""), [issued, origin, ownerSignPub, includeSecretsInPrompt]);

  const pairingCode = useMemo(() => (issued ? buildPairingCode({
    origin,
    label: issued.endpoint.label,
    role: issued.endpoint.role,
    bearerToken: issued.bearer_token,
    passiveToken: issued.passiveToken,
    ownerSignPub,
    allowedRoots: issued.allowedRoots,
    strongRecheckDays: issued.strongRecheckDays,
  }) : ""), [issued, origin, ownerSignPub]);

  const installerScript = useMemo(() => (issued ? buildInstallerScript({
    origin,
    bearerToken: issued.bearer_token,
    passiveToken: issued.passiveToken,
    ownerSignPub,
    webhookSecret: issued.webhook_secret,
    claimPaper: issued.claimPaper,
    role: issued.endpoint.role,
    allowedActions: issued.endpoint.allowed_actions,
    allowedRoots: issued.allowedRoots,
  }) : ""), [issued, origin, ownerSignPub]);

  const mcpSnippet = useMemo(() => {
    if (!issued) return "";
    return JSON.stringify(
      {
        mcpServers: {
          afterglow: {
            command: issued.setupMode === "executor"
              ? "/Applications/AfterGlow Companion.app/Contents/Helpers/afterglow-mcp"
              : "/REPLACE/WITH/ABSOLUTE/PATH/TO/afterglow-mcp",
            env: {
              AFTERGLOW_URL: origin,
              AFTERGLOW_AGENT_TOKEN: issued.bearer_token,
              AFTERGLOW_CONSOLE_URL: origin,
              AFTERGLOW_REMINDER_DAYS: "15",
              AFTERGLOW_REMINDER_HOUR: "10",
            },
          },
        },
      },
      null,
      2,
    );
  }, [issued, origin]);

  const codexTomlSnippet = useMemo(() => {
    if (!issued) return "";
    const esc = (s: string) => s.replace(/\\/g, "\\\\").replace(/"/g, '\\"');
    const cmd = issued.setupMode === "executor"
      ? "/Applications/AfterGlow Companion.app/Contents/Helpers/afterglow-mcp"
      : "/REPLACE/WITH/ABSOLUTE/PATH/TO/afterglow-mcp";
    return [
      "[mcp_servers.afterglow]",
      `command = "${esc(cmd)}"`,
      "",
      "[mcp_servers.afterglow.env]",
      `AFTERGLOW_AGENT_TOKEN = "${esc(issued.bearer_token)}"`,
      `AFTERGLOW_CONSOLE_URL = "${esc(origin)}"`,
      `AFTERGLOW_REMINDER_DAYS = "15"`,
      `AFTERGLOW_REMINDER_HOUR = "10"`,
      `AFTERGLOW_URL = "${esc(origin)}"`,
    ].join("\n");
  }, [issued, origin]);

  async function copyPairingCode() {
    if (!pairingCode) return;
    try {
      await copyText(pairingCode);
      setCopiedPairingCode(true);
      toast("已复制，请粘贴到 Mac 伴侣");
      if (copyPairingTimerRef.current !== null) window.clearTimeout(copyPairingTimerRef.current);
      copyPairingTimerRef.current = window.setTimeout(() => setCopiedPairingCode(false), 2200);
    } catch {
      toast("复制失败，请在「手动配置」中复制", "error");
    }
  }

  async function copyAIPrompt() {
    if (!aiPrompt) return;
    try {
      await copyText(aiPrompt);
      setCopiedPrompt(true);
      toast(includeSecretsInPrompt ? "含凭据，仅限本机使用" : "已复制安装说明");
      if (copyPromptTimerRef.current !== null) window.clearTimeout(copyPromptTimerRef.current);
      copyPromptTimerRef.current = window.setTimeout(() => setCopiedPrompt(false), 2200);
    } catch {
      toast("复制失败，请手动复制", "error");
    }
  }

  return (
    <div className="page-enter space-y-6">
      <WatchNav />

      <PageHeader
        title="Mac 伴侣与 AI 助手"
        summary={!issued && activeAgents.length > 1 && !agentsQuery.error ? (
          <StatusDot tone={anyRecentlyOnline ? "green" : "amber"}>
            {anyRecentlyOnline ? "近 24 小时有连接" : "等待设备连接"}
          </StatusDot>
        ) : undefined}
        actions={!issued && (
          <>
            <Button onClick={() => openScenarioWizard("executor")}>
              <Laptop size={16} />连接 Mac
            </Button>
            <Button variant="secondary" onClick={() => openScenarioWizard("mcp")}>
              <Bot size={16} />连接 AI
            </Button>
          </>
        )}
      />

      {actionError && !wizardOpen && !revokeTarget && <ErrorState message={actionError} />}
      {otherPanelError && <ErrorState message={otherPanelError} retry={refreshAll} />}

      {issued && (
        <div ref={issuedRef} tabIndex={-1} className="scroll-mt-20 focus:outline-none">
          <IssuedBanner
            issued={issued}
            issuedConnected={issuedConnected}
            pollExpired={pollExpired}
            confirmDismiss={confirmDismissIssued}
            setConfirmDismiss={setConfirmDismissIssued}
            onDismiss={() => { setIssued(null); setConfirmDismissIssued(false); }}
            onRetryPoll={() => { refreshAll(); setPollNonce((n) => n + 1); }}
            installerScript={installerScript}
            pairingCode={pairingCode}
            aiPrompt={aiPrompt}
            mcpSnippet={mcpSnippet}
            codexTomlSnippet={codexTomlSnippet}
            includeSecretsInPrompt={includeSecretsInPrompt}
            setIncludeSecretsInPrompt={setIncludeSecretsInPrompt}
            copiedPrompt={copiedPrompt}
            copiedPairingCode={copiedPairingCode}
            onCopyPrompt={() => void copyAIPrompt()}
            onCopyPairingCode={() => void copyPairingCode()}
            onDownloadedScript={() => toast("脚本已下载，运行后请删除")}
          />
        </div>
      )}

      <div className="ag-switcher" role="tablist" aria-label="设备与记录">
        {(
          [
            { id: "agents", label: agents.length ? `设备 ${agents.length}` : "设备" },
            { id: "mcp-guide", label: "AI 工具" },
            { id: "directives", label: directives.length ? `回执 ${directives.length}` : "试跑与回执" },
            { id: "webhooks", label: "Webhook" },
          ] as const
        ).map((item, idx, arr) => {
          const active = activeTab === item.id;
          const handleKey = (e: KeyboardEvent<HTMLButtonElement>) => {
            let nextIdx = -1;
            if (e.key === "ArrowRight") nextIdx = (idx + 1) % arr.length;
            else if (e.key === "ArrowLeft") nextIdx = (idx - 1 + arr.length) % arr.length;
            else if (e.key === "Home") nextIdx = 0;
            else if (e.key === "End") nextIdx = arr.length - 1;
            if (nextIdx !== -1) {
              e.preventDefault();
              setActiveTab(arr[nextIdx].id);
              viewTabRefs.current[nextIdx]?.focus();
            }
          };
          return (
            <button
              key={item.id}
              ref={(el) => { viewTabRefs.current[idx] = el; }}
              id={`agents-tab-${item.id}`}
              type="button"
              role="tab"
              aria-selected={active}
              aria-controls={active ? `agents-panel-${item.id}` : undefined}
              tabIndex={active ? 0 : -1}
              onClick={() => setActiveTab(item.id)}
              onKeyDown={handleKey}
            >
              {item.label}
            </button>
          );
        })}
      </div>

      <AgentTabsContent
        activeTab={activeTab}
        agents={agents}
        agentsLoading={agentsQuery.loading}
        agentsError={agentsQuery.error}
        onReloadAgents={agentsQuery.reload}
        recipientsLoading={recipientsQuery.loading}
        recipientsError={recipientsQuery.error}
        recipientsLoaded={Boolean(recipientsQuery.data)}
        recipientMap={recipientMap}
        agentMap={agentMap}
        directives={directives}
        webhooks={webhooks}
        recordsLoading={directivesQuery.loading}
        recordsError={directivesQuery.error}
        onReloadRecords={directivesQuery.reload}
        serverNowMs={serverNowMs}
        dryRunBusyId={dryRunBusyId}
        onTriggerDryRun={(ag) => void triggerDryRun(ag)}
        onRequestRevoke={(ag) => { setActionError(""); setRevokeTarget(ag); }}
      />

      <div className="ag-guides">
        <Disclosure
          summary="功能状态"
          meta={statusSyncFailed ? "未同步" : statusSyncLoading ? "核对中…" : undefined}
          className="ag-guide"
        >
          <dl className="grid gap-4 py-2">
            {configurableCaps.map((cap) => (
              <div key={cap.id} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1">
                <dt className="text-[13px] font-medium text-[#14161f]">
                  {cap.title}
                  {cap.phase === "正式交接时" && <span className="ml-2 text-xs font-normal text-[#646875]">交接时</span>}
                </dt>
                <dd>
                  <StatusDot tone={cap.state === "ready" ? "green" : cap.state === "off" ? "neutral" : "amber"}>
                    {cap.statusLabel}
                  </StatusDot>
                </dd>
                <dd className="col-span-2 text-xs leading-5 text-[#646875] [overflow-wrap:anywhere]">{cap.reason}</dd>
              </div>
            ))}
          </dl>
        </Disclosure>
        <Disclosure summary="安全说明与校验公钥" className="ag-guide">
          <div className="space-y-3 py-2 text-xs leading-5 text-[#4a4e5c]">
            <ul className="list-disc space-y-1 pl-4">
              {systemGuardrails.map((cap) => <li key={cap.id}>{cap.reason}</li>)}
            </ul>
            {ownerSignPub && <SecretDisplay className="ag-device-code" value={ownerSignPub} label="签名校验公钥" />}
            {profile?.owner_pub_fingerprint_hex && (
              <p className="break-all">公钥指纹 <code>{profile.owner_pub_fingerprint_hex}</code></p>
            )}
          </div>
        </Disclosure>
      </div>

      <AgentWizardModal
        open={wizardOpen}
        busy={busy}
        onClose={() => setWizardOpen(false)}
        onSubmit={submitWizard}
        role={role}
        onSelectMode={(mode) => {
          if (mode === setupMode) return;
          applyWizardMode(mode);
          setEnablePassiveKeepalive(mode === "executor");
        }}
        label={label}
        setLabel={setLabel}
        enablePassiveKeepalive={enablePassiveKeepalive}
        setEnablePassiveKeepalive={setEnablePassiveKeepalive}
        strongRecheckDays={strongRecheckDays}
        onSelectStrongRecheck={(days) => {
          setStrongRecheckDays(days);
          setStrongRecheckTouched(true);
        }}
        recipientMode={recipientMode}
        setRecipientMode={setRecipientMode}
        boundRecipientID={boundRecipientID}
        setBoundRecipientID={setBoundRecipientID}
        activeAgentRecipients={activeAgentRecipients}
        vault={vault}
        ttlDays={ttlDays}
        setTTLDays={setTTLDays}
        allowedRoots={allowedRoots}
        setAllowedRoots={setAllowedRoots}
        allowedActions={allowedActions}
        onToggleAction={toggleAction}
        actionError={actionError}
      />

      <Modal open={revokeTarget !== null} onClose={() => { if (!busy) setRevokeTarget(null); }} title="确认吊销？">
        {revokeTarget && (
          <div className="space-y-4">
            <p className="text-sm leading-6 text-ink-secondary [overflow-wrap:anywhere]">
              「<strong className="font-medium text-ink">{revokeTarget.label}</strong>」的令牌将立即失效，未完成的指令与推送将取消。
            </p>
            {actionError && <ErrorState message={actionError} />}
            <div className="flex justify-end gap-2">
              <Button variant="secondary" onClick={() => setRevokeTarget(null)} disabled={busy}>取消</Button>
              <Button variant="danger" loading={busy} onClick={() => void confirmRevoke()}>
                <Trash2 size={14} />确认吊销
              </Button>
            </div>
          </div>
        )}
      </Modal>
    </div>
  );
}
