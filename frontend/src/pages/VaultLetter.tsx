import { useLayoutEffect, useRef, useState, type RefObject } from "react";
import { Field } from "../components/ui";
import { ArrowLeft, ArrowRight, ChevronDown, ChevronRight, Feather, Pencil, RotateCw, Type, X } from "lucide-react";
import { ContactAddress } from "../components/ContactAddress";
import osmanthus from "../components/Osmanthus.svg?inline";
import { differentSalutation, type RecipientHint } from "../lib/recipientIdentity";
import type { Recipient } from "../types";
import type { Passage } from "./useWritingSurface";

function Postage() {
  return <img className="letter-postage" src={osmanthus} alt="" width="132" height="108" draggable={false} />;
}

// A prompt is a question beside an empty sheet. It is never draft text.
const openings = [
  "最近哪一天，你愿意再过一遍？",
  "翻到哪张老照片，你会笑出声？",
  "有哪句谢谢，当时没来得及说？",
  "一想到家，你会听见什么声音？",
  "哪道菜让你想起一个人？",
] as const;

function LetterStarter() {
  const [index, setIndex] = useState(-1);
  return (
    <div className="letter-starter">
      {index >= 0 && <span className="font-serif-cn" role="status">{openings[index]}</span>}
      <button type="button" onClick={() => setIndex(n => (n + 1) % openings.length)}>
        {index < 0 ? <><Feather size={15} aria-hidden="true" />从哪儿写起？</> :
          <><RotateCw size={14} aria-hidden="true" />换一句</>}
      </button>
      {index >= 0 && <button type="button" aria-label="收起提问" onClick={() => setIndex(-1)}><X size={16} aria-hidden="true" /></button>}
    </div>
  );
}

type WritingProps = {
  title: string;
  onTitle: (value: string) => void;
  invalid?: string;
  text?: {
    message: string;
    letter: boolean;
    field: RefObject<HTMLTextAreaElement | null>;
    onChange: (value: string) => void;
  };
};

export function WritingPaper({ title, onTitle, invalid, text }: WritingProps) {
  const subject = (
    <Field label="标题" className="vault-editor-subject" required hint="标题和分类未加密，请避开隐私。">
      <input data-editor-field="title" aria-required="true" autoComplete="off"
        aria-invalid={invalid === "title" || undefined}
        aria-errormessage={invalid === "title" ? "vault-editor-error" : undefined}
        className="input font-serif-cn" value={title} onChange={e => onTitle(e.target.value)}
        placeholder={text?.letter ? "给这封信起个名字" : "给这份内容起个名字"} />
    </Field>
  );
  if (!text) return subject;
  return (
    <div className="letter-writing">
      <div className="letter-head">{subject}{text.letter && <Postage />}</div>
      <Field label="正文" required className="vault-manuscript">
        <textarea ref={text.field} data-editor-field="body" rows={7}
          autoComplete="off" spellCheck={false} aria-required="true"
          aria-invalid={invalid === "body" || undefined}
          aria-errormessage={invalid === "body" ? "vault-editor-error" : undefined}
          className="input vault-letter-body font-serif-cn" value={text.message}
          onChange={e => text.onChange(e.target.value)} placeholder="写下想说的话……" />
      </Field>
      {!text.message && text.letter && <LetterStarter />}
    </div>
  );
}

export function ReadingSize({ large, onToggle }: { large: boolean; onToggle: () => void }) {
  const anchor = useRef<{ reader: HTMLElement; caret: Range; y: number } | null>(null);
  function resize(button: HTMLButtonElement) {
    const reader = button.closest('[role="dialog"]')?.querySelector<HTMLElement>(".print-modal-body");
    const paper = reader?.querySelector<HTMLElement>(".vault-reading");
    if (reader && paper?.firstChild && reader.scrollTop > 1) {
      const view = reader.getBoundingClientRect();
      const rect = paper.getBoundingClientRect();
      const y = Math.min(rect.bottom - 3, Math.max(rect.top + 3, view.top + view.height / 2));
      const x = rect.left + 6;
      const point = document.caretPositionFromPoint?.(x, y);
      const fallback = point ? null : document.caretRangeFromPoint?.(x, y);
      const node = point?.offsetNode ?? fallback?.startContainer;
      const offset = point?.offset ?? fallback?.startOffset;
      if (node === paper.firstChild && offset !== undefined) {
        const caret = document.createRange();
        caret.setStart(node, offset);
        caret.collapse(true);
        const row = caret.getClientRects()[0];
        if (row) anchor.current = { reader, caret, y: row.top };
      }
    }
    onToggle();
  }
  useLayoutEffect(() => {
    const previous = anchor.current;
    if (!previous) return;
    anchor.current = null;
    const row = previous.caret.getClientRects()[0];
    if (row) previous.reader.scrollTop += row.top - previous.y;
  }, [large]);

  return (
    <button type="button" className="letter-size" aria-pressed={large} aria-label="大字阅读" onClick={event => resize(event.currentTarget)}>
      <Type size={16} aria-hidden="true" />大字
    </button>
  );
}

type Correspondence = {
  title: string;
  body: string;
  self: boolean;
  ids: readonly string[];
  people: readonly Recipient[];
  hints: ReadonlyMap<string, RecipientHint>;
  large: boolean;
  stationery?: boolean;
  date?: string;
  review?: () => void;
  discrepancy?: ReturnType<typeof differentSalutation>;
};

