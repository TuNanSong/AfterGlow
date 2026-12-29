import { PracticeLink } from "../components/PracticeLink";
import { useEffect, useRef, useState } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { authDestination } from "../lib/authDestination";
import {
  ArrowLeft, ArrowRight, Check, Eye, EyeOff, LockKeyhole, RefreshCw,
} from "lucide-react";
import { cx, errorMessage, generatePassphrase, randomSecret } from "../lib/utils";
import { getPasskeyContextIssue, isWebAuthnSupported } from "../lib/webauthn";
import {
  computePublicKeyFingerprint,
  deriveArgon2idKey,
  deriveDualFactorRecoveryKEK,
  deriveRecoverySubkeys,
  encodeBase64URL,
  encodePaperKey,
  generateOwnerSignKeyPair,
  lenPrefix,
  randomBytes,
  utf8,
  wrapKeyWithKEK,
} from "../crypto";
import type { AuthPriority, DeploymentMode } from "../types";
import { useAuth } from "../components/AuthContext";
import { BrandLockup } from "../components/Brand";
import { Button, Disclosure, Field, IconInput, Notice, SecretDisplay } from "../components/ui";
import { SetupChoices, deploymentChoices, loginChoices, witnessChoices } from "../components/SetupChoices";
import { useToast } from "../components/Toast";
import { validateIdentity, validateProtection } from "./setupFlow";
import type { PreparedSetup, SetupIssue } from "./setupFlow";
import { SetupCards } from "./SetupCards";

const SETUP_STEPS = ["账号", "信匣", "应急卡"];

function PasswordToggle({ label, visible, onClick }: { label: string; visible: boolean; onClick: () => void }) {
  return (
    <button
      type="button"
      className="-mr-2 flex size-10 items-center justify-center rounded-[6px] text-[var(--color-ink-muted)] hover:bg-[var(--color-surface-subtle)]"
      aria-label={`${visible ? "隐藏" : "显示"}${label}`}
      onClick={onClick}
    >
      {visible ? <EyeOff size={16} /> : <Eye size={16} />}
    </button>
  );
}

