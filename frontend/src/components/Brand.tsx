import { createContext, useContext, useEffect, useId, useMemo, useRef, useState } from "react";
import type { ReactNode } from "react";
import { Palette } from "lucide-react";
import { cx } from "../lib/utils";

const ARCH_WHISPERS = [
  "余晖常在，你被认真记得。",
  "愿你永远用不上这封信，只是心里踏实。",
  "把牵挂安放好，然后轻装去生活。",
  "平安是最好的消息。",
  "光门一直亮着，随时欢迎回来。",
] as const;

export type BrandThemeId = "arch-glow" | "afterglow-sky";

export interface BrandThemeSpec {
  id: BrandThemeId;
  name: string;
  shortName: string;
  badge: string;
  desc: string;
}

export const BRAND_THEMES: BrandThemeSpec[] = [
  {
    id: "arch-glow",
    name: "晨光棉纸",
    shortName: "晨光棉纸",
    badge: "默认",
    desc: "暖白纸面",
  },
  {
    id: "afterglow-sky",
    name: "暖杏宣纸",
    shortName: "暖杏宣纸",
    badge: "暖纸",
    desc: "暖杏纸面",
  },
];

const STORAGE_KEY = "afterglow:brand-theme";

function buildFaviconDataURI(): string {
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 120 120"><defs><linearGradient id="tileBg" x1="0" y1="0" x2="0.85" y2="1"><stop offset="0%" stop-color="#FFFFFF"/><stop offset="100%" stop-color="#F6F7FB"/></linearGradient><linearGradient id="twilightArch" x1="0.5" y1="0" x2="0.5" y2="1"><stop offset="0%" stop-color="#3B82F6"/><stop offset="38%" stop-color="#7C6BF5"/><stop offset="72%" stop-color="#F59E0B"/><stop offset="100%" stop-color="#FDA4AF"/></linearGradient><radialGradient id="sunsetCore" cx="50%" cy="88%" r="48%"><stop offset="0%" stop-color="#FFF7ED" stop-opacity="0.95"/><stop offset="46%" stop-color="#FDE68A" stop-opacity="0.58"/><stop offset="100%" stop-color="#F59E0B" stop-opacity="0"/></radialGradient></defs><rect x="1.5" y="1.5" width="117" height="117" rx="27" fill="url(#tileBg)" stroke="#E5E7EB" stroke-width="2.5"/><path d="M35 93 V54 A25 25 0 0 1 85 54 V93 Z" fill="url(#twilightArch)"/><path d="M35 93 V54 A25 25 0 0 1 85 54 V93 Z" fill="url(#sunsetCore)"/><rect x="28" y="93" width="64" height="3.5" rx="1.75" fill="#E2E8F0"/></svg>`;
  return `data:image/svg+xml,${encodeURIComponent(svg)}`;
}

interface BrandContextValue {
  theme: BrandThemeId;
  spec: BrandThemeSpec;
  setTheme: (next: BrandThemeId) => void;
  cycleTheme: () => void;
}

const BrandContext = createContext<BrandContextValue | null>(null);

export function BrandProvider({ children }: { children: ReactNode }) {
  const [theme, setThemeState] = useState<BrandThemeId>(() => {
    try {
      const saved = localStorage.getItem(STORAGE_KEY);
      if (saved === "afterglow-sky" || saved === "arch-glow") return saved;
    } catch {
      // ignore
    }
    return "arch-glow";
  });

  const spec = BRAND_THEMES.find((t) => t.id === theme) ?? BRAND_THEMES[0];

  useEffect(() => {
    document.documentElement.dataset.theme = theme;
    try {
      localStorage.setItem(STORAGE_KEY, theme);
    } catch {
      // ignore
    }
    let link = document.querySelector<HTMLLinkElement>('link[rel="icon"]');
    if (!link) {
      link = document.createElement("link");
      link.rel = "icon";
      link.type = "image/svg+xml";
      document.head.appendChild(link);
    }
    link.href = buildFaviconDataURI();
  }, [theme]);

  const value = useMemo<BrandContextValue>(
    () => ({
      theme,
      spec,
      setTheme: (next: BrandThemeId) => setThemeState(next),
      cycleTheme: () => setThemeState((cur) => (cur === "arch-glow" ? "afterglow-sky" : "arch-glow")),
    }),
    [theme, spec],
  );

  return <BrandContext.Provider value={value}>{children}</BrandContext.Provider>;
}

