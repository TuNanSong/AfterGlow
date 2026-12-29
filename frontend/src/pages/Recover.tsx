import { useEffect, useRef, useState } from "react";
import { useLocation } from "react-router-dom";
import { authDestination } from "../lib/authDestination";
import { validateLoginPassword, validateVaultPassword } from "./setupFlow";
import { ArrowLeft, ArrowRight, Check, Eye, EyeOff, KeyRound, RefreshCw, ShieldCheck } from "lucide-react";
import { useAuth } from "../components/AuthContext";
import { PublicLayout } from "../components/PublicLayout";
import { Button, Field, IconInput, Notice, SecretDisplay } from "../components/ui";
import { api, isOfflineError, isUncertainNetworkError } from "../lib/api";
import { createIdempotencyKey, cx, errorMessage, generatePassphrase, randomSecret } from "../lib/utils";
import {
  CryptoError,
  decodePaperKey,
  deriveArgon2idKey,
  deriveDualFactorRecoveryKEK,
  deriveRecoverySubkeys,
  encodeBase64URL,
  encodePaperKey,
  lenPrefix,
  randomBytes,
  unwrapKeyWithKEK,
  utf8,
  wrapKeyWithKEK,
} from "../crypto";
import type { KeyWrapEnvelope } from "../crypto";

interface RecoverySession {
  email: string;
  oldAuthKey: Uint8Array;
  oldKillSwitchCode: string;
  splitFactorEnabled: boolean;
  ownerKEK: Uint8Array;
}

interface RotationRequest {
  email: string;
  recovery_auth_key_b64url: string;
  kill_switch_code: string;
  new_login_password: string;
  new_vault_kdf_salt_b64url: string;
  new_vault_kdf_params: { memory_kib: number; time: number; threads: number };
  new_wrapped_vault_kek_master: KeyWrapEnvelope;
  new_recovery_auth_key_b64url: string;
  new_wrapped_vault_kek_recovery: KeyWrapEnvelope;
  new_kill_switch_code: string;
}

const RECOVER_STEPS = [
  { n: 1, label: "验证" },
  { n: 2, label: "新密码" },
  { n: 3, label: "保存" },
] as const;

type RecoveryField = "recover-paper-code" | "recover-kill-switch" | "recover-new-login" | "recover-new-vault";

