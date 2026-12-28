import type { Locator, Page } from "@playwright/test";
import type { DataComing, DataLine } from "../src/contract.ts";
import { expect, openSignedIn, shiftOf, type MockClient } from "./fixtures.ts";
import { file, folder, row } from "./files-cases.ts";
import { named, noSidewaysScroll, readable, shot, type Size } from "./look.ts";
import { SCENE, SECOND_COMPUTER } from "./mock/home.ts";
import { NS } from "./mock/ids.ts";
import { field, openRoom } from "./new-session-cases.ts";

// Big files in the app (contracts/data-moves.md §7), on a phone and on a laptop: big-files.spec.ts and
// big-files.laptop.spec.ts run them. The scene is the mock's (mock/home.ts): Studio MacBook is there, MacBook Air sleeps,
// build-box is a server that is there.

const MAC = "dev_01m2h6rpe8nq3q1hhw4qwhkr9d";
const BOX = "dev_01m3f0e8y8fyaaajtar921sh8d";
const GB = 1e9;

const line = (path: string, more: Partial<DataLine> = {}): DataLine => ({ path, size: 40 * GB, on: [MAC, SECOND_COMPUTER], coming: [], ...more });
const toBox = (more: Partial<DataComing> & Pick<DataComing, "state">): DataComing => ({ to: BOX, left: 40 * GB, device: MAC, ...more }) as DataComing;
const comes = (secondsLeft?: number) => line("shop/data", { coming: [toBox({ state: "moving", ...(secondsLeft && { secondsLeft }) })] });
const LAST = line("shop/runs/last.pt", { size: 12 * GB, on: [BOX] });

const quietLine = (page: Page) => page.locator('[data-slot="big-files-line"]');
const place = (page: Page) => page.locator('[data-slot="big-place"]');
const rowLine = (page: Page, name: string, size: "phone" | "laptop") => row(page, name).locator(size === "phone" ? '[data-slot="big-line"]' : '[data-slot="big-where"]');
const brings = async (mock: MockClient) => (await mock.log()).filter((r) => r.path === "/v1/data/bring").map((r) => r.body);

/** The words that no screen of a big file may have. */
const NEVER = /data ?set|\bpacks?\b|\bpieces?\b|manifest|relay|planner|\d ?%|\/s\b|upload|transfer/i;

/** Opens a session on build-box, in the project "shop". */
async function openSession(page: Page, mock: MockClient, lines: DataLine[]): Promise<Locator> {
  await mock.home("busy");
  await mock.bigFiles({ lines });
  await openSignedIn(page, mock, `/#/s/${SCENE.checkout}`);
  await expect(page.locator('[data-slot="chat"]')).toContainText("three steps");
  return quietLine(page);
}

/** One line under the head says what comes, what it waits for, or where a file stays. It goes when the data is there. */
export async function theSessionSaysWhatComes(page: Page, mock: MockClient): Promise<void> {
  const said = await openSession(page, mock, [comes(1500)]);
  await expect(said).toHaveText("Bringing data/ to build-box, about 25 min");
  await noSidewaysScroll(page);
  expect(await said.textContent()).not.toMatch(NEVER);
  // It stands between the head and the words, and covers neither.
  const [head, at, words] = await Promise.all([page.locator(".session-head").boundingBox(), said.boundingBox(), page.locator('[data-slot="chat-scroll"]').boundingBox()]);
  expect(at!.y).toBeGreaterThanOrEqual(head!.y + head!.height - 1);
  expect(words!.y).toBeGreaterThanOrEqual(at!.y + at!.height - 1);
  // No card, no question and nothing that a screen reader is interrupted with.
  await expect(page.getByRole("dialog")).toHaveCount(0);
  expect(await said.evaluate((el) => el.closest('[role="status"], [role="alert"], [aria-live]') === null)).toBe(true);

  await mock.bigFiles({ lines: [comes(5 * 60)] });
  await expect(said).toHaveText("Bringing data/ to build-box, about 5 min");
  await mock.bigFiles({ lines: [comes()] });
  await expect(said).toHaveText("Bringing data/ to build-box");
  await mock.bigFiles({ lines: [line("shop/data", { on: [SECOND_COMPUTER], coming: [toBox({ state: "waits", why: "asleep", device: SECOND_COMPUTER })] })] });
  await expect(said).toHaveText("data/ comes when MacBook Air wakes");
  await mock.bigFiles({ lines: [line("shop/data", { on: [MAC], coming: [toBox({ state: "waits", why: "no_path" })] })] });
  await expect(said).toHaveText("data/ is only on Studio MacBook");
  await mock.bigFiles({ lines: [line("shop/data", { on: [MAC, BOX] })] });
  await expect(said).toHaveCount(0);
}

