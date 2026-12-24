import type { Page } from "@playwright/test";
import { expect, openSignedIn, test } from "./fixtures.ts";
import { contrast } from "./kit-cases.ts";
import { DEMO_DOC, NS, S_DEMO, S_LONG } from "./mock/ids.ts";
import {
  brokenScreen,
  chat,
  chatContent,
  fileOverThePage,
  LAPTOP,
  messages,
  modePicker,
  permission,
  PHONE,
  PHONE_TURNED,
  shot,
  SHOTS_DIR,
  streamedReply,
  TABLET,
  widthKeepsASheet,
  widthKeepsTheChat,
  workingLine,
  workingStates,
} from "./shell-cases.ts";

// The app shell and the new chat at laptop size, 1440x900 (docs/LAUNCH.md items 10, 11 and 14): a sidebar with the
// workspaces and their sessions, the chat in the middle, a panel on the right for a file or a document. The tablet
// layout (the sidebar collapsed) is at the end. The Playwright project "chromium-laptop" runs this file.

const sidebar = (page: Page) => page.locator('[data-slot="sidebar"]');
const sessionLinks = (page: Page) => sidebar(page).locator('[data-slot="sidebar-session"]');
const panel = (page: Page) => page.locator('[data-slot="doc-panel"]');
const toggle = (page: Page) => sidebar(page).getByRole("button", { name: "Collapse or expand the sidebar" });

test("laptop: a sidebar with workspaces and sessions, the chat in the middle, the other places in their place", async ({ page, mock }) => {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(sidebar(page)).toHaveAttribute("data-state", "expanded");
  await expect(page.locator('[data-slot="bottom-tabs"]')).toHaveCount(0);
  // Workspaces, each with its sessions; the open one is marked.
  await expect(sidebar(page).locator('[data-slot="sidebar-group-label"]')).toHaveText(["Projects", "Notes"]);
  await expect(sessionLinks(page)).toHaveCount(7);
  await expect(sessionLinks(page).filter({ hasText: "Add rate limiting to the API" })).toHaveAttribute("aria-current", "page");
  await expect(sessionLinks(page).filter({ hasText: "Add rate limiting to the API" })).toContainText("1 waiting");
  // The chat is the main part, right of the sidebar, and its column stays readable.
  const main = page.getByRole("main");
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("Add rate limiting to the API");
  await expect(permission(page)).toBeVisible();
  const side = (await sidebar(page).locator('[data-slot="sidebar-container"]').boundingBox())!;
  const middle = (await main.boundingBox())!;
  expect(side.x).toBe(0);
  expect(middle.x).toBeGreaterThanOrEqual(side.width - 1);
  expect(Math.round(middle.x + middle.width)).toBe(1440);
  expect((await permission(page).boundingBox())!.width).toBeLessThanOrEqual(768);
  // No back arrow: the sidebar moves between sessions.
  await expect(main.getByRole("link", { name: "Back" })).toBeHidden();
  await sessionLinks(page).filter({ hasText: "Long refactor" }).click();
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("Long refactor");
  await expect(sessionLinks(page).filter({ hasText: "Long refactor" })).toHaveAttribute("aria-current", "page");
  // The other places are at the foot of the sidebar; their screens show in the middle.
  const places = sidebar(page).getByRole("navigation", { name: "Main" });
  await expect(places.getByRole("link")).toHaveText(["Sessions (4)", "Files", "Status (2)", "More"]);
  await places.getByRole("link", { name: "Status" }).click();
  await expect(main.locator('[data-slot="screen-header"]')).toContainText("Status");
  await expect(places.getByRole("link", { name: "Status" })).toHaveAttribute("aria-current", "page");
  await expect(sessionLinks(page)).toHaveCount(7);
  // New session is one click away on every screen.
  await sidebar(page).getByRole("button", { name: "New session" }).click();
  await expect(page.getByRole("dialog", { name: "New session" })).toBeVisible();
  // The sheet belongs to no screen: the Back button leaves it behind instead of carrying it to the screen before.
  await page.goBack();
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("Long refactor");
  await expect(page.getByRole("dialog", { name: "New session" })).toHaveCount(0);
});

