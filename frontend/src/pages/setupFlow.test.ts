import { afterEach, describe, expect, it, vi } from "vitest";
import { checkSetupOutcome, submitSetup, validateIdentity, validateProtection } from "./setupFlow";

const identity = {
  bootstrap: "operator-configured-token",
  name: "小满",
  email: "someone+setup@example.org",
  loginPassword: "local-fixture-only",
};

const protection = {
  loginPassword: identity.loginPassword,
  vaultPassword: "a-different-local-fixture",
  soloMode: false,
  soloConfirmed: false,
  executorEnabled: false,
  executorID: "",
  executorEmail: "",
};

describe("first-use form", () => {
  it("accepts custom bootstrap tokens and reports the first invalid field", () => {
    expect(validateIdentity(identity)).toBeNull();
    expect(validateIdentity({ ...identity, bootstrap: " ", name: "" })?.field).toBe("bootstrap");
    expect(validateIdentity({ ...identity, name: " " })?.field).toBe("name");
    expect(validateIdentity({ ...identity, loginPassword: " ".repeat(30) })?.field).toBe("loginPassword");
  });

  it.each(["@", "@example.org", "owner@@example.org", "owner@", "a..b@example.org", "name <a@example.org>"])(
    "rejects incomplete owner and executor addresses before printing recovery cards (%s)",
    (email) => {
      expect(validateIdentity({ ...identity, email })?.field).toBe("email");
      expect(validateProtection({ ...protection, executorEnabled: true, executorID: "family", executorEmail: email })?.field)
        .toBe("executorEmail");
    },
  );

  it("keeps the two passwords distinct and requires a separate deliberate solo choice", () => {
    expect(validateProtection(protection)).toBeNull();
    expect(validateProtection({ ...protection, loginPassword: protection.vaultPassword + " " })?.field).toBe("vaultPassword");
    expect(validateProtection({ ...protection, vaultPassword: "short" })?.field).toBe("vaultPassword");
    expect(validateProtection({ ...protection, soloMode: true })?.field).toBe("soloConfirmed");
    expect(validateProtection({ ...protection, soloMode: true, soloConfirmed: true })).toBeNull();
    expect(validateProtection({ ...protection, executorEnabled: true })?.field).toBe("executorID");
  });
});

const setup = { owner_sign_pub_b64url: "local-pub-id" };
const ok = (data: unknown) => Response.json({ ok: true, data });
const failure = (code: string) => Response.json({ ok: false, error: { code, message: code } }, { status: 403 });

describe("one-time setup confirmation", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("does not repeat the write after a lost response, and recognizes the same cards", async () => {
    const fetch = vi.fn()
      .mockRejectedValueOnce(new TypeError("connection lost"))
      .mockResolvedValueOnce(ok({ initialized: true, ...setup }));
    vi.stubGlobal("fetch", fetch);
    await expect(submitSetup(setup)).resolves.toBe("created");
    expect(fetch).toHaveBeenCalledTimes(2);
    expect(fetch.mock.calls[0][0]).toBe("/api/v1/auth/setup");
    expect(fetch.mock.calls[1][0]).toBe("/api/v1/system/bootstrap");
    expect(fetch.mock.calls[1][1].method ?? "GET").toBe("GET");
    expect(fetch.mock.calls[1][1].body).toBeUndefined();
  });

  it("preserves the cards and allows replacing just a mistyped token", async () => {
    const fetch = vi.fn()
      .mockResolvedValueOnce(failure("INVALID_BOOTSTRAP_TOKEN"))
      .mockResolvedValueOnce(ok({ initialized: false }));
    vi.stubGlobal("fetch", fetch);
    await expect(submitSetup(setup)).resolves.toBe("invalid-token");
  });

  it("distinguishes an initialized instance with a different owner from a transient network failure", async () => {
    const fetch = vi.fn()
      .mockResolvedValueOnce(failure("ALREADY_INITIALIZED"))
      .mockResolvedValueOnce(ok({ initialized: true, owner_sign_pub_b64url: "another-local-id" }))
      .mockResolvedValueOnce(ok({ initialized: true }))
      .mockRejectedValueOnce(new TypeError("connection lost"))
      .mockResolvedValueOnce(ok({ initialized: false }));
    vi.stubGlobal("fetch", fetch);
    await expect(submitSetup(setup)).resolves.toBe("different-owner");
    await expect(checkSetupOutcome(setup.owner_sign_pub_b64url)).resolves.toBe("check-again");
    await expect(checkSetupOutcome(setup.owner_sign_pub_b64url)).resolves.toBe("check-again");
    await expect(checkSetupOutcome(setup.owner_sign_pub_b64url)).resolves.toBe("not-created");
  });

  it("does not mask explicit validation failures or introduce another request on success", async () => {
    const fetch = vi.fn().mockResolvedValueOnce(failure("INVALID_PARAMS")).mockResolvedValueOnce(ok({}));
    vi.stubGlobal("fetch", fetch);
    await expect(submitSetup(setup)).rejects.toMatchObject({ code: "INVALID_PARAMS" });
    await expect(submitSetup(setup)).resolves.toBe("created");
    expect(fetch).toHaveBeenCalledTimes(2);
  });
});
