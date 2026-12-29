import { useCallback, useEffect, useRef, useState } from "react";
import type { PulseState } from "../types";
import { api, isOffline, isUncertainNetworkError } from "./api";
import { errorMessage } from "./utils";

export function canCheckIn(pulse?: Pick<PulseState, "status">) {
  return Boolean(pulse && ["ACTIVE", "WARNING", "GRACE", "VERIFICATION", "OBJECTION_WINDOW", "REVIEW_REQUIRED"].includes(pulse.status));
}

type LastCheckin = Pick<PulseState, "status" | "last_alive_source" | "last_alive_utc" | "heartbeat_interval_sec">;
type ReceiptTime = Pick<PulseState, "last_alive_utc" | "state_epoch" | "last_alive_source">;

export function sameCheckin(a: ReceiptTime, b?: ReceiptTime) {
  // An ordinary ACTIVE → ACTIVE check-in does not advance the state epoch.
  return !!b && a.state_epoch === b.state_epoch && a.last_alive_utc === b.last_alive_utc && a.last_alive_source === b.last_alive_source;
}

export function isRecentCheckin(pulse: LastCheckin, serverTime: string) {
  if (pulse.status !== "ACTIVE" || !["web_console", "quick_checkin_link", "passkey_biometric"].includes(pulse.last_alive_source)) return false;
  const last = new Date(pulse.last_alive_utc);
  const now = new Date(serverTime);
  const elapsed = now.getTime() - last.getTime();
  // A short cycle may need another check-in today. Never turn a near-deadline
  // action into a secondary one, or mistake a setup/passive event for a check-in.
  return elapsed >= 0 && elapsed < pulse.heartbeat_interval_sec * 1000 * 0.75 && last.toDateString() === now.toDateString();
}

export function activeTravelUntil(pulse: Pick<PulseState, "status" | "snooze_until_utc"> | undefined, serverTime?: string) {
  if (pulse?.status !== "ACTIVE" || !pulse.snooze_until_utc) return "";
  const now = Date.parse(serverTime || "");
  const end = Date.parse(pulse.snooze_until_utc);
  return end > (Number.isFinite(now) ? now : Date.now()) ? pulse.snooze_until_utc : "";
}

// Both the home button and the palette use this one owner-scoped flight.
// A lost response calls for a status read, never a second timer reset.
export function useOwnerCheckin(
  pulse: PulseState | undefined,
  apply: (next: PulseState) => void,
  refresh: () => Promise<PulseState | undefined>,
  readSequence: { readonly current: number },
  completedRead: number,
) {
  const active = useRef(false);
  const [pending, setPending] = useState(false);
  const [receipt, setReceipt] = useState<PulseState | null>(null);
  const [failure, setFailure] = useState<{ original: ReceiptTime; message: string; readAfter?: number } | null>(null);
  const [cooldown, setCooldown] = useState(false);

  // A poll or route change during the write can read the old record. Only
  // reads started AFTER the reply was lost can release the write guard.
  const needsRead = failure?.readAfter !== undefined && completedRead <= failure.readAfter;
  const offline = isOffline();
  const available = canCheckIn(pulse);
  const canSubmit = available && !offline && !pending && !cooldown && !needsRead;

  useEffect(() => {
    if (!cooldown) return;
    const id = window.setTimeout(() => setCooldown(false), 750);
    return () => window.clearTimeout(id);
  }, [cooldown]);

  useEffect(() => {
    if (!receipt) return;
    const id = window.setTimeout(() => setReceipt(null), 12000);
    return () => window.clearTimeout(id);
  }, [receipt]);

  const recheck = useCallback(async () => {
    if (!needsRead || active.current || isOffline()) return;
    active.current = true;
    setPending(true);
    try {
      const next = await refresh();
      if (next && pulse && !sameCheckin(pulse, next)) setCooldown(true);
    } finally {
      active.current = false;
      setPending(false);
    }
  }, [needsRead, pulse, refresh]);

  const submit = useCallback(async () => {
    if (active.current || !pulse || !canSubmit || isOffline()) return;
    active.current = true;
    setPending(true);
    setFailure(null);
    setReceipt(null);
    try {
      const next = await api<PulseState>("/api/v1/pulse/checkin", { method: "POST" });
      apply(next);
      setReceipt(next);
      setCooldown(true);
      return { ok: true as const, pulse: next };
    } catch (reason) {
      const uncertain = isUncertainNetworkError(reason);
      const message = uncertain ? "暂未收到回执，请先核对上次记录。" : errorMessage(reason);
      setFailure({ message, original: pulse, readAfter: uncertain ? readSequence.current : undefined });
      const next = await refresh();
      if (uncertain && next && !sameCheckin(pulse, next) && next.status === "ACTIVE" &&
          next.last_alive_source === "web_console" && Date.parse(next.last_alive_utc) >= Date.parse(pulse.last_alive_utc)) {
        setReceipt(next);
        setCooldown(true);
        return { ok: true as const, pulse: next };
      }
      return { ok: false as const, message };
    } finally {
      active.current = false;
      setPending(false);
    }
  }, [apply, canSubmit, pulse, refresh, readSequence]);

  return {
    submit, pending, available, needsRead, canSubmit, recheck, offline,
    receipt: receipt && pulse?.status === "ACTIVE" && sameCheckin(receipt, pulse) ? receipt : null,
    error: needsRead && pending ? "正在核对记录…" : failure && (needsRead || sameCheckin(failure.original, pulse)) ? failure.message : "",
  };
}

export type OwnerCheckin = ReturnType<typeof useOwnerCheckin>;
