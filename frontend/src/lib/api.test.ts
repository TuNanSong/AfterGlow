import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, api, setCSRFToken } from "./api";

describe("api runtime envelope validation", () => {
  const originalFetch = globalThis.fetch;

  afterEach(() => {
    globalThis.fetch = originalFetch;
    vi.restoreAllMocks();
  });

  it("rejects non-JSON 200 responses instead of treating proxy HTML as success", async () => {
    globalThis.fetch = vi.fn().mockResolvedValue(
      new Response("<html>Captive Portal</html>", {
        status: 200,
        headers: { "Content-Type": "text/html" },
      }),
    );

    await expect(api("/api/v1/pulse/checkin", { method: "POST" })).rejects.toMatchObject({
      code: "INVALID_RESPONSE",
      uncertain: true,
    });
  });

  it("rejects malformed JSON envelopes like null or arrays", async () => {
    globalThis.fetch = vi.fn().mockResolvedValue(
      new Response("null", {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );

    await expect(api("/api/v1/pulse/status")).rejects.toMatchObject({
      code: "INVALID_RESPONSE",
    });
  });

  it("preserves structured 502 server errors and does not mark them network-uncertain", async () => {
    globalThis.fetch = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          ok: false,
          error: { code: "NOTIFY_TEST_FAILED", message: "通道测试失败（HTTP 401）：invalid token" },
        }),
        {
          status: 502,
          headers: { "Content-Type": "application/json" },
        },
      ),
    );

    try {
      await api("/api/v1/notifications/channels/ch-1/test", { method: "POST" });
      expect.unreachable("should have thrown ApiError");
    } catch (err) {
      expect(err).toBeInstanceOf(ApiError);
      const apiErr = err as ApiError;
      expect(apiErr.status).toBe(502);
      expect(apiErr.code).toBe("NOTIFY_TEST_FAILED");
      expect(apiErr.message).toContain("HTTP 401");
      expect(apiErr.uncertain).toBe(false);
    }
  });

  it("marks raw non-JSON 502 gateway errors on mutations as uncertain", async () => {
    globalThis.fetch = vi.fn().mockResolvedValue(
      new Response("502 Bad Gateway", {
        status: 502,
        headers: { "Content-Type": "text/plain" },
      }),
    );

    await expect(api("/api/v1/pulse/checkin", { method: "POST" })).rejects.toMatchObject({
      code: "NETWORK_UNCERTAIN",
      uncertain: true,
    });
  });

  it("refreshes CSRF token from /api/v1/auth/me and retries mutation once on CSRF_INVALID", async () => {
    setCSRFToken("stale-csrf");
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ ok: false, error: { code: "CSRF_INVALID", message: "CSRF 校验失败，请刷新页面重试" } }),
          { status: 403, headers: { "Content-Type": "application/json" } },
        ),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ ok: true, data: { csrf_token: "fresh-csrf" } }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        ),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ ok: true, data: { id: "post-1" } }),
          { status: 201, headers: { "Content-Type": "application/json" } },
        ),
      );
    globalThis.fetch = fetchMock;

    const result = await api<{ id: string }>("/api/v1/public-legacy/posts", {
      method: "POST",
      body: JSON.stringify({ title: "test" }),
    });

    expect(result).toEqual({ id: "post-1" });
    expect(fetchMock).toHaveBeenCalledTimes(3);
    const firstHeaders = fetchMock.mock.calls[0][1]?.headers as Headers;
    const retryHeaders = fetchMock.mock.calls[2][1]?.headers as Headers;
    expect(firstHeaders.get("X-CSRF-Token")).toBe("stale-csrf");
    expect(retryHeaders.get("X-CSRF-Token")).toBe("fresh-csrf");
  });

  it("does not loop infinitely if CSRF_INVALID persists after a single refresh", async () => {
    setCSRFToken("stale-csrf");
    const fetchMock = vi.fn()
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ ok: false, error: { code: "CSRF_INVALID", message: "CSRF 校验失败，请刷新页面重试" } }),
          { status: 403, headers: { "Content-Type": "application/json" } },
        ),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ ok: true, data: { csrf_token: "fresh-csrf" } }),
          { status: 200, headers: { "Content-Type": "application/json" } },
        ),
      )
      .mockResolvedValueOnce(
        new Response(
          JSON.stringify({ ok: false, error: { code: "CSRF_INVALID", message: "CSRF 校验失败，请刷新页面重试" } }),
          { status: 403, headers: { "Content-Type": "application/json" } },
        ),
      );
    globalThis.fetch = fetchMock;

    await expect(
      api("/api/v1/public-legacy/posts", { method: "POST", body: JSON.stringify({ title: "test" }) }),
    ).rejects.toMatchObject({ status: 403, code: "CSRF_INVALID" });
    expect(fetchMock).toHaveBeenCalledTimes(3);
  });
});
