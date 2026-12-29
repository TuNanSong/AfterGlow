import { ContactAddress } from "../components/ContactAddress";
import { useMemo, useState } from "react";
import { Check, Laptop } from "lucide-react";
import type { Recipient } from "../types";
import type { RecipientHint } from "../lib/recipientIdentity";

interface Props {
  people: Recipient[];
  hints: ReadonlyMap<string, RecipientHint>;
  selected: string[];
  invalid: boolean;
  onChange: (ids: string[]) => void;
}

export function VaultRecipientChoices({ people, hints, selected, invalid, onChange }: Props) {
  // Surface existing recipients first on entry, then keep every tap target in place.
  const [initial] = useState(() => new Set(selected));
  const [query, setQuery] = useState("");
  const pinned = useMemo(() => [
    ...people.filter(p => initial.has(p.id)),
    ...people.filter(p => !initial.has(p.id)),
  ], [people, initial]);
  const searchable = people.length > 6;
  const term = searchable ? query.trim().toLowerCase() : "";
  const visible = term ? pinned.filter(p => p.label.toLowerCase().includes(term)
    || (p.recipient_kind !== "AGENT" && p.email.toLowerCase().includes(term))) : pinned;
  return (
    <>
      {searchable && <input type="search" className="input" autoComplete="off"
        aria-label="查找接收人" placeholder="按称呼或邮箱查找" value={query}
        onChange={event => setQuery(event.target.value)}
        onKeyDown={event => {
          if (event.nativeEvent.isComposing) return;
          if (event.key === "Enter") event.preventDefault();
          if (event.key === "Escape" && query) { event.preventDefault(); setQuery(""); }
        }} />}
      <div className="vault-recipient-list">
        {visible.map(person => {
          const checked = selected.includes(person.id);
          const detail = hints.get(person.id)?.detail;
          const device = person.recipient_kind === "AGENT";
          return (
            <button key={person.id} type="button" data-editor-field="recipient"
              aria-invalid={invalid || undefined} aria-pressed={checked}
              onClick={() => onChange(checked ? selected.filter(id => id !== person.id) : [...selected, person.id])}>
              <span className="vault-recipient-tick" aria-hidden="true">{checked && <Check size={13} strokeWidth={2.6} />}</span>
              <span className="min-w-0">
                <bdi>{person.label}</bdi>
                {detail ? <ContactAddress className="block text-[13px] font-normal text-[var(--color-ink-secondary)]" value={detail} />
                  : device ? <span className="flex items-center gap-1 text-xs"><Laptop size={14} />本机伴侣</span> : null}
              </span>
            </button>
          );
        })}
        {!visible.length && <p className="col-span-full py-2 text-sm text-[var(--color-ink-secondary)]" role="status">
          {term ? "没有匹配的接收人" : "还没有接收人。"}
        </p>}
      </div>
    </>
  );
}
