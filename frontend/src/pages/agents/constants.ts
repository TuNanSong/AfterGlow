import { encodeBase64URL, lenPrefix, utf8 } from "../../crypto";
import type { AgentActionKind, AgentEndpoint, AgentRole, RegisteredAgentResult } from "../../types";

export const ACTION_OPTIONS: Array<{
  key: AgentActionKind;
  label: string;
  desc: string;
  roles: AgentRole[];
  danger?: boolean;
}> = [
  { key: "pulse_read", label: "读取状态", desc: "查看倒计时，不能代签。", roles: ["COMPANION", "EXECUTOR"] },
  { key: "tandem_reminder", label: "同步提醒", desc: "写入 Apple 提醒事项。", roles: ["COMPANION", "EXECUTOR"] },
  { key: "handover_package", label: "生成交接档案", desc: "本机验签、解密后保存。", roles: ["EXECUTOR"] },
  { key: "media_export", label: "导出资料", desc: "仅复制授权目录中的资料。", roles: ["EXECUTOR"] },
  { key: "web_backup", label: "保存网页", desc: "仅限公开的 HTTPS 页面。", roles: ["EXECUTOR"] },
  { key: "local_cleanup", label: "清理指定目录", desc: "默认仅演练，解锁后可删除文件。", roles: ["EXECUTOR"], danger: true },
  { key: "agent_cli_task", label: "运行预设脚本", desc: "仅限非敏感任务，需在本机预设并解锁。", roles: ["EXECUTOR"], danger: true },
];

export const ACTION_LABELS: Record<string, string> = Object.fromEntries(
  ACTION_OPTIONS.map((item) => [item.key, item.label]),
);

export const MCP_TOOLS_OVERVIEW: Array<{
  name: string;
  title: string;
  desc: string;
  group: "daily" | "release";
}> = [
  {
    name: "afterglow_pulse_status",
    title: "查看倒计时",
    desc: "只读，不代签。",
    group: "daily",
  },
  {
    name: "afterglow_sync_tandem_reminder",
    title: "同步提醒",
    desc: "将签到日期和预警写入 Apple 提醒事项。",
    group: "daily",
  },
  {
    name: "afterglow_poll_directives",
    title: "领取交接指令",
    desc: "正式交接后，由执行器领取。",
    group: "release",
  },
  {
    name: "afterglow_report_directive",
    title: "回传执行结果",
    desc: "记录进度和脱敏摘要。",
    group: "release",
  },
];

export const STRONG_RECHECK_PRESETS = [
  { days: 15, label: "15 天" },
  { days: 30, label: "30 天" },
  { days: 60, label: "60 天" },
  { days: 90, label: "90 天" },
] as const;

export const ROOT_PRESETS = [
  { label: "桌面私密文件夹", path: "$HOME/Desktop/AfterglowSafeZone" },
  { label: "文稿整理目录", path: "$HOME/Documents/AfterglowHandover" },
  { label: "家庭相册归档", path: "$HOME/Pictures/FamilyArchive" },
];

export const claimOwnerAAD = () => lenPrefix(utf8("afterglow-claim-key-owner-v1"));

export type CapabilityState = "ready" | "locked" | "partial" | "off";

export interface CapabilityItem {
  id: string;
  title: string;
  phase: "平时可用" | "强制约束" | "正式交接时";
  state: CapabilityState;
  statusLabel: string;
  reason: string;
}

export interface IssuedBundle extends RegisteredAgentResult {
  passiveToken?: string;
  strongRecheckDays: number;
  partialWarning?: string;
  claimPaper?: string;
  allowedRoots: string;
  setupMode: "mcp" | "executor";
}

export const AGENT_ONLINE_WINDOW_MS = 24 * 60 * 60 * 1000;
const CLOCK_SKEW_MS = 2 * 60 * 1000;
export const DRY_RUN_FRESH_WINDOW_MS = 30 * 24 * 60 * 60 * 1000;
const SHELL_FORBIDDEN_RE = /[\r\n\0;|&`<>'"\\$()]/;

export function directiveTone(status: string): "green" | "amber" | "red" | "blue" | "neutral" {
  switch (status) {
    case "SUCCEEDED": return "green";
    case "PENDING":
    case "CLAIMED":
    case "RUNNING": return "blue";
    case "FAILED": return "red";
    default: return "neutral";
  }
}

export function directiveLabel(status: string) {
  const map: Record<string, string> = {
    PENDING: "待认领",
    CLAIMED: "已认领",
    RUNNING: "执行中",
    SUCCEEDED: "已完成",
    FAILED: "执行失败",
    CANCELLED: "已取消",
  };
  return map[status] ?? status;
}

export function webhookStatusLabel(status: string) {
  const map: Record<string, string> = {
    PENDING: "待投递",
    IN_FLIGHT: "投递中",
    DELIVERED: "已投递",
    FAILED_RETRYING: "重试中",
    DEAD_LETTER: "投递失败",
    CANCELLED: "已取消",
  };
  return map[status] ?? status;
}

export function isAgentRecentlyOnline(lastSeenUTC?: string, referenceNowMs = Date.now()): boolean {
  if (!lastSeenUTC) return false;
  const ts = Date.parse(lastSeenUTC);
  return Number.isFinite(ts) && ts <= referenceNowMs + CLOCK_SKEW_MS && referenceNowMs - ts <= AGENT_ONLINE_WINDOW_MS;
}

function shellSingleQuote(value: string): string {
  return `'${value.replace(/'/g, "'\\''")}'`;
}

