import { useRef, useState } from "react";
import type { FormEvent } from "react";
import { ChevronDown, Eye, EyeOff, KeyRound, RefreshCw, ShieldCheck, UserRoundCheck } from "lucide-react";
import { CheckinReceipt } from "../components/CheckinReceipt";
import { PublicLayout } from "../components/PublicLayout";
import { PublicReviewNote, reviewNoteTooLong } from "./PublicReviewNote";
import { Button, Card, ErrorState, Field, IconInput, Notice } from "../components/ui";
import { api, ApiError, isUncertainNetworkError } from "../lib/api";
import {
  createIdempotencyKey,
  cx,
  errorMessage,
  pulseLabels,
} from "../lib/utils";
import type { PulseReceipt, PulseState } from "../types";

type ExecutorAction = "escalate" | "resolve";

interface ExecutorResult {
  action: ExecutorAction;
  pulse: PulseState;
}

export default function KillSwitch() {
  const [killCode, setKillCode] = useState("");
  const [showKillCode, setShowKillCode] = useState(false);
  const killIdemRef = useRef<string>(createIdempotencyKey("ks"));
  const [killBusy, setKillBusy] = useState(false);
  const [killError, setKillError] = useState("");
  const [killUncertain, setKillUncertain] = useState(false);
  const [killResult, setKillResult] = useState<PulseReceipt | null>(null);

  const [executorOpen, setExecutorOpen] = useState(false);
  const [executorAction, setExecutorAction] = useState<ExecutorAction>("escalate");
  const [executorID, setExecutorID] = useState("");
  const [executorSecret, setExecutorSecret] = useState("");
  const [justification, setJustification] = useState("");
  const [executorBusy, setExecutorBusy] = useState(false);
  const [executorError, setExecutorError] = useState("");
  const [executorResult, setExecutorResult] = useState<ExecutorResult | null>(null);

  async function executeKillSwitch() {
    const code = killCode.trim();
    if (!code || killBusy) return;
    if (code.length < 16) {
      setKillError("紧急撤回码长度不足，请粘贴完整的 AGKS-... 撤回码");
      return;
    }
    setKillBusy(true);
    setKillError("");
    setKillUncertain(false);
    try {
      const response = await api<PulseReceipt>("/api/v1/pulse/kill-switch", {
        method: "POST",
        timeoutMs: 25000,
        idempotencyKey: killIdemRef.current,
        body: JSON.stringify({ kill_switch_code: code, idempotency_key: killIdemRef.current }),
      });
      setKillResult(response);
      setKillCode("");
      killIdemRef.current = createIdempotencyKey("ks");
    } catch (reason) {
      setKillError(reason instanceof ApiError && reason.code === "KILL_SWITCH_REJECTED"
        ? "当前无法撤回。请登录核对是否已交付或需人工复核。"
        : errorMessage(reason));
      setKillUncertain(isUncertainNetworkError(reason));
    } finally {
      setKillBusy(false);
    }
  }

  async function submitKillSwitch(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    await executeKillSwitch();
  }

  function chooseExecutorAction(action: ExecutorAction) {
    if (executorBusy || action === executorAction) return;
    setExecutorAction(action);
    setExecutorSecret("");
    setJustification("");
    setExecutorError("");
    setExecutorResult(null);
  }

  async function submitExecutorAction(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const id = executorID.trim();
    const secret = executorSecret.trim();
    const reason = justification.trim();
    if (!id || !secret || !reason || executorBusy) return;
    if (reviewNoteTooLong(justification)) return;
    const action = executorAction;
    setExecutorBusy(true);
    setExecutorError("");
    try {
      const endpoint =
        action === "escalate" ? "/api/v1/pulse/executor/escalate" : "/api/v1/pulse/executor/resolve-review";
      const response = await api<PulseState>(endpoint, {
        method: "POST",
        timeoutMs: 20000,
        body: JSON.stringify({ executor_id: id, executor_secret: secret, justification: reason }),
      });
      setExecutorResult({ action, pulse: response });
      setExecutorSecret("");
      setJustification("");
    } catch (reasonErr) {
      setExecutorError(isUncertainNetworkError(reasonErr)
        ? "未收到回执。请先核对守护状态，再决定是否重试。"
        : errorMessage(reasonErr));
    } finally {
      setExecutorBusy(false);
    }
  }

  const canSubmitKill = killCode.trim().length >= 16;

  return (
    <PublicLayout
      title="紧急撤回"
      description={killResult ? undefined : "仅能中止尚未交付的流程。已发出的邮件无法收回。"}
    >
      {killResult ? (
        <Card className="p-6 sm:p-7">
          <CheckinReceipt receipt={killResult} title="已撤回，重新计时" />
        </Card>
      ) : (
        <div className="space-y-4">
          <Card className="p-5 sm:p-7">
            <form onSubmit={submitKillSwitch} className="space-y-4">
              <div className="space-y-1.5">
                <label
                  htmlFor="kill-switch-code"
                  className="block text-[13.5px] font-medium leading-5 text-[var(--color-ink,#14161f)]"
                >
                  紧急撤回码<span className="ml-0.5 text-[#9f2a26]">*</span>
                </label>
                <IconInput
                  id="kill-switch-code"
                  leading={<KeyRound size={16} />}
                  trailing={
                    <button
                      type="button"
                      className="inline-flex h-9 w-9 items-center justify-center rounded-[6px] text-[var(--color-ink-muted,#646875)] transition hover:bg-[var(--color-surface-subtle,#f2ede4)] hover:text-[var(--color-ink,#14161f)]"
                      onClick={() => setShowKillCode((v) => !v)}
                      aria-label={showKillCode ? "隐藏紧急撤回码" : "显示紧急撤回码"}
                    >
                      {showKillCode ? <EyeOff size={15} /> : <Eye size={15} />}
                    </button>
                  }
                  inputClassName="mono"
                  type={showKillCode ? "text" : "password"}
                  value={killCode}
                  onChange={(event) => {
                    setKillCode(event.target.value);
                    setKillUncertain(false);
                    setKillError("");
                  }}
                  readOnly={killBusy}
                  required
                  minLength={16}
                  autoComplete="off"
                  spellCheck={false}
                  placeholder="AGKS-…"
                />
                <span className="block text-xs leading-5 text-[var(--color-ink-muted,#646875)]">
                  粘贴撤回卡上的完整代码，至少 16 个字符。
                </span>
              </div>
              {killUncertain ? (
                <Notice tone="amber">未收到回执。请联网后重新确认。</Notice>
              ) : killError && <ErrorState message={killError} />}
              <Button
                type="submit"
                size="lg"
                variant="success"
                className="w-full max-[360px]:px-2 max-[360px]:text-[14px]"
                loading={killBusy}
                disabled={!canSubmitKill || executorBusy}
              >
                {killUncertain ? <RefreshCw size={16} /> : <ShieldCheck className="max-[360px]:hidden" size={16} />}
                {killUncertain ? "重新确认撤回结果" : "立即中止流程并确认本人平安"}
              </Button>
            </form>
          </Card>

          <section className="card overflow-hidden">
            <button
              type="button"
              aria-expanded={executorOpen}
              disabled={executorBusy || killBusy}
              onClick={() => {
                if (executorOpen) setExecutorSecret("");
                setExecutorOpen((v) => !v);
              }}
              className="flex min-h-12 w-full items-center justify-between gap-3 px-5 py-3 text-left text-sm font-medium transition hover:bg-[var(--color-surface-subtle)]"
            >
              <span className="inline-flex items-center gap-2"><UserRoundCheck size={17} />紧急执行人复核</span>
              <ChevronDown size={16} className={cx("shrink-0 transition-transform", executorOpen && "rotate-180")} />
            </button>
            {executorOpen && (
              <div className="px-5 pb-5 pt-2 sm:px-6">
                <div className="mb-4 grid grid-cols-2 gap-1.5 rounded-[8px] bg-[var(--color-surface-subtle,#f2ede4)] p-1">
                  <button
                    type="button"
                    disabled={executorBusy}
                    aria-pressed={executorAction === "escalate"}
                    onClick={() => chooseExecutorAction("escalate")}
                    className={cx(
                      "min-h-11 rounded-[6px] px-2 py-1.5 text-xs font-medium transition-colors",
                      executorAction === "escalate"
                        ? "bg-[#fffefb] text-[var(--color-ink,#14161f)] shadow-xs"
                        : "text-[var(--color-ink-muted,#646875)] hover:text-[var(--color-ink,#14161f)]",
                    )}
                  >
                    升级为人工复核
                  </button>
                  <button
                    type="button"
                    disabled={executorBusy}
                    aria-pressed={executorAction === "resolve"}
                    onClick={() => chooseExecutorAction("resolve")}
                    className={cx(
                      "min-h-11 rounded-[6px] px-2 py-1.5 text-xs font-medium transition-colors",
                      executorAction === "resolve"
                        ? "bg-[#fffefb] text-[var(--color-ink,#14161f)] shadow-xs"
                        : "text-[var(--color-ink-muted,#646875)] hover:text-[var(--color-ink,#14161f)]",
                    )}
                  >
                    解除人工复核
                  </button>
                </div>

                {executorResult ? (
                  <div className="space-y-4">
                    <Notice
                      tone="green"
                      title={executorResult.action === "escalate" ? "已转为人工复核" : "已解除复核，进入异议窗口"}
                    >
                      当前状态：{pulseLabels[executorResult.pulse.status]}
                    </Notice>
                    <Button variant="secondary" size="sm" className="w-full" onClick={() => setExecutorResult(null)}>
                      返回
                    </Button>
                  </div>
                ) : (
                  <form onSubmit={submitExecutorAction} className="space-y-4">
                    {executorAction === "resolve" ? (
                      <Notice tone="amber">解除复核后进入异议期，期满可能交付。请先核实本人近况。</Notice>
                    ) : (
                      <p className="text-xs leading-5 text-[var(--color-ink-secondary)]">仅限指定执行人在异常暂停时提交。</p>
                    )}
                    <Field label="执行人标识" required>
                      <input
                        className="input mono"
                        value={executorID}
                        onChange={(event) => setExecutorID(event.target.value)}
                        required
                        autoComplete="off"
                        spellCheck={false}
                        placeholder="executor-family-trusted"
                      />
                    </Field>
                    <Field label="执行人密钥" required>
                      <input
                        className="input mono"
                        type="password"
                        value={executorSecret}
                        onChange={(event) => setExecutorSecret(event.target.value)}
                        required
                        minLength={16}
                        autoComplete="off"
                        spellCheck={false}
                        placeholder="输入执行人密钥"
                      />
                    </Field>
                    <PublicReviewNote
                      label="处理说明"
                      value={justification}
                      onChange={setJustification}
                      required
                      readOnly={executorBusy}
                      placeholder="简述你核实到的情况与本次操作的原因"
                    />
                    {executorError && <ErrorState message={executorError} />}
                    <Button
                      type="submit"
                      size="lg"
                      variant={executorAction === "escalate" ? "primary" : "danger"}
                      className="w-full"
                      loading={executorBusy}
                      disabled={killBusy || !executorID.trim() || !executorSecret.trim() || !justification.trim() || reviewNoteTooLong(justification)}
                    >
                      {executorAction === "escalate" ? "提交升级复核" : "解除复核并继续"}
                    </Button>
                  </form>
                )}
              </div>
            )}
          </section>
        </div>
      )}
    </PublicLayout>
  );
}
