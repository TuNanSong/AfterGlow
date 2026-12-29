import { useCallback, useId, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { BrandMark, BrandWordmark } from "./Brand";
import { Button } from "./ui";
import "./welcome.css";

const STORAGE_KEY = "afterglow:prologue-v4-seen";
export const REPLAY_PROLOGUE_EVENT = "afterglow:replay-prologue";
const FOCUSABLE_SELECTOR =
  'a[href], button:not([disabled]), textarea:not([disabled]), input:not([disabled]), select:not([disabled]), [tabindex]:not([tabindex="-1"])';

export function hasSeenWelcomePrologue(): boolean {
  try {
    return localStorage.getItem(STORAGE_KEY) === "1";
  } catch {
    return true;
  }
}

export function markWelcomePrologueSeen(): void {
  try {
    localStorage.setItem(STORAGE_KEY, "1");
  } catch {
    // ignore storage errors
  }
}

export function replayWelcomePrologue(): void {
  if (typeof window !== "undefined") {
    window.dispatchEvent(new CustomEvent(REPLAY_PROLOGUE_EVENT));
  }
}

export function WelcomePrologue({
  open,
  replay,
  onClose,
}: {
  open: boolean;
  replay: boolean;
  onClose: () => void;
}) {
  const uid = useId().replace(/:/g, "");
  const dialogRef = useRef<HTMLDivElement | null>(null);
  const ctaRef = useRef<HTMLButtonElement | null>(null);
  const previousFocusRef = useRef<HTMLElement | null>(null);
  const exitTimerRef = useRef<number | null>(null);
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;

  const [exiting, setExiting] = useState(false);
  const exitingRef = useRef(false);

  const dismiss = useCallback(() => {
    if (exitingRef.current) return;
    exitingRef.current = true;
    markWelcomePrologueSeen();
    const prefersReduced =
      typeof window !== "undefined" &&
      window.matchMedia &&
      window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (prefersReduced) {
      exitingRef.current = false;
      onCloseRef.current();
      return;
    }
    setExiting(true);
    if (exitTimerRef.current !== null) window.clearTimeout(exitTimerRef.current);
    exitTimerRef.current = window.setTimeout(() => {
      exitTimerRef.current = null;
      exitingRef.current = false;
      setExiting(false);
      onCloseRef.current();
    }, 190);
  }, []);

  useLayoutEffect(() => {
    if (!open) {
      exitingRef.current = false;
      setExiting(false);
      return;
    }
    previousFocusRef.current =
      document.activeElement instanceof HTMLElement ? document.activeElement : null;
    const appRoot = document.getElementById("root");
    const previousInert = appRoot?.inert ?? false;
    if (appRoot) appRoot.inert = true;
    const prevOverflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";

    dialogRef.current?.focus({ preventScroll: true });

    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape" || (event.key === "Enter" && document.activeElement === dialogRef.current)) {
        event.preventDefault();
        event.stopPropagation();
        dismiss();
        return;
      }
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
        event.preventDefault();
        event.stopPropagation();
        return;
      }
      if (event.key !== "Tab") return;
      const container = dialogRef.current;
      if (!container) return;
      const focusables = Array.from(
        container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR),
      ).filter((el) => el.offsetParent !== null || el.getClientRects().length > 0);
      if (focusables.length === 0) {
        event.preventDefault();
        container.focus();
        return;
      }
      const first = focusables[0];
      const last = focusables[focusables.length - 1];
      const active = document.activeElement;
      if (active === container) {
        event.preventDefault();
        (event.shiftKey ? last : ctaRef.current ?? first).focus();
        return;
      }
      if (event.shiftKey) {
        if (active === first || !container.contains(active)) {
          event.preventDefault();
          last.focus();
        }
      } else if (active === last || !container.contains(active)) {
        event.preventDefault();
        first.focus();
      }
    };

    window.addEventListener("keydown", onKeyDown, true);
    return () => {
      if (exitTimerRef.current !== null) window.clearTimeout(exitTimerRef.current);
      exitTimerRef.current = null;
      if (appRoot) appRoot.inert = previousInert;
      document.body.style.overflow = prevOverflow;
      window.removeEventListener("keydown", onKeyDown, true);
      const prevEl = previousFocusRef.current;
      if (prevEl && document.contains(prevEl)) prevEl.focus({ preventScroll: true });
    };
  }, [open, dismiss]);

  if (!open || typeof document === "undefined") return null;

  return createPortal(
    <div
      ref={dialogRef}
      tabIndex={-1}
      role="dialog"
      aria-modal="true"
      aria-labelledby="welcome-prologue-title"
      aria-describedby="welcome-prologue-description"
      className="ag-welcome"
      data-leaving={exiting || undefined}
    >
      {/* Whisper-quiet ambient radiance echoing the exact logo hues */}
      <div
        aria-hidden="true"
        className="opening-core-bloom pointer-events-none fixed inset-0"
        style={{
          background:
            "radial-gradient(ellipse 46% 36% at 50% 34%, rgba(124, 107, 245, 0.085) 0%, rgba(59, 130, 246, 0.04) 48%, transparent 74%), radial-gradient(ellipse 42% 30% at 50% 44%, rgba(245, 158, 11, 0.095) 0%, rgba(253, 164, 175, 0.065) 45%, transparent 72%)",
        }}
      />

      <div className="welcome-masthead">
        <BrandMark size={26} />
        <BrandWordmark size="sm" />
      </div>
      <div className="welcome-body">
        {/* Refined Architectural Light Arch — razor-sharp vector edge, firmly grounded on sill */}
        <div
          className="relative flex w-full flex-col items-center transition-transform duration-[480ms] ease-[cubic-bezier(0.22,1,0.36,1)]"
          style={{ transform: exiting ? "translateY(-10px) scale(1.045)" : "translateY(0) scale(1)" }}
        >
          {/* Pure SVG clipped arch: zero subpixel bleed, silky 6-stop dawn gradient, draw-on contour that fades out cleanly */}
          <div className="relative z-10 h-[104px] w-[82px] sm:h-[126px] sm:w-[98px]">
            <svg
              viewBox="0 0 98 126"
              shapeRendering="geometricPrecision"
              className="block h-full w-full overflow-visible"
              aria-hidden="true"
            >
              <defs>
                <clipPath id={`prologueClip-${uid}`}>
                  <path d="M1 126 V49 A48 48 0 0 1 97 49 V126 Z" />
                </clipPath>
                {/* Smooth 6-stop dawn gradient eliminating violet→amber grey band & top-edge overflow */}
                <linearGradient id={`prologueArch-${uid}`} x1="0.5" y1="0" x2="0.5" y2="1">
                  <stop offset="0%" stopColor="#6993F5" />
                  <stop offset="22%" stopColor="#7C7BF6" />
                  <stop offset="44%" stopColor="#A57EF0" />
                  <stop offset="62%" stopColor="#E49AA5" />
                  <stop offset="80%" stopColor="#F7B04C" />
                  <stop offset="100%" stopColor="#FDB9AC" />
                </linearGradient>
                <radialGradient id={`prologueCore-${uid}`} cx="50%" cy="90%" r="54%">
                  <stop offset="0%" stopColor="#FFFDF5" stopOpacity="0.92" />
                  <stop offset="48%" stopColor="#FDE7A2" stopOpacity="0.50" />
                  <stop offset="100%" stopColor="#F7B04C" stopOpacity="0" />
                </radialGradient>
                {/* Architectural contour line gradient matching exact dawn palette */}
                <linearGradient id={`prologueTrace-${uid}`} x1="0.5" y1="0" x2="0.5" y2="1">
                  <stop offset="0%" stopColor="#6993F5" />
                  <stop offset="50%" stopColor="#A57EF0" />
                  <stop offset="100%" stopColor="#F5A64B" />
                </linearGradient>
              </defs>

              {/* Masked interior: subtle porcelain base + light rising cleanly from bottom sill upward */}
              <g clipPath={`url(#prologueClip-${uid})`}>
                <rect x="0" y="0" width="98" height="126" fill="#FFFFFF" opacity="0.55" />
                <g className="opening-light-rise" style={{ transformBox: "fill-box" }}>
                  <rect x="0" y="0" width="98" height="126" fill={`url(#prologueArch-${uid})`} />
                  <rect
                    x="0"
                    y="0"
                    width="98"
                    height="126"
                    fill={`url(#prologueCore-${uid})`}
                    className="opening-sun-rise"
                  />
                </g>
              </g>

              {/* Crisp 1px outline draws up both sides around the crown, then gently fades away so settled edge stays razor-sharp */}
              <path
                d="M1.5 126 V49 A47.5 47.5 0 0 1 96.5 49 V126"
                fill="none"
                stroke={`url(#prologueTrace-${uid})`}
                strokeWidth="1.2"
                strokeLinecap="round"
                className="opening-arch-stroke"
              />
            </svg>
          </div>

          {/* Single seamless horizon hairline flush with arch bottom (zero notch/step) */}
          <div
            aria-hidden="true"
            className="opening-horizon-draw relative z-20 h-px w-[min(360px,68vw)]"
            style={{
              background:
                "linear-gradient(90deg, transparent 0%, rgba(20, 22, 31, 0.14) 24%, rgba(20, 22, 31, 0.22) 50%, rgba(20, 22, 31, 0.14) 76%, transparent 100%)",
            }}
          />
        </div>

        <h1 id="welcome-prologue-title" className="font-serif-cn">见字如面</h1>
        <p id="welcome-prologue-description">把信件、照片和清单，托付给你信任的人。</p>
        <div className="welcome-actions">
          <Button ref={ctaRef} type="button" size="lg" onClick={dismiss}>
            {replay ? "返回原页" : "进入信札"}
          </Button>
          <a
            href="/practice"
            onClick={(event) => {
              if (exitingRef.current) { event.preventDefault(); return; }
              markWelcomePrologueSeen();
              onCloseRef.current();
            }}
          >
            拆开样信
          </a>
        </div>
      </div>
    </div>,
    document.body,
  );
}
