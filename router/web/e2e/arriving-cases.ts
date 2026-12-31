import type { Locator, Page } from "@playwright/test";
import { editor, file, folder } from "./files-cases.ts";
import { expect, leaveApp, openSignedIn, type MockClient } from "./fixtures.ts";
import { NS } from "./mock/ids.ts";

// What stands in for Projects and Files while they are on their way (src/ui/projects/skeletons.tsx): each bar is where
// its word comes, what takes its place fades in, and where two waits follow each other the shape goes on without a
// blink. The layout shift tells none of this: what is replaced has not moved. files.look.spec.ts runs the cases on a
// phone, files.laptop.spec.ts at 1440 and 820.

/** One bar, counted from the top, and what comes in its place. */
interface Part {
  bar: number;
  is: (screen: Locator) => Locator;
  /** Words at the right edge of their column: that edge counts. */
  right?: boolean;
  /** Where the list has columns, or where it has none. */
  only?: "columns" | "lines";
}

interface OnItsWay {
  at: string;
  screen: string;
  parts: readonly Part[];
  /** Where its bars are counted: in the shape of a list, or in all of the page under its top bar. */
  bars?: string;
}

const IN_THE_LIST = 'main [data-slot="skeleton-region"] [data-slot="skeleton"]';
const ON_THE_PAGE = 'main [data-slot="page-scroll"] [data-slot="skeleton"]';

const session = (n: number, from: number): Part[] => [
  { bar: from, is: (s) => s.locator('[data-slot="session-row"]').nth(n).locator("[data-row-link]") },
  { bar: from + 1, is: (s) => s.locator('[data-slot="session-row"]').nth(n).locator('[data-slot="row-now"]') },
  { bar: from + 2, is: (s) => s.locator('[data-slot="session-row"]').nth(n).locator('[data-slot="row-where"], [data-pick="machine-pick"]'), right: true },
];
const cell = (n: number) => (s: Locator) => s.locator(`[data-slot="file-row"] > span:nth-of-type(${n})`).first();
const VERSIONS_LINE: Part = { bar: 0, is: (s) => s.locator('[data-slot="versions-line"] > span') };
/** A file of 24 lines: its numbers have two digits, as those of most files. */
const CODE = "shop/src/prices.ts";
const PRICES = Array.from({ length: 24 }, (_, i) => `export const price${i} = ${i * 3};\n`).join("");

/** With the scene "busy" and the hub's own projects: the rows that are sure to come, whatever their number. `shop` is a project's page. */
const screens = (shop: string): readonly OnItsWay[] => [
  { at: "/#/projects", screen: "projects-screen", parts: [{ bar: 0, is: (s) => s.locator('[data-slot="project-row"] [data-row-link]').first() }, ...session(0, 1)] },
  { at: `/${shop}`, screen: "project-screen", parts: [...session(1, 3), ...session(3, 9)] },
  {
    at: folder("docs"),
    screen: "files-screen",
    parts: [
      { bar: 0, is: (s) => s.locator('[data-slot="file-row"] > svg').first() },
      { bar: 1, is: (s) => s.locator('[data-slot="file-name"]').first() },
      { bar: 2, is: (s) => s.locator('[data-slot="file-row"] > span:nth-of-type(1) > span:nth-of-type(2)').first(), only: "lines" },
      { bar: 3, is: cell(2), right: true, only: "columns" },
      { bar: 4, is: cell(3), only: "columns" },
      { bar: 5, is: cell(4), only: "columns" },
    ],
  },
  { at: file("shop/README.md", true), screen: "file-screen", bars: ON_THE_PAGE, parts: [VERSIONS_LINE,{ bar: 1, is: (s) => s.locator('[data-slot="doc-body"] :is(h1, h2, h3, h4)') }, { bar: 2, is: (s) => s.locator('[data-slot="doc-body"] p') }] },
  { at: file("docs/hello.txt", true), screen: "file-screen", bars: ON_THE_PAGE, parts: [VERSIONS_LINE,{ bar: 1, is: (s) => s.locator('[data-slot="text-view"]') }] },
  { at: file(CODE, true), screen: "file-screen", bars: ON_THE_PAGE, parts: [VERSIONS_LINE,{ bar: 1, is: (s) => s.locator('[data-slot="line-numbers"]'), right: true }, { bar: 2, is: (s) => s.locator('[data-slot="text-view"]') }] },
  { at: editor(CODE), screen: "editor-screen", parts: [{ bar: 0, is: (s) => s.locator(".cm-lineNumbers .cm-gutterElement").getByText("1", { exact: true }), right: true }, { bar: 1, is: (s) => s.locator(".cm-line").first() }] },
];