test("laptop: the sidebar's counts and a session's Error chip read at 4.5 to 1, light and dark", async ({ page, mock }) => {
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await openSignedIn(page, mock);
    const counts = sidebar(page).locator('[data-slot="sidebar-menu-badge"]');
    const error = sessionLinks(page).filter({ hasText: "Upgrade the dependencies" }).locator('[data-slot="badge"][data-tone="red"]');
    await expect(counts).toHaveCount(2);
    await expect(error).toHaveText("Error");
    for (const [what, texts] of [
      ["counts", counts],
      ["Error chip", error],
    ] as const) {
      await expect.poll(async () => Math.min(...(await contrast(texts))), { message: `${scheme} ${what}` }).toBeGreaterThanOrEqual(4.5);
    }
  }
});

test("laptop: a session's title shows whole in the sidebar; its state is a small chip under it, after the time", async ({ page, mock }) => {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(sessionLinks(page)).toHaveCount(7);
  const link = sessionLinks(page).filter({ hasText: "Add rate limiting to the API" });
  const title = link.locator("span.font-medium");
  await expect(title).toHaveText("Add rate limiting to the API");
  // Not cut: every title of the sidebar has the room it needs.
  for (const t of await sessionLinks(page).locator("span.font-medium").all()) expect(await t.evaluate((el) => el.scrollWidth <= el.clientWidth), await t.innerText()).toBe(true);
  const chip = link.locator('[data-slot="badge"]');
  await expect(chip).toHaveText("1 waiting");
  const [t, c, time] = [(await title.boundingBox())!, (await chip.boundingBox())!, (await link.locator("span.text-xs").boundingBox())!];
  expect(c.y).toBeGreaterThanOrEqual(t.y + t.height - 1);
  expect(Math.round(c.height)).toBe(18);
  expect(c.x).toBeGreaterThan(time.x + time.width);
  expect(Math.abs(c.y + c.height / 2 - (time.y + time.height / 2))).toBeLessThanOrEqual(1);
  // Every row is as high as the others, with a chip or without one ("Long refactor").
  const heights = await sessionLinks(page).evaluateAll((els) => els.map((el) => Math.round(el.getBoundingClientRect().height)));
  expect(new Set(heights).size, heights.join(" ")).toBe(1);
});

test("laptop: a session active since the last tick of the page's clock was active just now, not in a moment", async ({ page, mock }) => {
  await openSignedIn(page, mock);
  const link = sessionLinks(page).filter({ hasText: "Long refactor" });
  await expect(link).toContainText("ago");
  // Newer than the page's clock, which ticks every 30 s.
  await mock.patchSession(S_LONG, { lastActivityAt: Date.now() + 20_000 });
  await expect(link).toContainText("just now");
  await expect(link).not.toContainText("in a moment");
});

test("the sidebar's small text is readable on what is painted behind it, light and dark (4.5 to 1)", async ({ page, mock }) => {
  await mock.demo();
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await openSignedIn(page, mock, chat(S_DEMO));
    await expect(sessionLinks(page)).toHaveCount(7);
    // The times under the titles (the open session's row has its own background) and the line of an empty workspace.
    const small = sidebar(page).locator('[data-slot="sidebar-session"] span.text-xs, [data-slot="sidebar-menu"] > li:not([data-slot])');
    await expect(small).toHaveCount(8);
    const ratios = await small.evaluateAll((els) =>
      els.map((el) => {
        // The colors are laid over each other on a canvas, as the page paints them: every background from the root
        // down, then the text color with its own transparency.
        const ctx = Object.assign(document.createElement("canvas"), { width: 1, height: 1 }).getContext("2d", { willReadFrequently: true })!;
        const paint = (color: string): number[] => {
          ctx.fillStyle = "#010203";
          ctx.fillStyle = color;
          if (ctx.fillStyle === "#010203") throw new Error(`the canvas cannot read ${color}`);
          ctx.fillRect(0, 0, 1, 1);
          return [...ctx.getImageData(0, 0, 1, 1).data].slice(0, 3);
        };
        const layers: string[] = [];
        for (let n: Element | null = el; n; n = n.parentElement) layers.unshift(getComputedStyle(n).backgroundColor);
        let behind = paint("#ffffff");
        for (const color of layers) behind = paint(color);
        const text = paint(getComputedStyle(el).color);
        const luminance = (rgb: number[]) => {
          const [r, g, b] = rgb.map((v) => (v / 255 <= 0.03928 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4)) as [number, number, number];
          return 0.2126 * r + 0.7152 * g + 0.0722 * b;
        };
        const [hi, lo] = [luminance(text), luminance(behind)].sort((a, b) => b - a) as [number, number];
        return (hi + 0.05) / (lo + 0.05);
      }),
    );
    for (const ratio of ratios) expect(ratio, `${scheme} sidebar text`).toBeGreaterThanOrEqual(4.5);
  }
});

