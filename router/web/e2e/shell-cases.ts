import { join } from "node:path";
import type { Locator, Page } from "@playwright/test";
import { expect, leaveApp, openSignedIn, type MockClient } from "./fixtures.ts";
import { readsOnTheGround } from "./home-cases.ts";
import { drawnAt, noSidewaysScroll } from "./look.ts";
import { NS, S_DEMO } from "./mock/ids.ts";

// The app shell around a session, in cases that hold at phone size and at laptop size: shell.layout.spec.ts runs them
// from 390x844, shell.laptop.spec.ts from 1440x900.

export const chat = (id: string) => `/#/s/${id}`;
export const messages = (page: Page) => page.locator('[data-slot="chat"]');
export const permission = (page: Page) => page.getByRole("region", { name: "Permission request" });
export const workingLine = (page: Page) => page.locator('[data-slot="working-line"]');
/** The reply has ended: a screen reader hears that, and the line has nothing for the eye. */
export async function replyHasEnded(page: Page): Promise<void> {
  await expect(workingLine(page)).toHaveText("The reply has ended.");
  await expect(workingLine(page).locator(":scope > :not(.sr-only)")).toHaveCount(0);
}

/**
 * Where the screenshots for the owner's approval go; unset, their tests are skipped. They are not part of the repo:
 * `LF_SHOTS_DIR=<dir> npx playwright test shell` writes them.
 */
export const SHOTS_DIR = process.env.LF_SHOTS_DIR ?? "";

export async function shot(page: Page, name: string): Promise<void> {
  // Let transitions and fonts settle.
  await page.waitForTimeout(300);
  await page.screenshot({ path: join(SHOTS_DIR, `${name}.png`), animations: "disabled" });
}

// The one layout (src/ui/shell/AppShell.tsx): the screen is the same element at every width, with the sidebar, the
// tabs and an open document coming and going around it.

export interface Size {
  width: number;
  height: number;
}
/** A phone, the same phone on its side (wider than a tablet's 768 px), a tablet and a laptop. */
export const PHONE: Size = { width: 390, height: 844 };
export const PHONE_TURNED: Size = { width: 844, height: 390 };
export const TABLET: Size = { width: 820, height: 1180 };
export const LAPTOP: Size = { width: 1440, height: 900 };

const layoutOf = (width: number) => (width < 768 ? "phone" : width < 1024 ? "tablet" : "laptop");
export const shell = (page: Page) => page.locator('[data-slot="app-shell"]');
export const scroller = (page: Page) => page.locator('[data-slot="chat-scroll"]');
export const toNewest = (page: Page) => scroller(page).evaluate((el) => Math.round(el.scrollHeight - el.scrollTop - el.clientHeight));

/** From a small phone to a wide window. */
const WIDTHS: Size[] = [
  { width: 360, height: 780 },
  { width: 390, height: 844 },
  { width: 768, height: 1024 },
  { width: 1024, height: 768 },
  { width: 1440, height: 900 },
  { width: 1920, height: 1080 },
];

/**
 * The frame at every width, around each place and Settings: the parts of it that show and how wide they are, and one
 * column in the middle of what they leave, with its margins and the title over it. Nothing is wider than the window, what
 * is pressed on a phone is as large as a thumb, and every word reads against what is painted behind it, in both themes.
 */