export default function Setup() {
  const navigate = useNavigate();
  const returnTo = authDestination(useLocation().state);
  const { toast } = useToast();
  const { bootstrap, refreshProfile, refreshBootstrap, unlock } = useAuth();
  const [step, setStep] = useState<1 | 2>(1);
  const [form, setForm] = useState(() => ({
    bootstrap: "",
    name: "",
    email: "",
    loginPassword: "",
    vaultPassword: generatePassphrase(),
    killSwitch: `AGKS-${randomSecret(32)}`,
    executorEnabled: false,
    executorID: "executor-family-trusted",
    executorEmail: "",
    executorSecret: `AGEX-${randomSecret(32)}`,
    soloMode: false,
    soloConfirmed: false,
    deploymentMode: "DUAL_CORE" as DeploymentMode,
    authPriority: "PASSKEY_FIRST" as AuthPriority,
  }));
  const [showBootstrap, setShowBootstrap] = useState(false);
  const [showLoginPwd, setShowLoginPwd] = useState(false);
  const [showVaultPwd, setShowVaultPwd] = useState(false);
  const [editVaultPwd, setEditVaultPwd] = useState(false);
  const [isGenerated, setIsGenerated] = useState(true);
  const [generation, setGeneration] = useState(0);
  const [prepared, setPrepared] = useState<PreparedSetup | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [issue, setIssue] = useState<SetupIssue | null>(null);
  const [finish, setFinish] = useState<"opening" | "login" | null>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const previousStep = useRef(step);
  const canBindPasskeyHere = isWebAuthnSupported() && !getPasskeyContextIssue();
  const activeStep = prepared ? 3 : step;

  useEffect(() => {
    if (previousStep.current === step) return;
    previousStep.current = step;
    window.scrollTo({ top: 0, behavior: "instant" });
    heading.current?.focus({ preventScroll: true });
  }, [step]);

  useEffect(() => {
    if (!issue) return;
    const control = document.querySelector<HTMLInputElement>(`[data-setup-field="${issue.field}"]`);
    const section = control?.closest("details");
    if (section) section.open = true;
    control?.focus();
  }, [issue]);

  function update<K extends keyof typeof form>(key: K, value: (typeof form)[K]) {
    setForm((current) => ({ ...current, [key]: value }));
    if (issue?.field === key) setIssue(null);
    if (error) setError("");
  }

  function fieldProps(field: SetupIssue["field"]) {
    const invalid = issue?.field === field;
    return {
      "data-setup-field": field,
      "aria-invalid": invalid,
      "aria-describedby": invalid ? "setup-issue" : undefined,
    };
  }

  function inlineIssue(field: SetupIssue["field"]) {
    return issue?.field === field ? (
      <p id="setup-issue" role="alert" className="mt-1.5 text-xs leading-5 text-[var(--color-danger)]">{issue.message}</p>
    ) : null;
  }

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    if (busy || prepared || finish) return;
    setError("");
    const identityIssue = validateIdentity(form);
    if (identityIssue) {
      setStep(1);
      setIssue(identityIssue);
      return;
    }
    if (step === 1) {
      setIssue(null);
      setShowLoginPwd(false);
      setShowBootstrap(false);
      setStep(2);
      return;
    }
    const protectionIssue = validateProtection(form);
    if (protectionIssue) {
      if (protectionIssue.field === "vaultPassword") setEditVaultPwd(true);
      setIssue(protectionIssue);
      return;
    }
    setIssue(null);
    setBusy(true);
    const vaultKEK = randomBytes(32);
    const salt = randomBytes(32);
    const recoveryBytes = randomBytes(32);
    let masterKEK: Uint8Array | null = null;
    let recoveryAuthKey: Uint8Array | null = null;
    let recoveryKEK: Uint8Array | null = null;
    let splitRecoveryKEK: Uint8Array | null = null;
    let ownerSeed: Uint8Array | null = null;
    try {
      const kdf = { memory_kib: 65536, time: 3, threads: 1 };
      masterKEK = await deriveArgon2idKey(form.vaultPassword, salt, kdf);
      const recoveryCode = encodePaperKey("AGRC1", recoveryBytes);
      const subkeys = await deriveRecoverySubkeys(recoveryBytes);
      recoveryAuthKey = subkeys.recoveryAuthKey;
      recoveryKEK = subkeys.recoveryKEK;
      splitRecoveryKEK = await deriveDualFactorRecoveryKEK(recoveryKEK, form.killSwitch);
      const owner = await generateOwnerSignKeyPair();
      ownerSeed = owner.seed;
      const vaultAAD = lenPrefix(utf8("afterglow-vault-kek-v1"));
      const [wrappedMaster, wrappedRecovery, wrappedSign, fingerprint] = await Promise.all([
        wrapKeyWithKEK(masterKEK, vaultKEK, vaultAAD),
        wrapKeyWithKEK(splitRecoveryKEK, vaultKEK, vaultAAD),
        wrapKeyWithKEK(vaultKEK, owner.seed, lenPrefix(utf8("afterglow-sign-priv-v1"))),
        computePublicKeyFingerprint(owner.publicKey),
      ]);
      const ownerPub = encodeBase64URL(owner.publicKey);
      setPrepared({
        recoveryCode,
        fingerprint,
        vaultPassword: form.vaultPassword,
        request: {
          bootstrap_token: form.bootstrap.trim(),
          display_name: form.name.trim(),
          email: form.email.trim(),
          login_password: form.loginPassword,
          vault_kdf_salt_b64url: encodeBase64URL(salt),
          vault_kdf_params: kdf,
          wrapped_vault_kek_master: wrappedMaster,
          wrapped_vault_kek_recovery: wrappedRecovery,
          recovery_auth_key_b64url: encodeBase64URL(recoveryAuthKey),
          owner_sign_pub_b64url: ownerPub,
          wrapped_sign_priv_owner: wrappedSign,
          kill_switch_code: form.killSwitch,
          executor_id: form.executorEnabled ? form.executorID.trim() : "",
          executor_email: form.executorEnabled ? form.executorEmail.trim() : "",
          executor_secret: form.executorEnabled ? form.executorSecret : "",
          solo_mode: form.soloMode,
          deployment_mode: form.deploymentMode,
          auth_priority: form.authPriority,
          recovery_require_kill_switch: true,
        },
      });
    } catch (reason) {
      setError(errorMessage(reason));
    } finally {
      vaultKEK.fill(0);
      recoveryBytes.fill(0);
      masterKEK?.fill(0);
      recoveryAuthKey?.fill(0);
      recoveryKEK?.fill(0);
      splitRecoveryKEK?.fill(0);
      ownerSeed?.fill(0);
      setBusy(false);
    }
  }

  async function openAccount() {
    if (!prepared) return;
    const { vaultPassword, request } = prepared;
    let manualUnlock = false;
    const register = returnTo === "/" && request.auth_priority === "PASSKEY_FIRST" && canBindPasskeyHere;
    setPrepared(null);
    setFinish("opening");
    setForm((current) => ({
      ...current, bootstrap: "", loginPassword: "", vaultPassword: "", killSwitch: "", executorSecret: "",
    }));
    try {
      // Finish loading the new session before the router sees an initialized instance.
      await refreshProfile();
      try {
        await unlock(vaultPassword);
      } catch {
        // The account exists even if this device has to unlock manually.
        manualUnlock = true;
      }
      await refreshBootstrap();
    } catch {
      // A lost response may leave the browser without a login cookie. Never restart setup.
      setFinish("login");
      return;
    }
    navigate(register ? "/settings#passkey" : returnTo, { replace: true });
    // The dashboard itself confirms the start time. Don't obscure its primary
    // action on short screens or replace an unlock warning with a success toast.
    if (manualUnlock) toast("账号已开通，请用信匣主密码解锁。", "error");
    else if (register) toast("已开通，可绑定通行密钥。");
    else if (returnTo !== "/") toast("账号已开通。");
  }

  if (!bootstrap || !window.crypto?.subtle || finish) {
    const opening = finish === "opening";
    const signingIn = finish === "login";
    return (
      <main className="app-background flex items-center justify-center px-4 py-8">
        <div className="card w-full max-w-md space-y-4 p-6">
          <BrandLockup />
          <h1 className="font-serif-cn text-xl font-semibold">
            {finish ? "账号已开通" : !bootstrap ? "暂时无法确认开通状态" : "当前环境无法加密信件"}
          </h1>
          <p role="status" className="text-sm leading-6 text-[var(--color-ink-secondary)]">
            {opening ? "正在打开你的账号…" : signingIn ? "请保留两张应急卡，用刚才的邮箱和密码登录。"
              : !bootstrap ? "请检查网络和服务是否正常，再重新连接。"
              : "请在新版浏览器中通过 HTTPS 域名打开本站。在本机使用时，也可以通过 localhost 打开。"}
          </p>
          {!opening && (
            <Button className="w-full" size="lg" onClick={() => signingIn ? window.location.replace(returnTo === "/" ? "/login" : returnTo) : window.location.reload()}>
              {signingIn ? "去登录" : "重新连接"}
            </Button>
          )}
        </div>
      </main>
    );
  }

  return (
    <main className="app-background px-4 pt-[max(1.5rem,env(safe-area-inset-top))] pb-[max(2.5rem,env(safe-area-inset-bottom))] sm:px-6 lg:pt-10">
      <div className="page-enter no-print mx-auto max-w-[540px]" inert={!!prepared}>
        <header className="mb-3 flex min-h-11 items-center justify-between gap-3 sm:mb-5">
          <BrandLockup size="md" />
          {step === 1 && (
            <PracticeLink className="inline-flex min-h-11 items-center text-xs font-medium text-[var(--color-ink-secondary)] underline-offset-4 hover:underline">
              拆开样信
            </PracticeLink>
          )}
        </header>

        <ol aria-label="开通进度" className="mb-3 grid grid-cols-3 gap-2.5 sm:mb-5 sm:gap-3">
          {SETUP_STEPS.map((label, index) => {
            const current = activeStep === index + 1;
            const done = activeStep > index + 1;
            return (
              <li key={label} aria-current={current ? "step" : undefined} className="space-y-2">
                <span
                  aria-hidden="true"
                  className={cx("block h-1 rounded-full", current ? "bg-[var(--color-ink)]" : done ? "bg-[var(--color-success)]" : "bg-[var(--rule)]")}
                />
                <span className={cx(
                  "flex items-center gap-1.5 text-xs",
                  current ? "font-semibold" : "text-[var(--color-ink-secondary)]",
                )}>
                  <span
                    className={cx(
                      "flex size-4.5 shrink-0 items-center justify-center rounded-full text-[11px] font-semibold",
                      current && "bg-[var(--color-ink)] text-white",
                      done && "bg-[#edf6f1] text-[var(--color-success)]",
                      !current && !done && "bg-[var(--paper-inset)]",
                    )}
                  >
                    {done ? <Check size={11} aria-label="已完成" /> : index + 1}
                  </span>
                  {label}
                </span>
              </li>
            );
          })}
        </ol>

        <form onSubmit={submit} noValidate aria-busy={busy} className="card p-5 sm:p-8">
          <fieldset className="min-w-0 space-y-4 sm:space-y-5" disabled={busy}>
            <div>
              <h1 ref={heading} tabIndex={-1} className="font-serif-cn text-[clamp(20px,6vw,23px)] font-semibold tracking-[-0.02em] text-balance outline-none sm:text-[25px]">
                {step === 1 ? "创建账号" : "设置信匣"}
              </h1>
            </div>

            {step === 1 ? (
              <>
                <SetupChoices
                  legend="使用方式"
                  options={deploymentChoices}
                  selected={form.deploymentMode}
                  onChange={(value) => update("deploymentMode", value)}
                />

                <div>
                  <Field label="一次性开通码" hint="自设的开通码，或启动日志里的随机码。" required>
                    <IconInput
                      {...fieldProps("bootstrap")}
                      id="setup-bootstrap"
                      className="mono"
                      type={showBootstrap ? "text" : "password"}
                      autoComplete="one-time-code"
                      autoCapitalize="none"
                      autoCorrect="off"
                      spellCheck={false}
                      value={form.bootstrap}
                      onChange={(e) => update("bootstrap", e.target.value)}
                      trailing={<PasswordToggle visible={showBootstrap} label="开通码" onClick={() => setShowBootstrap(!showBootstrap)} />}
                      required
                      placeholder="粘贴一次性开通码"
                    />
                  </Field>
                  {inlineIssue("bootstrap")}
                </div>

                <div className="grid gap-4 sm:grid-cols-2">
                  <div>
                    <Field label="称呼" required>
                      <input
                        {...fieldProps("name")}
                        id="setup-name"
                        className="input"
                        autoComplete="nickname"
                        value={form.name}
                        onChange={(e) => update("name", e.target.value)}
                        required
                        placeholder="昵称"
                      />
                    </Field>
                    {inlineIssue("name")}
                  </div>
                  <div>
                    <Field label="常用邮箱" required>
                      <input
                        {...fieldProps("email")}
                        id="setup-email"
                        className="input"
                        type="email"
                        value={form.email}
                        onChange={(e) => update("email", e.target.value)}
                        required
                        autoComplete="username"
                        autoCapitalize="none"
                        autoCorrect="off"
                        spellCheck={false}
                        inputMode="email"
                        placeholder="you@example.com"
                      />
                    </Field>
                    {inlineIssue("email")}
                  </div>
                </div>

                <div>
                  <Field label="登录密码" required>
                    <IconInput
                      {...fieldProps("loginPassword")}
                      id="setup-login-password"
                      trailing={<PasswordToggle visible={showLoginPwd} label="登录密码" onClick={() => setShowLoginPwd(!showLoginPwd)} />}
                      type={showLoginPwd ? "text" : "password"}
                      minLength={12}
                      value={form.loginPassword}
                      onChange={(e) => update("loginPassword", e.target.value)}
                      required
                      autoComplete="new-password"
                      autoCapitalize="none"
                      autoCorrect="off"
                      spellCheck={false}
                      placeholder="至少 12 个字符"
                    />
                  </Field>
                  {inlineIssue("loginPassword")}
                </div>

                <Button type="submit" size="lg" className="w-full">
                  下一步：锁好信匣 <ArrowRight size={16} aria-hidden="true" />
                </Button>
              </>
            ) : (
              <>
                <div className="space-y-2.5">
                  <div className="flex flex-wrap items-center justify-between gap-x-2">
                    <span className="flex items-center gap-1.5 text-[13.5px] font-medium">
                      <LockKeyhole size={15} aria-hidden="true" />
                      <span>
                        信匣主密码
                        {isGenerated && <span className="block text-xs font-normal text-[var(--color-ink-muted)] min-[420px]:ml-1.5 min-[420px]:inline">已生成</span>}
                      </span>
                    </span>
                    <div className="ml-auto flex items-center gap-1 max-[420px]:[&>button]:gap-1.5 max-[420px]:[&>button]:px-1.5">
                      <Button
                        size="sm"
                        variant="ghost"
                        onClick={() => {
                          update("vaultPassword", generatePassphrase());
                          setGeneration((n) => n + 1);
                          setIsGenerated(true);
                          setEditVaultPwd(false);
                          setShowVaultPwd(false);
                        }}
                      >
                        <RefreshCw size={13} aria-hidden="true" />换一串
                      </Button>
                      <Button
                        size="sm"
                        variant="ghost"
                        onClick={() => {
                          if (editVaultPwd) {
                            const problem = validateProtection(form);
                            if (problem?.field === "vaultPassword") {
                              setIssue(problem);
                              return;
                            }
                          }
                          setEditVaultPwd(!editVaultPwd);
                          setShowVaultPwd(false);
                        }}
                      >
                        {editVaultPwd ? "完成" : "自己改"}
                      </Button>
                    </div>
                  </div>
                  {editVaultPwd ? (
                    <Field label="自定义信匣主密码" hint="至少 20 个字符，请与登录密码分开。" required>
                      <IconInput
                        {...fieldProps("vaultPassword")}
                        id="setup-custom-vault-password"
                        className="mono"
                        autoFocus
                        trailing={<PasswordToggle visible={showVaultPwd} label="信匣主密码" onClick={() => setShowVaultPwd(!showVaultPwd)} />}
                        type={showVaultPwd ? "text" : "password"}
                        value={form.vaultPassword}
                        onFocus={(event) => { if (isGenerated) event.currentTarget.select(); }}
                        onChange={(e) => {
                          update("vaultPassword", e.target.value);
                          setIsGenerated(false);
                        }}
                        required
                        autoComplete="new-password"
                        autoCapitalize="none"
                        autoCorrect="off"
                        spellCheck={false}
                      />
                    </Field>
                  ) : (
                    <SecretDisplay key={generation} value={form.vaultPassword} />
                  )}
                  {inlineIssue("vaultPassword")}
                </div>

                <SetupChoices
                  legend="登录方式"
                  options={loginChoices}
                  selected={form.authPriority}
                  onChange={(value) => update("authPriority", value)}
                  detail={form.authPriority === "PASSKEY_FIRST" && !canBindPasskeyHere
                    ? "当前无法绑定通行密钥，需先用邮箱登录。"
                    : undefined}
                />

                <div>
                  <SetupChoices
                    legend="失联时的核实方式"
                    options={witnessChoices}
                    selected={form.soloMode ? "solo" : "witness"}
                    onChange={(value) => {
                      update("soloMode", value === "solo");
                      update("soloConfirmed", false);
                    }}
                  />
                  {form.soloMode ? (
                    <label className="mt-2 flex cursor-pointer items-start gap-2.5 rounded-[8px] border border-[var(--color-warm-border)] bg-[var(--color-warm-soft)] px-3.5 py-3 text-[13px] leading-5 text-[var(--color-warm-text)]">
                      <input
                        {...fieldProps("soloConfirmed")}
                        id="setup-solo-risk"
                        type="checkbox"
                        className="mt-0.5 size-4 shrink-0 accent-[var(--color-ink)]"
                        checked={form.soloConfirmed}
                        onChange={(e) => update("soloConfirmed", e.target.checked)}
                        required
                      />
                      我了解无人核实可能导致误交付，仍选择独居守护。
                    </label>
                  ) : form.deploymentMode === "MAC_STANDALONE" && (
                    <p className="mt-1 text-xs leading-5 text-[var(--color-warm-text)]">
                      若只允许本机访问，异地亲友无法核实。
                    </p>
                  )}
                  {inlineIssue("soloConfirmed")}
                </div>

                <Disclosure
                  className="ag-guide"
                  summary={form.executorEnabled ? "已启用紧急执行人" : "紧急执行人（可选）"}
                >
                  <div className="space-y-3 pt-2">
                    <p className="text-xs leading-5 text-[var(--color-ink-secondary)]">
                      请先征得本人同意，单独交接复核密钥。
                    </p>
                    <label className="flex min-h-10 cursor-pointer items-center gap-2 text-[13px] font-medium">
                      <input
                        type="checkbox"
                        className="size-4 accent-[var(--color-ink)]"
                        checked={form.executorEnabled}
                        onChange={(e) => {
                          update("executorEnabled", e.target.checked);
                          if (issue?.field === "executorID" || issue?.field === "executorEmail") setIssue(null);
                        }}
                      />
                      启用紧急执行人
                    </label>
                    {form.executorEnabled && (
                      <div className="grid gap-3 sm:grid-cols-2">
                        <div>
                          <Field label="执行人编号" hint="执行人核验时使用的标识" required>
                            <input
                              {...fieldProps("executorID")}
                              className="input"
                              value={form.executorID}
                              onChange={(e) => update("executorID", e.target.value)}
                              required
                            />
                          </Field>
                          {inlineIssue("executorID")}
                        </div>
                        <div>
                          <Field label="执行人邮箱" required>
                            <input
                              {...fieldProps("executorEmail")}
                              className="input"
                              type="email"
                              autoComplete="off"
                              autoCapitalize="none"
                              spellCheck={false}
                              value={form.executorEmail}
                              onChange={(e) => update("executorEmail", e.target.value)}
                              required
                            />
                          </Field>
                          {inlineIssue("executorEmail")}
                        </div>
                      </div>
                    )}
                  </div>
                </Disclosure>

                {error && <Notice tone="red">{error}</Notice>}
                <div className="flex flex-col-reverse gap-2.5 min-[380px]:flex-row">
                  <Button
                    variant="secondary"
                    size="lg"
                    onClick={() => {
                      setIssue(null);
                      setError("");
                      setShowVaultPwd(false);
                      setStep(1);
                    }}
                  >
                    <ArrowLeft size={15} aria-hidden="true" />上一步
                  </Button>
                  <Button type="submit" size="lg" className="min-[380px]:flex-1" loading={busy}>
                    {busy ? "正在生成应急卡…" : "下一步：收好应急卡"}
                    {!busy && <ArrowRight size={16} aria-hidden="true" />}
                  </Button>
                </div>
              </>
            )}
          </fieldset>
        </form>
      </div>
      {prepared && (
        <SetupCards
          prepared={prepared}
          canBindPasskeyHere={canBindPasskeyHere}
          onCreated={() => void openAccount()}
          onAbandon={() => setPrepared(null)}
        />
      )}
    </main>
  );
}
