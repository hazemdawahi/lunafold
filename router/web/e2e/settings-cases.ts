import type { Locator, Page } from "@playwright/test";
import { expect, leaveApp, openSignedIn, unlock, unlockOf, type MockClient } from "./fixtures.ts";
import { linesOf, settled } from "./kit-cases.ts";
import { keyboardReachesAll, named, newLook, noSidewaysScroll, readable, sheetFromTheKeyboard } from "./look.ts";
import { holdBack, shapesOf, watchMoves, type OnItsWay } from "./machines-cases.ts";
import { NS } from "./mock/ids.ts";

// Settings and its pages (src/ui/more), in cases that hold at phone size and at laptop size: settings.spec.ts runs them
// at 390x844 in both phone browsers, settings.laptop.spec.ts at 1440x900 and on a tablet, 820x1180.

/** A row of one of the lists: passkeys, browsers, app passwords, opened files. */
export const rows = (page: Page) => page.locator('[data-slot="list-row"]');

/**
 * The files opened in another app, as the Files screen records them in the browser (src/files/records.ts): the list
 * under File apps shows them. The page keeps them from one test to the next, so a test sets all of them: none, or these.
 */
export async function openedInAnotherApp(page: Page, paths: string[]): Promise<void> {
  await page.evaluate(
    ({ ns, paths }) =>
      new Promise<void>((resolve, reject) => {
        const req = indexedDB.open("lunafold", 1);
        req.onupgradeneeded = () => {
          for (const name of ["drafts", "openInApp", "shares"]) if (!req.result.objectStoreNames.contains(name)) req.result.createObjectStore(name);
        };
        req.onerror = () => reject(req.error);
        req.onsuccess = () => {
          const tx = req.result.transaction("openInApp", "readwrite");
          const store = tx.objectStore("openInApp");
          store.clear();
          paths.forEach((path, i) =>
            store.put({ namespace: ns, path, version: 42 + i, contentId: "", name: path.split("/").pop(), openedAt: Date.now() - (3 + i) * 3_600_000, lockId: null }, `${ns}\u0000${path}`),
          );
          tx.oncomplete = () => {
            req.result.close();
            resolve();
          };
          tx.onerror = () => reject(tx.error);
        };
      }),
    { ns: NS, paths },
  );
}

/** Settings and its pages: route, `data-slot` and title. */
export const SETTINGS_SCREENS: ReadonlyArray<{ route: string; slot: string; title: string; ready: (screen: Locator) => Locator }> = [
  { route: "/#/settings", slot: "settings-screen", title: "Settings", ready: (s) => s.getByRole("button", { name: "Sign out" }) },
  { route: "/#/settings/passkeys", slot: "passkeys-screen", title: "Passkeys", ready: (s) => s.locator('[data-slot="list-row"]').first() },
  { route: "/#/settings/browsers", slot: "web-sessions-screen", title: "Signed-in browsers", ready: (s) => s.locator('[data-slot="list-row"]').first() },
  { route: "/#/settings/file-apps", slot: "app-passwords-screen", title: "File apps", ready: (s) => s.locator('[data-slot="list-row"]').first() },
];

/** The two bars of what the next session starts with and the three rows of Settings; one passkey and one browser; what a file app asks for, the button and one password. */
export const SETTINGS_ON_THEIR_WAY = (ourSessions: boolean): readonly OnItsWay[] => [
  { at: "/#/settings", waitsFor: "its code", sure: ourSessions ? 5 : 3 },
  { at: "/#/settings/passkeys", waitsFor: "its code", sure: 1 },
  { at: "/#/settings/passkeys", waitsFor: "the hub", sure: 1 },
  { at: "/#/settings/browsers", waitsFor: "its code", sure: 1 },
  { at: "/#/settings/browsers", waitsFor: "the hub", sure: 1 },
  { at: "/#/settings/file-apps", waitsFor: "its code", sure: 3 },
  { at: "/#/settings/file-apps", waitsFor: "the hub", sure: 4 },
];