export async function theFrameAtEveryWidth(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, "/#/machines");
  const box = async (selector: string) => (await page.locator(selector).first().boundingBox())!;
  /** What a column holds, without its margins. */
  const column = (selector: string) =>
    page.locator(selector).first().evaluate((el) => {
      const [r, s] = [el.getBoundingClientRect(), getComputedStyle(el)];
      const left = r.left + parseFloat(s.paddingLeft);
      return { left, width: r.right - parseFloat(s.paddingRight) - left };
    });
  for (const [hash, slot, title] of [
    ["#/", "home-screen", "My workspace"],
    ["#/projects", "projects-screen", "Projects"],
    ["#/machines", "machines-screen", "Machines"],
    ["#/settings", "settings-screen", "Settings"],
  ] as const) {
    await page.evaluate((to) => (location.hash = to), hash);
    const screen = page.locator(`[data-slot="${slot}"]`);
    await expect(screen).toBeVisible();
    await expect(page.locator('[data-slot="skeleton-region"]')).toHaveCount(0);
    for (const size of WIDTHS) {
      const at = `${title} at ${size.width} px`;
      await page.setViewportSize(size);
      const layout = layoutOf(size.width);
      await expect(shell(page), at).toHaveAttribute("data-layout", layout);
      // The sidebar, the strip of icons, or the tabs under a place.
      const side = { phone: 0, tablet: 64, laptop: 288 }[layout];
      await expect(page.locator('[data-slot="sidebar"]'), at).toHaveCount(side > 0 ? 1 : 0);
      if (side > 0) await expect.poll(async () => (await box('[data-slot="sidebar-container"]')).width, { message: at }).toBe(side);
      await expect(page.locator('[data-slot="bottom-tabs"]'), at).toHaveCount(layout === "phone" && slot !== "settings-screen" ? 1 : 0);
      // The column: 760 px at most, the margins of its width, in the middle of the page.
      const room = size.width - side;
      const margin = { phone: 16, tablet: 24, laptop: 32 }[layout];
      const width = Math.min(760, room - 2 * margin);
      const inside = await column(slot === "home-screen" ? '[data-slot="home-screen"] [data-slot="page-scroll"] > div > div' : `[data-slot="${slot}"] [data-slot="page-column"]`);
      expect(Math.abs(inside.width - width), `${at}: a column of ${inside.width}`).toBeLessThanOrEqual(1);
      expect(Math.abs(inside.left - side - (room - width) / 2), `${at}: the column begins at ${inside.left}`).toBeLessThanOrEqual(1);
      // The title is in the middle of a phone, else over the start of the column; the serif line always is.
      const head = screen.locator("h1");
      await expect(head).toHaveText(title);
      const h = (await head.boundingBox())!;
      if (layout === "phone" && slot !== "home-screen") expect(Math.abs(h.x + h.width / 2 - size.width / 2), at).toBeLessThanOrEqual(1);
      else expect(h.x - inside.left, at).toBeLessThanOrEqual(slot === "settings-screen" ? 32 : 1);
      await noSidewaysScroll(page);
      if (layout !== "phone") continue;
      const small = await page
        .locator('[data-slot="bottom-tabs"] a, [data-slot="gear"], [data-slot="new-session"], [data-slot="back-link"]')
        .evaluateAll((els) => els.map((el) => [el.getAttribute("aria-label") ?? el.textContent!, el.getBoundingClientRect()] as const).flatMap(([name, r]) => (r.width < 44 || r.height < 44 ? [`${name}: ${r.width}x${r.height}`] : [])));
      expect(small, at).toEqual([]);
    }
  }
  // Every word of the frame, beside the moon and without one: the tabs, the strip has none, the sidebar.
  for (const size of [WIDTHS[0]!, WIDTHS[4]!]) {
    await page.setViewportSize(size);
    for (const [hash, slot] of [["#/", "home-screen"], ["#/machines", "machines-screen"]] as const) {
      await page.evaluate((to) => (location.hash = to), hash);
      await expect(page.locator(`[data-slot="${slot}"]`)).toBeVisible();
      await readsOnTheGround(page, page.locator(size.width < 768 ? '[data-slot="bottom-tabs"]' : '[data-slot="sidebar"]'), `the frame of ${slot} at ${size.width} px`);
    }
  }
}

/**
 * The one big line of a screen ends before the moon beside it, whatever it says and however narrow the window is; on the
 * narrowest phone it has no more than two lines.
 */
export async function theLineEndsBeforeTheMoon(page: Page, mock: MockClient): Promise<void> {
  const gone = (at: string, line: string) => ({ scene: "busy", at, line }) as const;
  const screens = [
    { scene: "first", at: "#/", line: "No sessions yet." },
    { scene: "first", at: "#/projects", line: "No projects yet." },
    { scene: "quiet", at: "#/", line: "My workspace" },
    { scene: "quiet", at: "#/needs", line: "Nothing needs you now." },
    gone("#/machines/dev_gone", "This machine is gone."),
    gone(`#/p/${NS}?root=no-such-project`, "This project is gone."),
    gone("#/s/a1c0f3d2-1b7e-4c55-9a10-6f2b8d4e0cff", "This session is gone."),
    { scene: "quiet", at: "#/", line: "What would you like to build?", open: "New session" },
  ] as const;
  for (const { scene, at, line, ...more } of screens) {
    await leaveApp(page);
    await mock.reset();
    await mock.home(scene);
    await openSignedIn(page, mock, `/${at}`);
    if ("open" in more) await page.getByRole("button", { name: more.open }).first().click();
    const words = page.locator(".lf-line", { hasText: line }).last();
    await expect(words).toBeVisible();
    await page.evaluate(() => document.fonts.ready);
    for (const size of [{ width: 320, height: 640 }, { width: 375, height: 667 }, { width: 430, height: 932 }, PHONE_TURNED, TABLET, ...WIDTHS]) {
      await drawnAt(page, size);
      const [right, lines, moon] = await words.evaluate((el) => {
        const text = document.createRange();
        text.selectNodeContents(el);
        const rows = [...text.getClientRects()].filter((r) => r.width > 0);
        return [Math.max(...rows.map((r) => r.right)), new Set(rows.map((r) => Math.round(r.top))).size, el.parentElement!.querySelector(".lf-moon")!.getBoundingClientRect().left];
      });
      expect(right!, `"${line}" at ${size.width} px`).toBeLessThanOrEqual(moon!);
      expect(lines!, `"${line}" at ${size.width} px`).toBeLessThanOrEqual(2);
    }
    await page.setViewportSize(PHONE);
  }
}

