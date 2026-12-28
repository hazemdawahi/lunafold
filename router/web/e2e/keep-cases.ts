import type { Locator, Page } from "@playwright/test";
import type { KeepAnswer } from "../src/contract.ts";
import { screen } from "./dashboard-cases.ts";
import { expect, leaveApp, openSignedIn, type MockClient } from "./fixtures.ts";
import { copyOf, openedLate, SHIFT_MAX } from "./loading-cases.ts";
import { named, noSidewaysScroll, readable, shot, stands } from "./look.ts";
import type { DashboardScene } from "./mock/dashboard.ts";

// Where each project is, and "Keep on one computer only" from a page (contracts/keep-here.md): the row of a project that is
// closed, the number of those that the hub never had, and the menu of a project with what the computer answers. In cases that
// hold at every size: keep.spec.ts runs them in both phone browsers with a finger, keep.laptop.spec.ts at 1440x900 with a mouse.

const OLD_COPY = "Your hub still has the old copy.";
const OTHER_COPIES = "The copies on your other machines stay there and stop syncing.";
const row = (page: Page, name: string) => page.locator('[data-slot="project-row"]').filter({ has: page.getByRole("link", { name, exact: true }) });
const place = (r: Locator) => r.locator('[data-slot="project-place"]');
const dots = (page: Page, name: string) => page.getByRole("button", { name: `Actions for ${name}`, exact: true });
/** The menu, as a popover or as a sheet. */
const menu = (page: Page, name: string) => page.getByRole("dialog", { name, exact: true });
const choice = (page: Page, name: string) => menu(page, "backend").getByRole("button", { name, exact: true });
const toast = (page: Page, text: string) => page.locator('[data-slot="toast"]').filter({ hasText: text });
const asks = async (mock: MockClient) => (await mock.log()).filter((r) => r.method === "POST" && r.path.endsWith("/keep"));
/** A finger on a phone, a mouse elsewhere. */
const press = (page: Page, on: Locator) => (page.viewportSize()!.width < 768 ? on.tap() : on.click());

/** The focus was on the dots that are gone: the keyboard goes on in the list. */
const focusStays = async (page: Page) => expect(await page.evaluate(() => document.activeElement !== null && document.activeElement !== document.body)).toBe(true);

async function open(page: Page, mock: MockClient, scene: DashboardScene, address = ""): Promise<void> {
  await mock.dashboard(scene);
  await openSignedIn(page, mock, address);
  await expect(row(page, "backend")).toBeVisible();
}

/** The closed one says where it is and that the hub has an old copy; of the others there is a number for each computer, and no name. */
export async function whereEachIs(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "kept");
  for (const at of ["#/", "#/projects"]) {
    await page.goto(`/${at}`);
    await expect(place(row(page, "backend"))).toHaveText("All computers + gpu-box");
    const closed = row(page, "website");
    await expect(place(closed)).toHaveText("Only on MacBook Air");
    await expect(closed).toContainText(OLD_COPY);
    await expect(closed.getByRole("button")).toHaveCount(0);
    const others = page.locator('[data-slot="private-row"]');
    await expect(others).toHaveText(["1 private projectOnly on MacBook Air", "2 private projectsOnly on My PC"]);
    // Nothing leads anywhere: the page has no name of them.
    await expect(others.locator("a, button")).toHaveCount(0);
    await expect(dots(page, "backend")).toBeVisible();
    await noSidewaysScroll(page);
  }
  // From 768 px all places end at one line, with the dots or without.
  if (page.viewportSize()!.width >= 768) {
    const ends = await page.locator('[data-slot="project-row"] [data-slot="project-place"], [data-slot="private-row"] [data-slot="project-place"]').evaluateAll((all) => all.map((el) => Math.round(el.getBoundingClientRect().right)));
    expect(new Set(ends).size).toBe(1);
  }
}

