import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { ReactNode } from "react";
import { Link, useLocation, useNavigate } from "react-router-dom";
import {
  ArrowUpRight, ChevronDown, ChevronRight, CircleHelp, Ellipsis,
  FileDown, Globe, Inbox, ListChecks, LoaderCircle, Mail, NotebookText,
  Paperclip, PenLine, RefreshCw, Search, SlidersHorizontal, UsersRound, X,
} from "lucide-react";
import type { LucideIcon } from "lucide-react";
import { VaultStationery } from "../components/VaultStationery";
import { hasOpenModals, Modal } from "../components/ui";
import { formatDate } from "../lib/utils";
import type { Recipient, VaultCategory, VaultSummary } from "../types";
import { ownerLabel, recipientHints, type RecipientHint } from "../lib/recipientIdentity";
import { filterVault } from "./vaultFilterModel";
import { VaultFilters } from "./VaultFilters";
import { VaultPaperHandoff } from "./VaultPaperHandoff";
import { needsPaper } from "./VaultPaperHandoffFlow";
import "./vaultPaper.css";

interface ShelfProps {
  items: VaultSummary[] | null;
  recipients: Recipient[] | null;
  categories: Record<VaultCategory, { shortLabel: string; icon: LucideIcon }>;
  readingId?: string;
  children?: ReactNode;
  onRead: (item: VaultSummary) => void;
  onCreate: (category: "letter" | "asset_finance" | "attachment_bundle") => void;
  onArchive: () => void;
  onRefresh: () => void;
  onCardSaved: () => void;
  cancelRead: () => void;
}

const monthDay = new Intl.DateTimeFormat("zh-CN", { month: "numeric", day: "numeric" });
const priorYear = new Intl.DateTimeFormat("zh-CN", { year: "numeric", month: "2-digit", day: "2-digit" });
function shortDate(value: string) {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "—";
  return (date.getFullYear() === new Date().getFullYear() ? monthDay : priorYear).format(date);
}
const starters = [
  ["letter", "写信", PenLine], ["asset_finance", "建清单", ListChecks], ["attachment_bundle", "加附件", Paperclip],
] as const;
function artwork(item: VaultSummary) {
  if (item.category === "letter") return item.grants.length ? "blue" : "letter";
  return item.category === "attachment_bundle" || item.category === "memories_media" ? "photo" : "book";
}

function summarize(item: VaultSummary, names: Map<string, Recipient> | null, saved: ReadonlyMap<string, string>, hints: ReadonlyMap<string, RecipientHint>) {
  if (item.ownership_mode === "SELF_ONLY" || !item.grants.length) return { name: "仅自己", pending: [], warn: false };
  if (!names) return { name: `已指定 ${item.grants.length} 位`, pending: [], warn: false };
  const active = item.grants.map(g => names.get(g.recipient_id)).filter((r): r is Recipient => !!r);
  const pending = active.filter(r => needsPaper(r) && saved.get(r.id) !== r.claim_key_id);
  const warn = active.length < item.grants.length;
  const label = active.slice(0, 2).map(r => ownerLabel(r, hints)).join("、");
  const people = active.length > 2 ? label + ` 等 ${active.length} 位` : label;
  const name = !active.length ? "接收人已停用，请重新指定" :
    "已指定" + people + (warn ? "（部分接收人已停用）" : "");
  const identities = active.some(person => hints.has(person.id)) ? active : undefined;
  return { name, pending, warn, identities };
}