export function useBrandTheme(): BrandContextValue {
  const ctx = useContext(BrandContext);
  if (!ctx) {
    return {
      theme: "arch-glow",
      spec: BRAND_THEMES[0],
      setTheme: () => undefined,
      cycleTheme: () => undefined,
    };
  }
  return ctx;
}

export function BrandMark({
  size = 32,
  interactive = false,
  className,
}: {
  size?: number;
  preset?: BrandThemeId;
  interactive?: boolean;
  className?: string;
}) {
  const uid = useId().replace(/:/g, "");

  return (
    <svg
      viewBox="0 0 120 120"
      width={size}
      height={size}
      className={cx(
        interactive && "arch-mark-interactive",
        "shrink-0 rounded-[24%] ring-1 ring-[#E5E7EB] shadow-[0_2px_8px_rgba(23,25,35,0.07)]",
        className,
      )}
      aria-hidden="true"
    >
      <defs>
        <linearGradient id={`bgE-${uid}`} x1="0" y1="0" x2="0.85" y2="1">
          <stop offset="0%" stopColor="#FFFFFF" />
          <stop offset="100%" stopColor="#F6F7FB" />
        </linearGradient>
        <linearGradient id={`archE-${uid}`} x1="0.5" y1="0" x2="0.5" y2="1">
          <stop offset="0%" stopColor="#3B82F6" />
          <stop offset="38%" stopColor="#7C6BF5" />
          <stop offset="72%" stopColor="#F59E0B" />
          <stop offset="100%" stopColor="#FDA4AF" />
        </linearGradient>
        <radialGradient id={`sunCoreE-${uid}`} cx="50%" cy="88%" r="48%">
          <stop offset="0%" stopColor="#FFF7ED" stopOpacity="0.95" />
          <stop offset="46%" stopColor="#FDE68A" stopOpacity="0.58" />
          <stop offset="100%" stopColor="#F59E0B" stopOpacity="0" />
        </radialGradient>
      </defs>
      <rect width="120" height="120" rx="28" fill={`url(#bgE-${uid})`} />
      <path d="M35 93 V54 A25 25 0 0 1 85 54 V93 Z" fill={`url(#archE-${uid})`} />
      <path d="M35 93 V54 A25 25 0 0 1 85 54 V93 Z" fill={`url(#sunCoreE-${uid})`} />
      <rect x="28" y="93" width="64" height="3.5" rx="1.75" fill="#E2E8F0" />
    </svg>
  );
}

export function BrandWordmark({
  size = "md",
  className,
}: {
  size?: "sm" | "md" | "lg";
  preset?: BrandThemeId;
  className?: string;
}) {
  return (
    <span
      className={cx(
        "font-brand select-none tracking-[-0.025em] text-[#14161f]",
        size === "sm" && "text-[18px]",
        size === "md" && "text-[20px]",
        size === "lg" && "text-[28px]",
        className,
      )}
    >
      After<span className="glow-text-sky">Glow</span>
    </span>
  );
}