test("laptop: the chat shows Markdown messages, tool rows, the permission card and the working line", async ({ page, mock }) => {
  await chatContent(page, mock);
});

test("laptop: a reply shows while it is written", async ({ page, mock }) => {
  await streamedReply(page, mock);
});

test("laptop: the working line says what Claude is doing now", async ({ page, mock }) => {
  await workingStates(page, mock);
});

test("laptop: the mode picker changes the mode of an open session, only where the router offers it", async ({ page, mock }) => {
  await modePicker(page, mock);
});

test("laptop: a file the agent names opens in the panel beside the chat", async ({ page, mock }) => {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(panel(page)).toHaveCount(0);
  await messages(page).getByRole("link", { name: "docs/rate-limits.md" }).click();
  // The document is rendered Markdown, right of the chat, which stays.
  await expect(panel(page).getByRole("heading", { name: "Rate limits" })).toBeVisible();
  await expect(panel(page).locator("table")).toContainText("Team");
  await expect(permission(page)).toBeVisible();
  const chatBox = (await page.locator('[data-slot="session-screen"]').boundingBox())!;
  const panelBox = (await panel(page).boundingBox())!;
  expect(panelBox.x).toBeGreaterThanOrEqual(chatBox.x + chatBox.width - 1);
  expect(Math.round(panelBox.x + panelBox.width)).toBe(1440);
  expect(chatBox.width).toBeGreaterThan(420);
  // The open file is part of the address: a reload keeps it, Close takes it out.
  await expect(page).toHaveURL(new RegExp(`#/s/${S_DEMO}\\?doc=${NS}%3A${encodeURIComponent(DEMO_DOC)}$`));
  await page.reload();
  await expect(panel(page).getByRole("heading", { name: "Rate limits" })).toBeVisible();
  await panel(page).getByRole("link", { name: "Close" }).click();
  await expect(panel(page)).toHaveCount(0);
  await expect(page).toHaveURL(new RegExp(`#/s/${S_DEMO}$`));
  // A chat that shows its newest message still shows it with the panel beside it, and after the panel closes.
  const toBottom = () => page.locator('[data-slot="chat-scroll"]').evaluate((el) => Math.round(el.scrollHeight - el.scrollTop - el.clientHeight));
  await page.locator('[data-slot="chat-scroll"]').evaluate((el) => el.scrollTo(0, el.scrollHeight));
  await expect.poll(toBottom).toBe(0);
  await page.goto(`${chat(S_DEMO)}?doc=${NS}%3A${encodeURIComponent(DEMO_DOC)}`);
  await expect(panel(page).getByRole("heading", { name: "Rate limits" })).toBeVisible();
  await expect.poll(toBottom).toBe(0);
  await panel(page).getByRole("link", { name: "Close" }).click();
  await expect(panel(page)).toHaveCount(0);
  await expect.poll(toBottom).toBe(0);
  // A tool call's file opens there too; Escape closes the panel.
  const write = messages(page).locator('[data-slot="tool-row"]').nth(1);
  await write.locator("summary").click();
  await write.getByRole("link", { name: /ratelimit\.go/ }).click();
  await expect(panel(page).locator('[data-slot="text-view"]')).toContainText("package middleware");
  await panel(page).getByRole("link", { name: "Close" }).focus();
  await page.keyboard.press("Escape");
  await expect(panel(page)).toHaveCount(0);
});

