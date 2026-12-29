import { afterEach, describe, expect, it, vi } from "vitest";
import { checkPostWrite, postProblem, type PostWrite } from "./publicDraft";

const sent: PostWrite = { id: "id-a", slug: "", title: "小院", author_display_name: "", content_markdown: " 正文\n", tags: ["纪念"], status: "DRAFT", publish_on_release: false };
const saved = { ...sent, content_markdown: "正文", slug: "letter-123", author_display_name: "小北", updated_utc: "a", created_utc: "a",
  owner_signature_b64url: "", published_release_id: "", published_utc: "" };
afterEach(() => vi.unstubAllGlobals());
describe("public drafts", () => {
  it("allows UTF-8 boundaries without losing bytes", () => {
    expect(postProblem({ ...sent, title: "信".repeat(66) + "ab", author_display_name: "名".repeat(26) + "xy",
      tags: Array(12).fill("字".repeat(10) + "ab"), content_markdown: "x".repeat(256 * 1024) })).toBeNull();
  });
  it.each([
    ["title", { title: "信".repeat(67) }], ["author", { author_display_name: "名".repeat(27) }],
    ["tags", { tags: ["a", "字".repeat(11)] }], ["tags", { tags: Array(13).fill("旧事") }],
    ["body", { content_markdown: "x".repeat(256 * 1024 + 1) }], ["slug", { slug: "abc-" }],
  ])("rejects overlong or invalid %s before saving", (field, extra) => {
    expect(postProblem({ ...sent, ...extra })?.field).toBe(field);
  });
  it("reads back the correct draft including the server's default author and slug", async () => {
    const fetch = vi.fn().mockResolvedValueOnce(Response.json({ ok: true, data: [saved] }));
    vi.stubGlobal("fetch", fetch);
    expect((await checkPostWrite(sent, null, "小北")).state).toBe("confirmed");
    expect(fetch.mock.calls[0][1].method).toBe("GET");
  });
  it.each([{status: "SCHEDULED"}, {publish_on_release: true}, {tags: []}, {author_display_name: "另一个人"}, {content_markdown: "不同"}])("keeps conflicting post open %o", async extra => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(Response.json({ok: true, data: [{...saved, ...extra}]})));
    expect((await checkPostWrite(sent, null, "小北")).state).toBe("different");
  });
  it("distinguishes unseen changes from a lost connection", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(Response.json({ok: true, data: [saved]})).mockRejectedValueOnce(new Error("lost")));
    expect((await checkPostWrite({...sent, title: "新标题"}, saved, "小北")).state).toBe("unseen");
    expect((await checkPostWrite(sent, null, "小北")).state).toBe("unknown");
  });
});
