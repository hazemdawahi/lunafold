import type { Locator, Page } from "@playwright/test";
import { folder, row } from "./files-cases.ts";
import { expect, leaveApp, openSignedIn, type MockClient } from "./fixtures.ts";
import { machineRow, SERVER, watchMoves } from "./machines-cases.ts";
import { SCENE } from "./mock/home.ts";
import { NS, S_MAIN } from "./mock/ids.ts";
import { pngOf } from "./session-cases.ts";
import { chat, messages } from "./shell-cases.ts";

// The page stays calm (contracts/DECISIONS.md D-411, D-412): what the owner waits for comes first, what he looks at keeps
// its place, and what takes a new place is seen to go there. Cases that hold at more than one size: calm.spec.ts runs them
// in both phone browsers, calm.laptop.spec.ts at 1440x900.

/** The files that the page asked for since it opened: when each was asked for, and when it was there. */
const asked = (page: Page) =>
  page.evaluate(() =>
    (performance.getEntriesByType("resource") as PerformanceResourceTiming[]).map((e) => ({ path: new URL(e.name).pathname, from: e.startTime, to: e.responseEnd })),
  );

/**
 * Who the owner is, his machines and his sessions are asked for together, then the words of the first question. (A page that
 * kept nothing of last time asks who is there first.) The code of the screens that he may open next comes after those: with
 * a slow hub it would take their place on the line.
 */
export async function theListsComeFirst(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  await expect(page.locator('[data-slot="need-card"]').first()).toBeVisible();
  for (const start of ["the first time", "again"] as const) {
    await leaveApp(page);
    if (start === "the first time") await page.evaluate(() => localStorage.clear());
    await mock.delay(700);
    await page.goto("/");
    // The whole start is over once the last of the later screens is there.
    const later = ["session", "projects", "machines", "files", "more", "newSession"];
    await expect.poll(async () => (await asked(page)).filter((a) => later.some((name) => a.path.startsWith(`/assets/${name}-`) && a.path.endsWith(".js"))).length, { timeout: 15_000 }).toBe(later.length);
    await mock.delay(0);
    const all = await asked(page);
    const one = (path: string) => all.find((a) => a.path === path)!;
    const lists = ["/v1/status", "/v1/sessions"].map(one);
    // None of them waits for another.
    const together = start === "again" ? [one("/v1/auth/me"), ...lists] : lists;
    expect(Math.max(...together.map((a) => a.from)), start).toBeLessThan(Math.min(...together.map((a) => a.to)));
    const words = one(`/v1/sessions/${SCENE.search}`);
    expect(words.from, start).toBeGreaterThanOrEqual(Math.max(...lists.map((a) => a.to)));
    const early = all.filter((a) => later.some((name) => a.path.startsWith(`/assets/${name}-`)) && a.from < words.to);
    expect(early, start).toEqual([]);
  }
}

/** A folder of 300 files: only the rows around the window are drawn, and the way back finds the place the reader had. */
export async function aLongFolder(page: Page, mock: MockClient): Promise<void> {
  const names = Array.from({ length: 300 }, (_, i) => `part-${String(i + 1).padStart(3, "0")}.ts`);
  await Promise.all(names.map((name) => mock.remoteWrite(NS, `shop/many/${name}`, "export {};\n")));
  await openSignedIn(page, mock, folder("shop/many"));
  const rows = page.locator('a[data-slot="file-row"]');
  await expect(rows).toHaveCount(300);
  // All are there for a search in the page and for a screen reader; what is out of sight costs no drawing.
  const drawn = () => rows.evaluateAll((els) => els.filter((el) => el.firstElementChild!.checkVisibility({ contentVisibilityAuto: true })).length);
  await expect.poll(drawn).toBeGreaterThan(10);
  expect(await drawn()).toBeLessThan(200);
  const deep = row(page, "part-240.ts");
  await deep.evaluate((el) => el.scrollIntoView({ block: "center" }));
  await expect(deep).toBeInViewport();
  const top = async () => Math.round((await deep.boundingBox())!.y);
  const before = await top();
  await page.goto("/#/machines");
  await expect(page.locator('[data-slot="machines-screen"]')).toBeVisible();
  await page.goBack();
  await expect(deep).toBeInViewport();
  await expect.poll(async () => Math.abs((await top()) - before)).toBeLessThanOrEqual(2);
}

/**
 * On a laptop a file comes in from the right beside its folder, and the folder's columns are seen to go to the room that
 * is left, and back when the file closes. With less motion all of it is there at once.
 */