export function BrandLockup({
  size = "md",
  className,
  onEasterEgg,
}: {
  size?: "sm" | "md" | "lg";
  preset?: BrandThemeId;
  className?: string;
  onEasterEgg?: (whisper: string) => void;
}) {
  const markSize = size === "sm" ? 28 : size === "lg" ? 42 : 34;
  const { theme, cycleTheme } = useBrandTheme();
  const holdTimerRef = useRef<number | null>(null);
  const suppressedClickRef = useRef(false);
  const idxRef = useRef(0);
  const [holding, setHolding] = useState(false);
  const [blooming, setBlooming] = useState(false);

  useEffect(() => {
    return () => {
      if (holdTimerRef.current !== null) window.clearTimeout(holdTimerRef.current);
    };
  }, []);

  function clearHold() {
    setHolding(false);
    if (holdTimerRef.current !== null) {
      window.clearTimeout(holdTimerRef.current);
      holdTimerRef.current = null;
    }
  }

  function startHold() {
    if (!onEasterEgg) return;
    clearHold();
    suppressedClickRef.current = false;
    setHolding(true);
    holdTimerRef.current = window.setTimeout(() => {
      holdTimerRef.current = null;
      suppressedClickRef.current = true;
      setHolding(false);
      cycleTheme();
      const nextPaper = theme === "arch-glow" ? "已换暖杏宣纸" : "已回晨光棉纸";
      const msg = ARCH_WHISPERS[idxRef.current % ARCH_WHISPERS.length];
      idxRef.current += 1;
      setBlooming(false);
      window.requestAnimationFrame(() => setBlooming(true));
      window.setTimeout(() => setBlooming(false), 820);
      onEasterEgg(`${msg}（${nextPaper}）`);
    }, 1100);
  }

  function handleClickCapture(event: React.MouseEvent) {
    if (suppressedClickRef.current) {
      event.preventDefault();
      event.stopPropagation();
      suppressedClickRef.current = false;
    }
  }

  return (
    <span
      className={cx(
        "inline-flex items-center gap-2.5",
        onEasterEgg && "group cursor-pointer select-none",
        className,
      )}
      title={onEasterEgg ? "长按 1 秒可轻换纸色" : undefined}
      onPointerDown={onEasterEgg ? startHold : undefined}
      onPointerUp={onEasterEgg ? clearHold : undefined}
      onPointerCancel={onEasterEgg ? clearHold : undefined}
      onPointerLeave={onEasterEgg ? clearHold : undefined}
      onClickCapture={onEasterEgg ? handleClickCapture : undefined}
    >
      <BrandMark
        size={markSize}
        interactive={Boolean(onEasterEgg)}
        className={cx(
          blooming && "arch-easter-bloom",
          holding && "scale-[0.95] ring-[#c86d2d]/60 transition-transform duration-700",
        )}
      />
      <BrandWordmark size={size} />
    </span>
  );
}

export function ThemeSwitcher({ compact = false }: { compact?: boolean }) {
  const { theme, spec, setTheme, cycleTheme } = useBrandTheme();
  if (compact) {
    return (
      <button
        type="button"
        onClick={cycleTheme}
        title={`当前界面色调：${spec.name}（点击切换）`}
        className="inline-flex h-9 items-center gap-1.5 rounded-[8px] border border-[rgba(20,22,31,0.16)] bg-[#fffefb] px-3 text-xs font-medium text-[#4a4e5c] transition hover:border-[rgba(20,22,31,0.34)] hover:text-[#14161f]"
      >
        <Palette size={13} className="text-[#14161f]" />
        <span className="hidden md:inline">{spec.shortName}</span>
      </button>
    );
  }
  return (
    <div className="grid gap-3 sm:grid-cols-2">
      {BRAND_THEMES.map((item) => {
        const active = item.id === theme;
        return (
          <button
            key={item.id}
            type="button"
            onClick={() => setTheme(item.id)}
            className={cx(
              "flex flex-col gap-2.5 rounded-[10px] border p-4 text-left transition",
              active
                ? "border-[#14161f] bg-[#f9f6f0]"
                : "border-[rgba(20,22,31,0.11)] bg-[#fffefb] hover:border-[rgba(20,22,31,0.26)]",
            )}
          >
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-2.5">
                <BrandMark size={28} preset={item.id} />
                <div>
                  <div className="text-sm font-medium text-[#14161f]">{item.shortName}</div>
                  <div className="flex items-center gap-1.5 pt-0.5">
                    <span
                      className="h-2.5 w-2.5 rounded-full border border-[rgba(20,22,31,0.18)]"
                      style={{ background: item.id === "arch-glow" ? "#F9F6F0" : "#F6F2EA" }}
                    />
                    <span className="h-2.5 w-2.5 rounded-full bg-[#14161f]" />
                    <span className="h-2.5 w-2.5 rounded-full bg-[#c86d2d]" />
                  </div>
                </div>
              </div>
              <span
                className={cx(
                  "rounded-[5px] px-2 py-0.5 text-[11px] font-medium",
                  active ? "bg-[#14161f] text-white" : "bg-[#f2ede4] text-[#4a4e5c]",
                )}
              >
                {active ? "当前使用" : item.badge}
              </span>
            </div>
            <div className="text-xs leading-5 text-[#4a4e5c]">{item.desc}</div>
          </button>
        );
      })}
    </div>
  );
}
