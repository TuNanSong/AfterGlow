import { useEffect, useRef, useState } from "react";
import { CheckCircle2, FileCheck2, ShieldAlert, ShieldCheck, Upload, XCircle } from "lucide-react";
import { decodeBase64URL, validateAndVerifySignedBundle } from "../crypto";
import type { SignedBundle } from "../crypto";
import { useAuth } from "./AuthContext";
import { Badge, Button, Modal, Notice } from "./ui";
import { errorMessage, formatDate } from "../lib/utils";

interface VerificationRow {
  bundleId: string;
  itemId: string;
  itemVersion: number;
  recipientLabel: string;
  recipientEmail: string;
  isDrill: boolean;
  ok: boolean;
  error?: string;
}

interface VerificationSummary {
  fileName: string;
  fileSizeBytes: number;
  kind: "archive" | "single_bundle";
  exportedUTC?: string;
  revision?: number;
  rows: VerificationRow[];
}

export function BackupVerifierModal({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { profile } = useAuth();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [summary, setSummary] = useState<VerificationSummary | null>(null);

  const verifyGenRef = useRef(0);

  useEffect(() => {
    if (!open) {
      verifyGenRef.current += 1;
      setError("");
      setSummary(null);
      setBusy(false);
    }
  }, [open]);

  async function inspectFile(file: File | undefined) {
    if (!file) return;
    if (!profile?.owner_sign_pub_b64url) {
      return setError("当前账号缺少来源公钥，无法完成本地签名验真");
    }
    const MAX_VERIFY_FILE_BYTES = 64 * 1024 * 1024;
    const MAX_ARCHIVE_BUNDLES = 2000;
    if (file.size > MAX_VERIFY_FILE_BYTES) {
      return setError("备份文件超过 64 MB 浏览器验真上限，请分批或使用离线工具校验");
    }
    const gen = ++verifyGenRef.current;
    setBusy(true);
    setError("");
    setSummary(null);
    try {
      const text = await file.text();
      if (gen !== verifyGenRef.current) return;
      let parsed: Record<string, unknown>;
      try {
        parsed = JSON.parse(text) as Record<string, unknown>;
      } catch {
        throw new Error("这不是 AfterGlow 备份文件，请选择导出时下载的 .json 文件");
      }
      if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
        throw new Error("文件内容不是有效的 JSON 对象");
      }
      const ownerPub = decodeBase64URL(profile.owner_sign_pub_b64url);

      // Case 1: Full emergency archive (afterglow-backup-r*.json)
      if (Array.isArray(parsed.bundles)) {
        if (parsed.bundles.length > MAX_ARCHIVE_BUNDLES) {
          throw new Error(`归档包含超过 ${MAX_ARCHIVE_BUNDLES} 份条目，超出单次浏览器校验上限`);
        }
        const rows: VerificationRow[] = [];
        for (const rawEntry of parsed.bundles as Array<Record<string, unknown>>) {
          if (gen !== verifyGenRef.current) return;
          if (!rawEntry || typeof rawEntry !== "object") {
            rows.push({
              bundleId: "unknown",
              itemId: "",
              itemVersion: 0,
              recipientLabel: "未知接收人",
              recipientEmail: "",
              isDrill: false,
              ok: false,
              error: "归档条目格式无效",
            });
            continue;
          }
          const sb = rawEntry.signed_bundle as SignedBundle | undefined;
          const outerBundleId = typeof rawEntry.bundle_id === "string" ? rawEntry.bundle_id : "";
          const outerItemId = typeof rawEntry.item_id === "string" ? rawEntry.item_id : "";
          const outerItemVersion = typeof rawEntry.item_version === "number" ? rawEntry.item_version : undefined;
          const outerRecipientLabel = typeof rawEntry.recipient_label === "string" ? rawEntry.recipient_label : "";
          const outerRecipientEmail = typeof rawEntry.recipient_email === "string" ? rawEntry.recipient_email : "";
          if (!sb || typeof sb !== "object" || !sb.manifest || typeof sb.manifest !== "object") {
            rows.push({
              bundleId: outerBundleId || "unknown",
              itemId: outerItemId,
              itemVersion: outerItemVersion ?? 0,
              recipientLabel: outerRecipientLabel || "未知接收人",
              recipientEmail: outerRecipientEmail,
              isDrill: false,
              ok: false,
              error: "缺少 signed_bundle 结构",
            });
            continue;
          }
          // Always derive trusted identity strictly from the Ed25519-signed manifest!
          const signedBundleId = typeof sb.manifest.bundle_id === "string" ? sb.manifest.bundle_id : "";
          const signedItemId = typeof sb.manifest.item_id === "string" ? sb.manifest.item_id : "";
          const signedItemVersion = typeof sb.manifest.item_version === "number" ? sb.manifest.item_version : 0;
          const signedRecipientLabel = typeof sb.manifest.recipient_label === "string" ? sb.manifest.recipient_label : "";
          try {
            await validateAndVerifySignedBundle(ownerPub, sb);
            const mismatches: string[] = [];
            if (outerBundleId && outerBundleId !== signedBundleId) mismatches.push("bundle_id");
            if (outerItemId && outerItemId !== signedItemId) mismatches.push("item_id");
            if (outerItemVersion !== undefined && outerItemVersion !== signedItemVersion) mismatches.push("item_version");
            if (outerRecipientLabel && outerRecipientLabel !== signedRecipientLabel) mismatches.push("recipient_label");
            if (mismatches.length > 0) {
              rows.push({
                bundleId: signedBundleId || outerBundleId || "unknown",
                itemId: signedItemId || outerItemId,
                itemVersion: signedItemVersion,
                recipientLabel: signedRecipientLabel || outerRecipientLabel || "未知接收人",
                recipientEmail: "",
                isDrill: Boolean(sb.manifest.is_drill),
                ok: false,
                error: `归档外层元数据与已签名 Manifest 不一致（${mismatches.join(", ")}），外层记录可能已被篡改`,
              });
            } else {
              rows.push({
                bundleId: signedBundleId || "unknown",
                itemId: signedItemId,
                itemVersion: signedItemVersion,
                recipientLabel: signedRecipientLabel || "未知接收人",
                recipientEmail: outerRecipientEmail,
                isDrill: Boolean(sb.manifest.is_drill),
                ok: true,
              });
            }
          } catch (reason) {
            rows.push({
              bundleId: String(signedBundleId || outerBundleId || "unknown"),
              itemId: String(signedItemId || outerItemId || ""),
              itemVersion: signedItemVersion || outerItemVersion || 0,
              recipientLabel: String(signedRecipientLabel || outerRecipientLabel || "未知接收人"),
              recipientEmail: "",
              isDrill: Boolean(sb.manifest?.is_drill),
              ok: false,
              error: errorMessage(reason),
            });
          }
        }
        if (gen !== verifyGenRef.current) return;
        setSummary({
          fileName: file.name,
          fileSizeBytes: file.size,
          kind: "archive",
          exportedUTC: typeof parsed.exported_utc === "string" ? parsed.exported_utc : undefined,
          revision: typeof parsed.emergency_bundle_revision === "number" ? parsed.emergency_bundle_revision : undefined,
          rows,
        });
        return;
      }

      // Case 2: Single .agbundle.json signed bundle
      if (parsed.manifest && typeof parsed.manifest === "object" && typeof parsed.owner_signature_b64url === "string") {
        const sb = parsed as unknown as SignedBundle;
        const rows: VerificationRow[] = [];
        try {
          await validateAndVerifySignedBundle(ownerPub, sb);
          rows.push({
            bundleId: typeof sb.manifest.bundle_id === "string" ? sb.manifest.bundle_id : "single",
            itemId: typeof sb.manifest.item_id === "string" ? sb.manifest.item_id : "",
            itemVersion: typeof sb.manifest.item_version === "number" ? sb.manifest.item_version : 0,
            recipientLabel: typeof sb.manifest.recipient_label === "string" ? sb.manifest.recipient_label : "未知接收人",
            recipientEmail: "",
            isDrill: Boolean(sb.manifest.is_drill),
            ok: true,
          });
        } catch (reason) {
          rows.push({
            bundleId: typeof sb.manifest?.bundle_id === "string" ? sb.manifest.bundle_id : "single",
            itemId: typeof sb.manifest?.item_id === "string" ? sb.manifest.item_id : "",
            itemVersion: typeof sb.manifest?.item_version === "number" ? sb.manifest.item_version : 0,
            recipientLabel: typeof sb.manifest?.recipient_label === "string" ? sb.manifest.recipient_label : "未知接收人",
            recipientEmail: "",
            isDrill: Boolean(sb.manifest?.is_drill),
            ok: false,
            error: errorMessage(reason),
          });
        }
        if (gen !== verifyGenRef.current) return;
        setSummary({
          fileName: file.name,
          fileSizeBytes: file.size,
          kind: "single_bundle",
          rows,
        });
        return;
      }

      throw new Error("未识别为有效的 AfterGlow 加密备份（afterglow-backup-*.json）或单份密文包（.agbundle.json）");
    } catch (reason) {
      if (gen === verifyGenRef.current) {
        setError(errorMessage(reason));
      }
    } finally {
      if (gen === verifyGenRef.current) {
        setBusy(false);
      }
    }
  }

  const passedCount = summary?.rows.filter((r) => r.ok).length ?? 0;
  const failedCount = summary?.rows.filter((r) => !r.ok).length ?? 0;

  return (
    <Modal
      open={open}
      onClose={onClose}
      title="校验备份"
      description="在本机核对每份密文包的签名与内容，文件不上传。"
      wide
    >
      <div className="space-y-4">
        <label className="flex cursor-pointer flex-col items-center justify-center gap-2.5 rounded-[10px] border-2 border-dashed border-[var(--color-border,rgba(20,22,31,0.11))] bg-[var(--color-surface-subtle,#f2ede4)]/65 px-5 py-7 text-center transition hover:border-[var(--color-ink,#14161f)] hover:bg-[var(--color-surface-subtle,#f2ede4)]/35 focus-within:border-[var(--color-ink,#14161f)] focus-within:ring-3 focus-within:ring-[var(--color-ink,#14161f)]/20">
          <span className="flex h-11 w-11 items-center justify-center rounded-[10px] bg-[var(--color-surface-subtle,#f2ede4)] text-[var(--color-ink,#14161f)]">
            <Upload size={20} />
          </span>
          <div className="text-sm font-semibold text-[var(--color-ink,#14161f)]">
            {busy ? "正在本地校验签名与完整性…" : "选择应急归档或密文包"}
          </div>
          <div className="text-xs text-[var(--color-ink-muted,#646875)]">JSON 格式 · 最大 64 MB</div>
          <input
            type="file"
            accept=".json,application/json"
            className="sr-only"
            disabled={busy}
            onChange={(e) => {
              void inspectFile(e.target.files?.[0]);
              e.target.value = "";
            }}
          />
        </label>

        {error && <Notice tone="red">{error}</Notice>}

        {summary && (
          <div className="space-y-4">
            <div className={`flex flex-wrap items-center justify-between gap-3 rounded-[10px] border p-4 ${
              summary.rows.length === 0
                ? "border-[#e6cdad] bg-[#fffdf5]"
                : failedCount === 0
                  ? "border-[#bddfce] bg-[#f4fef8]"
                  : "border-[#efc7c5] bg-[#fffafa]"
            }`}>
              <div className="flex items-center gap-3">
                <span className={`flex h-10 w-10 shrink-0 items-center justify-center rounded-[8px] ${
                  summary.rows.length === 0
                    ? "bg-[#8c4516] text-white"
                    : failedCount === 0
                      ? "bg-[#1e5f42] text-white"
                      : "bg-[#9f2a26] text-white"
                }`}>
                  {summary.rows.length > 0 && failedCount === 0 ? <ShieldCheck size={20} /> : <ShieldAlert size={20} />}
                </span>
                <div>
                  <div className="text-sm font-semibold text-[var(--color-ink,#14161f)]">
                    {summary.rows.length === 0
                      ? "没有可校验的密文包"
                      : failedCount === 0
                        ? `${passedCount} 份密文包校验通过`
                        : `发现 ${failedCount} 份密文包校验异常（通过 ${passedCount} 份）`}
                  </div>
                  <div className="mt-0.5 text-xs text-[var(--color-ink-muted,#646875)]">
                    <span className="break-all">{summary.fileName}</span>
                    {summary.revision !== undefined ? ` · 修订版 r${summary.revision}` : ""}
                    {summary.exportedUTC ? ` · 导出于 ${formatDate(summary.exportedUTC)}` : ""}
                  </div>
                </div>
              </div>
              <Badge tone={summary.rows.length === 0 ? "amber" : failedCount === 0 ? "green" : "red"}>
                {summary.kind === "archive" ? "应急归档" : "单份密文包"}
              </Badge>
            </div>

            {summary.rows.length === 0 ? (
              <Notice tone="amber">仅自己封存的内容不会出现在应急归档里。</Notice>
            ) : (
              <div className="max-h-72 space-y-2 overflow-y-auto pr-1">
                {summary.rows.map((row, index) => (
                  <div key={`${row.bundleId}-${row.recipientLabel}-${index}`} className="flex items-start justify-between gap-3 rounded-[8px] border border-[var(--color-border,rgba(20,22,31,0.11))] bg-[var(--paper-sheet)] px-3.5 py-2.5 text-xs">
                    <div className="min-w-0">
                      <div className="flex flex-wrap items-center gap-2">
                        {row.ok ? <CheckCircle2 size={14} className="shrink-0 text-[#1e5f42]" /> : <XCircle size={14} className="shrink-0 text-[#9f2a26]" />}
                        <span className="font-semibold text-[var(--color-ink,#14161f)]">{row.recipientLabel}</span>
                        <Badge tone="neutral">v{row.itemVersion}</Badge>
                        {row.isDrill && <Badge tone="amber">演练包</Badge>}
                      </div>
                      <div className="mono mt-1 truncate text-[11px] text-[var(--color-ink-muted,#646875)]">
                        Bundle {row.bundleId.slice(0, 14)}… {row.recipientEmail ? `· ${row.recipientEmail}` : ""}
                      </div>
                      {row.error && <div className="mt-1 text-[11px] text-[#9f2a26]">{row.error}</div>}
                    </div>
                    <Badge tone={row.ok ? "green" : "red"}>{row.ok ? "验签完好" : "校验失败"}</Badge>
                  </div>
                ))}
              </div>
            )}
          </div>
        )}

        <div className="flex flex-wrap items-center justify-between gap-2 pt-2">
          <span className="inline-flex items-center gap-1.5 text-[11px] text-[var(--color-ink-muted,#646875)]">
            <FileCheck2 size={13} />此处只校验密文包，无法验证数据库能否恢复。
          </span>
          <Button variant="secondary" onClick={onClose}>关闭</Button>
        </div>
      </div>
    </Modal>
  );
}