/** The left edge, the right one and the middle of a bar, of a mark, or of the first line of words in an element. */
const placeOf = (of: Locator) =>
  of.evaluate((el) => {
    let r: DOMRect | undefined;
    const words = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
    for (let node = words.nextNode(); node && !r; node = words.nextNode()) {
      if (!node.nodeValue?.trim()) continue;
      const range = document.createRange();
      range.selectNodeContents(node);
      r = range.getClientRects()[0];
    }
    r ??= el.getBoundingClientRect();
    return { left: r.left, right: r.right, middle: r.top + r.height / 2 };
  });

/** Holds back what the page waits for, until it is let go. */
async function held(page: Page, waitsFor: "the hub" | "its code"): Promise<() => Promise<void>> {
  let letGo!: () => void;
  const gate = new Promise<void>((resolve) => (letGo = resolve));
  const what = waitsFor === "the hub" ? /\/v1\/(?!auth\/me)/ : /\/assets\/(?:projects|files|editor|doc)-/;
  await page.route(what, async (route) => {
    await gate;
    await route.continue().catch(() => undefined);
  });
  await page.routeWebSocket(/\/v1\/ws\/view/, async (ws) => {
    if (waitsFor === "the hub") await gate;
    ws.connectToServer();
  });
  return async () => {
    letGo();
    await page.unroute(what);
  };
}

/**
 * Every bar of a waiting screen stands where its word comes: at the same edge, on the same line. Safari keeps the code of
 * a screen in its memory, where no test can hold it back: there the page waits for the hub only.
 */
export async function shapesStandWhereTheWordsCome(page: Page, mock: MockClient, waitsFor: "the hub" | "its code"): Promise<void> {
  await mock.home("busy");
  await mock.projects();
  await mock.remoteWrite(NS, CODE, PRICES);
  await openSignedIn(page, mock, "/#/projects");
  const shop = (await page.locator('[data-slot="project-row"]').getByRole("link", { name: "shop" }).getAttribute("href"))!;
  const off: string[] = [];
  for (const { at, screen, parts, bars: which = IN_THE_LIST } of screens(shop)) {
    await leaveApp(page);
    // Nothing is known from last time.
    await page.evaluate(() => localStorage.clear());
    const release = await held(page, waitsFor);
    await page.goto(at);
    const shown = page.locator(`[data-slot="${screen}"]`);
    // The one that waits for the code comes before the screen's own. The editor's stays until the hub has said that a page may
    // change files (contracts/launch.md §2).
    await expect(waitsFor === "the hub" && screen !== "editor-screen" ? shown : page.locator('main [data-slot="screen-waiting"]')).toBeVisible();
    const bars = page.locator(which);
    await expect(bars.first()).toBeVisible();
    const own = parts.filter((p) => !p.only || (p.only === "columns") === (page.viewportSize()!.width >= 768));
    const stood = [];
    for (const p of own) stood.push(await placeOf(bars.nth(p.bar)));
    // It has been in view: what comes fades in.
    await expect.poll(() => page.locator('main [data-slot="skeleton-region"] > [aria-hidden]').first().evaluate((el) => getComputedStyle(el).opacity)).toBe("1");
    await release();
    await expect(own.at(-1)!.is(shown)).toBeVisible();
    await expect(page.locator('main [data-slot="skeleton-region"]')).toHaveCount(0);
    if (waitsFor === "the hub") {
      const came = screen === "editor-screen" ? shown.locator('[data-slot="editor"]') : shown.locator('[data-slot="loaded"]').first();
      await expect(came, `${at} fades in`).toHaveCSS("animation-name", "lf-appear");
    }
    for (const [i, p] of own.entries()) {
      const [was, is] = [stood[i]!, await placeOf(p.is(shown))];
      const side = p.right ? is.right - was.right : is.left - was.left;
      if (Math.abs(side) > 1.5 || Math.abs(is.middle - was.middle) > 2.5) off.push(`${at}, waiting for ${waitsFor}, bar ${p.bar}: ${side.toFixed(1)} px to the side, ${(is.middle - was.middle).toFixed(1)} px down`);
    }
  }
  expect(off).toEqual([]);
}

