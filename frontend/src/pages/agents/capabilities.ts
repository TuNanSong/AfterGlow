import type { AgentDirective, AgentEndpoint, Recipient } from "../../types";
import { DRY_RUN_FRESH_WINDOW_MS, isAgentRecentlyOnline } from "./constants";
import type { CapabilityItem } from "./constants";

export interface BuildCapabilitiesParams {
  activeAgents: AgentEndpoint[];
  activeExecutors: AgentEndpoint[];
  passiveAgentIds: ReadonlySet<string>;
  hasMacPassiveToken: boolean;
  currentPolicyMaxPassiveDays: number | null;
  directives: AgentDirective[];
  passiveTokensFailed: boolean;
  recipientMap: Map<string, Recipient>;
  serverNowMs: number;
  statusSyncFailed: boolean;
  statusSyncLoading: boolean;
}

export function buildCapabilities({
  activeAgents,
  activeExecutors,
  passiveAgentIds,
  hasMacPassiveToken,
  currentPolicyMaxPassiveDays,
  directives,
  passiveTokensFailed,
  recipientMap,
  serverNowMs,
  statusSyncFailed,
  statusSyncLoading,
}: BuildCapabilitiesParams): CapabilityItem[] {
  const recent = activeAgents.filter((a) => isAgentRecentlyOnline(a.last_seen_utc, serverNowMs));
  const pulseReadable = recent.some((a) => a.allowed_actions.includes("pulse_read"));
  const tandemAgent = recent.find((a) => a.allowed_actions.includes("tandem_reminder") && a.last_metadata?.tandem_ok === true);
  const tandemDue = typeof tandemAgent?.last_metadata?.tandem_due === "string" ? tandemAgent.last_metadata.tandem_due : "";
  const passiveReported = recent.some((a) => {
    if (!passiveAgentIds.has(a.id)) return false;
    const status = a.last_metadata?.passive_status;
    return status === "checked_in" || status === "throttled_today";
  });

  const latestDryRunByAgent = new Map<string, { directive: AgentDirective; fresh: boolean }>();
  for (const d of directives) {
    if (d.kind !== "DRY_RUN_TEST") continue;
    const existing = latestDryRunByAgent.get(d.agent_id);
    const dTime = Date.parse(d.completed_utc || d.updated_utc || d.created_utc || "") || 0;
    const existingTime = existing ? (Date.parse(existing.directive.completed_utc || existing.directive.updated_utc || existing.directive.created_utc || "") || 0) : -1;
    if (!existing || dTime >= existingTime) {
      latestDryRunByAgent.set(d.agent_id, {
        directive: d,
        fresh: d.status === "SUCCEEDED" && dTime > 0 && dTime <= serverNowMs + 120_000 && serverNowMs - dTime <= DRY_RUN_FRESH_WINDOW_MS,
      });
    }
  }

  const executorViews = activeExecutors.map((exec) => {
    const boundRcpt = exec.bound_recipient_id ? recipientMap.get(exec.bound_recipient_id) : undefined;
    const dryRecord = latestDryRunByAgent.get(exec.id);
    const drySummary = (dryRecord?.directive.result_summary ?? {}) as Record<string, unknown>;
    const dryFresh = Boolean(dryRecord?.fresh);
    return {
      hasActiveKey: boundRcpt?.status === "ACTIVE",
      hasHandoverPerm: exec.allowed_actions.includes("handover_package"),
      hasMediaPerm: exec.allowed_actions.includes("media_export"),
      hasWebPerm: exec.allowed_actions.includes("web_backup"),
      hasCleanupPerm: exec.allowed_actions.includes("local_cleanup"),
      dryKeysOK: dryFresh && drySummary.owner_pub_configured === true && drySummary.claim_key_configured === true,
      dryRootsCount: dryFresh && typeof drySummary.allowed_roots_count === "number" ? drySummary.allowed_roots_count : 0,
      dryArmed: dryFresh && drySummary.armed === true,
    };
  });

  const handoverReady = executorViews.some((v) => v.hasActiveKey && v.hasHandoverPerm && v.dryKeysOK);
  const handoverPartial = executorViews.some((v) => v.hasActiveKey && v.hasHandoverPerm);
  const mediaReadyView = executorViews.find((v) => v.hasMediaPerm && v.dryRootsCount > 0);
  const mediaPartial = executorViews.some((v) => v.hasMediaPerm);
  const webReady = executorViews.some((v) => v.hasWebPerm && v.dryKeysOK);
  const hasWebPerm = executorViews.some((v) => v.hasWebPerm);
  const cleanupReady = executorViews.some((v) => v.hasCleanupPerm && v.dryArmed && v.dryRootsCount > 0);
  const hasCleanupPerm = executorViews.some((v) => v.hasCleanupPerm);

  const capabilities: CapabilityItem[] = [
    {
      id: "mcp_pulse",
      title: "查看倒计时",
      phase: "平时可用",
      state: pulseReadable ? "ready" : activeAgents.length ? "partial" : "off",
      statusLabel: pulseReadable ? "已连接" : activeAgents.length ? "待核对" : "未连接",
      reason: pulseReadable ? "有读取权限的设备在近 24 小时内连接过。" : "连接 Mac 或 AI，授予读取权限。",
    },
    {
      id: "apple_reminder",
      title: "Apple 提醒事项",
      phase: "平时可用",
      state: tandemAgent ? "ready" : recent.length ? "partial" : "off",
      statusLabel: tandemAgent ? "已同步" : "待同步",
      reason: tandemAgent
        ? tandemDue ? `下次提醒 ${tandemDue}` : "设备已报告同步成功。"
        : "请在 Mac 上允许访问提醒事项。",
    },
    {
      id: "passive_keepalive",
      title: "Mac 自动续期",
      phase: "平时可用",
      state: passiveTokensFailed ? "partial" : passiveReported ? "ready" : hasMacPassiveToken ? "partial" : "off",
      statusLabel: passiveTokensFailed ? "未同步" : passiveReported ? "有续期记录" : hasMacPassiveToken ? "待确认" : "未开启",
      reason: passiveTokensFailed
        ? "请刷新并核对续期令牌。"
        : currentPolicyMaxPassiveDays
          ? `锁屏时暂停，最长每 ${currentPolicyMaxPassiveDays} 天需本人签到。`
          : "锁屏时暂停，本人签到间隔以账户设置为准。",
    },
    {
      id: "local_cleanup",
      title: "清理指定目录",
      phase: "正式交接时",
      state: hasCleanupPerm ? "partial" : "off",
      statusLabel: !hasCleanupPerm ? "未授权" : cleanupReady ? "试跑时已解锁" : "待核对",
      reason: hasCleanupPerm ? "正式清理会删除文件，请在本机核对安全锁和授权目录。" : "需单独授权并在本机解锁。",
    },
    {
      id: "handover",
      title: "生成交接档案",
      phase: "正式交接时",
      state: handoverReady ? "ready" : handoverPartial ? "partial" : "off",
      statusLabel: handoverReady ? "已试跑" : handoverPartial ? "待试跑" : "未配置",
      reason: handoverReady ? "近 30 天试跑已检测到钥匙配置。" : "绑定本机钥匙并授权，再发起试跑。",
    },
    {
      id: "media_export",
      title: "导出资料",
      phase: "正式交接时",
      state: mediaReadyView ? "ready" : mediaPartial ? "partial" : "off",
      statusLabel: mediaReadyView ? "已试跑" : mediaPartial ? "待试跑" : "未授权",
      reason: mediaReadyView
        ? `试跑检测到 ${mediaReadyView.dryRootsCount} 个目录，可读性见设备自检。`
        : "在 Mac 上配置授权目录后试跑。",
    },
    {
      id: "web_backup",
      title: "保存网页",
      phase: "正式交接时",
      state: webReady ? "ready" : hasWebPerm ? "partial" : "off",
      statusLabel: webReady ? "已试跑" : hasWebPerm ? "待试跑" : "未授权",
      reason: "仅保存指定的公开 HTTPS 网页，试跑不验证网页可用性。",
    },
    {
      id: "cloud_llm_redaction",
      title: "本机处理",
      phase: "强制约束",
      state: "ready",
      statusLabel: "默认保护",
      reason: "敏感交接内容由本机处理，请勿发给云端 AI。",
    },
    {
      id: "no_agent_checkin",
      title: "签到限制",
      phase: "强制约束",
      state: "ready",
      statusLabel: "默认保护",
      reason: "查询与设备连接不会续期。自动续期需单独开启。",
    },
    {
      id: "zero_premature_release",
      title: "交接限制",
      phase: "强制约束",
      state: "ready",
      statusLabel: "默认保护",
      reason: "试跑不执行正式交接或清理。",
    },
  ];
  if (!statusSyncFailed && !statusSyncLoading) return capabilities;
  return capabilities.map((item) => item.phase === "强制约束" ? item : {
    ...item,
    state: "partial",
    statusLabel: statusSyncFailed ? "未同步" : "核对中…",
    reason: statusSyncFailed ? "请刷新后重试。" : "等待设备与试跑记录。",
  });
}
