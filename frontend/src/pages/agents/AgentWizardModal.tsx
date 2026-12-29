import type { FormEvent } from "react";
import { cx } from "../../lib/utils";
import type { AgentActionKind, AgentRole, Recipient } from "../../types";
import type { UnlockedVault } from "../../components/AuthContext";
import { VaultUnlock } from "../../components/VaultUnlock";
import { Button, Disclosure, Field, FieldGroup, Modal, Notice } from "../../components/ui";
import { ACTION_OPTIONS, ROOT_PRESETS, STRONG_RECHECK_PRESETS } from "./constants";

interface AgentWizardModalProps {
  open: boolean;
  busy: boolean;
  onClose: () => void;
  onSubmit: (event: FormEvent) => void;
  role: AgentRole;
  onSelectMode: (mode: "mcp" | "executor") => void;
  label: string;
  setLabel: (v: string) => void;
  enablePassiveKeepalive: boolean;
  setEnablePassiveKeepalive: (v: boolean) => void;
  strongRecheckDays: number;
  onSelectStrongRecheck: (days: number) => void;
  recipientMode: "auto_create" | "existing" | "none";
  setRecipientMode: (v: "auto_create" | "existing" | "none") => void;
  boundRecipientID: string;
  setBoundRecipientID: (v: string) => void;
  activeAgentRecipients: Recipient[];
  vault: UnlockedVault | null;
  ttlDays: string;
  setTTLDays: (v: string) => void;
  allowedRoots: string;
  setAllowedRoots: (updater: string | ((cur: string) => string)) => void;
  allowedActions: AgentActionKind[];
  onToggleAction: (key: AgentActionKind) => void;
  actionError: string;
}