export function validateAllowedRootsInput(raw: string): string | null {
  const trimmed = raw.trim();
  if (!trimmed) return null;
  const parts = trimmed.split(",").map((p) => p.trim()).filter(Boolean);
  if (parts.length === 0) return null;
  for (const part of parts) {
    const normalized = part.startsWith("$HOME/") ? `/HOME_PLACEHOLDER/${part.slice("$HOME/".length)}` : part;
    if (!part.startsWith("/") && !part.startsWith("$HOME/") && !part.startsWith("~/")) {
      return `白名单目录「${part}」必须是绝对路径（以 /、~/ 或 $HOME/ 开头）`;
    }
    if (part.includes("..") || SHELL_FORBIDDEN_RE.test(normalized)) {
      return `白名单目录「${part}」包含不允许的特殊字符或父目录跳转（..）`;
    }
  }
  return null;
}

export function agentStatusBadge(agent: AgentEndpoint, referenceNowMs = Date.now()): { label: string; tone: "green" | "amber" | "red" | "neutral" } {
  if (agent.status !== "ACTIVE" || agent.revoked_utc) return { label: "已吊销", tone: "red" };
  const exp = Date.parse(agent.expires_utc);
  if (Number.isFinite(exp) && exp <= referenceNowMs) return { label: "已过期", tone: "neutral" };
  if (!agent.last_seen_utc) return { label: "待连接", tone: "amber" };
  const seen = Date.parse(agent.last_seen_utc);
  if (!Number.isFinite(seen) || seen > referenceNowMs + CLOCK_SKEW_MS) return { label: "连接时间待核对", tone: "amber" };
  if (!isAgentRecentlyOnline(agent.last_seen_utc, referenceNowMs)) return { label: "超过 24 小时未连接", tone: "amber" };
  return { label: "近 24 小时活跃", tone: "green" };
}

export function maskWebhookURL(raw: string): string {
  try {
    const u = new URL(raw);
    if (u.protocol === "https:" || u.protocol === "http:") return u.origin;
  } catch {
    // A malformed target can also contain private routing information.
  }
  return "地址已隐藏";
}

export function formatReadinessWarning(code: string): string {
  if (code.startsWith("executor_token_expiring_in_")) {
    const raw = code.slice("executor_token_expiring_in_".length).replace(/d$/, "");
    const n = Number(raw);
    if (Number.isFinite(n) && n <= 0) return "执行器令牌已过期";
    return `执行器令牌剩余 ${raw} 天`;
  }
  const map: Record<string, string> = {
    owner_pub_mismatch: "公钥与服务端不匹配",
    safety_lock_armed_false: "保险栓锁定（演练态）",
    claim_key_missing: "未配置本机领取密钥",
    forbidden_root_configured: "包含禁止的系统根目录",
    root_permission_denied: "部分白名单目录无权读取（需 TCC 授权）",
    agent_cli_config_missing: "缺少善后脚本配置文件",
    agent_cli_config_invalid: "善后脚本配置无效或权限非 0600",
    agent_cli_no_presets: "善后脚本尚无可用预设",
    filevault_disabled: "Mac 未开启 FileVault 全盘加密",
  };
  return map[code] ?? code;
}

export function buildPairingCode(opts: {
  origin: string;
  label: string;
  role: AgentRole;
  bearerToken: string;
  passiveToken?: string;
  ownerSignPub: string;
  allowedRoots: string;
  strongRecheckDays: number;
}): string {
  const payload: Record<string, unknown> = {
    v: 1,
    url: opts.origin,
    label: opts.label,
    role: opts.role,
    agent_token: opts.bearerToken,
    reminder_days: 15,
    strong_recheck_days: opts.strongRecheckDays,
  };
  if (opts.passiveToken) payload.passive_token = opts.passiveToken;
  if (opts.ownerSignPub) payload.owner_sign_pub = opts.ownerSignPub;
  if (opts.allowedRoots && opts.role === "EXECUTOR") {
    payload.allowed_roots = opts.allowedRoots
      .split(",")
      .map((p) => p.trim())
      .filter(Boolean)
      .map((p) => (p.startsWith("$HOME/") ? `~/${p.slice("$HOME/".length)}` : p))
      .join(",");
  }
  return `AGPAIR1:${encodeBase64URL(utf8(JSON.stringify(payload)))}`;
}

