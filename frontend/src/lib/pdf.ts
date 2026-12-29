import { drawPaperQR } from "./paperQR";
import { saveBlob } from "./api";

const A4_PT_W = 595.28;
const A4_PT_H = 841.89;
const DPI_SCALE = 3.5; // ~252 DPI (2083 x 2947 px) — razor-sharp print quality & fast lossless deflate

const FONT_SANS = '-apple-system, "SF Pro Display", "SF Pro Text", "PingFang SC", "Hiragino Sans GB", "Noto Sans CJK SC", "Microsoft YaHei", sans-serif';
const FONT_SERIF_CN = '"Songti SC", "STSong", "Noto Serif CJK SC", "Source Han Serif SC", "PingFang SC", Georgia, serif';
const FONT_BRAND = '"AfterGlowWordmark", Georgia, serif';
const FONT_MONO = '"SF Mono", "Menlo", "Monaco", "Cascadia Code", "Roboto Mono", monospace';

async function ensureBrandFontReady(): Promise<void> {
  if (typeof document === "undefined" || !("fonts" in document) || !document.fonts?.load) return;
  try {
    await Promise.race([
      document.fonts.load('600 16px "AfterGlowWordmark"'),
      new Promise<void>((resolve) => setTimeout(resolve, 800)),
    ]);
  } catch {
    // Fallback cleanly to Georgia serif if font loading is unavailable
  }
}

const COLOR = {
  paper: "#FDFBF6",
  ink: "#14161F",
  inkSecondary: "#4A4E5C",
  inkMuted: "#646875",
  inkQuiet: "#8E909A",
  frame: "#E4DDD2",
  cornerAccent: "#C5A077",
  rule: "#DDD5C8",
  plateBg: "#F6F1E8",
  plateBorder: "#E8DFD2",
  badgeBg: "#F2ECE1",
  warmText: "#924D1E",
  warmSeal: "#A86230",
  green: "#1E5F42",
  greenSeal: "#276B4C",
};

export interface RecipientKeyPdfInput {
  recipientLabel: string;
  recipientEmail: string;
  claimKeyId: string;
  claimPaper: string;
  ownerName: string;
  ownerEmail: string;
  ownerPub: string;
  fingerprint: string;
  issuedAt?: Date;
}

export interface WitnessLetterPdfInput {
  witnessName: string;
  witnessEmail: string;
  passphrase: string;
  ownerName: string;
  ownerEmail: string;
  issuedAt?: Date;
}

export interface OwnerRecoveryPdfInput {
  ownerName: string;
  ownerEmail: string;
  loginPassword?: string;
  vaultPassword?: string;
  recoveryCode: string;
  killSwitchCode?: string;
  splitFactorEnabled?: boolean;
  ownerPub: string;
  fingerprint: string;
  executorId?: string;
  executorEmail?: string;
  executorSecret?: string;
  issuedAt?: Date;
}

export interface KillSwitchCardPdfInput {
  ownerName: string;
  ownerEmail: string;
  killSwitchCode: string;
  consoleOrigin?: string;
  issuedAt?: Date;
}

function formatChineseDate(date: Date = new Date()): string {
  const y = date.getFullYear();
  const m = String(date.getMonth() + 1).padStart(2, "0");
  const d = String(date.getDate()).padStart(2, "0");
  return `${y} 年 ${m} 月 ${d} 日`;
}

export function formatFingerprintGrouped(fp: string): string {
  const clean = fp.replace(/\s+/g, "");
  return clean.match(/.{1,4}/g)?.join(" ") ?? fp;
}

const GROUPED_PAPER_KEY = /^AG(?:CK|RC)1-(?:[A-Z0-9]{5}-){10}[A-Z0-9]{5}$/;

export function splitKeyLines(key: string): string[] {
  if (GROUPED_PAPER_KEY.test(key)) {
    const parts = key.split("-");
    return [parts.slice(0, 6).join("-"), parts.slice(6).join("-")];
  }
  const symbols = Array.from(key);
  if (symbols.length > 34) {
    const mid = Math.ceil(symbols.length / 2);
    return [symbols.slice(0, mid).join(""), symbols.slice(mid).join("")];
  }
  return [key];
}

function createA4Canvas(): { canvas: HTMLCanvasElement; ctx: CanvasRenderingContext2D } {
  const canvas = document.createElement("canvas");
  canvas.width = Math.round(A4_PT_W * DPI_SCALE);
  canvas.height = Math.round(A4_PT_H * DPI_SCALE);
  const ctx = canvas.getContext("2d");
  if (!ctx) throw new Error("无法创建画布上下文");
  ctx.scale(DPI_SCALE, DPI_SCALE);
  ctx.fillStyle = COLOR.paper;
  ctx.fillRect(0, 0, A4_PT_W, A4_PT_H);
  ctx.textBaseline = "alphabetic";
  return { canvas, ctx };
}

function roundRectPath(ctx: CanvasRenderingContext2D, x: number, y: number, w: number, h: number, r: number) {
  const radius = Math.min(r, w / 2, h / 2);
  ctx.beginPath();
  ctx.moveTo(x + radius, y);
  ctx.arcTo(x + w, y, x + w, y + h, radius);
  ctx.arcTo(x + w, y + h, x, y + h, radius);
  ctx.arcTo(x, y + h, x, y, radius);
  ctx.arcTo(x, y, x + w, y, radius);
  ctx.closePath();
}

function drawRoundedRect(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  w: number,
  h: number,
  r: number,
  options: { fill?: string; stroke?: string; lineWidth?: number } = {},
) {
  roundRectPath(ctx, x, y, w, h, r);
  if (options.fill) {
    ctx.fillStyle = options.fill;
    ctx.fill();
  }
  if (options.stroke) {
    ctx.strokeStyle = options.stroke;
    ctx.lineWidth = options.lineWidth ?? 0.85;
    ctx.stroke();
  }
}

function drawLine(ctx: CanvasRenderingContext2D, x1: number, y1: number, x2: number, y2: number, color = COLOR.rule, width = 0.75) {
  ctx.beginPath();
  ctx.moveTo(x1, y1);
  ctx.lineTo(x2, y2);
  ctx.strokeStyle = color;
  ctx.lineWidth = width;
  ctx.stroke();
}

