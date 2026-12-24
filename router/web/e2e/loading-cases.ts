import type { Page } from "@playwright/test";
import { expect, leaveApp, openSignedIn, shiftOf, signInButton, signOut, type MockClient } from "./fixtures.ts";
import { SCENE, SECOND_COMPUTER } from "./mock/home.ts";
import { NS, S_DEMO } from "./mock/ids.ts";

// How the page loads (contracts/DECISIONS.md D-412), in cases that hold at more than one size: loading.spec.ts runs
// them in both phone browsers, loading.laptop.spec.ts at 1440x900.

/** The copy of the last look, in this browser. */
const LAST = "lunafold.last";
const lastLook = (page: Page) => page.evaluate((key) => localStorage.getItem(key), LAST);

const main = (page: Page) => page.getByRole("main");
const recent = (page: Page) => main(page).locator('[data-slot="home-recent"] [data-row-link]');
const cards = (page: Page) => main(page).locator('[data-slot="home-needs"] [data-slot="need-card"]').filter({ visible: true });
/** The one count: on the tab of a phone, in the sidebar of a laptop. */
const count = (page: Page) => page.locator('[data-slot="nav-count"]');
const slowLine = (page: Page) => page.locator('[data-slot="slow-line"]');
const offlineLine = (page: Page) => page.locator('[data-slot="offline-line"]');

const seen = (selector: string) => async (page: Page) => expect(page.locator(selector).first()).toBeVisible();

/** Every screen, and what is there once it is loaded. */
export const PLACES: ReadonlyArray<{ name: string; at: string; ready: (page: Page) => Promise<void> }> = [
  { name: "Home", at: "#/", ready: seen('[data-slot="home-screen"] [data-slot="need-card"]') },
  { name: "Needs you", at: "#/needs", ready: seen('[data-slot="guard-card"]') },
  { name: "Projects", at: "#/projects", ready: seen('[data-slot="project-row"]') },
  { name: "a project", at: `#/p/${NS}?root=shop`, ready: seen('[data-slot="project-screen"] [data-slot="session-row"]') },
  { name: "a folder", at: `#/files/${NS}?path=shop`, ready: seen('[data-slot="file-row"]') },
  { name: "a file", at: `#/file/${NS}?path=shop%2FREADME.md`, ready: async (page) => expect(page.getByText("The web shop:")).toBeVisible() },
  { name: "Machines", at: "#/machines", ready: seen('[data-slot="machines-screen"] [data-slot="machine-row"]') },
  { name: "a machine", at: `#/machines/${SECOND_COMPUTER}`, ready: async (page) => expect(page.locator('[data-slot="machine-page"] h1')).toHaveText("MacBook Air") },
  { name: "the hub", at: "#/machines/hub", ready: async (page) => expect(page.getByLabel("Keep file history")).toBeVisible() },
  { name: "Settings", at: "#/settings", ready: async (page) => expect(page.getByRole("button", { name: "Sign out" })).toBeVisible() },
  { name: "Passkeys", at: "#/settings/passkeys", ready: seen('[data-slot="passkeys-screen"] [data-slot="list-row"]') },
  { name: "Signed-in browsers", at: "#/settings/browsers", ready: seen('[data-slot="web-sessions-screen"] [data-slot="list-row"]') },
  { name: "File apps", at: "#/settings/file-apps", ready: seen('[data-slot="app-passwords-screen"] [data-slot="list-row"]') },
  { name: "a session", at: `#/s/${SCENE.search}`, ready: async (page) => expect(page.getByRole("region", { name: "Permission request" })).toBeVisible() },
  // Its box begins with why it does not go on: a line, one with a button, and one with a reason under it.
  ...(["notes", "photos", "upgrade"] as const).map((name) => ({
    name: `a session that waits (${name})`,
    at: `#/s/${SCENE[name]}`,
    ready: async (page: Page) => {
      await expect(page.locator('[data-slot="session-banner"]')).toBeVisible();
      await expect(page.locator('[data-slot="msg-user"]').first()).toBeVisible();
    },
  })),
];

/** The most that a screen may move while it loads: a fifth of the browsers' own mark for a good page. */
const SHIFT_MAX = 0.02;

/**
 * Nothing jumps when it arrives: with every answer of the hub 600 ms late, what stands in for a screen has its shape.
 * Once with nothing kept from last time, once with the copy of the last look. Only Chromium can measure it.
 */
