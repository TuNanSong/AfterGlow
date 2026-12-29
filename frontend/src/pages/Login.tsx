import { PracticeLink } from "../components/PracticeLink";
import { useEffect, useRef, useState } from "react";
import { Link, Navigate, useLocation, useNavigate } from "react-router-dom";
import {
  ArrowRight,
  CheckCircle2,
  Compass,
  Eye,
  EyeOff,
  Fingerprint,
  KeyRound,
  Mail,
  ShieldAlert,
} from "lucide-react";
import { useAuth } from "../components/AuthContext";
import { BrandLockup } from "../components/Brand";
import { VaultUnlock } from "../components/VaultUnlock";
import { Button, IconInput, Notice } from "../components/ui";
import { useToast } from "../components/Toast";
import { ApiError, isOfflineError, isUncertainNetworkError } from "../lib/api";
import { authDestination } from "../lib/authDestination";
import { detectInAppBrowser, errorMessage, pulseLabels } from "../lib/utils";
import { checkinWithPasskey, getPasskeyContextIssue, isWebAuthnSupported } from "../lib/webauthn";

type LoginAction = "password" | "passkey" | "checkin";

export default function Login() {
  const { profile, bootstrap, login, loginWithPasskey } = useAuth();
  const { toast } = useToast();
  const navigate = useNavigate();
  const location = useLocation();
  const safeRedirectTarget = authDestination(location.state);
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [rememberDevice, setRememberDevice] = useState(false);
  const [pending, setPending] = useState<LoginAction | null>(null);
  const [checkinDone, setCheckinDone] = useState("");
  const [error, setError] = useState<{ action: LoginAction; message: string } | null>(null);
  const [justLoggedIn, setJustLoggedIn] = useState(false);
  const [showPasswordFallback, setShowPasswordFallback] = useState(false);
  const unlockHeading = useRef<HTMLHeadingElement>(null);

  const passkeyIssue = getPasskeyContextIssue();
  const supportsPasskey = isWebAuthnSupported() && !passkeyIssue;
  const canUsePasskey = Boolean(bootstrap?.passkey_available) && supportsPasskey;
  const canRegister = Boolean(bootstrap && !bootstrap.passkey_available) && supportsPasskey;
  const authPriority = bootstrap?.auth_priority ?? "PASSKEY_FIRST";
  const passkeyHeroOnly = canUsePasskey && authPriority === "PASSKEY_FIRST" && !showPasswordFallback;
  const passwordFirst = authPriority === "PASSWORD_FIRST";
  const inAppBrowser = detectInAppBrowser();
  const busy = pending !== null;
  const offerUnlock = justLoggedIn && Boolean(profile);
  const gotoRegistration = canRegister && safeRedirectTarget === "/";

  useEffect(() => {
    if (offerUnlock) unlockHeading.current?.focus();
  }, [offerUnlock]);

  if (bootstrap && !bootstrap.initialized) return <Navigate to="/setup" replace state={{ from: safeRedirectTarget }} />;
  if (profile && !justLoggedIn && !busy) return <Navigate to={safeRedirectTarget} replace />;

  async function authenticate(action: LoginAction) {
    if (busy) return;
    setPending(action);
    setError(null);
    setCheckinDone("");
    try {
      if (action === "checkin") {
        const res = await checkinWithPasskey();
        setCheckinDone(`报平安成功，当前状态为${pulseLabels[res.status]}。`);
        return;
      }
      if (action === "passkey") {
        const { vaultUnlocked } = await loginWithPasskey(rememberDevice);
        if (vaultUnlocked) {
          toast("登录成功，私密信匣已打开");
          navigate(safeRedirectTarget, { replace: true });
          return;
        }
      } else {
        await login(email.trim(), password, rememberDevice);
      }
      setPassword("");
      setShowPassword(false);
      setJustLoggedIn(true);
    } catch (reason) {
      if (reason instanceof ApiError && reason.code === "NOT_INITIALIZED") {
        navigate("/setup", { replace: true, state: { from: safeRedirectTarget } });
        return;
      }
      const message = isOfflineError(reason)
        ? action === "checkin" ? "已离线，联网后再报平安。" : "已离线，联网后再登录。"
        : isUncertainNetworkError(reason)
        ? action === "checkin"
          ? "未收到结果。请重新联网，登录核对报平安时间。"
          : "未收到登录结果，请联网后刷新确认。"
        : errorMessage(reason);
      setError({ action, message });
      if (action === "password") {
        document.getElementById("login-password")?.focus();
      }
    } finally {
      setPending(null);
    }
  }

  const remember = (
    <label className="flex min-h-10 cursor-pointer items-center gap-2.5 text-[13px] text-[var(--color-ink-secondary)]">
      <input
        type="checkbox"
        className="size-4 shrink-0 accent-[var(--color-ink)]"
        checked={rememberDevice}
        disabled={busy}
        onChange={(e) => setRememberDevice(e.target.checked)}
      />
      保持登录（最长 30 天）
    </label>
  );

  const biometricActions = canUsePasskey && (
    <div className="space-y-2.5">
      <Button
        type="button"
        variant={passwordFirst ? "secondary" : "primary"}
        size="lg"
        className="w-full"
        loading={pending === "passkey"}
        disabled={busy}
        onClick={() => void authenticate("passkey")}
      >
        <Fingerprint size={17} aria-hidden="true" />
        {pending === "passkey" ? "等待设备验证…" : "通行密钥登录"}
      </Button>
      <Button
        type="button"
        variant={passwordFirst ? "ghost" : "secondary"}
        size="md"
        className="w-full"
        loading={pending === "checkin"}
        disabled={busy}
        onClick={() => void authenticate("checkin")}
      >
        <CheckCircle2 size={15} aria-hidden="true" className="text-[#1e5f42]" />
        {pending === "checkin" ? "正在确认平安…" : "只报平安"}
      </Button>
      {checkinDone && <Notice tone="green">{checkinDone}</Notice>}
      {error && error.action !== "password" && <Notice tone="red">{error.message}</Notice>}
    </div>
  );

  return (
    <main className="app-background flex flex-col items-center justify-center px-4 pt-[max(2.5rem,env(safe-area-inset-top))] pb-[max(2.5rem,env(safe-area-inset-bottom))]">
      <div className="page-enter w-full max-w-[432px]">
        <header className="mb-7 flex flex-col items-center text-center">
          <BrandLockup size="lg" onEasterEgg={(msg) => toast(msg)} />
          {!offerUnlock && <h1 className="sr-only">登录 AfterGlow</h1>}
        </header>

        {!offerUnlock ? (
          <>
            {inAppBrowser && bootstrap?.passkey_available && (
              <div className="mb-3.5 flex items-start gap-2.5 rounded-[8px] border border-[var(--color-border)] bg-[var(--color-surface)] px-3.5 py-2.5 text-xs leading-5 text-[var(--color-ink-secondary)]">
                <Compass size={14} aria-hidden="true" className="mt-0.5 shrink-0" />
                <div>
                  请在系统浏览器中使用通行密钥。
                </div>
              </div>
            )}
            {!inAppBrowser && bootstrap?.passkey_available && passkeyIssue?.kind === "loopback_ip" && (
              <div className="mb-3.5 flex flex-wrap items-center justify-between gap-x-2 rounded-[8px] border border-[var(--color-border)] bg-[var(--color-surface)] px-3.5 py-2.5 text-xs leading-5 text-[var(--color-ink-secondary)]">
                <span>通行密钥需切换到 localhost。</span>
                <a href={passkeyIssue.localhostUrl} className="inline-flex min-h-10 items-center gap-1 font-medium text-[var(--color-ink)] hover:underline">
                  改用 localhost 打开 <ArrowRight size={13} aria-hidden="true" />
                </a>
              </div>
            )}
            {bootstrap?.passkey_available && !canUsePasskey && passkeyIssue?.kind !== "loopback_ip" && !inAppBrowser && (
              <div className="mb-3.5">
                <Notice>通行密钥暂不可用，请用邮箱登录。</Notice>
              </div>
            )}
            {!bootstrap && (
              <div className="mb-3.5">
                <Notice>
                  暂时无法连接服务。
                  <button type="button" className="ml-1 min-h-8 font-medium underline underline-offset-4" onClick={() => window.location.reload()}>
                    重新连接
                  </button>
                </Notice>
              </div>
            )}

            <div className="card space-y-4 p-5 sm:p-8">
              {!passwordFirst && biometricActions}
              {passkeyHeroOnly ? (
                <>
                  {remember}
                  <div className="flex flex-wrap items-center justify-between gap-x-2 text-xs">
                    <button
                      type="button"
                      className="min-h-10 font-medium text-[var(--color-ink-secondary)] hover:underline"
                      disabled={busy}
                      onClick={() => {
                        setShowPasswordFallback(true);
                        setError(null);
                        window.requestAnimationFrame(() => document.getElementById("login-email")?.focus());
                      }}
                    >
                      改用邮箱登录
                    </button>
                    <Link to="/recover" state={{ from: safeRedirectTarget }} className="inline-flex min-h-10 items-center font-medium hover:underline">
                      应急找回
                    </Link>
                  </div>
                </>
              ) : (
                <form
                  onSubmit={(event) => {
                    event.preventDefault();
                    void authenticate("password");
                  }}
                  className={canUsePasskey && !passwordFirst ? "space-y-4 pt-2" : "space-y-4"}
                >
                  <div className="space-y-1.5">
                    <label htmlFor="login-email" className="block text-[13.5px] font-medium">邮箱</label>
                    <IconInput
                      id="login-email"
                      name="email"
                      leading={<Mail size={16} aria-hidden="true" />}
                      type="email"
                      autoComplete="username"
                      autoCapitalize="none"
                      autoCorrect="off"
                      spellCheck={false}
                      inputMode="email"
                      required
                      readOnly={busy}
                      value={email}
                      onChange={(e) => {
                        setEmail(e.target.value);
                        if (error?.action === "password") setError(null);
                      }}
                      placeholder="you@example.com"
                    />
                  </div>

                  <div className="space-y-1.5">
                    <div className="flex items-center justify-between gap-2 text-[13.5px] font-medium">
                      <label htmlFor="login-password">登录密码</label>
                      <Link to="/recover" state={{ from: safeRedirectTarget }} className="inline-flex min-h-11 items-center text-xs hover:underline">
                        忘记密码？
                      </Link>
                    </div>
                    <IconInput
                      id="login-password"
                      name="password"
                      leading={<KeyRound size={16} aria-hidden="true" />}
                      trailing={
                        <button
                          type="button"
                          onClick={() => setShowPassword((v) => !v)}
                          className="-mr-2 flex size-10 items-center justify-center rounded-[6px] text-[var(--color-ink-muted)] transition hover:bg-[var(--color-surface-subtle)]"
                          aria-label={showPassword ? "隐藏登录密码" : "显示登录密码"}
                        >
                          {showPassword ? <EyeOff size={16} /> : <Eye size={16} />}
                        </button>
                      }
                      type={showPassword ? "text" : "password"}
                      autoComplete="current-password"
                      autoCapitalize="none"
                      autoCorrect="off"
                      spellCheck={false}
                      required
                      readOnly={busy}
                      value={password}
                      aria-describedby={error?.action === "password" ? "login-error" : undefined}
                      onChange={(e) => {
                        setPassword(e.target.value);
                        if (error?.action === "password") setError(null);
                      }}
                      placeholder="输入登录密码"
                    />
                    {error?.action === "password" && <div id="login-error"><Notice tone="red">{error.message}</Notice></div>}
                  </div>

                  {remember}
                  <Button
                    type="submit"
                    size="lg"
                    variant={canUsePasskey && !passwordFirst ? "secondary" : "primary"}
                    className="w-full"
                    loading={pending === "password"}
                    disabled={busy}
                  >
                    {pending === "password" ? "正在登录…" : "登录"}
                    <ArrowRight size={15} aria-hidden="true" />
                  </Button>
                </form>
              )}
              {passwordFirst && biometricActions}
            </div>
          </>
        ) : (
          <div className="card space-y-5 p-5 sm:p-7">
            <div>
              <h1 ref={unlockHeading} tabIndex={-1} className="font-serif-cn text-xl font-semibold outline-none">
                现在打开私密信匣吗？
              </h1>
              {gotoRegistration && (
                <p className="mt-1.5 text-xs leading-5 text-[var(--color-ink-secondary)]">解锁后可绑定通行密钥。</p>
              )}
            </div>
            <VaultUnlock
              compact
              onUnlocked={() => navigate(gotoRegistration ? "/settings#passkey" : safeRedirectTarget, { replace: true })}
            />
            <div className="grid gap-2.5 sm:grid-cols-2">
              {gotoRegistration && (
                <Button
                  type="button"
                  variant="secondary"
                  size="md"
                  className="w-full"
                  onClick={() => navigate("/settings#passkey", { replace: true })}
                >
                  <Fingerprint size={15} aria-hidden="true" /> 先去设通行密钥
                </Button>
              )}
              <Button
                type="button"
                variant="ghost"
                size="md"
                className={gotoRegistration ? "w-full" : "w-full sm:col-span-2"}
                onClick={() => navigate(safeRedirectTarget, { replace: true })}
              >
                {safeRedirectTarget === "/" ? "先进入首页" : "继续前往原页面"}
                <ArrowRight size={15} aria-hidden="true" />
              </Button>
            </div>
          </div>
        )}

        <footer className="mt-4 flex flex-wrap items-center justify-center gap-x-4 text-xs text-[var(--color-ink-muted)]">
          {!canUsePasskey && (
            <Link className="inline-flex min-h-11 items-center hover:text-[var(--color-ink)]" to="/quick-checkin" state={{ from: safeRedirectTarget }}>
              快速报平安
            </Link>
          )}
          <Link className="inline-flex min-h-11 items-center gap-1 hover:text-[#9f2a26]" to="/kill-switch" state={{ from: safeRedirectTarget }}>
            <ShieldAlert size={13} aria-hidden="true" />紧急撤回
          </Link>
          {!offerUnlock && (
            <PracticeLink className="inline-flex min-h-11 items-center underline-offset-4 hover:text-[var(--color-ink)] hover:underline">
              拆开样信
            </PracticeLink>
          )}
        </footer>
      </div>
    </main>
  );
}
