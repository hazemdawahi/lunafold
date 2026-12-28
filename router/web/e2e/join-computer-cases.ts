import type { Page } from "@playwright/test";
import { expect, openSignedIn, shiftOf, unlockOf, type Authenticator, type MockClient } from "./fixtures.ts";
import { file } from "./files-cases.ts";
import { settled } from "./kit-cases.ts";
import { keyboardReachesAll, named, noSidewaysScroll, readable } from "./look.ts";
import { chat } from "./shell-cases.ts";
import { S_LONG } from "./mock/ids.ts";

// A new computer joins (contracts/auth.md §4.7), in cases that hold at every size: join-computer.spec.ts runs them at
// 390x844 in both phone browsers, join-computer.laptop.spec.ts at 1440x900.

export const card = (page: Page, name = "MacBook-Air") => page.getByRole("dialog", { name: `Add ${name}?` });
const number = (page: Page, name = "MacBook-Air") => page.getByRole("textbox", { name: `The number on ${name}` });
const letIn = (page: Page) => page.getByRole("button", { name: /^Let it in with / });
const toastWith = (page: Page, text: string) => page.locator('[data-slot="toast"]').filter({ hasText: text });
const digits = (page: Page) => page.locator('[data-slot="join-card"] [data-slot="join-digit"]');
export const addSheet = (page: Page) => page.getByRole("dialog", { name: "Add a computer" });
const door = (page: Page) => addSheet(page).getByRole("group", { name: "Line without Cloudflare" });
const joinsSent = async (mock: MockClient) => (await mock.log()).filter((r) => r.path.startsWith("/v1/join-")).map((r) => `${r.method} ${r.path.replace(/jrq_\w+/, "ID")}`);

/** Everything the page keeps, and its address. */
const kept = (page: Page) =>
  page.evaluate(async () => {
    const dbs = (await indexedDB.databases?.()) ?? [];
    return JSON.stringify({ url: location.href, local: { ...localStorage }, session: { ...sessionStorage }, dbs: dbs.map((d) => d.name), state: history.state as unknown });
  });

/** The number is typed as soon as the card has settled: its buttons take no tap in their first moment (ui/hooks.ts useSettled). */
export async function type(page: Page, text: string, name = "MacBook-Air"): Promise<void> {
  await settled(card(page, name));
  await number(page, name).fill(text);
  await page.waitForTimeout(750);
}

/** Over any page: the card comes by itself, moves nothing, and the number with one unlock lets the computer in. */
export async function byItself(page: Page, mock: MockClient, authenticator: Authenticator): Promise<void> {
  const said: string[] = [];
  page.on("console", (m) => said.push(m.text()));
  // Over what one reads: a session, or a file.
  await openSignedIn(page, mock, mock.ourSessions ? chat(S_LONG) : file("docs/plan.md", true));
  const id = { of: "" };
  const shift = await shiftOf(page, async () => {
    await page.reload();
    if (mock.ourSessions) {
      await expect(page.locator('[data-slot="chat"]')).toBeVisible();
      await expect(page.locator('[data-slot="passage"]').last()).toBeInViewport();
    } else await expect(page.locator('[data-slot="file-body"]')).toContainText("Ship the web page");
    await page.waitForTimeout(1500);
    // Only what moves from here on is the card's.
    await page.evaluate(() => (window as unknown as { __shifts?: unknown[] }).__shifts?.splice(0));
    id.of = await mock.join();
    await settled(card(page));
  });
  if (shift) expect(shift.sum, shift.what.join(", ")).toBeLessThan(0.02);
  const dialog = card(page);
  await expect(dialog).toContainText("A Mac. Type the number it shows.");
  await expect(number(page)).toHaveAttribute("inputmode", "numeric");
  await expect(letIn(page)).toHaveText(`Let it in with ${await unlockOf(page)}`);
  await expect(letIn(page)).toBeDisabled();
  await mock.clearLog();
  const before = (await authenticator.calls()).get;
  await type(page, "482");
  await expect(digits(page)).toHaveText(["4", "8", "2"]);
  await letIn(page).click();
  await expect(dialog).toContainText("MacBook-Air is checking the number.");
  expect((await authenticator.calls()).get).toBe(before + 1);
  expect(await joinsSent(mock)).toEqual(["POST /v1/join-requests/ID/yes/options", "POST /v1/join-requests/ID/yes"]);
  expect((await mock.joinStep("check", id.of)).state).toBe("joined");
  await expect(dialog).toHaveCount(0);
  await expect(toastWith(page, "MacBook-Air is in. Your folder is on its way.")).toBeVisible();
  // The number was on the screen and in one request's body: in no address, storage or log.
  expect(await kept(page)).not.toMatch(/"482"|number=482|=482/);
  expect(said.join("\n")).not.toContain("482");
  expect((await mock.log()).map((r) => r.query).join(" ")).not.toContain("482");
  await mock.joinStep("hello", id.of);
  await toastWith(page, "is in").getByRole("button", { name: "Open" }).click();
  await expect(page.locator('[data-slot="machine-page"] h1')).toHaveText("MacBook-Air");
  await page.goto("/#/machines");
  await expect(page.locator('[data-slot="machine-row"]').filter({ hasText: "MacBook-Air" })).toBeVisible();
}

