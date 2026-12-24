import type { Page } from "@playwright/test";
import { expect, signInButton, type MockClient } from "./fixtures.ts";

// The opening of the app (index.html, src/styles.css, src/ui/opening.ts), in cases that hold at more than one size:
// opening.spec.ts runs them in both phone browsers, opening.laptop.spec.ts at 1440x900. auth-cases.ts has the moon in the
// middle and its line, loading-cases.ts when the line comes.

const opening = (page: Page) => page.locator('[data-slot="opening"]');

/** The page's three fonts (public/fonts). */
const FONTS = "**/fonts/*.woff2";

/** What a start did, frame by frame: how much of the moon showed, where it was, and how much of the screen around it. */
interface Start {
  /** The moon of the opening at the first frame, and the brightest it became. */
  first: number;
  brightest: number;
  /** The moon that goes to its place in the screen: the middle of it at each frame, its width, and how much of its way is behind it. */
  way: Array<{ x: number; y: number; width: number; words: number; gone: number }>;
}

/** Writes down each frame of the next start, from the first one on. */
async function watchStart(page: Page): Promise<() => Promise<Start>> {
  await page.addInitScript(() => {
    const start = { first: -1, brightest: 0, way: [] as Array<{ x: number; y: number; width: number; words: number; gone: number }> };
    Object.defineProperty(window, "__start", { value: start });
    const look = () => {
      const moon = document.querySelector("#opening .lf-moon");
      if (moon) {
        const shown = Number(getComputedStyle(moon).opacity);
        if (start.first < 0) start.first = shown;
        start.brightest = Math.max(start.brightest, shown);
      }
      if (document.documentElement.dataset.landing !== undefined) {
        const place = [...document.querySelectorAll('#app [data-slot="moon"]')].find((el) => el.getClientRects().length > 0);
        const line = document.querySelector("#app .lf-line");
        if (place) {
          const r = place.getBoundingClientRect();
          const gone = place.getAnimations()[0]?.effect?.getComputedTiming().progress ?? 1;
          start.way.push({ x: r.x + r.width / 2, y: r.y + r.height / 2, width: r.width, words: line ? Number(getComputedStyle(line).opacity) : -1, gone });
        }
      }
      requestAnimationFrame(look);
    };
    requestAnimationFrame(look);
  });
  return () => page.evaluate(() => (window as unknown as { __start: Start }).__start);
}

/** Nothing kept from last time, so that the page has to wait for the hub: `ms`. */
async function slowStart(page: Page, mock: MockClient, at: string, ms: number): Promise<void> {
  await mock.home("busy");
  await mock.signIn(page.context());
  await mock.delay(ms, { path: "/v1/auth/me" });
  await page.goto(at);
}

/** The moon goes from the middle of the window to its place beside Home's line, in one movement; the rest fades in around it. */
export async function theMoonGoesToItsPlace(page: Page, mock: MockClient): Promise<void> {
  const start = await watchStart(page);
  await slowStart(page, mock, "/", 1500);
  await expect(opening(page).locator(".lf-moon")).toBeVisible();
  const middle = (await opening(page).locator(".lf-moon").boundingBox())!;
  const home = page.locator('[data-slot="home-screen"]');
  await expect(home).toBeVisible();
  await expect(opening(page)).toHaveCount(0);
  await expect(page.locator("html[data-landing]")).toHaveCount(0);
  const { first, brightest, way } = await start();
  // The first picture is the ground alone; the moon came while the hub was asked.
  expect(first).toBe(0);
  expect(brightest).toBe(1);
  const place = (await home.locator('[data-slot="moon"]').boundingBox())!;
  const [from, to] = [middle, place].map((r) => ({ x: r.x + r.width / 2, y: r.y + r.height / 2 })) as [{ x: number; y: number }, { x: number; y: number }];
  const far = Math.hypot(to.x - from.x, to.y - from.y);
  const left = way.map((p) => Math.hypot(to.x - p.x, to.y - p.y));
  expect(way.length).toBeGreaterThan(8);
  // It starts where the opening's stood and always comes nearer, in one straight way that ends at its place and in its
  // size: each frame is as far along as the movement is. (A busy computer may not draw the first or the last one.)
  expect(way[0]!.gone).toBeLessThan(0.4);
  for (let i = 1; i < left.length; i++) expect(left[i]!, `frame ${i}`).toBeLessThanOrEqual(left[i - 1]! + 0.5);
  for (const [i, p] of way.entries()) {
    expect(Math.abs(left[i]! - far * (1 - p.gone)), `frame ${i}, ${p.gone.toFixed(2)} of the way`).toBeLessThan(3);
    expect(Math.abs(p.width - (middle.width + (place.width - middle.width) * p.gone)), `frame ${i}, its width`).toBeLessThan(2);
  }
  expect(way.at(-1)!.gone).toBeGreaterThan(0.8);
  // The words around it came up once, and did not go again.
  const words = way.map((p) => p.words);
  expect(words[0]!).toBeLessThan(0.5);
  for (let i = 1; i < words.length; i++) expect(words[i]!, `words, frame ${i}`).toBeGreaterThanOrEqual(words[i - 1]! - 0.01);
  expect(words.at(-1)).toBe(1);
}