export async function nothingJumps(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  let copy = "";
  const jumped: Record<string, string[]> = {};
  for (const { name, at, ready } of PLACES) {
    for (const start of ["first time", "again"] as const) {
      const shift = await shiftOf(page, async () => {
        await leaveApp(page);
        await page.evaluate(([key, text]) => (text ? localStorage.setItem(key!, text) : localStorage.removeItem(key!)), [LAST, start === "again" ? copy : ""]);
        await mock.delay(600);
        await page.goto(`/${at}`);
        await ready(page);
        // What comes after the screen itself: the words of a request, a file's body, the sidebar's lists.
        await page.waitForTimeout(1500);
        await mock.delay(0);
      });
      if (start === "first time") {
        await expect.poll(() => lastLook(page)).toBeTruthy();
        copy = (await lastLook(page))!;
      }
      if (shift && shift.sum >= SHIFT_MAX) jumped[`${name}, ${start}: ${shift.sum.toFixed(3)}`] = shift.what;
    }
  }
  expect(jumped).toEqual({});
}

/** The hub keeps the page waiting until `release`: its socket too. */
async function holdTheHub(page: Page, mock: MockClient): Promise<{ release: () => void }> {
  let release!: () => void;
  const gate = new Promise<void>((resolve) => (release = resolve));
  await mock.delay(60_000, { path: "/v1/ws/view" });
  await page.route("**/v1/**", async (route) => {
    await gate;
    await route.continue().catch(() => undefined);
  });
  return { release };
}

/** The app opens with what it showed last time before the hub has said a word, and takes the answer in its place. */
export async function opensWithTheLastLook(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  await expect(cards(page).first()).toBeVisible();
  const before = await recent(page).allTextContents();
  expect(before).toContain("Explain the checkout");
  // Seven wait for him, and a file that two machines changed, which the page asks for once it is idle.
  await expect(count(page)).toHaveText("8");
  await expect.poll(async () => (JSON.parse((await lastLook(page)) ?? "{}") as { needs?: number }).needs).toBe(8);

  await leaveApp(page);
  await mock.patchSession(SCENE.checkout, { title: "Explain the new checkout" });
  const hub = await holdTheHub(page, mock);
  // Each number that the count shows from now on: it may not dip and come back.
  await page.addInitScript(() => {
    const seen: string[] = [];
    Object.defineProperty(window, "__counts", { value: seen });
    new MutationObserver(() => {
      const now = document.querySelector('[data-slot="nav-count"]')?.textContent ?? "";
      if (now && now !== seen.at(-1)) seen.push(now);
    }).observe(document, { childList: true, subtree: true, characterData: true });
  });
  await page.goto("/");
  await expect(recent(page)).toHaveText(before);
  await expect(count(page)).toHaveText("8");
  // What needs the owner is not in the copy: only as many cards as there were, with no word and no button in them.
  await expect(main(page).locator('[data-slot="home-needs"] [data-slot="skeleton-region"]')).toBeVisible();
  await expect(cards(page)).toHaveCount(0);
  // A row opens, with its title at once.
  await recent(page).filter({ hasText: "Explain the checkout" }).click();
  await expect(page.locator('main [data-slot="screen-header"] h1')).toHaveText("Explain the checkout");
  await page.goBack();
  await expect(recent(page)).toHaveText(before);

  const copies = page.waitForResponse((r) => new URL(r.url()).pathname === `/v1/ns/${NS}/conflicts`);
  hub.release();
  await expect(cards(page).first()).toBeVisible();
  await expect(recent(page).filter({ hasText: "Explain the new checkout" })).toBeVisible();
  await copies;
  await expect(count(page)).toHaveText("8");
  expect(await page.evaluate(() => (window as unknown as { __counts: string[] }).__counts)).toEqual(["8"]);
}

/** The copy ends with the web session: here, in the browser's other tabs, and when another device has ended it. */
export async function theLastLookEnds(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  await expect(recent(page).first()).toBeVisible();
  await expect.poll(() => lastLook(page)).toBeTruthy();
  const other = await page.context().newPage();
  await other.goto("/#/machines");
  await expect(other.locator('[data-slot="machines-screen"]')).toBeVisible();

  await page.goto("/#/settings");
  await signOut(page);
  await expect(signInButton(page)).toBeVisible();
  expect(await lastLook(page)).toBeNull();
  // The other tab hears of it and shows nothing of the account any more.
  await expect(signInButton(other)).toBeVisible();
  // The next start has nothing to show.
  await page.reload();
  await expect(signInButton(page)).toBeVisible();
  await expect(page.getByText("Explain the checkout")).toHaveCount(0);

  // While the hub cannot be reached a sign-out holds all the same: here and in the other tab, which writes no copy when it
  // is left. The page says that the hub is told later, and tells it as soon as it answers.
  await openSignedIn(page, mock);
  await other.reload();
  await expect(other.locator('[data-slot="machines-screen"]')).toBeVisible();
  await expect.poll(() => lastLook(page)).toBeTruthy();
  await page.goto("/#/settings");
  await mock.offline(true);
  await signOut(page);
  await expect(signInButton(page)).toBeVisible();
  await expect(page.getByText("Signed out here. Your hub could not be reached, so it is told later.")).toHaveCount(1);
  await expect(signInButton(other)).toBeVisible();
  await other.close();
  expect(await lastLook(page)).toBeNull();
  // Opened again while the hub is still away: the page's own files are there, as the service worker keeps them.
  await page.route("**/v1/**", (route) => route.abort());
  await mock.offline(false);
  await page.reload();
  await expect(signInButton(page)).toBeVisible();
  await mock.clearLog();
  await page.unrouteAll();
  await page.reload();
  await expect.poll(async () => (await mock.log()).some((r) => r.method === "POST" && r.path === "/v1/auth/logout")).toBe(true);
  await expect(signInButton(page)).toBeVisible();

  // Signed out from another device while this browser was closed: the copy shows until the hub says so, then it is gone.
  await openSignedIn(page, mock);
  await expect(recent(page).first()).toBeVisible();
  await expect.poll(() => lastLook(page)).toBeTruthy();
  await leaveApp(page);
  await mock.reset();
  await page.goto("/");
  await expect(signInButton(page)).toBeVisible();
  await expect(page.getByText("Explain the checkout")).toHaveCount(0);
  expect(await lastLook(page)).toBeNull();
}