function drawEmblem(ctx: CanvasRenderingContext2D, x: number, y: number, size: number) {
  ctx.save();
  const s = size / 120;
  const r = size * 0.24;

  // Match exact website BrandMark: crisp warm-white tile, sky-indigo-amber-coral arch, warm sun core & horizon sill
  const bgGrad = ctx.createLinearGradient(x, y, x + size * 0.85, y + size);
  bgGrad.addColorStop(0, "#FFFFFF");
  bgGrad.addColorStop(1, "#F6F7FB");

  roundRectPath(ctx, x, y, size, size, r);
  ctx.fillStyle = bgGrad;
  ctx.fill();

  ctx.save();
  ctx.clip();

  // Architectural arch silhouette: M35 93 V54 A25 25 0 0 1 85 54 V93 Z
  const traceArch = () => {
    ctx.beginPath();
    ctx.moveTo(x + 35 * s, y + 93 * s);
    ctx.lineTo(x + 35 * s, y + 54 * s);
    ctx.arc(x + 60 * s, y + 54 * s, 25 * s, Math.PI, 0, false);
    ctx.lineTo(x + 85 * s, y + 93 * s);
    ctx.closePath();
  };

  const archGrad = ctx.createLinearGradient(x + 60 * s, y + 29 * s, x + 60 * s, y + 93 * s);
  archGrad.addColorStop(0, "#3B82F6");
  archGrad.addColorStop(0.38, "#7C6BF5");
  archGrad.addColorStop(0.72, "#F59E0B");
  archGrad.addColorStop(1, "#FDA4AF");
  traceArch();
  ctx.fillStyle = archGrad;
  ctx.fill();

  // Soft warm rising sun core inside the arch base
  const sunCore = ctx.createRadialGradient(
    x + 60 * s,
    y + 88 * s,
    0,
    x + 60 * s,
    y + 88 * s,
    48 * s,
  );
  sunCore.addColorStop(0, "rgba(255, 247, 237, 0.95)");
  sunCore.addColorStop(0.46, "rgba(253, 230, 138, 0.58)");
  sunCore.addColorStop(1, "rgba(245, 158, 11, 0)");
  traceArch();
  ctx.fillStyle = sunCore;
  ctx.fill();

  // Clean horizon sill bar
  drawRoundedRect(ctx, x + 28 * s, y + 93 * s, 64 * s, 3.5 * s, 1.75 * s, { fill: "#E2E8F0" });

  ctx.restore();

  // Subtle architectural ring matching ring-1 ring-[#E5E7EB]
  roundRectPath(ctx, x, y, size, size, r);
  ctx.strokeStyle = "#E5E7EB";
  ctx.lineWidth = Math.max(0.75, 1.1 * s);
  ctx.stroke();

  ctx.restore();
}

function drawQR(ctx: CanvasRenderingContext2D, content: string, x: number, y: number, size: number) {
  // Match the ivory key plate without letting its border reach the quiet zone.
  drawRoundedRect(ctx, x - 7, y - 7, size + 14, size + 14, 5, {
    fill: "#ffffff", stroke: COLOR.plateBorder, lineWidth: 0.55,
  });
  drawPaperQR(ctx, content, (x + size / 2) * DPI_SCALE, (y + size / 2) * DPI_SCALE, (size + 8) * DPI_SCALE);
}

// Never trim or add separators inside addresses and credentials. Iterating by
// code point also keeps non-BMP characters intact at a line boundary.
function exactRows(ctx: CanvasRenderingContext2D, value: string, width: number, limit: number) {
  const rows: string[] = [];
  let row = "";
  for (const symbol of value) {
    if (row && ctx.measureText(row + symbol).width > width) {
      rows.push(row);
      if (rows.length >= limit) return null;
      row = "";
    }
    row += symbol;
  }
  if (row) rows.push(row);
  return rows;
}

// Leave the top-right seal unobstructed. Short identities keep their original
// baseline. On long cards, give the address its own rows and move the rule.
function drawCardHeading(
  ctx: CanvasRenderingContext2D, margin: number, title: string, titleSize: number,
  person: string, email: string, detail: string,
) {
  const width = A4_PT_W - 2 * margin - 68;
  const oneLine = [person, email, detail].filter(Boolean).join("  ·  ");
  for (const size of [9.4, 8.7, 8]) {
    const font = `400 ${size}px ${FONT_SANS}`;
    ctx.font = font;
    const fields = ctx.measureText(oneLine).width <= width ? [oneLine] : [person + "  ·  " + detail, email];
    const rows = fields.map(field => exactRows(ctx, field, width, 7));
    if (rows.includes(null)) continue;
    const lines = rows.flatMap(field => field ?? []);
    if (lines.length > 7) continue;
    const leading = size + 2.5;
    const titleY = Math.max(108, Math.min(128, 141 - (lines.length - 1) * leading));
    const first = titleY + (lines.length > 3 ? 17 : 22);
    const rule = Math.max(174, Math.ceil(first + (lines.length - 1) * leading + 10));
    if (rule > 200) continue;
    ctx.fillStyle = COLOR.ink;
    ctx.font = `600 ${titleSize}px ${FONT_SERIF_CN}`;
    ctx.fillText(title, margin, titleY);
    ctx.fillStyle = COLOR.inkSecondary;
    ctx.font = font;
    lines.forEach((row, index) => ctx.fillText(row, margin, first + index * leading));
    drawSingleRule(ctx, margin, A4_PT_W - margin, rule);
    return Math.max(0, rule - 184);
  }
  throw new Error("称呼和邮箱过长，无法完整排印，请核对后再导出。");
}

// A manual transcription must reproduce the QR payload byte for byte. In
// particular, a hyphen inside a witness or cancellation code is data.
function drawPaperCode(
  ctx: CanvasRenderingContext2D, value: string, x: number, top: number, width: number,
  height: number, primarySize: number, extraSpace = 0,
) {
  const padding = 13;
  const usable = width - 2 * padding;
  const preferred = splitKeyLines(value);
  if (GROUPED_PAPER_KEY.test(value)) preferred[0] += "-";
  for (const size of [primarySize, 10, 9, 8]) {
    ctx.font = `600 ${size}px ${FONT_MONO}`;
    const leading = size + 3;
    const cap = Math.floor((height + extraSpace - 12) / leading);
    const rows = preferred.join("") === value && preferred.every(row => ctx.measureText(row).width <= usable)
      ? preferred
      : exactRows(ctx, value, usable, cap);
    if (!rows?.length || rows.length > cap) continue;
    const plateHeight = Math.max(height, rows.length * leading + 12);
    drawRoundedRect(ctx, x, top, width, plateHeight, 5, {
      fill: COLOR.plateBg, stroke: COLOR.plateBorder, lineWidth: 0.55,
    });
    ctx.fillStyle = COLOR.ink;
    const step = rows.length < 3 ? 20 : leading;
    const first = top + (plateHeight - (rows.length - 1) * step) / 2 + size * 0.35;
    rows.forEach((row, index) => ctx.fillText(row, x + padding, first + index * step));
    return;
  }
  throw new Error("核实码过长，无法完整排印，请在页面另行保存完整核实码。");
}

