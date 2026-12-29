import { useId, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { Eye, EyeOff, Fingerprint, KeyRound, LockKeyholeOpen } from "lucide-react";
import { useAuth } from "./AuthContext";
import { Button, IconInput, Notice } from "./ui";
import { errorMessage } from "../lib/utils";
import { isWebAuthnSupported } from "../lib/webauthn";

export function VaultUnlock({
  compact = false,
  inline = false,
  noForm = false,
  onUnlocked,
}: {
  compact?: boolean;
  inline?: boolean;
  noForm?: boolean;
  onUnlocked?: () => void;
}) {
  const { bootstrap, unlock, unlockWithPasskey } = useAuth();
  const [passphrase, setPassphrase] = useState("");
  const [showPassphrase, setShowPassphrase] = useState(false);
  const [busy, setBusy] = useState(false);
  const [passkeyBusy, setPasskeyBusy] = useState(false);
  const [error, setError] = useState("");
  const errorId = useId();
  const inputWrapperRef = useRef<HTMLDivElement | null>(null);

  const canUsePasskey = Boolean(bootstrap?.passkey_available) && isWebAuthnSupported();

  async function runUnlock() {
    if (!passphrase || busy || passkeyBusy) return;
    setBusy(true);
    setError("");
    try {
      await unlock(passphrase);
      setPassphrase("");
      setShowPassphrase(false);
      onUnlocked?.();
    } catch (reason) {
      setError(
        reason instanceof Error && reason.name === "OperationError"
          ? "信匣主密码不正确，请检查是否有多余空格或大小写差异"
          : errorMessage(reason),
      );
      window.requestAnimationFrame(() => {
        inputWrapperRef.current?.querySelector<HTMLInputElement>("input")?.focus();
      });
    } finally {
      setBusy(false);
    }
  }

  async function submit(event: React.FormEvent) {
    event.preventDefault();
    event.stopPropagation();
    await runUnlock();
  }

  async function doPasskeyUnlock() {
    setPasskeyBusy(true);
    setError("");
    try {
      await unlockWithPasskey();
      onUnlocked?.();
    } catch (reason) {
      setError(errorMessage(reason));
    } finally {
      setPasskeyBusy(false);
    }
  }

  const eyeToggle = (
    <button
      type="button"
      onClick={() => setShowPassphrase((v) => !v)}
      className="-mr-1.5 flex h-10 w-10 items-center justify-center rounded-[6px] text-[#646875] transition hover:bg-[#f2ede4] hover:text-[#14161f] sm:h-9 sm:w-9"
      aria-label={showPassphrase ? "隐藏信匣主密码" : "显示信匣主密码"}
    >
      {showPassphrase ? <EyeOff size={15} /> : <Eye size={15} />}
    </button>
  );

  if (inline) {
    const inlineBody = (
      <>
        <div className="flex flex-col gap-2 sm:flex-row sm:items-center" ref={inputWrapperRef}>
          <IconInput
            className="flex-1"
            leading={<LockKeyholeOpen size={15} />}
            trailing={eyeToggle}
            type={showPassphrase ? "text" : "password"}
            autoComplete="current-password"
            aria-label="信匣主密码"
            aria-invalid={Boolean(error)}
            aria-describedby={error ? errorId : undefined}
            value={passphrase}
            onChange={(event) => {
              setPassphrase(event.target.value);
              if (error) setError("");
            }}
            onKeyDown={noForm ? (event) => {
              if (event.key === "Enter") {
                event.preventDefault();
                event.stopPropagation();
                void runUnlock();
              }
            } : undefined}
            placeholder="输入信匣主密码"
            required={!noForm}
          />
          <div className="flex w-full shrink-0 gap-2 sm:w-auto">
            <Button
              type={noForm ? "button" : "submit"}
              size="md"
              className="flex-1 sm:flex-none"
              loading={busy}
              disabled={!passphrase || passkeyBusy}
              onClick={noForm ? () => void runUnlock() : undefined}
            >
              {busy ? "开启中…" : "开启"}
            </Button>
            {canUsePasskey && (
              <Button
                type="button"
                size="md"
                variant="secondary"
                className="flex-1 sm:flex-none"
                loading={passkeyBusy}
                disabled={busy}
                onClick={() => void doPasskeyUnlock()}
                title="使用触控ID / 面容ID 免密开启"
              >
                <Fingerprint size={15} />
                <span>免密开启</span>
              </Button>
            )}
          </div>
        </div>
        {error && (
          <div id={errorId}>
            <Notice tone="red">{error}</Notice>
          </div>
        )}
        <div className="text-right text-[11.5px] text-[#646875]">
          忘记主密码？{" "}
          <Link to="/recover" className="ag-text-hit [--hit-shift:4px] font-medium text-[#14161f] underline-offset-4 hover:underline">
            用两张应急卡找回
          </Link>
        </div>
      </>
    );

    if (noForm) {
      return <div className="space-y-2">{inlineBody}</div>;
    }
    return <form onSubmit={submit} className="space-y-2">{inlineBody}</form>;
  }

  return (
    <form onSubmit={submit} className={compact ? "space-y-4" : "card mx-auto max-w-md space-y-4 p-6"}>
      {!compact && (
        <div className="text-center">
          <div className="mx-auto mb-3 flex h-10 w-10 items-center justify-center rounded-[8px] border border-[rgba(20,22,31,0.12)] bg-[#f2ede4] text-[#14161f]">
            <KeyRound size={18} />
          </div>
          <h2 className="font-serif-cn text-[18px] font-medium text-[#14161f]">开启私密信匣</h2>
          <p className="mt-1 text-xs leading-5 text-[#646875]">
            密钥仅在当前浏览器内存中解密，关闭或刷新后自动清除。
          </p>
        </div>
      )}
      {canUsePasskey && (
        <div className="space-y-2.5">
          <Button
            type="button"
            variant="primary"
            className="w-full"
            size="lg"
            loading={passkeyBusy}
            disabled={busy}
            onClick={() => void doPasskeyUnlock()}
          >
            <Fingerprint size={16} />
            使用触控ID / 面容ID 开启
          </Button>
          <div className="relative py-1">
            <div className="h-px bg-[rgba(20,22,31,0.1)]" />
            <span className="absolute left-1/2 top-1/2 -translate-x-1/2 -translate-y-1/2 bg-[#fffefb] px-2.5 text-[11px] text-[#646875]">
              或输入信匣主密码
            </span>
          </div>
        </div>
      )}
      <div ref={inputWrapperRef}>
        <IconInput
          autoFocus={!compact && !canUsePasskey}
          leading={<LockKeyholeOpen size={15} />}
          trailing={eyeToggle}
          type={showPassphrase ? "text" : "password"}
          autoComplete="current-password"
          aria-label="信匣主密码"
          aria-invalid={Boolean(error)}
          aria-describedby={error ? errorId : undefined}
          value={passphrase}
          onChange={(event) => {
            setPassphrase(event.target.value);
            if (error) setError("");
          }}
          placeholder="输入信匣主密码"
          required
        />
      </div>
      {error && (
        <div id={errorId}>
          <Notice tone="red">{error}</Notice>
        </div>
      )}
      <Button
        type="submit"
        className="w-full"
        size="lg"
        variant={canUsePasskey ? "secondary" : "primary"}
        loading={busy}
        disabled={!passphrase || passkeyBusy}
      >
        {busy ? "开启中…" : "密码开启"}
      </Button>
      <div className="text-center text-xs text-[#646875]">
        忘记信匣主密码？{" "}
        <Link to="/recover" className="ag-text-hit [--hit-shift:4px] font-medium text-[#14161f] underline-offset-4 hover:underline">
          用两张应急卡找回
        </Link>
      </div>
    </form>
  );
}
