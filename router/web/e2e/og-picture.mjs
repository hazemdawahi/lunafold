// Takes site/og.png, the picture that a messenger shows beside a link to the website: the headline and the machines of
// site/index.html itself, larger and with fewer rows. In router/web:
//   node e2e/og-picture.mjs [the file to write]
// Take it again when the headline or the machines change, and look at it at the size of a message.
import { readFileSync } from "node:fs";
import { extname, join, resolve } from "node:path";
import { chromium } from "@playwright/test";

const site = resolve(import.meta.dirname, "../../../site");
const to = resolve(process.argv[2] ?? join(site, "og.png"));
const TYPES = { ".html": "text/html", ".css": "text/css", ".svg": "image/svg+xml", ".woff2": "font/woff2" };
const LOOK = `
  body { width: 1200px; height: 630px; overflow: hidden; }
  .skip, .nav nav, .star, .hero > div, .line, main > :not(.hero, .same), footer { display: none; }
  .wrap { width: 1096px; }
  .nav { position: absolute; right: 52px; top: 130px; border: 0; }
  .nav .wrap { width: auto; }
  .brand { font-size: 38px; gap: 16px; }
  .brand svg { width: 62px; height: 53px; }
  .hero { display: block; padding: 36px 0 26px; }
  h1 { font-size: 80px; }
  h1 em { display: inline; }
  h1 em::after { content: "\\A"; white-space: pre; }
  .fleet { grid-template-columns: repeat(3, 1fr); zoom: 1.24; }
  .machine:nth-child(3), .screen li:nth-child(n + 5) { display: none; }
  .name small { display: none; }`;

// Without the flag, Linux moves each letter to a whole pixel, and the words stand too close.
const browser = await chromium.launch({ args: ["--font-render-hinting=none"] });
const page = await browser.newPage({ viewport: { width: 1200, height: 630 }, reducedMotion: "reduce" });
await page.route("**", (route) => {
  const path = new URL(route.request().url()).pathname;
  const file = path === "/" ? "/index.html" : path;
  return route.fulfill({ body: readFileSync(join(site, file)), contentType: TYPES[extname(file)] });
});
await page.goto("http://site.invalid/");
await page.addStyleTag({ content: LOOK });
await page.evaluate(() => document.fonts.ready);
await page.screenshot({ path: to });
await browser.close();
