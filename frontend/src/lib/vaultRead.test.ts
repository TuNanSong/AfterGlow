import { afterEach, describe, expect, it, vi } from "vitest";
import { listVault, ownerEnvelope } from "./vaultRead";
import type { VaultSummary } from "../types";

const item: VaultSummary = {
  id: "letter-1", item_version: 7, category: "letter", title_label: "家书",
  grants: [{ recipient_id: "r1" }], created_utc: "", updated_utc: "",
};
const response = (data: unknown) => Response.json({ ok: true, data });

afterEach(() => vi.unstubAllGlobals());
describe("vault list and selected owner item", () => {
  it("never asks the list to send ciphertext, even for a multi-recipient letter", async () => {
    const fetch = vi.fn().mockResolvedValueOnce(response([item]));
    vi.stubGlobal("fetch", fetch);
    expect(await listVault()).toEqual([item]);
    expect(fetch.mock.calls[0][0]).toBe("/api/v1/vault/items?view=summary");
    expect(fetch).toHaveBeenCalledTimes(1);
  });
  it("requests only one selected revision", async () => {
    const fetch = vi.fn().mockResolvedValueOnce(response({ ...item, payload: {}, wrapped_dek_owner: {} }));
    vi.stubGlobal("fetch", fetch);
    await ownerEnvelope(item);
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe("/api/v1/vault/items/letter-1");
    expect(init.headers.get("If-Match")).toBe('"7"');
  });
  it.each([{...item,id:"another"}, {...item,item_version:8}])("refuses a wrong or stale envelope", async other => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(response(other)));
    await expect(ownerEnvelope(item)).rejects.toMatchObject({status:409,code:"VAULT_ITEM_CHANGED"});
  });
});
