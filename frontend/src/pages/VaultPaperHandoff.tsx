import { useCallback, useLayoutEffect, useRef, useState } from "react";
import { ChevronRight } from "lucide-react";
import { useAuth } from "../components/AuthContext";
import { EmergencyCardModal, type EmergencyCardData } from "../components/EmergencyCard";
import { Button, ErrorState, Loading, Modal } from "../components/ui";
import type { Recipient } from "../types";
import { isChangedPaper } from "../lib/paperReceipt";
import { needsPaper, paperConfirmation, preparePaperCard, samePaper } from "./VaultPaperHandoffFlow";

interface VaultPaperHandoffProps {
  recipients: Recipient[];
  onClose: () => void;
  onSaved: (recipientId: string) => void;
  onRefresh?: () => void;
}

type PaperView = "opening" | "recording" | "unavailable" | "unconfirmed" | "replaced" | "closed" | {
  data: EmergencyCardData;
  confirm: ReturnType<typeof paperConfirmation>;
};

export function VaultPaperHandoff({ recipients, onClose, onSaved, onRefresh }: VaultPaperHandoffProps) {
  const { vault, profile } = useAuth();
  const ownerPub = profile?.owner_sign_pub_b64url;
  const pending = recipients.filter(needsPaper);
  // Pin the original choice. A background refresh must never switch to somebody else's card.
  const [selected, select] = useState(() => pending.length === 1 ? pending[0] : null);
  const [view, setView] = useState<PaperView>("opening");
  const request = useRef<AbortController | null>(null);
  const closed = useRef(false);
  const current = selected ? pending.some(person => samePaper(person, selected)) : pending.length > 0;
  const active = Boolean(vault && ownerPub && current && view !== "closed");

  const close = useCallback(() => {
    if (closed.current) return;
    closed.current = true;
    request.current?.abort();
    setView("closed");
    onClose();
  }, [onClose]);

  useLayoutEffect(() => {
    if (!active) close();
  }, [active, close]);

  useLayoutEffect(() => {
    if (!active || !selected || !vault || !ownerPub) return;
    const controller = new AbortController();
    const { signal } = controller;
    request.current = controller;
    setView("opening");
    void preparePaperCard(selected, vault.kek, ownerPub, signal).then(data => {
      if (!signal.aborted) setView({ data, confirm: paperConfirmation(selected, signal) });
    }).catch(() => {
      if (!signal.aborted) setView("unavailable");
    });
    return () => controller.abort();
  }, [active, selected, vault, ownerPub]);

  if (!active) return null;
  if (!selected) {
    return (
      <Modal open title="选择收信人" description="每人一张应急纸卡，请分别保存。" onClose={close}>
        <div className="grid gap-2">
          {pending.map(person => (
            <button key={person.id} type="button" onClick={() => select(person)}
              className="flex min-h-14 min-w-0 items-center justify-between gap-3 rounded-[var(--radius-control)] bg-[var(--paper)] px-4 py-3 text-left transition-colors hover:bg-[#f2ede4] focus-visible:outline-2 focus-visible:outline-offset-2">
              <span className="min-w-0 [overflow-wrap:anywhere]">
                <bdi className="block text-[15px] font-medium text-[#14161f]">{person.label}</bdi>
                <bdi className="mt-0.5 block text-[13px] text-[#646875]">{person.email}</bdi>
              </span>
              <ChevronRight aria-hidden="true" className="shrink-0 text-[#646875]" size={17} />
            </button>
          ))}
        </div>
      </Modal>
    );
  }

  if (typeof view === "object") {
    return (
      <EmergencyCardModal data={view.data} onClose={close} onPrinted={() => {
        const controller = request.current;
        setView("recording");
        return view.confirm(onSaved).catch(reason => {
          if (controller && !controller.signal.aborted) setView(isChangedPaper(reason) ? "replaced" : "unconfirmed");
          throw reason;
        });
      }} />
    );
  }

  const problem = view === "unavailable" ? "无法打开纸卡，请重新解锁信匣后再试。"
    : view === "replaced" ? "这张纸卡已更换，请刷新后重新打开。"
    : view === "unconfirmed" ? "暂时无法确认记录结果，请刷新信匣核对。" : "";
  return (
    <Modal open title="应急纸卡" onClose={close}>
      {problem ? (
        <>
          <ErrorState message={problem} />
          <div className="mt-4 flex justify-end">
            {view !== "unavailable" && onRefresh
              ? <Button onClick={() => { close(); onRefresh(); }}>刷新信匣</Button>
              : <Button variant="secondary" onClick={close}>返回</Button>}
          </div>
        </>
      ) : (
        <div role="status"><Loading label={view === "recording" ? "正在记录…" : "正在打开纸卡…"} /></div>
      )}
    </Modal>
  );
}
