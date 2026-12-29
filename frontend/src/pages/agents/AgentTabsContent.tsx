import { Bell, Bot, Clock3, Laptop, LockKeyhole, LockKeyholeOpen, Play, ShieldCheck, Webhook } from "lucide-react";
import { formatDate, formatHumanTime } from "../../lib/utils";
import type {
  AgentDirective, AgentEndpoint, AgentReadinessSummary, AgentWebhookDelivery, Recipient,
} from "../../types";
import { Badge, Button, Card, Disclosure, EmptyState, ErrorState, Loading, Notice, StatusDot } from "../../components/ui";
import {
  ACTION_LABELS, MCP_TOOLS_OVERVIEW, agentStatusBadge, directiveLabel, directiveTone,
  formatReadinessWarning, isAgentRecentlyOnline, maskWebhookURL, webhookStatusLabel,
} from "./constants";

interface AgentTabsContentProps {
  activeTab: "agents" | "mcp-guide" | "directives" | "webhooks";
  agents: AgentEndpoint[];
  agentsLoading: boolean;
  agentsError: string;
  onReloadAgents: () => void;
  recipientsLoading: boolean;
  recipientsError: string;
  recipientsLoaded: boolean;
  recipientMap: Map<string, Recipient>;
  agentMap: Map<string, AgentEndpoint>;
  directives: AgentDirective[];
  webhooks: AgentWebhookDelivery[];
  recordsLoading: boolean;
  recordsError: string;
  onReloadRecords: () => void;
  serverNowMs: number;
  dryRunBusyId: string;
  onTriggerDryRun: (ag: AgentEndpoint) => void;
  onRequestRevoke: (ag: AgentEndpoint) => void;
}

