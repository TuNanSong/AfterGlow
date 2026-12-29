import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { readFileAsAttachment } from "./vaultAttachment";

class ControlledReader {
  static LOADING = 1;
  static instances: ControlledReader[] = [];
  readyState = 0;
  result = "data:text/plain;base64,QQ==";
  onload: (() => void) | null = null;
  onerror: (() => void) | null = null;
  onabort: (() => void) | null = null;
  constructor() { ControlledReader.instances.push(this); }
  readAsDataURL() { this.readyState = ControlledReader.LOADING; }
  abort = vi.fn(() => { this.readyState = 2; this.onabort?.(); });
}

const file = new File(["A"], "sample.txt", { type: "text/plain" });

describe("信匣附件读取", () => {
  beforeEach(() => {
    ControlledReader.instances = [];
    vi.stubGlobal("FileReader", ControlledReader);
  });
  afterEach(() => vi.unstubAllGlobals());

  it("作废的批次不会启动读取", async () => {
    const controller = new AbortController();
    controller.abort();
    await expect(readFileAsAttachment(file, controller.signal)).rejects.toMatchObject({ name: "AbortError" });
    expect(ControlledReader.instances).toHaveLength(0);
  });

  it("关闭或上锁只取消当前批次，晚到的读取结果无法进入新草稿", async () => {
    const old = new AbortController();
    const next = new AbortController();
    const first = readFileAsAttachment(file, old.signal);
    const second = readFileAsAttachment(file, old.signal);
    const third = readFileAsAttachment(file, next.signal);
    old.abort();
    for (const pending of [first, second]) {
      await expect(pending).rejects.toMatchObject({ name: "AbortError" });
    }
    for (const reader of ControlledReader.instances.slice(0, 2)) {
      expect(reader.abort).toHaveBeenCalledOnce();
      expect(reader.onload).toBeNull();
      expect(reader.onerror).toBeNull();
    }
    const current = ControlledReader.instances[2];
    current.onload?.();
    await expect(third).resolves.toMatchObject({ name: "sample.txt", size: 1, mime: "text/plain", data_b64: "QQ==" });
    next.abort();
    expect(current.abort).not.toHaveBeenCalled();
  });

  it("读取失败时清理回调，仍可再次选择同一文件", async () => {
    const controller = new AbortController();
    const first = readFileAsAttachment(file, controller.signal);
    ControlledReader.instances[0].onerror?.();
    await expect(first).rejects.toThrow("读取文件「sample.txt」失败");
    expect(ControlledReader.instances[0].onload).toBeNull();
    const retry = readFileAsAttachment(file);
    ControlledReader.instances[1].onload?.();
    await expect(retry).resolves.toMatchObject({ name: "sample.txt" });
  });
});
