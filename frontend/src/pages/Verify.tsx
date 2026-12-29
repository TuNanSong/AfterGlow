import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { useLocation } from "react-router-dom";
import { CheckCircle2, Eye, EyeOff, KeyRound, RefreshCw } from "lucide-react";
import { PublicLayout } from "../components/PublicLayout";
import { Button, Card, ErrorState, IconInput, Notice } from "../components/ui";
import { PublicReviewNote, reviewNoteTooLong } from "./PublicReviewNote";
import { api, ApiError, isUncertainNetworkError } from "../lib/api";
import { createIdempotencyKey, cx, errorMessage, extractHashToken, formatDate, pulseLabels } from "../lib/utils";
import type { PulseStatus } from "../types";

type Decision = "CONFIRMED" | "VETOED";
type ActionScope = "VERIFY_STAGE" | "OBJECTION_VETO";

interface InspectResult {
  witness_name: string;
  action_scope: ActionScope;
  allowed_decisions?: Decision[];
  expires_utc: string;
}

interface SubmitResult {
  status: PulseStatus;
  state_epoch: number;
  decision: Decision;
}

const VERIFY_TOKEN_STORAGE_KEY = "afterglow:verify-token:v1";

function readVerifyToken(): string {
  const fromHash = extractHashToken();
  if (fromHash) return fromHash;
  if (typeof window === "undefined") return "";
  const fromSearch = new URLSearchParams(window.location.search).get("token")?.trim() ?? "";
  if (fromSearch) return fromSearch;
  try {
    return sessionStorage.getItem(VERIFY_TOKEN_STORAGE_KEY)?.trim() ?? "";
  } catch {
    return "";
  }
}

function persistVerifyToken(tok: string) {
  try {
    if (tok) sessionStorage.setItem(VERIFY_TOKEN_STORAGE_KEY, tok);
    else sessionStorage.removeItem(VERIFY_TOKEN_STORAGE_KEY);
  } catch {
    // ignore
  }
}

