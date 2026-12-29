import type { ReactNode } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { BookOpenText } from "lucide-react";
import { describe, expect, it, vi } from "vitest";
import type { Recipient, VaultCategory, VaultSummary } from "../types";
import { filterVault, vaultFilterCounts } from "./vaultFilterModel";
import { VaultFilters } from "./VaultFilters";

// Modal normally portals into document.body; keep the real controls in node tests.
vi.mock("../components/ui", async (original) => ({
  ...await original<typeof import("../components/ui")>(),
  Modal: ({ children, footer }: { children: ReactNode; footer: ReactNode }) => <>{children}{footer}</>,
}));

function entry(id: string, title: string, category: VaultCategory, ...people: string[]): VaultSummary {
  return {
    id, title_label: title, category, item_version: 1, created_utc: "", updated_utc: "",
    grants: people.map((recipient_id) => ({ recipient_id })),
  };
}

const items: VaultSummary[] = [
  { ...entry("A1", "写给未来的自己", "letter"), ownership_mode: "SELF_ONLY" },
  entry("B2", "旅行相册", "attachment_bundle"),
  entry("C3", "家里的保单", "asset_finance"),
  entry("D4", "院子里的桂花", "letter", "kin"),
];

describe("private vault filters", () => {
  it("matches trimmed titles and IDs, without searching recipients or category IDs", () => {
    expect(filterVault(items, "  ", "all", "all")).toEqual(items);
    expect(filterVault(items, " 院子 ", "all", "all")).toEqual([items[3]]);
    expect(filterVault(items, " d4 ", "letter", "kin")).toEqual([items[3]]);
    expect(filterVault(items, "kin", "all", "all")).toEqual([]);
    expect(filterVault(items, "letter", "all", "all")).toEqual([]);
    expect(filterVault(items, "", "all", "self_only")).toEqual(items.slice(0, 3));
  });

  it("preserves the preview's 4 → 2 → 1 counts while allowing a different choice in each group", () => {
    const first = vaultFilterCounts(items, "", "all", "all");
    expect(first.total).toBe(4);
    expect(first.recipients.get("self_only")).toBe(3);
    const letters = vaultFilterCounts(items, "", "letter", "all");
    expect(letters.total).toBe(2);
    expect(Object.fromEntries(letters.categories)).toEqual({ letter: 2, asset_finance: 1, attachment_bundle: 1 });
    expect(Object.fromEntries(letters.recipients)).toEqual({ self_only: 1, kin: 1 });
    const selected = vaultFilterCounts(items, "", "letter", "kin");
    expect(selected.total).toBe(1);
    expect(Object.fromEntries(selected.categories)).toEqual({ letter: 1 });
    expect(selected.availableCategories.size).toBe(3);
  });

  it("counts a multi-recipient entry once per person and once in the result", () => {
    const shared = entry("Z9", "说明", "instructions", "kin", "mac", "kin");
    const all = [...items, shared];
    const counts = vaultFilterCounts(all, "", "all", "all");
    expect(counts.total).toBe(5);
    expect(Object.fromEntries(counts.recipients)).toEqual({ self_only: 3, kin: 2, mac: 1 });
    expect(filterVault(all, "", "all", "kin")).toEqual([items[3], shared]);
    expect(filterVault(all, "", "instructions", "mac")).toEqual([shared]);
    for (const q of ["", "9", "里", "不存在"]) {
      for (const category of ["all", ...counts.availableCategories]) {
        for (const recipient of ["all", "kin", "mac", "self_only"]) {
          const result = vaultFilterCounts(all, q, category, recipient);
          expect(result.total).toBe(filterVault(all, q, category, recipient).length);
          expect(result.categories.get("letter") ?? 0).toBe(filterVault(all, q, "letter", recipient).length);
          expect(result.recipients.get("kin") ?? 0).toBe(filterVault(all, q, category, "kin").length);
        }
      }
    }
  });
});

const labels: Record<VaultCategory, string> = {
  letter: "书信", asset_finance: "资产清单", attachment_bundle: "附件", membership_accounts: "会员与订阅",
  memories_media: "照片与回忆", cleanup_directive: "清理指令", accounts: "账户线索", instructions: "事务指引",
};
const categories = Object.fromEntries(Object.entries(labels).map(([id, shortLabel]) => [
  id, { shortLabel, icon: BookOpenText },
])) as Record<VaultCategory, { shortLabel: string; icon: typeof BookOpenText }>;
const kin: Recipient = {
  id: "kin", label: "小满", email: "", recipient_kind: "HUMAN", status: "ACTIVE",
  claim_key_id: "", wrapped_claim_key_owner_json: "", card_printed_utc: "", decryptor_verified_utc: "",
  created_utc: "", updated_utc: "",
};

