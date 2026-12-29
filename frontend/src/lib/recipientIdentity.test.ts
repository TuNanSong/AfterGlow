import { describe, expect, it } from "vitest";
import { differentSalutation, ownerLabel, recipientHints } from "./recipientIdentity";

const first = { id: "person-a", status: "ACTIVE", label: "小满", email: "family.a@example.invalid" } as const;
const other = { ...first, id: "person-b", label: "小 满", email: "family.b@example.invalid" };

describe("owner-only name disambiguation", () => {
  it("leaves unique names alone, including when a namesake was revoked", () => {
    const hints = recipientHints([first, { ...other, status: "REVOKED" }]);
    expect(hints.size).toBe(0);
    expect(ownerLabel(first, hints)).toBe("小满");
  });
  it("uses a different hint even when people share an address prefix", () => {
    const hints = recipientHints([first, other]);
    expect(hints.get(first.id)?.short).not.toBe(hints.get(other.id)?.short);
    expect(hints.get(first.id)?.detail).toBe(first.email);
    expect(ownerLabel(first, hints)).toContain(".a");
    expect(recipientHints([other, first])).toEqual(hints);
  });
  it("distinguishes matching local parts, including domain names with the same prefix", () => {
    const another = { ...other, email: "family.a@example.test" };
    const hints = recipientHints([first, another]);
    expect(hints.get(first.id)?.short).not.toBe(hints.get(another.id)?.short);
    const domain = { ...other, email: "family.a@home.invalid" };
    expect(recipientHints([first, domain]).get(domain.id)?.short).toBe("@home");
  });
  it("keeps the distinguishing letters visible on a narrow header", () => {
    const people = ["east", "west"].map(suffix => ({
      ...first, id: suffix, email: "same.home.same.home." + suffix + ".address@example.invalid",
    }));
    const hints = recipientHints(people);
    expect(hints.get("east")?.short).not.toBe(hints.get("west")?.short);
    expect(hints.get("east")?.short).toContain("east");
    expect(hints.get("west")?.short).toContain("west");
    expect(hints.get("east")?.short.length).toBeLessThanOrEqual(8);
    expect(hints.get("west")?.detail).toBe(people[1].email);
  });
  it("keeps three namesakes distinct when one address fragment cannot identify everyone", () => {
    const people = ["a.home", "a.work", "b.home"].map(id => ({
      ...first, id, email: id[0] + ".same.prefix." + id.slice(2) + ".same.suffix@example.invalid",
    }));
    const hints = recipientHints(people);
    expect(new Set([...hints.values()].map(h => h.short)).size).toBe(3);
    expect([...hints.values()].every(h => h.short.length <= 8)).toBe(true);
    expect(recipientHints([...people].reverse())).toEqual(hints);
  });
  it("never exposes synthetic addresses and keeps the original contact unchanged", () => {
    const mac = { ...other, recipient_kind: "AGENT", email: "device@agent.afterglow.internal" } as const;
    const hints = recipientHints([first, mac]);
    expect(hints.get(mac.id)?.detail).toBe("本机伴侣");
    expect(JSON.stringify([...hints])).not.toContain("agent.afterglow");
    expect(mac.label).toBe("小 满");
  });
});

describe("a salutation is a private hint, never a recipient assignment", () => {
  const to = { ...first, id: "to", label: "苏禾", email: "paper@example.invalid" };
  it.each(["小满，\n一件小事", " \n 小 满：\r\n一件小事", "小满!", "小满,\n"])("flags only a known greeting on its own line %s", text => {
    expect(differentSalutation(text, [first, to], [to.id])).toEqual({ greeted: "小满", selected: "苏禾" });
  });
  it.each(["", "小满", "小满，今天吃了什么？", "苏禾，\n小满，", "你们俩，", "小满、苏禾：", "给小满的一封信", " ".repeat(509) + "小满，今天"])("does not parse narration %s", text => {
    expect(differentSalutation(text, [first, to], [to.id])).toBeUndefined();
  });
  it("skips missing, ambiguous, matching, device-only and revoked contacts", () => {
    for (const ids of [[], ["unknown"], [first.id], [first.id, to.id]]) {
      expect(differentSalutation("小满，", [first, to], ids)).toBeUndefined();
    }
    for (const roster of [
      [first, other, to], [{ ...first, status: "REVOKED" }, to],
      [{ ...first, recipient_kind: "AGENT" }, to], [first, { ...to, recipient_kind: "AGENT" }],
      [first, { ...to, status: "REVOKED" }], [first, other],
    ] as const) {
      expect(differentSalutation("小满，", roster, [to.id])).toBeUndefined();
    }
    expect(differentSalutation("小满，", [first, other], [other.id])).toBeUndefined();
  });
});