export default function Verify() {
  const location = useLocation();
  const [token, setToken] = useState(() => readVerifyToken());
  const [info, setInfo] = useState<InspectResult | null>(null);
  const [inspectBusy, setInspectBusy] = useState(false);
  const [inspectError, setInspectError] = useState("");
  const [passphrase, setPassphrase] = useState("");
  const [showPassphrase, setShowPassphrase] = useState(false);
  const [decision, setDecision] = useState<Decision | null>(null);
  const [note, setNote] = useState("");
  const [submitBusy, setSubmitBusy] = useState(false);
  const [submitError, setSubmitError] = useState("");
  const [submitUncertain, setSubmitUncertain] = useState(false);
  const [result, setResult] = useState<SubmitResult | null>(null);
  const submitIdemRef = useRef<string>(createIdempotencyKey("vf"));
  const autoInspectedRef = useRef("");
  const activeToken = useRef(token);

  useEffect(() => {
    const next = readVerifyToken();
    if (next) {
      persistVerifyToken(next);
      window.history.replaceState(window.history.state, "", window.location.pathname);
      if (next !== token) {
        activeToken.current = next;
        setInspectBusy(false);
        setSubmitBusy(false);
        setShowPassphrase(false);
        setToken(next);
        setInfo(null);
        setInspectError("");
        setSubmitError("");
        setSubmitUncertain(false);
        setPassphrase("");
        setNote("");
        setDecision(null);
        setResult(null);
        submitIdemRef.current = createIdempotencyKey("vf");
      }
    }
  }, [location.hash, location.search, token]);

  async function runInspect(preserveForm = false) {
    if (!token || inspectBusy || submitBusy) return;
    setInspectBusy(true);
    setInspectError("");
    setSubmitError("");
    if (!preserveForm) {
      setInfo(null);
      setPassphrase("");
      setNote("");
    }
    try {
      const response = await api<InspectResult>("/api/v1/verify/inspect", {
        method: "POST",
        body: JSON.stringify({ token }),
      });
      if (token !== activeToken.current) return;
      setInfo(response);
      const allowed = response.allowed_decisions ?? (
        response.action_scope === "OBJECTION_VETO" ? ["VETOED"] : ["CONFIRMED", "VETOED"]
      );
      setDecision((current) => {
        if (preserveForm && !submitUncertain && current && allowed.includes(current)) return current;
        return allowed.length === 1 && allowed[0] === "VETOED" ? "VETOED" : null;
      });
      setSubmitUncertain(false);
    } catch (reason) {
      if (token !== activeToken.current) return;
      if (reason instanceof ApiError && reason.code === "INVALID_TOKEN") {
        setInfo(null);
        setDecision(null);
        setPassphrase("");
        setNote("");
        persistVerifyToken("");
      }
      setInspectError(errorMessage(reason));
    } finally {
      if (token === activeToken.current) setInspectBusy(false);
    }
  }

  useEffect(() => {
    if (token && !info && !result && autoInspectedRef.current !== token) {
      autoInspectedRef.current = token;
      void runInspect(false);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [token, info, result]);

  async function runSubmitDecision() {
    if (!token || !info || submitBusy || inspectBusy || submitUncertain || inspectError) return;
    if (!decision) return setSubmitError("请先选择核实结果");
    const trimmedPassphrase = passphrase.trim();
    const trimmedNote = note.trim();
    if (!trimmedPassphrase) return setSubmitError("请输入发起人提前留给你的核实口令");
    if (decision === "VETOED" && !trimmedNote) return setSubmitError("请简单写一句近况说明");
    if (reviewNoteTooLong(note)) return;
    setSubmitBusy(true);
    setSubmitError("");
    setSubmitUncertain(false);
    try {
      const response = await api<Omit<SubmitResult, "decision">>("/api/v1/verify/submit", {
        method: "POST",
        timeoutMs: 20000,
        idempotencyKey: submitIdemRef.current,
        body: JSON.stringify({
          token,
          passphrase: trimmedPassphrase,
          decision,
          note: trimmedNote,
          idempotency_key: submitIdemRef.current,
        }),
      });
      if (token !== activeToken.current) return;
      setResult({ ...response, decision });
      setPassphrase("");
      setNote("");
      setInfo(null);
      persistVerifyToken("");
      submitIdemRef.current = createIdempotencyKey("vf");
      window.history.replaceState(window.history.state, "", window.location.pathname);
    } catch (reason) {
      if (token !== activeToken.current) return;
      setSubmitError(errorMessage(reason));
      setSubmitUncertain(isUncertainNetworkError(reason));
    } finally {
      if (token === activeToken.current) setSubmitBusy(false);
    }
  }

  async function submitDecision(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    await runSubmitDecision();
  }

  const allowedDecisions = info?.allowed_decisions ?? (
    info?.action_scope === "OBJECTION_VETO" ? ["VETOED"] : ["CONFIRMED", "VETOED"]
  );
  const blocked = inspectBusy || submitBusy || submitUncertain || Boolean(inspectError);
  const reviewOnly = allowedDecisions.length === 1 && allowedDecisions[0] === "CONFIRMED";
  const choices = [
    { value: "VETOED", label: "本人平安或有疑问，暂停交付", detail: "转入人工复核。" },
    { value: "CONFIRMED", label: "多方核实仍失联，同意继续",
      detail: reviewOnly ? "当前仍在人工复核，须由执行人解除。" : "可能触发交付，寄出后无法收回。" },
  ] as const;

  return (
    <PublicLayout title="亲友近况核实">
      {result ? (
        <Card className="space-y-3 p-6 text-center sm:p-7" role="status" aria-live="polite">
          <CheckCircle2 size={30} className="mx-auto text-[#1e5f42]" aria-hidden="true" />
          <h2 className="font-serif-cn text-xl font-semibold">
            {result.decision === "VETOED" ? "已提交暂停意见" : "已提交核实意见"}
          </h2>
          <p className="text-sm text-[var(--color-ink-secondary)]">当前状态为{pulseLabels[result.status]}。</p>
        </Card>
      ) : !token ? (
        <Card className="p-5 text-center text-sm leading-6 text-[var(--color-ink-secondary)] sm:p-7">
          请从邀请邮件中的完整链接进入。若已联系上本人，请提醒对方报平安。
        </Card>
      ) : !info ? (
        <Card className="space-y-4 p-5 sm:p-7">
          {inspectError ? (
            <>
              <ErrorState message={inspectError} />
              {submitUncertain && <Notice tone="amber">上次提交结果仍待核实，请联系发起人。</Notice>}
              <Button size="lg" className="w-full" onClick={() => void runInspect()} disabled={inspectBusy}>
                重新检查链接
              </Button>
            </>
          ) : <p role="status" className="text-center text-sm">正在读取邀请…</p>}
        </Card>
      ) : (
        <Card className="space-y-4 p-5 sm:p-7">
          <div className="flex items-center justify-between gap-2">
            <div className="min-w-0">
              <h2 className="font-serif-cn text-lg font-medium [overflow-wrap:anywhere]">你好，{info.witness_name}</h2>
              <p className="mt-1 text-xs leading-5 text-[var(--color-ink-secondary)]">截止 {formatDate(info.expires_utc)}</p>
            </div>
            <button
              type="button"
              onClick={() => void runInspect(true)}
              disabled={inspectBusy || submitBusy}
              className="inline-flex min-h-11 shrink-0 items-center gap-1 rounded-lg px-2 text-xs text-[var(--color-ink-secondary)] hover:bg-[var(--color-surface-subtle)]"
            >
              <RefreshCw size={13} className={inspectBusy ? "animate-spin" : ""} />刷新
            </button>
          </div>
          {inspectError && <ErrorState message={inspectError} />}
          <p className="text-balance text-sm leading-6 text-[var(--color-ink-secondary)]">
            请先联系本人和亲友。失联不代表身故。
          </p>
          <form onSubmit={submitDecision} className="space-y-4">
            <div className="space-y-1.5">
              <label htmlFor="verify-passphrase" className="block text-[13.5px] font-medium">核实口令</label>
              <IconInput
                id="verify-passphrase"
                leading={<KeyRound size={16} aria-hidden="true" />}
                trailing={
                  <button
                    type="button"
                    className="-mr-2 inline-flex size-10 items-center justify-center rounded-lg text-[var(--color-ink-secondary)]"
                    aria-label={showPassphrase ? "隐藏核实口令" : "显示核实口令"}
                    onClick={() => setShowPassphrase((current) => !current)}
                  >
                    {showPassphrase ? <EyeOff size={16} /> : <Eye size={16} />}
                  </button>
                }
                type={showPassphrase ? "text" : "password"}
                autoComplete="off"
                autoCapitalize="none"
                spellCheck={false}
                placeholder="填写双方预先约定的口令"
                required
                readOnly={blocked}
                value={passphrase}
                onChange={(e) => { setPassphrase(e.target.value); setSubmitError(""); }}
              />
            </div>
            <fieldset className="min-w-0 space-y-2" disabled={blocked}>
              <legend className="text-[13.5px] font-medium">核实意见</legend>
              {choices.map(({ value, label, detail }) => {
                if (!allowedDecisions.includes(value)) return null;
                const chosen = decision === value;
                return (
                  <label
                    key={value}
                    className={cx(
                      "flex cursor-pointer items-start gap-2.5 rounded-[8px] border p-3.5 text-[13px] leading-5 transition has-focus-visible:outline-2 has-focus-visible:outline-offset-2",
                      chosen && value === "VETOED" ? "border-[#bddfce] bg-[#edf6f1]" :
                        chosen ? "border-[#eed7be] bg-[#fbf2e8]" : "border-[var(--color-border)]",
                    )}
                  >
                    <input
                      type="radio"
                      name="decision"
                      value={value}
                      checked={chosen}
                      onChange={() => { setDecision(value); setSubmitError(""); }}
                      className="mt-0.5 size-4 shrink-0 accent-[var(--color-ink)]"
                    />
                    <span>
                      <span className="block font-medium">{label}</span>
                      <span className="mt-0.5 block text-xs leading-5 text-[var(--color-ink-secondary)]">{detail}</span>
                    </span>
                  </label>
                );
              })}
            </fieldset>
            <PublicReviewNote
              label={decision === "VETOED" ? "暂停原因" : "说明（选填）"}
              required={decision === "VETOED"}
              readOnly={blocked}
              value={note}
              onChange={(value) => { setNote(value); setSubmitError(""); }}
            />
            {submitUncertain ? (
              <div className="space-y-3">
                <Notice tone="amber">未收到回执。请先核对链接状态，再决定是否重新提交。</Notice>
                <Button
                  type="button"
                  size="lg"
                  className="w-full"
                  loading={inspectBusy}
                  onClick={() => void runInspect(true)}
                >
                  重新检查链接状态
                </Button>
              </div>
            ) : (
              <>
                {submitError && <ErrorState message={submitError} />}
                <Button
                  type="submit"
                  size="lg"
                  variant={decision === "VETOED" ? "success" : "primary"}
                  className="w-full"
                  loading={submitBusy}
                  disabled={blocked || !decision || !passphrase.trim() || reviewNoteTooLong(note) || (decision === "VETOED" && !note.trim())}
                >
                  {!decision ? "请先选择核实意见" : decision === "VETOED" ? "提交并暂停" : reviewOnly ? "提交核实意见" : "确认继续交付流程"}
                </Button>
              </>
            )}
          </form>
        </Card>
      )}
    </PublicLayout>
  );
}