function wrapMixedText(ctx: CanvasRenderingContext2D, text: string, maxWidth: number): string[] {
  const tokens = text.match(/[A-Za-z0-9._:/@-]+|\s+|[^\sA-Za-z0-9._:/@-]/g) ?? [];
  const lines: string[] = [];
  let current = "";

  for (const token of tokens) {
    if (token === "\n") {
      lines.push(current.trimEnd());
      current = "";
      continue;
    }
    const candidate = current + token;
    if (ctx.measureText(candidate).width <= maxWidth) {
      current = candidate;
      continue;
    }
    if (current.trim().length > 0) {
      lines.push(current.trimEnd());
      current = token.trimStart();
    } else {
      current = token;
    }
    // If a single long token still exceeds maxWidth, break character by character
    while (ctx.measureText(current).width > maxWidth && current.length > 1) {
      let cut = current.length - 1;
      while (cut > 1 && ctx.measureText(current.slice(0, cut)).width > maxWidth) {
        cut -= 1;
      }
      lines.push(current.slice(0, cut));
      current = current.slice(cut);
    }
  }
  if (current.trim().length > 0) lines.push(current.trimEnd());
  return lines;
}

function drawParagraph(
  ctx: CanvasRenderingContext2D,
  text: string,
  x: number,
  y: number,
  maxWidth: number,
  lineHeight: number,
): number {
  const lines = wrapMixedText(ctx, text, maxWidth);
  lines.forEach((line, index) => {
    ctx.fillText(line, x, y + index * lineHeight);
  });
  return y + lines.length * lineHeight;
}

function drawArchivalFrame(ctx: CanvasRenderingContext2D) {
  const inset = 22;
  const w = A4_PT_W - inset * 2;
  const h = A4_PT_H - inset * 2;

  ctx.save();
  // Crisp single hairline bookplate border
  ctx.strokeStyle = COLOR.frame;
  ctx.lineWidth = 0.6;
  ctx.strokeRect(inset, inset, w, h);

  // Delicate warm-bronze corner miter ticks (ceremonial print touch)
  const tick = 9;
  const cOff = inset + 3.5;
  const x2 = A4_PT_W - cOff;
  const y2 = A4_PT_H - cOff;
  ctx.strokeStyle = COLOR.cornerAccent;
  ctx.lineWidth = 0.85;
  ctx.beginPath();
  // Top-left
  ctx.moveTo(cOff, cOff + tick);
  ctx.lineTo(cOff, cOff);
  ctx.lineTo(cOff + tick, cOff);
  // Top-right
  ctx.moveTo(x2 - tick, cOff);
  ctx.lineTo(x2, cOff);
  ctx.lineTo(x2, cOff + tick);
  // Bottom-left
  ctx.moveTo(cOff, y2 - tick);
  ctx.lineTo(cOff, y2);
  ctx.lineTo(cOff + tick, y2);
  // Bottom-right
  ctx.moveTo(x2 - tick, y2);
  ctx.lineTo(x2, y2);
  ctx.lineTo(x2, y2 - tick);
  ctx.stroke();
  ctx.restore();
}

function drawSingleRule(ctx: CanvasRenderingContext2D, x1: number, x2: number, y: number) {
  drawLine(ctx, x1, y, x2, y, COLOR.rule, 0.65);
}

/**
 * Minimalist single-line Archival Seal (arch-shaped letterpress stamp)
 * Clean single arch hairline with pure numeral / Chinese mark — zero double lines, zero awkward English.
 */
function drawArchivalSeal(
  ctx: CanvasRenderingContext2D,
  rightEdge: number,
  topY: number,
  codeText: string,
  subText: string,
  color = COLOR.warmSeal,
) {
  const w = 52;
  const h = 56;
  const x = rightEdge - w;
  const cx = x + w / 2;
  const archR = w / 2;
  const archCy = topY + archR;

  ctx.save();
  ctx.strokeStyle = color;
  ctx.fillStyle = color;

  // Single crisp arch outline
  ctx.beginPath();
  ctx.moveTo(x, topY + h);
  ctx.lineTo(x, archCy);
  ctx.arc(cx, archCy, archR, Math.PI, 0, false);
  ctx.lineTo(x + w, topY + h);
  ctx.closePath();
  ctx.lineWidth = 0.85;
  ctx.stroke();

  // Quiet horizon divider inside the seal
  ctx.beginPath();
  ctx.moveTo(x + 9, topY + 34.5);
  ctx.lineTo(x + w - 9, topY + 34.5);
  ctx.lineWidth = 0.55;
  ctx.stroke();

  // Upper numeral (e.g. 01 / 02) + lower Chinese label (e.g. 双钥分存)
  ctx.textAlign = "center";
  ctx.font = `600 8.8px ${FONT_BRAND}`;
  ctx.fillText(codeText, cx, topY + 27);
  ctx.font = `500 7.6px ${FONT_SERIF_CN}`;
  ctx.fillText(subText, cx, topY + 46.5);
  ctx.textAlign = "left";

  ctx.restore();
}

function drawDocumentHeader(ctx: CanvasRenderingContext2D, marginX: number, docTag: string, dateStr: string) {
  drawArchivalFrame(ctx);
  const rightX = A4_PT_W - marginX;

  // Refined 22pt Arch-Glow emblem + crisp monochrome AfterGlow wordmark
  drawEmblem(ctx, marginX, 46, 22);

  ctx.font = `600 14.5px ${FONT_BRAND}`;
  ctx.fillStyle = COLOR.ink;
  ctx.fillText("AfterGlow", marginX + 29, 62);

  ctx.textAlign = "right";
  ctx.fillStyle = COLOR.inkMuted;
  ctx.font = `500 8.3px ${FONT_SANS}`;
  ctx.fillText(`${docTag}  ·  ${dateStr}`, rightX, 61.5);
  ctx.textAlign = "left";

  drawSingleRule(ctx, marginX, rightX, 78);
}