test("laptop: a file in the files list opens in the panel beside its folder", async ({ page, mock }) => {
  await openSignedIn(page, mock, `/#/files/${NS}?path=docs`);
  const main = page.getByRole("main");
  await main.locator('a[data-slot="file-row"]',{ hasText: "plan.md" }).click();
  await expect(panel(page).getByRole("heading", { name: "Plan", exact: true })).toBeVisible();
  await expect(panel(page).locator("li")).toHaveText(["Fix the sync debounce", "Ship the web page", "Write the report"]);
  // The folder stays in the middle; another file replaces the first in the panel.
  await expect(main.locator('a[data-slot="file-row"]',{ hasText: "hello.txt" })).toBeVisible();
  await main.locator('a[data-slot="file-row"]',{ hasText: "hello.txt" }).click();
  await expect(panel(page).locator('[data-slot="text-view"]')).toHaveText("hello world\n");
  // The panel links to the editor and to the whole file screen (history, rename, delete).
  await expect(panel(page).getByRole("link", { name: "Edit" })).toHaveAttribute("href", `#/edit/${NS}?path=docs%2Fhello.txt`);
  await panel(page).getByRole("link", { name: "Open in Files" }).click();
  await expect(panel(page)).toHaveCount(0);
  await expect(main.getByRole("button", { name: "Download" })).toBeVisible();
  await expect(main.getByRole("link", { name: "History" })).toBeVisible();
});

test("keyboard focus shows, the landmarks are named, and reduced motion stops the animations", async ({ page, mock }) => {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(page.getByRole("navigation", { name: "Main" })).toBeVisible();
  await expect(page.getByRole("main")).toBeVisible();
  await expect(permission(page)).toBeVisible();
  await expect(page.getByRole("status").filter({ hasText: "Claude is waiting for you" })).toBeVisible();
  for (const name of ["New session", "Session actions", "Send", "Collapse or expand the sidebar"]) await expect(page.getByRole("button", { name })).toBeVisible();
  // From the prompt box, Shift+Tab walks back through the permission's buttons, each with a visible ring.
  const focused = () => page.evaluate(() => ({ text: document.activeElement?.textContent ?? "", ring: getComputedStyle(document.activeElement!).boxShadow }));
  await page.getByLabel("Message").click();
  for (const text of ["Reject", "Always allow", "Allow"]) {
    await page.keyboard.press("Shift+Tab");
    const f = await focused();
    expect(f.text).toBe(text);
    expect(f.ring).not.toBe("none");
  }
  // Enter on a focused session link opens it.
  await sessionLinks(page).filter({ hasText: "Long refactor" }).focus();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("main").getByRole("heading", { level: 1 })).toHaveText("Long refactor");
  await page.goBack();
  // Motion: the working line's dot pulses, and the sidebar slides; with reduced motion neither does.
  const dot = workingLine(page).locator("span.absolute");
  const gap = page.locator('[data-slot="sidebar-gap"]');
  const slide = () => gap.evaluate((el) => parseFloat(getComputedStyle(el).transitionDuration));
  await expect(workingLine(page)).toHaveText("Claude is waiting for you");
  expect(await dot.evaluate((el) => getComputedStyle(el).animationName)).not.toBe("none");
  expect(await slide()).toBeCloseTo(0.2);
  await page.emulateMedia({ reducedMotion: "reduce" });
  expect(await dot.evaluate((el) => getComputedStyle(el).animationName)).toBe("none");
  expect(await slide()).toBeLessThan(0.001);
});

// The one layout: the window is resized through every layout and the screen stays the one it was.

test("a window resized from laptop to tablet to phone and back keeps the chat as it is and asks for the session once", async ({ page, mock }) => {
  await widthKeepsTheChat(page, mock, [LAPTOP, TABLET, PHONE, PHONE_TURNED, LAPTOP]);
});

