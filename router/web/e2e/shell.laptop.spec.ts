import type { Page } from "@playwright/test";
import { expect, openSignedIn, test } from "./fixtures.ts";
import { readsOnTheGround } from "./home-cases.ts";
import { contrast } from "./kit-cases.ts";
import { DEMO_DOC, NS, S_DEMO, S_LONG } from "./mock/ids.ts";
import {
  brokenDownload,
  brokenScreen,
  chat,
  fileOverThePage,
  LAPTOP,
  messages,
  permission,
  PHONE,
  PHONE_TURNED,
  shot,
  SHOTS_DIR,
  TABLET,
  widthKeepsASheet,
  widthKeepsTheChat,
  workingLine,
} from "./shell-cases.ts";

test.use({ ourSessions: true });

// The app shell at laptop size, 1440x900: a sidebar with the three places and the workspace as a tree of projects and
// their sessions, the open session in the middle, a panel on the right for a file or a document. The tablet layout
// (the sidebar collapsed) is at the end. The Playwright project "chromium-laptop" runs this file.

const sidebar = (page: Page) => page.locator('[data-slot="sidebar"]');
const sessionLinks = (page: Page) => sidebar(page).locator('[data-slot="sidebar-session"]');
const panel = (page: Page) => page.locator('[data-slot="doc-panel"]');
const toggle = (page: Page) => sidebar(page).getByRole("button", { name: "Collapse or expand the sidebar" });

test("laptop: a sidebar with the workspace's projects and sessions, the chat in the middle, the places at the top", async ({ page, mock }) => {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(sidebar(page)).toHaveAttribute("data-state", "expanded");
  await expect(page.locator('[data-slot="bottom-tabs"]')).toHaveCount(0);
  // The workspace: its folders, each with its projects and under them the sessions that go on; the open one is marked. A
  // project without a session stands after the others.
  const workspace = sidebar(page).locator('[data-slot="sidebar-workspace"]');
  await expect(workspace.locator('[data-slot="sidebar-group-label"]')).toHaveText("My workspace");
  await expect(workspace.locator('[data-slot="sidebar-folder-name"]')).toHaveText(["Projects", "Notes"]);
  await expect(workspace.locator('[data-slot="sidebar-project"]')).toHaveText([/^shop/, /^lunafold/, /^ideas/, /^lunafold-docs/, /^Website/]);
  await expect(sessionLinks(page)).toHaveCount(6);
  await expect(sessionLinks(page).filter({ hasText: "Add rate limiting to the API" })).toHaveAttribute("aria-current", "page");
  await expect(sessionLinks(page).filter({ hasText: "Add rate limiting to the API" })).toContainText("Needs you");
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
  await sessionLinks(page).filter({ hasText: "Push the release branch" }).click();
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("Push the release branch");
  await expect(sessionLinks(page).filter({ hasText: "Push the release branch" })).toHaveAttribute("aria-current", "page");
  // The three places are the sidebar's first links, with the one count on Home; their screens show in the middle.
  const places = sidebar(page).getByRole("navigation", { name: "Main" });
  await expect(places.getByRole("link")).toHaveText(["Home", "Projects", "Machines"]);
  await expect(places.locator('[data-slot="nav-count"]')).toHaveText(["9"]);
  await expect(places.getByRole("link").first()).toHaveAccessibleName("Home, 9 need you");
  await places.getByRole("link", { name: "Machines" }).click();
  await expect(main.locator('[data-slot="screen-header"]')).toContainText("Machines");
  await expect(places.getByRole("link", { name: "Machines" })).toHaveAttribute("aria-current", "page");
  await expect(sessionLinks(page)).toHaveCount(6);
  // An idle session is not in the way there: Home has it, and while it is open it has its place in the tree.
  await places.getByRole("link", { name: "Home" }).click();
  await main.locator('[data-slot="home-recent"]').getByRole("link", { name: "Long refactor" }).click();
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("Long refactor");
  await expect(sessionLinks(page)).toHaveCount(7);
  await expect(sessionLinks(page).filter({ hasText: "Long refactor" })).toHaveAttribute("aria-current", "page");
  // Settings is behind the gear beside the logo.
  await sidebar(page).getByRole("link", { name: "Settings" }).click();
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("Settings");
  await expect(sidebar(page).getByRole("link", { name: "Settings" })).toHaveAttribute("aria-current", "page");
  await expect(places.locator('[aria-current="page"]')).toHaveCount(0);
  // New session is one click away on every screen.
  await sidebar(page).getByRole("button", { name: "New session" }).click();
  await expect(page.getByRole("dialog", { name: "New session" })).toBeVisible();
  // The sheet belongs to no screen: the Back button leaves it behind instead of carrying it to the screen before.
  await page.goBack();
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("Long refactor");
  await expect(page.getByRole("dialog", { name: "New session" })).toHaveCount(0);
});

