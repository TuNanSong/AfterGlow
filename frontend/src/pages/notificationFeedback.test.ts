import { describe, expect, it } from "vitest";
import { ApiError } from "../lib/api";
import { formatDate } from "../lib/utils";
import type { NotificationChannel } from "../types";
import { channelMutation, channelTestProblem, deliveryFeedback } from "./notificationFeedback";

const input = {
  label: " 备用提醒 ", stageFilter: "GRACE", kind: "BARK", endpoint: " https://example.test/new ",
  secret: "", extraKey: "sound", extraValue: " alarm ",
} as const;

const paused: NotificationChannel = {
  id: "fixture", label: "手机", kind: "BARK", stage_filter: "ALL", target_masked: "https://example.test/***",
  enabled: false, has_secret: true, extra_config: { sound: "old" }, last_error: "", last_status: "",
  last_tested_utc: "", created_utc: "", updated_utc: "",
};

const row = {
  status: "FAILED_RETRYING", attempt_count: 2, next_retry_utc: "2026-12-28T06:00:00Z",
  last_error: "上游暂时不可用", last_http_status: 503,
};

describe("通知配置与回执", () => {
  it("编辑备注与提醒时机时不覆盖已保存的私密设置或暂停状态", () => {
    expect(channelMutation(input, paused, false)).toEqual({ label: "备用提醒", stage_filter: "GRACE" });
  });

  it("更换目标时只提交本次输入，不把掩码作为原地址或自动启用", () => {
    expect(channelMutation(input, paused, true)).toEqual({
      label: "备用提醒", stage_filter: "GRACE", endpoint_url: "https://example.test/new",
      secret_token: "", extra_config: { sound: "alarm" },
    });
    expect(channelMutation(input, null, false)).toMatchObject({ kind: "BARK", enabled: true });
  });

  it("仅向仍在重试的记录展示计划时间", () => {
    const note = deliveryFeedback(row);
    expect(note).toContain("已尝试 2 次");
    expect(note).toContain(formatDate(row.next_retry_utc));
    expect(deliveryFeedback({ ...row, next_retry_utc: "" })).toContain("重试时间待更新");
    expect(deliveryFeedback({ ...row, status: "DEAD_LETTER" })).toContain("已停止重试");
    for (const status of ["CANCELLED", "DEAD_LETTER", "DELIVERED", "IN_FLIGHT"]) {
      expect(deliveryFeedback({ ...row, status })).not.toContain(formatDate(row.next_retry_utc));
    }
  });

  it("取消原因独立于发送错误", () => {
    expect(deliveryFeedback({ ...row, status: "CANCELLED", last_error: "owner confirmed safe before dispatch" }))
      .toBe("本人已报平安");
  });

  it("网络断开时提示先确认，不误报为服务商拒绝", () => {
    const uncertain = new ApiError(0, { code: "NETWORK_UNCERTAIN", message: "断开" }, true);
    expect(channelTestProblem(uncertain)).toContain("暂未确认");
    const rejected = new ApiError(502, { code: "NOTIFY_TEST_FAILED", message: "服务商拒绝" });
    expect(channelTestProblem(rejected)).toBe("服务商拒绝");
  });
});

