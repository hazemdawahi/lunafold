import type { Page } from "@playwright/test";
import type { DeviceSync } from "../src/contract.ts";
import { expect, leaveApp, openSignedIn, shiftOf, type MockClient } from "./fixtures.ts";
import { homeParts } from "./home-cases.ts";
import { css, noSidewaysScroll, readable } from "./look.ts";
import { COMPUTER, machineRow, SERVER } from "./machines-cases.ts";
import { NS } from "./mock/ids.ts";

// How far a machine's files are (contracts/files-api.md §12): one sentence on its own page, and one quiet line for each
// file that is only there. The hub says it, the page adds nothing. sync.spec.ts runs the cases in both phone browsers,
// sync.laptop.spec.ts at 1440x900.

const MINUTE = 60_000;
const DAY = 24 * 60 * MINUTE;

const says = (patch: Partial<DeviceSync>): { fileSync: DeviceSync } => ({ fileSync: { reportedAt: Date.now(), state: "in_sync", up: 0, down: 0, ...patch } as DeviceSync });
const line = (page: Page) => page.locator('[data-slot="machine-sync"]');
const files = (page: Page) => page.locator('[data-slot="lone-files"]');
const lone = (page: Page) => page.locator('[data-slot="lone-file"]');

const refused = (path: string, patch: object = {}) => ({ spaceId: NS, path, code: "insufficient_storage" as const, since: Date.now() - 60 * MINUTE, ...patch });

/** One file never has two lines, and its name stands once on the page. */
async function namedOnce(page: Page, path: string): Promise<void> {
  expect((await page.getByRole("main").innerText()).split(path).length - 1, path).toBe(1);
}

/** A server falls behind and catches up while the owner looks: each state is one sentence, and it ends in "In sync.". */
export async function fallsBehindAndCatchesUp(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await mock.patchDevice("machine", says({}));
  await openSignedIn(page, mock, `/#/machines/${SERVER}`);
  await expect(line(page)).toHaveText("In sync.");
  await expect(files(page)).toHaveCount(0);
  await mock.patchDevice("machine", says({ state: "moving", down: 212 }));
  await expect(line(page)).toHaveText("Getting 212 files.");
  await mock.patchDevice("machine", says({ state: "behind", down: 1, up: 1 }));
  await expect(line(page)).toHaveText("1 change behind, and 1 file is only there. It catches up when it is back.");
  await noSidewaysScroll(page);
  await readable(page, page.getByRole("main"), "a server that is behind");
  await mock.patchDevice("machine", says({ state: "moving", up: 3, down: 4 }));
  await expect(line(page)).toHaveText("Sending 3 files, getting 4.");
  await mock.patchDevice("machine", says({}));
  await expect(line(page)).toHaveText("In sync.");
  // An older hub says nothing, and neither does the page.
  await mock.patchDevice("machine", { fileSync: null });
  await expect(line(page)).toHaveCount(0);
}

/** Every file that is only there has its line, five at most, and its line goes when the file has arrived. */
export async function filesOnlyThere(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  const names = ["shop/data/orders.sqlite", "shop/video/intro.mov", "notes/scan 1.pdf", "notes/scan 2.pdf", "lunafold/dist/app.tar"];
  const all = (n: number, count = n) => says({ state: "error", up: count, problemCount: count, problems: names.slice(0, n).map((path) => refused(path)) });
  await mock.patchDevice("laptop", all(5, 17));
  await openSignedIn(page, mock, `/#/machines/${COMPUTER}`);
  await expect(line(page)).toHaveText("Everything else is in sync.");
  await expect(lone(page)).toHaveCount(5);
  await expect(lone(page).first()).toHaveText("shop/data/orders.sqlite is only there: your hub is full. It tries again.");
  await expect(files(page)).toContainText("And 12 more.");
  await namedOnce(page, names[0]!);
  await noSidewaysScroll(page);
  await readable(page, files(page), "files that are only on one machine");
  // Quiet: not one of its colors is the gold or the violet of the app.
  expect(new Set(await lone(page).evaluateAll((els) => els.map((el) => getComputedStyle(el).color)))).toEqual(new Set([await css(line(page), "color")]));

  await mock.patchDevice("laptop", all(1));
  await expect(lone(page)).toHaveCount(1);
  await expect(files(page)).not.toContainText("more");
  await mock.patchDevice("laptop", says({}));
  await expect(files(page)).toHaveCount(0);
  await expect(line(page)).toHaveText("In sync.");
}

