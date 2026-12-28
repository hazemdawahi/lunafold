import type { Page } from "@playwright/test";
import { expect, leaveApp, openSignedIn, test } from "./fixtures.ts";
import { contrast } from "./kit-cases.ts";
import { S_DEMO } from "./mock/ids.ts";
import { chat, messages, permission, shot, SHOTS_DIR, workingLine } from "./shell-cases.ts";

// The app shell at phone size: one screen at a time with the three places as tabs at the bottom, and a gear for what
// is set once. shell.laptop.spec.ts has the sidebar layouts; shell.layout.spec.ts has what the one layout keeps when
// the width changes or a document opens; session.spec.ts has what is in a session.

test.use({ ourSessions: true, viewport: { width: 390, height: 844 } });

const tabs = (page: Page) => page.getByRole("navigation", { name: "Main" });
const rows = (page: Page) => page.locator('[data-slot="session-row"]');
const cards = (page: Page) => page.locator('[data-slot="home-needs"] section').filter({ visible: true });

test("phone: one screen at a time with tabs at the bottom; each place's screen inside the shell", async ({ page, mock }) => {
  await openSignedIn(page, mock);
  await expect(page.locator('[data-slot="app-shell"]')).toHaveAttribute("data-layout", "phone");
  await expect(page.locator('[data-slot="sidebar"]')).toHaveCount(0);
  await expect(tabs(page).getByRole("link")).toHaveText([/Home$/, "Projects", "Machines"]);
  await expect(tabs(page).getByRole("link", { name: "Home" })).toHaveAttribute("aria-current", "page");
  // The one count of the app is on Home, and it is the number of what waits there.
  await expect(tabs(page).getByRole("link", { name: "Home, 8 need you" })).toBeVisible();
  await expect(tabs(page).locator('[data-slot="nav-count"]')).toHaveText(["8"]);
  await expect(cards(page)).toHaveCount(3);
  // The screen is the page's main landmark, its top bar included; the tabs are beside it, not in it.
  const main = page.getByRole("main");
  await expect(main).toHaveCount(1);
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("My workspace");
  await expect(main.locator('[data-slot="session-row"]')).toHaveCount(1);
  await expect(main.getByRole("navigation")).toHaveCount(0);
  // Every card and row fits the phone, the longest title too: none is pushed off the edge.
  for (const list of [cards(page), rows(page)]) for (const box of await list.evaluateAll((els) => els.map((el) => el.getBoundingClientRect().right))) expect(box).toBeLessThanOrEqual(390 - 8);
  // The tab bar is the bottom edge of the page.
  const bar = (await tabs(page).boundingBox())!;
  expect(Math.round(bar.y + bar.height)).toBe(844);
  expect(Math.round(bar.width)).toBe(390);
  // Another place: its own top bar, with the tabs under it.
  for (const place of ["Machines", "Projects"]) {
    await tabs(page).getByRole("link", { name: place }).click();
    await expect(main.getByRole("heading", { level: 1 })).toHaveText(place);
    await expect(tabs(page).getByRole("link", { name: place })).toHaveAttribute("aria-current", "page");
  }
  // A folder is a part of its project: the tabs stay.
  await main.locator('[data-slot="space-row"]').first().getByRole("link").click();
  await expect(main.locator('[data-slot="files-screen"]')).toBeVisible();
  await expect(tabs(page).getByRole("link", { name: "Projects" })).toHaveAttribute("aria-current", "page");
  // Settings is behind the gear: a full screen without tabs, and Back returns to where the gear was.
  await tabs(page).getByRole("link", { name: "Machines" }).click();
  await main.getByRole("link", { name: "Settings" }).click();
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("Settings");
  await expect(tabs(page)).toHaveCount(0);
  await page.goBack();
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("Machines");
  // A session is a full screen: no tabs, and Back returns to the list.
  await tabs(page).getByRole("link", { name: "Home" }).click();
  await rows(page).filter({ hasText: "Long refactor" }).click();
  await expect(page.locator('[data-slot="screen-header"]')).toContainText("Long refactor");
  await expect(tabs(page)).toHaveCount(0);
  await page.getByRole("link", { name: "Back" }).click();
  await expect(cards(page)).toHaveCount(3);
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

test("the theme follows the system, and the switch in Settings sets it for the shell and its screens", async ({ page, mock }) => {
  const background = (selector: string) => page.locator(selector).first().evaluate((el) => getComputedStyle(el).backgroundColor);
  const NIGHT = "rgb(11, 8, 24)";
  const LIGHT = "rgb(251, 249, 253)";
  await page.emulateMedia({ colorScheme: "dark" });
  await openSignedIn(page, mock);
  await expect.poll(() => background('[data-slot="app-shell"]')).toBe(NIGHT);
  await page.emulateMedia({ colorScheme: "light" });
  await expect.poll(() => background('[data-slot="app-shell"]')).toBe(LIGHT);
  await page.getByRole("main").getByRole("link", { name: "Settings" }).click();
  const theme = page.getByRole("group", { name: "Theme" });
  // The bar of the browser over the page has the ground's colour, whatever the system has.
  const bar = () => page.evaluate(() => [...document.querySelectorAll<HTMLMetaElement>('meta[name="theme-color"]')].flatMap((m) => (matchMedia(m.media).matches ? [m.content] : [])));
  expect(await bar()).toEqual(["#fbf9fd"]);
  await theme.getByRole("button", { name: "Dark" }).click();
  await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
  await expect.poll(() => background('[data-slot="app-shell"]')).toBe(NIGHT);
  expect(await bar()).toEqual(["#0b0818"]);
  // The screen's top bar, and all around it up to the shell, have no ground of their own: they stand on the shell's.
  const between = await page.locator('main [data-slot="screen-header"]').evaluate((el) => {
    const grounds: string[] = [];
    for (let n: Element = el; n.getAttribute("data-slot") !== "app-shell"; n = n.parentElement!) grounds.push(getComputedStyle(n).backgroundColor);
    return grounds;
  });
  expect(between.length).toBeGreaterThan(3);
  expect(new Set(between)).toEqual(new Set(["rgba(0, 0, 0, 0)"]));
  await theme.getByRole("button", { name: "Light" }).click();
  await expect.poll(() => background('[data-slot="app-shell"]')).toBe(LIGHT);
  // The choice stays after a reload.
  await page.reload();
  await expect(page.locator("html")).toHaveAttribute("data-theme", "light");
  // It is there before any of the app's code, under a system that is dark: the first picture is in it already. That is
  // seen in another tab: a page that is loaded again takes its code from what the browser keeps, and nothing holds it back.
  const tab = await page.context().newPage();
  await tab.emulateMedia({ colorScheme: "dark" });
  let run!: () => void;
  const held = new Promise<void>((resolve) => (run = resolve));
  await tab.route("**/assets/index-*.js", async (route) => {
    await held;
    await route.continue();
  });
  const inTab = (selector: string) => tab.locator(selector).first().evaluate((el) => getComputedStyle(el).backgroundColor);
  await tab.goto(page.url(), { waitUntil: "commit" });
  await expect(tab.locator('[data-slot="opening"]')).toBeVisible();
  await expect.poll(() => inTab("body")).toBe(LIGHT);
  await expect(tab.locator('[data-slot="app-shell"]')).toHaveCount(0);
  run();
  await expect.poll(() => inTab('[data-slot="app-shell"]')).toBe(LIGHT);
});

test("one font stack everywhere: the page, a screen and styles.css's own font variables draw the theme's fonts", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/machines");
  await expect(page.locator('[data-slot="screen-header"]')).toContainText("Machines");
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
      serif: of("--font-serif"),
    };
  });
  // The theme's stack (src/index.css): the page's own font, a font of the device as wide as it while it comes, and more.
  expect(fonts.theme).toMatch(/^"?Instrument Sans"?, "?Sans Wait"?, .*, sans-serif$/);
  expect({ page: fonts.page, shell: fonts.shell, oldScreen: fonts.oldScreen, oldVariable: fonts.oldVariable }).toEqual({ page: fonts.theme, shell: fonts.theme, oldScreen: fonts.theme, oldVariable: fonts.theme });
  expect(fonts.themeMono).toMatch(/^"?JetBrains Mono"?, "?Mono Wait"?, .*, monospace$/);
  expect(fonts.oldMono).toBe(fonts.themeMono);
  // The serif of the one line (src/look.css) waits in the same way.
  expect(fonts.serif).toMatch(/^"?Instrument Serif"?, "?Wait Serif"?, .*, serif$/);
  // Three fonts and no other: the page fetched the ones it shows, from its own origin (security.spec.ts). And each of
  // the three that stand in is one the browser took: a family whose first word is a generic one (serif) is refused by
  // Chromium once the build has taken its quotes off, and then nothing stands in.
  const own = await page.evaluate(() => [...document.fonts].map((f) => [f.family.replaceAll('"', ""), f.status] as const));
  expect([...new Set(own.map(([family]) => family))].sort()).toEqual(["Instrument Sans", "Instrument Serif", "JetBrains Mono", "Mono Wait", "Sans Wait", "Wait Serif"]);
  expect(own).toContainEqual(["Instrument Sans", "loaded"]);
});

test("phone: the count on the tabs reads at 4.5 to 1, light and dark", async ({ page, mock }) => {
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await openSignedIn(page, mock);
    const counts = tabs(page).locator('[data-slot="nav-count"]');
    await expect(counts).toHaveCount(1);
    await expect.poll(async () => Math.min(...(await contrast(counts))), { message: scheme }).toBeGreaterThanOrEqual(4.5);
  }
});

test("screenshots for the owner's approval (phone)", async ({ page, mock, browserName }) => {
  test.skip(SHOTS_DIR === "" || browserName !== "webkit", "LF_SHOTS_DIR=<dir> writes them, from the iPhone (WebKit) project");
  await page.emulateMedia({ colorScheme: "dark" });
  await mock.home("busy");
  await openSignedIn(page, mock);
  await expect(cards(page).first()).toContainText("May I run this command on build-box?");
  await shot(page, "phone-home");
  await leaveApp(page);
  await mock.reset();
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(permission(page)).toBeVisible();
  await expect(workingLine(page)).toHaveText("Claude is waiting for you");
  await shot(page, "phone-chat");
});