function drawDocumentFooter(ctx: CanvasRenderingContext2D, marginX: number, noticeText: string) {
  const rightX = A4_PT_W - marginX;
  const contentW = rightX - marginX;
  drawSingleRule(ctx, marginX, rightX, 756);

  ctx.fillStyle = COLOR.inkMuted;
  ctx.font = `400 8px ${FONT_SANS}`;
  drawParagraph(ctx, noticeText, marginX, 773, contentW, 13);

  ctx.fillStyle = COLOR.inkQuiet;
  ctx.font = `400 7.5px ${FONT_SANS}`;
  ctx.fillText("AfterGlow  ·  离线纸质档案", marginX, 802);
  ctx.textAlign = "right";
  ctx.fillText("请妥善离线封存", rightX, 802);
  ctx.textAlign = "left";
}

function drawNumberedSteps(
  ctx: CanvasRenderingContext2D,
  steps: Array<{ title: string; body: string }>,
  marginX: number,
  startY: number,
  contentW: number,
): number {
  let y = startY;
  steps.forEach((step, idx) => {
    const badgeR = 9;
    const badgeCx = marginX + badgeR;
    const badgeCy = y - 3;

    ctx.beginPath();
    ctx.arc(badgeCx, badgeCy, badgeR, 0, Math.PI * 2);
    ctx.fillStyle = COLOR.badgeBg;
    ctx.fill();

    ctx.fillStyle = COLOR.ink;
    ctx.font = `600 9px ${FONT_SANS}`;
    ctx.textAlign = "center";
    ctx.fillText(String(idx + 1), badgeCx, badgeCy + 3.2);
    ctx.textAlign = "left";

    const textX = marginX + 28;
    const textW = contentW - 28;

    ctx.fillStyle = COLOR.ink;
    ctx.font = `600 10.5px ${FONT_SANS}`;
    ctx.fillText(step.title, textX, y);

    ctx.fillStyle = COLOR.inkSecondary;
    ctx.font = `400 9.5px ${FONT_SANS}`;
    const afterBodyY = drawParagraph(ctx, step.body, textX, y + 15, textW, 14.5);
    y = afterBodyY + 11;
  });
  return y;
}

function drawAuthenticityCard(
  ctx: CanvasRenderingContext2D,
  marginX: number,
  y: number,
  contentW: number,
  ownerPub: string,
  fingerprint: string,
) {
  const rightX = marginX + Math.round(contentW * 0.68);
  const leftW = rightX - marginX - 24;

  // Single crisp hairline separating body from authenticity colophon
  drawSingleRule(ctx, marginX, marginX + contentW, y);

  ctx.fillStyle = COLOR.inkQuiet;
  ctx.font = `500 8px ${FONT_SANS}`;
  ctx.fillText("来源公钥（公开非机密 · 用于核验文件真伪）", marginX, y + 25);

  ctx.fillStyle = COLOR.inkSecondary;
  ctx.font = `500 8.5px ${FONT_MONO}`;
  const pubLines = wrapMixedText(ctx, ownerPub, leftW);
  pubLines.slice(0, 2).forEach((line, idx) => {
    ctx.fillText(line, marginX, y + 43 + idx * 13);
  });

  ctx.fillStyle = COLOR.warmText;
  ctx.font = `500 8px ${FONT_SANS}`;
  ctx.fillText("口头核对短码", rightX, y + 25);

  ctx.fillStyle = COLOR.ink;
  ctx.font = `600 11.6px ${FONT_MONO}`;
  ctx.fillText(formatFingerprintGrouped(fingerprint), rightX, y + 45);
}

// --- Pure Spec-Compliant PDF 1.4 Encoder (Lossless FlateDecode RGB or JPEG DCTDecode) ---

function asciiBytes(text: string): Uint8Array {
  const out = new Uint8Array(text.length);
  for (let i = 0; i < text.length; i += 1) {
    out[i] = text.charCodeAt(i) & 0xff;
  }
  return out;
}

function concatBytes(chunks: Uint8Array[]): Uint8Array {
  const total = chunks.reduce((sum, c) => sum + c.length, 0);
  const out = new Uint8Array(total);
  let offset = 0;
  for (const c of chunks) {
    out.set(c, offset);
    offset += c.length;
  }
  return out;
}

function pdfHexUTF16BE(text: string): string {
  // UTF-16BE with BOM (FEFF) allows arbitrary Chinese characters in PDF metadata (/Title)
  let hex = "FEFF";
  for (let i = 0; i < text.length; i += 1) {
    hex += text.charCodeAt(i).toString(16).toUpperCase().padStart(4, "0");
  }
  return `<${hex}>`;
}