test("laptop: the sidebar's count and the word of a session that stopped with an error read at 4.5 to 1, light and dark", async ({ page, mock }) => {
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await openSignedIn(page, mock, "/#/machines");
    const counts = sidebar(page).locator('[data-slot="nav-count"]');
    const error = sessionLinks(page).filter({ hasText: "Upgrade the dependencies" }).locator('[data-slot="badge"]');
    await expect(counts).toHaveCount(1);
    await expect(counts).toBeVisible();
    // It waits for the owner, and says it with the word that Home and Projects have for it.
    await expect(error).toHaveText("Needs you");
    await expect(error).toBeVisible();
    for (const [what, texts] of [
      ["counts", counts],
      ["the word", error],
    ] as const) {
      await expect.poll(async () => Math.min(...(await contrast(texts))), { message: `${scheme} ${what}` }).toBeGreaterThanOrEqual(4.5);
    }
  }
});

test("laptop: a session in the sidebar is one line: its title, and at the right a word where it is not working or done", async ({ page, mock }) => {
  await mock.home("busy");
  await openSignedIn(page, mock, "/#/machines");
  await expect(sessionLinks(page)).toHaveCount(7);
  const link = sessionLinks(page).filter({ hasText: "Rename a column" });
  const title = link.locator('[data-slot="sidebar-session-title"]');
  await expect(title).toHaveText("Rename a column of the orders");
  // A title that is cut has most of the row, and the pointer shows it whole.
  for (const l of await sessionLinks(page).all()) {
    const [name, row] = [l.locator('[data-slot="sidebar-session-title"]'), (await l.boundingBox())!];
    await expect(name).toHaveAttribute("title", (await name.textContent())!);
    expect((await name.boundingBox())!.width, await l.innerText()).toBeGreaterThan(row.width * 0.4);
  }
  const word = link.locator('[data-slot="badge"]');
  await expect(word).toHaveText("Needs you");
  const [t, w, row] = [(await title.boundingBox())!, (await word.boundingBox())!, (await link.boundingBox())!];
  expect(w.x).toBeGreaterThan(t.x + t.width);
  expect(row.x + row.width - (w.x + w.width)).toBeLessThanOrEqual(13);
  expect(Math.abs(w.y + w.height / 2 - (t.y + t.height / 2))).toBeLessThanOrEqual(1);
  // One that works says so to a screen reader alone.
  const works = sessionLinks(page).filter({ hasText: "Find the flaky sync test" }).locator('[data-slot="badge"]');
  await expect(works).toHaveText("Working");
  expect(await works.evaluate((el) => [getComputedStyle(el).position, getComputedStyle(el).clipPath])).toEqual(["absolute", "inset(50%)"]);
  // Every row is as high as the others, whatever its word.
  const heights = await sessionLinks(page).evaluateAll((els) => els.map((el) => Math.round(el.getBoundingClientRect().height)));
  expect(new Set(heights).size, heights.join(" ")).toBe(1);
});

