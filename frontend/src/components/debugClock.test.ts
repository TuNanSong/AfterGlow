import { afterEach, describe, expect, it, vi } from "vitest";
import { api, ApiError } from "../lib/api";
import { resetDebugClock, resetLabel } from "./debugClock";

vi.mock("../lib/api", async importOriginal => ({
  ...await importOriginal<typeof import("../lib/api")>(),
  api: vi.fn(),
}));
const post = vi.mocked(api);
const clock = { server_time_utc: "2026-03-25T10:00:00Z", clock_offset_sec: 0 };

afterEach(() => { post.mockReset(); });

describe("调试时钟归零", () => {
  it.each(["ACTIVE", "WARNING", "GRACE", "VERIFICATION", "OBJECTION_WINDOW", "REVIEW_REQUIRED"] as const)(
    "%s 清除时间偏移后再确认本人签到", async status => {
      post.mockResolvedValueOnce(clock).mockResolvedValueOnce({ status: "ACTIVE", state_epoch: 3 });
      expect(resetLabel(status)).toBe("归零并签到");
      const result = await resetDebugClock(status);
      expect(post.mock.calls).toEqual([
        ["/api/v1/debug/reset-clock", { method: "POST" }],
        ["/api/v1/pulse/checkin", { method: "POST" }],
      ]);
      expect(result).toMatchObject({ kind: "checked-in", clock, pulse: { status: "ACTIVE", state_epoch: 3 } });
    },
  );

  it.each(["PAUSED_ANOMALY", "RELEASING", "RELEASE_SUBMITTED", "UNINITIALIZED"] as const)(
    "%s 只归零，不触发签到或解除暂停", async status => {
      post.mockResolvedValueOnce(clock);
      expect(resetLabel(status)).toBe("仅归零时钟");
      const result = await resetDebugClock(status);
      expect(post).toHaveBeenCalledExactlyOnceWith("/api/v1/debug/reset-clock", { method: "POST" });
      expect(result).toMatchObject({ kind: "clock-only", pulse: null, clock });
      expect(result.message).not.toContain("已归零并签到");
    },
  );

  it.each([{ ...clock, clock_offset_sec: 1 }, { ...clock, server_time_utc: "" }, null])(
    "归零响应无效时不继续写入", async response => {
      post.mockResolvedValueOnce(response);
      await expect(resetDebugClock("ACTIVE")).rejects.toThrow("时钟归零未确认");
      expect(post).toHaveBeenCalledTimes(1);
    },
  );

  it.each([
    [new Error("请求中断"), "核对状态"],
    [new ApiError(409, { code: "ALREADY_RELEASED", message: "交付已开始" }), "无法撤回"],
    [new ApiError(409, { code: "ANOMALY_REQUIRES_RESOLVE", message: "异常暂停" }), "核查暂停原因"],
  ] as const)("归零后签到失败给出明确下一步", async (reason, hint) => {
    post.mockResolvedValueOnce(clock).mockRejectedValueOnce(reason);
    const result = await resetDebugClock("WARNING");
    expect(result).toMatchObject({ clock, kind: "incomplete", pulse: null });
    expect(result.message).toContain("时钟已归零");
    expect(result.message).toContain("此刻");
    expect(result.message).toContain(hint);
  });

  it("签到响应未返回 ACTIVE，不报告成功", async () => {
    post.mockResolvedValueOnce(clock).mockResolvedValueOnce({ status: "WARNING" });
    const result = await resetDebugClock("WARNING");
    expect(result).toMatchObject({ clock, kind: "incomplete", pulse: null });
    expect(result.message).toContain("签到未确认");
  });
});
