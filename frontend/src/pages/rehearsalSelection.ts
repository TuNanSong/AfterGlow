import type { Recipient } from "../types";

type Person = Pick<Recipient, "id" | "status" | "recipient_kind">;
export type RehearsalSelection = { id: string; unavailable: boolean };

// A missing or revoked hand-off must never silently select a different person.
export function resolveRehearsalSelection(
  current: RehearsalSelection | null,
  requested: string | null,
  recipients: Person[],
): RehearsalSelection {
  const available = recipients.filter(person => person.status === "ACTIVE" && person.recipient_kind !== "AGENT");
  if (current?.unavailable) return current;
  if (current?.id) {
    return available.some(person => person.id === current.id) ? current : { id: "", unavailable: true };
  }
  if (current === null && requested !== null) {
    const person = available.find(person => person.id === requested && person.recipient_kind === "HUMAN");
    return person ? { id: person.id, unavailable: false } : { id: "", unavailable: true };
  }
  return available.length === 1 ? { id: available[0].id, unavailable: false } : current ?? { id: "", unavailable: false };
}
