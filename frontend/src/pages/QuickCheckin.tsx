import { useEffect, useRef, useState } from "react";
import type { FormEvent } from "react";
import { useLocation, useNavigate } from "react-router-dom";
import { ArrowRight, CheckCircle2, Fingerprint, RefreshCw } from "lucide-react";
import { CheckinReceipt } from "../components/CheckinReceipt";
import { useAuth } from "../components/AuthContext";
import { PublicLayout } from "../components/PublicLayout";
import { Button, Card, ErrorState, Notice } from "../components/ui";
import { api, isUncertainNetworkError } from "../lib/api";
import { authDestination } from "../lib/authDestination";
import {
  createIdempotencyKey,
  errorMessage,
  extractHashToken,
} from "../lib/utils";
import { checkinWithPasskey, getPasskeyContextIssue, isWebAuthnSupported } from "../lib/webauthn";
import type { PulseReceipt } from "../types";

interface QuickCheckinResult extends PulseReceipt {
  method: "token" | "passkey";
}

const QUICK_TOKEN_STORAGE_KEY = "afterglow:quick-checkin-token:v1";

function readCheckinToken(): string {
  const fromHash = extractHashToken();
  if (fromHash) return fromHash;
  if (typeof window === "undefined") return "";
  const fromSearch = new URLSearchParams(window.location.search).get("token")?.trim() ?? "";
  if (fromSearch) return fromSearch;
  try {
    return sessionStorage.getItem(QUICK_TOKEN_STORAGE_KEY)?.trim() ?? "";
  } catch {
    return "";
  }
}

function persistQuickToken(tok: string) {
  try {
    if (tok) sessionStorage.setItem(QUICK_TOKEN_STORAGE_KEY, tok);
    else sessionStorage.removeItem(QUICK_TOKEN_STORAGE_KEY);
  } catch {
    // ignore storage errors
  }
}

export default function QuickCheckin() {
  const { bootstrap } = useAuth();
  const location = useLocation();
  const navigate = useNavigate();
  const [token, setToken] = useState(() => readCheckinToken());
  const idempotencyKeyRef = useRef<string>(createIdempotencyKey("qc"));
  const [busy, setBusy] = useState(false);
  const [passkeyBusy, setPasskeyBusy] = useState(false);
  const [tokenError, setTokenError] = useState("");
  const [tokenUncertain, setTokenUncertain] = useState(false);
  const [passkeyError, setPasskeyError] = useState("");
  const [passkeyUncertain, setPasskeyUncertain] = useState(false);
  const [result, setResult] = useState<QuickCheckinResult | null>(null);

  const passkeyIssue = getPasskeyContextIssue();
  const canUsePasskey = Boolean(bootstrap?.passkey_available) && isWebAuthnSupported() && !passkeyIssue;

  useEffect(() => {
    const next = readCheckinToken();
    if (next) {
      persistQuickToken(next);
      window.history.replaceState(window.history.state, "", window.location.pathname);
      if (next !== token) {
        setToken(next);
        setResult(null);
        setPasskeyError("");
        setPasskeyUncertain(false);
        idempotencyKeyRef.current = createIdempotencyKey("qc");
        setTokenError("");
        setTokenUncertain(false);
      }
    }
  }, [location.hash, location.search, result, token]);

  async function runTokenCheckin() {
    if (!token || busy || passkeyBusy || result) return;
    setBusy(true);
    setTokenError("");
    setTokenUncertain(false);
    try {
      const response = await api<PulseReceipt>("/api/v1/pulse/quick-checkin", {
        method: "POST",
        timeoutMs: 12000,
        idempotencyKey: idempotencyKeyRef.current,
        body: JSON.stringify({ token, idempotency_key: idempotencyKeyRef.current }),
      });
      setResult({ ...response, method: "token" });
      persistQuickToken("");
      window.history.replaceState(window.history.state, "", window.location.pathname);
    } catch (reason) {
      setTokenError(errorMessage(reason));
      setTokenUncertain(isUncertainNetworkError(reason));
    } finally {
      setBusy(false);
    }
  }

  async function checkin(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    await runTokenCheckin();
  }

  async function passkeyCheckin() {
    if (busy || passkeyBusy || result) return;
    setPasskeyBusy(true);
    setPasskeyError("");
    setPasskeyUncertain(false);
    try {
      const response = await checkinWithPasskey();
      persistQuickToken("");
      setResult({ ...response, method: "passkey" });
    } catch (reason) {
      setPasskeyError(errorMessage(reason));
      setPasskeyUncertain(isUncertainNetworkError(reason));
    } finally {
      setPasskeyBusy(false);
    }
  }

  return (
    <PublicLayout
      title="快速报平安"
      description={!result && (token || canUsePasskey) ? "确认后重新计时，无需打开信匣。" : undefined}
      showInAppBrowserHint={!result && canUsePasskey}
    >
      <Card className="space-y-4 p-5 sm:p-7">
        {result ? (
          <CheckinReceipt receipt={result} title="平安已记录" />
        ) : (
          <>
            {token && (
              <form onSubmit={checkin} className="space-y-3">
                {tokenUncertain ? (
                  <Notice tone="amber">未收到回执，请联网后重新确认。</Notice>
                ) : tokenError && <ErrorState message={tokenError} />}
                <Button type="submit" size="lg" variant="success" className="w-full" loading={busy} disabled={passkeyBusy}>
                  {tokenUncertain ? <RefreshCw size={16} /> : <CheckCircle2 size={17} />}
                  {tokenUncertain ? "重新确认报平安结果" : "确认本人平安"}
                </Button>
              </form>
            )}
            {canUsePasskey && (
              <div className="space-y-3">
                {passkeyUncertain ? (
                  <Notice tone="amber">未收到回执，请登录核对报平安时间。</Notice>
                ) : passkeyError && <ErrorState message={passkeyError} />}
                <Button
                  type="button"
                  size="lg"
                  variant={token ? "secondary" : "primary"}
                  className="w-full"
                  loading={passkeyBusy}
                  disabled={busy}
                  onClick={() => void passkeyCheckin()}
                >
                  <Fingerprint size={17} />
                  {token ? "改用通行密钥" : "确认本人平安（通行密钥）"}
                </Button>
              </div>
            )}
            {!token && !canUsePasskey && (
              <>
                <p className="text-center text-sm leading-6 text-[var(--color-ink-secondary)]">
                  请打开提醒邮件中的完整链接，或登录后报平安。
                </p>
                <Button type="button" size="lg" className="w-full" onClick={() => navigate(authDestination(location.state))}>
                  前往信匣 <ArrowRight size={15} />
                </Button>
              </>
            )}
          </>
        )}
      </Card>
    </PublicLayout>
  );
}