/** The page of a closed one: its files can be read, and nothing offers to change them. A change that is tried all the same is told why not. */
export async function closedPage(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "kept");
  await press(page, row(page, "website").getByRole("link"));
  const files = page.locator('[data-slot="files-screen"]');
  await expect(files.locator("h1")).toHaveText("website");
  await expect(files).toContainText("Only on MacBook Air");
  await expect(files).toContainText(OLD_COPY);
  await expect(files.getByText("README.md", { exact: true })).toBeVisible();
  await expect(files.getByRole("button", { name: "Upload files" })).toHaveCount(0);
  await press(page, files.getByRole("button", { name: "Folder actions" }));
  await expect(page.getByRole("button", { name: "Download as zip" })).toBeVisible();
  await expect(page.getByRole("button", { name: /Upload|New folder|Rename|Keep/ })).toHaveCount(0);
}

/** One computer: its name is in the row, one tap does it, nothing asks, and the project is closed where it stood. */
export async function oneTap(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "one-computer");
  await press(page, dots(page, "backend"));
  const sheet = menu(page, "backend");
  await expect(sheet.getByRole("link", { name: "Open folder", exact: true })).toBeVisible();
  await stands(page);
  await readable(page, sheet, "the menu of a project");
  await named(sheet);
  // With one machine there are no other copies to speak of, before the tap and after it.
  await expect(choice(page, "Keep on MacBook Air only")).toHaveText("Keep on MacBook Air only");
  await press(page, choice(page, "Keep on MacBook Air only"));
  await expect(toast(page, `backend is only on MacBook Air now. ${OLD_COPY}`)).toBeVisible();
  await expect(sheet).toHaveCount(0);
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(place(row(page, "backend"))).toHaveText("Only on MacBook Air");
  await expect(row(page, "backend")).toContainText(OLD_COPY);
  await expect(dots(page, "backend")).toHaveCount(0);
  expect(await asks(mock)).toHaveLength(1);
  await focusStays(page);
}

/** Several computers: a right-click opens the same menu, and one more tap says which. One that cannot do it is there, and says why. */
export async function whichComputer(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "well");
  const which = async () => {
    const wide = page.viewportSize()!.width >= 768;
    await (wide ? row(page, "backend").getByRole("link").click({ button: "right" }) : dots(page, "backend").tap());
    await expect(choice(page, "Keep on one computer only")).toContainText(OTHER_COPIES);
    await press(page, choice(page, "Keep on one computer only"));
    await expect(menu(page, "backend").getByRole("group", { name: "Which computer keeps it?" })).toBeVisible();
  };
  await mock.patchDevice("laptop", { presence: "sleeping" });
  await which();
  const air = choice(page, "MacBook Air");
  await expect(menu(page, "backend").getByRole("group").getByRole("button")).toHaveCount(2);
  await expect(air).toHaveAttribute("aria-disabled", "true");
  await expect(air).toContainText("Off now");
  await air.click({ force: true });
  await expect(menu(page, "backend")).toBeVisible();
  // It follows what the hub says while it is open.
  await mock.patchDevice("laptop", { presence: "online", capabilities: [] });
  await expect(air).toContainText("Update Lunafold on MacBook Air");
  await air.click({ force: true });
  expect(await asks(mock)).toHaveLength(0);
  await stands(page);
  await readable(page, menu(page, "backend"), "which computer");
  await press(page, choice(page, "My PC"));
  await expect(toast(page, `backend is only on My PC now. ${OTHER_COPIES} ${OLD_COPY}`)).toBeVisible();
  await expect(place(row(page, "backend"))).toHaveText("Only on My PC");
  expect(await asks(mock)).toHaveLength(1);
}

/** Each answer of the computer that changes nothing, in its words, and that it does not answer. The project stays as it was. */
export async function eachAnswer(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "one-computer");
  const on = { hubCopy: true, deviceName: "gpu-box" } as const;
  const cases: Array<[KeepAnswer | "silent", string]> = [
    [{ state: "refused", reason: "session", ...on }, "A session is working in backend on gpu-box. Stop it first."],
    [{ state: "refused", reason: "command", ...on }, "A command is running in backend on gpu-box. Wait for it or stop it first."],
    [{ state: "refused", reason: "results", ...on }, "Results from gpu-box are still on their way to backend. Try again when they are here."],
    [{ state: "refused", reason: "review" }, "A change in backend waits for your yes. Answer it first."],
    ["silent", "MacBook Air does not answer. Try again."],
  ];
  for (const [says, words] of cases) {
    await mock.keepSays(says);
    await press(page, dots(page, "backend"));
    await press(page, choice(page, "Keep on MacBook Air only"));
    await expect(toast(page, words)).toBeVisible();
    await expect(menu(page, "backend")).toHaveCount(0);
    await expect(place(row(page, "backend"))).toHaveText("MacBook Air");
  }
  expect(await asks(mock)).toHaveLength(cases.length);
}