export async function theFolderMakesRoom(page: Page, mock: MockClient): Promise<void> {
  const moved = await watchMoves(page);
  await openSignedIn(page, mock, folder("docs"));
  await expect(row(page, "hello.txt")).toBeVisible();
  const panel = page.locator('[data-slot="doc-panel"]');
  const start = (await moved()).length;
  await row(page, "hello.txt").click();
  await expect(panel).toHaveAttribute("data-mode", "beside");
  expect(await panel.evaluate((el) => getComputedStyle(el).animationName)).not.toBe("none");
  expect((await moved()).slice(start)).toContain("page-column");
  const open = (await moved()).length;
  await panel.getByRole("link", { name: "Close" }).click();
  await expect(panel).toHaveCount(0);
  await expect.poll(async () => (await moved()).slice(open)).toContain("page-column");

  await page.emulateMedia({ reducedMotion: "reduce" });
  const all = (await moved()).length;
  await row(page, "hello.txt").click();
  await expect(panel).toHaveAttribute("data-mode", "beside");
  await expect(panel.locator('[data-slot="text-view"]')).toHaveText("hello world");
  expect((await moved()).slice(all)).toEqual([]);
}

/** Where the top of `selector` stands from now on, frame by frame, each new place once, and -1 while it is gone. */
async function placesOf(page: Page, selector: string): Promise<() => Promise<number[]>> {
  const tops = await page.evaluateHandle((what) => {
    const tops: number[] = [];
    const look = () => {
      const el = document.querySelector(what);
      const top = el ? Math.round(el.getBoundingClientRect().top) : -1;
      if (top !== tops.at(-1)) tops.push(top);
      requestAnimationFrame(look);
    };
    look();
    return tops;
  }, selector);
  return () => tops.jsonValue();
}

/**
 * From a project to its files and back its two tabs stay at their place, in every frame: also while the code of Files is on
 * its way. Once that is there, no page stands in for another.
 */
export async function theTabsOfAProject(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  let bring = () => {};
  const held = new Promise<void>((done) => (bring = done));
  await page.route(/\/assets\/files-[^/]+\.js$/, (route) => held.then(() => route.continue()));
  await openSignedIn(page, mock, `/#/p/${NS}?root=shop`);
  const sessions = page.locator('[data-slot="project-screen"] [data-slot="session-row"]');
  const files = page.locator('[data-slot="files-screen"] a[data-slot="file-row"]');
  const tabs = page.locator('[data-slot="project-tabs"]');
  const standIn = '[data-slot="screen-waiting"]';
  await expect(sessions.first()).toBeVisible();
  const places = await placesOf(page, '[data-slot="project-tabs"]');
  await tabs.getByRole("link", { name: "Files" }).click();
  await expect(page.locator(standIn)).toBeVisible();
  await expect(tabs.locator('[aria-current="page"]')).toHaveText("Files");
  bring();
  await expect(files.first()).toBeVisible();
  const between = await placesOf(page, standIn);
  await tabs.getByRole("link", { name: "Sessions" }).click();
  await expect(sessions.first()).toBeVisible();
  await tabs.getByRole("link", { name: "Files" }).click();
  await expect(files.first()).toBeVisible();
  expect(await between()).toEqual([-1]);
  expect(await places()).toHaveLength(1);
}

/**
 * A server that stops keeps its page as it is: "Stop" stays until "Start" takes its place, and nothing under it moves. A no
 * to the question leaves the keyboard on "Stop", in the list as well.
 */
export async function aServerStopsInPlace(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, "/#/machines");
  const question = page.getByRole("alertdialog", { name: "Stop build-box?" });
  const no = async (stop: Locator) => {
    // A page that has just opened takes no answer for a moment.
    await expect(stop).not.toHaveCSS("pointer-events", "none");
    await stop.focus();
    await page.keyboard.press("Enter");
    await question.getByRole("button", { name: "Cancel" }).click();
    await expect(question).toHaveCount(0);
    await expect(stop).toBeFocused();
  };
  await no(machineRow(page, "build-box").getByRole("button", { name: "Stop build-box" }));

  await page.goto(`/#/machines/${SERVER}`);
  const there = page.locator('[data-slot="machine-page"]');
  const stop = there.getByRole("button", { name: "Stop", exact: true });
  await no(stop);
  const places = await placesOf(page, '[data-slot="machine-sessions"]');
  await stop.click();
  await question.getByRole("button", { name: "Stop now" }).click();
  await expect(there.locator('[data-slot="machine-now"]')).toContainText("Stopping");
  // It is off already for the page: the button waits, at its place.
  await expect(stop).toHaveAttribute("aria-busy", "true");
  await expect(there.getByRole("button", { name: "Start", exact: true })).toBeVisible({ timeout: 10_000 });
  expect(await places()).toHaveLength(1);
}

/**
 * On a laptop a session at work moves nothing in the sidebar: the session under the pointer is the one that a click opens.
 * The next time the app opens, what was used last is on top.
 */
