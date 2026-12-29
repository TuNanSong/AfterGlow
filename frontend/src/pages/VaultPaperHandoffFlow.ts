import type { EmergencyCardData } from "../components/EmergencyCard";
import {
  computeClaimKeyID, computePublicKeyFingerprint, decodeBase64URL, encodePaperKey, unwrapKeyWithKEK,
} from "../crypto";
import { recordPaperSaved, type PaperIdentity } from "../lib/paperReceipt";
import type { Recipient } from "../types";
import { claimOwnerAAD } from "./agents/constants";

export function needsPaper(person: Recipient) {
  // Older profiles omit recipient_kind for people.
  return person.status === "ACTIVE" && person.recipient_kind !== "AGENT" && !person.card_printed_utc;
}

export function samePaper(person: Recipient, selected: Recipient) {
  return needsPaper(person) && person.id === selected.id && person.label === selected.label &&
    person.email === selected.email && person.claim_key_id === selected.claim_key_id &&
    person.wrapped_claim_key_owner_json === selected.wrapped_claim_key_owner_json;
}

export async function preparePaperCard(
  recipient: Recipient, kek: Uint8Array, ownerPub: string, signal: AbortSignal,
): Promise<EmergencyCardData> {
  signal.throwIfAborted();
  if (!needsPaper(recipient)) throw new Error("纸卡状态已变更");
  const envelope = JSON.parse(recipient.wrapped_claim_key_owner_json);
  const fingerprint = await computePublicKeyFingerprint(decodeBase64URL(ownerPub));
  signal.throwIfAborted();
  const key = await unwrapKeyWithKEK(kek, envelope, claimOwnerAAD());
  try {
    signal.throwIfAborted();
    if (await computeClaimKeyID(key) !== recipient.claim_key_id) throw new Error("纸卡编号不匹配");
    signal.throwIfAborted();
    return { recipient, ownerPub, fingerprint, claimPaper: encodePaperKey("AGCK1", key) };
  } finally {
    key.fill(0);
  }
}

// Opening, printing and downloading are local. Only the modal's explicit acknowledgement calls this.
export function paperConfirmation(person: PaperIdentity, signal: AbortSignal) {
  let submitted: Promise<void> | undefined;
  async function record(onSaved: (recipientId: string) => void) {
    await recordPaperSaved(person, signal);
    signal.throwIfAborted();
    onSaved(person.id);
  }
  return (onSaved: (recipientId: string) => void) => submitted ??= record(onSaved);
}
