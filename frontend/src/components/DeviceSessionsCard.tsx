import { useState } from "react";
import type { FormEvent } from "react";
import { Fingerprint, KeyRound, Laptop, LogOut, RefreshCw, ShieldCheck, Smartphone, Trash2 } from "lucide-react";
import { api } from "../lib/api";
import { errorMessage, formatDate, useAsyncData } from "../lib/utils";
import { getPasskeyContextIssue, isWebAuthnSupported, reauthWithPasskey } from "../lib/webauthn";
import { useAuth } from "./AuthContext";
import { useToast } from "./Toast";
import { Button, EmptyState, ErrorState, Field, Modal, SectionTitle, StatusDot } from "./ui";

interface SessionItem {
  id: string;
  is_current: boolean;
  remember_device: boolean;
  expires_utc: string;
  absolute_expires_utc: string;
  last_seen_utc: string;
  last_reauth_utc: string;
  device_label: string;
  ip_masked: string;
  created_utc: string;
}

export function DeviceSessionsCard() {
  const { bootstrap, logout } = useAuth();
  const { toast } = useToast();
  const sessionsQuery = useAsyncData(signal => api<SessionItem[]>("/api/v1/auth/sessions", { signal }), []);
  const [busyId, setBusyId] = useState("");
  const [confirmRevokeAllIncOpen, setConfirmRevokeAllIncOpen] = useState(false);
  const [confirmRevokeOtherOpen, setConfirmRevokeOtherOpen] = useState(false);
  const [confirmRevokeOne, setConfirmRevokeOne] = useState<SessionItem | null>(null);
  const [error, setError] = useState("");
  const [reauthOpen, setReauthOpen] = useState(false);
  const [reauthPassword, setReauthPassword] = useState("");
  const [reauthBusy, setReauthBusy] = useState(false);
  const [passkeyReauthBusy, setPasskeyReauthBusy] = useState(false);
  const [reauthError, setReauthError] = useState("");
  const canPasskeyReauth = Boolean(bootstrap?.passkey_available) && isWebAuthnSupported() && !getPasskeyContextIssue();

  function closeReauth() {
    if (reauthBusy || passkeyReauthBusy) return;
    setReauthPassword("");
    setReauthError("");
    setReauthOpen(false);
  }

  async function revokeOne(item: SessionItem) {
    if (busyId) return;
    setBusyId(item.id);
    setError("");
    try {
      if (item.is_current) {
        await logout();
        return;
      }
      await api(`/api/v1/auth/sessions/${encodeURIComponent(item.id)}`, { method: "DELETE" });
      toast(`已下线设备「${item.device_label}」`);
      sessionsQuery.reload();
    } catch (reason) {
      setError(errorMessage(reason));
    } finally {
      setBusyId("");
    }
  }

  async function revokeAll(includeCurrent: boolean) {
    if (busyId) return;
    setBusyId(includeCurrent ? "all-inc" : "all-other");
    setError("");
    try {
      const res = await api<{ revoked_count: number; logged_out_current: boolean }>("/api/v1/auth/sessions/revoke-all", {
        method: "POST",
        body: JSON.stringify({ include_current: includeCurrent }),
      });
      if (res.logged_out_current) {
        // The server already cleared this cookie and revoked the session.
        window.dispatchEvent(new CustomEvent("afterglow:session-expired"));
        return;
      }
      toast(`已下线其他 ${res.revoked_count} 台设备`);
      sessionsQuery.reload();
    } catch (reason) {
      setError(errorMessage(reason));
    } finally {
      setBusyId("");
    }
  }

  async function submitPasskeyReauth() {
    if (reauthBusy || passkeyReauthBusy) return;
    setPasskeyReauthBusy(true);
    setReauthError("");
    try {
      await reauthWithPasskey();
      setReauthPassword("");
      setReauthOpen(false);
      toast("已验证，有效期 15 分钟");
      sessionsQuery.reload();
    } catch (reason) {
      setReauthError(errorMessage(reason));
    } finally {
      setPasskeyReauthBusy(false);
    }
  }

  async function submitReauth(event: FormEvent) {
    event.preventDefault();
    if (!reauthPassword) return;
    setReauthBusy(true);
    setReauthError("");
    try {
      await api("/api/v1/auth/reauth", {
        method: "POST",
        timeoutMs: 25000,
        body: JSON.stringify({ login_password: reauthPassword }),
      });
      setReauthPassword("");
      setReauthOpen(false);
      toast("已验证，有效期 15 分钟");
      sessionsQuery.reload();
    } catch (reason) {
      setReauthError(errorMessage(reason));
    } finally {
      setReauthBusy(false);
    }
  }

  const list = sessionsQuery.data ?? [];
  const otherCount = list.filter((s) => !s.is_current).length;

  return (
    <section className="space-y-4">
      <SectionTitle
        title="登录设备"
        action={
          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" variant="secondary" onClick={() => { setReauthError(""); setReauthOpen(true); }}>
              <ShieldCheck size={13} />验证身份
            </Button>
            {otherCount > 0 && (
              <Button size="sm" variant="secondary" loading={busyId === "all-other"} disabled={Boolean(busyId)} onClick={() => setConfirmRevokeOtherOpen(true)}>
                下线其他设备 ({otherCount})
              </Button>
            )}
            <Button size="sm" variant="ghost" onClick={sessionsQuery.reload} disabled={sessionsQuery.loading} aria-busy={sessionsQuery.loading} aria-label="刷新设备列表">
              <RefreshCw size={13} className={sessionsQuery.loading ? "motion-safe:animate-spin" : undefined} />
            </Button>
          </div>
        }
      />

      {error && <ErrorState message={error} />}

      {sessionsQuery.loading && !sessionsQuery.data ? (
        <div role="status" className="card h-36 space-y-2 p-4 sm:h-20 sm:px-5">
          <span className="sr-only">正在读取登录设备</span>
          <div className="h-4 w-36 rounded bg-[#ede8de]" />
          <div className="h-3.5 w-3/4 rounded bg-[#ede8de]" />
        </div>
      ) : sessionsQuery.error ? (
        <ErrorState message={sessionsQuery.error} retry={sessionsQuery.reload} />
      ) : list.length === 0 ? (
        <EmptyState title="暂无活跃设备记录" />
      ) : (
        <ul className="card grid gap-1 p-2">
          {list.map((item) => {
            const isMobile = /iPhone|iPad|Android/i.test(item.device_label);
            const Icon = isMobile ? Smartphone : Laptop;
            return (
              <li key={item.id} className="flex flex-col justify-between gap-3 rounded-[10px] px-2 py-3 text-xs even:bg-[var(--paper)] sm:flex-row sm:items-center sm:px-3">
                <div className="flex min-w-0 items-start gap-3">
                  <Icon size={16} className="mt-0.5 shrink-0 text-[var(--color-ink-secondary,#4a4e5c)]" />
                  <div className="min-w-0">
                    <div className="flex flex-wrap items-center gap-2.5">
                      <span className="[overflow-wrap:anywhere] text-[13px] font-medium text-[var(--color-ink,#14161f)]">{item.device_label}</span>
                      {item.is_current && <StatusDot tone="green">当前设备</StatusDot>}
                      <span className="text-[11px] text-[var(--color-ink-muted,#646875)]">
                        {item.remember_device ? "记住登录 · 最长 30 天" : "临时登录"}
                      </span>
                    </div>
                    <div className="mt-1 flex flex-wrap gap-x-3 gap-y-0.5 text-[11.5px] leading-5 text-[#646875]">
                      <span className="[overflow-wrap:anywhere]">IP {item.ip_masked || "本地"}</span>
                      <span>最近活跃 {formatDate(item.last_seen_utc || item.created_utc)}</span>
                      <span>到期 {formatDate(item.expires_utc)}</span>
                    </div>
                  </div>
                </div>
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  className="self-start text-[#9f2a26] hover:bg-[#fdf1f0] hover:text-[#9f2a26] sm:self-center"
                  disabled={Boolean(busyId)}
                  loading={busyId === item.id}
                  onClick={() => setConfirmRevokeOne(item)}
                >
                  {item.is_current ? <LogOut size={13} /> : <Trash2 size={13} />}
                  {item.is_current ? "退出本机" : "强制下线"}
                </Button>
              </li>
            );
          })}
        </ul>
      )}

      <div className="flex justify-end">
        <Button size="sm" variant="ghost" className="text-[#9f2a26] hover:bg-[#fdf1f0] hover:text-[#9f2a26]" loading={busyId === "all-inc"} disabled={Boolean(busyId)} onClick={() => setConfirmRevokeAllIncOpen(true)}>
          <LogOut size={13} />退出全部设备
        </Button>
      </div>

      <Modal open={confirmRevokeOtherOpen} onClose={() => { if (!busyId) setConfirmRevokeOtherOpen(false); }} title={`确认下线其他 ${otherCount} 台设备？`}>
        <div className="space-y-4">
          <p className="text-sm leading-6 text-[var(--color-ink-secondary,#4a4e5c)]">其他设备需要重新登录，本机保留登录。</p>
          <div className="flex justify-end gap-2">
            <Button variant="secondary" disabled={Boolean(busyId)} onClick={() => setConfirmRevokeOtherOpen(false)}>取消</Button>
            <Button
              variant="danger"
              loading={busyId === "all-other"}
              onClick={() => {
                setConfirmRevokeOtherOpen(false);
                void revokeAll(false);
              }}
            >
              确认下线
            </Button>
          </div>
        </div>
      </Modal>

      <Modal open={!!confirmRevokeOne} onClose={() => { if (!busyId) setConfirmRevokeOne(null); }} title={confirmRevokeOne?.is_current ? "确认退出当前设备？" : `确认下线「${confirmRevokeOne?.device_label ?? ""}」？`}>
        <div className="space-y-4">
          <p className="text-sm leading-6 text-[var(--color-ink-secondary,#4a4e5c)]">{confirmRevokeOne?.is_current ? "本机将退出登录并锁定信匣。" : "该设备需要重新登录。"}</p>
          <div className="flex justify-end gap-2">
            <Button variant="secondary" disabled={Boolean(busyId)} onClick={() => setConfirmRevokeOne(null)}>取消</Button>
            <Button
              variant="danger"
              loading={Boolean(confirmRevokeOne && busyId === confirmRevokeOne.id)}
              onClick={() => {
                const target = confirmRevokeOne;
                setConfirmRevokeOne(null);
                if (target) void revokeOne(target);
              }}
            >
              {confirmRevokeOne?.is_current ? "确认退出" : "确认下线"}
            </Button>
          </div>
        </div>
      </Modal>

      <Modal open={confirmRevokeAllIncOpen} onClose={() => { if (!busyId) setConfirmRevokeAllIncOpen(false); }} title="确认退出全部设备？">
        <div className="space-y-4">
          <p className="text-sm leading-6 text-[var(--color-ink-secondary,#4a4e5c)]">包括本机在内的所有设备都需重新登录。</p>
          <div className="flex justify-end gap-2">
            <Button variant="secondary" disabled={Boolean(busyId)} onClick={() => setConfirmRevokeAllIncOpen(false)}>取消</Button>
            <Button
              variant="danger"
              loading={busyId === "all-inc"}
              onClick={() => {
                setConfirmRevokeAllIncOpen(false);
                void revokeAll(true);
              }}
            >
              <LogOut size={14} />确认全部下线
            </Button>
          </div>
        </div>
      </Modal>

      <Modal open={reauthOpen} onClose={closeReauth} title="确认本人身份" description="验证后 15 分钟内有效。">
        <div className="space-y-4">
          {canPasskeyReauth && (
            <div className="space-y-3">
              <Button type="button" size="lg" className="w-full" loading={passkeyReauthBusy} disabled={reauthBusy} onClick={() => void submitPasskeyReauth()}>
                <Fingerprint size={16} />使用通行密钥
              </Button>
              <div className="relative py-1">
                <div className="h-px bg-[var(--color-border,rgba(20,22,31,0.11))]" />
                <span className="absolute left-1/2 top-1/2 -translate-x-1/2 -translate-y-1/2 bg-[#fffefb] px-2.5 text-[11px] text-[var(--color-ink-muted,#646875)]">
                  或
                </span>
              </div>
            </div>
          )}
          <form onSubmit={submitReauth} className="space-y-4">
            <Field label="当前登录密码" required>
              <input
                className="input"
                type="password"
                autoFocus={!canPasskeyReauth}
                required
                autoComplete="current-password"
                value={reauthPassword}
                onChange={(e) => setReauthPassword(e.target.value)}
                placeholder="输入登录密码"
              />
            </Field>
            {reauthError && <ErrorState message={reauthError} />}
            <div className="flex justify-end gap-2">
              <Button type="button" variant="secondary" disabled={reauthBusy || passkeyReauthBusy} onClick={closeReauth}>取消</Button>
              <Button type="submit" variant={canPasskeyReauth ? "secondary" : "primary"} loading={reauthBusy} disabled={passkeyReauthBusy}>
                <KeyRound size={14} />确认验证
              </Button>
            </div>
          </form>
        </div>
      </Modal>
    </section>
  );
}