export async function theSidebarStandsStill(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, chat(SCENE.checkout));
  const tree = page.locator('[data-slot="sidebar-workspace"]');
  const order = () => tree.locator('[data-slot="sidebar-session"], [data-slot="sidebar-project"]').evaluateAll((els) => els.map((el) => el.getAttribute("href")));
  await expect(tree.locator('[data-slot="sidebar-session"]').first()).toBeVisible();
  const before = await order();
  const last = before.filter((h) => h?.startsWith("#/s/")).at(-1)!.slice("#/s/".length);
  for (const id of [last, SCENE.sync, SCENE.charts, last]) {
    // One sign of life, and a word that shows that the page has it.
    await mock.patchSession(id, { title: `Now ${id.slice(-2)}`, lastActivityAt: Date.now() });
    await expect(tree.getByText(`Now ${id.slice(-2)}`)).toBeVisible();
    expect(await order()).toEqual(before);
  }
  await page.reload();
  await expect(tree.locator('[data-slot="sidebar-session"]').first()).toBeVisible();
  await expect.poll(async () => (await order()).filter((h) => h?.startsWith("#/s/"))[0]).toBe(`#/s/${last}`);
}

/** On a phone a toast stands over a sheet, not on its buttons, and goes back to its place over the tabs when the sheet closes. */
export async function aToastOverASheet(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, chat(S_MAIN));
  const actions = page.getByRole("button", { name: "Session actions" });
  const sheet = page.getByRole("dialog", { name: "Session", exact: true });
  await actions.click();
  await sheet.getByRole("button", { name: "Archive", exact: true }).click();
  const toast = page.locator('[data-slot="toast"]').filter({ hasText: "Archived." });
  await expect(toast).toBeVisible();
  await expect(sheet).toHaveCount(0);
  const bottom = async () => Math.round((await toast.boundingBox())!.y + (await toast.boundingBox())!.height);
  const view = page.viewportSize()!;
  await expect.poll(bottom).toBe(view.height - 88);
  await actions.click();
  await expect(sheet).toBeVisible();
  await expect.poll(async () => (await bottom()) <= (await sheet.boundingBox())!.y).toBe(true);
  expect((await toast.boundingBox())!.y).toBeGreaterThanOrEqual(0);
  await page.keyboard.press("Escape");
  await expect(sheet).toHaveCount(0);
  await expect.poll(bottom).toBe(view.height - 88);
}

/** A picture as it is drawn: how far it stands out of its frame, and whether it is pressed out of its shape. */
const drawn = (img: Locator) =>
  img.evaluate((el: HTMLImageElement) => {
    const frame = el.closest(".picture")!.getBoundingClientRect();
    const at = el.getBoundingClientRect();
    const shape = el.naturalWidth / el.naturalHeight / (at.width / at.height);
    return {
      out: Math.max(0, Math.round(frame.top - at.top), Math.round(at.bottom - frame.bottom), Math.round(at.right - window.innerWidth)),
      pressed: getComputedStyle(el).objectFit !== "cover" && Math.abs(shape - 1) > 0.02,
    };
  });

/** A photo that a phone took upright keeps its shape and lies over no word: in a session's message, and while a session starts with it. */
export async function anUprightPhoto(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, chat(SCENE.checkout));
  await expect(page.getByText("The checkout has three steps")).toBeVisible();
  const photo = { name: "window.png", mimeType: "image/png", buffer: await pngOf(page, 900, 1600) };
  await page.locator('[data-slot="attach-input"]').setInputFiles([photo]);
  await expect(page.locator('[data-slot="attached"][data-state="ready"]')).toHaveCount(1);
  await page.getByRole("button", { name: "Send", exact: true }).click();
  const mine = messages(page).locator('[data-slot="msg-user"]').last().locator("img");
  await expect.poll(() => mine.evaluate((i: HTMLImageElement) => i.complete && i.naturalWidth > 0)).toBe(true);
  await expect.poll(() => drawn(mine)).toEqual({ out: 0, pressed: false });

  await page.goto("/");
  await page.getByRole("button", { name: "New session" }).first().click();
  const room = page.getByRole("dialog", { name: "New session" });
  await room.locator('[data-slot="attach-input"]').setInputFiles([photo]);
  await expect(room.getByRole("img", { name: "window.png" })).toBeVisible();
  await mock.holdStarts();
  await room.getByRole("textbox", { name: "What would you like to build?" }).fill("Make it look like this");
  await room.getByRole("button", { name: "Start", exact: true }).click();
  const first = room.locator('[data-slot="start-message"]').getByRole("img", { name: "window.png" });
  await expect(first).toBeVisible();
  await expect.poll(() => drawn(first)).toEqual({ out: 0, pressed: false });
}

/**
 * What a tap opened gives the focus back to what was tapped. Safari gives a pressed button no focus of its own, so the page
 * remembers it.
 */
export async function theFocusComesBackAfterATap(page: Page, mock: MockClient, finger: boolean): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  for (const { at, button, opens } of [
    { at: "/", button: page.getByRole("button", { name: "New session" }).first(), opens: "New session" },
    { at: "/#/settings/file-apps", button: page.getByRole("button", { name: "Create app password" }), opens: "New app password" },
    { at: "/#/settings/passkeys", button: page.getByRole("button", { name: "Add a passkey", exact: true }), opens: "Add a passkey" },
  ]) {
    await page.goto(at);
    await (finger ? button.tap() : button.click());
    const dialog = page.getByRole("dialog", { name: opens, exact: true });
    await expect(dialog).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
    await expect(button, opens).toBeFocused();
  }
}
