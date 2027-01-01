// Takes site/og.png, the picture that a messenger shows beside a link to the website: the headline and the machines of
// site/index.html itself, with the headline in one line. In router/web:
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
  .skip, .nav nav, .hero > div, .line, main > :not(.top), footer { display: none; }
  .wrap { width: 1096px; }
  .nav { position: static; border: 0; }
  .nav .wrap { height: auto; padding-top: 38px; }
  .brand { font-size: 32px; gap: 14px; }
  .brand svg { width: 52px; height: 45px; }
  .hero { display: block; padding: 18px 0 38px; }
  h1 { font-size: 85px; white-space: nowrap; }
  h1 em { display: inline; }
  .name { font-size: 26px; padding-top: 12px; }`;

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
