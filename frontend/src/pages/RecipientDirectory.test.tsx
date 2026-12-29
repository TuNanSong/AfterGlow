import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { describe, expect, it, vi } from "vitest";
import { recipientHints } from "../lib/recipientIdentity";
import type { Recipient } from "../types";
import { RecipientDirectory } from "./RecipientDirectory";

vi.mock("../components/Toast", () => ({ useToast: () => ({ toast: vi.fn() }) }));

const person: Recipient = {
  id: "home", label: "小满", email: "xiaoman.home@example.invalid", recipient_kind: "HUMAN",
  claim_key_id: "fixture", wrapped_claim_key_owner_json: "{}", card_printed_utc: "",
  decryptor_verified_utc: "", status: "ACTIVE", created_utc: "", updated_utc: "",
};
const assigned = { item_count: 1, confirmed: false, mock_mail: false };
const saved = { ...person, card_printed_utc: "2026-12-28T00:00:00Z" };

function render(...people: Recipient[]) {
  return renderToStaticMarkup(
    <MemoryRouter>
      <RecipientDirectory people={people} hints={recipientHints(people)}
        onPaper={vi.fn()} onDeviceKey={vi.fn()} onRemove={vi.fn()} />
    </MemoryRouter>,
  );
}

describe("托付通讯录", () => {
  it("没有进度时不猜测份数，只有纸卡时仍能开始写信", () => {
    const unknown = render(saved);
    expect(unknown).toContain("查看纸卡");
    expect(unknown).not.toMatch(/已托付|去写一封|暗号|演练/);
    const empty = render({ ...saved, handoff: { ...assigned, item_count: 0 } });
    expect(empty).toContain("去写一封");
    expect(empty).not.toMatch(/已托付|暗号|演练/);
  });

  it("明确区分纸卡、模拟能力、过期记录和真实核对", () => {
    const pending = render({ ...person, handoff: assigned });
    expect(pending).toContain("待导出纸卡");
    expect(pending).toContain("暗号待核对");
    const simulated = render({ ...saved, handoff: { ...assigned, mock_mail: true } });
    expect(simulated).toContain("仅可模拟演练");
    expect(simulated).not.toMatch(/暗号已核对|演练完成/);
    const old = render({ ...saved, handoff: assigned, decryptor_verified_utc: "2024-01-01T00:00:00Z" });
    expect(old).toContain("需重新演练");
    const confirmed = render({ ...saved, handoff: { ...assigned, confirmed: true, mock_mail: true } });
    expect(confirmed).toContain("暗号已核对");
    expect(confirmed).toContain("查看演练");
    expect(confirmed).not.toContain("仅可模拟演练");
  });

  it("同名人的内容入口能独立辨认，不把邮箱写进路径", () => {
    const work = { ...person, id: "work", email: "xiaoman.work@example.invalid", handoff: assigned };
    const view = render({ ...person, handoff: assigned }, work);
    expect(view).toContain(`已托付 1 份，查看小满 ${person.email}的内容`);
    expect(view).toContain(`已托付 1 份，查看小满 ${work.email}的内容`);
    expect(view.match(/href="\/vault"/g)).toHaveLength(2);
    expect(view).not.toMatch(/href="[^"]*@/);
  });

  it("Mac 只显示托付份数，不把普通信件误称任务，也不显示内部邮箱", () => {
    const view = render({ ...person, recipient_kind: "AGENT", handoff: assigned });
    expect(view).toContain("已托付 1 份");
    expect(view).toContain("查看本机密钥");
    expect(view).not.toContain(person.email);
    expect(view).not.toMatch(/已安排|纸卡|演练/);
  });
});