export function buildSinglePagePdf(options: {
  widthPx: number;
  heightPx: number;
  imageBytes: Uint8Array;
  filter: "FlateDecode" | "DCTDecode";
  title?: string;
}): Uint8Array {
  const { widthPx, heightPx, imageBytes, filter, title = "AfterGlow Document" } = options;
  const pageW = A4_PT_W.toFixed(2);
  const pageH = A4_PT_H.toFixed(2);
  const contentStream = asciiBytes(`q\n${pageW} 0 0 ${pageH} 0 0 cm\n/Im0 Do\nQ\n`);

  const objects: Uint8Array[] = [
    // 1: Catalog
    asciiBytes("<< /Type /Catalog /Pages 2 0 R >>"),
    // 2: Pages
    asciiBytes("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
    // 3: Page
    asciiBytes(
      `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 ${pageW} ${pageH}] /Resources << /XObject << /Im0 4 0 R >> >> /Contents 5 0 R >>`,
    ),
    // 4: Image XObject
    concatBytes([
      asciiBytes(
        `<< /Type /XObject /Subtype /Image /Width ${widthPx} /Height ${heightPx} /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /${filter} /Length ${imageBytes.length} >>\nstream\n`,
      ),
      imageBytes,
      asciiBytes("\nendstream"),
    ]),
    // 5: Content Stream
    concatBytes([
      asciiBytes(`<< /Length ${contentStream.length} >>\nstream\n`),
      contentStream,
      asciiBytes("endstream"),
    ]),
    // 6: Document Info
    asciiBytes(`<< /Title ${pdfHexUTF16BE(title)} /Creator (AfterGlow) /Producer (AfterGlow Offline PDF Engine) >>`),
  ];

  const chunks: Uint8Array[] = [];
  // Standard PDF 1.4 binary header comment
  chunks.push(new Uint8Array([0x25, 0x50, 0x44, 0x46, 0x2d, 0x31, 0x2e, 0x34, 0x0a, 0x25, 0xe2, 0xe3, 0xcf, 0xd3, 0x0a]));

  let cursor = chunks[0].length;
  const offsets: number[] = [0];

  objects.forEach((body, idx) => {
    offsets.push(cursor);
    const head = asciiBytes(`${idx + 1} 0 obj\n`);
    const tail = asciiBytes("\nendobj\n");
    chunks.push(head, body, tail);
    cursor += head.length + body.length + tail.length;
  });

  const xrefOffset = cursor;
  let xref = `xref\n0 ${objects.length + 1}\n0000000000 65535 f \n`;
  for (let i = 1; i <= objects.length; i += 1) {
    xref += `${String(offsets[i]).padStart(10, "0")} 00000 n \n`;
  }
  const trailer = `trailer\n<< /Size ${objects.length + 1} /Root 1 0 R /Info 6 0 R >>\nstartxref\n${xrefOffset}\n%%EOF\n`;
  chunks.push(asciiBytes(xref + trailer));

  return concatBytes(chunks);
}

async function compressZlib(raw: Uint8Array): Promise<Uint8Array> {
  const stream = new Blob([raw.buffer as ArrayBuffer]).stream().pipeThrough(new CompressionStream("deflate"));
  const buffer = await new Response(stream).arrayBuffer();
  return new Uint8Array(buffer);
}

async function canvasToPdfBlob(canvas: HTMLCanvasElement, title: string): Promise<Blob> {
  const { width, height } = canvas;
  const ctx = canvas.getContext("2d");
  if (!ctx) throw new Error("无法读取画布数据");

  if (typeof CompressionStream !== "undefined") {
    const rgba = ctx.getImageData(0, 0, width, height).data;
    const rgb = new Uint8Array(width * height * 3);
    for (let src = 0, dst = 0; src < rgba.length; src += 4, dst += 3) {
      rgb[dst] = rgba[src];
      rgb[dst + 1] = rgba[src + 1];
      rgb[dst + 2] = rgba[src + 2];
    }
    const deflated = await compressZlib(rgb);
    const pdfBytes = buildSinglePagePdf({ widthPx: width, heightPx: height, imageBytes: deflated, filter: "FlateDecode", title });
    return new Blob([pdfBytes.buffer as ArrayBuffer], { type: "application/pdf" });
  }

  // Fallback for environments without CompressionStream
  const dataUrl = canvas.toDataURL("image/jpeg", 0.96);
  const base64 = dataUrl.split(",")[1];
  const binary = atob(base64);
  const jpegBytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i += 1) jpegBytes[i] = binary.charCodeAt(i);
  const pdfBytes = buildSinglePagePdf({ widthPx: width, heightPx: height, imageBytes: jpegBytes, filter: "DCTDecode", title });
  return new Blob([pdfBytes.buffer as ArrayBuffer], { type: "application/pdf" });
}

export function downloadPdfBlob(blob: Blob, filename: string) {
  saveBlob(blob, filename, "application/pdf");
}

// --- Template 1: Ceremonial Archival Stationery — Recipient Access Key PDF ---

export async function generateRecipientKeyPDF(input: RecipientKeyPdfInput): Promise<Blob> {
  await ensureBrandFontReady();
  const { canvas, ctx } = createA4Canvas();
  const marginX = 56;
  const contentW = A4_PT_W - marginX * 2;
  const rightEdge = marginX + contentW;
  const dateStr = formatChineseDate(input.issuedAt);
  const ownerDisplay = input.ownerName || "发起人";

  drawDocumentHeader(ctx, marginX, "数字遗产访问密钥", dateStr);
  const offset = drawCardHeading(ctx, marginX, "数字遗产访问密钥", 27,
    `致 ${input.recipientLabel}`, input.recipientEmail, `由 ${ownerDisplay} 签发`);

  drawArchivalSeal(ctx, rightEdge, 99, "密钥", "离线交接");

  const qrSize = 114;
  const qrX = marginX + 7;
  const qrY = 208 + offset;
  drawQR(ctx, input.claimPaper, qrX, qrY, qrSize);

  const rightColX = marginX + qrSize + 40;
  const rightColW = rightEdge - rightColX;

  ctx.fillStyle = COLOR.warmText;
  ctx.font = `600 10px ${FONT_BRAND}`;
  ctx.fillText("01", rightColX, qrY + 8);
  ctx.fillStyle = COLOR.ink;
  ctx.font = `600 11.5px ${FONT_SERIF_CN}`;
  ctx.fillText("专属访问密钥", rightColX + 18, qrY + 8);

  ctx.fillStyle = COLOR.inkSecondary;
  ctx.font = `400 8.8px ${FONT_SANS}`;
  ctx.fillText("请逐组输入完整密钥。二维码含密钥，切勿外传。", rightColX, qrY + 25);

  drawPaperCode(ctx, input.claimPaper, rightColX, qrY + 37, rightColW, 58, 11);

  ctx.fillStyle = COLOR.inkQuiet;
  ctx.font = `400 8px ${FONT_MONO}`;
  ctx.fillText(`KEY ID · ${input.claimKeyId}`, rightColX, qrY + qrSize + 4);

  // Generous open whitespace instead of cluttered extra divider lines
  ctx.fillStyle = COLOR.ink;
  ctx.font = `600 11.5px ${FONT_SERIF_CN}`;
  ctx.fillText("如何使用本凭证", marginX, 376);

  drawNumberedSteps(
    ctx,
    [
      {
        title: "保存离线打开工具",
        body: "提前向发起人获取 afterglow-decrypt.html，核对后离线保存。",
      },
      {
        title: "保存收到的加密附件",
        body: "收到 .agbundle.json 附件后保存到本机，切勿运行陌生邮件中的程序。",
      },
      {
        title: "断网核对来源真伪",
        body: "断网后用浏览器打开离线工具，导入文件并对照下方来源公钥与短码确认真伪。",
      },
      {
        title: "输入密钥阅读",
        body: "逐组输入上方完整密钥，核对来源后阅读。",
      },
    ],
    marginX,
    404,
    contentW,
  );

  drawAuthenticityCard(ctx, marginX, 668, contentW, input.ownerPub, input.fingerprint);

  drawDocumentFooter(
    ctx,
    marginX,
    "本卡含领取密钥，不含信件正文。请与密文分开保管，勿拍照转发。遗失后立即联系发起人。",
  );

  return canvasToPdfBlob(canvas, `AfterGlow 数字遗产访问密钥 - ${input.recipientLabel}`);
}