/**
 * Settings or a page of it at the window's width: one column, as wide as one reads well. Settings has a row for each of
 * its pages at every width, with what is in it; each page has a back arrow to Settings, and Settings one to Home.
 */
export async function settingsScreen(page: Page, mock: MockClient, which: (typeof SETTINGS_SCREENS)[number], browserName: string): Promise<void> {
  await openSignedIn(page, mock, which.route);
  const screen = page.locator(`[data-slot="${which.slot}"]`);
  await expect(which.ready(screen)).toBeVisible();
  await newLook(page, screen, which.title);
  const back = screen.locator('[data-slot="screen-header"]').getByRole("link", { name: "Back" });
  await expect(back).toBeVisible();
  await expect(back).toHaveAttribute("href", which.slot === "settings-screen" ? "#/" : "#/settings");
  if (which.slot === "settings-screen") {
    const pages = screen.locator('[data-slot="settings-page"]');
    await expect(pages.getByRole("link")).toHaveText(["Passkeys", "Signed-in browsers", "File apps"]);
    await expect(pages.locator('[data-slot="row-line"]')).toHaveText(["iPhone", "Only this one", "Files app"]);
    // What a new session starts with, where a project has none yet.
    const starts = screen.getByRole("group", { name: "What the next session starts with" });
    if (mock.ourSessions) await expect(starts).toContainText("Claude");
    else await expect(starts).toHaveCount(0);
  }
  const room = (await screen.boundingBox())!;
  const scroll = (await screen.locator('[data-slot="page-column"]').boundingBox())!;
  expect(Math.abs(scroll.x + scroll.width / 2 - (room.x + room.width / 2))).toBeLessThanOrEqual(8);
  expect(scroll.width).toBeLessThanOrEqual(760 + 2 * 32);
  await named(screen);
  await readable(page, screen, which.title);
  await keyboardReachesAll(page, screen, browserName);
}

/**
 * A list that takes more than 2 seconds says so under what stands in for it: nothing moves when the line comes, and
 * nothing when it goes and the list is there.
 */
export async function theSlowLineMovesNothing(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/settings");
  const line = page.locator('main [data-slot="slow-line"]');
  for (const [name, path] of [["passkeys", "passkeys"], ["browsers", "web-sessions"], ["file-apps", "app-passwords"]] as const) {
    await leaveApp(page);
    const release = await holdBack(page, new RegExp(`/v1/${path}$`));
    await page.goto(`/#/settings/${name}`);
    await expect(page.locator('main [data-slot="skeleton-region"]').first()).toBeVisible();
    // A slow browser draws the page in parts: what stands is measured once it stays as it is.
    let waiting = await shapesOf(page);
    await expect
      .poll(
        async () => {
          const was = JSON.stringify(waiting);
          waiting = await shapesOf(page);
          return JSON.stringify(waiting) === was;
        },
        { intervals: [150] },
      )
      .toBe(true);
    await expect(line).toHaveText("Your hub is slow to answer.");
    expect(await shapesOf(page), name).toEqual(waiting);
    // It starts where the rows do.
    expect(Math.abs((await line.locator("span").first().boundingBox())!.x - waiting[0]!.x), name).toBeLessThanOrEqual(1);
    await release();
    await expect(line).toHaveCount(0);
    await expect(rows(page).first()).toBeVisible();
    // Up to the first row all of it is where it was.
    const mark = (s: { width: number; height: number }) => s.width === s.height;
    const [before, after] = [waiting, await shapesOf(page)].map((all) => all.slice(0, all.findIndex(mark) + 1).map(({ x, y }) => [Math.round(x), Math.round(y)]));
    expect(after, name).toEqual(before);
  }
}

/**
 * A browser that is signed out leaves the list with the line that says so, and does not wait for the hub's next list. The
 * rows after it and what stands under the list are seen to come up; with less motion they are there at once.
 */