function Address({ self, ids, people, hints, review }: Pick<Correspondence, "self" | "ids" | "people" | "hints" | "review">) {
  if (self) return <>仅自己封存</>;
  if (!ids.length) return <>尚未选择接收人</>;
  const roster = new Map(people.map(person => [person.id, person]));
  const names = ids.map(id => {
    const person = roster.get(id);
    if (!person) return <span className="letter-unknown" key={id}>接收人待核对</span>;
    const detail = hints.get(id)?.detail ?? (person.recipient_kind === "AGENT"
      ? "本机伴侣" : review ? person.email : "");
    return (
      <span className="letter-identity" key={id}>
        {ids.length === 1 && "留给 "}<bdi>{person.label}</bdi>
        {detail && <ContactAddress className="letter-contact" value={detail} />}
      </span>
    );
  });
  // Each contact can wrap with their own address, even when names match.
  if (ids.length === 2) return <span className="letter-pair">留给<span>{names}</span></span>;
  return <>{names}</>;
}

export function CheckGreeting({ names, onReview }: {
  names: NonNullable<ReturnType<typeof differentSalutation>>;
  onReview?: () => void;
}) {
  return (
    <button className="letter-caution" type="button" onClick={onReview}>
      <span className="letter-question">开头写着<bdi>{names.greeted}</bdi>，留给<bdi>{names.selected}</bdi>吗？</span>
      <span>核对<ChevronRight size={14} aria-hidden="true" /></span>
    </button>
  );
}

export function VaultLetter(props: Correspondence) {
  const { title, body, self, ids, review, date, large, discrepancy } = props;
  const more = !self && ids.length > 2;
  return (
    <div className="letter-page" data-letter-page="" data-large={large}>
      <div className="letter-head">
        <div>
          <h3 className="font-serif-cn" dir="auto">{title.trim() || "未命名的信"}</h3>
          <div className="letter-meta">
            {more ? (
              <details className="letter-names">
                <summary>留给 {ids.length} 位接收人<ChevronDown size={14} aria-hidden="true" /></summary>
                <Address {...props} />
              </details>
            ) : <Address {...props} />}
            {date && <span className="letter-date">更新于 {date}</span>}
          </div>
        </div>
        {props.stationery !== false && <Postage />}
      </div>
      {discrepancy && <CheckGreeting names={discrepancy} onReview={review} />}
      <article className="vault-reading font-serif-cn">{body}</article>
    </div>
  );
}

// The single text node uses the same UTF-16 offsets as the textarea.
// Only offsets survive the switch back to the editor.
function passageIn(article: HTMLElement | null): Passage | undefined {
  const selection = window.getSelection();
  if (!article || !selection || selection.isCollapsed || selection.rangeCount !== 1) return;
  const range = selection.getRangeAt(0);
  if (range.startContainer !== article.firstChild || range.endContainer !== article.firstChild) return;
  const line = range.getClientRects()[0];
  if (line) return { start: range.startOffset, end: range.endOffset, offset: line.top - article.getBoundingClientRect().top };
}

type TrialProps = Correspondence & {
  review: () => void;
  resume: (passage?: Passage) => void;
  onToggle: () => void;
};

export function LetterTrial(props: TrialProps) {
  const page = useRef<HTMLDivElement>(null);
  const [hasSelection, setHasSelection] = useState(false);
  const { discrepancy } = props;
  const pressed = useRef<Passage | undefined>(undefined);
  const selection = () => passageIn(page.current?.querySelector(".vault-reading") ?? null);

  useLayoutEffect(() => {
    const scroller = page.current?.closest<HTMLElement>(".print-modal-body");
    if (scroller) scroller.scrollTop = 0;
    page.current?.focus({ preventScroll: true });
    const changed = () => setHasSelection(Boolean(selection()));
    document.addEventListener("selectionchange", changed);
    return () => document.removeEventListener("selectionchange", changed);
  }, []);

  return (
    <div className="letter-trial vault-reader" tabIndex={-1} ref={page} role="region" aria-label="本机试读">
      <div className="letter-trial-tools">
        <button type="button" onClick={() => props.resume()}><ArrowLeft size={16} aria-hidden="true" />继续写</button>
        <span>本机试读</span>
        <ReadingSize large={props.large} onToggle={props.onToggle} />
      </div>
      <VaultLetter {...props} />
      <div className="letter-trial-after">
        <span>试读不会保存或寄出。选中正文可修改。</span>
        {!discrepancy && (
          <button type="button" onClick={props.review}>
            {props.self || !props.ids.length ? "选择收信人" : "核对收信人"}
            <ArrowRight size={15} aria-hidden="true" />
          </button>
        )}
      </div>
      <div className="letter-edit-selection">
        {hasSelection && (
          <button type="button" onMouseDown={event => event.preventDefault()}
            onPointerDown={() => { pressed.current = selection(); }}
            onPointerCancel={() => { pressed.current = undefined; }}
            onClick={() => {
              const range = selection() ?? pressed.current;
              pressed.current = undefined;
              if (range) props.resume(range);
            }}>
            <Pencil size={15} aria-hidden="true" />修改选中内容
          </button>
        )}
      </div>
    </div>
  );
}