export function buildAIPrompt(opts: {
  origin: string;
  label: string;
  role: AgentRole;
  allowedActions: string[];
  bearerToken: string;
  passiveToken?: string;
  ownerSignPub: string;
  webhookSecret?: string;
  claimPaper?: string;
  allowedRoots: string;
  strongRecheckDays: number;
  setupMode: "mcp" | "executor";
  includeSecrets: boolean;
}): string {
  const tokenVal = opts.includeSecrets
    ? opts.bearerToken
    : "<仅本机脚本写入>";
  const passiveVal = opts.includeSecrets
    ? opts.passiveToken
    : "<仅本机脚本写入>";
  const webhookVal = opts.includeSecrets
    ? opts.webhookSecret
    : "<仅本机脚本写入>";
  const lines = [
    `请在这台 Mac 上配置并验证 AfterGlow ${opts.setupMode === "executor" ? "Mac 伴侣与 MCP" : "AI 助手（MCP）"}。`,
    "",
    "【连接参数（仅保存在本机 0600 权限文件，勿上传到任何公开位置）】",
    `- AFTERGLOW_URL: ${opts.origin}`,
    `- AFTERGLOW_AGENT_TOKEN: ${tokenVal}`,
    `- 伴侣名称与模式: ${opts.label} (${opts.role})`,
  ];
  if (opts.passiveToken) {
    lines.push(`- AFTERGLOW_PASSIVE_TOKEN (自动续期，每 ${opts.strongRecheckDays} 天须本人签到): ${passiveVal}`);
  }
  if (opts.ownerSignPub) lines.push(`- AFTERGLOW_OWNER_SIGN_PUB: ${opts.ownerSignPub}`);
  if (opts.claimPaper) {
    lines.push(
      "- AFTERGLOW_AGENT_CLAIM_KEY: 仅由我在本机运行 setup-afterglow-companion.command 写入 ~/.afterglow/agent-claim-key.txt (0600)，请勿索要或显示钥匙。",
    );
  }
  if (opts.allowedRoots && opts.role === "EXECUTOR") lines.push(`- AFTERGLOW_ALLOWED_ROOTS (允许操作的白名单文件夹): ${opts.allowedRoots}`);
  if (opts.role === "EXECUTOR" && opts.allowedActions.includes("agent_cli_task")) {
    lines.push("- AFTERGLOW_AGENT_CLI_CONFIG (非高敏预设白名单): ~/.afterglow/agent-cli.json (须为 0600 权限，默认不解锁)");
  }
  if (opts.webhookSecret) lines.push(`- AFTERGLOW_WEBHOOK_SECRET: ${webhookVal}`);

  lines.push(
    "",
    opts.setupMode === "executor"
      ? "1. 检查 `/Applications/AfterGlow Companion.app`。如需安装本机开发版，请先确认旧版已退出，再在源码目录运行 `bash scripts/build-macos-companion.sh --install`。仅构建命令行工具可用 `make build-agents`。"
      : "1. 检查 App 内的 `afterglow-mcp` 或源码目录的 `backend/bin/afterglow-mcp`，缺失时运行 `make build-agents`。",
    "2. 检查 `~/.afterglow`（0700）与 `~/.afterglow/companion.env`（0600）" +
      (opts.claimPaper ? "、`~/.afterglow/agent-claim-key.txt`（0600）" : "") +
      "。如缺失，暂停并提醒我在本机运行下载的 .command 脚本。请勿读取或输出凭据。",
    "3. 在当前 AI 客户端配置 MCP。使用 `/Applications/AfterGlow Companion.app/Contents/Helpers/afterglow-mcp` 或 `backend/bin/afterglow-mcp` 的绝对路径。",
    "4. 打开已安装的 AfterGlow Companion.app，或用 `afterglow-companion run --once` 测试连接。在网页核对上次连接时间，反馈实际结果。设置开机自启前请先征求同意。",
  );
  return lines.join("\n");
}

