import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { MemoryRouter } from "react-router-dom";
import { describe, expect, it, vi } from "vitest";
import { StructuredLegacyEditor } from "../components/StructuredLegacyEditor";
import { createDefaultLegacyPayload } from "../lib/legacyPayload";
import type { LegacyPayload } from "../types";
import { ApiError } from "../lib/api";
import Vault, { archiveDownloadProblem, vaultSaveProblem } from "./Vault";

const { auth } = vi.hoisted(() => ({ auth: { vault: null as object | null } }));
vi.mock("../components/AuthContext", () => ({ useAuth: () => auth }));
vi.mock("../components/Toast", () => ({ useToast: () => ({ toast: vi.fn() }) }));
vi.mock("../lib/utils", async (importOriginal) => ({
  ...await importOriginal<typeof import("../lib/utils")>(),
  useAsyncData: () => ({ data: [], loading: false, error: "", reload: vi.fn() }),
}));

function vaultPage(unlocked: boolean) {
  auth.vault = unlocked ? {} : null;
  return renderToStaticMarkup(createElement(MemoryRouter, null, createElement(Vault)));
}

function editor(value: LegacyPayload) {
  return renderToStaticMarkup(createElement(StructuredLegacyEditor, {
    category: value.category,
    value,
    onChange: vi.fn(),
  }));
}

describe("vault entry points", () => {
  it("keeps recovery and recipient archive export available while locked", () => {
    const html = vaultPage(false);
    expect(html).toContain('aria-label="信匣主密码"');
    expect(html).toContain('href="/recover"');
    expect(html).toContain("导出应急归档");
    expect(html).not.toContain("导出加密备份");
    expect(html).not.toContain('aria-label="新增私密内容"');
    expect(html).not.toContain('aria-label="私密内容"');
    expect(html).toContain('aria-label="信匣管理"');
  });

  it("offers three direct actions, a management menu and encryption help without displaying filters", () => {
    const html = vaultPage(true);
    for (const action of ["写信", "建清单", "加附件"]) {
      expect(html).toContain(action);
    }
    expect(html).toContain('aria-label="新增私密内容"');
    expect(html).toContain('aria-label="信匣管理"');
    expect(html).toContain("加密与交接");
    expect(html).not.toContain("搜索标题");
    expect(html).not.toContain("vault-filters__row");
    expect(html).not.toContain('aria-label="信匣主密码"');
  });
});

describe("concurrent vault edits", () => {
  const error = (message: string) => new ApiError(409, { code: "VAULT_SAVE_FAILED", message });
  it("explains legacy conflicts while preserving current server guidance", () => {
    expect(vaultSaveProblem(error("version regression: got 2 <= existing 2"))).toContain("内容已在别处更新");
    expect(vaultSaveProblem(error("deleted vault item cannot be resurrected via upsert"))).toContain("原件已删除");
    expect(vaultSaveProblem(error("recipient fixture is not active or does not exist"))).toContain("重新选择收信人");
    expect(vaultSaveProblem(error("请重新选择一个接收人"))).toBe("请重新选择一个接收人");
  });
});

describe("emergency archive download", () => {
  it("keeps an empty or self-only vault from downloading an empty file", () => {
    expect(archiveDownloadProblem({ bundles: [] })).toContain("暂无可导出的密文包");
  });

  it("distinguishes malformed responses from an empty vault", () => {
    for (const invalid of [null, undefined, {}, { bundles: null }, { bundles: "invalid" }]) {
      expect(archiveDownloadProblem(invalid)).toContain("异常");
    }
    expect(archiveDownloadProblem({ bundles: [{ bundle_id: "fixture" }] })).toBe("");
  });
});

describe("vault action disclosure", () => {
  it("collapses routine handover but keeps the privacy warning and field labels", () => {
    const html = editor(createDefaultLegacyPayload("asset_finance"));
    expect(html).not.toMatch(/<details[^>]* open/);
    expect(html).toContain("禁用云端 AI");
    expect(html).toContain('aria-label="第 1 项银行或机构"');
    expect(html).toContain("本机伴侣动作");
    expect(html).toContain("交接包");
  });

  it("opens actions with required inputs and leaves the deletion warning outside the disclosure", () => {
    const html = editor(createDefaultLegacyPayload("cleanup_directive"));
    expect(html).toMatch(/永久删除.*<details[^>]* open/);
    expect(html).toContain("待清理的目标文件或目录路径");
  });

  it("keeps non-default media actions expanded with their disclosure warning", () => {
    const html = editor(createDefaultLegacyPayload("memories_media"));
    expect(html).toMatch(/摘要和动作参数.*<details[^>]* open/);
    expect(html).toContain("本机源文件或目录路径");
  });

  it("keeps filled sections visible after a category change but hides empty defaults", () => {
    const draft = createDefaultLegacyPayload("asset_finance");
    draft.category = "membership_accounts";
    expect(editor(draft)).not.toContain("第 1 项银行或机构");
    draft.sensitive_fields!.bank_accounts![0].institution = "示例机构";
    draft.sensitive_fields!.cleanup_notes = "保留旧备注";
    const html = editor(draft);
    expect(html).toContain("还会保存其他分类的账户、清理备注");
    expect(html).toContain("示例机构");
    expect(html).toContain("保留旧备注");
    expect(html).toContain("原清理备注");
    expect(html).toContain("删除账户");
  });

  it("surfaces incompatible saved actions before the expanded controls", () => {
    const value = createDefaultLegacyPayload("membership_accounts");
    value.actions = [{ id: "unsupported", kind: "agent_cli_task", params: {} }];
    expect(editor(value)).toMatch(/禁止使用 CLI.*<details[^>]* open/);
  });
});