/**
 * What the copy never holds. The owner looks at every screen of a day full of words: a message, a command, the words
 * of a question and of a request, a file's name and text, the paths of a held delete, a warning's details, an error's
 * message, a passkey, a browser. None of them is in this browser afterwards but what the copy is for.
 */
export async function theLastLookHoldsNoWords(page: Page, mock: MockClient): Promise<void> {
  const MARK = "MARKED";
  await mock.home("busy");
  await mock.warnings();
  await mock.remoteWrite(NS, `shop/${MARK}-name.md`, `# ${MARK} text\n`);
  await mock.patchSession(SCENE.upgrade, { errorMessage: `${MARK} error` });
  await mock.patchSession(SCENE.sync, { queue: [{ promptId: "00000000-0000-4000-8000-000000000001", content: [{ type: "text", text: `${MARK} queued` }], createdAt: Date.now() }] });
  await openSignedIn(page, mock);
  for (const { at, ready } of PLACES) {
    await page.goto(`/${at}`);
    await ready(page);
  }
  await page.goto(`/#/files/${NS}?path=shop`);
  await expect(page.locator('a[data-slot="file-row"]', { hasText: MARK })).toBeVisible();
  await page.goto(`/#/s/${SCENE.sync}`);
  await expect(page.getByText(`${MARK} queued`)).toBeVisible();
  await page.getByRole("textbox", { name: "Message" }).fill(`${MARK} draft`);
  // One more change, so that what is written holds all that the page knows now; then the page goes, and writes it.
  await mock.patchSession(SCENE.checkout, { title: "The last change" });
  await expect.poll(async () => (await lastLook(page))?.includes("The last change") ?? false).toBe(true);
  await leaveApp(page);
  const copy = (await lastLook(page))!;
  expect(copy.length).toBeLessThan(100_000);
  // It is what it is for.
  for (const there of ["Speed up the product search", "MacBook Air", "build-box"]) expect(copy).toContain(there);
  const words = [
    MARK,
    "Make it fast and show me the numbers", // a message
    "npm run bench", // a command that waits for the owner
    "Which library should draw the chart", // a question
    "img_0001", // a path of a held delete
    "README.md", // a file
    "claude ended with code 1",
    "iPhone", // a passkey's name
    "Mozilla", // a browser
    "lfs_", // a setup code
  ];
  expect(words.filter((w) => copy.includes(w))).toEqual([]);
}

/** A wait of more than two seconds says what the page waits for; before that nothing does, and then it goes. */
export async function aLongWaitSaysSo(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await mock.signIn(page.context());
  // The start, with nothing kept: the moon alone, then the line under it (index.html, src/styles.css).
  await mock.delay(4000, { path: "/v1/auth/me" });
  await page.goto("/");
  const opening = page.locator('[data-slot="opening"]');
  await expect(opening.locator(".lf-moon")).toBeVisible();
  await expect(opening.getByRole("status")).toBeHidden();
  await expect(opening.getByRole("status")).toBeVisible();
  await expect(opening.getByRole("status")).toHaveText("Reaching your hub…");
  await expect(slowLine(page)).toHaveCount(0);
  await expect(recent(page).first()).toBeVisible();
  await expect(opening).toHaveCount(0);
  await expect(slowLine(page)).toHaveCount(0);

  // A folder that the hub is slow to list: its rows' shape at once, then the line, then the files.
  await mock.delay(4000, { path: `/v1/ns/${NS}/entries` });
  await page.goto(`/#/files/${NS}?path=shop`);
  const folder = page.locator('[data-slot="files-screen"]');
  await expect(folder.locator('[data-slot="skeleton-region"]')).toBeVisible();
  await expect(slowLine(page)).toHaveCount(0);
  await expect(slowLine(page)).toHaveText("Your hub is slow to answer.");
  await expect(folder.locator('a[data-slot="file-row"]').first()).toBeVisible();
  await expect(slowLine(page)).toHaveCount(0);
}