export function buildInstallerScript(opts: {
  origin: string;
  bearerToken: string;
  passiveToken?: string;
  ownerSignPub: string;
  webhookSecret?: string;
  claimPaper?: string;
  role: AgentRole;
  allowedActions: string[];
  allowedRoots: string;
}): string {
  const safeRoots = opts.allowedRoots
    .split(",")
    .map((p) => p.trim())
    .filter(Boolean)
    .map((p) => (p.startsWith("$HOME/") ? `~/${p.slice("$HOME/".length)}` : p))
    .join(",");
  const wantsWhitelistFS =
    opts.role === "EXECUTOR" &&
    (opts.allowedActions.includes("media_export") || opts.allowedActions.includes("local_cleanup"));
  const wantsAgentCLI = opts.role === "EXECUTOR" && opts.allowedActions.includes("agent_cli_task");
  const extraFlags = [
    ...(opts.role === "EXECUTOR" && opts.claimPaper ? ['--claim-key-file "$AG_DIR/agent-claim-key.txt"'] : []),
    ...(wantsWhitelistFS ? ["--enable-whitelist-fs"] : []),
  ].join(" ");
  const lines = [
    "#!/usr/bin/env bash",
    "set -euo pipefail",
    "# 注意：本脚本含本机一次性凭据，先收紧自身权限为 0700（仅当前用户可读可执行），写入 ~/.afterglow（权限 0600）后测试心跳（默认不解锁）。",
    'chmod 700 "$0" 2>/dev/null || true',
    "",
    'AG_DIR="$HOME/.afterglow"',
    'mkdir -p "$AG_DIR" && chmod 700 "$AG_DIR"',
    "umask 077",
    `cat > "$AG_DIR/companion.env" <<'EOF'`,
    `AFTERGLOW_URL=${shellSingleQuote(opts.origin)}`,
    `AFTERGLOW_CONSOLE_URL=${shellSingleQuote(opts.origin)}`,
    `AFTERGLOW_AGENT_TOKEN=${shellSingleQuote(opts.bearerToken)}`,
    ...(opts.passiveToken ? [`AFTERGLOW_PASSIVE_TOKEN=${shellSingleQuote(opts.passiveToken)}`] : []),
    ...(opts.ownerSignPub ? [`AFTERGLOW_OWNER_SIGN_PUB=${shellSingleQuote(opts.ownerSignPub)}`] : []),
    ...(opts.webhookSecret ? [`AFTERGLOW_WEBHOOK_SECRET=${shellSingleQuote(opts.webhookSecret)}`] : []),
    ...(safeRoots ? [`AFTERGLOW_ALLOWED_ROOTS=${shellSingleQuote(safeRoots)}`] : []),
    "AFTERGLOW_REMINDER_DAYS='15'",
    "AFTERGLOW_REMINDER_HOUR='10'",
    ...(wantsAgentCLI ? ['# 如需启用非高敏外部 CLI，请先建 0600 权限的 $HOME/.afterglow/agent-cli.json 再取消注释并附加 --enable-agent-cli', '# AFTERGLOW_AGENT_CLI_CONFIG="$HOME/.afterglow/agent-cli.json"'] : []),
    "EOF",
    'chmod 600 "$AG_DIR/companion.env"',
  ];
  if (opts.claimPaper) {
    lines.push(
      `printf '%s\\n' ${shellSingleQuote(opts.claimPaper)} > "$AG_DIR/agent-claim-key.txt"`,
      'chmod 600 "$AG_DIR/agent-claim-key.txt"',
    );
  }
  lines.push(
    'BIN_COMP="$(command -v afterglow-companion || true)"',
    'for cand in "/Applications/AfterGlow Companion.app/Contents/Helpers/afterglow-companion" "$HOME/Applications/AfterGlow Companion.app/Contents/Helpers/afterglow-companion" "$PWD/backend/bin/afterglow-companion" "$HOME/afterglow/backend/bin/afterglow-companion" "$HOME/.local/bin/afterglow-companion" "/usr/local/bin/afterglow-companion"; do',
    '  if [ -z "$BIN_COMP" ] && [ -x "$cand" ]; then BIN_COMP="$cand"; break; fi',
    "done",
    'set -a && source "$AG_DIR/companion.env" && set +a',
    "STATUS_RC=0",
    'if [ -n "$BIN_COMP" ]; then',
    extraFlags
      ? `  "$BIN_COMP" run --once ${extraFlags} --reminder-days 15`
      : '  "$BIN_COMP" run --once --reminder-days 15',
    '  echo "已连接，请在网页的「设备」中核对。"',
    "else",
    '  echo "配置已写入，未找到 Mac 伴侣，尚未连接。"',
    '  echo "请安装并打开 Mac 伴侣。构建本机开发版前请先退出旧版，再在源码目录运行 bash scripts/build-macos-companion.sh --install。"',
    "  STATUS_RC=1",
    "fi",
    'if [ -d "/Applications/AfterGlow Companion.app" ]; then open "/Applications/AfterGlow Companion.app" || true; elif [ -d "$HOME/Applications/AfterGlow Companion.app" ]; then open "$HOME/Applications/AfterGlow Companion.app" || true; fi',
    'echo ""',
    'echo "配置已保存到 ~/.afterglow。请删除下载的脚本。"',
    'read -r -p "按回车键关闭窗口..." _ || true',
    'exit "$STATUS_RC"',
  );
  return lines.join("\n") + "\n";
}