/** A project names the files under it, and no other. Its sessions come first, and "Files" is only the name of its tab. */
export async function filesOfTheProject(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await mock.patchDevice("laptop", says({ state: "error", up: 2, problemCount: 2, problems: [refused("shop/data/orders.sqlite"), refused("shopping.txt")] }));
  await openSignedIn(page, mock, `/#/p/${NS}?root=shop`);
  await expect(lone(page)).toHaveText(["shop/data/orders.sqlite is only on Studio MacBook: your hub is full. It tries again."]);
  await expect(page.getByRole("main").getByRole("heading", { name: "Files", exact: true })).toHaveCount(0);
  const top = async (what: ReturnType<Page["locator"]>) => (await what.boundingBox())!.y;
  expect(await top(files(page))).toBeGreaterThan(await top(page.locator('[data-slot="session-row"]').last()));
  await noSidewaysScroll(page);
  await mock.patchDevice("laptop", says({}));
  await expect(files(page)).toHaveCount(0);
}

/** A server that has nothing of the folder says why, with what to do (contracts/whole-folder.md §2, §3). */
export async function serverWithoutTheFolder(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await mock.patchDevice("machine", { ...says({}), waitsForYes: { address: "sam@gpu-box" } });
  await openSignedIn(page, mock, `/#/machines/${SERVER}`);
  await expect(line(page)).toHaveText("It waits for your yes. To give it, type on your computer: npx lunafold add sam@gpu-box");
  await noSidewaysScroll(page);
  await readable(page, page.getByRole("main"), "a server that waits for the yes");
  await page.goto("/#/machines");
  await expect(machineRow(page, "build-box")).toContainText("Waits for your yes");

  await mock.patchDevice("machine", { waitsForYes: null, ...says({ state: "paused", pausedReason: "space_too_large", spaceId: NS, noRoom: { spaceBytes: 2_100_000_000, freeBytes: 3_000_000_000 } }) });
  await expect(machineRow(page, "build-box")).toContainText("Too big for its disk");
  await page.goto(`/#/machines/${SERVER}`);
  await expect(line(page)).toHaveText("It has too little room: your projects are 2.1 GB, and it has 3 GB free, of which Lunafold fills at most 40 %.");
  await noSidewaysScroll(page);
}

/** The list of machines and Home say only what does not pass by itself: a pause that the owner feels, a folder that is gone. */
export async function onlyWhatDoesNotPass(page: Page, mock: MockClient): Promise<void> {
  await mock.home("quiet");
  await mock.patchDevice("laptop", says({ state: "moving", up: 40, down: 212 }));
  await openSignedIn(page, mock);
  const machines = mock.ourSessions ? homeParts(page).machines : page.getByRole("region", { name: "Machines", exact: true });
  await expect(machines).toContainText("Studio MacBook");
  await expect(machines).not.toContainText(/212|40 files|sync/i);
  await mock.patchDevice("laptop", says({ state: "folder_missing", spaceId: NS }));
  await expect(machines).toContainText("is missing");
  await page.goto("/#/machines");
  await expect(machineRow(page, "Studio MacBook")).toContainText("is missing");
  await mock.patchDevice("laptop", says({}));
  await expect(machineRow(page, "Studio MacBook")).not.toContainText("missing");
  await expect(machineRow(page, "Studio MacBook")).not.toContainText(/in sync/i);
}

/** What the page kept from last time says nothing of the files, and has the place: nothing moves when the hub is there. */
export async function theLineHasItsPlace(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await mock.patchDevice("laptop", says({ state: "error", up: 1, problemCount: 1, problems: [refused("shop/data/orders.sqlite", { retryAt: Date.now() + 2 * DAY })] }));
  await openSignedIn(page, mock, `/#/machines/${COMPUTER}`);
  await expect(lone(page)).toHaveText(/It tries again on \w+ \d+\.$/);
  const shift = await shiftOf(page, async () => {
    await leaveApp(page);
    await mock.delay(800);
    await page.goto(`/#/machines/${COMPUTER}`);
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("Studio MacBook");
    await expect(line(page)).toHaveText("Everything else is in sync.", { timeout: 20_000 });
    await expect(lone(page)).toHaveCount(1);
    await page.waitForTimeout(600);
    await mock.delay(0);
  });
  if (shift) expect(shift.sum <= 0.02 ? [] : [shift.sum.toFixed(3), ...shift.what], "what moved when the hub said how far the files are").toEqual([]);
}
