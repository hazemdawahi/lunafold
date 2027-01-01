import type { Page } from "@playwright/test";
import { expect, firstScreen, leaveApp, openSignedIn, unlock, unlockOf, type MockClient } from "./fixtures.ts";
import { inPlace } from "./home-cases.ts";
import { keyboardReachesAll, named, noSidewaysScroll, readable, shot, type Size } from "./look.ts";
import { COMPUTER, HUB, machineRow, save } from "./machines-cases.ts";

// A hub that has no room for all his work (src/state/hubRoom.ts): Home's card with its two buttons, the lines of the hub's
// page and the storage limit, in cases that hold at phone size (storage.spec.ts) and beside the sidebar
// (storage.laptop.spec.ts).

const GB = 1e9;
const WAITS = { bytes: 4.7 * GB, files: 41_200, for: "room", deviceId: COMPUTER, names: ["video", "shop/site"], more: 3 };
/** 3 GB of the 3.5 GB that a hub without a bucket has, and older work that waits. */
const FULL = { kind: "do", usedBytes: 3 * GB, waiting: WAITS };
const OWN = { storageBudgetBytes: 3.5 * GB };
const COMMAND = "npx lunafold --storage r2";

const card = (page: Page) => page.locator('[data-slot="storage-card"]');
const add = (page: Page) => card(page).getByRole("button", { name: /^Add storage/ });
const keep = (page: Page) => card(page).getByRole("button", { name: /^Keep it on my machines/ });
const lines = (page: Page) => page.locator('[data-slot="hub-room"]');
const toasts = (page: Page) => page.locator('[data-slot="toast"]');
const saved = async (mock: MockClient) => (await mock.log()).filter((r) => r.method === "PATCH" && r.path === "/v1/settings").map((r) => r.body);

/** Home on a calm day, with a hub that has this storage. */
async function home(page: Page, mock: MockClient, storage: Record<string, unknown> | null = FULL, settings: Record<string, unknown> = OWN): Promise<void> {
  await mock.home("quiet");
  await mock.storage(storage, settings);
  await openSignedIn(page, mock);
  await expect(page.getByRole("heading", { level: 1, name: "My workspace" })).toBeVisible();
}