export function VaultShelf({
  items, recipients, categories, readingId, onRead, onCreate, onArchive, onRefresh, onCardSaved, cancelRead, children,
}: ShelfProps) {
  const [panel, setPanel] = useState<"manage" | "guide" | "filter" | null>(null);
  const [query, setQuery] = useState("");
  const [category, setCategory] = useState("all");
  const location = useLocation();
  const navigate = useNavigate();
  // Only an explicit action in the directory can open a filtered shelf.
  // Wait for unlock before consuming it, and don't expose names in the URL.
  const initialPerson = typeof location.state?.filterRecipientID === "string" ? location.state.filterRecipientID : "";
  const [recipientFilter, setRecipientFilter] = useState(initialPerson || "all");
  useEffect(() => {
    if (!initialPerson || !items || !recipients) return;
    const rest = { ...location.state };
    delete rest.filterRecipientID;
    navigate({ pathname: location.pathname, search: location.search, hash: location.hash }, {
      replace: true, state: Object.keys(rest).length ? rest : null,
    });
  }, [initialPerson, items, recipients, location, navigate]);
  const [handoff, setHandoff] = useState<{
    itemId: string; keys: Map<string, string>; row: HTMLButtonElement | null;
  } | null>(null);
  // A positive PATCH applies to every item sharing this paper, even while the next GET is in flight.
  const [savedPapers, setSavedPapers] = useState(() => new Map<string, string>());
  // The card action may disappear after acknowledgement. Wait for the
  // dialog to unmount instead of racing its cleanup on the next frame.
  // Cancellation keeps the modal's normal focus return to the card action.
  const returnRow = useRef<HTMLButtonElement | null>(null);
  useLayoutEffect(() => {
    if (handoff) return;
    const row = returnRow.current;
    returnRow.current = null;
    if (row?.isConnected && !hasOpenModals()) row.focus({ preventScroll: true });
  }, [handoff]);
  const search = useRef<HTMLInputElement>(null);
  const filterButton = useRef<HTMLButtonElement>(null);
  const names = useMemo(() => recipients && new Map(recipients.map(r => [r.id, r])), [recipients]);
  const hints = useMemo(() => recipientHints(recipients ?? []), [recipients]);
  const handoffItem = handoff && items?.find(item => item.id === handoff.itemId);
  const currentChoices = handoff && handoffItem
    ? summarize(handoffItem, names, savedPapers, hints).pending.filter(r => handoff.keys.get(r.id) === r.claim_key_id)
    : [];
  const filtered = useMemo(() => filterVault(items ?? [], query, category, recipientFilter), [items, query, category, recipientFilter]);
  const counts = useMemo(() => {
    const byCategory = new Map<string, number>();
    const assigned = new Set<string>();
    for (const item of items ?? []) {
      byCategory.set(item.category, (byCategory.get(item.category) ?? 0) + 1);
      for (const grant of item.grants) assigned.add(grant.recipient_id);
    }
    return { byCategory, assigned };
  }, [items]);
  const unassigned = recipients?.filter(person => !counts.assigned.has(person.id)) ?? [];
  const person = names?.get(recipientFilter);
  const personLabel = recipientFilter === "self_only" ? "仅自己" : recipientFilter === "all" ? "" :
    person ? `已指定给${ownerLabel(person, hints)}` : "接收人不可用";
  const filterKind = category !== "all" ? categories[category as VaultCategory]?.shortLabel : "";
  const summary = [filterKind, personLabel].filter(Boolean).join(" · ");
  const filterHint = hints.get(recipientFilter)?.short;
  const openPanel = (next: NonNullable<typeof panel>) => { cancelRead(); setPanel(next); };
  function apply(nextCategory: string, nextPerson: string) {
    setCategory(nextCategory);
    setRecipientFilter(nextPerson);
    setPanel(null);
    if (panel === "filter" && nextCategory === "all" && nextPerson === "all") {
      // Applying a reset removes the summary button that may have opened this dialog.
      requestAnimationFrame(() => filterButton.current?.focus({ preventScroll: true }));
    }
  }
  function reset(clearSearch = false) {
    apply("all", "all");
    if (clearSearch) setQuery("");
    (clearSearch ? search : filterButton).current?.focus({ preventScroll: true });
  }
  const exportArchive = () => { cancelRead(); setPanel(null); onArchive(); };
  const manage = () => openPanel("manage");
  const guide = () => openPanel("guide");
  return (
    <section className="vault-shelf" aria-labelledby="vault-heading">
      <aside className="vault-rail" aria-label="信匣分区">
        <div className="vault-art"><VaultStationery kind="hero" /></div>
        {!!items?.length && (
          <div className="vault-folders" role="group" aria-label="按分类筛选">
            <button type="button" aria-pressed={category === "all"} onClick={() => setCategory("all")}>
              <Inbox size={17} />全部内容<small>{items.length}</small>
            </button>
            {(Object.keys(categories) as VaultCategory[]).map(key => {
              const count = counts.byCategory.get(key) ?? 0;
              if (!count && category !== key) return null;
              const Icon = key === "letter" ? Mail : key === "asset_finance" ? NotebookText :
                key === "attachment_bundle" ? Paperclip : categories[key].icon;
              return (
                <button key={key} type="button" aria-pressed={category === key} onClick={() => setCategory(key)}>
                  <Icon size={17} />{categories[key].shortLabel}<small>{count}</small>
                </button>
              );
            })}
          </div>
        )}
        <div className="vault-links">
          <Link to="/public-legacy"><Globe size={17} />公开遗言</Link>
          <button type="button" onClick={exportArchive}><FileDown size={17}/>导出应急归档</button>
          <button type="button" onClick={guide}><CircleHelp size={17}/>加密与交接</button>
        </div>
      </aside>
      <div className="vault-page">
        <div className="vault-heading">
          <h1 id="vault-heading" className="font-serif-cn">私密信匣</h1>
          {!!items?.length && <span role="status" aria-atomic="true">{query.trim() || summary ? `共 ${items.length}` : items.length} 份</span>}
          <div className="vault-options">
            <Link to="/public-legacy">公开遗言<ArrowUpRight size={15} /></Link>
            <button type="button" aria-label="信匣管理" title="信匣管理" aria-haspopup="dialog" onClick={manage}><Ellipsis size={21} /></button>
          </div>
        </div>
        {children}
        {items && (!items.length ? (
          <div className="vault-first">
            <div><VaultStationery kind="hero" /></div>
            <h2 className="font-serif-cn">先写几句，留给自己</h2>
            <p>也可以存一份清单，或一张照片。</p>
          </div>
        ) : (
          <div className="vault-collection">
            <div className="vault-find" role="search">
              <div className="vault-search">
                <Search size={18} />
                <input ref={search} aria-label="搜索标题或条目 ID" autoComplete="off" placeholder="搜索标题" value={query}
                  enterKeyHint="search" onChange={event => setQuery(event.target.value)}
                  onKeyDown={event => {
                    if (event.nativeEvent.isComposing || event.keyCode === 229) return;
                    if (event.key === "Escape" && query) { event.preventDefault(); setQuery(""); }
                    else if (event.key === "Enter" || event.key === "Escape") { event.preventDefault(); event.currentTarget.blur(); }
                  }} />
                {query && <button type="button" aria-label="清空搜索" onClick={() => { setQuery(""); search.current?.focus(); }}><X size={17} /></button>}
              </div>
              <button ref={filterButton} type="button" className="vault-refine" data-enabled={!!summary} aria-haspopup="dialog"
                onClick={() => openPanel("filter")}><SlidersHorizontal size={17} />筛选</button>
            </div>
            {!summary && query.trim() && (
              <p className="vault-search-count" role="status">找到 {filtered.length} 份</p>
            )}
            {summary && (
              <div className="vault-active">
                <button type="button" onClick={() => openPanel("filter")} aria-haspopup="dialog"
                  aria-label={filterHint ? summary + " · " + filtered.length + " 份" : undefined}>
                  {person && filterHint ? (
                    <bdi data-disambiguate className="vault-filter-identity">
                      {filterKind && <bdi>{filterKind} · </bdi>}
                      <bdi>{person.label}</bdi>
                      <bdi dir="ltr">{filterHint}</bdi>
                    </bdi>
                  ) : <bdi>{summary}</bdi>}
                  <span>· {filtered.length} 份</span><ChevronDown size={14} />
                </button>
                <button type="button" aria-label="清除筛选" onClick={() => reset()}>清除筛选</button>
              </div>
            )}
            <div className="vault-slips" aria-label="私密内容" role="list">
              {!filtered.length && (
                <div className="vault-no-result" role="listitem">
                  <Search size={24} />
                  <h2 className="font-serif-cn">没有匹配的内容</h2>
                  <button type="button" onClick={() => reset(!summary)}>{summary ? "查看全部分类与接收人" : "清空搜索"}</button>
                </div>
              )}
              {filtered.map(item => {
                const { name, warn, pending, identities } = summarize(item, names, savedPapers, hints);
                const kind = categories[item.category]?.shortLabel ?? "留存";
                const isReading = readingId === item.id;
                return (
                  <article key={item.id} className="vault-slip" role="listitem">
                    <button type="button" className="vault-read" aria-haspopup="dialog" aria-busy={isReading || undefined}
                      aria-label={`阅读「${item.title_label}」，${kind}，${name}，${shortDate(item.updated_utc)}`}
                      onClick={event => { event.currentTarget.focus({ preventScroll: true }); onRead(item); }}>
                      <span className="vault-thumb">{isReading ? <LoaderCircle size={22} className="animate-spin" /> : <VaultStationery kind={artwork(item)} />}</span>
                      <span className="vault-description">
                        <bdi className="vault-subject font-serif-cn">{item.title_label}</bdi>
                        <span className="vault-meta">{kind}<i aria-hidden="true">·</i><bdi data-warning={warn} data-disambiguate={identities ? true : undefined}>
                          {identities ? <><span className="sr-only">已指定</span>{identities.slice(0, 2).map(person => (
                            <span key={person.id} className="vault-person">
                              <bdi>{person.label}</bdi>
                              {hints.has(person.id) && <bdi dir="ltr">{hints.get(person.id)?.short}</bdi>}
                            </span>
                          ))}{identities.length > 2 && "等 " + identities.length + " 位"}{warn && "（部分接收人已停用）"}</> : name}
                        </bdi></span>
                      </span>
                    </button>
                    <div className="vault-stamp">
                      <time dateTime={item.updated_utc} title={formatDate(item.updated_utc)}>{shortDate(item.updated_utc)}</time>
                      {!!pending.length && (
                        <button type="button" className="vault-card-link" aria-haspopup="dialog"
                          aria-label={pending.length === 1 ? `为${ownerLabel(pending[0], hints)}保存纸卡` : `${pending.length} 张纸卡待保存`}
                          onClick={event => {
                            cancelRead();
                            event.currentTarget.focus({ preventScroll: true });
                            const row = event.currentTarget.closest("article")?.querySelector<HTMLButtonElement>(".vault-read") ?? null;
                            setHandoff({ itemId: item.id, row, keys: new Map(pending.map(r => [r.id, r.claim_key_id])) });
                          }}>
                          {pending.length > 1 ? `${pending.length} 张待保存` : "纸卡待保存"}<ChevronRight size={14} />
                        </button>
                      )}
                    </div>
                  </article>
                );
              })}
            </div>
          </div>
        ))}
        {items && (
          <div className="vault-create">
            <div role="group" aria-label="新增私密内容">
              {starters.map(([key, label, Icon]) => (
                <button key={key} type="button" onClick={() => onCreate(key)} aria-haspopup="dialog"><Icon size={18}/>{label}</button>
              ))}
            </div>
          </div>
        )}
      </div>
      {items && panel === "filter" && <VaultFilters items={items} recipients={recipients ?? []} categories={categories}
        query={query} category={category} recipientFilter={recipientFilter} onClose={() => setPanel(null)} onApply={apply} />}
      {handoff && <VaultPaperHandoff recipients={currentChoices} onRefresh={onRefresh} onClose={() => setHandoff(null)} onSaved={id => {
        const key = handoff.keys.get(id);
        if (key) setSavedPapers(prev => new Map(prev).set(id, key));
        returnRow.current = handoff.row;
        setHandoff(null);
        onCardSaved();
      }} />}
      <Modal open={panel === "manage"} onClose={() => setPanel(null)} title="信匣管理">
        <div className="vault-manage">
          <button type="button" onClick={exportArchive}><FileDown size={17}/>导出应急归档</button>
          <button type="button" onClick={guide}><CircleHelp size={17}/>加密与交接</button>
          <Link to="/people"><UsersRound size={17} />管理亲友</Link>
          <button type="button" onClick={() => { setPanel(null); onRefresh(); }}><RefreshCw size={17}/>刷新列表</button>
          {!!items && !!unassigned.length && (
            <p>尚未指定内容的接收人　{unassigned.map(r => ownerLabel(r, hints)).join("、")}</p>
          )}
        </div>
      </Modal>
      <Modal open={panel === "guide"} onClose={() => setPanel(null)} title="加密与交接">
        <div className="vault-guide">
          <p>正文和附件先在浏览器加密，再上传。标题和分类未加密。</p>
          <p>纸卡请当面交给对应的亲友，与密文分开保管。仅自己封存的内容不会发出。</p>
        </div>
      </Modal>
    </section>
  );
}