export default function Recover() {
  const returnTo = authDestination(useLocation().state);
  const loginPath = returnTo === "/" ? "/login" : returnTo;
  const { bootstrap, refreshBootstrap } = useAuth();
  const requireKillSwitch = bootstrap?.recovery_require_kill_switch !== false;
  const [email, setEmail] = useState("");
  const [recoveryCode, setRecoveryCode] = useState("");
  const [killSwitchCode, setKillSwitchCode] = useState("");
  const [showKillCode, setShowKillCode] = useState(false);
  const [showNewLogin, setShowNewLogin] = useState(false);
  const [showNewVault, setShowNewVault] = useState(false);
  const [uncertainComplete, setUncertainComplete] = useState(false);
  const completeIdemRef = useRef<string>(createIdempotencyKey("rec"));
  const [session, setSession] = useState<RecoverySession | null>(null);
  const sessionRef = useRef<RecoverySession | null>(null);
  const [newLogin, setNewLogin] = useState("");
  const [newVault, setNewVault] = useState("");
  const [vaultGenerated, setVaultGenerated] = useState(true);
  const [newRecoveryCode, setNewRecoveryCode] = useState("");
  const [newKillSwitch, setNewKillSwitch] = useState("");
  const [request, setRequest] = useState<RotationRequest | null>(null);
  const [saved, setSaved] = useState(false);
  const [done, setDone] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const challengeButton = useRef<HTMLButtonElement>(null);
  const [issue, setIssue] = useState<{ field: RecoveryField; message: string } | null>(null);

  useEffect(() => {
    if (!issue) return;
    const input = document.getElementById(issue.field);
    input?.focus({ preventScroll: true });
    input?.scrollIntoView({ block: "center", behavior: "instant" });
  }, [issue]);

  useEffect(() => {
    if (!error || busy || session) return;
    challengeButton.current?.scrollIntoView({ block: "nearest", behavior: "instant" });
  }, [error, busy, session]);

  function fieldProps(field: RecoveryField) {
    const invalid = issue?.field === field;
    return {
      id: field,
      "aria-invalid": invalid,
      "aria-describedby": invalid ? "recover-issue" : undefined,
    };
  }

  function fieldHint(field: RecoveryField, hint?: string) {
    return issue?.field === field ? (
      <p id="recover-issue" role="alert" className="text-xs leading-5 text-[var(--color-danger)]">{issue.message}</p>
    ) : hint ? (
      <p className="text-xs leading-5 text-[var(--color-ink-muted)]">{hint}</p>
    ) : null;
  }

  function edited(field: RecoveryField) {
    if (issue?.field === field) setIssue(null);
    setError("");
  }

  function clearSession() {
    if (sessionRef.current) {
      sessionRef.current.ownerKEK.fill(0);
      sessionRef.current.oldAuthKey.fill(0);
      sessionRef.current = null;
    }
    setSession(null);
    setRequest(null);
    setSaved(false);
    setNewRecoveryCode("");
    setNewKillSwitch("");
    setNewLogin("");
    setNewVault("");
    setShowNewLogin(false);
    setShowNewVault(false);
    setUncertainComplete(false);
    setIssue(null);
    setError("");
  }

  useEffect(
    () => () => {
      if (sessionRef.current) {
        sessionRef.current.ownerKEK.fill(0);
        sessionRef.current.oldAuthKey.fill(0);
        sessionRef.current = null;
      }
    },
    [],
  );

  async function challenge(event: React.FormEvent) {
    event.preventDefault();
    if (busy) return;
    setError("");
    if (requireKillSwitch && killSwitchCode.trim().length < 16) {
      return setIssue({ field: "recover-kill-switch", message: "请填完整的撤回码（以 AGKS 开头）。" });
    }
    setIssue(null);
    setBusy(true);
    setSaved(false);
    let recoveryBytes: Uint8Array | null = null;
    let recoveryAuthKey: Uint8Array | null = null;
    let recoveryKEK: Uint8Array | null = null;
    let splitKEK: Uint8Array | null = null;
    try {
      recoveryBytes = decodePaperKey("AGRC1", recoveryCode);
      const subkeys = await deriveRecoverySubkeys(recoveryBytes);
      recoveryAuthKey = subkeys.recoveryAuthKey;
      recoveryKEK = subkeys.recoveryKEK;
      const result = await api<{ wrapped_vault_kek_recovery: KeyWrapEnvelope; recovery_require_kill_switch?: boolean }>(
        "/api/v1/auth/recover/challenge",
        {
          method: "POST",
          body: JSON.stringify({
            email: email.trim(),
            recovery_auth_key_b64url: encodeBase64URL(recoveryAuthKey),
            kill_switch_code: killSwitchCode.trim(),
          }),
        },
      );
      const splitEnabled = result.recovery_require_kill_switch !== false;
      const aad = lenPrefix(utf8("afterglow-vault-kek-v1"));
      let ownerKEK: Uint8Array;
      if (splitEnabled) {
        splitKEK = await deriveDualFactorRecoveryKEK(recoveryKEK, killSwitchCode.trim());
        try {
          ownerKEK = await unwrapKeyWithKEK(splitKEK, result.wrapped_vault_kek_recovery, aad);
        } catch {
          // Graceful backward compatibility for pre-v9 accounts whose recovery wrap predated HKDF split binding
          ownerKEK = await unwrapKeyWithKEK(recoveryKEK, result.wrapped_vault_kek_recovery, aad);
        }
      } else {
        ownerKEK = await unwrapKeyWithKEK(recoveryKEK, result.wrapped_vault_kek_recovery, aad);
      }
      const nextSession: RecoverySession = {
        email: email.trim(),
        oldAuthKey: recoveryAuthKey,
        oldKillSwitchCode: killSwitchCode.trim(),
        splitFactorEnabled: splitEnabled,
        ownerKEK,
      };
      recoveryAuthKey = null; // Ownership transferred to sessionRef
      sessionRef.current = nextSession;
      setSession(nextSession);
      setNewVault(generatePassphrase());
      setVaultGenerated(true);
      setShowKillCode(false);
      setRecoveryCode("");
      setKillSwitchCode("");
    } catch (reason) {
      if (reason instanceof CryptoError && (reason.code === "INVALID_PAPER_KEY" || reason.code === "INVALID_CHECKSUM")) {
        setIssue({ field: "recover-paper-code", message: "请核对恢复卡上的完整恢复码（AGRC1 开头）。" });
      } else {
        setError(isOfflineError(reason) ? "已离线，联网后再点验证。" : isUncertainNetworkError(reason)
          ? "未收到验证结果，联网后请再点验证。" : errorMessage(reason));
      }
    } finally {
      recoveryBytes?.fill(0);
      recoveryAuthKey?.fill(0);
      recoveryKEK?.fill(0);
      splitKEK?.fill(0);
      setBusy(false);
    }
  }

  async function prepareRotation(event: React.FormEvent) {
    event.preventDefault();
    if (!session || busy) return;
    const invalid = validateLoginPassword(newLogin)
      ?? validateVaultPassword({ loginPassword: newLogin, vaultPassword: newVault });
    if (invalid) {
      setError("");
      return setIssue({
        field: invalid.field === "loginPassword" ? "recover-new-login" : "recover-new-vault",
        message: invalid.message,
      });
    }
    setIssue(null);
    setShowNewLogin(false);
    setShowNewVault(false);
    setBusy(true);
    setError("");
    setSaved(false);
    const newRecoveryBytes = randomBytes(32);
    const rotatedKS = `AGKS-${randomSecret(32)}`;
    let newAuth: Uint8Array | null = null;
    let newRecoveryKEK: Uint8Array | null = null;
    let newSplitKEK: Uint8Array | null = null;
    let newMaster: Uint8Array | null = null;
    try {
      const paper = encodePaperKey("AGRC1", newRecoveryBytes);
      const subkeys = await deriveRecoverySubkeys(newRecoveryBytes);
      newAuth = subkeys.recoveryAuthKey;
      newRecoveryKEK = subkeys.recoveryKEK;
      const wrapKey = session.splitFactorEnabled
        ? (newSplitKEK = await deriveDualFactorRecoveryKEK(newRecoveryKEK, rotatedKS))
        : newRecoveryKEK;
      const salt = randomBytes(32);
      const params = { memory_kib: 65536, time: 3, threads: 1 };
      newMaster = await deriveArgon2idKey(newVault, salt, params);
      const aad = lenPrefix(utf8("afterglow-vault-kek-v1"));
      const [masterWrap, recoveryWrap] = await Promise.all([
        wrapKeyWithKEK(newMaster, session.ownerKEK, aad),
        wrapKeyWithKEK(wrapKey, session.ownerKEK, aad),
      ]);
      setRequest({
        email: session.email,
        recovery_auth_key_b64url: encodeBase64URL(session.oldAuthKey),
        kill_switch_code: session.oldKillSwitchCode,
        new_login_password: newLogin,
        new_vault_kdf_salt_b64url: encodeBase64URL(salt),
        new_vault_kdf_params: params,
        new_wrapped_vault_kek_master: masterWrap,
        new_recovery_auth_key_b64url: encodeBase64URL(newAuth),
        new_wrapped_vault_kek_recovery: recoveryWrap,
        new_kill_switch_code: rotatedKS,
      });
      setNewRecoveryCode(paper);
      setNewKillSwitch(rotatedKS);
    } catch (reason) {
      setError(errorMessage(reason));
    } finally {
      newRecoveryBytes.fill(0);
      newAuth?.fill(0);
      newRecoveryKEK?.fill(0);
      newSplitKEK?.fill(0);
      newMaster?.fill(0);
      setBusy(false);
    }
  }

  async function complete() {
    if (!request || !saved || busy || uncertainComplete) return;
    setBusy(true);
    setError("");
    setUncertainComplete(false);
    try {
      await api("/api/v1/auth/recover/complete", {
        method: "POST",
        timeoutMs: 60000,
        idempotencyKey: completeIdemRef.current,
        body: JSON.stringify(request),
      });
      // Recovery invalidates every earlier login and passkey, including this tab.
      window.dispatchEvent(new CustomEvent("afterglow:session-expired"));
      void refreshBootstrap().catch(() => undefined);
      clearSession();
      setDone(true);
    } catch (reason) {
      setError(errorMessage(reason));
      setUncertainComplete(isUncertainNetworkError(reason));
    } finally {
      setBusy(false);
    }
  }

  const activeStep = done ? 4 : !session ? 1 : !request ? 2 : 3;
  const previousStep = useRef(activeStep);
  useEffect(() => {
    if (activeStep === previousStep.current) return;
    previousStep.current = activeStep;
    window.scrollTo({ top: 0, behavior: "instant" });
    const heading = document.querySelector<HTMLElement>("main h1");
    if (heading) {
      heading.tabIndex = -1;
      heading.focus({ preventScroll: true });
    }
  }, [activeStep]);

  useEffect(() => {
    if (!request || (saved && !busy)) return;
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault();
      event.returnValue = "";
    };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [request, saved, busy]);

  return (
    <PublicLayout
      title="找回账号"
      description={activeStep === 1 ? (requireKillSwitch ? "请备好恢复卡和撤回卡。" : "请备好恢复卡。") : undefined}
    >
      {!done && (
        <nav aria-label="找回进度" className="mb-2 grid grid-cols-3 gap-2.5 sm:gap-3">
          {RECOVER_STEPS.map((item) => {
            const completed = activeStep > item.n;
            const current = activeStep === item.n;
            return (
              <div key={item.n} className="min-w-0 space-y-2" aria-current={current ? "step" : undefined}>
                <div
                  className="h-1.5 rounded-full transition-all duration-200"
                  style={{
                    background: completed || current ? "var(--color-ink, #14161f)" : "var(--color-border, rgba(20,22,31,0.12))",
                    opacity: completed ? 0.5 : 1,
                  }}
                />
                <div className="flex items-center gap-1.5 text-xs">
                  <span
                    className={cx(
                      "flex h-4.5 w-4.5 shrink-0 items-center justify-center rounded-full text-[11px] font-semibold",
                      current && "bg-[var(--color-ink,#14161f)] text-white",
                      completed && "bg-[#edf6f1] text-[#1e5f42]",
                      !current && !completed && "bg-[var(--color-surface-subtle,#f2ede4)] text-[var(--color-ink-muted,#646875)]",
                    )}
                  >
                    {completed ? <Check size={11} /> : item.n}
                  </span>
                  <span
                    className={cx(
                      "truncate",
                      current
                        ? "font-semibold text-[var(--color-ink,#14161f)]"
                        : completed
                          ? "font-medium text-[var(--color-ink-secondary,#4a4e5c)]"
                          : "text-[var(--color-ink-muted,#646875)]",
                    )}
                  >
                    {item.label}
                  </span>
                </div>
              </div>
            );
          })}
        </nav>
      )}

      {done ? (
        <div className="card space-y-5 p-7 text-center page-enter sm:p-8" role="status" aria-live="polite">
          <span className="mx-auto flex h-16 w-16 items-center justify-center rounded-full border border-[#bddfce] bg-[#edf6f1] text-[#1e5f42]">
            <Check size={30} />
          </span>
          <div>
            <h2 className="font-serif-cn text-[22px] font-semibold text-[var(--color-ink,#14161f)]">
              密码已重设
            </h2>
            <p className="mt-2 text-sm leading-6 text-[var(--color-ink-secondary,#4a4e5c)]">
              旧应急码和设备绑定已失效。如有 Mac 伴侣或执行人，请重新配置。
            </p>
          </div>
          <Button type="button" className="px-7" size="lg" onClick={() => window.location.replace(loginPath)}>
            使用新密码登录
            <ArrowRight size={15} />
          </Button>
        </div>
      ) : !session ? (
        <form onSubmit={challenge} className="card space-y-4 p-4 sm:space-y-5 sm:p-7">
          <Field label="账号邮箱" required>
            <input
              className="input"
              type="email"
              autoCapitalize="none"
              spellCheck={false}
              required
              value={email}
              readOnly={busy}
              onChange={(e) => { setEmail(e.target.value); setError(""); }}
              autoComplete="email"
              placeholder="you@example.com"
            />
          </Field>

          <div className="space-y-1.5">
            <Field label="账号恢复码" required>
              <textarea
                {...fieldProps("recover-paper-code")}
                className="input mono min-h-24"
                required
                value={recoveryCode}
                readOnly={busy}
                autoCapitalize="none"
                onChange={(e) => { setRecoveryCode(e.target.value); edited("recover-paper-code"); }}
                autoComplete="off"
                spellCheck={false}
                placeholder="AGRC1-…"
              />
            </Field>
            {fieldHint("recover-paper-code")}
          </div>

          {requireKillSwitch && (
            <div className="space-y-1.5">
              <label
                htmlFor="recover-kill-switch"
                className="block text-[13.5px] font-medium leading-5 text-[var(--color-ink,#14161f)]"
              >
                紧急撤回码<span className="ml-0.5 text-[#d92d20]">*</span>
              </label>
              <IconInput
                {...fieldProps("recover-kill-switch")}
                trailing={
                  <button
                    type="button"
                    onClick={() => setShowKillCode((prev) => !prev)}
                    className="-mr-2 inline-flex size-11 items-center justify-center rounded-lg text-[var(--color-ink-muted)] hover:bg-[var(--color-surface-subtle)]"
                    aria-label={showKillCode ? "隐藏紧急撤回码" : "显示紧急撤回码"}
                  >
                    {showKillCode ? <EyeOff size={15} /> : <Eye size={15} />}
                  </button>
                }
                inputClassName="mono"
                type={showKillCode ? "text" : "password"}
                required
                value={killSwitchCode}
                readOnly={busy}
                autoCapitalize="none"
                onChange={(e) => { setKillSwitchCode(e.target.value); edited("recover-kill-switch"); }}
                autoComplete="off"
                spellCheck={false}
                placeholder="AGKS-…"
              />
              {fieldHint("recover-kill-switch")}
            </div>
          )}

          {error && <Notice tone="red">{error}</Notice>}

          <Button ref={challengeButton} type="submit" className="w-full scroll-mb-5" size="lg" loading={busy}>
            <ShieldCheck size={16} />验证
            <ArrowRight size={15} />
          </Button>
        </form>
      ) : (
        <div className="page-enter">
          {!request ? (
            <form onSubmit={prepareRotation} noValidate className="card space-y-4 p-4 sm:space-y-5 sm:p-7">

              <div className="space-y-1.5">
                <label
                  htmlFor="recover-new-login"
                  className="block text-[13.5px] font-medium leading-5 text-[var(--color-ink,#14161f)]"
                >
                  新登录密码<span className="ml-0.5 text-[#d92d20]">*</span>
                </label>
                <IconInput
                  {...fieldProps("recover-new-login")}
                  trailing={
                    <button
                      type="button"
                      onClick={() => setShowNewLogin((prev) => !prev)}
                      className="-mr-2 inline-flex size-11 items-center justify-center rounded-lg text-[var(--color-ink-muted)] hover:bg-[var(--color-surface-subtle)]"
                      aria-label={showNewLogin ? "隐藏新登录密码" : "显示新登录密码"}
                    >
                      {showNewLogin ? <EyeOff size={15} /> : <Eye size={15} />}
                    </button>
                  }
                  type={showNewLogin ? "text" : "password"}
                  minLength={12}
                  required
                  value={newLogin}
                  readOnly={busy}
                  onChange={(e) => { setNewLogin(e.target.value); edited("recover-new-login"); }}
                  autoComplete="new-password"
                  placeholder="设置新的登录密码"
                />
                {fieldHint("recover-new-login", "至少 12 个字符")}
              </div>

              <div className="space-y-1.5">
                <label
                  htmlFor="recover-new-vault"
                  className="block text-[13.5px] font-medium leading-5 text-[var(--color-ink,#14161f)]"
                >
                  新信匣主密码<span className="ml-0.5 text-[#9f2a26]">*</span>
                  {vaultGenerated && <span className="ml-2 text-xs font-normal text-[var(--color-ink-muted)]">已生成</span>}
                </label>
                <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
                  <div className="min-w-0 flex-1">
                    <IconInput
                      {...fieldProps("recover-new-vault")}
                      inputClassName="mono"
                      trailing={
                        <button
                          type="button"
                          onClick={() => setShowNewVault((v) => !v)}
                          className="-mr-2 inline-flex size-11 items-center justify-center rounded-lg text-[var(--color-ink-muted)] hover:bg-[var(--color-surface-subtle)]"
                          aria-label={showNewVault ? "隐藏新信匣主密码" : "显示新信匣主密码"}
                        >
                          {showNewVault ? <EyeOff size={15} /> : <Eye size={15} />}
                        </button>
                      }
                      type={showNewVault ? "text" : "password"}
                      value={newVault}
                      readOnly={busy}
                      onFocus={(event) => { if (vaultGenerated) event.currentTarget.select(); }}
                      onChange={(e) => { setNewVault(e.target.value); setVaultGenerated(false); edited("recover-new-vault"); }}
                      required
                      autoComplete="new-password"
                    />
                  </div>
                  <Button
                    type="button"
                    variant="secondary"
                    size="md"
                    className="shrink-0"
                    disabled={busy}
                    onClick={() => { setNewVault(generatePassphrase()); setVaultGenerated(true); edited("recover-new-vault"); }}
                  >
                    <RefreshCw size={14} />换一串
                  </Button>
                </div>
                {fieldHint("recover-new-vault", "至少 20 个字符，与登录密码分开")}
              </div>

              {error && <Notice tone="red">{error}</Notice>}

              <div className="space-y-2.5 pt-1">
                <Button type="submit" className="w-full" size="lg" loading={busy}>
                  <KeyRound size={16} />生成新应急码
                </Button>
                <Button type="button" variant="ghost" size="md" className="w-full" disabled={busy} onClick={clearSession}>
                  <ArrowLeft size={14} />返回上一步
                </Button>
              </div>
            </form>
          ) : (
            <div className="card space-y-5 p-6 sm:p-7">
              <div>
                <h2 className="font-serif-cn text-lg font-semibold text-[var(--color-ink,#14161f)]">
                  分开保存新应急码
                </h2>
                <p className="mt-1.5 text-xs leading-5 text-[var(--color-ink-secondary,#4a4e5c)]">
                  重设将撤销旧应急码、登录会话、通行密钥、伴侣和执行人授权。
                </p>
              </div>

              <div className="space-y-3">
                <SecretDisplay label="新账号恢复码" value={newRecoveryCode} />
                <SecretDisplay label="新紧急撤回码" value={newKillSwitch} />
                <SecretDisplay label="新信匣主密码" value={newVault} />
                <SecretDisplay label="新登录密码" value={newLogin} />
              </div>

              <label className="flex cursor-pointer items-start gap-2.5 rounded-[10px] border border-[var(--color-border,rgba(20,22,31,0.11))] bg-[var(--color-surface-subtle,#f2ede4)] p-4 text-sm leading-6 text-[var(--color-ink,#14161f)]">
                <input
                  type="checkbox"
                  className="mt-1 h-4 w-4 shrink-0 accent-[var(--color-ink,#14161f)]"
                  checked={saved}
                  disabled={busy || uncertainComplete}
                  onChange={(e) => setSaved(e.target.checked)}
                />
                <span>我已保存两组密码，并分开存放两个应急码。</span>
              </label>

              {uncertainComplete ? (
                <Notice tone="amber" title="未收到重设结果">
                  <div className="space-y-2.5">
                    <p>请保留新旧应急码，联网后先用新密码登录核对。</p>
                    <a
                      href={loginPath}
                      className="inline-flex min-h-11 items-center rounded-[7px] border border-[rgba(20,22,31,0.2)] bg-[#fffefb] px-3 text-xs font-medium text-[#14161f] hover:bg-[#f2ede4]"
                    >
                      去登录 <ArrowRight size={14} />
                    </a>
                  </div>
                </Notice>
              ) : error ? (
                <Notice tone="red">{error}</Notice>
              ) : null}

              {!uncertainComplete && <div className="space-y-2.5">
                <Button
                  className="w-full"
                  size="lg"
                  disabled={!saved}
                  loading={busy}
                  onClick={complete}
                >
                  <Check size={16} />确认重设账号密码
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  size="md"
                  className="w-full"
                  disabled={busy}
                  onClick={() => {
                    setNewRecoveryCode("");
                    setNewKillSwitch("");
                    completeIdemRef.current = createIdempotencyKey("rec");
                    setRequest(null);
                    setSaved(false);
                    setError("");
                  }}
                >
                  <ArrowLeft size={14} />返回修改新密码
                </Button>
              </div>}
            </div>
          )}
        </div>
      )}
    </PublicLayout>
  );
}
