import { describe, expect, it } from "vitest";
import { resolveRehearsalSelection } from "./rehearsalSelection";

const first = { id: "one", status: "ACTIVE", recipient_kind: "HUMAN" } as const;
const second = { ...first, id: "two" };
const agent = { ...first, id: "mac", recipient_kind: "AGENT" } as const;
const removed = { ...first, id: "past", status: "REVOKED" } as const;
const legacy = { id: "legacy", status: "ACTIVE" } as const;
const none = { id: "", unavailable: false };
const blocked = { id: "", unavailable: true };

describe("亲友演练入口", () => {
  it("只在进入时预选指定亲友，刷新时保留后续手选", () => {
    expect(resolveRehearsalSelection(null, second.id, [first, second])).toEqual({ id: second.id, unavailable: false });
    const picked = { id: first.id, unavailable: false };
    expect(resolveRehearsalSelection(picked, second.id, [first, second])).toEqual(picked);
  });
  it.each(["missing", "mac", "past", "legacy", ""])("不替无效目标 %s 选择其他人", requested => {
    expect(resolveRehearsalSelection(null, requested, [first, agent, removed])).toEqual(blocked);
    expect(resolveRehearsalSelection(null, requested, [first, legacy])).toEqual(blocked);
    expect(resolveRehearsalSelection(blocked, requested, [first])).toEqual(blocked);
  });
  it("旧选择失效时取消选择，刷新不补选", () => {
    const previous = { id: first.id, unavailable: false };
    const changed = resolveRehearsalSelection(previous, null, [second]);
    expect(changed).toEqual(blocked);
    expect(resolveRehearsalSelection(changed, null, [second])).toEqual(blocked);
  });
  it("直接进入时沿用单人默认，多人留空", () => {
    expect(resolveRehearsalSelection(null, null, [first, removed, agent])).toEqual({ id: first.id, unavailable: false });
    expect(resolveRehearsalSelection(null, null, [legacy])).toEqual({ id: legacy.id, unavailable: false });
    expect(resolveRehearsalSelection(null, null, [first, second])).toEqual(none);
    expect(resolveRehearsalSelection(null, null, [agent, removed])).toEqual(none);
  });
});
