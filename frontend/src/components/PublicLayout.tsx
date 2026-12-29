import { useEffect, useState } from "react";
import type { ReactNode } from "react";
import { Link, useLocation } from "react-router-dom";
import { ArrowLeft, Compass, WifiOff } from "lucide-react";
import { detectInAppBrowser } from "../lib/utils";
import { authDestination } from "../lib/authDestination";
import { useAuth } from "./AuthContext";
import { BrandLockup } from "./Brand";

export function PublicLayout({
  children,
  title,
  description,
  showInAppBrowserHint = false,
}: {
  children: ReactNode;
  title: string;
  description?: string;
  showInAppBrowserHint?: boolean;
}) {
  const { profile } = useAuth();
  const returnTo = authDestination(useLocation().state);
  const [offline, setOffline] = useState(() => typeof navigator !== "undefined" && navigator.onLine === false);
  const inAppBrowser = showInAppBrowserHint ? detectInAppBrowser() : null;

  useEffect(() => {
    const onOffline = () => setOffline(true);
    const onOnline = () => setOffline(false);
    window.addEventListener("offline", onOffline);
    window.addEventListener("online", onOnline);
    return () => {
      window.removeEventListener("offline", onOffline);
      window.removeEventListener("online", onOnline);
    };
  }, []);

  return (
    <div className="app-background min-h-screen px-4 pt-[max(1rem,env(safe-area-inset-top))] pb-[max(2rem,env(safe-area-inset-bottom))] sm:px-8 sm:pt-6 lg:py-10">
      <header className="mx-auto mb-5 flex max-w-2xl items-center justify-between sm:mb-8">
        <Link to="/" className="inline-flex items-center transition-opacity hover:opacity-85">
          <BrandLockup size="sm" preset="arch-glow" />
        </Link>
        <Link
          to={profile ? "/" : "/login"}
          state={!profile && returnTo !== "/" ? { from: returnTo } : undefined}
          className="inline-flex min-h-11 items-center gap-1.5 rounded-[8px] border border-[rgba(20,22,31,0.18)] bg-[#fffefb] px-3.5 text-[13px] font-medium text-[#4a4e5c] transition hover:border-[rgba(20,22,31,0.38)] hover:text-[#14161f]"
        >
          <ArrowLeft size={14} />
          {profile ? "返回控制台" : "返回登录"}
        </Link>
      </header>
      <main className="mx-auto max-w-xl space-y-5 page-enter">
        {offline && (
          <div
            role="status"
            className="flex items-start gap-2.5 rounded-[8px] border border-[#eed7be] bg-[#fbf2e8] px-4 py-3 text-xs leading-5 text-[#8c4516]"
          >
            <WifiOff size={15} className="mt-0.5 shrink-0" />
            <div>当前设备处于离线状态。签到与紧急撤回必须连接服务器，请在恢复网络后重试。</div>
          </div>
        )}
        {inAppBrowser && (
          <div className="flex items-start gap-2.5 rounded-[8px] border border-[rgba(20,22,31,0.14)] bg-[#f2ede4] px-4 py-3 text-xs leading-5 text-[#14161f]">
            <Compass size={15} className="mt-0.5 shrink-0 text-[#4a4e5c]" />
            <div>
              检测到当前在<strong>{inAppBrowser}</strong>中打开。若需使用触控ID / 面容ID 一键签到，请在右上角选择
              <strong>「在默认浏览器中打开」</strong>。
            </div>
          </div>
        )}
        <div className="mb-4 text-center">
          <h1 className="font-serif-cn text-[26px] font-medium tracking-[-0.01em] text-[#14161f] sm:text-[28px]">
            {title}
          </h1>
          {description && (
            <p className="mx-auto mt-2 max-w-md text-balance text-sm leading-6 text-[#4a4e5c]">
              {description}
            </p>
          )}
        </div>
        {children}
      </main>
    </div>
  );
}