export function AgentWizardModal({
  open,
  busy,
  onClose,
  onSubmit,
  role,
  onSelectMode,
  label,
  setLabel,
  enablePassiveKeepalive,
  setEnablePassiveKeepalive,
  strongRecheckDays,
  onSelectStrongRecheck,
  recipientMode,
  setRecipientMode,
  boundRecipientID,
  setBoundRecipientID,
  activeAgentRecipients,
  vault,
  ttlDays,
  setTTLDays,
  allowedRoots,
  setAllowedRoots,
  allowedActions,
  onToggleAction,
  actionError,
}: AgentWizardModalProps) {
  return (
    <Modal
      open={open}
      onClose={() => { if (!busy) onClose(); }}
      title="新建连接"
      medium
      footer={
        <div className="flex justify-end gap-2">
          <Button type="button" variant="secondary" onClick={onClose} disabled={busy}>
            取消
          </Button>
          <Button
            type="submit"
            form="agent-wizard-form"
            loading={busy}
            disabled={role === "EXECUTOR" && recipientMode === "auto_create" && !vault}
          >
            生成配置
          </Button>
        </div>
      }
    >
      <form id="agent-wizard-form" onSubmit={onSubmit} className="space-y-4">
        <FieldGroup label="连接方式">
          <div className="ag-device-modes grid grid-cols-2 gap-2.5">
            <button
              type="button"
              aria-pressed={role === "EXECUTOR"}
              onClick={() => onSelectMode("executor")}
              className="ag-device-choice press-feedback"
            >
              <strong className="font-semibold">Mac 伴侣</strong>
              <span>提醒、续期、交接</span>
            </button>
            <button
              type="button"
              aria-pressed={role === "COMPANION"}
              onClick={() => onSelectMode("mcp")}
              className="ag-device-choice press-feedback"
            >
              <strong className="font-semibold">AI 助手</strong>
              <span>查倒计时、同步提醒</span>
            </button>
          </div>
        </FieldGroup>

        <Field label="设备名称" required>
          <input
            className="input"
            value={label}
            onChange={(e) => setLabel(e.target.value)}
            maxLength={128}
            placeholder={role === "EXECUTOR" ? "我的 MacBook" : "我的 AI 助手"}
            required
          />
        </Field>

        {role === "EXECUTOR" && (
          <div className="linen-panel space-y-3 p-3.5 sm:p-4">
            <label className="flex min-h-11 cursor-pointer items-start gap-2.5 text-[13px] leading-5">
              <input
                type="checkbox"
                className="mt-0.5 h-4 w-4 shrink-0 accent-[#14161f]"
                checked={enablePassiveKeepalive}
                onChange={(e) => setEnablePassiveKeepalive(e.target.checked)}
              />
              <div className="min-w-0">
                <div className="font-medium text-[#14161f]">使用 Mac 时自动续期</div>
                <div className="mt-0.5 text-xs leading-5 text-ink-muted">
                  锁屏时暂停，到期仍需本人签到。
                </div>
              </div>
            </label>

            {enablePassiveKeepalive && (
              <div className="space-y-2">
                <div className="flex flex-wrap items-baseline justify-between gap-x-2 gap-y-1 text-xs">
                  <span className="font-medium text-[#14161f]">本人签到间隔上限</span>
                  <span className="text-[#646875]">
                    {strongRecheckDays === 0 ? "保留账户设置" : "更改将影响所有设备"}
                  </span>
                </div>
                <div className="grid grid-cols-4 gap-1.5">
                  {STRONG_RECHECK_PRESETS.map((opt) => {
                    const selected = strongRecheckDays === opt.days;
                    return (
                      <button
                        key={opt.days}
                        type="button"
                        aria-pressed={selected}
                        onClick={() => onSelectStrongRecheck(opt.days)}
                        className="ag-device-choice press-feedback"
                      >
                        {opt.label}
                      </button>
                    );
                  })}
                </div>
              </div>
            )}
          </div>
        )}

        {role === "EXECUTOR" && (
          recipientMode === "auto_create" && !vault ? (
            <div className="space-y-3 rounded-[var(--radius-panel)] bg-canvas p-3.5 sm:p-4">
              <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
                <span className="font-medium text-[#14161f]">解锁信匣，生成本机钥匙</span>
                <button
                  type="button"
                  onClick={() => setRecipientMode("none")}
                  className="ag-text-hit [--hit-shift:-3px] text-[11.5px] text-[#646875] underline underline-offset-2 hover:text-[#14161f]"
                >
                  暂不绑定
                </button>
              </div>
              <VaultUnlock inline noForm />
            </div>
          ) : (
            <div className="px-1 text-[13px] leading-5 text-ink-secondary [overflow-wrap:anywhere]">
              <span>
                {recipientMode === "auto_create"
                  ? "新钥匙将写入本机配置脚本。"
                  : recipientMode === "existing"
                    ? `已选钥匙 · ${activeAgentRecipients.find((r) => r.id === boundRecipientID)?.label ?? "已选钥匙"}`
                    : "未绑定钥匙，无法解密交接包。"}
              </span>
            </div>
          )
        )}

        <Disclosure
          summary="权限与有效期"
          meta={`${allowedActions.length} 项权限 · ${ttlDays || "—"} 天`}
          className="ag-guide ag-device-guide"
        >
          <div className="space-y-5 pb-1">
            <Field label="令牌有效期（天）">
              <input
                className="input mono max-w-[160px]"
                type="number"
                min={1}
                max={1825}
                value={ttlDays}
                onChange={(e) => setTTLDays(e.target.value)}
                required
              />
            </Field>

            {role === "EXECUTOR" && (
              <>
                <FieldGroup label="本机解密钥匙">
                  <div className="grid gap-2 sm:grid-cols-3">
                    <button
                      type="button"
                      aria-pressed={recipientMode === "auto_create"}
                      onClick={() => setRecipientMode("auto_create")}
                      className="ag-device-choice"
                    >
                      新建钥匙
                    </button>
                    <button
                      type="button"
                      aria-pressed={recipientMode === "existing"}
                      disabled={activeAgentRecipients.length === 0}
                      onClick={() => {
                        setRecipientMode("existing");
                        if (!boundRecipientID && activeAgentRecipients.length > 0) setBoundRecipientID(activeAgentRecipients[0].id);
                      }}
                      className="ag-device-choice"
                    >
                      绑定已有（{activeAgentRecipients.length}）
                    </button>
                    <button
                      type="button"
                      aria-pressed={recipientMode === "none"}
                      onClick={() => setRecipientMode("none")}
                      className="ag-device-choice"
                    >
                      暂不绑定
                    </button>
                  </div>
                  {recipientMode === "existing" && (
                    <select aria-label="选择已有解密钥匙" className="input mt-2" value={boundRecipientID} onChange={(e) => setBoundRecipientID(e.target.value)}>
                      {activeAgentRecipients.map((r) => (
                        <option key={r.id} value={r.id}>{r.label}</option>
                      ))}
                    </select>
                  )}
                </FieldGroup>

                <FieldGroup label="授权目录" hint="多个目录用逗号分隔">
                  <input
                    aria-label="本机白名单目录"
                    className="input mono"
                    value={allowedRoots}
                    onChange={(e) => setAllowedRoots(e.target.value)}
                    placeholder="$HOME/Desktop/AfterglowSafeZone"
                  />
                  <div className="mt-1.5 flex flex-wrap gap-1.5">
                    {ROOT_PRESETS.map((preset) => (
                      <button
                        key={preset.path}
                        type="button"
                        onClick={() => setAllowedRoots((cur) => (cur.includes(preset.path) ? cur : (cur ? `${cur},${preset.path}` : preset.path)))}
                        className="min-h-11 rounded-[var(--radius-control)] bg-canvas px-3 py-2 text-xs text-ink-secondary hover:bg-surface-subtle hover:text-ink sm:min-h-9"
                      >
                        + {preset.label}
                      </button>
                    ))}
                  </div>
                </FieldGroup>
              </>
            )}

            <FieldGroup label="授权范围">
              <div className="space-y-1">
                {ACTION_OPTIONS.filter((opt) => opt.roles.includes(role)).map((opt) => (
                  <label
                    key={opt.key}
                    className={cx(
                      "flex cursor-pointer items-start gap-2.5 rounded-[var(--radius-control)] px-3 py-2.5 text-[13px] leading-5 transition-colors",
                      allowedActions.includes(opt.key)
                        ? opt.danger
                          ? "bg-[#fff1ef]"
                          : "bg-canvas"
                        : "hover:bg-canvas",
                    )}
                  >
                    <input
                      type="checkbox"
                      className="mt-0.5 h-4 w-4 shrink-0 accent-[#14161f]"
                      checked={allowedActions.includes(opt.key)}
                      onChange={() => onToggleAction(opt.key)}
                    />
                    <div className="min-w-0">
                      <div className={cx("font-medium", opt.danger ? "text-[#9f2a26]" : "text-[#14161f]")}>{opt.label}</div>
                      <div className="mt-0.5 text-xs leading-5 text-ink-muted">{opt.desc}</div>
                    </div>
                  </label>
                ))}
              </div>
            </FieldGroup>
          </div>
        </Disclosure>

        {role === "EXECUTOR" && (allowedActions.includes("local_cleanup") || allowedActions.includes("agent_cli_task")) && (
          <Notice tone="amber">
            解锁后，正式交接会{[
              allowedActions.includes("local_cleanup") && "删除指定文件",
              allowedActions.includes("agent_cli_task") && "运行预设脚本",
            ].filter(Boolean).join("并")}。
          </Notice>
        )}
        {actionError && <Notice tone="red">{actionError}</Notice>}
      </form>
    </Modal>
  );
}
