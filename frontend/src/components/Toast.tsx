import { createContext, useCallback, useContext, useEffect, useMemo, useState } from "react";
import { createPortal } from "react-dom";
import type { ReactNode } from "react";
import { CheckCircle2, CircleAlert, X } from "lucide-react";

interface ToastItem {
  id: number;
  message: string;
  tone: "success" | "error";
}

const ToastContext = createContext<{ toast: (message: string, tone?: "success" | "error") => void } | null>(null);

export function ToastProvider({ children }: { children: ReactNode }) {
  const [items, setItems] = useState<ToastItem[]>([]);
  const dismiss = useCallback((id: number) => setItems((current) => current.filter((item) => item.id !== id)), []);
  const toast = useCallback(
    (message: string, tone: "success" | "error" = "success") => {
      const id = Date.now() + Math.random();
      setItems((current) => {
        const errors = current.filter(item => item.tone === "error" && item.message !== message);
        // Never let a routine save obscure a warning or stack up over mobile actions.
        return [...errors.slice(-1), { id, message, tone }];
      });
      window.setTimeout(() => dismiss(id), tone === "error" ? 6500 : 2400);
    },
    [dismiss],
  );
  const hasConfirmation = items.some(item => item.tone === "success");
  useEffect(() => {
    if (!hasConfirmation) return;
    // Keep errors visible, but move routine confirmations out of the next action's way.
    const clear = () => setItems(current => current.filter(item => item.tone === "error"));
    const key = (event: KeyboardEvent) => {
      if (event.key === "Enter" || event.key === " " || event.key === "Tab") clear();
    };
    window.addEventListener("pointerdown", clear, true);
    window.addEventListener("keydown", key, true);
    window.addEventListener("afterglow:modal-open", clear);
    return () => {
      window.removeEventListener("pointerdown", clear, true);
      window.removeEventListener("keydown", key, true);
      window.removeEventListener("afterglow:modal-open", clear);
    };
  }, [hasConfirmation]);
  const value = useMemo(() => ({ toast }), [toast]);

  return (
    <ToastContext.Provider value={value}>
      {children}
      {typeof document !== "undefined" &&
        createPortal(
          <div
            data-toast-region=""
            aria-live="polite"
            aria-atomic="false"
            className="no-print pointer-events-none fixed left-1/2 bottom-[calc(4.75rem+env(safe-area-inset-bottom))] z-[100] flex w-[min(360px,calc(100vw-24px))] -translate-x-1/2 flex-col gap-2 md:left-auto md:right-6 md:bottom-6 md:translate-x-0"
          >
            {items.map((item) => (
              <div
                key={item.id}
                role={item.tone === "error" ? "alert" : "status"}
                className={`toast-enter pointer-events-none flex items-center gap-2.5 rounded-[12px] border bg-[var(--paper-sheet)] px-3.5 py-1.5 text-sm shadow-[0_16px_38px_-14px_rgba(20,22,31,0.22)] backdrop-blur-md ${
                  item.tone === "success"
                    ? "border-[rgba(20,22,31,0.14)] text-[#14161f]"
                    : "border-[#efc7c5] text-[#9f2a26]"
                }`}
              >
                {item.tone === "success" ? (
                  <CheckCircle2 size={16} className="shrink-0 text-[#1e5f42]" />
                ) : (
                  <CircleAlert size={16} className="shrink-0 text-[#9f2a26]" />
                )}
                <span className="min-w-0 flex-1 leading-5 [overflow-wrap:anywhere]">{item.message}</span>
                <button
                  type="button"
                  onClick={() => dismiss(item.id)}
                  className="pointer-events-auto -mr-1 flex size-11 shrink-0 sm:size-10 items-center justify-center rounded-[6px] text-[#646875] transition hover:bg-[#f2ede4] hover:text-[#14161f]"
                  aria-label="关闭通知"
                >
                  <X size={15} />
                </button>
              </div>
            ))}
          </div>,
          document.body,
        )}
    </ToastContext.Provider>
  );
}

export function useToast() {
  const context = useContext(ToastContext);
  if (!context) throw new Error("useToast 必须在 ToastProvider 中使用");
  return context;
}
