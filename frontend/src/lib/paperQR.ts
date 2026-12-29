import QRCode from "qrcode";

const options = {
  errorCorrectionLevel: "M",
  margin: 4,
  color: { dark: "#000000", light: "#ffffff" },
} as const;

// Use a whole number of pixels per module on the card and in the print preview.
export function paperQRDataURL(content: string) {
  return QRCode.toDataURL(content, { ...options, scale: 12 });
}

// Coordinates are canvas pixels, not PDF points. Preserve the encoder's complete
// matrix, including all finder patterns and four clear modules on every side.
export function drawPaperQR(
  ctx: CanvasRenderingContext2D,
  content: string,
  centerX: number,
  centerY: number,
  maxSide: number,
) {
  const { modules } = QRCode.create(content, { errorCorrectionLevel: options.errorCorrectionLevel });
  const count = modules.size + 2 * options.margin;
  const cell = Math.floor(maxSide / count);
  if (cell < 1) throw new Error("纸卡空间不足，无法生成二维码");
  const size = cell * count;
  const left = Math.round(centerX - size / 2);
  const top = Math.round(centerY - size / 2);

  ctx.save();
  ctx.resetTransform();
  ctx.fillStyle = options.color.light;
  ctx.fillRect(left, top, size, size);
  ctx.fillStyle = options.color.dark;
  for (let row = 0; row < modules.size; row++) {
    for (let col = 0; col < modules.size; col++) {
      if (modules.get(row, col)) {
        ctx.fillRect(left + (col + options.margin) * cell, top + (row + options.margin) * cell, cell, cell);
      }
    }
  }
  ctx.restore();
}