type Marked = Element & { __kept?: boolean };
/** Marks an element; `kept` says later whether the page still shows that very element: it was not built again. */
export async function mark(page: Page, selector: string): Promise<void> {
  await page.locator(selector).evaluate((el) => void ((el as Marked).__kept = true));
}
export const kept = (page: Page, selector: string) => page.locator(selector).evaluate((el) => (el as Marked).__kept === true);

/** How often the page asked the router for a session: its detail, its events, and the live subscription. */
export async function sessionRequests(mock: MockClient, id: string): Promise<{ detail: number; events: number; subscribed: number }> {
  const gets = (await mock.log()).filter((r) => r.method === "GET");
  const frames = await mock.frames();
  return {
    detail: gets.filter((r) => r.path === `/v1/sessions/${id}`).length,
    events: gets.filter((r) => r.path === `/v1/sessions/${id}/events`).length,
    subscribed: frames.filter((f) => f.type === "session.subscribe" && f.sessionId === id).length,
  };
}

/** The layout for the window's width is the one shown, and nothing is wider than the window. */
export async function expectLayout(page: Page, size: Size): Promise<void> {
  const layout = layoutOf(size.width);
  await expect(shell(page)).toHaveAttribute("data-layout", layout);
  const sidebar = page.locator('[data-slot="sidebar"]');
  if (layout === "phone") await expect(sidebar).toHaveCount(0);
  else await expect(sidebar).toHaveAttribute("data-state", layout === "tablet" ? "collapsed" : "expanded");
  // One main element at every width, with the screen in it (an open dialog hides it from getByRole, as it should).
  await expect(page.locator("main")).toHaveCount(1);
  await expect(page.locator('main[data-slot="app-main"] [data-slot="screen-header"]')).toHaveCount(1);
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
}

/**
 * Crossing the width keeps the chat: its place, a half written prompt with the caret where it was, and the session is
 * not asked for again. `sizes` starts with the size the chat opens at.
 */
export async function widthKeepsTheChat(page: Page, mock: MockClient, sizes: Size[]): Promise<void> {
  await mock.demo();
  await page.setViewportSize(sizes[0]!);
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(permission(page)).toBeVisible();
  await expect.poll(() => toNewest(page)).toBe(0);
  // A place that is neither the top nor the newest message, and a prompt with the caret in its middle.
  await scroller(page).evaluate((el) => el.scrollTo(0, 88));
  const box = page.getByLabel("Message");
  await box.fill("a half written prompt");
  await box.evaluate((el: HTMLTextAreaElement) => el.setSelectionRange(6, 6));
  await mark(page, '[data-slot="chat-scroll"]');
  await mark(page, 'textarea[aria-label="Message"]');
  const asked = { detail: 1, events: 1, subscribed: 1 };
  await expect.poll(() => sessionRequests(mock, S_DEMO)).toEqual(asked);
  for (const size of sizes.slice(1)) {
    const at = `${size.width}x${size.height}`;
    await page.setViewportSize(size);
    await expectLayout(page, size);
    await expect(page.getByRole("main").locator('[data-slot="session-screen"]'), `${at}: the main landmark`).toHaveCount(1);
    // The same chat, not one built again for this layout.
    expect(await kept(page, '[data-slot="chat-scroll"]'), `${at}: the chat's list`).toBe(true);
    expect(await kept(page, 'textarea[aria-label="Message"]'), `${at}: the prompt box`).toBe(true);
    await expect(box).toHaveValue("a half written prompt");
    expect(await box.evaluate((el: HTMLTextAreaElement) => el.selectionStart), `${at}: the caret`).toBe(6);
    // Still near the place it was at (the lines wrap anew at each width), and not sent to the newest message: the
    // chat counts as being at its newest message within 80 px of its end.
    const top = await scroller(page).evaluate((el) => Math.round(el.scrollTop));
    expect(top, `${at}: the place in the chat`).toBeGreaterThan(0);
    expect(top, `${at}: the place in the chat`).toBeLessThan(320);
    expect(await toNewest(page), `${at}: the place in the chat`).toBeGreaterThan(80);
    await expect(permission(page)).toBeAttached();
  }
  expect(await sessionRequests(mock, S_DEMO)).toEqual(asked);
}