/** A wrong number says so and asks for the new one; the third is the last. */
export async function wrongNumbers(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/settings");
  const id = await mock.join();
  for (const next of ["739", "105"]) {
    await type(page, "111");
    await letIn(page).click();
    await expect(card(page)).toContainText("is checking the number");
    await mock.joinStep("check", id, next);
    await expect(card(page)).toContainText("That was not the number on MacBook-Air. Type the new one.");
    await expect(number(page)).toHaveValue("");
  }
  await type(page, "222");
  await letIn(page).click();
  await expect(card(page)).toContainText("is checking the number");
  await mock.joinStep("check", id);
  await expect(card(page)).toHaveCount(0);
  await expect(toastWith(page, "That was not the number on MacBook-Air. Run the command there again.")).toBeVisible();
  // Nothing was let in.
  await page.goto("/#/machines");
  await expect(page.locator('[data-slot="machine-row"]').first()).toBeVisible();
  await expect(page.locator('[data-slot="machine-row"]').filter({ hasText: "MacBook-Air" })).toHaveCount(0);
}

/** Closed, it is the first thing on Home, with the same field; Not mine ends it there. */
export async function waitsOnHome(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, "/#/machines");
  const id = await mock.join();
  await settled(card(page));
  await card(page).getByRole("button", { name: "Close" }).click();
  await expect(card(page)).toHaveCount(0);
  await page.goto("/#/");
  const need = page.locator(`[data-part="join:${id}"]`);
  await expect(need).toContainText("Add MacBook-Air?");
  expect(await page.locator('[data-slot="needs-panel"] > section').first().getAttribute("data-part")).toBe(`join:${id}`);
  await readable(page, need, "the need");
  await noSidewaysScroll(page);
  await need.getByRole("textbox", { name: "The number on MacBook-Air" }).fill("482");
  await page.waitForTimeout(750);
  await need.getByRole("button", { name: /^Let it in with / }).click();
  await expect(card(page)).toContainText("MacBook-Air is checking the number.");
  await expect(need).toHaveCount(0);
  await mock.joinStep("check", id);
  await expect(card(page)).toHaveCount(0);
  await mock.joinStep("hello", id);

  const other = await mock.join({ name: "work-pc", os: "linux" });
  await settled(card(page, "work-pc"));
  await expect(card(page, "work-pc")).toContainText("A Linux PC. Type the number it shows.");
  await page.waitForTimeout(750);
  await card(page, "work-pc").getByRole("button", { name: "Not mine" }).click();
  await expect(card(page, "work-pc")).toHaveCount(0);
  await expect(page.locator(`[data-part="join:${other}"]`)).toHaveCount(0);
  expect(await joinsSent(mock)).toContain("POST /v1/join-requests/ID/deny");
}

/** Two pages open: one answers, the other says so where somebody was typing, and both say that the computer is in. */
export async function twoPages(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/machines");
  const second = await page.context().newPage();
  await second.goto("/#/settings");
  await expect(second.locator('[data-slot="screen-header"]').first()).toBeVisible();
  const id = await mock.join();
  await settled(card(second));
  await number(second).fill("48");
  await page.bringToFront();
  await type(page, "482");
  await letIn(page).click();
  await expect(card(page)).toContainText("is checking the number");
  await expect(card(second)).toHaveCount(0);
  await expect(toastWith(second, "MacBook-Air was answered on another page.")).toBeVisible();
  await mock.joinStep("check", id);
  for (const p of [page, second]) await expect(toastWith(p, "MacBook-Air is in. Your folder is on its way.")).toBeVisible();

  // One that gives up, while a number is half typed: one line there, nothing on the other page.
  await mock.join({ name: "old-mac", ttlMs: 5000 });
  await settled(card(page, "old-mac"));
  await number(page, "old-mac").fill("4");
  await expect(card(page, "old-mac")).toHaveCount(0);
  await expect(card(second, "old-mac")).toHaveCount(0);
  await expect(toastWith(page, "old-mac stopped waiting.")).toBeVisible();
  await expect(toastWith(second, "old-mac")).toHaveCount(0);
  await second.close();
}