// --- Template 2: Ceremonial Archival Stationery — Witness Handover Letter PDF ---

export async function generateWitnessLetterPDF(input: WitnessLetterPdfInput): Promise<Blob> {
  await ensureBrandFontReady();
  const { canvas, ctx } = createA4Canvas();
  const marginX = 56;
  const contentW = A4_PT_W - marginX * 2;
  const rightEdge = marginX + contentW;
  const dateStr = formatChineseDate(input.issuedAt);
  const ownerDisplay = input.ownerName || "发起人";

  drawDocumentHeader(ctx, marginX, "见证人核实函", dateStr);
  const offset = drawCardHeading(ctx, marginX, "见证人核实函", 27,
    `受托见证人：${input.witnessName}`, input.witnessEmail, `由 ${ownerDisplay} 签发`);

  drawArchivalSeal(ctx, rightEdge, 99, "见证", "独立核实");

  const qrSize = 112;
  const qrX = marginX + 7;
  const qrY = 208 + offset;
  drawQR(ctx, input.passphrase, qrX, qrY, qrSize);

  const rightColX = marginX + qrSize + 40;
  const rightColW = rightEdge - rightColX;

  ctx.fillStyle = COLOR.warmText;
  ctx.font = `600 10px ${FONT_BRAND}`;
  ctx.fillText("01", rightColX, qrY + 9);
  ctx.fillStyle = COLOR.ink;
  ctx.font = `600 11.5px ${FONT_SERIF_CN}`;
  ctx.fillText("专属核实码", rightColX + 18, qrY + 9);

  ctx.fillStyle = COLOR.inkSecondary;
  ctx.font = `400 8.8px ${FONT_SANS}`;
  ctx.fillText("见证人仅参与近况核实，看不到私密信匣内的任何内容。", rightColX, qrY + 27);

  drawPaperCode(ctx, input.passphrase, rightColX, qrY + 40, rightColW, 56, 11.4, 50);

  ctx.fillStyle = COLOR.warmText;
  ctx.font = `600 10px ${FONT_BRAND}`;
  ctx.fillText("02", marginX, 404);
  ctx.fillStyle = COLOR.ink;
  ctx.font = `600 11.5px ${FONT_SERIF_CN}`;
  ctx.fillText("收到核实通知时如何处理", marginX + 18, 404);

  drawNumberedSteps(
    ctx,
    [
      {
        title: "先通过独立渠道确认近况",
        body: "请务必通过电话、当面或联系亲友等方式确认真实情况，切勿仅凭一封邮件判断。",
      },
      {
        title: "打开邮件中的专属核实链接",
        body: "点击通知邮件里的核实链接读取核实范围，打开页面本身不会自动提交任何意见。",
      },
      {
        title: "输入本函核实码并提交意见",
        body: "如有疑问，请选「本人平安或有疑问，暂停交付」。没有此选项时，请联系执行人。",
      },
    ],
    marginX,
    440,
    contentW,
  );

  drawDocumentFooter(
    ctx,
    marginX,
    "请将本核实码与通知邮箱分开保管，勿存在同一邮件或聊天记录中；如遗失请联系发起人重新签发。",
  );

  return canvasToPdfBlob(canvas, `AfterGlow 见证人核实函 - ${input.witnessName}`);
}

// --- Template 3: Ceremonial Letterpress Folio — Owner Recovery Card PDF ---

function drawMonoAutoFit(
  ctx: CanvasRenderingContext2D,
  text: string,
  x: number,
  y: number,
  maxWidth: number,
  primarySize = 11,
) {
  ctx.fillStyle = COLOR.ink;
  for (const size of [primarySize, primarySize - 1, 8]) {
    ctx.font = `600 ${size}px ${FONT_MONO}`;
    const lines = exactRows(ctx, text, maxWidth, 2);
    if (!lines) continue;
    lines.forEach((line, index) => ctx.fillText(line, x, y + (lines.length === 1 ? 0 : index * 12 - 6)));
    return;
  }
  throw new Error("文字过长，无法完整排印。请另行保存长密码或网址。");
}

