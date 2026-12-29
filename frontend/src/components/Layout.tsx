import { Suspense, useCallback, useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import type { FormEvent, KeyboardEvent as ReactKeyboardEvent } from "react";
import { Link, Outlet, useLocation, useNavigate } from "react-router-dom";
import {
  BellRing,
  Bot,
  CheckCircle2,
  ChevronDown,
  Command,
  FileKey2,
  Fingerprint,
  Globe,
  Home,
  KeyRound,
  LockKeyhole,
  LockKeyholeOpen,
  Mail,
  LogOut,
  Search,
  Server,
  ShieldCheck,
  SlidersHorizontal,
  Sparkles,
  UsersRound,
} from "lucide-react";
import { api, registerReauthHandler } from "../lib/api";
import { cx, errorMessage, formatDate, hasUnsavedVaultDraft, pulseLabels, pulseTone } from "../lib/utils";
import { activeTravelUntil, useOwnerCheckin } from "../lib/useOwnerCheckin";
import { isWebAuthnSupported, reauthWithPasskey } from "../lib/webauthn";
import type { PulseOverview } from "../types";
import { LeaveGuard } from "./LeaveGuard";
import { currentDraft } from "../lib/navigationGuard";
import { useAuth } from "./AuthContext";
import { BrandLockup } from "./Brand";
import { CommandPalette } from "./CommandPalette";
import type { CommandAction } from "./CommandPalette";
import { Button, ErrorState, Field, Loading, Modal, hasOpenModals } from "./ui";
import { useToast } from "./Toast";
import { VaultUnlock } from "./VaultUnlock";
import { watchPageFocus } from "./focusVisibility";
import { replayWelcomePrologue } from "./WelcomePrologue";

const rooms = [
  {
    to: "/",
    label: "此刻",
    icon: Home,
    matchPaths: ["/"],
    keywords: "首页 此刻 概览 签到 报平安 dashboard",
  },
  {
    to: "/vault",
    label: "信匣",
    icon: Mail,
    matchPaths: ["/vault", "/public-legacy"],
    keywords: "信匣 保险箱 书信 公开遗言 资产 银行卡 附件 vault",
  },
  {
    to: "/people",
    label: "托付",
    icon: UsersRound,
    matchPaths: ["/people", "/recipients", "/witnesses"],
    keywords: "托付 亲友 接收人 见证人 纸卡 shamir 应急卡 独居",
  },
  {
    to: "/notifications",
    label: "守望",
    icon: BellRing,
    matchPaths: ["/notifications", "/agents", "/settings", "/workbench", "/governance", "/deploy"],
    keywords: "守望 提醒 伴侣 ai mcp 微信 bark 设置 周期 passkey 体检 部署",
  },
];

function isRoomActive(pathname: string, room: (typeof rooms)[number]) {
  if (room.to === "/") return pathname === "/";
  return room.matchPaths.some((p) => pathname === p || pathname.startsWith(`${p}/`));
}

export function Layout() {
  const { profile, bootstrap, vault, lock, logout } = useAuth();
  const { toast } = useToast();
  const navigate = useNavigate();
  const location = useLocation();

  const [overview, setOverview] = useState<PulseOverview | null>(null);
  const [overviewError, setOverviewError] = useState("");
  const [scrolled, setScrolled] = useState(false);
  const [unlockOpen, setUnlockOpen] = useState(false);
  const [cmdOpen, setCmdOpen] = useState(false);
  const [travelConfirm, setTravelConfirm] = useState(false);
  const [userMenuOpen, setUserMenuOpen] = useState(false);

  const [reauthOpen, setReauthOpen] = useState(false);
  const [reauthPwd, setReauthPwd] = useState("");
  const [reauthBusy, setReauthBusy] = useState(false);
  const [reauthPasskeyBusy, setReauthPasskeyBusy] = useState(false);
  const [reauthErr, setReauthErr] = useState("");

  const userMenuRef = useRef<HTMLDivElement | null>(null);
  const headerRef = useRef<HTMLElement>(null);
  const mainRef = useRef<HTMLElement>(null);
  const mobileNavRef = useRef<HTMLElement>(null);
  const userMenuButtonRef = useRef<HTMLButtonElement>(null);
  const userMenuId = useId();
  const focusLastItem = useRef(false);
  const reauthWaitersRef = useRef<Array<(ok: boolean) => void>>([]);
  const canPasskeyReauth = Boolean(bootstrap?.passkey_available) && isWebAuthnSupported();

  useEffect(() => {
    if (mainRef.current && headerRef.current && mobileNavRef.current) {
      return watchPageFocus(mainRef.current, headerRef.current, mobileNavRef.current);
    }
  }, []);

  useEffect(() => {
    const onScroll = () => setScrolled(window.scrollY > 12);
    onScroll();
    window.addEventListener("scroll", onScroll, { passive: true });
    return () => window.removeEventListener("scroll", onScroll);
  }, []);

  const settleReauth = useCallback((ok: boolean) => {
    setReauthOpen(false);
    setReauthPwd("");
    setReauthErr("");
    const waiters = reauthWaitersRef.current.splice(0);
    for (const resolve of waiters) resolve(ok);
  }, []);

  useEffect(() => {
    registerReauthHandler(
      () =>
        new Promise<boolean>((resolve) => {
          reauthWaitersRef.current.push(resolve);
          setReauthErr("");
          setReauthOpen(true);
        }),
    );
    return () => {
      registerReauthHandler(null);
      const waiters = reauthWaitersRef.current.splice(0);
      for (const resolve of waiters) resolve(false);
    };
  }, []);

  async function submitReauthModal(event: FormEvent) {
    event.preventDefault();
    if (!reauthPwd || reauthBusy || reauthPasskeyBusy) return;
    setReauthBusy(true);
    setReauthErr("");
    try {
      await api("/api/v1/auth/reauth", {
        method: "POST",
        timeoutMs: 25000,
        body: JSON.stringify({ login_password: reauthPwd }),
      });
      toast("身份已确认");
      settleReauth(true);
    } catch (reason) {
      setReauthErr(errorMessage(reason));
    } finally {
      setReauthBusy(false);
    }
  }

  async function runPasskeyReauthModal() {
    if (reauthBusy || reauthPasskeyBusy) return;
    setReauthPasskeyBusy(true);
    setReauthErr("");
    try {
      await reauthWithPasskey();
      toast("身份已确认");
      settleReauth(true);
    } catch (reason) {
      setReauthErr(errorMessage(reason));
    } finally {
      setReauthPasskeyBusy(false);
    }
  }

  const refreshSeqRef = useRef(0);
  const [completedRead, setCompletedRead] = useState(0);
  const pendingRefresh = useRef<AbortController | null>(null);
  const readPulse = useCallback(async () => {
    const seq = ++refreshSeqRef.current;
    pendingRefresh.current?.abort();
    const controller = new AbortController();
    pendingRefresh.current = controller;
    try {
      const next = await api<PulseOverview>("/api/v1/pulse/status", { timeoutMs: 12000, signal: controller.signal });
      if (seq === refreshSeqRef.current) {
        setCompletedRead(seq);
        setOverview(next);
        setOverviewError("");
        return next.pulse;
      }
    } catch {
      if (seq === refreshSeqRef.current && !controller.signal.aborted) setOverviewError("暂时无法更新守护状态，请重试。");
    } finally {
      if (pendingRefresh.current === controller) pendingRefresh.current = null;
    }
  }, []);

  const refresh = useCallback(async () => { await readPulse(); }, [readPulse]);

  const applyPulse = useCallback((pulse: PulseOverview["pulse"] | null,
    clock?: Pick<PulseOverview, "server_time_utc" | "clock_offset_sec">) => {
    // Ignore an older poll that started before this action completed.
    ++refreshSeqRef.current;
    setOverview(current => {
      if (!current || (pulse && current.pulse.state_epoch > pulse.state_epoch)) return current;
      return { ...current, pulse: pulse ?? current.pulse,
        server_time_utc: clock?.server_time_utc ?? current.server_time_utc,
        clock_offset_sec: clock?.clock_offset_sec ?? current.clock_offset_sec };
    });
    void refresh();
  }, [refresh]);

  const checkin = useOwnerCheckin(overview?.pulse, applyPulse, readPulse, refreshSeqRef, completedRead);

  useEffect(() => {
    void refresh();
    const timer = window.setInterval(() => {
      if (document.visibilityState === "visible") void refresh();
    }, 30000);
    const onVisibility = () => {
      if (document.visibilityState === "visible") void refresh();
    };
    const onOffline = () => {
      ++refreshSeqRef.current;
      pendingRefresh.current?.abort();
      setOverviewError("网络已断开，当前显示上次的记录。");
    };
    document.addEventListener("visibilitychange", onVisibility);
    window.addEventListener("online", onVisibility);
    window.addEventListener("offline", onOffline);
    return () => {
      ++refreshSeqRef.current;
      pendingRefresh.current?.abort();
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", onVisibility);
      window.removeEventListener("online", onVisibility);
      window.removeEventListener("offline", onOffline);
    };
  }, [refresh, location.pathname]);

  useEffect(() => {
    setUserMenuOpen(false);
    if (!location.hash) {
      window.scrollTo({ top: 0, behavior: "instant" as ScrollBehavior });
    }
  }, [location.pathname, location.hash]);

  const closeUserMenu = useCallback(() => {
    setUserMenuOpen(false);
    userMenuButtonRef.current?.focus({ preventScroll: true });
  }, []);

  function openUserMenu(fromEnd = false) {
    focusLastItem.current = fromEnd;
    setUserMenuOpen(true);
  }

  useLayoutEffect(() => {
    if (!userMenuOpen) return;
    const items = userMenuRef.current?.querySelectorAll<HTMLElement>('[role="menuitem"]');
    if (items?.length) items[focusLastItem.current ? items.length - 1 : 0].focus();
  }, [userMenuOpen]);

  function moveInMenu(event: ReactKeyboardEvent<HTMLDivElement>) {
    if (event.nativeEvent.isComposing || event.altKey || event.ctrlKey || event.metaKey) return;
    if (event.key === "Tab" || event.key === "Escape") {
      // Native Tab continues from the trigger after the menu disappears.
      if (event.key === "Escape") event.preventDefault();
      closeUserMenu();
      return;
    }
    const items = Array.from(event.currentTarget.querySelectorAll<HTMLElement>('[role="menuitem"]'));
    const current = items.findIndex(item => item === document.activeElement);
    if (current < 0) return;
    if (event.key === " " && items[current] instanceof HTMLAnchorElement) {
      event.preventDefault();
      if (!event.repeat) items[current].click();
      return;
    }
    let next: number;
    switch (event.key) {
      case "ArrowDown": next = (current + 1) % items.length; break;
      case "ArrowUp": next = (current - 1 + items.length) % items.length; break;
      case "Home": next = 0; break;
      case "End": next = items.length - 1; break;
      default: return;
    }
    event.preventDefault();
    items[next].focus();
  }

  useEffect(() => {
    if (!userMenuOpen) return;
    const dismissOutside = (event: Event) => {
      if (event.target instanceof Node && !userMenuRef.current?.contains(event.target)) {
        setUserMenuOpen(false);
      }
    };
    document.addEventListener("pointerdown", dismissOutside);
    document.addEventListener("focusin", dismissOutside);
    return () => {
      document.removeEventListener("pointerdown", dismissOutside);
      document.removeEventListener("focusin", dismissOutside);
    };
  }, [userMenuOpen]);

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.isComposing || event.repeat || event.defaultPrevented) return;
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
        if (!cmdOpen && hasOpenModals()) return;
        event.preventDefault();
        if (userMenuOpen) closeUserMenu();
        setCmdOpen(prev => !prev);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [cmdOpen, userMenuOpen, closeUserMenu]);

  async function doLogout() {
    if (currentDraft()) {
      const ok = window.confirm("还有未保存的修改，确定放弃并退出登录吗？");
      if (!ok) return;
    }
    closeUserMenu();
    await logout();
    navigate("/login");
  }

  const travelUntil = activeTravelUntil(overview?.pulse, overview?.server_time_utc);

  function requestCheckin() {
    if (!checkin.canSubmit) return;
    // Close before the async state removes this command. A second tap or
    // Return must never activate the vault command that moves into its row.
    setCmdOpen(false);
    if (travelUntil) {
      setTravelConfirm(true);
      return;
    }
    void submitCheckin();
  }

  async function submitCheckin() {
    setTravelConfirm(false);
    const result = await checkin.submit();
    if (!result) return;
    if (result.ok) {
      if (location.pathname !== "/") toast("已报平安");
    } else {
      if (location.pathname !== "/") toast(result.message, "error");
    }
  }

  const requestLockVault = useCallback(() => {
    if (hasUnsavedVaultDraft()) {
      const ok = window.confirm("还有没保存的内容，锁上就会丢掉。确定先锁上吗？");
      if (!ok) return;
    }
    lock();
  }, [lock]);

  const pulse = overview?.pulse;
  const tone = pulse ? pulseTone(pulse.status) : "neutral";
  const initial = (profile?.display_name || profile?.email || "?").slice(0, 1).toUpperCase();

  function pageAction(id: string, label: string, icon: CommandAction["icon"], to: string, keywords: string): CommandAction {
    return {
      id, label, icon, keywords: keywords + " " + to,
      run: () => {
        setCmdOpen(false);
        navigate(to);
      },
    };
  }

  const cmdActions: CommandAction[] = [
    ...(checkin.canSubmit ? [{
      id: "act-checkin",
      label: pulse?.status === "ACTIVE" ? "报平安" : "报平安并撤回",
      hint: "重新计时",
      keywords: "签到 平安 checkin",
      icon: CheckCircle2,
      run: requestCheckin,
    }] : []),
    {
      id: "act-vault",
      label: vault ? "锁定私密信匣" : "开启私密信匣",
      keywords: "保险箱 信匣 解锁 锁定 vault",
      icon: vault ? LockKeyhole : KeyRound,
      run: () => {
        setCmdOpen(false);
        if (vault) requestLockVault();
        else setUnlockOpen(true);
      },
    },
    pageAction("nav-now", "此刻", Home, "/", "首页 概览"),
    pageAction("nav-vault", "私密信匣", LockKeyhole, "/vault", "信匣 保险箱 书信"),
    pageAction("nav-public", "公开遗言", Globe, "/public-legacy", "纪念页"),
    pageAction("nav-people", "亲友与见证", UsersRound, "/people", "托付 接收人 收信人 见证人"),
    pageAction("nav-notify", "手机提醒", BellRing, "/notifications", "守望 bark 微信"),
    pageAction("nav-agents", "Mac 伴侣与 AI", Bot, "/agents", "mcp"),
    pageAction("nav-settings", "设置", SlidersHorizontal, "/settings", "常规 周期"),
    pageAction("nav-passkey", "通行密钥", Fingerprint, "/settings#passkey", "指纹 面容 passkey"),
    pageAction("nav-health", "安全体检", ShieldCheck, "/settings?tab=security&section=health", "健康 检查 记录"),
    pageAction("nav-deploy", "服务器部署", Server, "/settings?tab=deploy", "云端 云部署"),
    pageAction("nav-drill", "亲友演练", UsersRound, "/settings?tab=security&section=rehearsals", "演习 离线 验证 核对暗号"),
    pageAction("act-kill", "紧急撤回", FileKey2, "/kill-switch", "kill"),
    {
      id: "act-open", label: "重播开场动画", keywords: "开场 重播 prologue", icon: Sparkles,
      run: () => { setCmdOpen(false); replayWelcomePrologue(); },
    },
  ];

  return (
    <div className="app-background min-h-screen">
      {/* Seamless Floating Masthead — zero rigid divider slicing the dawn glow at top */}
      <header
        ref={headerRef}
        className={cx(
          "sticky top-0 z-30 transition-[background-color,box-shadow] duration-200",
          scrolled
            ? "bg-[var(--paper,#f9f6f0)]/95 shadow-[0_8px_18px_-14px_rgb(44_38_28/0.18)] backdrop-blur-md"
            : "bg-transparent",
        )}
      >
        <div className="mx-auto flex h-16 max-w-[1120px] items-center justify-between gap-1 px-5 sm:gap-4 sm:px-8 md:grid md:grid-cols-[1fr_auto_1fr]">
          <Link
            to="/"
            className="inline-flex min-h-11 shrink-0 items-center justify-self-start transition-opacity hover:opacity-90"
            aria-label="AfterGlow 此刻"
          >
            <BrandLockup size="sm" onEasterEgg={(msg) => toast(msg)} />
          </Link>

          {/* Clean Editorial Chapter Index */}
          <nav aria-label="主空间" className="hidden items-center gap-8 md:flex">
            {rooms.map((room) => {
              const active = isRoomActive(location.pathname, room);
              return (
                <Link
                  key={room.to}
                  to={room.to}
                  aria-current={active ? "page" : undefined}
                  className={cx(
                    "relative inline-flex min-h-11 min-w-9 items-center justify-center py-1.5 text-[14px] transition-colors",
                    active ? "font-medium text-[#14161f]" : "text-[#646875] hover:text-[#14161f]",
                  )}
                >
                  <span>{room.label}</span>
                  {active && (
                    <span
                      aria-hidden="true"
                      className="nav-indicator absolute inset-x-1 bottom-0 h-[2px] rounded-full bg-[var(--color-ink)]"
                    />
                  )}
                </Link>
              );
            })}
          </nav>

          {/* Quiet Right Controls */}
          <div className="flex shrink-0 items-center justify-self-end gap-1 lg:gap-2">
            <button
              type="button"
              className="hidden size-11 items-center justify-center rounded-[var(--radius-control)] text-[var(--color-ink-secondary)] transition-colors hover:bg-[var(--paper-inset)] lg:inline-flex"
              aria-label="搜索页面或操作"
              aria-keyshortcuts="Meta+K Control+K"
              title="搜索页面或操作 (⌘ / Ctrl + K)"
              onClick={() => setCmdOpen(true)}
            >
              <Search size={17} aria-hidden="true" />
            </button>
            <button
              type="button"
              onClick={() => (vault ? requestLockVault() : setUnlockOpen(true))}
              title={vault ? "私密信匣已开启，点击立即锁定" : "点击开启私密信匣"}
              aria-label={vault ? "锁定私密信匣" : "开启私密信匣"}
              className={cx(
                "inline-flex min-h-11 items-center gap-1.5 rounded-[8px] px-2.5 text-[13px] transition focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[#14161f]/60",
                vault
                  ? "text-[#4a4e5c] hover:bg-[rgba(20,22,31,0.05)]"
                  : "text-[#4a4e5c] hover:bg-[rgba(20,22,31,0.05)] hover:text-[#14161f]",
              )}
            >
              {vault ? <LockKeyhole size={15} aria-hidden="true" /> : <LockKeyholeOpen size={15} aria-hidden="true" />}
              <span>{vault ? "锁定信匣" : "开启信匣"}</span>
            </button>

            <div className="relative" ref={userMenuRef}>
              <button
                type="button"
                ref={userMenuButtonRef}
                onClick={() => userMenuOpen ? closeUserMenu() : openUserMenu()}
                onKeyDown={event => {
                  if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
                  event.preventDefault();
                  openUserMenu(event.key === "ArrowUp");
                }}
                aria-controls={userMenuOpen ? userMenuId : undefined}
                aria-haspopup="menu"
                aria-expanded={userMenuOpen}
                aria-label="账户与更多"
                className="inline-flex min-h-11 min-w-11 items-center justify-center gap-1 rounded-[8px] px-1.5 text-[13px] font-medium text-[#14161f] transition hover:bg-[rgba(20,22,31,0.05)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[#14161f]/60"
              >
                <span className="flex h-7 w-7 items-center justify-center rounded-[8px] border border-[rgba(20,22,31,0.16)] bg-[#fffefb] text-[11.5px] font-medium">
                  {initial}
                </span>
                <ChevronDown
                  size={13}
                  className={cx("text-[#646875] transition-transform duration-150 motion-reduce:transition-none", userMenuOpen && "rotate-180")}
                />
              </button>

              {userMenuOpen && (
                <div
                  role="menu"
                  id={userMenuId}
                  aria-label="账户与更多"
                  onKeyDown={moveInMenu}
                  className="modal-enter absolute right-0 mt-2 max-h-[calc(100dvh-10rem-env(safe-area-inset-bottom))] w-60 overflow-y-auto overscroll-contain motion-reduce:animate-none md:max-h-[calc(100dvh-5rem)] [&_[role=menuitem]]:min-h-11 rounded-[10px] border border-[rgba(20,22,31,0.14)] bg-[#fffefb] p-1.5 shadow-[0_24px_54px_-22px_rgba(20,22,31,0.28)]"
                >
                  <div className="mb-1 rounded-[8px] bg-[var(--paper)] px-3 py-2.5">
                    <div className="flex items-center justify-between gap-2">
                      <span className="truncate text-sm font-medium text-[#14161f]">
                        {profile?.display_name || "当前账户"}
                      </span>
                      {pulse && (
                        <span className="inline-flex shrink-0 items-center gap-1.5 text-[11px] text-[#4a4e5c]">
                          <span
                            className={cx(
                              "h-1.5 w-1.5 rounded-full",
                              tone === "green" && "bg-[#1e5f42]",
                              tone === "amber" && "bg-[#c86d2d]",
                              tone === "red" && "bg-[#9f2a26]",
                              tone === "neutral" && "bg-[#646875]",
                            )}
                          />
                          {pulseLabels[pulse.status]}
                        </span>
                      )}
                    </div>
                    {profile?.email && (
                      <div className="mt-0.5 truncate text-xs text-[#646875]">{profile.email}</div>
                    )}
                  </div>

                  <div className="py-1">
                    <button
                      type="button"
                      role="menuitem"
                      tabIndex={-1}
                      onClick={() => {
                        closeUserMenu();
                        setCmdOpen(true);
                      }}
                      className="flex w-full items-center justify-between rounded-[6px] px-3 py-2 text-left text-[13px] text-[#4a4e5c] hover:bg-[#f2ede4] hover:text-[#14161f]"
                    >
                      <span className="inline-flex items-center gap-2">
                        <Search size={14} />
                        快速跳转
                      </span>
                      <kbd className="inline-flex items-center gap-0.5 text-[11px] text-[#646875]">
                        <Command size={10} />K
                      </kbd>
                    </button>
                    <Link
                      to="/public-legacy"
                      role="menuitem"
                      tabIndex={-1}
                      onClick={closeUserMenu}
                      className="flex items-center gap-2 rounded-[6px] px-3 py-2 text-[13px] text-[#4a4e5c] hover:bg-[#f2ede4] hover:text-[#14161f]"
                    >
                      <Globe size={14} />
                      公开遗言
                    </Link>
                    <Link
                      to="/agents"
                      role="menuitem"
                      tabIndex={-1}
                      onClick={closeUserMenu}
                      className="flex items-center gap-2 rounded-[6px] px-3 py-2 text-[13px] text-[#4a4e5c] hover:bg-[#f2ede4] hover:text-[#14161f]"
                    >
                      <Bot size={14} />
                      Mac 伴侣与 AI
                    </Link>
                    <Link
                      to="/settings"
                      role="menuitem"
                      tabIndex={-1}
                      onClick={closeUserMenu}
                      className="flex items-center gap-2 rounded-[6px] px-3 py-2 text-[13px] text-[#4a4e5c] hover:bg-[#f2ede4] hover:text-[#14161f]"
                    >
                      <SlidersHorizontal size={14} />
                      策略与系统设置
                    </Link>
                    <button
                      type="button"
                      role="menuitem"
                      tabIndex={-1}
                      onClick={() => {
                        closeUserMenu();
                        replayWelcomePrologue();
                      }}
                      className="flex w-full items-center gap-2 rounded-[6px] px-3 py-2 text-left text-[13px] text-[#4a4e5c] hover:bg-[#f2ede4] hover:text-[#14161f]"
                    >
                      <Sparkles size={14} />
                      重播开场动画
                    </button>
                    <Link
                      to="/kill-switch"
                      role="menuitem"
                      tabIndex={-1}
                      onClick={closeUserMenu}
                      className="flex items-center gap-2 rounded-[6px] px-3 py-2 text-[13px] text-[#4a4e5c] hover:bg-[#fdf1f0] hover:text-[#9f2a26]"
                    >
                      <FileKey2 size={14} />
                      紧急撤回
                    </Link>
                  </div>

                  <div className="pt-1">
                    <button
                      type="button"
                      role="menuitem"
                      tabIndex={-1}
                      onClick={() => void doLogout()}
                      className="flex w-full items-center gap-2 rounded-[6px] px-3 py-2 text-left text-[13px] text-[#4a4e5c] hover:bg-[#fdf1f0] hover:text-[#9f2a26]"
                    >
                      <LogOut size={14} />
                      退出登录
                    </button>
                  </div>
                </div>
              )}
            </div>
          </div>
        </div>
      </header>

      {/* Main Content Stage */}
      <main ref={mainRef} className="mx-auto w-full max-w-[1120px] px-5 pt-4 pb-[calc(6rem+env(safe-area-inset-bottom))] sm:px-8 sm:pt-7 md:pb-16">
        <Suspense fallback={<Loading />}>
          <Outlet context={{ refreshOverview: refresh, overview, overviewError, applyPulse, checkin, requestCheckin }} />
        </Suspense>
      </main>

      {/* Minimal 4-Room Mobile Bottom Bar (< 768px) — 44px ergonomic touch targets */}
      <nav
        data-mobile-nav
        ref={mobileNavRef}
        aria-label="移动端主导航"
        className="fixed inset-x-0 bottom-0 z-40 bg-[var(--paper,#f9f6f0)]/96 shadow-[0_-9px_20px_-14px_rgb(44_38_28/0.22)] px-3 pt-1.5 pb-[max(0.5rem,env(safe-area-inset-bottom))] backdrop-blur-md md:hidden"
      >
        <div className="mx-auto grid max-w-md grid-cols-4 gap-1">
          {rooms.map((room) => {
            const active = isRoomActive(location.pathname, room);
            const Icon = room.icon;
            return (
              <Link
                key={room.to}
                to={room.to}
                aria-current={active ? "page" : undefined}
                className={cx(
                  "flex min-h-[48px] flex-col items-center justify-center gap-1 rounded-[10px] py-1 text-[12px] transition-colors",
                  active ? "font-semibold text-[var(--color-warm-text)]" : "text-[#646875] hover:text-[#14161f]",
                )}
              >
                <Icon size={18} strokeWidth={active ? 2 : 1.7} />
                <span>{room.label}</span>
              </Link>
            );
          })}
        </div>
      </nav>

      <LeaveGuard />

      <Modal
        open={travelConfirm}
        onClose={() => setTravelConfirm(false)}
        title="结束延期并报平安？"
        description={travelUntil ? "原定延期至 " + formatDate(travelUntil, false) + "。现在报平安会取消延期，重新计算周期。" : "行程状态已变化，请返回核对。"}
      >
        <div className="flex flex-wrap justify-end gap-3">
          <Button data-modal-start variant="secondary" onClick={() => setTravelConfirm(false)}>{travelUntil ? "保留延期" : "返回"}</Button>
          {travelUntil && <Button onClick={() => void submitCheckin()} disabled={!checkin.canSubmit} loading={checkin.pending}>结束延期并报平安</Button>}
        </div>
      </Modal>

      {/* Vault Unlock Modal */}
      <Modal open={unlockOpen} onClose={() => setUnlockOpen(false)} title="开启私密信匣">
        <VaultUnlock
          compact
          onUnlocked={() => {
            setUnlockOpen(false);
            toast("私密信匣已开启");
          }}
        />
      </Modal>

      {/* Re-auth Modal */}
      <Modal
        open={reauthOpen}
        onClose={() => {
          if (!reauthBusy && !reauthPasskeyBusy) settleReauth(false);
        }}
        title="确认这是你本人操作"
        description={
          canPasskeyReauth
            ? "请验证触控ID / 面容ID（或密码），通过后自动继续。"
            : "请再输一次登录密码，通过后自动继续。"
        }
      >
        <div className="space-y-4">
          {canPasskeyReauth && (
            <div className="space-y-3">
              <Button
                type="button"
                size="lg"
                className="w-full"
                loading={reauthPasskeyBusy}
                disabled={reauthBusy}
                onClick={() => void runPasskeyReauthModal()}
              >
                <Fingerprint size={17} />
                使用触控ID / 面容ID 确认
              </Button>
              <div className="relative py-1">
                <div className="h-px bg-[rgba(20,22,31,0.1)]" />
                <span className="absolute left-1/2 top-1/2 -translate-x-1/2 -translate-y-1/2 bg-[#fffefb] px-2.5 text-xs text-[#646875]">
                  或输入登录密码确认
                </span>
              </div>
            </div>
          )}
          <form onSubmit={submitReauthModal} className="space-y-4">
            <Field label="登录密码" required>
              <input
                className="input"
                type="password"
                autoFocus={!canPasskeyReauth}
                required
                autoComplete="current-password"
                value={reauthPwd}
                onChange={(e) => setReauthPwd(e.target.value)}
                placeholder="输入登录密码"
              />
            </Field>
            {reauthErr && <ErrorState message={reauthErr} />}
            <div className="flex justify-end gap-2">
              <Button
                type="button"
                variant="secondary"
                disabled={reauthBusy || reauthPasskeyBusy}
                onClick={() => settleReauth(false)}
              >
                取消
              </Button>
              <Button
                type="submit"
                variant={canPasskeyReauth ? "secondary" : "primary"}
                loading={reauthBusy}
                disabled={reauthPasskeyBusy}
              >
                <KeyRound size={14} />
                确认并继续
              </Button>
            </div>
          </form>
        </div>
      </Modal>

      {cmdOpen && <CommandPalette actions={cmdActions} onClose={() => setCmdOpen(false)} />}
    </div>
  );
}