test("a window resized through every layout keeps an open sheet with what is typed in it", async ({ page, mock }) => {
  await widthKeepsASheet(page, mock, [LAPTOP, TABLET, PHONE, LAPTOP]);
});

test("laptop: an error thrown by a screen leaves the sidebar and the other screens working", async ({ page, mock }) => {
  await brokenScreen(page, mock);
  // No link out is needed where the sidebar shows.
  await expect(page.locator('[data-slot="screen-error"]').getByRole("link")).toHaveCount(0);
  await expect(sessionLinks(page)).toHaveCount(7);
  await sessionLinks(page).filter({ hasText: "Long refactor" }).click();
  await expect(page.getByRole("main").getByRole("heading", { level: 1 })).toHaveText("Long refactor");
  await expect(page.getByText("Step 450 of the long refactor.")).toBeVisible();
  await sidebar(page).getByRole("navigation", { name: "Main" }).getByRole("link", { name: "More" }).click();
  await expect(page.getByRole("main").getByRole("button", { name: "Sign out" })).toBeVisible();
  // The failed screen is tried afresh when it is opened again, and fails again while the cause is there.
  await sessionLinks(page).filter({ hasText: "Add rate limiting to the API" }).click();
  await expect(page.locator('[data-slot="screen-error"]')).toBeVisible();
  await sessionLinks(page).filter({ hasText: "Long refactor" }).click();
  await mock.patchSession(S_DEMO, { queue: [] });
  await sessionLinks(page).filter({ hasText: "Add rate limiting to the API" }).click();
  await expect(permission(page)).toBeVisible();
});

test.describe("tablet", () => {
  test.use({ viewport: { width: 900, height: 1100 } });

  test("the sidebar is a strip of icons that opens on demand, and a file lies over the chat", async ({ page, mock }) => {
    await mock.demo();
    await openSignedIn(page, mock, chat(S_DEMO));
    await expect(sidebar(page)).toHaveAttribute("data-state", "collapsed");
    await expect(sessionLinks(page).first()).toBeHidden();
    expect((await sidebar(page).locator('[data-slot="sidebar-container"]').boundingBox())!.width).toBeLessThan(60);
    // The places stay reachable as icons; the sessions are on the Sessions screen.
    const places = sidebar(page).getByRole("navigation", { name: "Main" });
    await places.getByRole("link", { name: "Sessions" }).click();
    await expect(page.getByRole("main").locator('[data-slot="session-row"]')).toHaveCount(7);
    await page.goBack();
    await toggle(page).click();
    await expect(sidebar(page)).toHaveAttribute("data-state", "expanded");
    await expect(sessionLinks(page).first()).toBeVisible();
    await toggle(page).click();
    await expect(sidebar(page)).toHaveAttribute("data-state", "collapsed");
    // Not enough room for three columns: the open file lies over the chat.
    await messages(page).getByRole("link", { name: "docs/rate-limits.md" }).click();
    await expect(panel(page).getByRole("heading", { name: "Rate limits" })).toBeVisible();
    expect(await panel(page).evaluate((el) => getComputedStyle(el).position)).toBe("fixed");
    await panel(page).getByRole("link", { name: "Close" }).click();
    await expect(panel(page)).toHaveCount(0);
    await expect(permission(page)).toBeVisible();
  });

  test("the file over the chat is a layer of its own: the page behind is dimmed and out of reach, Escape or a tap outside closes it", async ({ page, mock }) => {
    await fileOverThePage(page, mock);
    // The layer slides in and the dim fades in; with reduced motion neither moves.
    const motion = () => page.locator('[data-slot="doc-panel"], [data-slot="doc-backdrop"]').evaluateAll((els) => els.map((el) => [getComputedStyle(el).animationName !== "none", parseFloat(getComputedStyle(el).animationDuration)]));
    await messages(page).getByRole("link", { name: "docs/rate-limits.md" }).click();
    await expect(panel(page).getByRole("heading", { name: "Rate limits" })).toBeVisible();
    expect(await motion()).toEqual([
      [true, 0.2],
      [true, 0.2],
    ]);
    await page.keyboard.press("Escape");
    await expect(panel(page)).toHaveCount(0);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await messages(page).getByRole("link", { name: "docs/rate-limits.md" }).click();
    await expect(panel(page).getByRole("heading", { name: "Rate limits" })).toBeVisible();
    for (const [, seconds] of await motion()) expect(seconds).toBeLessThan(0.001);
  });
});