/** The card says what waits, and what each button means. It is no need of its own: the count stays. */
export async function theCard(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await home(page, mock);
  await expect(card(page).getByRole("heading", { level: 2 })).toHaveText("Not all your work fits in the hub");
  await expect(card(page)).toContainText("4.7 GB of your work needs a place.");
  await expect(card(page)).toContainText("Waiting: video, shop/site and 3 more. Your hub holds 3 GB of 3.5 GB.");
  await expect(add(page)).toHaveText("Add storageCloudflare's R2, free up to 10 GB. One form with a payment method.");
  await expect(keep(page)).toHaveText("Keep it on my machinesFree. Only Studio MacBook has it, so a lost Studio MacBook loses it.");
  await expect(card(page).getByRole("button")).toHaveCount(2);
  await expect(page.locator('[data-slot="home-needs"], [data-part="needs"]')).toHaveCount(0);
  // Nothing is counted: Home's tab has its name alone, and without tabs no line asks him for something.
  if (mock.ourSessions) await expect(page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Home", exact: true })).toBeVisible();
  else await expect(page.locator('[data-slot="workspace-state"]')).not.toHaveAttribute("data-tone", "person");
  await inPlace(page);
  await named(card(page));
  await readable(page, card(page), "the storage card");
  await keyboardReachesAll(page, card(page), browserName);
  await noSidewaysScroll(page);
  // A phone's finger has 44 px of each.
  for (const b of [add(page), keep(page)]) expect((await b.boundingBox())!.height).toBeGreaterThanOrEqual(44);
}

/** "Add storage" shows the line for the computer that set the hub up, and changes nothing by itself. It goes when the storage is there. */
export async function addsStorage(page: Page, mock: MockClient): Promise<void> {
  await home(page, mock);
  await add(page).click();
  const sheet = page.getByRole("dialog", { name: "Add storage" });
  await expect(sheet).toContainText("On Studio MacBook");
  await expect(sheet).toContainText("They cannot move back.");
  await expect(sheet.getByRole("group", { name: "Add storage: command" })).toHaveText(COMMAND);
  await expect(sheet.getByRole("button", { name: `Copy ${COMMAND}` })).toBeVisible();
  await readable(page, sheet, "the sheet that adds storage");
  await noSidewaysScroll(page);
  await sheet.getByRole("button", { name: "Close" }).click();
  await expect(sheet).toHaveCount(0);
  await expect(card(page)).toBeVisible();
  expect(await saved(mock)).toEqual([]);

  await add(page).click();
  await expect(sheet).toBeVisible();
  // He has run the line: the hub has both now, and moves.
  await mock.storage({ kind: "r2", own: true, usedBytes: 3 * GB, waiting: WAITS, move: { copiedBytes: 0, totalBytes: 3 * GB } });
  await expect(sheet).toHaveCount(0);
  await expect(card(page)).toHaveCount(0);
  await expect(toasts(page)).toHaveText("Storage added. Your files move there by themselves.");
}

/** One tap and no unlock: the card is gone before a slow hub has answered, whatever it says meanwhile, and stays gone. */
export async function keepsItWithOneTap(page: Page, mock: MockClient): Promise<void> {
  await home(page, mock);
  await mock.delay(4000, { method: "PATCH", path: "/v1/settings" });
  await keep(page).click();
  await expect(card(page)).toHaveCount(0, { timeout: 2500 });
  // The hub's word from before it has the answer.
  await mock.storage({ ...FULL, waiting: { ...WAITS, files: 41_201 } });
  await expect(card(page)).toHaveCount(0);
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect.poll(() => saved(mock)).toEqual([{ olderWork: "machines" }]);
  await expect.poll(async () => page.evaluate(async () => ((await (await fetch("/v1/settings")).json()) as { olderWork?: string }).olderWork)).toBe("machines");
  await expect(toasts(page)).toHaveCount(0);

  await leaveApp(page);
  await page.goto("/");
  await expect(firstScreen(page, mock)).toBeVisible();
  await expect(card(page)).toHaveCount(0);
  // The hub's page has it, with the way to change his mind.
  await page.goto(HUB);
  await expect(lines(page)).toContainText("What has no room here stays on your machines.");
  await lines(page).getByRole("button", { name: "Add storage" }).click();
  await expect(page.getByRole("dialog", { name: "Add storage" })).toContainText(COMMAND);
}

/** A hub that does not take it: the card is back, one line says so, and the next tap works. */
export async function comesBack(page: Page, mock: MockClient): Promise<void> {
  await home(page, mock);
  await mock.fail({ method: "PATCH", path: "/v1/settings", status: 503, code: "unavailable", times: 1 });
  await keep(page).click();
  await expect(toasts(page)).toHaveText(/^Not saved\. /);
  await expect(keep(page)).toBeVisible();
  await keep(page).click();
  await expect(card(page)).toHaveCount(0);
  await expect.poll(() => saved(mock)).toHaveLength(2);
}

/** Two tabs: what is answered in one is answered in the other. */
export async function twoTabs(page: Page, mock: MockClient): Promise<void> {
  await home(page, mock);
  const other = await page.context().newPage();
  await other.goto("/");
  await expect(card(other)).toBeVisible();
  await keep(page).click();
  await expect(card(page)).toHaveCount(0);
  await expect(card(other)).toHaveCount(0);
  await other.close();
}

/** With the keyboard the focus goes on at the top of Home, not at the start of the page. */
export async function keepsTheFocus(page: Page, mock: MockClient): Promise<void> {
  await home(page, mock);
  await keep(page).focus();
  // Its first moment takes no pointer; a key is meant.
  await page.keyboard.press("Enter");
  await expect(card(page)).toHaveCount(0);
  await expect(page.getByRole("heading", { level: 1, name: "My workspace" })).toBeFocused();
}

/** The card is for room alone. What else goes on is a line on the hub's page, or nothing. */
export async function neverForLess(page: Page, mock: MockClient): Promise<void> {
  await home(page, mock);
  await expect(card(page)).toBeVisible();
  const quiet: Array<[string, Record<string, unknown> | null, string | RegExp | null]> = [
    ["an older hub", null, null],
    ["a small hub", { kind: "do", usedBytes: 0.8 * GB }, null],
    ["a used-up day", { kind: "do", usedBytes: 1 * GB, waiting: { ...WAITS, bytes: 1.2 * GB, for: "day", until: Date.now() + 3_600_000 } }, /1\.2 GB more goes up (tomorrow )?at /],
    ["a move", { kind: "r2", own: true, usedBytes: 3.5 * GB, waiting: WAITS, move: { copiedBytes: 1.2 * GB, totalBytes: 3.4 * GB } }, "Moving to your new storage: 1.2 of 3.4 GB."],
  ];
  for (const [name, storage, line] of quiet) {
    await page.goto("/#/");
    await mock.storage(FULL);
    await expect(card(page), name).toBeVisible();
    await mock.storage(storage);
    await expect(card(page), name).toHaveCount(0);
    await page.goto(HUB);
    await expect(page.locator('[data-slot="hub-page"]').getByLabel("Storage limit"), name).toBeVisible();
    if (line === null) await expect(lines(page), name).toHaveCount(0);
    else {
      await expect(lines(page), name).toContainText(line);
      await readable(page, lines(page), name);
    }
    await expect(page.locator('[data-slot="hub-page"] [data-slot="warning"]'), name).toHaveCount(0);
    await noSidewaysScroll(page);
  }
}

/** Near the edge, with nothing that waits: the same two buttons. A full bucket asks for a higher limit instead. */
export async function almostFullAndRaise(page: Page, mock: MockClient): Promise<void> {
  await home(page, mock, { kind: "do", usedBytes: 3.2 * GB, historyFrom: Date.now() - 86_400_000 });
  await expect(card(page).getByRole("heading", { level: 2 })).toHaveText("Your hub is almost full");
  await expect(add(page)).toBeVisible();
  await expect(keep(page)).toHaveText("Keep it on my machinesFree. Only your machines have it, so a lost machine loses it.");
  await mock.storage({ kind: "r2", usedBytes: 9 * GB, waiting: WAITS }, { storageBudgetBytes: 9 * GB });
  await expect(add(page)).toHaveCount(0);
  await card(page).getByRole("button", { name: /^Raise the storage limit/ }).click();
  await expect(page.locator('[data-slot="hub-page"]').getByLabel("Storage limit")).toHaveValue("9");
  await expect(lines(page)).toContainText("4.7 GB of your work needs a place. A higher storage limit brings it in.");
}

/** Nothing goes up any more, not even today's work: he is asked again though he keeps the rest on his machines, and only what helps is there. */
export async function fullToTheEnd(page: Page, mock: MockClient): Promise<void> {
  await home(page, mock, FULL, { ...OWN, olderWork: "machines" });
  await expect(firstScreen(page, mock)).toBeVisible();
  await expect(card(page)).toHaveCount(0);
  await mock.storage({ ...FULL, usedBytes: 3.5 * GB, full: true });
  await expect(card(page).getByRole("heading", { level: 2 })).toHaveText("Your hub is full");
  await expect(card(page)).toContainText("New work stays on your machines until it has room.");
  await expect(card(page).getByRole("button")).toHaveCount(1);
  await readable(page, card(page), "the card of a full hub");
  await add(page).click();
  await expect(page.getByRole("dialog", { name: "Add storage" })).toContainText(COMMAND);
  await page.getByRole("dialog").getByRole("button", { name: "Close" }).click();
  await page.goto(HUB);
  await expect(lines(page)).toContainText("Your hub is full. New work stays on your machines.");
  await expect(lines(page).getByRole("button", { name: "Add storage" })).toBeVisible();
}

/** A bucket that refuses needs the owner: his payment is his to look at. */
export async function refuses(page: Page, mock: MockClient): Promise<void> {
  await mock.warnings(["cleanup_failing"]);
  await openSignedIn(page, mock, HUB);
  await expect(page.locator('[data-slot="hub-page"] [data-slot="warning"]')).toContainText("Your hub's cleanup keeps failing.");
  await mock.storage({ kind: "r2", own: true, usedBytes: 3.4 * GB });
  await expect(page.locator('[data-slot="hub-page"] [data-slot="warning"]')).toHaveCount(0);
  await page.goto("/#/needs");
  const need = page.locator('[data-slot="need-warning"]');
  await expect(need).toContainText("Cloudflare's storage does not answer");
  const link = need.getByRole("link", { name: "Open Cloudflare's billing page" });
  if ((await link.count()) === 0) await need.getByRole("button", { name: /Cloudflare's storage does not answer/ }).click();
  await expect(need).toContainText("Your newest work goes on.");
  await expect(link).toHaveAttribute("href", "https://dash.cloudflare.com/?to=/:account/billing");
  await expect(link).toHaveAttribute("target", "_blank");
}

/** The limit goes as far as the storage does; past the free part of R2 it says the price and asks for the unlock. */
export async function theLimit(page: Page, mock: MockClient): Promise<void> {
  await mock.storage({ kind: "do", usedBytes: 1.2 * GB }, OWN);
  await openSignedIn(page, mock, HUB);
  const limit = page.getByLabel("Storage limit");
  await expect(page.locator('[data-slot="hub-card"]')).toContainText("1.2 GB of 3.5 GB");
  await expect(limit).toHaveValue("3.5");
  await limit.fill("9");
  await expect(page.locator('[data-slot="hub-page"]')).toContainText("Allowed: 2–3.5 GB.");
  await expect(save(page)).toBeDisabled();
  await page.getByRole("button", { name: "Discard changes" }).click();

  await mock.storage({ kind: "r2", usedBytes: 1.2 * GB }, { storageBudgetBytes: 9 * GB });
  await expect(limit).toHaveValue("9");
  await expect(limit).toHaveAccessibleDescription(/^When it is full, the rest waits on your machines\./);
  await limit.fill("20");
  await expect(limit).toHaveAccessibleDescription(/^R2 is free up to 10 GB\. After that, 1 GB more costs \$0\.0185 a month\./);
  await expect(page.locator('[data-slot="settings-actions"]')).toContainText(`Asks for ${await unlockOf(page)}.`);
  expect(await saved(mock)).toEqual([]);
  await unlock(page, () => save(page).click());
  await expect.poll(async () => (await saved(mock)).at(-1)).toEqual({ storageBudgetBytes: 20 * GB });
  await page.goto("/#/machines");
  await expect(machineRow(page, "Your hub")).toContainText("1.2 GB of 20 GB");
}

/** Pictures of what he sees, in light and dark. */
export async function pictures(page: Page, mock: MockClient, size: Size): Promise<void> {
  await home(page, mock);
  for (const colorScheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme, reducedMotion: "reduce" });
    const at = `${size.width}-${colorScheme}`;
    await mock.storage(FULL, OWN);
    await page.goto("/#/");
    await expect(card(page)).toBeVisible();
    await page.locator('[data-slot="page-scroll"]').evaluate((el) => el.scrollTo(0, 0));
    await shot(page, `storage-card-${at}`);
    await add(page).click();
    await expect(page.getByRole("dialog", { name: "Add storage" })).toBeVisible();
    await shot(page, `storage-sheet-${at}`);
    await page.getByRole("dialog").getByRole("button", { name: "Close" }).click();
    await page.goto(HUB);
    await expect(lines(page)).toBeVisible();
    await shot(page, `storage-hub-waits-${at}`);
    await mock.storage({ kind: "r2", own: true, usedBytes: 3.5 * GB, historyFrom: Date.now() - 5 * 86_400_000, move: { copiedBytes: 1.2 * GB, totalBytes: 3.4 * GB } }, { storageBudgetBytes: 9 * GB });
    await expect(lines(page)).toContainText("Moving");
    await shot(page, `storage-hub-move-${at}`);
  }
}
