import { CheckCircle2 } from "lucide-react";
import { formatDate, pulseLabels } from "../lib/utils";
import type { PulseReceipt } from "../types";

export function CheckinReceipt({ receipt, title }: { receipt: PulseReceipt; title: string }) {
  const active = receipt.status === "ACTIVE";
  return (
    <div className="space-y-4 text-center" role="status" aria-live="polite">
      {active && <CheckCircle2 aria-hidden="true" size={32} className="mx-auto text-[#1e5f42]" />}
      <h2 className="font-serif-cn text-xl font-semibold">
        {active ? title : pulseLabels[receipt.status] || "请登录核对当前状态"}
      </h2>
      {receipt.already_applied && (
        <p className="text-sm text-[var(--color-ink-secondary)]">已收到上次请求。</p>
      )}
      {active && receipt.next_deadline_utc && (
        <div className="linen-panel p-4">
          <p className="text-xs text-[var(--color-ink-secondary)]">下次报平安截止时间</p>
          <time dateTime={receipt.next_deadline_utc} className="mt-1 block text-base font-medium tabular-nums">
            {formatDate(receipt.next_deadline_utc)}
          </time>
        </div>
      )}
    </div>
  );
}
