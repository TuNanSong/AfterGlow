import { afterEach, describe, expect, it, vi } from "vitest";
import { checkVaultWrite, type VaultWrite } from "./vaultReceipt";

const summary = {
  id: "letter", item_version: 4, title_label: "相册的背面", category: "letter" as const, ownership_mode: "RECIPIENTS" as const,
  grants: [{ recipient_id: "a" }, { recipient_id: "b" }],
};
const owner = {
  id: summary.id, item_version: 4, wrapped_dek_owner: { nonce_b64url: "n", ciphertext_b64url: "w" },
  payload: { nonce_b64url: "p", ciphertext_b64url: "c", aad_b64url: "a", ciphertext_sha256_b64url: "s" },
};
const sent: VaultWrite = { ...summary, ...owner };
const response = (data: unknown) => Response.json({ ok: true, data });
const read = (value = sent) => checkVaultWrite(value, new AbortController().signal);

afterEach(() => vi.unstubAllGlobals());
describe("reconcile an uncertain save without replay", () => {
  it("confirms the exact revision and audience, independent of grant order", async () => {
    const fetch = vi.fn().mockResolvedValueOnce(response([{...summary, grants: [...summary.grants].reverse()}])).mockResolvedValueOnce(response(owner));
    vi.stubGlobal("fetch", fetch);
    expect(await read()).toMatchObject({ state: "confirmed", item: { id: summary.id } });
    expect(fetch.mock.calls.map(([, init]) => init.method)).toEqual(["GET", "GET"]);
    expect(fetch.mock.calls[1][1].headers.get("If-Match")).toBe('"4"');
  });
  it.each([{ title_label: "另一封" }, { category: "other" }, { item_version: 5 }, { ownership_mode: "SELF_ONLY" },
    { grants: [{recipient_id: "a"}] }, { grants: [{recipient_id: "a"}, {recipient_id: "a"}] }])("keeps a different letter open %o", async changes => {
    const fetch = vi.fn().mockResolvedValueOnce(response([{...summary, ...changes}]));
    vi.stubGlobal("fetch", fetch);
    expect((await read()).state).toBe("different");
    expect(fetch).toHaveBeenCalledTimes(1);
  });
  it.each([{item_version: 5}, { payload: { ...owner.payload, ciphertext_b64url: "other" } },
    { wrapped_dek_owner: { ...owner.wrapped_dek_owner, nonce_b64url: "other" } }])("refuses a conflicting envelope %o", async changes => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(response([summary])).mockResolvedValueOnce(response({...owner, ...changes})));
    expect((await read()).state).toBe("different");
  });
  it("distinguishes a missing new write, old version, deleted item, and unavailable server", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(response([])).mockResolvedValueOnce(response([{...summary, item_version: 3}]))
      .mockResolvedValueOnce(response([])).mockRejectedValueOnce(new Error("lost")));
    expect((await read({...sent, item_version: 1})).state).toBe("unseen");
    expect((await read()).state).toBe("unseen");
    expect((await read()).state).toBe("different");
    expect((await read()).state).toBe("unknown");
  });
});