export async function generateOwnerRecoveryPDF(input: OwnerRecoveryPdfInput): Promise<Blob> {
  await ensureBrandFontReady();
  const { canvas, ctx } = createA4Canvas();
  const marginX = 56;
  const contentW = A4_PT_W - marginX * 2;
  const rightEdge = marginX + contentW;
  const dateStr = formatChineseDate(input.issuedAt);
  const splitMode = input.splitFactorEnabled !== false;

  // 1) Archival Header & Clean Serif Title Band (no English eyebrow, single crisp hairline)
  drawDocumentHeader(ctx, marginX, "账号恢复卡", dateStr);
  const offset = drawCardHeading(ctx, marginX, "账号恢复卡", 28,
    input.ownerName || "持有人", input.ownerEmail, splitMode ? "双钥分存保护" : "单卡离线恢复");

  drawArchivalSeal(ctx, rightEdge, 99, splitMode ? "01 / 02" : "档案", splitMode ? "双钥分存" : "离线恢复");

  const hasExecutor = Boolean(input.executorSecret);

  const qrSize = 114;
  const qrX = marginX + 7;
  const qrY = (hasExecutor ? 206 : 214) + offset;
  drawQR(ctx, input.recoveryCode, qrX, qrY, qrSize);

  const rightColX = marginX + qrSize + 40;
  const rightColW = rightEdge - rightColX;

  ctx.fillStyle = COLOR.warmText;
  ctx.font = `600 10px ${FONT_BRAND}`;
  ctx.fillText("01", rightColX, qrY + 8);

  ctx.fillStyle = COLOR.ink;
  ctx.font = `600 11.5px ${FONT_SERIF_CN}`;
  ctx.fillText(splitMode ? "第一把钥匙 · 账号恢复码" : "账号恢复码", rightColX + 18, qrY + 8);

  ctx.fillStyle = COLOR.inkSecondary;
  ctx.font = `400 8.8px ${FONT_SANS}`;
  ctx.fillText(
    splitMode
      ? "忘记密码时，须配合另一处的「紧急撤回码」一起重设。"
      : "忘记密码时用于重设账号与信匣密码，用一次即失效。",
    rightColX,
    qrY + 25,
  );

  drawPaperCode(ctx, input.recoveryCode, rightColX, qrY + 37, rightColW, 58, 11.2);

  ctx.fillStyle = COLOR.inkQuiet;
  ctx.font = `400 8px ${FONT_SANS}`;
  ctx.fillText("逐组输入完整恢复码 · 请勿转发", rightColX, qrY + qrSize + 5);

  // 3) Section 02 — Tactile Recessed Linen Handwriting Wells (balanced vertical rhythm)
  const sec2Y = hasExecutor ? 372 : 396;
  ctx.fillStyle = COLOR.warmText;
  ctx.font = `600 10px ${FONT_BRAND}`;
  ctx.fillText("02", marginX, sec2Y);

  ctx.fillStyle = COLOR.ink;
  ctx.font = `600 11.5px ${FONT_SERIF_CN}`;
  ctx.fillText("日常密码", marginX + 18, sec2Y);

  ctx.textAlign = "right";
  ctx.fillStyle = COLOR.inkQuiet;
  ctx.font = `400 8.2px ${FONT_SANS}`;
  ctx.fillText(input.loginPassword || input.vaultPassword ? "本卡含明文密码，请勿转发或上传。" : "默认留空，密码请另行保管。", rightEdge, sec2Y);
  ctx.textAlign = "left";

  const colGap = 18;
  const colW = (contentW - colGap) / 2;
  const pwdCols = [
    { x: marginX, label: "登录密码", sub: "登录网站与报平安", value: input.loginPassword },
    { x: marginX + colW + colGap, label: "私密信匣主密码", sub: "本机解密，服务器不存", value: input.vaultPassword },
  ];

  const wellY = sec2Y + 15;
  const wellH = hasExecutor ? 54 : 60;
  for (const col of pwdCols) {
    drawRoundedRect(ctx, col.x, wellY, colW, wellH, 5, {
      fill: COLOR.plateBg,
      stroke: COLOR.plateBorder,
      lineWidth: 0.55,
    });

    ctx.fillStyle = COLOR.inkSecondary;
    ctx.font = `500 8.5px ${FONT_SANS}`;
    ctx.fillText(col.label, col.x + 13, wellY + 18);

    ctx.textAlign = "right";
    ctx.fillStyle = COLOR.inkQuiet;
    ctx.font = `400 7.5px ${FONT_SANS}`;
    ctx.fillText(col.sub, col.x + colW - 13, wellY + 18);
    ctx.textAlign = "left";

    if (col.value) {
      drawMonoAutoFit(ctx, col.value, col.x + 13, wellY + wellH - 14, colW - 26, 10.2);
    } else {
      ctx.fillStyle = "#B5AEA2";
      ctx.font = `400 7.6px ${FONT_SANS}`;
      ctx.fillText("手写留白", col.x + 13, wellY + wellH - 14);
    }
  }

  // 4) Section 03 — Flush-Left Split-Factor Custody Declaration (harmonious Swiss axis)
  const sec3Y = hasExecutor ? 478 : 520;
  ctx.fillStyle = COLOR.warmText;
  ctx.font = `600 10px ${FONT_BRAND}`;
  ctx.fillText("03", marginX, sec3Y);

  if (splitMode) {
    ctx.fillStyle = COLOR.ink;
    ctx.font = `600 11.5px ${FONT_SERIF_CN}`;
    ctx.fillText("双钥分存 · 第二把钥匙不在此卡", marginX + 18, sec3Y);

    ctx.fillStyle = COLOR.inkSecondary;
    ctx.font = `400 9px ${FONT_SANS}`;
    drawParagraph(
      ctx,
      "本卡不含紧急撤回码。若写有或印有密码，持卡人可能进入账号或信匣。\n请离线保管，将紧急撤回卡放在另一处。",
      marginX,
      sec3Y + 22,
      contentW,
      17,
    );
  } else {
    ctx.fillStyle = COLOR.ink;
    ctx.font = `600 11.5px ${FONT_SERIF_CN}`;
    ctx.fillText("紧急撤回码（交付前使用）", marginX + 18, sec3Y);
    drawRoundedRect(ctx, marginX, sec3Y + 14, contentW, 34, 5, {
      fill: COLOR.plateBg,
      stroke: COLOR.plateBorder,
      lineWidth: 0.55,
    });
    drawMonoAutoFit(ctx, input.killSwitchCode || "—", marginX + 13, sec3Y + 35, contentW - 26, 10.8);
  }

  // Optional Section 04 — Emergency Executor Secret
  if (input.executorSecret) {
    const sec4Y = 568;
    ctx.fillStyle = COLOR.warmText;
    ctx.font = `600 10px ${FONT_BRAND}`;
    ctx.fillText("04", marginX, sec4Y);

    const execTitle = `紧急执行人密钥 · ${input.executorId || "执行人"}${input.executorEmail ? `（${input.executorEmail}）` : ""}`;
    ctx.fillStyle = COLOR.ink;
    ctx.font = `600 9px ${FONT_SANS}`;
    const rows = exactRows(ctx, execTitle, contentW - 18, 4);
    if (!rows) throw new Error("执行人信息过长，无法完整排印。");
    rows.forEach((row, index) => ctx.fillText(row, marginX + 18, sec4Y + index * 12));
    const plateY = sec4Y + (rows.length - 1) * 12 + 13;

    drawRoundedRect(ctx, marginX, plateY, contentW, 34, 5, {
      fill: COLOR.plateBg,
      stroke: COLOR.plateBorder,
      lineWidth: 0.55,
    });
    drawMonoAutoFit(ctx, input.executorSecret, marginX + 13, plateY + 21, contentW - 26, 10.5);
  }

  // 5) Anchored Authenticity Colophon & Minimal Footer
  drawAuthenticityCard(ctx, marginX, 668, contentW, input.ownerPub, input.fingerprint);

  drawDocumentFooter(
    ctx,
    marginX,
    "保管须知：本卡一经用于重设密码，旧恢复码、旧撤回码及所有已登录设备将立即失效。",
  );

  return canvasToPdfBlob(canvas, `AfterGlow 账号恢复卡 - ${input.ownerName}`);
}

// --- Template 4: Ceremonial Letterpress Folio — Standalone Kill Switch Card PDF ---

