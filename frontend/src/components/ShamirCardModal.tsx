import { useEffect, useState } from "react";
import { CheckCircle2, KeyRound, Printer, ShieldCheck, Split } from "lucide-react";
import { decodePaperKey, encodePaperKey, equalBytes } from "../crypto";
import type { PaperKeyPrefix } from "../crypto";
import { combineShares32, splitSecret32 } from "../crypto/shamir";
import type { ShamirShare } from "../crypto/shamir";
import { errorMessage } from "../lib/utils";
import { BrandLockup } from "./Brand";
import { Badge, Button, Field, Modal, Notice, SecretDisplay } from "./ui";
import { useToast } from "./Toast";

export function ShamirCardModal({
  open,
  onClose,
  label,
  initialPaperKey,
  prefix = "AGCK1",
}: {
  open: boolean;
  onClose: () => void;
  label: string;
  initialPaperKey?: string;
  prefix?: PaperKeyPrefix;
}) {
  const { toast } = useToast();
  const [tab, setTab] = useState<"split" | "combine">("split");
  const [paperInput, setPaperInput] = useState(initialPaperKey ?? "");
  const [combinePrefix, setCombinePrefix] = useState<PaperKeyPrefix>(prefix);
  const [scheme, setScheme] = useState<"2of3" | "3of5">("2of3");
  const [shares, setShares] = useState<ShamirShare[]>([]);
  const [snapshotLabel, setSnapshotLabel] = useState(label);
  const [combineText, setCombineText] = useState("");
  const [recoveredKey, setRecoveredKey] = useState("");
  const [verifiedMatch, setVerifiedMatch] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    setTab("split");
    setPaperInput(open ? (initialPaperKey ?? "") : "");
    setCombinePrefix(prefix);
    setScheme("2of3");
    setShares([]);
    setSnapshotLabel(open ? label : "");
    setCombineText("");
    setRecoveredKey("");
    setVerifiedMatch(false);
    setError("");
  }, [open, initialPaperKey, label, prefix]);

  const activePaper = initialPaperKey || paperInput;

  function detectKeyPrefix(rawPaper: string, fallback: PaperKeyPrefix): PaperKeyPrefix {
    const upper = rawPaper.trim().toUpperCase();
    if (upper.startsWith("AGRC1-")) return "AGRC1";
    if (upper.startsWith("AGCK1-")) return "AGCK1";
    return fallback;
  }

  function doSplit() {
    setError("");
    setRecoveredKey("");
    setVerifiedMatch(false);
    try {
      const detectedPrefix = detectKeyPrefix(activePaper, prefix);
      const raw = decodePaperKey(detectedPrefix, activePaper);
      try {
        const [m, n] = scheme === "2of3" ? [2, 3] : [3, 5];
        const nextShares = splitSecret32(raw, n, m);
        setShares(nextShares);
        setSnapshotLabel(label);
        setCombineText("");
        toast(`已将钥匙拆分为 ${m}-of-${n} 份离线备份分片（不会吊销原完整钥匙）`);
      } finally {
        raw.fill(0);
      }
    } catch (reason) {
      setError(errorMessage(reason));
    }
  }

  function doCombine() {
    setError("");
    setRecoveredKey("");
    setVerifiedMatch(false);
    try {
      const lines = combineText.split(/\r?\n/).map((s) => s.trim()).filter(Boolean);
      const raw = combineShares32(lines);
      try {
        const detectedPrefix = activePaper.trim()
          ? detectKeyPrefix(activePaper, combinePrefix)
          : combinePrefix;
        const formatted = encodePaperKey(detectedPrefix, raw);
        let matched: boolean | null = null;
        if (activePaper.trim()) {
          try {
            const orig = decodePaperKey(detectedPrefix, activePaper);
            matched = equalBytes(orig, raw);
            orig.fill(0);
          } catch {
            matched = false;
          }
        }
        if (matched === false) {
          setError("拼回的钥匙和原钥匙对不上，请检查小卡是否拿混或抄错");
          return;
        }
        setRecoveredKey(formatted);
        setVerifiedMatch(matched === true);
        toast(matched === true ? "已还原，与原密钥一致" : "已合成候选密钥（当前无原钥匙可供比对）");
      } finally {
        raw.fill(0);
      }
    } catch (reason) {
      setError(errorMessage(reason));
    }
  }

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={`多份门限拆分 · ${label}`}
      description="分片只作备份。完整纸卡仍有效。"
      wide
    >
      <div className="space-y-4">
        <div className="no-print inline-flex w-full gap-1 rounded-[8px] border border-[var(--color-border,rgba(20,22,31,0.11))] bg-[var(--color-surface-subtle,#f2ede4)] p-1 sm:w-auto">
          <button
            type="button"
            onClick={() => { setTab("split"); setError(""); }}
            className={`inline-flex flex-1 items-center justify-center gap-1.5 rounded-[6px] px-3.5 py-2 text-xs font-semibold transition sm:flex-initial ${
              tab === "split"
                ? "bg-[#fffefb] text-[var(--color-ink,#14161f)] shadow-xs"
                : "text-[var(--color-ink-secondary,#4a4e5c)] hover:text-[var(--color-ink,#14161f)]"
            }`}
          >
            <Split size={13} />拆分
          </button>
          <button
            type="button"
            onClick={() => { setTab("combine"); setError(""); }}
            className={`inline-flex flex-1 items-center justify-center gap-1.5 rounded-[6px] px-3.5 py-2 text-xs font-semibold transition sm:flex-initial ${
              tab === "combine"
                ? "bg-[#fffefb] text-[var(--color-ink,#14161f)] shadow-xs"
                : "text-[var(--color-ink-secondary,#4a4e5c)] hover:text-[var(--color-ink,#14161f)]"
            }`}
          >
            <KeyRound size={13} />还原
          </button>
        </div>

        {tab === "split" ? (
          <div className="space-y-4">
            {!initialPaperKey && (
              <Field label="输入待拆分的纸质密钥（AGCK1 或 AGRC1）" required>
                <input
                  className="input mono"
                  value={paperInput}
                  onChange={(e) => setPaperInput(e.target.value)}
                  placeholder="粘贴 AGCK1-... 或 AGRC1-..."
                />
              </Field>
            )}

            <div className="no-print space-y-4">
              <Notice tone="amber" title="保管提示">
                系统不强制多人授权。请分开保管，并验证能否还原。
              </Notice>

              <div className="grid gap-2.5 sm:grid-cols-2" role="group" aria-label="选择拆分方案">
                <button
                  type="button"
                  aria-pressed={scheme === "2of3"}
                  onClick={() => setScheme("2of3")}
                  className={`rounded-[8px] border p-3.5 text-left text-xs transition ${
                    scheme === "2of3"
                      ? "border-[var(--color-ink,#14161f)] bg-[var(--color-surface-subtle,#f2ede4)] text-[var(--color-ink,#14161f)]"
                      : "border-[var(--color-border,rgba(20,22,31,0.11))] bg-white text-[var(--color-ink-secondary,#4a4e5c)]"
                  }`}
                >
                  <div className="font-semibold">拆成 3 份，凑齐 2 份还原（推荐）</div>
                  <div className="mt-1 opacity-85">分给 3 个人或 3 个地方保管，丢 1 份不影响，任意 2 份就能合回原钥匙。</div>
                </button>
                <button
                  type="button"
                  aria-pressed={scheme === "3of5"}
                  onClick={() => setScheme("3of5")}
                  className={`rounded-[8px] border p-3.5 text-left text-xs transition ${
                    scheme === "3of5"
                      ? "border-[var(--color-ink,#14161f)] bg-[var(--color-surface-subtle,#f2ede4)] text-[var(--color-ink,#14161f)]"
                      : "border-[var(--color-border,rgba(20,22,31,0.11))] bg-white text-[var(--color-ink-secondary,#4a4e5c)]"
                  }`}
                >
                  <div className="font-semibold">拆成 5 份，凑齐 3 份还原</div>
                  <div className="mt-1 opacity-85">适合特别重要的资料，分散放在 5 个地方，凑齐任意 3 份还原。</div>
                </button>
              </div>
            </div>

            <div className="no-print flex flex-wrap gap-2">
              <Button type="button" onClick={doSplit} disabled={!activePaper.trim()}>
                <Split size={14} />生成分片
              </Button>
              {shares.length > 0 && (
                <Button type="button" variant="secondary" onClick={() => window.print()}>
                  <Printer size={14} />打印全部门限分片
                </Button>
              )}
            </div>

            {shares.length > 0 && (
              <div className="print-area space-y-3 rounded-[10px] border border-[#e6dfd6] bg-[#faf8f4] p-4 sm:p-5">
                <div className="paper-rule flex flex-wrap items-center justify-between gap-2 border-b border-[#e6dfd6] pb-3">
                  <BrandLockup size="sm" preset="arch-glow" />
                  <div className="flex items-center gap-2">
                    <span className="font-serif-cn text-sm font-semibold text-[#171923]">离线门限备份分片</span>
                    <Badge tone="green">防抄错校验</Badge>
                  </div>
                </div>
                <div className="text-xs leading-5 text-[#4a4e5a]">
                  已为「<strong className="text-[#171923]">{snapshotLabel}</strong>」生成 {shares.length} 份独立分片。请裁剪后分头交给不同保管人，严禁合放一处。
                </div>
                {shares.map((s) => (
                  <div key={s.index} className="paper-card rounded-[8px] border border-[#ddd6cc] bg-white p-3.5">
                    <div className="mb-2 flex flex-wrap items-center justify-between gap-2 text-xs">
                      <span className="font-semibold text-[#171923]">
                        分片 #{s.index} / 共 {s.total} 份（任意 {s.threshold} 份可还原）
                      </span>
                      <span className="text-[11px] text-[#666b78]">{snapshotLabel}</span>
                    </div>
                    <SecretDisplay value={s.formatted} />
                  </div>
                ))}
              </div>
            )}
          </div>
        ) : (
          <div className="space-y-4">
            {!initialPaperKey && !paperInput.trim() && (
              <div className="flex flex-wrap items-center gap-2 text-xs">
                <span className="font-medium text-[#14161f]">待还原密钥类型：</span>
                {(
                  [
                    { id: "AGCK1" as PaperKeyPrefix, label: "亲友接收人钥匙（AGCK1）" },
                    { id: "AGRC1" as PaperKeyPrefix, label: "账号恢复码（AGRC1）" },
                  ] as const
                ).map((opt) => (
                  <button
                    key={opt.id}
                    type="button"
                    aria-pressed={combinePrefix === opt.id}
                    onClick={() => setCombinePrefix(opt.id)}
                    className={`rounded-[6px] border px-2.5 py-1 transition ${
                      combinePrefix === opt.id
                        ? "border-[#14161f] bg-[#14161f] text-white"
                        : "border-[rgba(20,22,31,0.14)] bg-[#fffefb] text-[#4a4e5c] hover:border-[#14161f]"
                    }`}
                  >
                    {opt.label}
                  </button>
                ))}
              </div>
            )}
            <Field label="每行粘贴 1 份分片（AGSH1-...）" hint="凑齐达到门限数量的任意不同分片即可" required>
              <textarea
                className="input mono min-h-32 leading-6"
                value={combineText}
                onChange={(e) => setCombineText(e.target.value)}
                placeholder={"AGSH1-2of3-1-...\nAGSH1-2of3-3-..."}
              />
            </Field>
            <Button type="button" onClick={doCombine} disabled={!combineText.trim()}>
              <ShieldCheck size={14} />还原密钥
            </Button>
            {recoveredKey && (
              <div className={`space-y-2.5 rounded-[8px] border p-4 ${verifiedMatch ? "border-[#bddfce] bg-[#edf6f1]" : "border-[#fedf89] bg-[#fffaeb]"}`}>
                <div className={`flex items-center gap-2 text-xs font-semibold ${verifiedMatch ? "text-[#1e5f42]" : "text-[#b54708]"}`}>
                  <CheckCircle2 size={15} />
                  {verifiedMatch ? "已还原，与原密钥一致。" : "请用离线工具核对还原的密钥。"}
                </div>
                <SecretDisplay className="bg-[#fffefb]" label="还原后的完整纸质密钥" value={recoveredKey} />
              </div>
            )}
          </div>
        )}

        {error && <Notice tone="red">{error}</Notice>}
      </div>
    </Modal>
  );
}