/** Who has just scrolled away from the newest message keeps his place when news of the session come in the same moment, before the page has heard of it. */
export async function newsKeepWhatWasJustScrolled(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  // Whatever the test sets here runs once, just before the page reads the next word of the hub's.
  await page.addInitScript(() => {
    const now = window as unknown as { beforeNews?: (() => void) | undefined };
    window.WebSocket = new Proxy(WebSocket, {
      construct(Socket, args: [string, string[]?]) {
        const socket = new Socket(...args);
        socket.addEventListener("message", () => {
          now.beforeNews?.();
          now.beforeNews = undefined;
        });
        return socket;
      },
    });
  });
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(permission(page)).toBeVisible();
  await expect.poll(() => toNewest(page)).toBe(0);
  await scroller(page).evaluate((el) => void ((window as unknown as { beforeNews?: () => void }).beforeNews = () => el.scrollTo(0, 88)));
  await mock.patchSession(S_DEMO, { title: "Another title" });
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Another title");
  await expect(page.locator('[data-slot="to-newest"]')).toBeVisible();
  expect(await scroller(page).evaluate((el) => Math.round(el.scrollTop))).toBe(88);
}

/** An open sheet with a typed field stays open, with the field as it was, when the width changes. */
export async function widthKeepsASheet(page: Page, mock: MockClient, sizes: Size[]): Promise<void> {
  await mock.demo();
  await page.setViewportSize(sizes[0]!);
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(permission(page)).toBeVisible();
  // A sheet of the screen: the session's menu, on its rename step.
  await page.getByRole("button", { name: "Session actions" }).click();
  const menu = page.getByRole("dialog", { name: "Session" });
  await menu.getByRole("button", { name: "Rename" }).click();
  await menu.getByLabel("Title").fill("A title that is not saved yet");
  for (const size of sizes.slice(1)) {
    await page.setViewportSize(size);
    await expectLayout(page, size);
    await expect(menu.getByLabel("Title"), `${size.width} wide`).toHaveValue("A title that is not saved yet");
  }
  expect((await mock.log()).filter((r) => r.method === "PATCH")).toEqual([]);
  await page.keyboard.press("Escape");
  await expect(menu).toHaveCount(0);
}

/** What a layer leaves of the light of the page behind it: 1 is all of it. */
function light(layer: Locator): Promise<number> {
  return layer.evaluate((el) => {
    const ctx = Object.assign(document.createElement("canvas"), { width: 1, height: 1 }).getContext("2d", { willReadFrequently: true })!;
    const paint = (color: string): number => {
      ctx.fillStyle = color;
      ctx.fillRect(0, 0, 1, 1);
      const [r, g, b] = [...ctx.getImageData(0, 0, 1, 1).data].map((v) => (v / 255 <= 0.03928 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4)) as [number, number, number];
      return 0.2126 * r + 0.7152 * g + 0.0722 * b;
    };
    const page = paint(getComputedStyle(document.querySelector('[data-slot="app-shell"]')!).backgroundColor);
    return paint(getComputedStyle(el).backgroundColor) / page;
  });
}

