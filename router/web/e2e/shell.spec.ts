import type { Page } from "@playwright/test";
import { expect, openSignedIn, test } from "./fixtures.ts";
import { contrast } from "./kit-cases.ts";
import { S_DEMO } from "./mock/ids.ts";
import { chat, chatContent, messages, modePicker, permission, shot, SHOTS_DIR, streamedReply, workingLine, workingStates } from "./shell-cases.ts";

// The app shell and the new chat at phone size (docs/LAUNCH.md items 10, 11 and 14): one screen at a time with tabs
// at the bottom. shell.laptop.spec.ts has the sidebar layouts; shell.layout.spec.ts has what the one layout keeps
// when the width changes or a document opens.

test.use({ viewport: { width: 390, height: 844 } });

const tabs = (page: Page) => page.getByRole("navigation", { name: "Main" });
const rows = (page: Page) => page.locator('[data-slot="session-row"]');

test("phone: one screen at a time with tabs at the bottom; each place's screen inside the shell", async ({ page, mock }) => {
  await openSignedIn(page, mock);
  await expect(page.locator('[data-slot="app-shell"]')).toHaveAttribute("data-layout", "phone");
  await expect(page.locator('[data-slot="sidebar"]')).toHaveCount(0);
  await expect(tabs(page).getByRole("link")).toHaveText([/Sessions/, "Files", /Status/, "More"]);
  await expect(tabs(page).getByRole("link", { name: "Sessions" })).toHaveAttribute("aria-current", "page");
  await expect(rows(page)).toHaveCount(6);
  // The screen is the page's main landmark, its top bar included; the tabs are beside it, not in it.
  const main = page.getByRole("main");
  await expect(main).toHaveCount(1);
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("Sessions");
  await expect(main.locator('[data-slot="session-row"]')).toHaveCount(6);
  await expect(main.getByRole("navigation")).toHaveCount(0);
  // Every row fits the phone, the longest title too: it is cut with an ellipsis, the row is not pushed off the edge.
  for (const box of await rows(page).evaluateAll((els) => els.map((el) => el.getBoundingClientRect().right))) expect(box).toBeLessThanOrEqual(390 - 8);
  // The tab bar is the bottom edge of the page.
  const bar = (await tabs(page).boundingBox())!;
  expect(Math.round(bar.y + bar.height)).toBe(844);
  expect(Math.round(bar.width)).toBe(390);
  // Another place: its own top bar, with the tabs under it.
  await tabs(page).getByRole("link", { name: "Files" }).click();
  await expect(page.locator('[data-slot="screen-header"]')).toContainText("Files");
  await expect(tabs(page).getByRole("link", { name: "Files" })).toHaveAttribute("aria-current", "page");
  // A chat is a full screen: no tabs, and Back returns to the list.
  await tabs(page).getByRole("link", { name: "Sessions" }).click();
  await rows(page).filter({ hasText: "Long refactor" }).click();
  await expect(page.locator('[data-slot="screen-header"]')).toContainText("Long refactor");
  await expect(tabs(page)).toHaveCount(0);
  await page.getByRole("link", { name: "Back" }).click();
  await expect(rows(page)).toHaveCount(6);
});

test("phone: the chat shows Markdown messages, tool rows, the permission card and the working line", async ({ page, mock }) => {
  await chatContent(page, mock);
  // Nothing is wider than the phone: a table or a code block scrolls inside its own box, not the chat.
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  expect(await page.locator('[data-slot="chat-scroll"]').evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0);
  const edges = await page.locator('[data-slot="chat"] > *, [data-slot="chat"] pre, [data-slot="chat"] .table-wrap').evaluateAll((els) => els.map((el) => el.getBoundingClientRect().right));
  expect(edges.length).toBeGreaterThan(10);
  for (const right of edges) expect(right).toBeLessThanOrEqual(390 - 12 + 1);
});

test("phone: a reply shows while it is written", async ({ page, mock }) => {
  await streamedReply(page, mock);
});

test("phone: the working line says what Claude is doing now", async ({ page, mock }) => {
  await workingStates(page, mock);
});

test("phone: the mode picker changes the mode of an open session, only where the router offers it", async ({ page, mock }) => {
  await modePicker(page, mock);
});

test("phone: a file the agent names opens as its own screen; Back returns to the chat", async ({ page, mock }) => {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await page.getByLabel("Message").fill("a half written prompt");
  await messages(page).getByRole("link", { name: "docs/rate-limits.md" }).click();
  await expect(page).toHaveURL(new RegExp(`#/s/${S_DEMO}\\?doc=`));
  const doc = page.locator('[data-slot="doc-view"]');
  // The Markdown is rendered: a heading, a table, a code block.
  await expect(doc.getByRole("heading", { name: "Rate limits" })).toBeVisible();
  await expect(doc.locator("table")).toContainText("Team");
  await expect(doc.locator("pre.md-code")).toContainText("ratelimit.New(60, time.Minute)");
  // The document is the page now. The chat stays under it, out of sight (shell.layout.spec.ts has what that keeps).
  await expect(messages(page)).toBeHidden();
  await expect(tabs(page)).toHaveCount(0);
  // A link inside the document opens that file in its place.
  await doc.getByRole("link", { name: "ratelimit.go" }).click();
  await expect(doc.getByRole("heading", { name: "ratelimit.go" })).toBeVisible();
  await expect(doc.locator('[data-slot="text-view"]')).toContainText("package middleware");
  await page.goBack();
  await expect(doc.getByRole("heading", { name: "Rate limits" })).toBeVisible();
  await doc.getByRole("link", { name: "Back" }).click();
  await expect(permission(page)).toBeVisible();
  await expect(page).toHaveURL(new RegExp(`#/s/${S_DEMO}$`));
  // What was typed and not sent is still in the box.
  await expect(page.getByLabel("Message")).toHaveValue("a half written prompt");
});