/**
 * The hub goes away while the page is open: one quiet line over what is already there, on every screen, and none when
 * it is back. No banner, no red, and nothing of the page is taken away.
 */
export async function theHubGoesAway(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  await expect(cards(page).first()).toBeVisible();
  // Once it is idle the page has the code of the places (shell/screens.tsx `warm`).
  const has = (part: string) => page.evaluate((p) => performance.getEntriesByType("resource").some((e) => e.name.includes(`/assets/${p}-`)), part);
  for (const part of ["machines", "projects", "more"]) await expect.poll(() => has(part)).toBe(true);
  const before = await recent(page).allTextContents();
  await mock.offline(true);
  await expect(offlineLine(page)).toContainText(/^Offline\. This is how it was at .+\./, { timeout: 15_000 });
  await expect(offlineLine(page)).toHaveCount(1);
  await expect(recent(page)).toHaveText(before);
  await expect(cards(page).first()).toBeVisible();
  await expect(page.getByRole("alert")).toHaveCount(0);
  await expect(page.locator('[data-slot="conn-banner"]')).toHaveCount(0);
  const links = page.getByRole("navigation", { name: "Main" });
  for (const [link, slot] of [["Machines", "machines-screen"], ["Projects", "projects-screen"]] as const) {
    await links.getByRole("link", { name: link }).click();
    await expect(page.locator(`[data-slot="${slot}"]`)).toBeVisible();
    // It is there with the screen, not after another 2 seconds: nothing on the screen moves for it later.
    expect(await offlineLine(page).count(), link).toBe(1);
  }
  // Settings opens too: its code is one tap away on every screen, so it came with the others.
  await page.goto("/#/settings");
  await expect(page.locator('[data-slot="settings-screen"]')).toBeVisible();
  await expect(offlineLine(page)).toHaveCount(1);
  // A screen that this browser has never shown, and has no code of: its shape, the same line, and no failure.
  await page.goto(`/#/edit/${NS}?path=docs%2Fplan.md`);
  await expect(page.locator('[data-slot="screen-waiting"]')).toBeVisible();
  await expect(offlineLine(page)).toHaveCount(1);
  await page.waitForTimeout(2500);
  await expect(page.getByRole("alert")).toHaveCount(0);
  // The hub is back: the line goes and the screen opens, both by themselves.
  await mock.offline(false);
  await expect(offlineLine(page)).toHaveCount(0, { timeout: 20_000 });
  await expect(page.locator(".cm-content")).toContainText("Fix the sync debounce", { timeout: 10_000 });
}

/** What the owner does shows under the finger, before the hub has answered; when the hub refuses, it is put back with one line. */
export async function anActionAnswersAtOnce(page: Page, mock: MockClient): Promise<void> {
  const path = `/v1/sessions/${S_DEMO}`;
  await mock.demo();
  await openSignedIn(page, mock, `/#/s/${S_DEMO}`);
  const title = page.locator('main [data-slot="screen-header"] h1');
  await expect(title).toHaveText("Add rate limiting to the API");
  const patched = () => page.waitForResponse((r) => r.request().method() === "PATCH" && new URL(r.url()).pathname === path);
  const rename = async (to: string) => {
    await page.getByRole("button", { name: "Session actions" }).click();
    await page.getByRole("dialog", { name: "Session", exact: true }).getByRole("button", { name: "Rename" }).click();
    const sheet = page.getByRole("dialog", { name: "Rename this session" });
    await sheet.getByLabel("Title").fill(to);
    await sheet.getByRole("button", { name: "Save" }).click();
    await expect(sheet).toHaveCount(0);
  };
  const notRenamed = page.getByText("Not renamed.");

  await mock.delay(5000, { method: "PATCH", path });
  const slow = patched();
  let answered = false;
  void slow.then(() => (answered = true));
  await rename("Named at once");
  await expect(title).toHaveText("Named at once");
  expect(answered, "before the hub has answered").toBe(false);
  await slow;
  await expect(title).toHaveText("Named at once");

  // The hub refuses: the title from before is back, and one line says what did not happen.
  await mock.delay(1000, { method: "PATCH", path });
  await mock.fail({ method: "PATCH", path, status: 400, code: "invalid_request" });
  await rename("Never kept");
  await expect(title).toHaveText("Never kept");
  await expect(notRenamed).toBeVisible();
  await expect(title).toHaveText("Named at once");
  await expect(notRenamed).toHaveCount(1);
}
