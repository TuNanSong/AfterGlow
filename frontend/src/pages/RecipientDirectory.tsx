import { Fragment, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { FileText, KeyRound, ListChecks, MailCheck, PenLine, Search, X } from "lucide-react";
import type { Recipient } from "../types";
import type { RecipientHint } from "../lib/recipientIdentity";
import { DRILL_PATH } from "../lib/handoff";
import { formatDate } from "../lib/utils";
import { PeopleCard } from "../components/PeopleCard";
import { Button } from "../components/ui";

type Props = {
  people: Recipient[];
  hints: ReadonlyMap<string, RecipientHint>;
  onPaper: (person: Recipient) => void;
  onDeviceKey: (person: Recipient) => void;
  onRemove: (person: Recipient) => void;
};

// Keep the complete address selectable. The same short clue used by the letter
// editor helps the eye find the difference when two people share a name.
function Address({ email, clue }: { email: string; clue?: string }) {
  const part = clue?.replace(/^…|…$/g, "");
  const address = email.toLowerCase();
  const start = part && part.length > 1 ? address.indexOf(part) : -1;
  const end = start + (part?.length ?? 0);
  // Prefer breaks in a long local name or before @. Keep the domain intact.
  const readable = (text: string) => text.split(/(@.*|[.+_-])/).map((chunk, i) => (
    <Fragment key={i}>
      {chunk.startsWith("@") && <wbr />}{chunk}{/^[.+_-]$/.test(chunk) && <wbr />}
    </Fragment>
  ));
  if (!part || start < 0 || start !== address.lastIndexOf(part)) {
    return <bdi dir="ltr">{readable(email)}</bdi>;
  }
  return (
    <bdi dir="ltr">
      {readable(email.slice(0, start))}
      <strong>{readable(email.slice(start, end))}</strong>
      {readable(email.slice(end))}
    </bdi>
  );
}

function PaperStatus({ person }: { person: Recipient }) {
  const { handoff, card_printed_utc: printed, decryptor_verified_utc: verified } = person;
  // The provider tells us what is possible, not whether a run took place.
  const practice = !handoff?.item_count ? null
    : handoff.confirmed ? "暗号已核对"
    : handoff.mock_mail ? "仅可模拟演练"
    : verified ? "需重新演练" : "暗号待核对";
  return (
    <>
      {printed ? (
        <span className="recipient-paper" data-saved="" title={formatDate(printed, false)}>
          <span>纸卡已导出</span>
          <time dateTime={printed}>{formatDate(printed, false)}</time>
        </span>
      ) : <span className="recipient-paper">待导出纸卡</span>}
      {practice && (
        <span className="recipient-practice" data-confirmed={handoff?.confirmed || undefined}
          title={handoff?.confirmed ? "近 365 天已核对演练暗号" : undefined}>{practice}</span>
      )}
    </>
  );
}

export function RecipientDirectory({ people, hints, onPaper, onDeviceKey, onRemove }: Props) {
  const [query, setQuery] = useState("");
  const searchBox = useRef<HTMLInputElement>(null);
  function clearSearch() {
    setQuery("");
    searchBox.current?.focus();
  }
  const searchable = people.length > 6;
  const term = searchable ? query.trim().toLowerCase() : "";
  const visible = term ? people.filter(p => p.label.toLowerCase().includes(term)
    || (p.recipient_kind !== "AGENT" && p.email.toLowerCase().includes(term))) : people;

  return (
    <div className="people-directory">
      {searchable && (
        <div className="recipient-search">
          <Search size={17} strokeWidth={1.7} aria-hidden="true" />
          <input ref={searchBox} type="search" aria-label="查找接收人" autoComplete="off" autoCapitalize="none" spellCheck={false}
            placeholder="按称呼或邮箱查找" value={query} onChange={event => setQuery(event.target.value)}
            onKeyDown={event => {
              if (event.key === "Escape" && query && !event.nativeEvent.isComposing) {
                event.preventDefault();
                setQuery("");
              }
            }} />
          {query && (
            <button type="button" aria-label="清空查找" onClick={clearSearch}>
              <X size={17} aria-hidden="true" />
            </button>
          )}
          <span className="sr-only" role="status">{term && visible.length > 0 ? `找到 ${visible.length} 位接收人` : ""}</span>
        </div>
      )}
      {!visible.length ? (
        <div className="recipient-empty">
          <span role="status">没有匹配的接收人</span>
          <button type="button" onClick={clearSearch}>显示全部</button>
        </div>
      ) : (
        <div className="people-cards">
          {visible.map(person => {
            const agent = person.recipient_kind === "AGENT";
            const count = person.handoff?.item_count;
            const assigned = count !== undefined && count > 0;
            const hint = hints.get(person.id);
            const saved = Boolean(person.card_printed_utc);
            // Keep both controls in place as a paper is saved. Only emphasis changes.
            const next = count === 0 ? "compose" : !saved ? "paper"
              : assigned && !person.handoff?.confirmed ? "practice" : undefined;
            return (
              <PeopleCard key={person.id}
                kind={agent ? "agent" : "recipient"}
                name={person.label}
                identity={hint?.detail}
                email={agent ? undefined : person.email}
                recipientID={person.id}
                itemCount={count}
                contact={agent ? hint?.detail ?? "本机伴侣" : <Address email={person.email} clue={hint?.short} />}
                status={agent ? <span>使用本机专属密钥</span> : <PaperStatus person={person} />}
                actions={
                  <>
                    {count === 0 && (
                      <Link to="/vault" state={agent ? undefined : { composeRecipientID: person.id }} data-next="">
                        {agent ? <ListChecks size={16} aria-hidden="true" /> : <PenLine size={16} aria-hidden="true" />}
                        {agent ? "安排任务" : "去写一封"}
                      </Link>
                    )}
                    {assigned && !agent && (
                      <Link to={DRILL_PATH} state={{ rehearsalRecipientID: person.id }}
                        data-next={next === "practice" || undefined}>
                        <MailCheck size={16} aria-hidden="true" />{person.handoff?.confirmed ? "查看演练" : "去演练"}
                      </Link>
                    )}
                    {agent ? (
                      <Button size="sm" variant="ghost" onClick={() => onDeviceKey(person)}>
                        <KeyRound size={16} aria-hidden="true" />查看本机密钥
                      </Button>
                    ) : (
                      <Button size="sm" variant="ghost" data-next={next === "paper" || undefined} onClick={() => onPaper(person)}>
                        <FileText size={16} aria-hidden="true" />{saved ? "查看纸卡" : "预览并导出"}
                      </Button>
                    )}
                  </>
                }
                onRemove={() => onRemove(person)}
              />
            );
          })}
        </div>
      )}
    </div>
  );
}
