import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { paperQRDataURL } from "../lib/paperQR";
import { Check, FileDown, Printer } from "lucide-react";
import type { Recipient } from "../types";
import { BrandLockup } from "./Brand";
import { Button, Modal } from "./ui";
import { useAuth } from "./AuthContext";
import { useToast } from "./Toast";
import { downloadPdfBlob, formatFingerprintGrouped, generateRecipientKeyPDF, splitKeyLines, type RecipientKeyPdfInput } from "../lib/pdf";
import { errorMessage } from "../lib/utils";
import { isChangedPaper } from "../lib/paperReceipt";

export interface EmergencyCardData {
  recipient: Recipient;
  claimPaper: string;
  ownerPub: string;
  fingerprint: string;
}

export async function downloadCurrentCardPDF(input: RecipientKeyPdfInput, signal: AbortSignal) {
  if (signal.aborted) return;
  const blob = await generateRecipientKeyPDF(input);
  // PDF rendering can finish after a close, lock, or switch to another card.
  if (signal.aborted) return;
  const safeName = input.recipientLabel.replace(/[\\/:*?"<>|]/g, "_");
  downloadPdfBlob(blob, `AfterGlow-数字遗产访问密钥-${safeName}.pdf`);
}

export function printCurrentCard(signal: AbortSignal, release: () => void) {
  if (signal.aborted) return;
  const finish = () => {
    window.clearTimeout(timer);
    window.removeEventListener("afterprint", finish);
    signal.removeEventListener("abort", finish);
    if (!signal.aborted) release();
  };
  // Some browsers omit afterprint. Only release the button, never acknowledge storage.
  const timer = window.setTimeout(finish, 3000);
  signal.addEventListener("abort", finish, { once: true });
  window.addEventListener("afterprint", finish, { once: true });
  try {
    window.print();
  } catch (error) {
    finish();
    throw error;
  }
}

export function EmergencyCardModal({ data: requested, onClose, onPrinted }: { data: EmergencyCardData | null; onClose: () => void; onPrinted: () => Promise<void> }) {
  const { profile, vault } = useAuth();
  const data = vault && profile && requested?.ownerPub === profile.owner_sign_pub_b64url ? requested : null;
  const { toast } = useToast();
  const session = useRef<AbortController | null>(null);
  const confirmation = useRef<AbortSignal | null>(null);
  const [image, setImage] = useState<{ keyId: string; url: string } | null>(null);
  const qr = data && image?.keyId === data.recipient.claim_key_id ? image.url : undefined;
  const [busy, setBusy] = useState<"print" | "pdf" | "confirm" | null>(null);

  useLayoutEffect(() => {
    if (requested && !data) onClose();
  }, [requested, data, onClose]);

  useLayoutEffect(() => {
    setImage(null);
    setBusy(null);
    confirmation.current = null;
    if (!data) return;
    const controller = new AbortController();
    session.current = controller;
    return () => {
      controller.abort();
      session.current = null;
    };
  }, [data, vault]);

  useEffect(() => {
    const signal = session.current?.signal;
    if (!data || !signal || signal.aborted) return;
    const keyId = data.recipient.claim_key_id;
    paperQRDataURL(data.claimPaper)
      .then(url => { if (!signal.aborted) setImage({ keyId, url }); })
      .catch(() => { if (!signal.aborted) setImage({ keyId, url: "" }); });
  }, [data, vault]);

  function dismiss() {
    confirmation.current = null;
    session.current?.abort();
    onClose();
  }

  const ownerName = profile?.display_name || "发起人";
  const ownerEmail = profile?.email || "";
  const today = new Date();
  const dateLabel = `${today.getFullYear()} 年 ${String(today.getMonth() + 1).padStart(2, "0")} 月 ${String(today.getDate()).padStart(2, "0")} 日`;

  async function downloadPDF() {
    const signal = session.current?.signal;
    if (!data || !signal || signal.aborted || busy) return;
    setBusy("pdf");
    try {
      await downloadCurrentCardPDF({
        recipientLabel: data.recipient.label,
        recipientEmail: data.recipient.email,
        claimKeyId: data.recipient.claim_key_id,
        claimPaper: data.claimPaper,
        ownerName,
        ownerEmail,
        ownerPub: data.ownerPub,
        fingerprint: data.fingerprint,
        issuedAt: today,
      }, signal);
      if (!signal.aborted) toast("请确认 PDF 已保存，再标记收好");
    } catch (reason) {
      if (!signal.aborted) toast(`生成 PDF 失败：${errorMessage(reason)}`, "error");
    } finally {
      if (!signal.aborted) setBusy(null);
    }
  }

  function printCard() {
    const signal = session.current?.signal;
    if (!qr || !signal || signal.aborted || busy) return;
    setBusy("print");
    try {
      printCurrentCard(signal, () => setBusy(null));
    } catch {
      if (!signal.aborted) toast("无法启动打印，请下载 PDF 后打印。", "error");
    }
  }

  async function confirmSaved() {
    const signal = session.current?.signal;
    if (!signal || signal.aborted || busy || confirmation.current) return;
    confirmation.current = signal;
    setBusy("confirm");
    try {
      await onPrinted();
      // The vault replaces the card with a progress dialog while recording. Keep
      // its acknowledgement, but never close a replacement card in the people list.
      if (confirmation.current !== signal) return;
      toast("已记录纸卡收好");
      onClose();
    } catch (error) {
      // The vault handles a failed receipt in its own replacement dialog.
      if (confirmation.current === signal && !signal.aborted && !(error instanceof Error && error.name === "AbortError")) {
        if (isChangedPaper(error)) {
          onClose();
          toast("纸卡已更换，请重新打开", "error");
        } else {
          toast("暂时无法确认记录结果，请刷新核对", "error");
        }
      }
    } finally {
      if (confirmation.current === signal) confirmation.current = null;
      if (!signal.aborted) setBusy(null);
    }
  }

  const keyLines = data ? splitKeyLines(data.claimPaper) : [];

  return (
    <Modal
      open={!!data}
      onClose={dismiss}
      title="应急纸卡"
      description="仅交给本人，与密文分开保存。"
      wide
      footer={
        data ? (
          <div className="flex flex-wrap items-center gap-2.5">
            <Button onClick={() => void downloadPDF()} loading={busy === "pdf"} disabled={!!busy}>
              <FileDown size={15} />下载 PDF
            </Button>
            <Button variant="secondary" onClick={printCard} loading={busy === "print"} disabled={!qr || !!busy}>
              <Printer size={15} />直接打印
            </Button>
            <Button variant="secondary" onClick={() => void confirmSaved()} loading={busy === "confirm"} disabled={!!busy}>
              <Check size={15} />我已保存或打印
            </Button>
            <Button variant="ghost" onClick={dismiss} className="ml-auto">
              关闭
            </Button>
          </div>
        ) : undefined
      }
    >
      {data && (
        <div className="print-area paper-card mx-auto max-w-[660px] rounded-[10px] border border-[#e6dfd6] bg-white p-5 text-[#171923] shadow-[0_2px_12px_rgba(23,25,35,0.03)] sm:p-8">
          <div className="paper-rule flex flex-wrap items-center justify-between gap-3 border-b border-[#e6dfd6] pb-4">
            <BrandLockup size="sm" preset="arch-glow" />
            <div className="text-right text-[11px] leading-4 text-[#666b78]">
              <div className="font-medium text-[#4a4e5a]">离线交接</div>
              <div>{dateLabel}</div>
            </div>
          </div>

          <div className="mt-6">
            <div className="text-[11px] font-medium tracking-wide text-[#9a4d18]">数字遗产交接凭证</div>
            <h3 className="font-serif-cn mt-1 text-2xl font-semibold tracking-[-0.02em] text-[#171923]">数字遗产访问密钥</h3>
            <p className="mt-2.5 text-[13px] leading-6 text-[#4a4e5a]">
              <span className="font-semibold text-[#171923]">{ownerName}</span> 留给「{data.recipient.label}」。请用此卡和离线工具打开对应的邮件附件。
            </p>
          </div>

          <div className="mt-6 rounded-[10px] border border-[#eae4dc] bg-[#faf8f4] p-4 sm:p-5">
            <div className="grid gap-5 sm:grid-cols-[174px_minmax(0,1fr)] sm:items-center">
              <div className="mx-auto w-full max-w-[174px] rounded-[8px] border border-[#eae4dc] bg-white p-1 pb-2 text-center">
                {qr ? (
                  <img src={qr} alt={`${data.recipient.label} 的密钥二维码`} className="mx-auto block aspect-square w-full [image-rendering:pixelated]" />
                ) : (
                  <div className="flex aspect-square items-center justify-center text-xs text-[#666b78]">
                    {qr === "" ? "二维码生成失败，请手动输入密钥。" : "生成中…"}
                  </div>
                )}
                <div className="text-[10px] font-medium text-[#666b78]">内含密钥，请勿外传</div>
              </div>

              <div className="min-w-0">
                <div className="text-[11px] font-semibold text-[#4a4e5a]">访问密钥</div>
                <div className="mt-2 rounded-[8px] border border-[#ddd6cc] bg-white px-3.5 py-3">
                  {keyLines.map((line) => (
                    <code key={line} className="mono block [overflow-wrap:anywhere] text-[12.5px] font-semibold leading-6 tracking-[-0.01em] text-[#171923]">
                      {line}
                    </code>
                  ))}
                </div>
                <dl className="mt-3.5 grid grid-cols-1 [&>div]:min-w-0 gap-x-4 gap-y-2.5 text-xs sm:grid-cols-2">
                  <div>
                    <dt className="text-[10px] text-[#666b78]">接收人</dt>
                    <dd className="mt-0.5 [overflow-wrap:anywhere] font-medium text-[#171923]">{data.recipient.label}</dd>
                  </div>
                  <div>
                    <dt className="text-[10px] text-[#666b78]">发起人</dt>
                    <dd className="mt-0.5 [overflow-wrap:anywhere] font-medium text-[#171923]">{ownerName}</dd>
                  </div>
                  <div>
                    <dt className="text-[10px] text-[#666b78]">密钥编号</dt>
                    <dd className="mono mt-0.5 [overflow-wrap:anywhere] text-[11px] font-medium text-[#171923]">{data.recipient.claim_key_id}</dd>
                  </div>
                  <div>
                    <dt className="text-[10px] text-[#666b78]">接收邮箱</dt>
                    <dd className="mt-0.5 [overflow-wrap:anywhere] font-medium text-[#171923]">{data.recipient.email}</dd>
                  </div>
                </dl>
              </div>
            </div>
          </div>

          <div className="mt-6">
            <h4 className="text-[13px] font-semibold text-[#171923]">拆信步骤</h4>
            <ol className="mt-3 space-y-2.5">
              {[
                ["保存工具", "提前保存 afterglow-decrypt.html。"],
                ["保存附件", "下载密文包，与纸卡分开放。"],
                ["断网核对", "打开工具，选择密文包，用下方公钥核对来源。"],
                ["拆信", "按提示填写完整密钥。指纹不符请停止。"],
              ].map(([title, desc], idx) => (
                <li key={title} className="flex items-start gap-3 text-xs leading-5">
                  <span className="mt-0.5 flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-[#f5f2ec] text-[10px] font-semibold text-[#171923] ring-1 ring-[#e6dfd6]">
                    {idx + 1}
                  </span>
                  <div className="min-w-0">
                    <span className="font-semibold text-[#171923]">{title}：</span>
                    <span className="text-[#4a4e5a]">{desc}</span>
                  </div>
                </li>
              ))}
            </ol>
          </div>

          <div className="mt-6 grid gap-4 rounded-[8px] border border-[#ddd6cc] bg-white p-4 sm:grid-cols-[1.5fr_1fr]">
            <div className="min-w-0">
              <div className="text-[11px] font-semibold text-[#4a4e5a]">来源公钥（用于核验文件真伪）</div>
              <code className="mono mt-1.5 block break-all rounded-lg bg-[#faf8f4] px-2.5 py-2 text-[10.5px] leading-4 text-[#171923]">
                {data.ownerPub}
              </code>
            </div>
            <div className="sm:border-l sm:border-[#eae4dc] sm:pl-4">
              <div className="text-[11px] font-semibold text-[#4a4e5a]">口头核对短码</div>
              <code className="mono mt-1.5 block text-[14px] font-bold tracking-wide text-[#171923]">
                {formatFingerprintGrouped(data.fingerprint)}
              </code>
              <div className="mt-1 text-[10px] text-[#666b78]">可当面或电话核对</div>
            </div>
          </div>

          <div className="paper-rule mt-5 border-t border-[#eae4dc] pt-3.5 text-[11px] leading-5 text-[#666b78]">
            纸卡请离线保管，勿拍照转发。遗失时立即联系发起人。
          </div>
        </div>
      )}
    </Modal>
  );
}
