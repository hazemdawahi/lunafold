// Renders the PNG app icons from public/icons/icon.svg with a headless browser (run by hand when the icon changes:
// `node scripts/make-icons.mjs`). Maskable icons keep the artwork inside the 80% safe zone on a full-bleed background.
import { chromium } from "@playwright/test";
import { readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
const icons = join(root, "public", "icons");
const svg = readFileSync(join(icons, "icon.svg"), "utf8");
const art = svg.replace(/<rect width="512" height="512" rx="112" fill="#1d1533"\/>/, "");

const targets = [
  { file: "icon-192.png", size: 192, html: svg },
  { file: "icon-512.png", size: 512, html: svg },
  { file: "apple-touch-icon.png", size: 180, html: svg.replace('rx="112"', 'rx="0"') },
  {
    file: "icon-maskable-512.png",
    size: 512,
    html: `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 512 512"><rect width="512" height="512" fill="#1d1533"/><g transform="translate(51.2 51.2) scale(0.8)">${art.replace(/^<svg[^>]*>|<\/svg>\s*$/g, "")}</g></svg>`,
  },
];

const browser = await chromium.launch();
const page = await browser.newPage({ deviceScaleFactor: 1 });
for (const t of targets) {
  await page.setViewportSize({ width: t.size, height: t.size });
  await page.setContent(`<html><body style="margin:0;background:transparent">${t.html.replace("<svg ", `<svg width="${t.size}" height="${t.size}" `)}</body></html>`);
  writeFileSync(join(icons, t.file), await page.screenshot({ omitBackground: true, clip: { x: 0, y: 0, width: t.size, height: t.size } }));
  console.log(`wrote ${t.file}`);
}
await browser.close();
