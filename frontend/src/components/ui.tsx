import { cloneElement, isValidElement, useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import type { ButtonHTMLAttributes, HTMLAttributes, InputHTMLAttributes, ReactElement, ReactNode, Ref } from "react";
import { AlertCircle, Check, ChevronDown, Copy, Inbox, LoaderCircle, X } from "lucide-react";
import { copyText, cx } from "../lib/utils";

/* Unified 8px Architectural Button Family — matches 8px inputs and 10px sheets */
export function Button({
  className,
  variant = "primary",
  size = "md",
  type = "button",
  loading,
  children,
  disabled,
  ref,
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & {
  variant?: "primary" | "secondary" | "ghost" | "danger" | "success";
  size?: "sm" | "md" | "lg";
  loading?: boolean;
  ref?: Ref<HTMLButtonElement>;
}) {
  return (
    <button
      ref={ref}
      type={type}
      className={cx(
        "ag-control inline-flex max-w-full min-w-0 items-center justify-center gap-2 rounded-[var(--radius-control)] font-medium text-center leading-snug transition-[transform,background-color,border-color,box-shadow,color] duration-150 ease-out outline-none focus-visible:ring-2 focus-visible:ring-[#14161f]/65 focus-visible:ring-offset-2 focus-visible:ring-offset-[var(--paper,#f9f6f0)] motion-safe:active:scale-[0.98] disabled:pointer-events-none [overflow-wrap:anywhere] [&>svg]:shrink-0",
        size === "sm"
          ? "min-h-11 px-3.5 py-2 text-[13px] sm:min-h-9"
          : size === "lg"
            ? "min-h-12 px-6 py-3 text-[15px]"
            : "min-h-11 px-4 py-2.5 text-[14px]",
        variant === "primary" &&
          "bg-[#14161f] text-white shadow-[var(--shadow-cta)] hover:bg-[#262a3a] disabled:border disabled:border-[rgba(20,22,31,0.12)] disabled:bg-[#ede8de] disabled:text-[#646875] disabled:shadow-none",
        variant === "secondary" &&
          "border border-[rgba(20,22,31,0.2)] bg-[var(--paper-sheet,#fffefb)] text-[#14161f] hover:border-[rgba(20,22,31,0.42)] hover:bg-[#f2ede4]/65 disabled:border-[rgba(20,22,31,0.1)] disabled:bg-[#f2ede4]/60 disabled:text-[#646875]",
        variant === "ghost" &&
          "text-[#4a4e5c] hover:bg-[rgba(20,22,31,0.05)] hover:text-[#14161f] disabled:text-[#646875]/70",
        variant === "danger" &&
          "bg-[#9f2a26] text-white hover:bg-[#85211e] disabled:bg-[#e9d5d4] disabled:text-[#8c4a47]",
        variant === "success" &&
          "bg-[#1e5f42] text-white hover:bg-[#174d35] disabled:bg-[#d7e5dd] disabled:text-[#4e6f5f]",
        className,
      )}
      aria-busy={loading || undefined}
      disabled={disabled || loading}
      {...props}
    >
      {loading && <LoaderCircle size={15} className="animate-spin" />}
      {children}
    </button>
  );
}

export function IconInput({
  leading,
  trailing,
  className,
  inputClassName,
  ...props
}: InputHTMLAttributes<HTMLInputElement> & {
  leading?: ReactNode;
  trailing?: ReactNode;
  inputClassName?: string;
}) {
  return (
    <div className={cx("input-box", className)}>
      {leading && <span className="shrink-0 text-[#646875]">{leading}</span>}
      <input className={inputClassName} {...props} />
      {trailing && <span className="shrink-0">{trailing}</span>}
    </div>
  );
}

export function Card({ className, children, ...props }: HTMLAttributes<HTMLDivElement>) {
  return (
    <div className={cx("card min-w-0 p-5 sm:p-6", className)} {...props}>
      {children}
    </div>
  );
}

/* Calm dot + pure text indicator — replaces noisy stacked bordered badges */
export function StatusDot({
  children,
  tone = "neutral",
  className,
}: {
  children: ReactNode;
  tone?: "green" | "amber" | "red" | "neutral" | "ink";
  className?: string;
}) {
  return (
    <span
      className={cx(
        "inline-flex items-start gap-1.5 text-[12px] leading-4",
        tone === "green" && "text-[#1e5f42]",
        tone === "amber" && "text-[#8c4516]",
        tone === "red" && "text-[#9f2a26]",
        tone === "ink" && "text-[#14161f]",
        tone === "neutral" && "text-[#646875]",
        className,
      )}
    >
      <span
        aria-hidden="true"
        className={cx(
          "mt-[5px] h-1.5 w-1.5 shrink-0 rounded-full",
          tone === "green" && "bg-[#1e5f42]",
          tone === "amber" && "bg-[#c86d2d]",
          tone === "red" && "bg-[#9f2a26]",
          tone === "ink" && "bg-[#14161f]",
          tone === "neutral" && "bg-[#646875]/70",
        )}
      />
      <span className="min-w-0 break-words">{children}</span>
    </span>
  );
}

/* Crisp Editorial Micro-Stamps (5px radius, muted paper tones, zero neon blue) */
export function Badge({
  children,
  tone = "neutral",
  className,
}: {
  children: ReactNode;
  tone?: "green" | "amber" | "red" | "neutral" | "ink" | "blue";
  className?: string;
}) {
  return (
    <span
      className={cx(
        "inline-flex items-center gap-1.5 rounded-[5px] border px-2 py-0.5 text-[11.5px] font-medium leading-4 whitespace-nowrap",
        tone === "green" && "border-[#bddfce] bg-[#edf6f1] text-[#1e5f42]",
        tone === "amber" && "border-[#eed7be] bg-[#fbf2e8] text-[#8c4516]",
        tone === "red" && "border-[#efc7c5] bg-[#fdf1f0] text-[#9f2a26]",
        (tone === "ink" || tone === "blue") && "border-[rgba(20,22,31,0.16)] bg-[#f2ede4] text-[#14161f]",
        tone === "neutral" && "border-[rgba(20,22,31,0.12)] bg-[#f4f0e8] text-[#4a4e5c]",
        className,
      )}
    >
      {children}
    </span>
  );
}

export function Field({
  label,
  hint,
  required,
  children,
  className,
}: {
  label: string;
  hint?: string;
  required?: boolean;
  children: ReactNode;
  className?: string;
}) {
  const autoId = useId();
  const hintId = `${autoId}-hint`;
  let controlId: string | undefined;
  let renderedChild = children;

  if (isValidElement(children)) {
    const el = children as ReactElement<{ id?: string; "aria-describedby"?: string }>;
    const tag = typeof el.type === "string" ? el.type : "";
    const isDirectControl = tag === "input" || tag === "textarea" || tag === "select" || el.type === IconInput;
    if (isDirectControl) {
      controlId = el.props.id ?? autoId;
      const existingDesc = el.props["aria-describedby"];
      const describedBy = hint ? (existingDesc ? `${existingDesc} ${hintId}` : hintId) : existingDesc;
      renderedChild = cloneElement(el, {
        id: controlId,
        ...(describedBy ? { "aria-describedby": describedBy } : {}),
      });
    }
  }

  return (
    <div className={cx("space-y-1.5", className)}>
      {controlId ? (
        <label htmlFor={controlId} className="block text-[13px] font-medium leading-5 text-[#14161f]">
          {label}
          {required && <span className="ml-0.5 text-[#9f2a26]">*</span>}
        </label>
      ) : (
        <div className="text-[13px] font-medium leading-5 text-[#14161f]">
          {label}
          {required && <span className="ml-0.5 text-[#9f2a26]">*</span>}
        </div>
      )}
      {renderedChild}
      {hint && (
        <p id={hintId} className="text-xs leading-5 text-[#646875]">
          {hint}
        </p>
      )}
    </div>
  );
}

/* Unified accessible disclosure — replaces mixed native triangles and icon-less summaries */
export function Disclosure({
  summary,
  meta,
  children,
  defaultOpen = false,
  open,
  onOpenChange,
  id,
  className,
  summaryClassName,
}: {
  summary: ReactNode;
  meta?: ReactNode;
  children: ReactNode;
  defaultOpen?: boolean;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  id?: string;
  className?: string;
  summaryClassName?: string;
}) {
  const guide = className?.split(/\s+/).includes("ag-guide");
  return (
    <details
      id={id}
      open={open ?? defaultOpen}
      onToggle={onOpenChange ? (event) => onOpenChange(event.currentTarget.open) : undefined}
      className={cx("group/disclosure", className)}
    >
      <summary
        className={cx(
          "flex cursor-pointer list-none items-center justify-between gap-3 font-medium transition hover:text-[#14161f] [&::-webkit-details-marker]:hidden",
          !guide && "min-h-[40px] text-xs text-[#4a4e5c]",
          summaryClassName,
        )}
      >
        <span className="inline-flex min-w-0 items-center gap-2">{summary}</span>
        <span className="inline-flex shrink-0 items-center gap-2">
          {meta}
          <ChevronDown
            size={15}
            aria-hidden="true"
            className="text-[#646875] transition-transform duration-150 group-open/disclosure:rotate-180"
          />
        </span>
      </summary>
      <div className="disclosure-body">{children}</div>
    </details>
  );
}

export function FieldGroup({
  label,
  hint,
  required,
  children,
  className,
}: {
  label: string;
  hint?: string;
  required?: boolean;
  children: ReactNode;
  className?: string;
}) {
  const labelId = useId();
  return (
    <div role="group" aria-labelledby={labelId} className={cx("space-y-1.5", className)}>
      <div className="flex flex-wrap items-baseline justify-between gap-2 text-[13px] font-medium leading-5 text-[#14161f]">
        <span id={labelId}>
          {label}
          {required && <span className="ml-0.5 text-[#9f2a26]">*</span>}
        </span>
        {hint && <span className="text-xs font-normal text-[#646875]">{hint}</span>}
      </div>
      {children}
    </div>
  );
}

/* Clean Editorial Header — optional quiet summary line replaces boxed KPI walls */
export function PageHeader({
  eyebrow,
  title,
  description,
  summary,
  actions,
}: {
  eyebrow?: string;
  title: string;
  description?: string;
  summary?: ReactNode;
  actions?: ReactNode;
}) {
  return (
    <div className="ag-page-header mb-6 flex flex-wrap items-start justify-between gap-x-5 gap-y-3">
      <div className="min-w-0">
        {eyebrow && (
          <div className="mb-1.5 text-[11px] font-medium tracking-[0.14em] text-[#8c4516]">
            {eyebrow}
          </div>
        )}
        <h1 className="font-serif-cn flex min-h-11 items-center text-[26px] font-medium leading-[1.3] tracking-[-0.015em] text-[var(--color-ink)] sm:text-[32px]">
          {title}
        </h1>
        {description && (
          <p className="mt-2 max-w-xl text-[13.5px] leading-6 text-[#4a4e5c]">
            {description}
          </p>
        )}
        {summary && (
          <div className="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-[13px] leading-5 text-[var(--color-ink-muted)] empty:hidden">
            {summary}
          </div>
        )}
      </div>
      {actions && <div className="ag-page-actions flex min-h-11 min-w-0 max-w-full flex-wrap items-center gap-2">{actions}</div>}
    </div>
  );
}

export function SectionTitle({
  kicker,
  title,
  description,
  action,
}: {
  kicker?: string;
  title: string;
  description?: string;
  action?: ReactNode;
}) {
  return (
    <div className="mb-4 flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
      <div className="min-w-0">
        {kicker && (
          <div className="mb-1 text-[11px] tracking-[0.14em] text-[#646875]">{kicker}</div>
        )}
        <h2 className="font-serif-cn text-[18px] font-medium leading-6 text-[#14161f]">{title}</h2>
        {description && <p className="mt-1 max-w-xl text-xs leading-5 text-[#646875]">{description}</p>}
      </div>
      {action && <div className="flex flex-wrap items-center gap-2 sm:shrink-0">{action}</div>}
    </div>
  );
}

const FOCUSABLE_SELECTOR =
  'a[href], button:not([disabled]), textarea:not([disabled]), input:not([disabled]), select:not([disabled]), [tabindex]:not([tabindex="-1"])';

const openModalStack: symbol[] = [];
let savedBodyOverflow: string | null = null;

export function hasOpenModals(): boolean {
  return openModalStack.length > 0;
}

export function Modal({
  open,
  onClose,
  title,
  description,
  footer,
  children,
  wide = false,
  medium = false,
  dismissible = true,
  headless = false,
}: {
  open: boolean;
  onClose: () => void;
  title: string;
  description?: ReactNode;
  footer?: ReactNode;
  children: ReactNode;
  wide?: boolean;
  medium?: boolean;
  dismissible?: boolean;
  headless?: boolean;
}) {
  const titleId = useId();
  const descriptionId = useId();
  const panelRef = useRef<HTMLDivElement | null>(null);
  const previousFocusRef = useRef<HTMLElement | null>(null);
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;
  const dismissibleRef = useRef(dismissible);
  dismissibleRef.current = dismissible;

  // Async previews can mount between keyboard events. Register before
  // the first paint, so Escape and Tab also work on the very first frame.
  useLayoutEffect(() => {
    if (!open) return;
    const modalToken = Symbol("afterglow-modal");
    previousFocusRef.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    if (openModalStack.length === 0) {
      savedBodyOverflow = document.body.style.overflow;
      document.body.style.overflow = "hidden";
    }
    openModalStack.push(modalToken);
    window.dispatchEvent(new Event("afterglow:modal-open"));

    const isTopModal = () => openModalStack[openModalStack.length - 1] === modalToken;

    const frameId = window.requestAnimationFrame(() => {
      const panel = panelRef.current;
      if (!panel || !isTopModal()) return;
      if (panel.contains(document.activeElement)) return;
      const bodyEl = panel.querySelector<HTMLElement>(".print-modal-body");
      const firstBodyFocusable = bodyEl?.querySelector<HTMLElement>(FOCUSABLE_SELECTOR);
      const firstFocusable = bodyEl?.querySelector<HTMLElement>("[data-modal-start]") ?? firstBodyFocusable ?? panel.querySelector<HTMLElement>(FOCUSABLE_SELECTOR);
      (firstFocusable ?? panel).focus();
    });

    const listener = (event: KeyboardEvent) => {
      if (!isTopModal() || event.isComposing || event.defaultPrevented) return;
      if (event.key === "Escape") {
        event.stopPropagation();
        if (dismissibleRef.current) {
          onCloseRef.current();
        }
        return;
      }
      if (event.key !== "Tab") return;
      const panel = panelRef.current;
      if (!panel) return;
      const focusables = Array.from(panel.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
        (el) => el.offsetParent !== null || el.getClientRects().length > 0,
      );
      if (focusables.length === 0) {
        event.preventDefault();
        panel.focus();
        return;
      }
      const first = focusables[0];
      const last = focusables[focusables.length - 1];
      const active = document.activeElement;
      if (event.shiftKey) {
        if (active === first || !panel.contains(active)) {
          event.preventDefault();
          last.focus();
        }
      } else if (active === last || !panel.contains(active)) {
        event.preventDefault();
        first.focus();
      }
    };

    document.addEventListener("keydown", listener);
    return () => {
      window.cancelAnimationFrame(frameId);
      document.removeEventListener("keydown", listener);
      const idx = openModalStack.lastIndexOf(modalToken);
      if (idx !== -1) openModalStack.splice(idx, 1);
      if (openModalStack.length === 0 && savedBodyOverflow !== null) {
        document.body.style.overflow = savedBodyOverflow;
        savedBodyOverflow = null;
      }
      const prevEl = previousFocusRef.current;
      if (prevEl && document.contains(prevEl)) {
        prevEl.focus({ preventScroll: true });
      }
    };
  }, [open]);

  if (!open || typeof document === "undefined") return null;
  return createPortal(
    <div
      className="print-modal-backdrop backdrop-enter fixed inset-0 z-[80] flex items-end justify-center bg-[#14161f]/32 p-0 backdrop-blur-[5px] sm:items-center sm:p-6"
      onMouseDown={(event) => {
        if (dismissible && event.target === event.currentTarget) onClose();
      }}
    >
      <div
        ref={panelRef}
        tabIndex={-1}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        aria-describedby={description ? descriptionId : undefined}
        className={cx(
          "print-modal-panel modal-enter flex max-h-[92dvh] w-full flex-col overflow-hidden rounded-t-[var(--radius-sheet)] bg-[var(--paper-sheet)] shadow-[0_32px_80px_-24px_rgba(20,22,31,0.26)] outline-none sm:max-h-[calc(100dvh-3rem)] sm:rounded-[var(--radius-panel)]",
          wide ? "sm:max-w-3xl" : medium ? "sm:max-w-xl" : headless ? "sm:max-w-lg" : "sm:max-w-md",
        )}
      >
        <div className="no-print flex justify-center pt-2.5 sm:hidden" aria-hidden="true">
          <span className="h-1 w-10 rounded-full bg-[rgba(20,22,31,0.16)]" />
        </div>
        {headless ? (
          <h2 id={titleId} className="sr-only">{title}</h2>
        ) : (
          <div className="no-print flex shrink-0 items-center justify-between gap-4 bg-[var(--paper-sheet,#fffefb)] px-5 pb-2 pt-4 sm:px-6">
            <div className="min-w-0">
              <h2 id={titleId} className="font-serif-cn text-[18px] font-medium text-[#14161f] [overflow-wrap:anywhere]">
                {title}
              </h2>
              {description && (
                <p id={descriptionId} className="mt-0.5 text-xs leading-5 text-[#646875] [overflow-wrap:anywhere]">
                  {description}
                </p>
              )}
            </div>
            {dismissible && (
              <button
                type="button"
                onClick={onClose}
                className="press-feedback flex h-11 w-11 shrink-0 items-center justify-center rounded-[8px] text-[#646875] hover:bg-[#f2ede4] hover:text-[#14161f] sm:h-9 sm:w-9"
                aria-label="关闭"
              >
                <X size={18} />
              </button>
            )}
          </div>
        )}
        <div
          className={cx(
            "print-modal-body scrollbar-thin min-h-0 flex-1 overflow-y-auto overscroll-contain pb-[max(1.25rem,env(safe-area-inset-bottom))]",
            headless ? "p-0" : "px-5 pt-3 sm:px-6",
          )}
        >
          {children}
        </div>
        {footer && (
          <div className="no-print shrink-0 bg-[var(--paper,#f9f6f0)] px-5 py-3.5 pb-[max(0.875rem,env(safe-area-inset-bottom))] sm:px-6 sm:py-4">
            {footer}
          </div>
        )}
      </div>
    </div>,
    document.body,
  );
}

export function Loading({ label = "加载中…" }: { label?: string }) {
  return (
    <div className="flex min-h-36 items-center justify-center gap-2.5 text-sm text-[#646875]">
      <LoaderCircle size={16} className="animate-spin text-[#14161f]" />
      {label}
    </div>
  );
}

export function ErrorState({ message, retry }: { message: string; retry?: () => void }) {
  return (
    <div
      role="alert"
      aria-live="assertive"
      className="flex items-start gap-3 rounded-[8px] border border-[#efc7c5] bg-[#fdf1f0] px-4 py-3 text-sm text-[#9f2a26]"
    >
      <AlertCircle size={17} className="mt-0.5 shrink-0" />
      <div className="flex-1 leading-6">{message}</div>
      {retry && (
        <Button size="sm" variant="secondary" onClick={retry}>
          重试
        </Button>
      )}
    </div>
  );
}

export function EmptyState({
  title,
  description,
  action,
  icon,
}: {
  title: string;
  description?: string;
  action?: ReactNode;
  icon?: ReactNode;
}) {
  return (
    <div className="flex flex-col items-center px-6 py-12 text-center">
      <div className="mb-3.5 text-[#646875]">{icon ?? <Inbox size={22} />}</div>
      <h3 className="font-serif-cn text-[16px] font-medium text-[#14161f]">{title}</h3>
      {description && <p className="mt-1.5 max-w-sm text-xs leading-6 text-[#646875]">{description}</p>}
      {action && <div className="mt-5">{action}</div>}
    </div>
  );
}

export function SecretDisplay({
  value,
  label,
  onCopy,
  className,
}: {
  value: string;
  label?: string;
  onCopy?: () => void;
  className?: string;
}) {
  const [copied, setCopied] = useState(false);
  const [copyFailed, setCopyFailed] = useState(false);
  const timerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    };
  }, []);

  return (
    <div className={cx("rounded-[8px] border border-dashed border-[rgba(20,22,31,0.22)] bg-[#f9f6f0] px-4 py-3", className)}>
      {label ? (
        <>
          <div className="mb-2 flex items-center justify-between gap-2">
            <div className="min-w-0 text-xs font-medium text-[#4a4e5c]">{label}</div>
            <Button
              type="button"
              size="sm"
              variant="secondary"
              className="no-print h-7 shrink-0 px-2.5 text-xs"
              onClick={async () => {
                if (timerRef.current !== null) window.clearTimeout(timerRef.current);
                try {
                  await copyText(value);
                  setCopyFailed(false);
                  setCopied(true);
                  onCopy?.();
                  timerRef.current = window.setTimeout(() => setCopied(false), 1800);
                } catch {
                  setCopyFailed(true);
                  timerRef.current = window.setTimeout(() => setCopyFailed(false), 2400);
                }
              }}
              aria-label={copied ? "已复制" : copyFailed ? "请手动复制" : "复制"}
            >
              {copied ? <Check size={13} className="text-[#1e5f42]" /> : <Copy size={13} />}
              {copied ? "已复制" : copyFailed ? "请手动复制" : "复制"}
            </Button>
          </div>
          <code className="mono block whitespace-pre-wrap break-all text-[12.5px] leading-5 text-[#14161f]">{value}</code>
        </>
      ) : (
        <div className="flex items-center gap-3">
          <code className="mono min-w-0 flex-1 whitespace-pre-wrap break-all text-[12.5px] leading-5 text-[#14161f]">{value}</code>
          <Button
            type="button"
            size="sm"
            variant="secondary"
            className="no-print shrink-0"
            onClick={async () => {
              if (timerRef.current !== null) window.clearTimeout(timerRef.current);
              try {
                await copyText(value);
                setCopyFailed(false);
                setCopied(true);
                onCopy?.();
                timerRef.current = window.setTimeout(() => setCopied(false), 1800);
              } catch {
                setCopyFailed(true);
                timerRef.current = window.setTimeout(() => setCopyFailed(false), 2400);
              }
            }}
            aria-label={copied ? "已复制" : copyFailed ? "请手动复制" : "复制"}
          >
            {copied ? <Check size={14} className="text-[#1e5f42]" /> : <Copy size={14} />}
            {copied ? "已复制" : copyFailed ? "请手动复制" : "复制"}
          </Button>
        </div>
      )}
    </div>
  );
}