/** A click that the computer has not finished: what it said stands in the project's row and on its page, and no second click is offered, until the hub has closed the folder. */
export async function onItsWay(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "one-computer");
  const says = async (answer: KeepAnswer, words: string) => {
    await mock.keepSays(answer);
    await press(page, dots(page, "backend"));
    await press(page, choice(page, "Keep on MacBook Air only"));
    await expect(toast(page, words)).toBeVisible();
    await expect(menu(page, "backend")).toHaveCount(0);
    await focusStays(page);
    for (const at of ["#/", "#/projects"]) {
      await page.goto(`/${at}`);
      await expect(place(row(page, "backend"))).toHaveText(words);
      await expect(dots(page, "backend")).toHaveCount(0);
      await noSidewaysScroll(page);
    }
  };
  // What stands in its way is all that it says.
  await says({ state: "stopping", reason: "command", deviceName: "gpu-box" }, "A command is running in backend on gpu-box. Wait for it or stop it first.");
  // The page alone knows of it.
  await page.reload();
  await expect(place(row(page, "backend"))).toHaveText("MacBook Air");
  const rest = "Nothing of backend goes up any more. The rest follows by itself.";
  await says({ state: "stopping" }, rest);
  await press(page, row(page, "backend").getByRole("link"));
  const files = page.locator('[data-slot="files-screen"]');
  await expect(files).toContainText(rest);
  await press(page, files.getByRole("button", { name: "Folder actions" }));
  await expect(page.getByRole("button", { name: "Upload a folder" })).toBeVisible();
  await expect(page.getByRole("button", { name: /Keep on/ })).toHaveCount(0);
  await page.keyboard.press("Escape");
  await page.goto("/#/");
  await mock.closes("backend");
  await expect(place(row(page, "backend"))).toHaveText("Only on MacBook Air");
  expect(await asks(mock)).toHaveLength(2);
}

/** While the computer works the row says so, and a menu that is closed meanwhile keeps nothing from its answer. */
export async function slowAnswer(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "one-computer");
  await mock.delay(3000, { method: "POST" });
  await press(page, dots(page, "backend"));
  await press(page, choice(page, "Keep on MacBook Air only"));
  await expect(menu(page, "backend").getByRole("button", { name: /Keep on/ })).toHaveAttribute("aria-busy", "true");
  await page.keyboard.press("Escape");
  await expect(menu(page, "backend")).toHaveCount(0);
  await expect(toast(page, "backend is only on MacBook Air now.")).toBeVisible({ timeout: 15_000 });
  expect(await asks(mock)).toHaveLength(1);
}

/** Only with the keyboard: to the dots, through the rows with the arrows, and into the second step. */
export async function withKeys(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "well");
  await dots(page, "backend").focus();
  await page.keyboard.press("Enter");
  await expect(menu(page, "backend")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(menu(page, "backend")).toHaveCount(0);
  await expect(dots(page, "backend")).toBeFocused();
  // The menu key is a right-click on what has the focus.
  await row(page, "backend").getByRole("link").focus();
  await row(page, "backend").getByRole("link").dispatchEvent("contextmenu", { bubbles: true, cancelable: true });
  await expect(menu(page, "backend")).toBeVisible();
  await stands(page);
  const last = choice(page, "Keep on one computer only");
  for (let i = 0; i < 3 && !(await last.evaluate((el) => el === document.activeElement)); i++) await page.keyboard.press("ArrowDown");
  await expect(last).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(choice(page, "MacBook Air")).toBeVisible();
  await page.keyboard.press("ArrowDown");
  await expect(choice(page, "MacBook Air")).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(toast(page, "backend is only on MacBook Air now.")).toBeVisible();
  await expect(menu(page, "backend")).toHaveCount(0);
  expect(await page.evaluate(() => document.activeElement?.closest('[data-slot="workspace-projects"]') !== null)).toBe(true);
}

