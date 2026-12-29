import { useLayoutEffect } from "react";
import { hasUnsavedSettingsDraft, hasUnsavedVaultDraft } from "./utils";

type Page = { pathname: string; search: string };
type Draft = "vault" | "settings" | "post" | "contact" | "witnessCode" | "target" | "saving" | "reminder";
const pageDrafts = new Map<symbol, Draft>();

// The shared guard stores only a type. Text, secrets and names remain in
// the owning component and are never put in history or browser storage.
export function usePageDraft(draft: Draft | false) {
  useLayoutEffect(() => {
    if (!draft) return;
    const id = Symbol("draft");
    pageDrafts.set(id, draft);
    return () => { pageDrafts.delete(id); };
  }, [draft]);
}

export function currentDraft(): Draft | undefined {
  const drafts = Array.from(pageDrafts.values());
  if (drafts.includes("saving")) return "saving";
  if (drafts.includes("witnessCode")) return "witnessCode";
  if (hasUnsavedVaultDraft()) return "vault";
  if (hasUnsavedSettingsDraft()) return "settings";
  return drafts[0];
}

function editingArea({ pathname, search }: Page): string {
  const tab = new URLSearchParams(search).get("tab");
  if (pathname === "/settings") {
    return "/settings/" + (tab === "security" || tab === "deploy" ? tab : "general");
  }
  if (pathname === "/people") return "/people/" + (tab === "witnesses" ? "witnesses" : "recipients");
  return pathname;
}

export function leavesEditor(from: Page, to: Page) {
  return editingArea(from) !== editingArea(to);
}