export function StatCard({
  icon,
  label,
  value,
  detail,
  tone,
}: {
  icon: ReactNode;
  label: string;
  value: ReactNode;
  detail?: string;
  tone?: "amber" | "green" | "red" | "blue";
}) {
  return (
    <div
      className={cx(
        "border-t pt-4 pb-2 transition-colors hover:border-[#14161f]",
        tone === "green" && "border-[#bddfce]",
        tone === "amber" && "border-[#eed7be]",
        tone === "red" && "border-[#efc7c5]",
        (!tone || tone === "blue") && "border-[rgba(20,22,31,0.12)]",
      )}
    >
      <div className="flex items-center justify-between gap-2 text-xs text-[#646875]">
        <span>{label}</span>
        <span className="opacity-70">{icon}</span>
      </div>
      <div
        className={cx(
          "font-brand tabular-nums mt-2 text-[26px] leading-none",
          tone === "green" && "text-[#1e5f42]",
          tone === "amber" && "text-[#8c4516]",
          tone === "red" && "text-[#9f2a26]",
          (!tone || tone === "blue") && "text-[#14161f]",
        )}
      >
        {value}
      </div>
      {detail && <div className="mt-2 text-xs text-[#4a4e5c]">{detail}</div>}
    </div>
  );
}

export function Notice({
  children,
  tone = "neutral",
  title,
}: {
  children: ReactNode;
  tone?: "amber" | "green" | "red" | "neutral";
  title?: string;
}) {
  return (
    <div
      role={tone === "red" ? "alert" : "status"}
      aria-live={tone === "red" ? "assertive" : "polite"}
      className={cx(
        "rounded-[8px] border px-4 py-3 text-xs leading-6 sm:text-[13px]",
        tone === "amber" && "border-[#eed7be] bg-[#fbf2e8] text-[#8c4516]",
        tone === "green" && "border-[#bddfce] bg-[#edf6f1] text-[#1e5f42]",
        tone === "red" && "border-[#efc7c5] bg-[#fdf1f0] text-[#9f2a26]",
        tone === "neutral" && "border-[rgba(20,22,31,0.11)] bg-[#f2ede4]/65 text-[#4a4e5c]",
      )}
    >
      {title && <div className="mb-1 font-medium">{title}</div>}
      {children}
    </div>
  );
}