/** From the project's own page: the page stays, and says what has become of it. The linked folder has no such row. */
export async function fromItsPage(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "one-computer");
  await press(page, row(page, "backend").getByRole("link"));
  const files = page.locator('[data-slot="files-screen"]');
  await expect(files.locator("h1")).toHaveText("backend");
  await press(page, files.getByRole("button", { name: "Folder actions" }));
  await press(page, page.getByRole("button", { name: "Keep on MacBook Air only", exact: true }));
  await expect(toast(page, "backend is only on MacBook Air now.")).toBeVisible();
  await expect(files.locator("h1")).toHaveText("backend");
  await expect(files).toContainText("Only on MacBook Air");
  await expect(files).toContainText(OLD_COPY);
  await expect(files.getByText("README.md", { exact: true })).toBeVisible();
  await page.goto("/#/projects");
  await press(page, page.locator('[data-slot="space-row"]').getByRole("link"));
  await expect(files.locator("h1")).toHaveText("All of dev");
  await press(page, files.getByRole("button", { name: "Folder actions" }));
  await expect(page.getByRole("button", { name: "Upload a folder" })).toBeVisible();
  await expect(page.getByRole("button", { name: /Keep on/ })).toHaveCount(0);
}

/** The copy of last time has them too: nothing of the list changes or moves when the hub's answer comes. */
export async function rememberedToo(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "kept");
  await expect.poll(() => page.evaluate(() => localStorage.getItem("lunafold.last")?.includes("website") === true), { timeout: 10_000 }).toBe(true);
  await mock.delay(4000);
  await page.reload();
  const there = async () => {
    await expect(place(row(page, "website"))).toHaveText("Only on MacBook Air");
    await expect(page.locator('[data-slot="private-row"]')).toHaveCount(2);
  };
  await there();
  await expect(screen(page)).toBeVisible();
  await mock.delay(0);
  // Only Chromium can say what moved.
  const moved = await openedLate(page, mock, "", there, await copyOf(page));
  expect(moved?.sum ?? 0, moved?.what.join("\n")).toBeLessThan(SHIFT_MAX);
}

/** The list, the menu, its second step, an answer and a click that is not finished, in both themes, into LF_SHOTS_DIR. */
export async function pictures(page: Page, mock: MockClient, browserName: string): Promise<void> {
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    const name = (what: string) => `keep-${what}-${browserName}-${page.viewportSize()!.width}-${scheme}`;
    await open(page, mock, "kept");
    await shot(page, name("list"));
    await press(page, dots(page, "backend"));
    await stands(page);
    await shot(page, name("menu"));
    await mock.patchDevice("laptop", { presence: "sleeping" });
    await press(page, choice(page, "Keep on one computer only"));
    await stands(page);
    await shot(page, name("which"));
    await press(page, choice(page, "My PC"));
    await expect(toast(page, "backend is only on My PC now.")).toBeVisible();
    await stands(page);
    await shot(page, name("answer"));
    await press(page, row(page, "backend").getByRole("link"));
    await expect(page.getByText("README.md", { exact: true })).toBeVisible();
    await shot(page, name("page"));
    await leaveApp(page);
    await open(page, mock, "one-computer");
    await mock.keepSays({ state: "stopping", reason: "session", deviceName: "gpu-box" });
    await press(page, dots(page, "backend"));
    await press(page, choice(page, "Keep on MacBook Air only"));
    await expect(dots(page, "backend")).toHaveCount(0);
    await stands(page);
    await shot(page, name("waits"));
    await press(page, row(page, "backend").getByRole("link"));
    await expect(page.getByText("README.md", { exact: true })).toBeVisible();
    await shot(page, name("waits-page"));
    await leaveApp(page);
  }
}
