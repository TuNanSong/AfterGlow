import { expect, it } from "vitest";
import { presentHealthItem } from "./healthReport";

it("keeps the original report and explicit failure details", () => {
  const stored = { key: "sqlite_integrity", label: "SQLite 数据库完整性", status: "FAIL" as const, details: "无法打开文件" };
  expect(presentHealthItem(stored)).toEqual({ ...stored, label: "数据库完整性" });
  expect(stored.label).toBe("SQLite 数据库完整性");
  expect(presentHealthItem({ ...stored, key: "future_field" }).details).toBe(stored.details);
});

it("retains counts and severity in a device report", () => {
  const shown = presentHealthItem({ key:"agent_readiness", label:"设备", status:"WARN", details:"已接入 7 个活跃 Agent，其中 2 个令牌将在 30 天内过期" });
  expect(shown.status).toBe("WARN");
  expect(shown.details).toBe("已接入 7 个连接，其中 2 个令牌将在 30 天内过期");
});
