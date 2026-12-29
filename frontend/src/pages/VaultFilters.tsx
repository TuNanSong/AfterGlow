import { ContactAddress } from "../components/ContactAddress";
import { useMemo, useState } from "react";
import { Check, Laptop, LockKeyhole, UserRound, type BookOpenText } from "lucide-react";
import { Button, Modal } from "../components/ui";
import type { Recipient, VaultCategory, VaultSummary } from "../types";
import { recipientHints } from "../lib/recipientIdentity";
import { vaultFilterCounts } from "./vaultFilterModel";
import "./vaultFilters.css";

interface VaultFiltersProps {
  items: VaultSummary[];
  recipients: Recipient[];
  categories: Record<VaultCategory, { shortLabel: string; icon: typeof BookOpenText }>;
  query: string;
  category: string;
  recipientFilter: string;
  onClose: () => void;
  onApply: (category: string, recipientFilter: string) => void;
}

interface Option {
  id: string;
  name: string;
  detail?: string;
  searchEmail?: string;
  icon: typeof BookOpenText;
  count: number;
}

function FilterGroup({ title, options, selected, onChange, searchable = false }: {
  title: string;
  options: Option[];
  selected: string;
  onChange: (value: string) => void;
  searchable?: boolean;
}) {
  // Only rank at open time. Changing a category must not move a row under a finger.
  const [rank] = useState(() => new Map(options.map(o => [o.id, o.id === selected ? 0 : o.count ? 1 : 2])));
  const ordered = searchable ? [...options].sort((a, b) => (rank.get(a.id) ?? 2) - (rank.get(b.id) ?? 2)) : options;
  const [search, setSearch] = useState("");
  const term = searchable ? search.trim().toLocaleLowerCase() : "";
  const matches = term ? ordered.filter(option =>
    option.name.toLocaleLowerCase().includes(term) || option.searchEmail?.toLocaleLowerCase().includes(term),
  ) : ordered;
  // The current choice stays in view until deliberately changed or reset.
  const active = term && selected !== "all" ? options.find(option => option.id === selected) : undefined;
  const visible = active && !matches.includes(active) ? [active, ...matches] : matches;
  return (
    <fieldset className="vault-filters__group">
      <legend>{title}</legend>
      {searchable && (
        <input type="search" className="input mb-2" autoComplete="off" aria-label="查找接收人"
          placeholder="按称呼或邮箱查找" value={search} onChange={event => setSearch(event.target.value)}
          onKeyDown={event => {
            if (event.key === "Escape" && search && !event.nativeEvent.isComposing) { event.preventDefault(); setSearch(""); }
          }} />
      )}
      {term && !matches.length && <p className="py-2 text-sm text-[var(--color-ink-muted)]" role="status">没有匹配的接收人</p>}
      {visible.map(({ id, name, detail, icon: Icon, count }) => {
        const checked = selected === id;
        return (
          <button
            key={id}
            type="button"
            className="vault-filters__row"
            aria-pressed={checked}
            disabled={!count && !checked}
            onClick={() => onChange(checked ? "all" : id)}
          >
            <Icon size={18} strokeWidth={1.7} aria-hidden="true" />
            {detail ? (
              <span className="min-w-0">
                <bdi>{name}</bdi>
                <ContactAddress value={detail} className="block text-[13px] font-normal text-[var(--color-ink-secondary)]" />
              </span>
            ) : <bdi>{name}</bdi>}
            <span className="vault-filters__count">{count} 份</span>
            <span className="vault-filters__check" aria-hidden="true">
              {checked && <Check size={13} strokeWidth={2.6} />}
            </span>
          </button>
        );
      })}
    </fieldset>
  );
}

export function VaultFilters({
  items, recipients, categories, query, category, recipientFilter, onClose, onApply,
}: VaultFiltersProps) {
  // The parent mounts a fresh dialog for each edit. Dismissal drops both drafts.
  const [type, setType] = useState(category);
  const [recipient, setRecipient] = useState(recipientFilter);
  const [filterRevision, setFilterRevision] = useState(0);
  const counts = useMemo(() => vaultFilterCounts(items, query, type, recipient), [items, query, type, recipient]);

  // Preserve the vault's category order and never hide rows just because a
  // search term or the other selection has brought their count down to zero.
  const types = (Object.keys(categories) as VaultCategory[])
    .filter((id) => counts.availableCategories.has(id) || id === type)
    .map((id) => ({
      id, name: categories[id].shortLabel, icon: categories[id].icon, count: counts.categories.get(id) ?? 0,
    }));
  const hints = recipientHints(recipients);
  const people: Option[] = [{
    id: "self_only", name: "仅自己", icon: LockKeyhole, count: counts.recipients.get("self_only") ?? 0,
  }];
  for (const person of recipients) {
    if (person.status !== "ACTIVE") continue;
    people.push({
      id: person.id, name: person.label, detail: hints.get(person.id)?.detail,
      searchEmail: person.recipient_kind === "AGENT" ? undefined : person.email,
      icon: person.recipient_kind === "AGENT" ? Laptop : UserRound,
      count: counts.recipients.get(person.id) ?? 0,
    });
  }
  if (recipient !== "all" && !people.some(({ id }) => id === recipient)) {
    // A previously applied recipient may have been revoked or failed to load.
    people.push({ id: recipient, name: "接收人不可用", icon: UserRound, count: counts.recipients.get(recipient) ?? 0 });
  }

  const footer = (
    <div className="vault-filters__footer">
      <p role="status" className="vault-filters__note">
        {!counts.total && (query.trim() ? "更换筛选条件，或返回修改搜索词。" : "没有匹配内容，请换个条件。")}
      </p>
      <div className="vault-filters__actions">
        <Button variant="ghost" onClick={() => { setType("all"); setRecipient("all"); setFilterRevision(r => r + 1); }}>重置</Button>
        <Button disabled={!counts.total} onClick={() => onApply(type, recipient)}>
          <span aria-live="polite" aria-atomic="true">
            {counts.total ? `查看 ${counts.total} 份内容` : "暂无匹配内容"}
          </span>
        </Button>
      </div>
    </div>
  );

  return (
    <Modal open title="筛选" onClose={onClose} footer={footer}>
      <div className="vault-filters">
        <FilterGroup title="分类" options={types} selected={type} onChange={setType} />
        {(people.length > 1 || recipient !== "all") && (
          <FilterGroup key={filterRevision} title="接收人" options={people} selected={recipient}
            onChange={setRecipient} searchable={people.length > 7} />
        )}
      </div>
    </Modal>
  );
}