/** The keyboard alone, and what a screen reader meets: names, a focus ring, the field first where there are keys. */
export async function byKeyboard(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await openSignedIn(page, mock, "/#/settings");
  const id = await mock.join();
  const dialog = card(page);
  await settled(dialog);
  await expect(number(page)).toHaveAccessibleDescription("A Mac. Type the number it shows.");
  await expect(dialog.getByRole("heading", { level: 2 })).toHaveText("Add MacBook-Air?");
  if (page.viewportSize()!.width >= 768) await expect(number(page)).toBeFocused();
  await named(dialog);
  await number(page).fill("482");
  await readable(page, dialog, "the card");
  await keyboardReachesAll(page, dialog, browserName);
  await noSidewaysScroll(page);
  await number(page).focus();
  await page.keyboard.press("Enter");
  await expect(dialog.getByRole("status")).toContainText("MacBook-Air is checking the number.");
  await mock.joinStep("check", id);
  await expect(dialog).toHaveCount(0);
  await expect(toastWith(page, "MacBook-Air is in.")).toHaveAttribute("role", "status");
}

/**
 * Another computer asked first, with the same name: the card says that two ask. The owner's number is wrong there, and then
 * the card of his own computer comes. Not mine also takes back a yes whose number is still being checked.
 */
export async function twoComputers(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/settings");
  const first = await mock.join({ number: "117", agoMs: 180_000 });
  const own = await mock.join({ number: "490", via: "line", lineUsedTwice: true });
  const dialog = card(page);
  await expect(dialog).toContainText("Two computers ask. A Mac, asked 3 min ago. Type the number it shows.");
  await type(page, "490");
  await letIn(page).click();
  await expect(dialog).toContainText("is checking the number");
  expect((await mock.joinStep("check", first)).state).toBe("asks");
  await expect(dialog).toContainText("Two computers ask. A Mac, asked just now. Type the number it shows. Another computer used the same line: if yours shows no number, tap Not mine.");
  await readable(page, dialog, "two computers ask");
  await noSidewaysScroll(page);
  await type(page, "490");
  await letIn(page).click();
  await expect(dialog).toContainText("is checking the number");
  expect((await mock.joinStep("check", own)).state).toBe("joined");
  await expect(dialog).toContainText("That was not the number on MacBook-Air. Type the new one.");
  await type(page, "111");
  await letIn(page).click();
  await expect(dialog).toContainText("is checking the number");
  await readable(page, dialog, "the number is being checked");
  await page.waitForTimeout(750);
  await dialog.getByRole("button", { name: "Not mine" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(toastWith(page, "another page")).toHaveCount(0);
  expect((await joinsSent(mock)).at(-1)).toBe("POST /v1/join-requests/ID/deny");
  await page.goto("/#/");
  await expect(page.locator('[data-part^="join:"]')).toHaveCount(0);
}

/** A name is text, whatever it holds; two computers of one name say when they asked. */
export async function strangeNames(page: Page, mock: MockClient): Promise<void> {
  const name = '<img src=x onerror="window.hit=1">';
  await openSignedIn(page, mock, "/#/settings");
  await mock.join({ name, agoMs: 180_000 });
  const dialog = page.locator('[data-slot="join-card"]');
  await settled(dialog);
  await expect(dialog.getByRole("heading", { level: 2 })).toHaveText(`Add ${name}?`);
  await expect(dialog.locator("img")).toHaveCount(0);
  await noSidewaysScroll(page);
  await mock.join({ name });
  await expect(dialog).toContainText("Two computers ask. A Mac, asked 3 min ago. Type the number it shows.");
  await page.waitForTimeout(750);
  await dialog.getByRole("button", { name: "Not mine" }).click();
  await expect(dialog).toContainText("A Mac. Type the number it shows.");
  expect(await page.evaluate(() => (window as unknown as { hit?: number }).hit)).toBeUndefined();
}

/** The sheet with the line, from the list of machines; the card comes over it, and the sheet says who is in. */
export async function addAComputer(page: Page, mock: MockClient, browserName: string): Promise<void> {
  const said: string[] = [];
  page.on("console", (m) => said.push(m.text()));
  await openSignedIn(page, mock, "/#/machines");
  // An older hub takes no computer: the page offers nothing it could not do.
  await expect(page.locator('[data-slot="machine-row"]').first()).toBeVisible();
  await expect(page.locator('[data-slot="connect-row"]')).toHaveCount(0);
  await mock.connects(["computer"]);
  await page.locator('[data-slot="connect-row"]').getByRole("link", { name: "Add a computer" }).click();
  const sheet = addSheet(page);
  await settled(sheet);
  await expect(sheet).toHaveAccessibleDescription("A Mac or a Linux PC. One line in a terminal does it. Your files and conversations come along.");
  const space = ((await (await page.request.get("/v1/status")).json()) as { spaces: Array<{ name: string }> }).spaces[0]!.name;
  await expect(sheet.getByRole("group", { name: "Add a computer: command" })).toHaveText(`npx lunafold join ${space}`);
  await expect(sheet).toContainText("No Cloudflare sign-in on that computer?");
  await expect(sheet).toContainText(`Asks for ${await unlockOf(page)}.`);
  await expect(sheet).not.toContainText(/Windows PC|your setup/);
  await expect(door(page)).toHaveCount(0);
  await named(sheet);
  await readable(page, sheet, "add a computer");
  await keyboardReachesAll(page, sheet, browserName);
  await noSidewaysScroll(page);

  await sheet.getByRole("button", { name: "Use this line" }).click();
  await expect(door(page)).toHaveText(/^npx lunafold join \S+\/[A-Z2-9]{4}-[A-Z2-9]{4}$/);
  await expect(sheet).toContainText(/Works once, until \d+:\d\d/);
  const code = (await door(page).textContent())!.split("/")[1]!;
  await readable(page, sheet, "the line");
  await noSidewaysScroll(page);
  expect(await kept(page)).not.toContain(code);
  expect(said.join("\n")).not.toContain(code);
  expect((await mock.log()).map((r) => `${r.path} ${r.query} ${JSON.stringify(r.body)}`).join("\n")).not.toContain(code);

  // It is typed over there: the card comes over the sheet, and the line is used.
  const id = await mock.join({ via: "line" });
  await settled(card(page));
  if (page.viewportSize()!.width >= 768) await expect(number(page)).toBeFocused();
  await type(page, "482");
  await letIn(page).click();
  await expect(card(page)).toContainText("is checking the number");
  await mock.joinStep("check", id);
  await expect(card(page)).toHaveCount(0);
  await expect(sheet.locator('[data-slot="connect-state"]')).toContainText("MacBook-Air is in. Your folder is on its way.");
  // Once, not in a toast as well.
  await expect(toastWith(page, "is in")).toHaveCount(0);
  await expect(sheet).toContainText("This line has ended.");
  await sheet.getByRole("button", { name: "New line" }).click();
  await expect(door(page)).toBeVisible();
  expect(await door(page).textContent()).not.toContain(code);
  await sheet.getByRole("link", { name: "Open" }).click();
  await expect(page.locator('[data-slot="machine-page"] h1')).toHaveText("MacBook-Air");
  await page.goto("/#/machines?connect=1");
  await settled(addSheet(page));
  await expect(door(page)).toHaveCount(0);
}

/** One picture of every state, for LF_SHOTS_DIR. */
export async function pictures(page: Page, mock: MockClient, take: (scene: string) => Promise<void>): Promise<void> {
  await mock.home("busy");
  await mock.connects(["computer"]);
  await page.goto("/#/machines?connect=1");
  await settled(addSheet(page));
  await take("add-computer");
  await addSheet(page).getByRole("button", { name: "Use this line" }).click();
  await expect(door(page)).toBeVisible();
  await take("add-computer-line");
  const id = await mock.join({ via: "line" });
  await settled(card(page));
  await take("card");
  await type(page, "111");
  await take("card-number");
  await letIn(page).click();
  await expect(card(page)).toContainText("is checking the number");
  await take("card-checking");
  await mock.joinStep("check", id);
  await expect(card(page)).toContainText("Type the new one");
  await take("card-wrong");
  await card(page).getByRole("button", { name: "Close" }).click();
  await page.goto("/#/");
  await expect(page.locator(`[data-part="join:${id}"]`)).toBeVisible();
  await take("home");
  await page.locator(`[data-part="join:${id}"]`).getByRole("textbox").fill("739");
  await page.waitForTimeout(750);
  await page.locator(`[data-part="join:${id}"]`).getByRole("button", { name: /^Let it in/ }).click();
  await expect(card(page)).toContainText("is checking the number");
  await mock.joinStep("check", id);
  await expect(toastWith(page, "is in")).toBeVisible();
  await take("in");
  await mock.joinStep("hello", id);
  await page.goto("/#/machines");
  await expect(page.locator('[data-slot="machine-row"]').filter({ hasText: "MacBook-Air" })).toBeVisible();
  await take("machines");
}