export async function generateKillSwitchCardPDF(input: KillSwitchCardPdfInput): Promise<Blob> {
  await ensureBrandFontReady();
  const { canvas, ctx } = createA4Canvas();
  const marginX = 56;
  const contentW = A4_PT_W - marginX * 2;
  const rightEdge = marginX + contentW;
  const dateStr = formatChineseDate(input.issuedAt);

  drawDocumentHeader(ctx, marginX, "紧急撤回卡", dateStr);
  const offset = drawCardHeading(ctx, marginX, "紧急撤回卡", 28,
    input.ownerName || "持有人", input.ownerEmail, "交付前可免登录撤回");

  drawArchivalSeal(ctx, rightEdge, 99, "02 / 02", "紧急撤回", COLOR.greenSeal);

  const qrSize = 114;
  const qrX = marginX + 7;
  const qrY = 214 + offset;
  drawQR(ctx, input.killSwitchCode, qrX, qrY, qrSize);

  const rightColX = marginX + qrSize + 40;
  const rightColW = rightEdge - rightColX;

  ctx.fillStyle = COLOR.green;
  ctx.font = `600 10px ${FONT_BRAND}`;
  ctx.fillText("01", rightColX, qrY + 8);
  ctx.fillStyle = COLOR.ink;
  ctx.font = `600 11.5px ${FONT_SERIF_CN}`;
  ctx.fillText("第二把钥匙 · 紧急撤回码", rightColX + 18, qrY + 8);

  ctx.fillStyle = COLOR.inkSecondary;
  ctx.font = `400 8.8px ${FONT_SANS}`;
  ctx.fillText("免登录喊停误触流程，或配合恢复码重设账号；看不到信件。", rightColX, qrY + 25);

  drawPaperCode(ctx, input.killSwitchCode, rightColX, qrY + 37, rightColW, 58, 11.4);

  ctx.fillStyle = COLOR.inkQuiet;
  ctx.font = `400 8px ${FONT_SANS}`;
  ctx.fillText("可存在手机密码 App，与「账号恢复卡」分开保管", rightColX, qrY + qrSize + 5);

  ctx.fillStyle = COLOR.green;
  ctx.font = `600 10px ${FONT_BRAND}`;
  ctx.fillText("02", marginX, 404);
  ctx.fillStyle = COLOR.ink;
  ctx.font = `600 11.5px ${FONT_SERIF_CN}`;
  ctx.fillText("如何使用与保管", marginX + 18, 404);

  drawNumberedSteps(
    ctx,
    [
      {
        title: "与「账号恢复卡」分开两处存放",
        body: "两张卡分开放。任何一张遗失，都请尽快登录核对状态，检查是否泄露密码。",
      },
      {
        title: "交付前可免登录撤回",
        body: "打开下方网址，输入本码并确认。请核对回执，已在途或已发送的邮件可能无法收回。",
      },
      {
        title: "找回账号时，两把钥匙缺一不可",
        body: "重设登录密码并重新打开私密信匣时，必须同时提供「账号恢复码」与本卡上的「紧急撤回码」。",
      },
    ],
    marginX,
    438,
    contentW,
  );

  // 03) Quick Entry & Split-Custody Memo Wells (naturally anchored above footer, zero repetition)
  const sec3Y = 610;
  ctx.fillStyle = COLOR.green;
  ctx.font = `600 10px ${FONT_BRAND}`;
  ctx.fillText("03", marginX, sec3Y);
  ctx.fillStyle = COLOR.ink;
  ctx.font = `600 11.5px ${FONT_SERIF_CN}`;
  ctx.fillText("应急入口与分存备忘", marginX + 18, sec3Y);

  const wellGap = 18;
  const wellW = (contentW - wellGap) / 2;
  const wellY = sec3Y + 15;
  const wellH = 62;
  const rawOrigin = (input.consoleOrigin || "").trim().replace(/\/+$/, "");
  const isLocalOrigin = /^https?:\/\/(localhost|127\.0\.0\.1|\[::1\])(:\d+)?$/i.test(rawOrigin);
  const killSwitchURL = rawOrigin && !isLocalOrigin ? `${rawOrigin}/kill-switch` : "你的站点网址/kill-switch";
  const killSwitchHint = rawOrigin && !isLocalOrigin ? "任意浏览器打开" : "部署后访问此路径";

  // Left well: Direct Kill-Switch URL
  drawRoundedRect(ctx, marginX, wellY, wellW, wellH, 5, {
    fill: COLOR.plateBg,
    stroke: COLOR.plateBorder,
    lineWidth: 0.55,
  });
  ctx.fillStyle = COLOR.inkSecondary;
  ctx.font = `500 8.5px ${FONT_SANS}`;
  ctx.fillText("免登录撤回入口", marginX + 13, wellY + 19);
  ctx.textAlign = "right";
  ctx.fillStyle = COLOR.inkQuiet;
  ctx.font = `400 7.5px ${FONT_SANS}`;
  ctx.fillText(killSwitchHint, marginX + wellW - 13, wellY + 19);
  ctx.textAlign = "left";
  drawMonoAutoFit(ctx, killSwitchURL, marginX + 13, wellY + 45, wellW - 26, 8.8);

  // Right well: Handwritten location memo for Key 01
  const rightWellX = marginX + wellW + wellGap;
  drawRoundedRect(ctx, rightWellX, wellY, wellW, wellH, 5, {
    fill: COLOR.plateBg,
    stroke: COLOR.plateBorder,
    lineWidth: 0.55,
  });
  ctx.fillStyle = COLOR.inkSecondary;
  ctx.font = `500 8.5px ${FONT_SANS}`;
  ctx.fillText("「账号恢复卡」存放位置", rightWellX + 13, wellY + 19);
  ctx.textAlign = "right";
  ctx.fillStyle = COLOR.inkQuiet;
  ctx.font = `400 7.5px ${FONT_SANS}`;
  ctx.fillText("仅记线索，勿写恢复码", rightWellX + wellW - 13, wellY + 19);
  ctx.textAlign = "left";
  ctx.fillStyle = "#B5AEA2";
  ctx.font = `400 7.6px ${FONT_SANS}`;
  ctx.fillText("手写留白", rightWellX + 13, wellY + 45);

  drawDocumentFooter(
    ctx,
    marginX,
    "请勿将本「紧急撤回卡」与「账号恢复卡」存放在同一网盘或同一抽屉中。",
  );

  return canvasToPdfBlob(canvas, `AfterGlow 紧急撤回卡 - ${input.ownerName}`);
}