/**
 * An open file waits twice: for what the hub knows about it, then for what is in it. The shape of its contents is in view
 * all that time and never blinks between the two, and the contents fade in at the end.
 */
export async function oneShapeForTwoWaits(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  await leaveApp(page);
  await page.evaluate(() => localStorage.clear());
  let letGo!: () => void;
  const gate = new Promise<void>((resolve) => (letGo = resolve));
  await page.route(/\/v1\/ns\/[^/]+\/file\?/, async (route) => {
    await gate;
    await route.continue().catch(() => undefined);
  });
  let tell!: () => void;
  const watched = new Promise<void>((resolve) => (tell = resolve));
  await page.route(/\/v1\/ns\/[^/]+\/entry\b/, async (route) => {
    await watched;
    await route.continue().catch(() => undefined);
  });
  await page.addInitScript(() => {
    const seen = { from: 0, first: 0, least: 1 };
    Object.defineProperty(window, "__shape", { value: seen });
    const opacityOf = (el: Element | null): number => (el ? Number(getComputedStyle(el).opacity) * opacityOf(el.parentElement) : 1);
    const look = () => {
      const bars = [...document.querySelectorAll('main [data-slot="skeleton-region"] [data-slot="skeleton"]')];
      const best = bars.reduce((n, el) => Math.max(n, opacityOf(el)), 0);
      // From when a shape stands: while one still fades in, Safari on a slow machine says 0.57, then 0.42, then 0.6 of it.
      if (bars.length > 0 && (seen.from > 0 || bars[0]!.closest(".appear-late")?.getAnimations().length === 0)) {
        seen.from++;
        if (!document.querySelector('[data-slot="versions-line"]')) seen.first++;
        seen.least = Math.min(seen.least, best);
      }
      requestAnimationFrame(look);
    };
    requestAnimationFrame(look);
  });
  await page.goto(file("shop/src/search.ts", true));
  // The first wait ends once its shape was watched, however long that takes: so it is also watched while the second one begins.
  const shape = () => page.evaluate(() => (window as unknown as { __shape: { from: number; first: number; least: number } }).__shape);
  await expect.poll(async () => (await shape()).first).toBeGreaterThan(0);
  tell();
  // The first wait is over: the line about its versions is there, and its contents are not.
  await expect(page.locator('[data-slot="versions-line"]')).toBeVisible();
  await expect(page.locator('[data-slot="file-preview"] [data-slot="skeleton-region"]')).toBeVisible();
  await page.waitForTimeout(500);
  const seen = await shape();
  expect(seen.from).toBeGreaterThan(10);
  // The bars breathe between 0.55 and 1.
  expect(seen.least).toBeGreaterThanOrEqual(0.5);
  letGo();
  await expect(page.locator('[data-slot="text-view"]')).toContainText("export function search");
  await expect(page.locator('[data-slot="file-preview"] [data-slot="loaded"]')).toHaveCSS("animation-name", "lf-appear");
}