/** A file opens over the dimmed page: nothing behind it can be used, and Escape or a tap outside closes it. */
export async function fileOverThePage(page: Page, mock: MockClient): Promise<void> {
  const panel = page.locator('[data-slot="doc-panel"]');
  const backdrop = page.locator('[data-slot="doc-backdrop"]');
  const main = page.locator('[data-slot="app-main"]');
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(permission(page)).toBeVisible();
  const link = messages(page).getByRole("link", { name: "docs/rate-limits.md" });
  // Opened with the keyboard, as someone who cannot tap does.
  await link.focus();
  await page.keyboard.press("Enter");
  const layer = page.getByRole("dialog", { name: "rate-limits.md" });
  await expect(layer.getByRole("heading", { name: "Rate limits" })).toBeVisible();
  await expect(layer).toHaveAttribute("aria-modal", "true");
  // The page behind is dimmed, from edge to edge, and cannot be used: the chat's header and Send are under the dim.
  await expect(backdrop).toBeVisible();
  const dim = (await backdrop.boundingBox())!;
  const view = page.viewportSize()!;
  expect([dim.x, dim.y, dim.width, dim.height]).toEqual([0, 0, view.width, view.height]);
  // The page gives at least a third of its light, in both themes (index.css --scrim).
  expect(await light(backdrop)).toBeLessThanOrEqual(0.67);
  await expect(main).toHaveAttribute("inert", "");
  await expect(page.locator('[data-slot="sidebar-wrapper"]')).toHaveAttribute("inert", "");
  // The layer slides in from the right: measured once it stands still, at the window's right edge.
  await panel.evaluate((el) => Promise.all(el.getAnimations().map((a) => a.finished)));
  const over = (await panel.boundingBox())!;
  expect(Math.round(over.x + over.width)).toBe(view.width);
  expect(over.x).toBeGreaterThan(100);
  const send = (await page.getByRole("button", { name: "Send" }).boundingBox())!;
  const under = [Math.min(send.x + send.width / 2, over.x - 2), send.y + send.height / 2];
  expect(await page.evaluate(([x, y]) => document.elementFromPoint(x!, y!)?.closest("[data-slot]")?.getAttribute("data-slot"), under)).toBe("doc-backdrop");
  // The focus came into the layer and stays in it: Tab goes round its controls.
  const inLayer = () => page.evaluate(() => !!document.activeElement?.closest('[data-slot="doc-panel"]'));
  await expect.poll(inLayer).toBe(true);
  const names: string[] = [];
  for (let i = 0; i < 12; i++) {
    await page.keyboard.press("Tab");
    expect(await inLayer(), `after ${i + 1} Tab`).toBe(true);
    names.push((await page.evaluate(() => document.activeElement?.getAttribute("aria-label") ?? document.activeElement?.textContent ?? "")).replace(/^Versions: Changed .+/, "Versions"));
  }
  // Every control is a stop, links too (Safari's own Tab passes links by), and after the last comes the first.
  const controls = ["Edit", "Open in Files", "Close", "Versions", "Copy the code", "ratelimit.go"];
  expect(names).toEqual([...controls, ...controls]);
  await page.keyboard.press("Shift+Tab");
  expect(await page.evaluate(() => document.activeElement?.getAttribute("aria-label"))).toBe("Copy the code");
  // Escape closes it, and the focus is back on the link that opened it.
  await page.keyboard.press("Escape");
  await expect(panel).toHaveCount(0);
  await expect(backdrop).toHaveCount(0);
  await expect(main).not.toHaveAttribute("inert", "");
  await expect(link).toBeFocused();
  // With reduced motion the layer goes in one step, and the focus is on the link all the same.
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.keyboard.press("Enter");
  await expect(layer.getByRole("heading", { name: "Rate limits" })).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(panel).toHaveCount(0);
  await expect(link).toBeFocused();
  await page.emulateMedia({ reducedMotion: "no-preference" });
  // A tap outside closes it too.
  await page.keyboard.press("Enter");
  await expect(layer.getByRole("heading", { name: "Rate limits" })).toBeVisible();
  await page.mouse.click(over.x - 40, over.y + over.height / 2);
  await expect(panel).toHaveCount(0);
  await expect(permission(page)).toBeVisible();
}

/** An error thrown while a screen renders stays in the screen: the places and the other screens go on working. */
export async function brokenScreen(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(permission(page)).toBeVisible();
  // The router says something the chat cannot draw: a queue that is no list throws while the screen renders.
  await mock.patchSession(S_DEMO, { queue: 7 });
  const failed = page.locator('[data-slot="screen-error"]');
  await expect(failed).toContainText("This screen failed to show.");
  await expect(failed.getByRole("button", { name: "Reload" })).toBeVisible();
  await expect(shell(page)).toBeVisible();
}

/**
 * A cut breaks the download of a part a moment before the page knows of the cut. The first one that breaks is fetched ahead,
 * the second one is on the screen already: the screen comes by itself, with nothing to press.
 */
export async function brokenDownload(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  let asked = 0;
  await page.route("**/assets/chat-*.js", (route) => (++asked <= 2 ? route.abort("connectionreset") : route.continue()));
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect.poll(() => asked).toBeGreaterThanOrEqual(2);
  await expect(page.locator('[data-slot="screen-error"]')).toHaveCount(0);
  await expect(permission(page)).toBeVisible();
  await expect(page.getByRole("alert")).toHaveCount(0);
}
