import { api, ApiError } from "./api";
import type { OwnerEnvelope, VaultSummary } from "../types";

export function listVault(signal?: AbortSignal) {
  return api<VaultSummary[]>("/api/v1/vault/items?view=summary", { signal });
}

/** Read only the chosen version. Never decrypt an envelope under stale metadata. */
export async function ownerEnvelope(item: VaultSummary, signal?: AbortSignal) {
  const result = await api<OwnerEnvelope>("/api/v1/vault/items/" + encodeURIComponent(item.id), {
    signal, timeoutMs: 60_000, headers: { "If-Match": '"' + item.item_version + '"' },
  });
  if (result.id !== item.id || result.item_version !== item.item_version) {
    throw new ApiError(409, { code: "VAULT_ITEM_CHANGED", message: "内容已在别处更改，请刷新列表后重试。" });
  }
  return result;
}
