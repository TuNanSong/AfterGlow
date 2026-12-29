import type { OwnerEnvelope, VaultSummary } from "../types";
import { ApiError } from "./api";
import { listVault, ownerEnvelope } from "./vaultRead";

export type VaultWrite = OwnerEnvelope & Pick<VaultSummary, "title_label" | "category" | "ownership_mode" | "grants">;
export type Receipt<T> = { state: "confirmed"; item: T } | { state: "unseen" | "different" | "unknown" };

function recipients(item: Pick<VaultSummary, "grants">) {
  return JSON.stringify(item.grants.map(g => g.recipient_id).sort());
}

// A matching version alone could belong to another tab. Compare the owner
// envelope for that revision and the complete audience before closing a draft.
// A lost reply must never initiate another write.
export async function checkVaultWrite(sent: VaultWrite, signal: AbortSignal): Promise<Receipt<VaultSummary>> {
  try {
    const rows = await listVault(signal);
    const item = rows.find(row => row.id === sent.id);
    if (!item) return { state: sent.item_version === 1 ? "unseen" : "different" };
    if (item.item_version === sent.item_version - 1) return { state: "unseen" };
    if (item.item_version !== sent.item_version || item.category !== sent.category ||
        item.title_label !== sent.title_label || item.ownership_mode !== sent.ownership_mode ||
        recipients(item) !== recipients(sent)) return { state: "different" };

    const { payload, wrapped_dek_owner: wrap } = await ownerEnvelope(item, signal);
    if (payload.nonce_b64url !== sent.payload.nonce_b64url ||
        payload.ciphertext_b64url !== sent.payload.ciphertext_b64url ||
        payload.aad_b64url !== sent.payload.aad_b64url ||
        payload.ciphertext_sha256_b64url !== sent.payload.ciphertext_sha256_b64url ||
        wrap.nonce_b64url !== sent.wrapped_dek_owner.nonce_b64url ||
        wrap.ciphertext_b64url !== sent.wrapped_dek_owner.ciphertext_b64url) {
      return { state: "different" };
    }
    return { state: "confirmed", item };
  } catch (reason) {
    if (reason instanceof ApiError && [404, 409].includes(reason.status)) return { state: "different" };
    return { state: "unknown" };
  }
}
