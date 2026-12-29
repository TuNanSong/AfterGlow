import type { VaultCategory, VaultSummary } from "../types";

function matchesQuery(item: VaultSummary, needle: string) {
  return !needle || `${item.title_label} ${item.id}`.toLowerCase().includes(needle);
}

function selfOnly(item: VaultSummary) {
  // Older summaries don't have an explicit ownership mode.
  return item.ownership_mode === "SELF_ONLY" || item.grants.length === 0;
}

function matchesRecipient(item: VaultSummary, recipient: string) {
  if (recipient === "all") return true;
  if (selfOnly(item)) return recipient === "self_only";
  return item.grants.some((grant) => grant.recipient_id === recipient);
}

export function filterVault(
  items: VaultSummary[], query: string, category: string, recipientFilter: string,
): VaultSummary[] {
  const needle = query.trim().toLowerCase();
  return items.filter((item) =>
    (category === "all" || item.category === category) &&
    matchesQuery(item, needle) &&
    matchesRecipient(item, recipientFilter),
  );
}

export function vaultFilterCounts(
  items: VaultSummary[], query: string, category: string, recipientFilter: string,
) {
  const availableCategories = new Set<VaultCategory>();
  const categories = new Map<VaultCategory, number>();
  const recipients = new Map<string, number>();
  const needle = query.trim().toLowerCase();
  let total = 0;

  // Count each option against the *other* group. A shared entry contributes
  // once per recipient, but only once to the category and the result total.
  for (const item of items) {
    availableCategories.add(item.category);
    if (!matchesQuery(item, needle)) continue;
    const recipientMatch = matchesRecipient(item, recipientFilter);
    if (recipientMatch) {
      categories.set(item.category, (categories.get(item.category) ?? 0) + 1);
    }
    if (category !== "all" && category !== item.category) continue;
    if (recipientMatch) total++;
    const ids = selfOnly(item) ? ["self_only"] : new Set(item.grants.map((grant) => grant.recipient_id));
    for (const id of ids) recipients.set(id, (recipients.get(id) ?? 0) + 1);
  }
  return { availableCategories, categories, recipients, total };
}