function sheet(data: VaultSummary[], query = "", category = "all", recipientFilter = "all", recipients = [kin]) {
  return renderToStaticMarkup(
    <VaultFilters items={data} recipients={recipients} categories={categories} query={query}
      category={category} recipientFilter={recipientFilter} onApply={vi.fn()} onClose={vi.fn()} />,
  );
}

describe("vault filter sheet", () => {
  it("keeps a small recipient list quiet and offers search on a longer one", () => {
    expect(sheet(items.slice(0, 3), "", "all", "all", [])).not.toContain("<legend>接收人</legend>");
    expect(sheet(items)).not.toContain("查找接收人");
    const people = Array.from({ length: 7 }, (_, i) => ({ ...kin, id: "kin-" + i, label: "家人" + i }));
    expect(sheet(items, "", "all", "all", people)).toContain('aria-label="查找接收人"');
  });

  it("uses full-row buttons, retains empty alternatives and exposes the selected intersection", () => {
    const html = sheet(items, "", "letter", "kin");
    expect(html.match(/class="vault-filters__row"/g)).toHaveLength(5);
    expect(html.match(/aria-pressed="true"/g)).toHaveLength(2);
    expect(html.match(/disabled=""/g)).toHaveLength(2);
    expect(html).toContain("查看 1 份内容");
    expect(html).toContain("重置");
  });

  it("allows clearing a stale zero-count selection and disables applying an empty result", () => {
    const html = sheet(items, "相册", "letter", "all");
    expect(html).toMatch(/aria-pressed="true"><svg/);
    expect(html).toContain("更换筛选条件，或返回修改搜索词。");
    expect(html).toMatch(/disabled=""><span aria-live="polite" aria-atomic="true">暂无匹配内容/);
  });

  it("supports all eight categories and device recipients, excluding revoked names", () => {
    const all = (Object.keys(labels) as VaultCategory[]).map((id) => entry(id, id, id, "mac"));
    const html = sheet(all, "", "all", "mac", [
      { ...kin, status: "REVOKED" }, { ...kin, id: "mac", label: "Mac <伴侣>", recipient_kind: "AGENT" },
    ]);
    for (const label of Object.values(labels)) expect(html).toContain(label);
    expect(html).toContain("Mac &lt;伴侣&gt;");
    expect(html).not.toContain("小满");
    expect(html).toContain("查看 8 份内容");
  });

  it("retains both removable choices when a search no longer matches the applied pair", () => {
    const html = sheet(items, "相册", "letter", "kin");
    const rows = html.match(/<button[^>]*class="vault-filters__row"[^>]*>/g) ?? [];
    expect(rows.filter(row => row.includes('aria-pressed="true"') && !row.includes("disabled"))).toHaveLength(2);
    expect(rows.filter(row => row.includes("disabled"))).toHaveLength(3);
    expect(html).toContain("暂无匹配内容");
    expect(filterVault(items, "相册", "all", "all")).toEqual([items[1]]);
  });

  it("keeps long names isolated from the count and uses the recipient ID for selection", () => {
    const label = "名字".repeat(20) + "A".repeat(40) + "مرحبا";
    const html = sheet(items, "", "all", kin.id, [
      { ...kin, label }, { ...kin, id: "other", label },
    ]);
    expect(html).toContain(`<bdi>${label}</bdi><span class="vault-filters__count">1 份</span>`);
    expect(html).toContain(`<bdi>${label}</bdi><span class="vault-filters__count">0 份</span>`);
    expect(html.match(/aria-pressed="true"/g)).toHaveLength(1);
    expect(html).toContain("查看 1 份内容");
  });

  it("keeps a stale recipient selection removable without redisplaying revoked details", () => {
    const html = sheet(items.slice(0, 3), "", "all", kin.id, [{ ...kin, status: "REVOKED" }]);
    expect(html).toContain("接收人不可用");
    expect(html).not.toContain(kin.label);
    expect(html).toMatch(/aria-pressed="true"><svg/);
    expect(html).toContain("没有匹配内容，请换个条件。");
  });
});
