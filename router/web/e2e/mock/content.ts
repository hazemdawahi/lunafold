import { deflateSync } from "node:zlib";
import { utils, write } from "xlsx";
import { crc32 } from "./util.ts";

// Small real files for the seeded spaces: a PNG, a PDF and an XLSX.

function pngChunk(type: string, data: Buffer): Buffer {
  const len = Buffer.alloc(4);
  len.writeUInt32BE(data.length);
  const body = Buffer.concat([Buffer.from(type, "ascii"), data]);
  const crc = Buffer.alloc(4);
  crc.writeUInt32BE(crc32(body));
  return Buffer.concat([len, body, crc]);
}

/** An RGB PNG with a diagonal gradient. */
export function makePng(w: number, h: number, tint: [number, number, number]): Buffer {
  const raw = Buffer.alloc((w * 3 + 1) * h);
  for (let y = 0; y < h; y++) {
    const row = y * (w * 3 + 1);
    raw[row] = 0;
    for (let x = 0; x < w; x++) {
      const t = (x + y) / (w + h);
      raw[row + 1 + x * 3] = Math.round(tint[0] * (1 - t) + 255 * t);
      raw[row + 2 + x * 3] = Math.round(tint[1] * (1 - t) + 200 * t);
      raw[row + 3 + x * 3] = Math.round(tint[2] * (1 - t) + 80 * t);
    }
  }
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(w, 0);
  ihdr.writeUInt32BE(h, 4);
  ihdr[8] = 8;
  ihdr[9] = 2;
  return Buffer.concat([Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]), pngChunk("IHDR", ihdr), pngChunk("IDAT", deflateSync(raw)), pngChunk("IEND", Buffer.alloc(0))]);
}

/** A one-page PDF with a line of text. */
export function makePdf(text: string): Buffer {
  const stream = `BT /F1 20 Tf 36 120 Td (${text.replace(/[()\\]/g, "")}) Tj ET`;
  const objects = [
    "<< /Type /Catalog /Pages 2 0 R >>",
    "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
    "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 360 240] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
    `<< /Length ${stream.length} >>\nstream\n${stream}\nendstream`,
    "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
  ];
  let out = "%PDF-1.4\n";
  const offsets: number[] = [];
  objects.forEach((o, i) => {
    offsets.push(out.length);
    out += `${i + 1} 0 obj\n${o}\nendobj\n`;
  });
  const xref = out.length;
  out += `xref\n0 ${objects.length + 1}\n0000000000 65535 f \n`;
  for (const off of offsets) out += `${String(off).padStart(10, "0")} 00000 n \n`;
  out += `trailer\n<< /Size ${objects.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`;
  return Buffer.from(out, "latin1");
}

/** A workbook with two sheets; one cell holds markup that must render as text. */
export function makeXlsx(): Buffer {
  const wb = utils.book_new();
  utils.book_append_sheet(
    wb,
    utils.aoa_to_sheet([
      ["Item", "Q1", "Q2", "Total"],
      ["Machine", 25.39, 25.39, { t: "n", v: 50.78, f: "B2+C2" }],
      ["API", 12.5, 18, { t: "n", v: 30.5, f: "B3+C3" }],
      ["<b>Storage</b>", 0, 1.2, { t: "n", v: 1.2, f: "B4+C4" }],
    ]),
    "Budget",
  );
  utils.book_append_sheet(wb, utils.aoa_to_sheet([["Note"], ["Prices from the machine sizes table"]]), "Notes");
  return Buffer.from(write(wb, { type: "buffer", bookType: "xlsx" }) as Buffer);
}
