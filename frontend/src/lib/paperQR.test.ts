import QRCode from "qrcode";
import { describe, expect, it } from "vitest";
import { drawPaperQR, paperQRDataURL } from "./paperQR";

describe("printed and on-screen card codes", () => {
  it.each(["A".repeat(74), "Aa07-".repeat(9), "见证测试 ".repeat(5)])("prints the exact matrix with a white quiet zone", (content) => {
    const cells: [string, number, number, number, number][] = [];
    const context = {
      fillStyle: "",
      save() {},
      resetTransform() {},
      fillRect(x: number, y: number, w: number, h: number) {
        cells.push([this.fillStyle, x, y, w, h]);
      },
      restore() {},
    };
    const center = [420.5, 927.5];
    const side = 427;
    drawPaperQR(context as unknown as CanvasRenderingContext2D, content, center[0], center[1], side);
    const { modules } = QRCode.create(content, { errorCorrectionLevel: "M" });
    const unit = Math.floor(side / (modules.size + 8));
    const size = (modules.size + 8) * unit;
    const x = Math.round(center[0] - size / 2);
    const y = Math.round(center[1] - size / 2);
    expect(cells[0]).toEqual(["#ffffff", x, y, size, size]);
    const dark = [];
    for (let row = 0; row < modules.size; row++) {
      for (let col = 0; col < modules.size; col++) {
        if (modules.get(row, col)) dark.push(["#000000", x + (col + 4) * unit, y + (row + 4) * unit, unit, unit]);
      }
    }
    expect(cells.slice(1)).toEqual(dark);
  });

  it("uses the same four-module border and full pixel modules for previews", async () => {
    const content = "A".repeat(74);
    const url = await paperQRDataURL(content);
    const png = Buffer.from(url.split(",")[1], "base64");
    const side = (QRCode.create(content, { errorCorrectionLevel: "M" }).modules.size + 8) * 12;
    expect(png.readUInt32BE(16)).toBe(side);
    expect(png.readUInt32BE(20)).toBe(side);
  });
});