export async function aRowGoes(page: Page, mock: MockClient): Promise<void> {
  const moved = await watchMoves(page);
  for (let i = 0; i < 3; i++) await mock.signIn(page.context());
  await mock.warnings(["security_event"]);
  await openSignedIn(page, mock, "/#/settings/browsers", { stepUp: true });
  await expect(rows(page)).toHaveCount(4);
  await expect(page.locator('[data-slot="recent-changes"]')).toBeVisible();
  const ids = () => rows(page).evaluateAll((els) => els.map((el) => (el as HTMLElement).dataset.part!));
  const before = await ids();
  // The next list never comes.
  await mock.delay(60_000, { method: "GET", path: "/v1/web-sessions" });
  const signOut = async (nth: number) => {
    await rows(page).nth(nth).getByRole("button", { name: /^Sign out / }).click();
    await page.getByRole("alertdialog").getByRole("button", { name: /^Sign it out/ }).click();
    await expect(page.getByRole("alertdialog")).toHaveCount(0);
  };
  await signOut(1);
  await expect.poll(ids).toEqual([before[0], ...before.slice(2)]);
  await expect(page.getByText("Signed out.")).toHaveCount(1);
  await expect.poll(async () => [...new Set(await moved())].sort()).toEqual([...before.slice(2), "under-rows"].sort());
  const seen = await moved();
  await page.emulateMedia({ reducedMotion: "reduce" });
  await signOut(1);
  await expect.poll(ids).toEqual([before[0], before[3]]);
  expect(await moved()).toEqual(seen);
  await mock.delay(0);
}

/** The sheets of the pages of Settings, opened from the keyboard; last the app password shown once. */
export async function settingsSheets(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await openSignedIn(page, mock, "/#/settings/passkeys");
  await sheetFromTheKeyboard(page, rows(page).first().getByRole("button", { name: "Rename iPhone" }), "Rename passkey", browserName);
  await sheetFromTheKeyboard(page, page.getByRole("button", { name: "Add a passkey" }), "Add a passkey", browserName);
  await page.goto("/#/settings/file-apps");
  await expect(rows(page)).toHaveCount(1);
  await sheetFromTheKeyboard(page, page.getByRole("button", { name: "Create app password" }), "New app password", browserName);
  await page.getByRole("button", { name: "Create app password" }).click();
  const sheet = page.getByRole("dialog", { name: "New app password" });
  await sheet.getByPlaceholder("iPhone Owlfiles").fill("Tablet");
  await expect(sheet).toContainText(`Asks for ${await unlockOf(page)}.`);
  await unlock(page, () => sheet.getByRole("button", { name: "Create" }).click());
  const shown = page.getByRole("dialog", { name: "Connect a file app" });
  await settled(shown);
  await named(shown);
  await readable(page, shown, "app password shown once");
  await keyboardReachesAll(page, shown, browserName);
  await noSidewaysScroll(page);
  await shown.getByRole("button", { name: "Done" }).click();
  await expect(shown).toHaveCount(0);
}

/**
 * The main action of Passkeys and of File apps stands in the page, under what it adds to, and says its words at every
 * width: as wide as a phone's column and 44 px high there, as wide as its words on a wider screen.
 */
export async function mainActions(page: Page, mock: MockClient): Promise<void> {
  await mock.signIn(page.context());
  for (const { route, name } of [
    { route: "/#/settings/passkeys", name: "Add a passkey" },
    { route: "/#/settings/file-apps", name: "Create app password" },
  ]) {
    await page.goto(route);
    const main = page.getByRole("main");
    const button = main.getByRole("button", { name, exact: true });
    await expect(button).toHaveCount(1);
    await expect(button.getByText(name, { exact: true })).toBeVisible();
    await expect(main.locator('[data-slot="screen-header"]').getByRole("button")).toHaveCount(0);
    const box = (await button.boundingBox())!;
    const column = (await main.locator('[data-slot="list-row"]').first().boundingBox())!;
    expect(Math.abs(box.x - column.x), `${name}: its left edge and the rows'`).toBeLessThanOrEqual(1);
    if (page.viewportSize()!.width < 640) {
      expect(Math.round(box.width)).toBe(Math.round(column.width));
      expect(Math.round(box.height)).toBeGreaterThanOrEqual(44);
    } else {
      expect(box.width).toBeLessThan(column.width / 2);
    }
    await readable(page, button, name);
  }
}