export function AgentTabsContent({
  activeTab,
  agents,
  agentsLoading,
  agentsError,
  onReloadAgents,
  recipientsLoading,
  recipientsError,
  recipientsLoaded,
  recipientMap,
  agentMap,
  directives,
  webhooks,
  recordsLoading,
  recordsError,
  onReloadRecords,
  serverNowMs,
  dryRunBusyId,
  onTriggerDryRun,
  onRequestRevoke,
}: AgentTabsContentProps) {
  if (activeTab === "agents") {
    const now = new Date(serverNowMs).toISOString();
    const time = (value: string) => (
      <time dateTime={value} title={formatDate(value)} className="tabular-nums">{formatHumanTime(value, now)}</time>
    );
    return (
      <div id="agents-panel-agents" role="tabpanel" aria-labelledby="agents-tab-agents" className="tab-panel-enter">
        {agentsLoading && agents.length === 0 ? (
          <Loading />
        ) : agentsError ? (
          <ErrorState message={agentsError} retry={onReloadAgents} />
        ) : agents.length === 0 ? (
          <EmptyState
            icon={<Laptop size={22} />}
            title="暂无设备"
          />
        ) : (
          <div className="ag-device-grid grid gap-3 sm:gap-5 lg:grid-cols-2">
            {agents.map((ag) => {
              const st = agentStatusBadge(ag, serverNowMs);
              const rcpt = ag.bound_recipient_id ? recipientMap.get(ag.bound_recipient_id) : undefined;
              const expMs = Date.parse(ag.expires_utc);
              const isExpired = Number.isFinite(expMs) && expMs <= serverNowMs;
              const isRevoked = ag.status !== "ACTIVE" || Boolean(ag.revoked_utc);
              const isActive = !isRevoked && !isExpired;
              const isMac = ag.role === "EXECUTOR";
              const DeviceIcon = isMac ? Laptop : Bot;
              const recentlyOnline = isActive && isAgentRecentlyOnline(ag.last_seen_utc, serverNowMs);
              const tandemOK = recentlyOnline && ag.last_metadata?.tandem_ok === true;
              const rawReadiness = ag.last_metadata?.readiness;
              const readiness: AgentReadinessSummary | null =
                rawReadiness && typeof rawReadiness === "object" && !Array.isArray(rawReadiness)
                  ? (rawReadiness as AgentReadinessSummary)
                  : null;
              const rootsTotal = readiness?.allowed_roots_total ?? readiness?.roots_total ?? 0;
              const rootsOK = readiness?.allowed_roots_ok ?? readiness?.roots_ok ?? 0;
              const claimKeyReady = readiness?.claim_key_configured ?? readiness?.claim_key_ready;
              const tokenDays = readiness?.token_days_remaining ?? readiness?.token_days_left;
              const warningList = Array.isArray(readiness?.warnings) ? readiness.warnings : [];
              const warnCount = warningList.length > 0 ? warningList.length : (readiness?.warnings_count ?? 0);

              const showLock = recentlyOnline && isMac && typeof readiness?.armed === "boolean";
              const inactiveSince = isRevoked ? ag.revoked_utc : ag.expires_utc;

              return (
                <article key={ag.id} className="card ag-device min-w-0 gap-3 p-4 sm:gap-5 sm:p-6">
                  <div className="flex min-w-0 items-start gap-3">
                    <span aria-hidden="true" className="ag-device-icon">
                      <DeviceIcon size={22} strokeWidth={1.6} />
                    </span>
                    <div className="min-w-0 flex-1">
                      <h3 className="font-serif-cn text-[18px] font-medium leading-6 text-ink [overflow-wrap:anywhere] sm:text-[19px]" title={ag.label}>
                        {ag.label}
                      </h3>
                      <div className="mt-1 flex flex-wrap items-center gap-x-3 gap-y-1 text-[13px] leading-5 text-ink-muted">
                        <span>{isMac ? "Mac 伴侣" : "AI 助手"}</span>
                        <StatusDot tone={st.tone} className="ag-device-status">{st.label}</StatusDot>
                      </div>
                    </div>
                  </div>

                  <div className="flex min-w-0 flex-wrap items-center justify-between gap-x-4 gap-y-2 text-[13px] leading-5 text-ink-secondary">
                    <span>
                      {ag.last_seen_utc ? <>上次连接 {time(ag.last_seen_utc)}</> : ag.created_utc ? <>创建于 {time(ag.created_utc)}</> : "暂无连接记录"}
                    </span>
                    {(tandemOK || showLock) && (
                      <div className="flex flex-wrap gap-x-4 gap-y-2">
                        {tandemOK && (
                          <span className="inline-flex items-center gap-1.5">
                            <Bell aria-hidden="true" size={15} className="text-success" />
                            提醒已同步
                          </span>
                        )}
                        {showLock && (
                          readiness?.armed ? (
                            <span className="inline-flex items-center gap-1.5 font-medium text-warm-text">
                              <LockKeyholeOpen aria-hidden="true" size={15} />
                              {ag.allowed_actions.includes("local_cleanup") ? "已解锁，可删除文件" : "交接已解锁"}
                            </span>
                          ) : (
                            <span className="inline-flex items-center gap-1.5">
                              <LockKeyhole aria-hidden="true" size={15} className="text-success" />
                              安全锁已开启
                            </span>
                          )
                        )}
                      </div>
                    )}
                    {!isActive && inactiveSince && (
                      <span>{isRevoked ? "吊销于" : "到期于"} {time(inactiveSince)}</span>
                    )}
                  </div>

                  <Disclosure
                    summary="权限与自检"
                    meta={warnCount > 0 ? <span className="text-warm-text">{warnCount} 项提醒</span> : `${isActive ? "" : "原有 "}${ag.allowed_actions.length} 项权限`}
                    className="ag-device-checks"
                    summaryClassName="ag-device-checks-toggle"
                  >
                    <div className="space-y-3 px-3.5 pb-3 [overflow-wrap:anywhere]">
                      {readiness && (
                        <div className="space-y-2 text-[13px] leading-5 text-ink-secondary">
                          <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-ink-muted">
                            <span>
                              设备自检
                              {readiness.checked_utc ? ` · ${formatDate(readiness.checked_utc)}` : ""}
                            </span>
                            {!recentlyOnline && <Badge tone="neutral">历史记录</Badge>}
                          </div>
                          <div className="ag-readiness-findings">
                            <span>
                              公钥
                              <strong className={recentlyOnline && readiness.owner_pub_matches ? "text-[#1e5f42]" : recentlyOnline ? "text-[#8c4516]" : "text-[#4a4e5c]"}>
                                {readiness.owner_pub_configured === false ? "未配置" : readiness.owner_pub_matches ? "匹配" : "待核对"}
                              </strong>
                            </span>
                            {ag.role === "EXECUTOR" && typeof claimKeyReady === "boolean" && (
                              <span>
                                本机钥匙
                                <strong className={recentlyOnline && claimKeyReady ? "text-[#1e5f42]" : recentlyOnline ? "text-[#8c4516]" : "text-[#4a4e5c]"}>
                                  {claimKeyReady ? "已配置" : "未配置"}
                                </strong>
                              </span>
                            )}
                            {typeof readiness.filevault_enabled === "boolean" && (
                              <span>
                                FileVault
                                <strong className={recentlyOnline && readiness.filevault_enabled ? "text-[#1e5f42]" : recentlyOnline ? "text-[#8c4516]" : "text-[#4a4e5c]"}>
                                  {readiness.filevault_enabled ? "已加密" : "未开启"}
                                </strong>
                              </span>
                            )}
                            {(rootsTotal > 0 || readiness.permissions?.whitelist_fs) && (
                              <span>
                                授权目录
                                <strong className={recentlyOnline && rootsTotal > 0 && rootsOK === rootsTotal ? "text-[#1e5f42]" : recentlyOnline ? "text-[#8c4516]" : "text-[#4a4e5c]"}>
                                  {rootsTotal === 0 ? "未配置" : `${rootsOK}/${rootsTotal} 可读`}
                                </strong>
                              </span>
                            )}
                            {readiness.permissions?.external_agent_cli && (
                              <span>
                                预设脚本
                                <strong className={recentlyOnline && readiness.agent_cli_ready ? "text-[#1e5f42]" : recentlyOnline ? "text-[#8c4516]" : "text-[#4a4e5c]"}>
                                  {readiness.agent_cli_ready ? `就绪（${readiness.agent_cli_presets ?? 0} 个预设）` : "配置待修"}
                                </strong>
                              </span>
                            )}
                          </div>
                          <div className="flex flex-wrap gap-x-3 gap-y-1 empty:hidden">
                            {typeof tokenDays === "number" && tokenDays <= 0 && (
                              <span className="font-medium text-[#9f2a26]">令牌已过期</span>
                            )}
                            {typeof tokenDays === "number" && tokenDays > 0 && tokenDays <= 30 && (
                              <span className="font-medium text-[#8c4516]">令牌剩余 {tokenDays} 天</span>
                            )}
                            {warningList.length > 0 ? (
                              <span className="text-[#8c4516]">提醒 {warningList.map(formatReadinessWarning).join("、")}</span>
                            ) : warnCount > 0 ? (
                              <span className="text-[#8c4516]">待关注 {warnCount} 项</span>
                            ) : null}
                          </div>
                        </div>
                      )}

                      <div className="flex items-baseline gap-2 text-[13px] leading-5 text-ink-secondary">
                        <span className="shrink-0 text-ink-muted">权限</span>
                        <ul className="flex min-w-0 flex-wrap gap-x-3 gap-y-1" role="list">
                          {ag.allowed_actions.map((act) => <li key={act}>{ACTION_LABELS[act] ?? act}</li>)}
                        </ul>
                      </div>

                      <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-[#646875]">
                        <span>
                          绑定钥匙
                          <span className="ml-1.5 font-medium text-[#14161f]">
                            {!ag.bound_recipient_id
                              ? "未绑定"
                              : recipientsLoading && !recipientsLoaded
                                ? "核对中…"
                                : recipientsError
                                  ? "已绑定，接收人加载失败"
                                  : rcpt
                                    ? rcpt.status === "ACTIVE"
                                      ? rcpt.label
                                      : `${rcpt.label}（钥匙已吊销）`
                                    : "已绑定，未找到接收人"}
                          </span>
                        </span>
                        <span className="tabular-nums">{isRevoked ? "原定到期" : "到期"} {formatDate(ag.expires_utc, false)}</span>
                      </div>
                    </div>
                  </Disclosure>

                  {isActive ? (
                    <div className="flex flex-wrap items-center justify-between gap-3">
                      <Button
                        type="button"
                        size="sm"
                        variant="secondary"
                        loading={dryRunBusyId === ag.id}
                        onClick={() => onTriggerDryRun(ag)}
                      >
                        <Play size={13} />试跑
                      </Button>
                      <button
                        type="button"
                        className="min-h-11 rounded-[var(--radius-control)] text-[13px] text-ink-muted transition-colors hover:text-danger focus-visible:text-danger sm:min-h-9"
                        onClick={() => onRequestRevoke(ag)}
                      >
                        吊销令牌
                      </button>
                    </div>
                  ) : (
                    <p className="flex min-h-11 items-center text-[13px] leading-5 text-ink-muted sm:min-h-9">
                      令牌已失效。再次连接需生成新配置。
                    </p>
                  )}
                </article>
              );
            })}
          </div>
        )}
      </div>
    );
  }

  if (activeTab === "mcp-guide") {
    const tools = (group: "daily" | "release") => (
      <dl className="grid gap-3 sm:gap-5 lg:grid-cols-2">
        {MCP_TOOLS_OVERVIEW.filter((tool) => tool.group === group).map((tool) => (
          <div key={tool.name} className={group === "daily" ? "card p-4 sm:p-6" : "min-w-0"}>
            <dt className="font-serif-cn text-[18px] font-medium leading-6 text-ink">
              {tool.title}
            </dt>
            <dd className="mt-1 text-[13px] leading-5 text-ink-secondary">{tool.desc}</dd>
            <dd className="mt-3 text-xs leading-5 text-ink-muted">
              <code className="mono [overflow-wrap:anywhere]">{tool.name}</code>
            </dd>
          </div>
        ))}
      </dl>
    );
    return (
      <div id="agents-panel-mcp-guide" role="tabpanel" aria-labelledby="agents-tab-mcp-guide" className="tab-panel-enter space-y-5">
        <div className="space-y-2">
          <h3 className="text-[13px] font-medium text-ink-secondary">MCP 日常工具</h3>
          {tools("daily")}
        </div>
        <Disclosure summary="交接工具" meta="默认关闭" className="ag-guide">
          {tools("release")}
          <p className="mt-4 text-[13px] leading-5 text-ink-secondary">
            交接时可在执行器设置 <code className="mono inline-block max-w-full text-xs [overflow-wrap:anywhere]">AFTERGLOW_MCP_INCLUDE_POSTMORTEM=true</code>
          </p>
        </Disclosure>
      </div>
    );
  }

  const recordsTitle = activeTab === "directives" ? "回执" : "投递记录";
  const hasRecords = activeTab === "directives" ? directives.length > 0 : webhooks.length > 0;
  const recordsFeedback = recordsError ? (
    <ErrorState
      message={`${recordsTitle}未同步。${hasRecords ? "下方为上次结果。" : ""}${recordsError}`}
      retry={onReloadRecords}
    />
  ) : recordsLoading && !hasRecords ? (
    <div role="status"><Loading label={`正在加载${recordsTitle}…`} /></div>
  ) : null;

  if (activeTab === "directives") {
    return (
      <div id="agents-panel-directives" role="tabpanel" aria-labelledby="agents-tab-directives" className="tab-panel-enter">
        {directives.length === 0 ? recordsFeedback ?? (
          <Card>
            <EmptyState
              icon={<ShieldCheck size={22} />}
              title="暂无回执"
              description="在「设备」中发起试跑。"
            />
          </Card>
        ) : (
          <div className="space-y-3">
            {recordsFeedback}
            {directives.map((dir) => {
              const ag = agentMap.get(dir.agent_id);
              const isDryRun = dir.kind === "DRY_RUN_TEST";
              const hasSummary = dir.result_summary && Object.keys(dir.result_summary).length > 0;
              return (
                <Card key={dir.id} className="space-y-3 sm:space-y-4">
                  <div className="flex flex-wrap items-center justify-between gap-3">
                    <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2">
                      <h3 className="font-serif-cn text-[18px] font-medium leading-6 text-ink [overflow-wrap:anywhere]">{ag?.label ?? dir.agent_id}</h3>
                      <Badge tone={directiveTone(dir.status)}>{directiveLabel(dir.status)}</Badge>
                      <Badge tone={isDryRun ? "amber" : "blue"}>
                        {isDryRun ? "试跑" : `${dir.bundle_count} 份签名密文包`}
                      </Badge>
                    </div>
                    <div className="flex items-center gap-2 text-xs text-[var(--color-ink-muted,#646875)]">
                      <Clock3 size={13} />{formatDate(dir.created_utc)}
                    </div>
                  </div>
                  {dir.last_error && <Notice tone="red" title="最近错误">{dir.last_error}</Notice>}
                  {hasSummary && (
                    <Disclosure summary="回执详情" className="ag-guide ag-device-guide">
                      <pre className="mono scrollbar-thin max-h-72 overflow-auto whitespace-pre-wrap rounded-[var(--radius-control)] bg-canvas p-3.5 text-xs leading-5 text-ink-secondary [overflow-wrap:anywhere]">
                        {JSON.stringify(dir.result_summary, null, 2)}
                      </pre>
                    </Disclosure>
                  )}
                </Card>
              );
            })}
          </div>
        )}
      </div>
    );
  }

  return (
    <div id="agents-panel-webhooks" role="tabpanel" aria-labelledby="agents-tab-webhooks" className="tab-panel-enter">
      {webhooks.length === 0 ? recordsFeedback ?? (
        <Card>
          <EmptyState
            icon={<Webhook size={22} />}
            title="暂无投递记录"
          />
        </Card>
      ) : (
        <div className="space-y-3">
          {recordsFeedback}
          {webhooks.map((wh) => (
            <Card key={wh.id} className="space-y-3 sm:space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2">
                  <h3 className="font-serif-cn text-[18px] font-medium leading-6 text-ink [overflow-wrap:anywhere]">
                    {agentMap.get(wh.agent_id)?.label ?? wh.agent_id}
                  </h3>
                  <Badge tone={wh.status === "DELIVERED" ? "green" : wh.status === "DEAD_LETTER" ? "red" : "amber"}>
                    {webhookStatusLabel(wh.status)}
                  </Badge>
                </div>
                <span className="text-xs text-[var(--color-ink-muted,#646875)]">
                  尝试 {wh.attempt_count} 次 · {formatDate(wh.updated_utc)}
                </span>
              </div>
              <div className="mono truncate text-xs text-[var(--color-ink-secondary,#4a4e5c)]" title="已隐藏路径与查询参数中的潜在凭据">
                {maskWebhookURL(wh.target_url)}
              </div>
              {wh.last_error && <Notice tone="red">{wh.last_error}</Notice>}
            </Card>
          ))}
        </div>
      )}
    </div>
  );
}