/** A session on a computer, one of another project, and a result that comes home have no line. */
export async function theSessionStaysQuiet(page: Page, mock: MockClient): Promise<void> {
  const home: DataLine = { ...LAST, coming: [{ to: MAC, state: "moving", left: 12 * GB, secondsLeft: 900, device: BOX }] };
  const said = await openSession(page, mock, [home, line("lunafold/data", { coming: comes(1500).coming })]);
  await expect.poll(async () => (await mock.log()).filter((r) => r.path === "/v1/data").length).toBeGreaterThan(0);
  await expect(said).toHaveCount(0);
  await page.goto(`/#/s/${SCENE.sync}`);
  await expect(said).toHaveText("Bringing data/ to build-box, about 25 min");
  await page.goto(`/#/s/${SCENE.orders}`);
  await expect(page.locator('[data-slot="chat"]')).toContainText("The migration is written");
  await expect(said).toHaveCount(0);
}

/** While the hub is away its own line stands there, and not two; the other comes back with the hub. */
export async function offlineTakesThePlace(page: Page, mock: MockClient): Promise<void> {
  const said = await openSession(page, mock, [comes(1500)]);
  await expect(said).toBeVisible();
  await mock.offline(true);
  await expect(page.locator('[data-slot="offline-line"][data-way="away"]')).toBeVisible({ timeout: 15_000 });
  await expect(said).toHaveCount(0);
  await mock.offline(false);
  await expect(page.locator('[data-slot="offline-line"]')).toHaveCount(0, { timeout: 20_000 });
  await expect(said).toBeVisible();
}

/** The line is a download of its own. When that fails, the session is as good without it. */
export async function aSessionNeedsNoLine(page: Page, mock: MockClient): Promise<void> {
  let asked = 0;
  await page.route("**/assets/BigFilesLine-*.js", (route) => {
    asked++;
    return route.abort();
  });
  const said = await openSession(page, mock, [comes(1500)]);
  await expect.poll(() => asked).toBeGreaterThan(0);
  await expect(page.getByRole("textbox", { name: /Message/ })).toBeVisible();
  await expect(page.locator('[data-slot="screen-error"]')).toHaveCount(0);
  await expect(said).toHaveCount(0);
}

const SHOP = [comes(1500), LAST, line("shop/base.pt", { size: 4 * GB, on: [MAC, SECOND_COMPUTER, BOX] })];

async function openShop(page: Page, mock: MockClient, lines: DataLine[] = SHOP): Promise<void> {
  await mock.home("quiet");
  await mock.bigFiles({ lines });
  await openSignedIn(page, mock, folder("shop"));
  await expect(row(page, "README.md")).toBeVisible();
}

