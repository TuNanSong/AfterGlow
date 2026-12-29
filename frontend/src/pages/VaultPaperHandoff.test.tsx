import type { ReactNode } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { EmergencyCardModal } from "../components/EmergencyCard";
import * as crypto from "../crypto";
import type { Recipient } from "../types";
import { VaultPaperHandoff } from "./VaultPaperHandoff";
import { paperConfirmation, preparePaperCard, samePaper } from "./VaultPaperHandoffFlow";

const auth = vi.hoisted(() => ({
  vault: { kek: new Uint8Array(32) } as { kek: Uint8Array } | null,
  profile: { owner_sign_pub_b64url: "" },
}));
vi.mock("../components/AuthContext", () => ({ useAuth: () => auth }));
vi.mock("../components/Toast", () => ({ useToast: () => ({ toast: vi.fn() }) }));
// Keep the actual form controls. Only replace the portal, which needs a browser.
vi.mock("../components/ui", async importOriginal => ({
  ...await importOriginal<typeof import("../components/ui")>(),
  Modal: ({ title, children, footer }: { title: string; children: ReactNode; footer?: ReactNode }) => (
    <section><h2>{title}</h2>{children}{footer}</section>
  ),
}));

const person: Recipient = {
  id: "first", label: "示例甲", email: "first@example.test", recipient_kind: "HUMAN",
  claim_key_id: "fixture", wrapped_claim_key_owner_json: "{}", card_printed_utc: "",
  decryptor_verified_utc: "", status: "ACTIVE", created_utc: "", updated_utc: "",
};
const other = { ...person, id: "second", email: "second@example.test", recipient_kind: undefined };
const agent = { ...person, id: "device", recipient_kind: "AGENT" as const };
const saved = { ...person, id: "saved", card_printed_utc: "2026-12-28T00:00:00Z" };
const removed = { ...person, id: "revoked", status: "REVOKED" as const };
const ownerPub = crypto.encodeBase64URL(crypto.randomBytes(32));
const kek = crypto.randomBytes(32);
const send = vi.fn<typeof fetch>();

beforeEach(() => {
  auth.vault = { kek };
  auth.profile.owner_sign_pub_b64url = ownerPub;
  vi.stubGlobal("fetch", send.mockReset());
});
afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("信匣的应急纸卡入口", () => {
  const render = (...recipients: Recipient[]) => renderToStaticMarkup(
    <VaultPaperHandoff recipients={recipients} onSaved={vi.fn()} onClose={vi.fn()} />,
  );

  it("只有一位待保存的亲友时直接打开，多位同名亲友可按邮箱选择", () => {
    const single = render(person, agent, saved, removed);
    expect(single).toContain("正在打开纸卡");
    expect(single).not.toContain("选择收信人");
    const list = render(person, other, agent, removed, saved);
    expect(list).toContain("选择收信人");
    expect(list).toContain(person.email);
    expect(list).toContain(other.email);
    expect(list.match(/<button/g)).toHaveLength(2);
    expect(send).not.toHaveBeenCalled();
  });

  it("已上锁、没有待办或收信人状态变化时不显示上一张纸卡", () => {
    expect(render(agent, saved, removed)).toBe("");
    auth.vault = null;
    expect(render(person)).toBe("");
    expect(render(person, other)).toBe("");
    expect(samePaper({ ...person }, person)).toBe(true);
    for (const changed of [other, agent, saved, removed, { ...person, email: other.email },
      { ...person, claim_key_id: "changed" }, { ...person, wrapped_claim_key_owner_json: "changed" }]) {
      expect(samePaper(changed, person)).toBe(false);
    }
  });
});

