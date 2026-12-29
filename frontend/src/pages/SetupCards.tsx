import { useEffect, useRef, useState } from "react";
import { ArrowLeft, Check, FileDown, ShieldCheck } from "lucide-react";
import { Button, Disclosure, Field, Modal, Notice, SecretDisplay } from "../components/ui";
import { deploymentChoices } from "../components/SetupChoices";
import { useToast } from "../components/Toast";
import { downloadPdfBlob, generateKillSwitchCardPDF, generateOwnerRecoveryPDF } from "../lib/pdf";
import { isOfflineError } from "../lib/api";
import { errorMessage } from "../lib/utils";
import { checkSetupOutcome, submitSetup } from "./setupFlow";
import type { PreparedSetup, SetupOutcome } from "./setupFlow";
import "./setupCards.css";

export function SetupCards({
  prepared, canBindPasskeyHere, onAbandon, onCreated,
}: {
  prepared: PreparedSetup;
  canBindPasskeyHere: boolean;
  onAbandon: () => void;
  onCreated: () => void;
}) {
  const { toast } = useToast();
  const { request, recoveryCode, fingerprint, vaultPassword } = prepared;
  const [savedPassword, setSavedPassword] = useState(false);
  const [savedCards, setSavedCards] = useState(false);
  const passwordCheck = useRef<HTMLInputElement>(null);
  const cardsCheck = useRef<HTMLInputElement>(null);
  const [busy, setBusy] = useState(false);
  const [exporting, setExporting] = useState<"recovery" | "kill" | null>(null);
  const [error, setError] = useState("");
  const [includeVault, setIncludeVault] = useState(false);
  const [includeLogin, setIncludeLogin] = useState(false);
  const [confirmAbandon, setConfirmAbandon] = useState(false);
  const [review, setReview] = useState(false);
  const [outcome, setOutcome] = useState<SetupOutcome | null>(null);
  const [token, setToken] = useState(request.bootstrap_token);
  const saved = savedPassword && savedCards;
  const checkOnly = outcome === "check-again";
  const mismatched = outcome === "different-owner";

  useEffect(() => {
    if (mismatched) return;
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = "";
    };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [mismatched]);

  async function download(kind: "recovery" | "kill") {
    if (exporting) return;
    setExporting(kind);
    const owner = { ownerName: request.display_name, ownerEmail: request.email };
    try {
      if (kind === "recovery") {
        // The executor receives a separate secret. Never attach it to the owner's recovery card.
        const blob = await generateOwnerRecoveryPDF({
          ...owner,
          loginPassword: includeLogin ? request.login_password : undefined,
          vaultPassword: includeVault ? vaultPassword : undefined,
          recoveryCode,
          splitFactorEnabled: true,
          ownerPub: request.owner_sign_pub_b64url,
          fingerprint,
        });
        downloadPdfBlob(blob, includeLogin || includeVault ? "AfterGlow-恢复卡-含密码.pdf" : "AfterGlow-恢复卡.pdf");
      } else {
        const blob = await generateKillSwitchCardPDF({
          ...owner,
          killSwitchCode: request.kill_switch_code,
          consoleOrigin: window.location.origin,
        });
        downloadPdfBlob(blob, "AfterGlow-撤回卡.pdf");
      }
      toast("已发起下载，请确认文件能打开。");
    } catch (reason) {
      toast(`生成 PDF 失败，请手动保存。${errorMessage(reason)}`, "error");
    } finally {
      setExporting(null);
    }
  }

  async function complete() {
    if (busy || !saved || !review || mismatched) return;
    setBusy(true);
    setError("");
    try {
      const submission = { ...request, bootstrap_token: token.trim() };
      const result = checkOnly
        ? await checkSetupOutcome(request.owner_sign_pub_b64url)
        : await submitSetup(submission);
      if (result === "created") {
        onCreated();
        return;
      }
      setOutcome(result);
      if (result === "invalid-token") setToken("");
    } catch (reason) {
      setError(isOfflineError(reason) ? (checkOnly ? "已离线，联网后再核对。" : "已离线，联网后再确认开通。") : errorMessage(reason));
    } finally {
      setBusy(false);
    }
  }

  function goBack() {
    if (busy || exporting || mismatched) return;
    setError("");
    if (review) setReview(false);
    else if (checkOnly) setReview(true);
    else setConfirmAbandon(!confirmAbandon);
  }

  function focusUnconfirmed() {
    const next = savedPassword ? cardsCheck.current : passwordCheck.current;
    next?.focus({ preventScroll: true });
    next?.scrollIntoView({ block: "center" });
  }

  const reviewFooter = (
    <div className="space-y-2.5">
      {error && <Notice tone="red">{error}</Notice>}
      {mismatched ? (
        <Button className="w-full" size="lg" onClick={() => window.location.replace("/login")}>
          重新打开登录页
        </Button>
      ) : (
        <div className="flex flex-col-reverse gap-2.5 sm:flex-row">
          <Button variant="secondary" size="lg" disabled={busy} onClick={goBack}>
            {checkOnly ? "查看应急卡" : "返回核对"}
          </Button>
          <Button
            size="lg"
            className="min-h-11 sm:flex-1"
            loading={busy}
            disabled={!saved || (!checkOnly && !token.trim())}
            onClick={() => void complete()}
          >
            {busy ? "正在确认开通状态…" : checkOnly ? "再次核对开通状态" : "确认开通"}
          </Button>
        </div>
      )}
    </div>
  );

  const saveFooter = confirmAbandon ? (
    <div className="space-y-2.5">
      <p role="alert" className="text-[13px] leading-5 text-[var(--color-warm-text)]">
        返回将使当前恢复卡作废，撤回码不变。
      </p>
      <div className="grid grid-cols-2 gap-2.5">
        <Button size="lg" variant="secondary" onClick={() => setConfirmAbandon(false)}>继续保存</Button>
        <Button size="lg" variant="danger" onClick={onAbandon}>确定返回</Button>
      </div>
    </div>
  ) : (
    <div className="space-y-2">
      {!saved && (
        <div className="flex flex-wrap items-center justify-between gap-x-2 text-xs leading-5 text-[var(--color-ink-secondary)]">
          <span role="status">{savedPassword ? "请确认两张应急卡已分开存放。" : "请先确认主密码已保存。"}</span>
          <button type="button" className="min-h-8 font-medium underline underline-offset-4" onClick={focusUnconfirmed}>
            去确认
          </button>
        </div>
      )}
      <div className="flex flex-col-reverse gap-2.5 sm:flex-row sm:items-center">
        {!checkOnly && (
          <Button variant="secondary" size="lg" disabled={!!exporting} onClick={goBack}>
            <ArrowLeft size={15} aria-hidden="true" />返回修改
          </Button>
        )}
        <Button size="lg" className="min-h-11 sm:flex-1" disabled={!saved || !!exporting} onClick={() => setReview(true)}>
          <Check size={16} aria-hidden="true" />{checkOnly ? "返回核对开通状态" : "核对信息"}
        </Button>
      </div>
    </div>
  );

  return (
    <Modal
      key={review ? "review" : "save"}
      open
      dismissible={!busy && !exporting && !mismatched}
      onClose={goBack}
      title={review ? "确认开通信息" : "分开保管两张应急卡"}
      description={review ? "开通后不会再显示这组密码和应急码。" : "找回账号时需同时使用两张卡。"}
      wide={!review}
      medium={review}
      footer={review ? reviewFooter : saveFooter}
    >
      {review ? (
        <div className="setup-card-sheet space-y-4">
          {outcome === "invalid-token" && (
            <div className="space-y-2.5">
              <Notice tone="amber">开通码无效。请核对自设的开通码或最新启动日志里的随机码，无需重做应急卡。</Notice>
              <Field label="新的开通码" required>
                <input
                  id="setup-corrected-bootstrap"
                  type="password"
                  className="input mono"
                  value={token}
                  onChange={(e) => setToken(e.target.value)}
                  autoComplete="one-time-code"
                  autoCapitalize="none"
                  spellCheck={false}
                  required
                  autoFocus
                  disabled={busy}
                />
              </Field>
            </div>
          )}
          {checkOnly && <Notice tone="amber">开通结果未知。请保留两张卡，联网后核对状态。</Notice>}
          {mismatched && <Notice tone="red">本站已用其他资料开通，这两张卡无效。请核对站点。</Notice>}
          {outcome === "not-created" && <Notice tone="amber">本站尚未开通，可以用原卡重试。</Notice>}

          <dl className="linen-panel grid gap-3 p-4 text-[13px] leading-5">
            {[
              ["登录邮箱", request.email],
              ["使用方式", deploymentChoices.find((option) => option.value === request.deployment_mode)?.title],
              ["核实方式", request.solo_mode ? "独居守护，无需亲友见证" : "亲友见证，待添加见证人"],
              ["登录方式", request.auth_priority === "PASSWORD_FIRST" ? "邮箱和密码" : canBindPasskeyHere ? "通行密钥，待绑定" : "先用邮箱，稍后绑定通行密钥"],
              ...(request.executor_id ? [["紧急执行人", request.executor_email]] : []),
            ].map(([label, value]) => (
              <div key={label} className="flex items-start justify-between gap-x-3">
                <dt className="shrink-0 text-[var(--color-ink-muted)]">{label}</dt>
                <dd className="min-w-0 text-right font-medium [overflow-wrap:anywhere]">{value}</dd>
              </div>
            ))}
          </dl>
        </div>
      ) : (
        <div className="setup-card-sheet space-y-5">
          <div className="space-y-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h3 className="text-sm font-semibold">1. 账号恢复卡</h3>
              <Button size="sm" variant="secondary" disabled={!!exporting} loading={exporting === "recovery"} onClick={() => void download("recovery")}>
                <FileDown size={14} aria-hidden="true" />下载恢复卡 PDF
              </Button>
            </div>
            <SecretDisplay label="账号恢复码" value={recoveryCode} />
            <SecretDisplay label="信匣主密码" value={vaultPassword} />
            <Disclosure summary={includeLogin || includeVault ? "恢复卡会印出勾选的密码" : "PDF 打印选项（默认不含密码）"}>
              <div className="space-y-1 text-xs leading-5">
                <label className="flex min-h-10 items-center gap-2">
                  <input type="checkbox" className="size-4 accent-[var(--color-ink)]" checked={includeVault} disabled={!!exporting} onChange={(e) => setIncludeVault(e.target.checked)} />
                  印出信匣主密码
                </label>
                <label className="flex min-h-10 items-center gap-2">
                  <input type="checkbox" className="size-4 accent-[var(--color-ink)]" checked={includeLogin} disabled={!!exporting} onChange={(e) => setIncludeLogin(e.target.checked)} />
                  印出登录密码
                </label>
                {(includeLogin || includeVault) && <p className="text-[var(--color-warm-text)]" role="status">PDF 将包含明文密码，请勿转发。</p>}
              </div>
            </Disclosure>
            <label className="flex min-h-11 cursor-pointer items-center gap-2.5 rounded-[8px] bg-[var(--paper-inset)] px-3.5 py-2.5 text-[13px] leading-5">
              <input ref={passwordCheck} type="checkbox" className="size-4 shrink-0 accent-[var(--color-ink)]" checked={savedPassword} onChange={(e) => setSavedPassword(e.target.checked)} />
              我已保存信匣主密码。
            </label>
          </div>

          <div className="space-y-3 pt-2">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <h3 className="text-sm font-semibold">2. 紧急撤回卡</h3>
              <Button size="sm" variant="secondary" disabled={!!exporting} loading={exporting === "kill"} onClick={() => void download("kill")}>
                <ShieldCheck size={14} aria-hidden="true" />下载撤回卡 PDF
              </Button>
            </div>
            <p className="text-xs leading-5 text-[var(--color-ink-secondary)]">交付前可凭此码撤回。请勿把两张卡留在同一文件夹。</p>
            <SecretDisplay label="紧急撤回码" value={request.kill_switch_code} />
          </div>

          {request.executor_secret && (
            <div className="space-y-3 pt-2">
              <h3 className="text-sm font-semibold">3. 紧急执行人密钥</h3>
              <p className="text-xs leading-5 text-[var(--color-ink-secondary)] [overflow-wrap:anywhere]">请单独交给 {request.executor_id}，应急卡不含此密钥。</p>
              <SecretDisplay label="执行人密钥" value={request.executor_secret} />
            </div>
          )}
          <label className="flex min-h-11 cursor-pointer items-center gap-2.5 rounded-[8px] bg-[var(--paper-inset)] px-3.5 py-2.5 text-[13px] leading-5">
            <input ref={cardsCheck} type="checkbox" className="size-4 shrink-0 accent-[var(--color-ink)]" checked={savedCards} onChange={(e) => setSavedCards(e.target.checked)} />
            我已把两张应急卡分开存好{request.executor_secret ? "，并单独保存了执行人密钥" : ""}。
          </label>
        </div>
      )}
    </Modal>
  );
}