/** They stand in their folder like the others, with their size, and where they are when a computer has not got them. */
export async function filesHaveTheBigOnes(page: Page, mock: MockClient, size: "phone" | "laptop"): Promise<void> {
  // A small file that is a big one now: the hub's entry is what it was before.
  await mock.home("quiet");
  await mock.remoteWrite(NS, "shop/base.pt", "small once");
  await mock.bigFiles({ lines: SHOP });
  await openSignedIn(page, mock, folder("shop"));
  const names = page.locator('[data-slot="file-name"]');
  await expect(names).toHaveText(["data", "runs", "src", "README.md", "base.pt"]);
  // A project's folder has its place under the name where there are no tabs beside it, and every other one what is in it.
  await expect(page.locator('[data-slot="screen-header"]').first()).toContainText(mock.ourSessions ? "5 items" : "All computers");
  if (size === "phone") {
    await expect(rowLine(page, "data", size)).toHaveText("40 GB");
    await expect(rowLine(page, "base.pt", size)).toHaveText("4 GB");
  } else {
    await expect(row(page, "data")).toContainText("40 GB");
    await expect(rowLine(page, "data", size)).toHaveCount(0);
  }
  await noSidewaysScroll(page);
  await named(page.locator('[data-slot="file-rows"]'));
  await expect(page.getByRole("link", { name: size === "phone" ? "base.pt 4 GB" : /^base\.pt\s*4 GB$/ })).toBeVisible();

  // A folder that nothing but big files is in.
  await row(page, "runs").click();
  await expect(names).toHaveText(["last.pt"]);
  if (size === "phone") await expect(rowLine(page, "last.pt", size)).toHaveText("12 GB, on build-box");
  else await expect(rowLine(page, "last.pt", size)).toHaveText("on build-box");
  await expect(page.getByRole("link", { name: /^last\.pt\s.*on build-box/ })).toBeVisible();
  await expect(page.getByText("This folder is gone.")).toHaveCount(0);
  // The mock says it has more: its version is there on every computer now.
  await mock.bigFiles({ lines: [{ ...LAST, on: [BOX, MAC, SECOND_COMPUTER] }] });
  await expect(page.getByText("on build-box")).toHaveCount(0);
}

