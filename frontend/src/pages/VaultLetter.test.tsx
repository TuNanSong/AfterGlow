import { createRef } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import { differentSalutation, recipientHints } from "../lib/recipientIdentity";
import type { Recipient } from "../types";
import { LetterTrial, VaultLetter, WritingPaper } from "./VaultLetter";

const to: Recipient = {
  id: "a", label: "小满", email: "xiaoman@example.invalid", recipient_kind: "HUMAN",
  claim_key_id: "fixture", wrapped_claim_key_owner_json: "{}", card_printed_utc: "", decryptor_verified_utc: "",
  status: "ACTIVE", created_utc: "", updated_utc: "",
};
const other: Recipient = { ...to, id: "b", label: "苏禾", email: "suhe@example.invalid" };
const mac: Recipient = { ...to, id: "c", label: "书房 Mac", recipient_kind: "AGENT", email: "hidden@example.invalid" };
const people = [to, other, mac];
const letter = {
  title: "  去年的秋天  ", body: "小满，\n\n旧相册翻到第 5 页。", self: false, ids: [to.id],
  people, hints: recipientHints(people), large: false,
};
const plain = (markup: string) => markup.replace(/<img [^>]*>/g, "[stamp]").replace(/<wbr\/?>/g, "");

describe("写信和试读", () => {
  it("起笔提示只在空白信纸旁边，永远不写进正文", () => {
    const paper = (message: string, enabled = true) => plain(renderToStaticMarkup(
      <WritingPaper title="" onTitle={vi.fn()} text={{
        message, letter: enabled, field: createRef<HTMLTextAreaElement>(), onChange: vi.fn(),
      }} />,
    ));
    expect(paper("")).toContain("从哪儿写起？");
    expect(paper("")).toMatch(/<textarea [^>]*><\/textarea>/);
    expect(paper("落笔")).not.toContain("从哪儿写起？");
    expect(paper("", false)).not.toMatch(/从哪儿写起|stamp/);
    expect(paper("落笔")).toContain("标题和分类未加密");
  });

  it("试读只列所选地址，不包含保存控件；保存后的阅读页不重复普通邮箱", () => {
    const trial = plain(renderToStaticMarkup(<LetterTrial {...letter} review={vi.fn()} resume={vi.fn()} onToggle={vi.fn()} />));
    expect(trial).toContain(to.email);
    expect(trial).not.toContain(other.email);
    expect(trial).toContain("核对收信人");
    expect(trial).not.toMatch(/加密保存|type="submit"/);
    const saved = plain(renderToStaticMarkup(<VaultLetter {...letter} date="昨天" />));
    expect(saved).not.toContain(to.email);
    expect(saved).toContain("更新于 昨天");
    expect(saved).toContain(">去年的秋天</h3>");
    expect(saved).toContain(">" + letter.body + "</article>");
  });

  it("仅自己封存和缺失的接收人不会被混为一谈", () => {
    const self = plain(renderToStaticMarkup(<VaultLetter {...letter} self />));
    expect(self).toContain("仅自己封存");
    expect(self).not.toContain("留给 ");
    expect(plain(renderToStaticMarkup(<VaultLetter {...letter} ids={[]} />))).toContain("尚未选择接收人");
    expect(plain(renderToStaticMarkup(<VaultLetter {...letter} ids={["lost"]} />))).toContain("接收人待核对");
  });

  it("试读时只在已有收信人的情况下请人核对", () => {
    const renderTrial = (self: boolean, ids: string[]) => plain(renderToStaticMarkup(
      <LetterTrial {...letter} self={self} ids={ids} review={vi.fn()} resume={vi.fn()} onToggle={vi.fn()} />,
    ));
    for (const trial of [renderTrial(true, []), renderTrial(true, [to.id]), renderTrial(false, [])]) {
      expect(trial).toContain("选择收信人");
      expect(trial).not.toContain("核对收信人");
      expect(trial).not.toContain(to.email);
    }
    const selected = renderTrial(false, [to.id]);
    expect(selected).toContain("核对收信人");
    expect(selected).not.toContain("选择收信人");
  });

  it("同名时仅展示所选邮箱，设备显示类型，三人以上可以展开核对", () => {
    const duo = [to, { ...other, label: to.label }];
    const one = plain(renderToStaticMarkup(<VaultLetter {...letter} people={duo} hints={recipientHints(duo)} />));
    expect(one).toContain(to.email);
    expect(one).not.toContain(other.email);
    const pair = plain(renderToStaticMarkup(<VaultLetter {...letter} ids={["a", "b"]} people={duo}
      hints={recipientHints(duo)} review={vi.fn()} />));
    expect(pair).toContain(to.email);
    expect(pair).toContain(other.email);
    expect(pair).not.toContain("、");
    const many = plain(renderToStaticMarkup(<VaultLetter {...letter} ids={people.map(p => p.id)} review={vi.fn()} />));
    expect(many).toContain("<summary>留给 3 位接收人");
    expect(many).toContain("本机伴侣");
    expect(many).not.toContain(mac.email);
  });

  it("称呼不同时只出现一个核对入口，正文按原文呈现", () => {
    const ids = [other.id];
    const trial = plain(renderToStaticMarkup(<LetterTrial {...letter} ids={ids} large
      discrepancy={differentSalutation(letter.body, people, ids)} review={vi.fn()} resume={vi.fn()} onToggle={vi.fn()} />));
    expect(trial.match(/核对/g)).toHaveLength(1);
    expect(trial).toContain(other.email);
    expect(trial).toContain(letter.body);
    expect(trial).toContain('data-large="true"');
  });

  it("空标题有回退，信中看似标签的文字只能按原样阅读", () => {
    const saved = plain(renderToStaticMarkup(<VaultLetter {...letter} body={"<照片>\n  结尾"} title=" " />));
    expect(saved).toContain("未命名的信");
    expect(saved).toContain("&lt;照片&gt;\n  结尾");
  });
});
