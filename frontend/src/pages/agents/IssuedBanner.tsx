import { useState } from "react";
import { Check, Copy, Download, KeyRound } from "lucide-react";
import { saveBlob } from "../../lib/api";
import { copyText } from "../../lib/utils";
import { Button, Card, Disclosure, Notice, SecretDisplay, StatusDot } from "../../components/ui";
import type { IssuedBundle } from "./constants";

const RUN_INSTALLER_CMD = 'bash "$HOME/Downloads/setup-afterglow-companion.command"';

interface IssuedBannerProps {
  issued: IssuedBundle;
  issuedConnected: boolean;
  pollExpired: boolean;
  confirmDismiss: boolean;
  setConfirmDismiss: (v: boolean) => void;
  onDismiss: () => void;
  onRetryPoll: () => void;
  installerScript: string;
  pairingCode: string;
  aiPrompt: string;
  mcpSnippet: string;
  codexTomlSnippet: string;
  includeSecretsInPrompt: boolean;
  setIncludeSecretsInPrompt: (v: boolean) => void;
  copiedPrompt: boolean;
  copiedPairingCode: boolean;
  onCopyPrompt: () => void;
  onCopyPairingCode: () => void;
  onDownloadedScript: () => void;
}

export function IssuedBanner({
  issued,
  issuedConnected,
  pollExpired,
  confirmDismiss,
  setConfirmDismiss,
  onDismiss,
  onRetryPoll,
  installerScript,
  pairingCode,
  aiPrompt,
  mcpSnippet,
  codexTomlSnippet,
  includeSecretsInPrompt,
  setIncludeSecretsInPrompt,
  copiedPrompt,
  copiedPairingCode,
  onCopyPrompt,
  onCopyPairingCode,
  onDownloadedScript,
}: IssuedBannerProps) {
  const [copiedRunCmd, setCopiedRunCmd] = useState(false);

  const [copyFailed, setCopyFailed] = useState(false);

  async function copyRunCommand() {
    try {
      await copyText(RUN_INSTALLER_CMD);
      setCopyFailed(false);
      setCopiedRunCmd(true);
      window.setTimeout(() => setCopiedRunCmd(false), 2000);
    } catch {
      setCopiedRunCmd(false);
      setCopyFailed(true);
    }
  }

  return (
    <Card className="space-y-4 sm:space-y-5">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0 space-y-1.5">
          <h2 className="font-serif-cn text-[18px] font-medium leading-6 text-ink [overflow-wrap:anywhere] sm:text-[19px]">
            {issued.endpoint.label}
          </h2>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
            <span role="status">
              <StatusDot className="ag-device-status" tone={issuedConnected ? "green" : "amber"}>
                {issuedConnected ? "已连接" : pollExpired ? "未检测到连接" : "等待连接…"}
              </StatusDot>
            </span>
            {!issuedConnected && pollExpired && (
              <Button size="sm" variant="secondary" onClick={onRetryPoll}>重新检测</Button>
            )}
          </div>
        </div>
        {!confirmDismiss && (
          <Button variant="ghost" size="sm" className="shrink-0" onClick={() => setConfirmDismiss(true)}>收起</Button>
        )}
      </div>
      {confirmDismiss && (
        <div className="flex flex-wrap items-center justify-between gap-2 rounded-[var(--radius-control)] bg-warm-soft px-3 py-2">
          <span className="text-[13px] leading-5 text-warm-text">收起后凭据不再显示</span>
          <div className="flex items-center gap-2">
            <Button variant="ghost" size="sm" onClick={() => setConfirmDismiss(false)}>取消</Button>
            <Button variant="danger" size="sm" onClick={onDismiss}>确认收起</Button>
          </div>
        </div>
      )}

      {issued.partialWarning && (
        <Notice tone="amber" title="部分配置未完成">
          {issued.partialWarning}
        </Notice>
      )}

      <p className="text-[13px] leading-5 text-ink-secondary">
        {issued.claimPaper
          ? "仅脚本包含解密钥匙。配对码可粘贴到 Mac 伴侣。"
          : "在本机运行脚本，或将配对码粘贴到 Mac 伴侣。"}
        <span className="text-[#8c4516]">两者均含凭据，请勿转发。</span>
      </p>
      <div className="grid gap-2.5 min-[365px]:flex min-[365px]:flex-wrap min-[365px]:items-center">
        <Button
          size="md"
          onClick={() => {
            saveBlob(installerScript, "setup-afterglow-companion.command", "text/x-shellscript;charset=utf-8");
            onDownloadedScript();
          }}
        >
          <Download size={15} />下载配置脚本
        </Button>
        <Button size="md" variant="secondary" onClick={onCopyPairingCode}>
          {copiedPairingCode ? <Check size={15} /> : <KeyRound size={15} />}
          {copiedPairingCode ? "已复制配对码" : "复制配对码"}
        </Button>
      </div>

      <div className="ag-guides">
        <Disclosure summary="如何运行脚本" className="ag-guide ag-device-guide">
          <div className="space-y-2 text-[13px] leading-5 text-ink-secondary">
            <p>在终端运行。请核对下载文件名，运行后删除脚本。</p>
            <div className="flex flex-wrap items-center justify-between gap-2 rounded-[8px] bg-[#f9f6f0] p-3">
              <code className="select-all break-all font-mono text-[11.5px] text-[#14161f]">{RUN_INSTALLER_CMD}</code>
              <Button size="sm" variant="ghost" onClick={() => void copyRunCommand()}>
                {copiedRunCmd ? <Check size={13} /> : <Copy size={13} />}
                {copiedRunCmd ? "已复制" : "复制命令"}
              </Button>
            </div>
            {copyFailed && <span role="alert" className="text-[#9f2a26]">复制失败，请手动复制。</span>}
          </div>
        </Disclosure>
        <Disclosure
          summary="AI 安装说明"
          meta={includeSecretsInPrompt ? <span className="text-[#8c4516]">含凭据</span> : "不含令牌"}
          className="ag-guide ag-device-guide"
        >
          <div className="space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <p className="text-[13px] leading-5 text-ink-secondary">
                {includeSecretsInPrompt ? "仅限可信的本地工具，请勿发给云端 AI。" : "检查本机环境并配置 MCP。"}
              </p>
              <Button size="sm" variant="secondary" onClick={onCopyPrompt}>
                {copiedPrompt ? <Check size={14} /> : <Copy size={14} />}
                {copiedPrompt ? "已复制" : "复制说明"}
              </Button>
            </div>

            <pre className="scrollbar-thin max-h-44 overflow-auto whitespace-pre-wrap break-all rounded-[var(--radius-control)] bg-canvas p-3.5 font-sans text-[13px] leading-6 text-ink-secondary">
              {aiPrompt}
            </pre>

            <label className="flex min-h-11 cursor-pointer items-start gap-2 rounded-[var(--radius-control)] px-2 py-3 text-[13px] leading-5 text-ink-secondary has-checked:bg-warm-soft">
              <input
                type="checkbox"
                className="mt-0.5 h-4 w-4 shrink-0 accent-[#8c4516]"
                checked={includeSecretsInPrompt}
                onChange={(e) => setIncludeSecretsInPrompt(e.target.checked)}
              />
              <span>
                <strong className="text-[#8c4516]">
                  附带连接令牌
                  {issued.passiveToken ? "、自动续期令牌" : ""}
                  {issued.webhook_secret ? "与 Webhook 密钥" : ""}
                </strong>
                （不含解密钥匙）
              </span>
            </label>
          </div>
        </Disclosure>

        <Disclosure summary="手动配置" className="ag-guide ag-device-guide">
          <div className="space-y-3 text-[13px] leading-5">
            <Notice tone="amber">
              凭据仅限本机使用。配置文件请设为 0600，勿上传。
            </Notice>
            <SecretDisplay className="ag-device-code" label="配对码（不含解密钥匙）" value={pairingCode} />
            <div className="grid gap-3 lg:grid-cols-2">
              <SecretDisplay className="ag-device-code" label="伴侣连接令牌（AFTERGLOW_AGENT_TOKEN）" value={issued.bearer_token} />
              {issued.passiveToken && (
                <SecretDisplay
                  className="ag-device-code"
                  label={`自动续期令牌（AFTERGLOW_PASSIVE_TOKEN · 每 ${issued.strongRecheckDays} 天本人签到）`}
                  value={issued.passiveToken}
                />
              )}
              {issued.claimPaper && (
                <SecretDisplay className="ag-device-code" label="本机解密钥匙（AGCK1 · 仅写入 ~/.afterglow/agent-claim-key.txt）" value={issued.claimPaper} />
              )}
            </div>
            <SecretDisplay
              className="ag-device-code"
              label={
                issued.setupMode === "mcp"
                  ? "Antigravity / Cursor（JSON，粘贴前请把 command 替换为本机 afterglow-mcp 绝对路径）"
                  : "Antigravity / Cursor（JSON，仅含基础连接令牌）"
              }
              value={mcpSnippet}
            />
            <SecretDisplay
              className="ag-device-code"
              label={
                issued.setupMode === "mcp"
                  ? "Codex（追加到 ~/.codex/config.toml，粘贴前请把 command 替换为绝对路径）"
                  : "Codex（追加到 ~/.codex/config.toml，仅含基础连接令牌）"
              }
              value={codexTomlSnippet}
            />
          </div>
        </Disclosure>
      </div>
    </Card>
  );
}