/** A tap shows where it is and what comes, with one button; there is no download, and no error in its place. */
export async function aFileHasItsPage(page: Page, mock: MockClient, size: "phone" | "laptop"): Promise<void> {
  await openShop(page, mock);
  await row(page, "runs").click();
  await row(page, "last.pt").click();
  const body = place(page);
  await expect(body.locator('[data-slot="big-on"]')).toHaveText("On build-box");
  const screen = page.locator(size === "phone" ? '[data-slot="file-screen"]' : '[data-slot="doc-view"]');
  await expect(screen).toContainText("12 GB");
  await expect(screen.getByRole("alert")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Download" })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "File actions" })).toHaveCount(0);
  await expect(body.getByRole("button")).toHaveText(["Bring to Studio MacBook"]);
  await noSidewaysScroll(page);

  await body.getByRole("button", { name: "Bring to Studio MacBook", exact: true }).click();
  await expect(body.locator('[data-slot="big-coming"]')).toHaveText("Coming to Studio MacBook");
  expect(await brings(mock)).toEqual([{ spaceId: NS, path: "shop/runs/last.pt", deviceId: MAC }]);
  // The next computer without it is the one that the button is for now.
  await expect(body.getByRole("button")).toHaveText(["Bring to MacBook Air"]);
  await mock.bigFiles({ lines: [{ ...LAST, coming: [{ to: MAC, state: "moving", left: 8 * GB, secondsLeft: 250, device: BOX }] }] });
  await expect(body.locator('[data-slot="big-coming"]')).toHaveText("Coming to Studio MacBook, about 4 min");
  expect(await body.textContent()).not.toMatch(NEVER);
  await mock.bigFiles({ lines: [{ ...LAST, on: [BOX, MAC] }] });
  await expect(body.locator('[data-slot="big-on"]')).toHaveText("On Studio MacBook and build-box");
  await expect(body.locator('[data-slot="big-coming"]')).toHaveCount(0);
}

/**
 * Before a server is removed the question names what is only on it. After that the file has its line, which says where it
 * was, and one tap takes it away.
 */
export async function theOnlyCopyIsNamed(page: Page, mock: MockClient): Promise<void> {
  await mock.home("quiet");
  await mock.bigFiles({ lines: SHOP });
  await openSignedIn(page, mock, `/#/machines/${BOX}`);
  await page.getByRole("button", { name: "Remove this server", exact: true }).click();
  const question = page.getByRole("alertdialog");
  await expect(question.locator('[data-slot="only-there"]')).toHaveText("last.pt (12 GB) is only on it.");
  await noSidewaysScroll(page);
  await question.getByRole("button", { name: "Cancel" }).click();
  // Nothing is only there: the question is as short as it was.
  await mock.bigFiles({ lines: [comes(1500)] });
  await page.getByRole("button", { name: "Remove this server", exact: true }).click();
  await expect(question).toContainText("It is signed out at once.");
  await expect(question.locator('[data-slot="only-there"]')).toHaveCount(0);
  await question.getByRole("button", { name: "Cancel" }).click();

  await mock.bigFiles({ lines: [{ ...LAST, on: [], wasOn: "gpu-box" }] });
  await page.goto(folder("shop/runs"));
  await expect(row(page, "last.pt")).toContainText("was on gpu-box");
  await row(page, "last.pt").click();
  await expect(place(page).locator('[data-slot="big-on"]')).toHaveText("It was only on gpu-box, which was removed.");
  await expect(place(page).getByRole("button")).toHaveText(["Take it off the list"]);
  await place(page).getByRole("button", { name: "Take it off the list" }).click();
  await expect(page.getByText("This file is gone. It was deleted or moved.")).toBeVisible();
}

/** A server without a way: the file's page says on which computer one command opens it. */
export async function aWayIsOneCommand(page: Page, mock: MockClient): Promise<void> {
  const stays = line("shop/data", { on: [MAC], coming: [toBox({ state: "waits", why: "no_path" })] });
  await mock.home("quiet");
  await mock.bigFiles({ lines: [stays], ways: [] });
  await openSignedIn(page, mock, folder("shop/data"));
  await expect(place(page).locator('[data-slot="big-on"]')).toHaveText("On Studio MacBook");
  await expect(place(page).locator('[data-slot="big-coming"]')).toHaveText("It does not go to build-box");
  const command = place(page).locator('[data-slot="copy-line"]');
  await expect(command).toContainText("To open the way, on Studio MacBook");
  await expect(command).toContainText("npx lunafold add user@server");
  await noSidewaysScroll(page);
  await readable(page, place(page), "a file without a way");
  await mock.bigFiles({ lines: [comes(1500)], ways: [BOX] });
  await expect(command).toHaveCount(0);
}

/** The words of a folder that comes, of a file in it that has no line of its own, and of one that is gone. */
export async function aFolderIsOneLine(page: Page, mock: MockClient): Promise<void> {
  await openShop(page, mock);
  await row(page, "data").click();
  await expect(place(page).locator('[data-slot="big-on"]')).toHaveText("On Studio MacBook and MacBook Air");
  await expect(page.locator('[data-slot="screen-header"]').first()).toContainText("40 GB");
  await expect(page.getByText(/\d items?$/)).toHaveCount(0);
  await expect(place(page).locator('[data-slot="big-coming"]')).toHaveText("Coming to build-box, about 25 min");
  await expect(place(page).getByRole("button")).toHaveCount(0);
  await expect(page.getByText("This folder is empty", { exact: false })).toHaveCount(0);
  await page.goto(file("shop/data/images/1.png", true));
  await expect(place(page)).toContainText("It is in data/ (40 GB).");
  // Files that git has stand in it as before, under the line.
  await mock.remoteWrite(NS, "shop/data/README.md", "# Where it is from\n");
  await page.goto(folder("shop/data"));
  await expect(row(page, "README.md")).toBeVisible();
  await expect(place(page)).toContainText("On Studio MacBook");
  await page.goto(file("shop/nowhere.bin", true));
  await expect(page.getByText("This file is gone. It was deleted or moved.")).toBeVisible();
}

/** The hub keeps the entry that a file had before it was a big one. After the big one is deleted, nothing shows the old one. */
export async function aDeletedOneIsGone(page: Page, mock: MockClient): Promise<void> {
  await mock.home("quiet");
  await mock.remoteWrite(NS, "shop/notes.txt", "small once");
  await mock.bigFiles({ lines: [line("shop/notes.txt")] });
  await openSignedIn(page, mock, file("shop/notes.txt", true));
  await expect(place(page)).toContainText("On Studio MacBook");
  await mock.bigFiles({ lines: [] });
  await expect(page.getByText("This file is gone. It was deleted or moved.")).toBeVisible();
  await expect(page.getByText("small once")).toHaveCount(0);
  await page.goto(folder("shop"));
  await expect(page.locator('[data-slot="file-name"]')).toHaveText(["src", "README.md"]);
}

const machines = (page: Page) => page.getByRole("dialog", { name: "Machine", exact: true });
const option = (page: Page, name: string) => machines(page).locator('[data-slot="machine-option"]').filter({ hasText: name });

/** One hint beside a server in the list of machines, where it changes the choice; and the choice stays open. */
export async function thePickSaysWhatComesAlong(page: Page, mock: MockClient): Promise<void> {
  await mock.home("quiet");
  await mock.bigFiles({ lines: [line("lunafold/data")] });
  await openSignedIn(page, mock, `/#/s/${SCENE.readme}`);
  await page.locator('[data-slot="screen-header"] [data-pick="machine-pick"]').click();
  await expect(option(page, "build-box")).toContainText("data/ (40 GB) comes with it");
  await expect(option(page, "Studio MacBook")).not.toContainText("40 GB");
  await expect(option(page, "MacBook Air")).not.toContainText("40 GB");
  await mock.bigFiles({ lines: [line("lunafold/data", { coming: [toBox({ state: "moving", secondsLeft: 7200 })] })] });
  await expect(option(page, "build-box")).toContainText("data/ (40 GB) comes with it, about 2 h");
  await mock.bigFiles({ lines: [line("lunafold/data")] });
  await mock.patchDevice("machine", { diskFreeBytes: 20 * GB, hardware: { diskBytes: 500 * GB } });
  await expect(option(page, "build-box")).toContainText("Not enough room for data/ (40 GB)");
  await noSidewaysScroll(page);
  await option(page, "build-box").click();
  await expect.poll(async () => (await mock.log()).filter((r) => r.path.endsWith("/run-on")).length).toBe(1);
}

/** The same for a new session, before it starts. */
export async function aNewSessionSaysItToo(page: Page, mock: MockClient): Promise<void> {
  await mock.home("quiet");
  await mock.bigFiles({ lines: [line("shop/data")] });
  await openSignedIn(page, mock, `/#/p/${NS}?root=shop`);
  await openRoom(page);
  await field(page, "Machine").click();
  await expect(option(page, "build-box")).toContainText("data/ (40 GB) comes with it");
}

/** A hub that has no such routes: the app is as it was before, and nothing says why. */
export async function anOlderHub(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await mock.bigFiles({ older: true });
  await openSignedIn(page, mock, `/#/s/${SCENE.checkout}`);
  await expect(page.locator('[data-slot="chat"]')).toContainText("three steps");
  await expect.poll(async () => (await mock.log()).filter((r) => r.path === "/v1/data").length).toBeGreaterThan(0);
  await expect(quietLine(page)).toHaveCount(0);
  await page.goto(folder("shop"));
  await expect(page.locator('[data-slot="file-name"]')).toHaveText(["src", "README.md"]);
  await expect(page.getByRole("alert")).toHaveCount(0);
  await expect(page.locator('[data-slot="toast"]')).toHaveCount(0);
  await page.goto(folder("shop/runs"));
  await expect(page.getByText("This folder is gone.")).toBeVisible();
  await page.goto(file("shop/README.md", true));
  await expect(page.locator('[data-slot="file-preview"]')).toContainText("The web shop");
  await expect(page.getByRole("button", { name: "File actions" })).toBeVisible();
}

/** Files that this page sends never take the place of a big one, and it does not offer that. */
export async function aBigOneIsNotReplaced(page: Page, mock: MockClient): Promise<void> {
  await openShop(page, mock);
  await page.locator('input[type="file"]').first().setInputFiles({ name: "base.pt", mimeType: "application/octet-stream", buffer: Buffer.from("mine") });
  const question = page.getByRole("alertdialog", { name: "base.pt is already there" });
  await expect(question).toContainText("this page cannot replace it");
  await expect(question.getByRole("button", { name: "Replace it with mine" })).toHaveCount(0);
  await question.getByRole("button", { name: "Keep both, choose later" }).click();
  await expect(page.locator('[data-slot="file-name"]').filter({ hasText: "conflict from" })).toBeVisible();
}

const many = (n: number, more: (i: number) => Partial<DataLine> = () => ({})) =>
  Array.from({ length: n }, (_, i) => line(`shop/runs/step-${String(i).padStart(4, "0")}.pt`, { size: (1 + (i % 9)) * GB, on: [BOX], ...more(i) }));

/** With 5,000 of them a folder opens at once, and what the hub says anew moves nothing under a finger. */
export async function aLongListStaysPut(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await mock.home("quiet");
  await mock.bigFiles({ lines: many(5000) });
  await openSignedIn(page, mock, folder("shop/runs"));
  const rows = page.locator('[data-slot="file-row"]');
  await expect(rows).toHaveCount(200);
  await expect(page.locator('[data-slot="screen-header"]').first()).toContainText("200+ items");
  const scroller = page.locator('[data-slot="files-screen"] [data-slot="page-scroll"]');
  // Where the rows that are in view stand, from the top of the list, and which elements they are.
  const mark = () =>
    scroller.evaluate((el) => {
      const seen = [...el.querySelectorAll<HTMLElement>('[data-slot="file-row"]')].slice(40, 60);
      for (const r of seen) r.dataset.marked = String(r.offsetTop);
      return seen.length;
    });
  await scroller.evaluate((el) => el.scrollTo(0, el.querySelectorAll<HTMLElement>('[data-slot="file-row"]')[40]!.offsetTop));
  await page.waitForTimeout(300);
  expect(await mark()).toBe(20);
  const before = await scroller.evaluate((el) => el.scrollTop);
  let over = false;
  const changes = (async () => {
    for (let i = 0; !over && i < 40; i++) await mock.bigFiles({ lines: many(5000, (n) => ({ size: (1 + ((n + i) % 9)) * GB, on: (n + i) % 2 ? [BOX] : [BOX, MAC, SECOND_COMPUTER] })) });
  })();
  const box = (await scroller.boundingBox())!;
  const x = box.x + box.width / 2;
  if (browserName === "chromium" && box.width < 600) {
    // A finger, step by step: Chromium on Linux takes Input.synthesizeScrollGesture and scrolls nothing.
    const cdp = await page.context().newCDPSession(page);
    const finger = (type: "touchStart" | "touchMove" | "touchEnd", up = 0) =>
      cdp.send("Input.dispatchTouchEvent", { type, touchPoints: type === "touchEnd" ? [] : [{ x, y: box.y + box.height - 100 - up }] });
    for (let i = 0; i < 2; i++) {
      await finger("touchStart");
      for (let up = 10; up <= 300; up += 10) {
        await finger("touchMove", up);
        await page.waitForTimeout(20);
      }
      await page.waitForTimeout(100); // it stands still before it goes: no fling
      await finger("touchMove", 300);
      await finger("touchEnd");
    }
  } else if (browserName === "chromium") {
    await page.mouse.move(x, box.y + box.height / 2);
    for (let i = 0; i < 60; i++) {
      await page.mouse.wheel(0, 10);
      await page.waitForTimeout(20);
    }
    await page.waitForTimeout(300); // the wheel's last step glides
  } else {
    await scroller.evaluate(async (el) => {
      // Whole pixels: WebKit keeps no part of one.
      for (let i = 0; i < 100; i++) {
        el.scrollTop += 6;
        await new Promise((go) => requestAnimationFrame(go));
      }
    });
  }
  over = true;
  await changes;
  const after = await scroller.evaluate((el) => ({
    top: el.scrollTop,
    moved: [...el.querySelectorAll<HTMLElement>("[data-marked]")].filter((r) => Math.abs(r.offsetTop - Number(r.dataset.marked)) > 1).length,
    kept: el.querySelectorAll("[data-marked]").length,
  }));
  expect(after.kept).toBe(20);
  expect(after.moved).toBe(0);
  expect(Math.abs(after.top - before - 600), `went ${after.top - before}`).toBeLessThan(40);
  await page.getByRole("button", { name: "Show more" }).click();
  await expect(rows).toHaveCount(400);
}

/** Every line reads in both themes at the narrowest width, with names as long and as odd as they come. */
export async function everyLineReads(page: Page, mock: MockClient, size: "phone" | "laptop"): Promise<void> {
  const odd = `shop/${"a-very-long-folder-name-".repeat(5)}\u202e/data`;
  await mock.home("busy");
  await mock.patchDevice("machine", { name: `build-box-${"with-a-long-name-".repeat(3)}` });
  await mock.bigFiles({ lines: [{ ...comes(1500), path: odd }, LAST] });
  await openSignedIn(page, mock, `/#/s/${SCENE.checkout}`);
  if (size === "phone") await page.setViewportSize({ width: 320, height: 700 });
  await expect(quietLine(page)).toContainText(", about 25 min");
  await expect(quietLine(page)).toContainText("U+202E");
  // The time at its end stands whole: the names give way.
  const [whole, end] = await quietLine(page).evaluate((el) => [el.getBoundingClientRect().right, el.lastElementChild!.getBoundingClientRect().right]);
  expect(end!).toBeLessThanOrEqual(whole!);
  await readable(page, quietLine(page), "the line of a session");
  await noSidewaysScroll(page);
  await page.goto(folder("shop"));
  await expect(row(page, "runs")).toBeVisible();
  await readable(page, page.locator('[data-slot="file-rows"]'), "rows");
  await page.goto(file("shop/runs/last.pt", true));
  await expect(place(page).getByRole("button", { name: "Bring to Studio MacBook" })).toBeVisible();
  await expect(page.getByRole("group", { name: "Where it is" })).toBeVisible();
  await readable(page, place(page), "a file's page");
  await noSidewaysScroll(page);
}

/** Nothing jumps when a folder with big files opens. */
export async function nothingJumps(page: Page, mock: MockClient): Promise<void> {
  await mock.home("quiet");
  await mock.bigFiles({ lines: SHOP });
  await mock.signIn(page.context());
  await mock.delay(250, { method: "GET", path: "/v1/data" });
  const shift = await shiftOf(page, async () => {
    await page.goto(folder("shop"));
    await expect(row(page, "base.pt")).toBeVisible();
    await page.waitForTimeout(500);
  });
  if (shift) expect(shift.sum, shift.what.join("\n")).toBeLessThan(0.02);
}

/** Pictures of each state, dark and light (LF_SHOTS_DIR). */
export async function pictures(page: Page, mock: MockClient, size: Size): Promise<void> {
  await page.setViewportSize(size);
  await mock.home("busy");
  const states: Record<string, DataLine[]> = {
    "session-comes": [comes(1500), LAST],
    "session-asleep": [line("shop/data", { on: [SECOND_COMPUTER], coming: [toBox({ state: "waits", why: "asleep", device: SECOND_COMPUTER })] })],
    "session-only-on": [line("shop/data", { on: [MAC], coming: [toBox({ state: "waits", why: "no_path" })] })],
  };
  await mock.bigFiles({ lines: SHOP });
  await openSignedIn(page, mock, "/");
  const at = (scheme: string, name: string) => shot(page, `${size.width}-${scheme}-${name}`);
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await page.goto(`/#/s/${SCENE.checkout}`);
    for (const [name, lines] of Object.entries(states)) {
      await mock.bigFiles({ lines });
      await expect(quietLine(page)).toContainText({ "session-comes": "Bringing", "session-asleep": "wakes", "session-only-on": "only on" }[name]!);
      await at(scheme, name);
    }
    await mock.bigFiles({ lines: [...SHOP, line("lunafold/data")] });
    await page.goto(folder("shop"));
    await expect(row(page, "base.pt")).toBeVisible();
    await at(scheme, "folder");
    await page.goto(folder("shop/data"));
    await expect(place(page)).toBeVisible();
    await at(scheme, "data-folder");
    await page.goto(folder("shop/runs"));
    await row(page, "last.pt").click();
    await expect(place(page)).toBeVisible();
    await at(scheme, "file");
    await mock.bigFiles({ lines: [{ ...LAST, coming: [{ to: MAC, state: "moving", left: 8 * GB, secondsLeft: 250, device: BOX }] }, line("lunafold/data")] });
    await expect(place(page)).toContainText("about 4 min");
    await at(scheme, "file-comes");
    for (const [name, free] of [["pick", 200], ["pick-no-room", 20]] as const) {
      await mock.patchDevice("machine", { diskFreeBytes: free * GB, hardware: { diskBytes: 500 * GB } });
      await page.goto(`/#/s/${SCENE.readme}`);
      await page.locator('[data-slot="screen-header"] [data-pick="machine-pick"]').click();
      await expect(option(page, "build-box")).toContainText("(40 GB)");
      await at(scheme, name);
      await page.keyboard.press("Escape");
    }
  }
}