test.describe("a narrow laptop window", () => {
  test.use({ viewport: { width: 1100, height: 800 } });

  test("keeps the sidebar open and lays an open file over the chat instead of squeezing it", async ({ page, mock }) => {
    await mock.demo();
    await openSignedIn(page, mock, chat(S_DEMO));
    await expect(sidebar(page)).toHaveAttribute("data-state", "expanded");
    await expect(sessionLinks(page)).toHaveCount(7);
    const chatWidth = async () => Math.round((await page.locator('[data-slot="session-screen"]').boundingBox())!.width);
    const before = await chatWidth();
    await messages(page).getByRole("link", { name: "docs/rate-limits.md" }).click();
    await expect(panel(page).getByRole("heading", { name: "Rate limits" })).toBeVisible();
    // Three columns need 1280 px.
    expect(await panel(page).evaluate((el) => getComputedStyle(el).position)).toBe("fixed");
    expect(await chatWidth()).toBe(before);
  });
});

test.describe("screenshots for the owner's approval (laptop)", () => {
  test.use({ deviceScaleFactor: 2 });

  test("dark, with a document open, and light", async ({ page, mock }) => {
    test.skip(SHOTS_DIR === "", "LF_SHOTS_DIR=<dir> writes them");
    await page.emulateMedia({ colorScheme: "dark" });
    await mock.demo();
    await openSignedIn(page, mock, chat(S_DEMO));
    await expect(permission(page)).toBeVisible();
    await expect(workingLine(page)).toHaveText("Claude is waiting for you");
    await shot(page, "laptop-chat");
    await messages(page).getByRole("link", { name: "docs/rate-limits.md" }).click();
    await expect(panel(page).getByRole("heading", { name: "Rate limits" })).toBeVisible();
    await shot(page, "laptop-chat-with-doc");
    await panel(page).getByRole("link", { name: "Close" }).click();
    await page.emulateMedia({ colorScheme: "light" });
    await expect(panel(page)).toHaveCount(0);
    // Off the header, so no button shows as hovered.
    await page.mouse.move(720, 520);
    await shot(page, "laptop-chat-light");
  });

  // The other screens as they sit in the shell. LF_SHOTS_EXTRA=1 adds them.
  test("the other screens inside the shell", async ({ page, mock }) => {
    test.skip(SHOTS_DIR === "" || !process.env.LF_SHOTS_EXTRA, "LF_SHOTS_DIR=<dir> LF_SHOTS_EXTRA=1 writes them");
    await page.emulateMedia({ colorScheme: "dark" });
    await mock.demo();
    await openSignedIn(page, mock, `/#/file/${NS}?path=docs%2Fbudget.xlsx`);
    await expect(panel(page).locator('[data-slot="sheet-table"]')).toContainText("Machine");
    await shot(page, "extra-laptop-files-with-file");
    for (const [name, route, text] of [
      ["sessions", "/#/", "Needs your answer"],
      ["status", "/#/status", "Where new sessions start"],
      ["more", "/#/more", "Appearance"],
      ["settings", "/#/more/settings", "Daily cloud budget"],
      ["editor", `/#/edit/${NS}?path=docs%2Fplan.md`, "Ship the web page"],
    ] as const) {
      await page.goto(route);
      await expect(page.getByRole("main")).toContainText(text);
      await shot(page, `extra-laptop-${name}`);
    }
    await page.setViewportSize({ width: 900, height: 1100 });
    await page.goto(chat(S_DEMO));
    await expect(permission(page)).toBeVisible();
    await shot(page, "extra-tablet-chat");
  });
});