/** Over a screen without a moon the opening fades, and the screen can be used from its first moment on. */
export async function theOpeningFades(page: Page, mock: MockClient): Promise<void> {
  const start = await watchStart(page);
  await slowStart(page, mock, "/#/machines", 1200);
  await expect(opening(page).locator(".lf-moon")).toBeVisible();
  await expect(page.locator('[data-slot="machines-screen"]')).toBeVisible();
  // It lies over the page for a moment, and takes no tap.
  expect(await opening(page).evaluateAll((els) => els.map((el) => getComputedStyle(el).pointerEvents))).not.toContain("auto");
  await expect(opening(page)).toHaveCount(0);
  expect((await start()).way).toEqual([]);
}

/** With less motion there is one still picture, and the screen takes its place at once. */
export async function theOpeningStandsStill(page: Page, mock: MockClient): Promise<void> {
  await page.emulateMedia({ reducedMotion: "reduce" });
  const start = await watchStart(page);
  await slowStart(page, mock, "/", 1200);
  const moon = opening(page).locator(".lf-moon");
  await expect(moon).toBeVisible();
  expect(await moon.evaluate((el) => [Number(getComputedStyle(el).opacity), getComputedStyle(el.querySelector(".lf-shade")!, "::before").animationName])).toEqual([1, "none"]);
  expect(await page.evaluate(() => document.getAnimations().filter((a) => a.playState === "running" && a.effect?.getComputedTiming().duration !== 0.01).length)).toBe(0);
  await expect(page.locator('[data-slot="home-screen"]')).toBeVisible();
  await expect(opening(page)).toHaveCount(0);
  expect((await start()).way).toEqual([]);
}

/**
 * The page's fonts come late, or never: what the device has stands in for them, as wide and as high. Nothing moves when
 * they arrive. Each address opens in a tab of its own: a page that is loaded again takes its fonts from what the browser
 * keeps, and nothing holds them back.
 */
export async function lateFontsMoveNothing(first: Page, mock: MockClient, at: string): Promise<void> {
  let come!: () => void;
  const held = new Promise<void>((resolve) => (come = resolve));
  await mock.home("busy");
  await mock.signIn(first.context());
  const page = await first.context().newPage();
  await page.setViewportSize(first.viewportSize()!);
  await page.route(FONTS, async (route) => {
    await held;
    await route.continue();
  });
  // index.html preloads its fonts, and the page's "load" waits for them. The page itself does not: it is there before.
  await page.goto(at, { waitUntil: "commit" });
  await expect(page.getByRole("navigation", { name: "Main" }).or(page.locator('[data-slot="screen-header"]')).first()).toBeVisible();
  await expect(signInButton(page)).toHaveCount(0);
  await expect(page.locator('[data-slot="skeleton-region"]')).toHaveCount(0);
  await page.waitForTimeout(600);
  /** Every text of the screen: where the block that holds it stands and how high it is, and how wide the words are. */
  const lines = () =>
    page.locator('[data-slot="app-main"]').evaluate((root) => {
      const out: Array<{ text: string; y: number; height: number; width: number; serif: boolean }> = [];
      const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
      for (let t = walker.nextNode(); t; t = walker.nextNode()) {
        const text = t.textContent!.trim();
        const el = t.parentElement!;
        if (!text || !el.checkVisibility()) continue;
        // The block is the line it takes, whatever the shapes of its letters.
        const block = el.getBoundingClientRect();
        const words = document.createRange();
        words.selectNodeContents(t);
        const width = [...words.getClientRects()].reduce((sum, r) => sum + r.width, 0);
        if (block.width > 1) out.push({ text: text.slice(0, 40), y: block.y, height: block.height, width, serif: el.closest(".lf-line") !== null });
      }
      return out;
    });
  const loaded = () => page.evaluate(() => [...document.fonts].filter((f) => f.status === "loaded" && f.family.includes("Instrument")).length);
  expect(await loaded()).toBe(0);
  const before = await lines();
  come();
  await expect.poll(loaded).toBeGreaterThan(0);
  await page.evaluate(() => document.fonts.ready);
  await page.waitForTimeout(200);
  const after = await lines();
  expect(before.length).toBeGreaterThan(10);
  expect(after.map((l) => l.text)).toEqual(before.map((l) => l.text));
  const moved = after.flatMap((l, i) => (Math.abs(l.y - before[i]!.y) > 1 || Math.abs(l.height - before[i]!.height) > 1 ? [`${l.text}: ${before[i]!.y.toFixed(1)}+${before[i]!.height.toFixed(1)} to ${l.y.toFixed(1)}+${l.height.toFixed(1)}`] : []));
  expect(moved).toEqual([]);
  // As wide on the whole, and the one big line by itself. A short word has a few letters, and may differ by more than a
  // sentence does.
  const sum = (list: typeof before) => list.reduce((n, l) => n + l.width, 0);
  expect(Math.abs(sum(after) / sum(before) - 1), "all words together").toBeLessThan(0.02);
  const wider = after.flatMap((l, i) => (Math.abs(l.width - before[i]!.width) > Math.max(l.serif ? 0 : 6, before[i]!.width * (l.serif ? 0.03 : 0.08)) ? [`${l.text}: ${before[i]!.width.toFixed(1)} to ${l.width.toFixed(1)}`] : []));
  expect(wider).toEqual([]);
  await page.close();
}
