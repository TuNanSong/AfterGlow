import type { Recipient } from "../types";

export interface RecipientHint {
  detail: string;
  short: string;
}

type Contact = Pick<Recipient, "id" | "status" | "label" | "email" | "recipient_kind">;

function nameKey(label: string) {
  return label.normalize("NFKC").replace(/\s+/g, "").toLowerCase();
}

// Keep the stored name intact. Extra context belongs to the owner UI only.
// Never pass these hints into a grant, an exported card or a URL.
export function recipientHints(people: readonly Contact[]) {
  const byName = new Map<string, Contact[]>();
  for (const person of people) {
    if (person.status !== "ACTIVE") continue;
    const key = nameKey(person.label);
    const group = byName.get(key) ?? [];
    group.push(person);
    byName.set(key, group);
  }
  const hints = new Map<string, RecipientHint>();
  for (const group of byName.values()) {
    if (group.length < 2) continue;
    const humans = group.filter(p => p.recipient_kind !== "AGENT" && p.email);
    const devices = group.filter(p => p.recipient_kind === "AGENT");
    for (const device of devices) {
      // Synthetic device mail addresses are internal. Show only the device type
      // and, when necessary, the end of its public identifier.
      const short = devices.length === 1 ? "Mac" : "Mac · " + device.id.slice(-6);
      hints.set(device.id, { short, detail: devices.length === 1 ? "本机伴侣" : short });
    }
    const addresses = humans.map(p => p.email.trim().toLowerCase());
    let shorten = [
      (mail: string) => mail.split("@")[0].slice(0, 5) + "…",
      (mail: string) => "…" + mail.split("@")[0].slice(-5).replace(/^[.+_-]+/, ""),
      (mail: string) => "@" + mail.slice(mail.lastIndexOf("@") + 1).split(".")[0].slice(0, 8),
    ].find(format => new Set(addresses.map(format)).size === addresses.length);
    // Shared family mailboxes often differ only in the middle. A long common
    // prefix cannot convey that difference in the narrow writing toolbar.
    if (!shorten) {
      const longest = addresses.reduce((n, address) => Math.max(n, address.length), 0);
      for (let end = 6; end <= longest; end++) {
        const start = end - 1;
        if (addresses.every(mail => mail[start] === addresses[0][start])) continue;
        const excerpt = (mail: string) => {
          const part = mail.slice(start).split(/[.+_@-]/)[0];
          if (part && part.length <= 5 && /[.+_@-]/.test(mail[start - 1])) return part;
          return "…" + mail.slice(start, start + 5).replace(/[.+_@-]+$/, "") + "…";
        };
        if (new Set(addresses.map(excerpt)).size !== addresses.length) continue;
        shorten = excerpt;
        break;
      }
    }
    // Three or more people may differ in separate parts of the address.
    // Show the fewest distinguishing characters we can find, in reading order.
    if (!shorten) {
      const positions: number[] = [];
      let groups = 1;
      for (let i = 0; i < Math.max(...addresses.map(a => a.length)) && positions.length < 4; i++) {
        const next = [...positions, i];
        const count = new Set(addresses.map(mail => next.map(k => mail[k] ?? "").join("…"))).size;
        if (count <= groups) continue;
        groups = count;
        positions.push(i);
        if (groups === addresses.length) {
          const readable = (mail: string) => positions.map((k, index) =>
            mail.slice(k, k + (positions.length === 2 ? 3 + index : 1)).split(/[.+_@-]/)[0]).join("…");
          shorten = new Set(addresses.map(readable)).size === addresses.length ? readable :
            mail => positions.map(k => mail[k] ?? "").join("…");
          break;
        }
      }
    }
    const order = shorten ? [] : humans.map(p => p.id).sort();
    humans.forEach((person, i) => {
      const short = shorten ? shorten(addresses[i]) : "同名 " + (order.indexOf(person.id) + 1);
      hints.set(person.id, { short, detail: person.email });
    });
  }
  return hints;
}

export function ownerLabel(person: Pick<Contact, "id" | "label">, hints: ReadonlyMap<string, RecipientHint>) {
  const hint = hints.get(person.id);
  return hint ? person.label + "（" + hint.short + "）" : person.label;
}

// A cue for the owner, never a rule for assigning grants. Only an unambiguous
// greeting on its own line is meaningful. Don't guess from the body or email.
export function differentSalutation(text: string, roster: readonly Contact[], selected: readonly string[]) {
  if (selected.length !== 1) return;
  const start = text.slice(0, 512).trimStart();
  if (text.length > 512 && !/[\r\n]/.test(start)) return;
  const line = start.split(/[\r\n]/, 1)[0].trim();
  const greeting = /^([^，,：:！!。？?、；;\r\n]+)[，,：:！!]$/u.exec(line);
  if (!greeting) return;
  const name = nameKey(greeting[1]);
  if (!name) return;
  const active = roster.filter(p => p.status === "ACTIVE");
  const to = active.find(p => p.id === selected[0]);
  if (!to || to.recipient_kind === "AGENT" || nameKey(to.label) === name) return;
  const matches = active.filter(p => nameKey(p.label) === name);
  if (matches.length !== 1 || matches[0].recipient_kind === "AGENT") return;
  return { greeted: matches[0].label, selected: to.label };
}