test("laptop: on Home the workspace is the page: the sidebar has neither its tree nor the count, and stands on the same ground", async ({ page, mock }) => {
  await mock.home("busy");
  await openSignedIn(page, mock);
  const [tree, count] = [sidebar(page).locator('[data-slot="sidebar-workspace"]'), sidebar(page).locator('[data-slot="nav-count"]')];
  const places = sidebar(page).getByRole("navigation", { name: "Main" });
  const light = page.locator('[data-slot="app-shell"] > [data-slot="light"]');
  await expect(places.getByRole("link").first()).toHaveAccessibleName("Home, 8 need you");
  await expect(count).toHaveText("8");
  await expect(count).toBeHidden();
  await expect(tree).toBeHidden();
  // One light at the top of the whole window, behind the sidebar too, which has no ground of its own.
  await expect(light).toBeVisible();
  // It has gone from the middle of the window, where the moon of the opening stood, to its place.
  await expect.poll(() => light.evaluate((el) => el.getAnimations().length)).toBe(0);
  const ground = async () => ({
    light: await light.boundingBox(),
    look: await light.evaluate((el) => [getComputedStyle(el).backgroundImage, getComputedStyle(el).opacity]),
    sidebar: await page.locator('[data-slot="sidebar-inner"]').evaluate((el) => getComputedStyle(el).backgroundColor),
  });
  const home = await ground();
  expect([home.light!.x, home.light!.width, home.sidebar]).toEqual([0, page.viewportSize()!.width, "rgba(0, 0, 0, 0)"]);
  await readsOnTheGround(page, sidebar(page), "the sidebar on the ground");
  // Another place: both are back in the sidebar, and the ground stays as it is.
  await places.getByRole("link", { name: "Machines" }).click();
  await expect(tree).toBeVisible();
  await expect(count).toBeVisible();
  expect(await ground()).toEqual(home);
  await places.getByRole("link", { name: "Home" }).click();
  await expect(tree).toBeHidden();
  expect(await ground()).toEqual(home);
});