/**
 * A row of these lists says a day and no time; the question before another browser is signed out says both. There a time
 * has no seconds, and stands on one line with its AM or PM, the narrow phone's too, and with the "at" that Safari says
 * before it. On a phone a row's word stands beside its text, and neither is cut.
 */
export async function datesKeepTheirTime(page: Page, mock: MockClient): Promise<void> {
  await mock.signIn(page.context());
  await openSignedIn(page, mock, "/#/settings/browsers");
  await expect(rows(page)).toHaveCount(2);
  const list = page.getByRole("list", { name: "Signed-in browsers" });
  await expect(list).not.toContainText(/\d:\d\d/);
  await expect(rows(page).first().locator('[data-slot="row-line"]')).toContainText("This browser");
  await expect(rows(page).nth(1).locator('[data-slot="row-line"]')).toContainText(/^Active /);
  for (const row of await rows(page).all()) {
    const [text, word] = [(await row.locator('[data-slot="row-line"]').boundingBox())!, (await row.getByRole("button").boundingBox())!];
    expect(text.x + text.width).toBeLessThanOrEqual(word.x);
    // Not cut: the words are as wide as their room at most.
    expect(await row.locator('[data-slot="row-line"] > span').evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(0);
  }
  await rows(page).nth(1).getByRole("button", { name: /^Sign out / }).click();
  const question = page.getByRole("alertdialog");
  await settled(question);
  await expect(question).not.toContainText(/\d:\d\d:\d\d/);
  const times = await linesOf(question, /(?:at\s)?\d{1,2}:\d\d\s*[AP]M/g);
  expect(times.length).toBeGreaterThanOrEqual(2);
  expect(times).toEqual(times.map(() => 1));
  await page.keyboard.press("Escape");
}

/** A list with nothing in it says what will come there in one quiet line, which reads at 4.5 to 1, light and dark. */
export async function emptyListSaysSo(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/settings/file-apps");
  await openedInAnotherApp(page, []);
  await page.reload();
  const part = page.locator('[data-slot="opened-in-apps"]');
  const hint = part.locator('[data-slot="hint"]');
  await expect(hint).toHaveText("Files you open in another app show up here until you replace them.");
  await expect(part.locator('[data-slot="list-row"]')).toHaveCount(0);
  await readable(page, part, "the empty list's note");
  // The same place has a row for each once there are some, with the way to the file.
  await openedInAnotherApp(page, ["docs/budget.xlsx", "plan.md"]);
  await page.reload();
  await expect(part.locator('[data-slot="list-row"]')).toHaveCount(2);
  await expect(part.getByRole("link", { name: "budget.xlsx" })).toHaveAttribute("href", `#/file/${NS}?path=docs%2Fbudget.xlsx`);
  await part.getByRole("button", { name: "Forget budget.xlsx" }).click();
  await expect(part.locator('[data-slot="list-row"]')).toHaveCount(1);
  await openedInAnotherApp(page, []);
}

/** The keyboard goes from Settings into a page and back to the row it used, at every width. */
export async function backToTheRow(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/settings");
  const settings = page.locator('[data-slot="settings-screen"]');
  for (const { slot, title } of SETTINGS_SCREENS.slice(1)) {
    const link = settings.getByRole("link", { name: title, exact: true });
    await link.focus();
    await page.keyboard.press("Enter");
    const opened = page.locator(`[data-slot="${slot}"]`);
    await expect(opened.locator('[data-slot="list-row"]').first()).toBeVisible();
    await expect(opened.getByRole("heading", { level: 1 })).toBeFocused();
    await opened.getByRole("link", { name: "Back" }).focus();
    await page.keyboard.press("Enter");
    await expect(link).toBeFocused();
  }
}
