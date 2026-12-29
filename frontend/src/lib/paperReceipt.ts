import type { Recipient } from "../types";
import { api, ApiError } from "./api";

export type PaperIdentity = Pick<Recipient, "id" | "claim_key_id">;

export function isChangedPaper(error: unknown) {
  return error instanceof ApiError && error.code === "RECIPIENT_CARD_CHANGED";
}

// Bind the acknowledgement to the card that was actually shown. A different
// window or device might have issued a replacement while the dialog was open.
export async function recordPaperSaved(person: PaperIdentity, signal?: AbortSignal) {
  signal?.throwIfAborted();
  if (!person.claim_key_id) throw new Error("缺少纸卡编号");
  const result = await api<{ updated: boolean }>(`/api/v1/recipients/${encodeURIComponent(person.id)}`, {
    method: "PATCH", signal,
    body: JSON.stringify({
      mark_card_printed: true, mark_decryptor_verified: false, expected_claim_key_id: person.claim_key_id,
    }),
  });
  signal?.throwIfAborted();
  if (result?.updated !== true) throw new Error("未确认纸卡记录");
}