describe("本地打开纸卡", () => {
  it("沿用亲友页的密钥封装和纸卡弹窗，查看不会提交保存记录", async () => {
    const key = crypto.randomBytes(32);
    const wrapped = await crypto.wrapKeyWithKEK(kek, key, crypto.lenPrefix(crypto.utf8("afterglow-claim-key-owner-v1")));
    const target = { ...person, claim_key_id: await crypto.computeClaimKeyID(key), wrapped_claim_key_owner_json: JSON.stringify(wrapped) };
    const data = await preparePaperCard(target, kek, ownerPub, new AbortController().signal);
    expect(data.claimPaper === crypto.encodePaperKey("AGCK1", key)).toBe(true);
    expect(data.fingerprint).toBe(await crypto.computePublicKeyFingerprint(crypto.decodeBase64URL(ownerPub)));
    const confirm = vi.fn(async () => {});
    const html = renderToStaticMarkup(<EmergencyCardModal data={data} onClose={vi.fn()} onPrinted={confirm} />);
    for (const action of ["下载 PDF", "直接打印", "我已保存或打印"]) expect(html.includes(action)).toBe(true);
    expect(confirm).not.toHaveBeenCalled();
    expect(send).not.toHaveBeenCalled();
  });

  it.each(["关闭", "纸卡编号不匹配"])("%s 时丢弃解开的内容并清理临时字节", async reason => {
    const controller = new AbortController();
    const key = crypto.randomBytes(32);
    vi.spyOn(crypto, "unwrapKeyWithKEK").mockImplementationOnce(async () => {
      if (reason === "关闭") controller.abort();
      return key;
    });
    await expect(preparePaperCard(person, kek, ownerPub, controller.signal)).rejects.toThrow();
    expect(key.every(byte => byte === 0)).toBe(true);
    expect(send).not.toHaveBeenCalled();
  });
});

describe("纸卡确认", () => {
  it("明确确认仅提交一次，收到 updated 后才回报指定的人，绝不标记演练通过", async () => {
    const saved = vi.fn();
    send.mockResolvedValueOnce(Response.json({ ok: true, data: { updated: true } }));
    const confirm = paperConfirmation(person, new AbortController().signal);
    expect(send).not.toHaveBeenCalled();
    const first = confirm(saved);
    expect(saved).not.toHaveBeenCalled();
    await Promise.all([first, confirm(saved)]);
    expect(send).toHaveBeenCalledTimes(1);
    const [url, options] = send.mock.calls[0];
    expect(url).toBe("/api/v1/recipients/first");
    expect(options?.method).toBe("PATCH");
    expect(JSON.parse(String(options?.body))).toEqual({ mark_card_printed: true, mark_decryptor_verified: false, expected_claim_key_id: person.claim_key_id });
    expect(saved).toHaveBeenCalledExactlyOnceWith(person.id);
  });

  it.each([{ ok: true }, { ok: true, data: { updated: false } }, { ok: false }])("未取得有效确认时不回调", async reply => {
    send.mockResolvedValueOnce(Response.json(reply));
    const saved = vi.fn();
    await expect(paperConfirmation(person, new AbortController().signal)(saved)).rejects.toThrow();
    expect(saved).not.toHaveBeenCalled();
  });

  it("打开后换卡，旧纸卡不能替新纸卡确认", async () => {
    send.mockResolvedValueOnce(Response.json({
      ok: false, error: { code: "RECIPIENT_CARD_CHANGED", message: "纸卡已更换" },
    }, { status: 409 }));
    const saved = vi.fn();
    await expect(paperConfirmation(person, new AbortController().signal)(saved)).rejects
      .toMatchObject({ code: "RECIPIENT_CARD_CHANGED", status: 409 });
    expect(saved).not.toHaveBeenCalled();
  });

  it("先关闭不发请求，记录中上锁拒绝迟到的成功响应", async () => {
    const controller = new AbortController();
    const saved = vi.fn();
    send.mockResolvedValueOnce(Response.json({ ok: true, data: { updated: true } }));
    const recording = paperConfirmation(person, controller.signal)(saved);
    controller.abort();
    await expect(recording).rejects.toThrow();
    await expect(paperConfirmation(other, controller.signal)(saved)).rejects.toThrow();
    expect(send).toHaveBeenCalledTimes(1);
    expect(saved).not.toHaveBeenCalled();
  });
});