test("phone: turning the phone changes the layout and keeps a half written prompt", async ({ page, mock }) => {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(permission(page)).toBeVisible();
  await page.getByLabel("Message").fill("typed before turning the phone");
  // On its side a phone is wider than 768 px: the tablet's layout, around the same chat.
  await page.setViewportSize({ width: 844, height: 390 });
  await expect(page.locator('[data-slot="sidebar"]')).toHaveAttribute("data-state", "collapsed");
  await expect(page.getByLabel("Message")).toHaveValue("typed before turning the phone");
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.locator('[data-slot="app-shell"]')).toHaveAttribute("data-layout", "phone");
  await expect(page.getByLabel("Message")).toHaveValue("typed before turning the phone");
});

test("the theme follows the system, and the switch in More sets it for the shell and its screens", async ({ page, mock }) => {
  const background = (selector: string) => page.locator(selector).first().evaluate((el) => getComputedStyle(el).backgroundColor);
  const NIGHT = "rgb(12, 9, 25)";
  const LIGHT = "rgb(246, 245, 250)";
  await page.emulateMedia({ colorScheme: "dark" });
  await openSignedIn(page, mock);
  await expect.poll(() => background('[data-slot="app-shell"]')).toBe(NIGHT);
  await page.emulateMedia({ colorScheme: "light" });
  await expect.poll(() => background('[data-slot="app-shell"]')).toBe(LIGHT);
  await tabs(page).getByRole("link", { name: "More" }).click();
  const theme = page.getByRole("group", { name: "Theme" });
  await theme.getByRole("button", { name: "Dark" }).click();
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await expect.poll(() => background('[data-slot="app-shell"]')).toBe(NIGHT);
  // The screen's top bar is on the same page color as the shell around it.
  expect(await background('[data-slot="screen-header"]')).toBe(NIGHT);
  await theme.getByRole("button", { name: "Light" }).click();
  await expect.poll(() => background('[data-slot="app-shell"]')).toBe(LIGHT);
  // The choice stays after a reload.
  await page.reload();
  await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
});

test("one font stack everywhere: the page, a screen and styles.css's own font variables draw the theme's fonts", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/status");
  await expect(page.locator('[data-slot="screen-header"]')).toContainText("Status");
  const fonts = await page.evaluate(() => {
    const family = (el: Element) => getComputedStyle(el).fontFamily;
    // What a variable stands for, read off an element that uses it.
    const of = (variable: string) => {
      const el = document.body.appendChild(document.createElement("span"));
      el.style.fontFamily = `var(${variable})`;
      const value = family(el);
      el.remove();
      return value;
    };
    return {
      theme: of("--font-sans"),
      page: family(document.body),
      shell: family(document.querySelector('[data-slot="app-shell"]')!),
      oldScreen: family(document.querySelector('[data-slot="screen-header"] h1')!),
      oldVariable: of("--font"),
      themeMono: of("--font-mono"),
      oldMono: of("--mono"),
    };
  });
  // The theme's stack (src/index.css) is a list of fonts the device has; no file is fetched for it.
  expect(fonts.theme).toMatch(/, sans-serif$/);
  expect({ page: fonts.page, shell: fonts.shell, oldScreen: fonts.oldScreen, oldVariable: fonts.oldVariable }).toEqual({ page: fonts.theme, shell: fonts.theme, oldScreen: fonts.theme, oldVariable: fonts.theme });
  expect(fonts.themeMono).toMatch(/, monospace$/);
  expect(fonts.oldMono).toBe(fonts.themeMono);
  expect(await page.evaluate(() => document.fonts.size)).toBe(0);
});

test("phone: the counts on the tabs read at 4.5 to 1, light and dark", async ({ page, mock }) => {
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await openSignedIn(page, mock);
    const counts = tabs(page).locator('[data-slot="nav-count"]');
    await expect(counts).toHaveCount(2);
    await expect.poll(async () => Math.min(...(await contrast(counts))), { message: scheme }).toBeGreaterThanOrEqual(4.5);
  }
});

test("screenshots for the owner's approval (phone)", async ({ page, mock, browserName }) => {
  test.skip(SHOTS_DIR === "" || browserName !== "webkit", "LF_SHOTS_DIR=<dir> writes them, from the iPhone (WebKit) project");
  await page.emulateMedia({ colorScheme: "dark" });
  await mock.demo();
  await openSignedIn(page, mock);
  await expect(rows(page).first()).toContainText("Add rate limiting to the API");
  await shot(page, "phone-sessions");
  await page.goto(chat(S_DEMO));
  await expect(permission(page)).toBeVisible();
  await expect(workingLine(page)).toHaveText("Claude is waiting for you");
  await shot(page, "phone-chat");
});
