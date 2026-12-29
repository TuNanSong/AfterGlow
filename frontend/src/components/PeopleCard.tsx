import { ContactAddress } from "./ContactAddress";
import { useId, useState } from "react";
import type { ReactNode } from "react";
import { Link } from "react-router-dom";
import { ChevronRight, Copy, Ellipsis, FileText, Laptop, PenLine, Trash2 } from "lucide-react";
import { Modal } from "./ui";
import { useToast } from "./Toast";
import { copyText } from "../lib/utils";
import "./PeopleCards.css";

type Kind = "recipient" | "agent" | "witness";

const graphemes = typeof Intl.Segmenter === "function"
  ? new Intl.Segmenter(undefined, { granularity: "grapheme" }) : undefined;

function PeopleMark({ kind, name }: { kind: Kind; name: string }) {
  if (kind === "recipient") {
    const label = name.trim();
    const initial = graphemes?.segment(label).containing(0)?.segment ?? Array.from(label)[0];
    return (
      <span className="people-card-mark recipient-seal font-serif-cn" aria-hidden="true">
        <svg viewBox="0 0 48 48" fill="none">
          <path d="M7.5 3.8Q19 2.7 39.9 3.4Q44.6 3.3 44.6 8L44.9 39.6Q44.9 44.7 39.4 44.5L8.3 44.7Q3.4 44.5 3.6 39.8L3.1 9Q3 4.2 7.5 3.8Z" fill="currentColor" fillOpacity=".045" stroke="currentColor" strokeWidth="1.4" />
          <path d="M6.5 19 6.4 8.2Q6.4 6.9 8 6.9L28 6.5M41.6 28.5V40Q41.6 41.4 40 41.4L22 41.6" stroke="currentColor" strokeOpacity=".65" strokeLinecap="round" />
        </svg>
        <bdi>{initial}</bdi>
      </span>
    );
  }
  if (kind === "agent") {
    return <span className="people-card-mark people-mac-mark" aria-hidden="true"><Laptop size={22} strokeWidth={1.7} /></span>;
  }
  return (
    <svg className="people-card-mark" viewBox="0 0 56 56" fill="none" aria-hidden="true">
      <rect width="56" height="56" rx="16" fill="var(--paper-inset)" />
      <g stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round">
        <path d="M28 12c4 3 8 4.5 13 5.5v9.4c0 8-5.7 13-13 17-7.3-4-13-9-13-17v-9.4c5-1 9-2.5 13-5.5Z" fill="var(--paper-sheet)" />
        <circle cx="28" cy="25" r="4" fill="#eab886" stroke="none" />
        <path d="M21 34a7.7 7.7 0 0 1 14 0" />
      </g>
    </svg>
  );
}

export function PeopleCard({
  kind, name, identity, status, contact, actions, onRemove, email, recipientID, itemCount,
}: {
  kind: Kind;
  name: string;
  identity?: string;
  email?: string;
  recipientID?: string;
  itemCount?: number;
  status: ReactNode;
  contact: ReactNode;
  actions?: ReactNode;
  onRemove: () => void;
}) {
  const nameId = useId();
  const [manage, setManage] = useState(false);
  const { toast } = useToast();
  const heading = <h2 id={nameId} className="people-card-name font-serif-cn"><bdi>{name}</bdi></h2>;
  const labelledBy = identity ? `${nameId} ${nameId}-address` : nameId;
  // This includes ordinary letters even when the recipient is a Mac.
  const count = itemCount && itemCount > 0 ? `已托付 ${itemCount} 份` : null;
  const contactName = identity ? `${name} ${identity}` : name;
  return (
    <article className="card people-card p-4 sm:p-6" aria-labelledby={labelledBy} data-kind={kind}>
      <div className="people-card-body">
        <PeopleMark kind={kind} name={name} />
        {kind === "witness" ? heading : (
          <div className="recipient-heading">
            {heading}
            {recipientID && count && (
              <Link className="recipient-contents" to="/vault" state={{ filterRecipientID: recipientID }}
                aria-label={`${count}，查看${contactName}的内容`}>
                {count}<ChevronRight size={14} aria-hidden="true" />
              </Link>
            )}
          </div>
        )}
        <div id={`${nameId}-address`} className="people-card-contact">{contact}</div>
        <div className="people-card-status">{status}</div>
        {actions && <div className="people-card-actions" role="group" aria-labelledby={labelledBy}>{actions}</div>}
        <button
          type="button"
          className="people-card-more"
          aria-label={`管理 ${contactName}`}
          aria-haspopup="dialog"
          onClick={() => setManage(true)}
        >
          <Ellipsis size={20} aria-hidden="true" />
        </button>
        <Modal open={manage} title={name} description={identity && <ContactAddress value={identity} />} onClose={() => setManage(false)}>
          <div className="person-options">
            {recipientID && count && (
              <Link to="/vault" state={{ filterRecipientID: recipientID }}>
                <FileText size={17} aria-hidden="true" />查看已托付的 {itemCount} 份内容
              </Link>
            )}
            {recipientID && kind === "recipient" && (
              <Link to="/vault" state={{ composeRecipientID: recipientID }}>
                <PenLine size={17} aria-hidden="true" />写一封信
              </Link>
            )}
            {email && <button type="button" onClick={async () => {
              try {
                await copyText(email);
                setManage(false);
                toast("邮箱已复制");
              } catch {
                toast("复制失败，请手动复制邮箱。", "error");
              }
            }}><Copy size={17} aria-hidden="true" />复制邮箱</button>}
            {kind === "agent" && <Link to="/agents"><Laptop size={17} aria-hidden="true" />管理 Mac 伴侣</Link>}
            <button
              type="button"
              className="person-remove"
              onClick={() => { setManage(false); onRemove(); }}
              aria-label={`移除 ${name}`}
            >
              <Trash2 size={16} aria-hidden="true" />{kind === "witness" ? "移除见证人" : "移除接收人"}
            </button>
          </div>
        </Modal>
      </div>
    </article>
  );
}
