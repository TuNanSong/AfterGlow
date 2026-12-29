import type { ReactNode } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, describe, expect, it, vi } from "vitest";
import { downloadCurrentCardPDF, EmergencyCardModal, printCurrentCard } from "./EmergencyCard";
import { downloadPdfBlob, generateRecipientKeyPDF } from "../lib/pdf";

const auth = vi.hoisted(() => ({
  vault: {} as object | null,
  profile: { owner_sign_pub_b64url: "owner" },
}));
vi.mock("./AuthContext", () => ({ useAuth: () => auth }));
vi.mock("./Toast", () => ({ useToast: () => ({ toast: vi.fn() }) }));
vi.mock("./ui", async importOriginal => ({
  ...await importOriginal<typeof import("./ui")>(),
  Modal: ({ open, children, footer }: { open: boolean; children: ReactNode; footer: ReactNode }) =>
    open ? <div>{children}{footer}</div> : null,
}));
vi.mock("../lib/pdf", async importOriginal => ({
  ...await importOriginal<typeof import("../lib/pdf")>(),
  generateRecipientKeyPDF: vi.fn(),
  downloadPdfBlob: vi.fn(),
}));

const input = {
  recipientLabel: "甲/乙", recipientEmail: "recipient@example.test", claimKeyId: "test",
  claimPaper: "fixture", ownerName: "示例", ownerEmail: "owner@example.test", ownerPub: "owner", fingerprint: "fixture",
};

afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
  vi.resetAllMocks();
  auth.vault = {};
});

describe("纸卡有效期", () => {
  it("上锁或来源变更后即使上层还没清理数据也不显示纸卡", () => {
    const render = (ownerPub: string) => renderToStaticMarkup(<EmergencyCardModal data={{
      ...input, ownerPub,
      recipient: {
        id: "fixture", label: input.recipientLabel, email: input.recipientEmail, claim_key_id: "test",
        wrapped_claim_key_owner_json: "{}", card_printed_utc: "", decryptor_verified_utc: "",
        status: "ACTIVE", created_utc: "", updated_utc: "",
      },
    }} onClose={vi.fn()} onPrinted={vi.fn()} />);
    expect(render("owner")).toContain("下载 PDF");
    expect(render("another")).toBe("");
    auth.vault = null;
    expect(render("owner")).toBe("");
  });

  it("关闭、换人或上锁后丢弃晚到的 PDF，新卡仍可下载", async () => {
    const first = new AbortController();
    const second = new AbortController();
    const blob = new Blob(["fixture"]);
    vi.mocked(generateRecipientKeyPDF).mockResolvedValue(blob);
    const pending = downloadCurrentCardPDF(input, first.signal);
    first.abort();
    await pending;
    await downloadCurrentCardPDF(input, first.signal);
    expect(generateRecipientKeyPDF).toHaveBeenCalledTimes(1);
    expect(downloadPdfBlob).not.toHaveBeenCalled();
    await downloadCurrentCardPDF(input, second.signal);
    expect(downloadPdfBlob).toHaveBeenCalledExactlyOnceWith(blob, "AfterGlow-数字遗产访问密钥-甲_乙.pdf");
  });
});

describe("直接打印", () => {
  function printDialog() {
    vi.useFakeTimers();
    const dialog = Object.assign(new EventTarget(), { print: vi.fn(), setTimeout, clearTimeout });
    vi.stubGlobal("window", dialog);
    return dialog;
  }

  it("可反复打印，收到 afterprint 或未收到事件时都只释放一次", () => {
    const dialog = printDialog();
    const { signal } = new AbortController();
    const release = vi.fn();
    printCurrentCard(signal, release);
    dialog.dispatchEvent(new Event("afterprint"));
    expect(release).toHaveBeenCalledTimes(1);
    printCurrentCard(signal, release);
    vi.advanceTimersByTime(3000);
    dialog.dispatchEvent(new Event("afterprint"));
    expect(release).toHaveBeenCalledTimes(2);
    expect(dialog.print).toHaveBeenCalledTimes(2);
    expect(vi.getTimerCount()).toBe(0);
  });

  it("失效后移除回调和计时器，不能再次触发旧卡打印", () => {
    const dialog = printDialog();
    const controller = new AbortController();
    const release = vi.fn();
    printCurrentCard(controller.signal, release);
    controller.abort();
    printCurrentCard(controller.signal, release);
    dialog.dispatchEvent(new Event("afterprint"));
    expect(dialog.print).toHaveBeenCalledTimes(1);
    expect(vi.getTimerCount()).toBe(0);
    expect(release).not.toHaveBeenCalled();
  });

  it("打印不可用时也会释放按钮", () => {
    const dialog = printDialog();
    dialog.print.mockImplementation(() => { throw new Error("unavailable"); });
    const release = vi.fn();
    expect(() => printCurrentCard(new AbortController().signal, release)).toThrow("unavailable");
    expect(release).toHaveBeenCalledTimes(1);
    expect(vi.getTimerCount()).toBe(0);
  });
});