test("laptop: a session active since the last tick of the page's clock was active just now, not in a moment", async ({ page, mock }) => {
  await openSignedIn(page, mock);
  const link = page.locator('[data-slot="home-recent"] [data-slot="session-row"]').filter({ hasText: "Long refactor" });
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
    await expect(sessionLinks(page)).toHaveCount(6);
    // The titles (the open session's row has its own background) and the words beside them, the projects, the folders'
    // names, the line of an empty folder, the heading and the machine that is away.
    const small = sidebar(page).locator(
      ["session-title", "project", "folder-name", "none", "group-label", "away"].map((name) => `[data-slot="sidebar-${name}"]`).join(", ") + ', [data-slot="sidebar-session"] [data-slot="badge"]',
    );
    await expect(small).toHaveCount(6 + 5 + 2 + 1 + 1 + 1 + 6);
    // Asked again while a word still fades over to the other theme's colors.
    await expect.poll(async () => Math.min(...(await contrast(small))), { message: `${scheme} sidebar text` }).toBeGreaterThanOrEqual(4.5);
  }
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
  // It comes in from the right: measured once it stands still, at the window's right edge.
  await expect.poll(async () => Math.round(await panel(page).evaluate((el) => el.getBoundingClientRect().right))).toBe(1440);
  const chatBox = (await page.locator('[data-slot="session-screen"]').boundingBox())!;
  const panelBox = (await panel(page).boundingBox())!;
  expect(panelBox.x).toBeGreaterThanOrEqual(chatBox.x + chatBox.width - 1);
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
  // The panel links to the editor and to the whole file screen (versions, rename, delete).
  await expect(panel(page).getByRole("link", { name: "Edit" })).toHaveAttribute("href", `#/edit/${NS}?path=docs%2Fhello.txt`);
  await panel(page).getByRole("link", { name: "Open in Files" }).click();
  await expect(panel(page)).toHaveCount(0);
  await expect(main.getByRole("button", { name: "Download" })).toBeVisible();
  await expect(main.getByRole("link", { name: "Versions" })).toBeVisible();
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
  for (const text of ["Yes, and don't ask again for go test commands", "No", "Yes"]) {
    await page.keyboard.press("Shift+Tab");
    const f = await focused();
    expect(f.text).toBe(text);
    expect(f.ring).not.toBe("none");
  }
  // Enter on a focused session link opens it.
  await sessionLinks(page).filter({ hasText: "Push the release branch" }).focus();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("main").getByRole("heading", { level: 1 })).toHaveText("Push the release branch");
  await page.goBack();
  // Motion: the working line's gold runs along it, and when the sidebar folds the page glides to its new place, by a
  // transform alone. With reduced motion neither does.
  const dot = workingLine(page).locator("span.absolute");
  const screen = page.locator('[data-slot="app-main"] > [data-slot="screen"]');
  const moves = () => screen.evaluate((el) => el.getAnimations().length);
  /** Folds or unfolds the sidebar: the ways the page beside it goes then, each from and to. */
  const fold = () =>
    screen.evaluate((el) => {
      document.querySelector<HTMLElement>('[data-slot="sidebar-trigger"]')!.click();
      return el.getAnimations().map((a) => (a.effect as KeyframeEffect).getKeyframes().map((k) => parseFloat(String(k.translate))));
    });
  const side = async () => (await page.locator('[data-slot="sidebar-container"]').boundingBox())!.width;
  await expect(workingLine(page)).toHaveText("Claude is waiting for you");
  expect(await dot.evaluate((el) => getComputedStyle(el).animationName)).not.toBe("none");
  // The page stands in the middle of its room: it goes half as far as the sidebar.
  expect(await fold()).toEqual([[112, 0]]);
  expect(await side()).toBe(64);
  await expect.poll(moves).toBe(0);
  await page.emulateMedia({ reducedMotion: "reduce" });
  expect(await dot.evaluate((el) => getComputedStyle(el).animationName)).toBe("none");
  expect(await fold()).toEqual([]);
  await expect.poll(side).toBe(288);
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
  await expect(sessionLinks(page)).toHaveCount(6);
  await sidebar(page).getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Home" }).click();
  await page.locator('[data-slot="home-recent"]').getByRole("link", { name: "Long refactor" }).click();
  await expect(page.getByRole("main").getByRole("heading", { level: 1 })).toHaveText("Long refactor");
  await expect(page.getByText("Step 450 of the long refactor.")).toBeVisible();
  await sidebar(page).getByRole("link", { name: "Settings" }).click();
  await expect(page.getByRole("main").getByRole("button", { name: "Sign out" })).toBeVisible();
  // The failed screen is tried afresh when it is opened again, and fails again while the cause is there.
  await sessionLinks(page).filter({ hasText: "Add rate limiting to the API" }).click();
  await expect(page.locator('[data-slot="screen-error"]')).toBeVisible();
  await sessionLinks(page).filter({ hasText: "Push the release branch" }).click();
  await mock.patchSession(S_DEMO, { queue: [] });
  await sessionLinks(page).filter({ hasText: "Add rate limiting to the API" }).click();
  await expect(permission(page)).toBeVisible();
});

test("laptop: a screen whose code broke off on its way comes by itself", async ({ page, mock }) => {
  await brokenDownload(page, mock);
});

test.describe("tablet", () => {
  test.use({ viewport: { width: 900, height: 1100 } });

  test("the sidebar is a strip of icons that opens on demand, and a file lies over the chat", async ({ page, mock }) => {
    await mock.demo();
    await openSignedIn(page, mock, chat(S_DEMO));
    await expect(sidebar(page)).toHaveAttribute("data-state", "collapsed");
    await expect(sessionLinks(page).first()).toBeHidden();
    expect((await sidebar(page).locator('[data-slot="sidebar-container"]').boundingBox())!.width).toBe(64);
    // The places stay reachable as icons; the sessions are on Home.
    const places = sidebar(page).getByRole("navigation", { name: "Main" });
    await places.getByRole("link", { name: "Home" }).click();
    await expect(page.getByRole("main").locator('[data-slot="home-needs"]')).toContainText("Needs you · 9");
    await expect(page.getByRole("main").locator('[data-slot="session-row"]')).toHaveCount(1);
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
    await expect(sessionLinks(page)).toHaveCount(6);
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
      ["home", "/#/", "Needs you"],
      ["projects", "/#/projects", "All of Projects"],
      ["machines", "/#/machines", "Your hub"],
      ["hub", "/#/machines/hub", "Keep file history"],
      ["settings", "/#/settings", "Sign out"],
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
