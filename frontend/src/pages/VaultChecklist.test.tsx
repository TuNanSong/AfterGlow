import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import { StructuredLegacyEditor, StructuredLegacyPreview } from "../components/StructuredLegacyEditor";
import { createDefaultLegacyPayload } from "../lib/legacyPayload";

describe("信匣清单", () => {
  it("把内容放在交接方式之前，高敏提示始终可见", () => {
    const value = createDefaultLegacyPayload("asset_finance");
    const html = renderToStaticMarkup(<StructuredLegacyEditor category={value.category} value={value} onChange={vi.fn()} />);
    expect(html).toMatch(/禁用云端 AI.*第 1 项银行或机构.*交接安排.*执行说明.*本机伴侣动作/);
  });

  it("阅读时普通备注和其他分类保留的清理备注均不会被遮掉", () => {
    const payload = createDefaultLegacyPayload("asset_finance");
    payload.sensitive_fields = { general_notes: "原备注示例", cleanup_notes: "清理备注示例" };
    const html = renderToStaticMarkup(<StructuredLegacyPreview payload={payload} />);
    const [display, raw] = html.split("<details");
    expect(display).toContain("原备注示例");
    expect(display).toContain("清理备注示例");
    expect(display).toContain("输出子目录名");
    expect(display).toContain("包含敏感字段");
    expect(display).not.toContain("include_sensitive_fields");
    expect(raw).toContain("include_sensitive_fields");
  });

  it("保留动作目标、优先级和扩展字段，不将文本解释成网页", () => {
    const payload = createDefaultLegacyPayload("memories_media");
    payload.actions = [{ id: "fixture", kind: "media_export", priority: 2,
      params: { source_path: "示例文件夹", extra: "<strong>原样保留</strong>" } }];
    const [display] = renderToStaticMarkup(<StructuredLegacyPreview payload={payload} />).split("<details");
    expect(display).toContain("本机源文件或目录路径");
    expect(display).toContain("示例文件夹");
    expect(display).toContain("执行优先级");
    expect(display).toContain("&lt;strong&gt;原样保留&lt;/strong&gt;");
  });
});
