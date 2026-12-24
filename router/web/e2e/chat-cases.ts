import type { Locator, Page } from "@playwright/test";
import { confirmStepUp, expect, openSignedIn, UNLOCK, type MockClient } from "./fixtures.ts";
import { contrast, settled, tabKey, VIOLET, WHITE } from "./kit-cases.ts";
import { NS, S_DEMO, S_ELICIT, S_LAPTOP, S_LONG, S_MAIN } from "./mock/ids.ts";

// The rest of the chat in cases that hold at every size: the question card, the session menu, the new-session dialog,
// the Sessions screen, and live text over a subscribe in the middle of a reply. chat.spec.ts runs them at 390x844 in
// both phone browsers, chat.laptop.spec.ts at 1440x900, 1100x800 and 820x1180.

export type Size = "phone" | "tablet" | "laptop";

const chat = (id: string) => `/#/s/${id}`;
const css = (target: Locator, property: string) => target.evaluate((el, p) => getComputedStyle(el).getPropertyValue(p), property);
const height = async (target: Locator) => Math.round((await target.boundingBox())!.height);
const SCHEMES = ["dark", "light"] as const;

/** Nothing is wider than the window. */
async function fitsTheWindow(page: Page): Promise<void> {
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
}

/** Every text is readable: 4.5 to 1 at least. Asked again while a theme change still fades the colors over. */
async function readable(texts: Locator, what: string): Promise<void> {
  expect(await texts.count(), what).toBeGreaterThan(0);
  await expect.poll(async () => Math.min(...(await contrast(texts))), { message: what }).toBeGreaterThanOrEqual(4.5);
}

/** A part that is redone: not inside the old screens' wrapper and made of none of their class names. */
async function inTheNewLook(part: Locator): Promise<void> {
  expect(await part.evaluate((el) => el.closest(".lf-legacy") === null && el.querySelector(".lf-legacy, .btn, .field, .actions, .banner, .check, .input-card") === null)).toBe(true);
}

/** The focus moves on with the keyboard and the control it lands on shows a ring. */
async function tabTo(page: Page, browserName: string, target: Locator, what: string): Promise<void> {
  await page.keyboard.press(tabKey(browserName));
  await expect(target, what).toBeFocused();
  expect(await css(target, "box-shadow"), `${what}: focus ring`).not.toBe("none");
}

const answers = async (mock: MockClient, id: string) => (await mock.log()).filter((r) => r.method === "POST" && r.path.startsWith(`/v1/sessions/${id}/elicitations/`)).map((r) => r.body);

/**
 * The question card: the permission card's sibling. Its fields are the app's fields, a problem is said at its field,
 * every control is a keyboard stop with a ring, and an answer leaves the card as a line of history.
 */
export async function questionCard(page: Page, mock: MockClient, size: Size, browserName: string): Promise<void> {
  await openSignedIn(page, mock, chat(S_ELICIT));
  const card = page.getByRole("region", { name: "Question from the agent" });
  await expect(card).toContainText("Which branch should I push to?");
  await inTheNewLook(card);
  // The same frame as the permission card: a rounded card in the chat's column, inside the window.
  const frame = card.locator('[data-slot="card"]');
  expect(await css(frame, "border-top-left-radius")).toBe("16px");
  const column = (await page.locator('[data-slot="chat"]').locator("xpath=..").boundingBox())!;
  const box = (await card.boundingBox())!;
  expect(box.x).toBeGreaterThanOrEqual(column.x);
  expect(box.x + box.width).toBeLessThanOrEqual(column.x + column.width + 1);
  await fitsTheWindow(page);
  // The fields carry the agent's titles; the one that needs an answer says so in a word.
  const branch = card.getByLabel("Branch");
  const tag = card.getByLabel("Tag");
  const notify = card.getByLabel("Notify the team");
  await expect(branch).toHaveAccessibleName("Branch (required)");
  await expect(branch).toHaveAttribute("aria-required", "true");
  await expect(tag).toHaveAccessibleName("Tag");
  await expect(notify).toBeChecked();
  const submit = card.getByRole("button", { name: "Submit" });
  const decline = card.getByRole("button", { name: "Decline" });
  const cancel = card.getByRole("button", { name: "Cancel" });
  // One size for fields and buttons: 44 px for a thumb, 40 px from 640 px. The main button is the brand's violet.
  for (const control of [branch, tag, submit, decline, cancel]) expect(await height(control)).toBe(size === "phone" ? 44 : 40);
  expect(await css(submit, "background-color")).toBe(VIOLET);
  expect(await css(submit, "color")).toBe(WHITE);
  const [s, d, c] = [(await submit.boundingBox())!, (await decline.boundingBox())!, (await cancel.boundingBox())!];
  if (size === "phone") {
    // Under each other, each as wide as the card's inside.
    expect(Math.round(s.width)).toBe(Math.round(d.width));
    expect(d.y).toBeGreaterThan(s.y + s.height);
    expect(c.y).toBeGreaterThan(d.y + d.height);
  } else {
    // In a row, and the fields keep to a width one reads at a glance.
    expect(Math.round(d.y)).toBe(Math.round(s.y));
    expect(Math.round(c.y)).toBe(Math.round(s.y));
    expect((await tag.boundingBox())!.width).toBeLessThanOrEqual(448);
  }
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(card.locator('label, [data-slot="question-text"], p, button, [data-slot="card"] > div:first-child'), `${scheme} question card text`);
  }
  // A Submit with problems sends nothing. Each problem is read out, describes its field, and the first field with
  // one has the focus.
  await tag.fill("v");
  await submit.click();
  await expect(card.getByRole("alert")).toHaveText(["Required", "At least 2 characters"]);
  await expect(branch).toHaveAttribute("aria-invalid", "true");
  await expect(branch).toHaveAccessibleDescription("Required");
  await expect(tag).toHaveAccessibleDescription("At least 2 characters");
  await expect(branch).toBeFocused();
  expect(await answers(mock, S_ELICIT)).toEqual([]);
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(card.locator('[data-slot="field-error"]'), `${scheme} problem text`);
  }
  // From there the keyboard reaches every control in order, and each shows where the focus is.
  await tabTo(page, browserName, tag, "Tag");
  await tabTo(page, browserName, notify, "Notify the team");
  await tabTo(page, browserName, submit, "Submit");
  await tabTo(page, browserName, decline, "Decline");
  await tabTo(page, browserName, cancel, "Cancel");
  await fitsTheWindow(page);
  // Decline is an answer: the card stays as a line of history, without its form.
  await decline.click();
  await expect(card).toContainText("Declined");
  await expect(card.getByRole("button")).toHaveCount(0);
  await expect(card.locator("input, select")).toHaveCount(0);
  expect(await answers(mock, S_ELICIT)).toEqual([{ response: { action: "decline" } }]);
}

/**
 * The session menu: rows that say what they are called and what they do, in the dialog that names the session. Rename
 * is a step of the same dialog: its field takes the focus, Back leaves it unsaved, Enter saves.
 */
export async function sessionMenu(page: Page, mock: MockClient, size: Size, browserName: string): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(page.getByRole("region", { name: "Permission request" })).toBeVisible();
  // Opened with the keyboard: Safari gives a clicked button no focus, and the dialog gives the focus back to what had it.
  const opener = page.getByRole("button", { name: "Session actions" });
  await opener.focus();
  await page.keyboard.press("Enter");
  const menu = page.getByRole("dialog", { name: "Session" });
  await settled(menu);
  await inTheNewLook(menu);
  await expect(menu).toHaveAccessibleDescription("Add rate limiting to the API");
  const rows = menu.locator('[data-slot="menu-action"]');
  expect(await rows.evaluateAll((els) => els.map((el) => el.getAttribute("aria-label")))).toEqual(["Switch to laptop", "Rename", "Archive", "Resume here", "Delete forever"]);
  await expect(menu.getByRole("button", { name: "Archive" })).toHaveAccessibleDescription("Takes it out of the list. You find it again under Archived.");
  await expect(menu.getByRole("button", { name: "Delete forever" })).toHaveAccessibleDescription("Removes the session, its events and its agent files. This cannot be undone.");
  // Each row is a full-width target a thumb can hit, and the one that cannot be undone stands apart, below a line.
  const inside = (await menu.locator('[data-slot="modal-body"]').boundingBox())!;
  for (const b of await rows.evaluateAll((els) => els.map((el) => el.getBoundingClientRect().toJSON() as { width: number; height: number }))) {
    expect(b.height).toBeGreaterThanOrEqual(44);
    expect(b.width).toBeGreaterThan(inside.width - 60);
  }
  await expect(menu.getByRole("separator")).toBeVisible();
  expect((await menu.getByRole("separator").boundingBox())!.y).toBeGreaterThan((await rows.nth(3).boundingBox())!.y);
  expect((await menu.getByRole("separator").boundingBox())!.y).toBeLessThan((await rows.nth(4).boundingBox())!.y);
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(menu.locator('h2, p, [data-slot="menu-action"] span.block'), `${scheme} session menu text`);
  }
  await fitsTheWindow(page);
  // The keyboard walks the rows, each with a ring.
  await menu.focus();
  await tabTo(page, browserName, menu.getByRole("button", { name: "Switch to laptop" }), "Switch to laptop");
  await tabTo(page, browserName, menu.getByRole("button", { name: "Rename" }), "Rename");
  // Rename: the field has the focus and says what an empty title does.
  await page.keyboard.press("Enter");
  const title = menu.getByLabel("Title");
  await expect(title).toBeFocused();
  await expect(title).toHaveAccessibleDescription("Leave it empty to go back to the agent's title.");
  expect(await height(title)).toBe(size === "phone" ? 44 : 40);
  // Back returns to the actions and saves nothing.
  await title.fill("Not saved");
  await menu.getByRole("button", { name: "Back" }).click();
  await expect(rows).toHaveCount(5);
  expect((await mock.log()).filter((r) => r.method === "PATCH")).toEqual([]);
  // Enter in the field saves, the dialog closes and the focus is back on the button that opened it.
  await menu.getByRole("button", { name: "Rename" }).click();
  await menu.getByLabel("Title").fill("Rate limits for the public API");
  await page.keyboard.press("Enter");
  await expect(menu).toHaveCount(0);
  await expect(page.locator('[data-slot="screen-header"]')).toContainText("Rate limits for the public API");
  expect((await mock.log()).filter((r) => r.method === "PATCH").map((r) => [r.path, r.body])).toEqual([[`/v1/sessions/${S_DEMO}`, { title: "Rate limits for the public API" }]]);
  await expect(opener).toBeFocused();
}

/**
 * The new-session dialog: the app's fields with their hints, a folder that is no path is said at its field, and the
 * wait for the session is the same dialog, where the request can still be cancelled.
 */
export async function newSessionDialog(page: Page, mock: MockClient, size: Size): Promise<void> {
  // The mode it starts in approves by itself on the laptop, where the session starts: the passkey for it is fresh.
  await openSignedIn(page, mock, "/#/sessions", { stepUp: true });
  // The one New session button: the screen's own on a phone, the sidebar's from 768 px.
  const opener = page.getByRole("button", { name: "New session" });
  await opener.focus();
  await page.keyboard.press("Enter");
  const dialog = page.getByRole("dialog", { name: "New session" });
  await settled(dialog);
  await inTheNewLook(dialog);
  const space = dialog.getByLabel("Space");
  const folder = dialog.getByLabel("Folder");
  const mode = dialog.getByLabel("Permission mode");
  const prompt = dialog.getByLabel("First prompt");
  const start = dialog.getByRole("button", { name: "Start session" });
  await expect(space.locator("option")).toHaveText(["Projects", "Notes"]);
  await expect(folder).toHaveAccessibleDescription("A folder inside the space, for example projects/app.");
  for (const control of [space, folder, mode, start]) expect(await height(control)).toBe(size === "phone" ? 44 : 40);
  expect(await css(start, "background-color")).toBe(VIOLET);
  expect(await css(start, "color")).toBe(WHITE);
  // The mode's hint is the chat's mode picker's wording, and promises no silence. The sheet starts on the mode that
  // asks and offers no "Agent default", so starting a session stays one tap (D-341).
  await expect(mode).toHaveValue("default");
  await expect(mode.locator("option")).toHaveText(["Ask me", "Accept edits", "Plan", "Auto mode", "Bypass permissions"]);
  await expect(mode).toHaveAccessibleDescription("Claude asks before it edits a file or runs a command.");
  await mode.selectOption("acceptEdits");
  await expect(mode).toHaveAccessibleDescription("Approves edits and simple file commands. Other commands still ask you.");
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(dialog.locator("h2, label, p, button:not([aria-label])"), `${scheme} new-session text`);
  }
  // A folder that is no path: said at the field, and there is nothing to start.
  await folder.fill("../secrets");
  await expect(folder).toHaveAttribute("aria-invalid", "true");
  await expect(folder).toHaveAccessibleDescription(/^Not a valid path/);
  await expect(start).toBeDisabled();
  await folder.fill("docs");
  await expect(folder).not.toHaveAttribute("aria-invalid", "true");
  await expect(start).toBeEnabled();
  await fitsTheWindow(page);
  await expect(prompt).toHaveAttribute("placeholder", "What should the agent do?");
  // No runner takes the request: every poll finds it pending, until the owner cancels it.
  let request: Record<string, unknown> = {};
  const cancelled: string[] = [];
  await page.route("**/v1/session-requests/*", async (route) => {
    if (route.request().method() === "DELETE") {
      cancelled.push(new URL(route.request().url()).pathname);
      request = { ...request, state: "cancelled" };
    }
    await route.fulfill({ json: request });
  });
  await dialog.evaluate((el) => el.setAttribute("data-seen", "the form"));
  const created = page.waitForResponse((r) => new URL(r.url()).pathname === "/v1/sessions" && r.request().method() === "POST");
  await start.click();
  request = (await (await created).json()) as Record<string, unknown>;
  const posts = (await mock.log()).filter((r) => r.method === "POST" && r.path === "/v1/sessions");
  expect(posts.map((r) => r.body)).toMatchObject([{ agent: "claude", spaceId: NS, cwd: "docs", prompt: null, agentModeId: "acceptEdits" }]);
  // The same dialog goes on as the wait: it says what it waits for, and that closing it stops nothing.
  const waiting = page.getByRole("dialog", { name: "Starting a session" });
  await expect(waiting).toHaveAttribute("data-seen", "the form");
  await inTheNewLook(waiting);
  await expect(waiting.getByRole("status")).toHaveText("Starting…");
  await expect(waiting).toContainText("You can close this; it keeps starting and shows up in the list.");
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(waiting.locator("h2, p, button:not([aria-label])"), `${scheme} starting text`);
  }
  await waiting.getByRole("button", { name: "Cancel" }).click();
  await expect(waiting.getByRole("status")).toHaveText("Cancelled.");
  expect(cancelled).toEqual([`/v1/session-requests/${String(request.requestId)}`]);
  await expect(waiting.getByRole("button", { name: "Cancel" })).toHaveCount(0);
  await waiting.getByRole("button", { name: "Close", exact: true }).first().click();
  await expect(waiting).toHaveCount(0);
  await expect(opener).toBeFocused();
  await page.unroute("**/v1/session-requests/*");
}

const WAITING = [S_DEMO, S_ELICIT, S_MAIN, S_LAPTOP];

/**
 * The Sessions screen beside the sidebar: the overview the sidebar has no room for. What needs an answer first, and
 * for every session where it runs, in lines of one table that use the width. `time` says whether the list is wide
 * enough for the column of the last activity.
 */
export async function sessionsOverview(page: Page, mock: MockClient, time: "column" | "under the title", browserName: string): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock);
  const main = page.getByRole("main");
  const rows = main.locator('[data-slot="session-row"]');
  await expect(rows).toHaveCount(7);
  // The sidebar has the New session button; the screen does not repeat it.
  await expect(page.locator('[data-slot="sidebar"]')).toBeVisible();
  await expect(page.getByRole("button", { name: "New session" })).toHaveCount(1);
  await expect(main.getByRole("button", { name: "New session" })).toHaveCount(0);
  // What needs an answer comes first, in a table of its own.
  const waiting = main.locator('[data-slot="sessions-waiting"]');
  const recent = main.locator('[data-slot="sessions-recent"]');
  await expect(waiting.getByRole("heading")).toHaveText("Needs your answer");
  await expect(waiting.locator('[data-slot="session-row"]')).toHaveText([/^Add rate limiting to the API/, /^Push the release branch/, /^Fix the sync debounce/, /^Run the migration on the laptop/]);
  await expect(waiting.locator('[data-slot="session-row"]')).toContainText(["1 waiting", "1 waiting", "1 waiting", "1 waiting"]);
  await expect(recent.getByRole("heading")).toHaveText("Recent");
  expect((await recent.boundingBox())!.y).toBeGreaterThan((await waiting.boundingBox())!.y);
  // Where each runs, in words, in a column that lines up over both tables; the last one waits for the cloud machine.
  const where = rows.locator('[data-slot="session-where"]');
  await expect(where).toHaveText(["Cloud machine", "Your laptop", "Cloud machine", "Your laptop", "Not on a machine", "Cloud machine", "Cloud machine"]);
  expect(new Set(await where.evaluateAll((els) => els.map((el) => Math.round(el.getBoundingClientRect().left)))).size).toBe(1);
  // The last activity has its own column where the list is wide enough; else it stands under the title.
  const active = rows.locator('[data-slot="session-active"]');
  if (time === "column") {
    await expect(active.first()).toHaveText("just now");
    expect(new Set(await active.evaluateAll((els) => els.map((el) => Math.round(el.getBoundingClientRect().left)))).size).toBe(1);
    await expect(rows.first()).not.toContainText("just now ·", { useInnerText: true });
  } else {
    await expect(active.first()).toBeHidden();
    await expect(rows.first()).toContainText("just now · Projects · shop");
  }
  // The lines are one table that uses the width the screen has, not a column in the middle of an empty page.
  const list = waiting.locator('[data-slot="session-list"]');
  expect(await css(list, "border-top-left-radius")).toBe("16px");
  expect(await css(rows.first(), "border-top-left-radius")).toBe("0px");
  const room = (await main.boundingBox())!;
  const table = (await list.boundingBox())!;
  expect(table.width).toBeGreaterThan(Math.min(room.width, 1152) - 60);
  expect(Math.round((await rows.first().boundingBox())!.width)).toBe(Math.round(table.width - 2));
  await fitsTheWindow(page);
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(main.locator('h1, h2, [data-slot="session-row"] span.truncate, [data-slot="session-row"] [data-slot="badge"], [role="group"] button'), `${scheme} sessions text`);
  }
  // A line is a link. The keyboard reaches it, its ring is drawn inside the table, and Enter opens the session.
  await rows.nth(1).focus();
  await page.keyboard.press(`Shift+${tabKey(browserName)}`);
  await expect(rows.first()).toBeFocused();
  expect(await css(rows.first(), "box-shadow")).toContain("inset");
  await page.emulateMedia({ reducedMotion: "reduce" });
  expect(parseFloat(await css(rows.first(), "transition-duration"))).toBeLessThan(0.001);
  await page.emulateMedia({ reducedMotion: "no-preference" });
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL(new RegExp(`#/s/${S_DEMO}$`));
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("Add rate limiting to the API");
  await page.goBack();
  await expect(rows).toHaveCount(7);
  // Nothing waits: the overview says so, and the other sessions follow.
  for (const id of WAITING) await mock.patchSession(id, { state: "idle", currentTurn: null, permissions: [], elicitations: [] });
  await expect(waiting).toHaveText(/No session is waiting for you\.$/);
  await expect(waiting.locator('[data-slot="session-row"]')).toHaveCount(0);
  await expect(recent.locator('[data-slot="session-row"]')).toHaveCount(7);
  await expect(recent.getByRole("heading")).toBeVisible();
  // One workspace, and the archived sessions: what the sidebar does not have.
  await main.getByRole("group", { name: "Workspace" }).getByRole("button", { name: "Notes" }).click();
  await expect(rows).toHaveCount(0);
  await expect(main.getByRole("button", { name: "Start a session" })).toBeVisible();
  await main.getByRole("group", { name: "Workspace" }).getByRole("button", { name: "All spaces" }).click();
  await mock.patchSession(S_LONG, { archived: true });
  await expect(rows).toHaveCount(6);
  await main.getByRole("group", { name: "Which sessions" }).getByRole("button", { name: "Archived" }).click();
  await expect(rows).toHaveText([/^Long refactor/]);
  await expect(rows.locator('[data-slot="session-where"]')).toHaveText("Cloud machine");
  await fitsTheWindow(page);
}

/** On a phone the Sessions screen is the list of cards as it was: its own New session button, no table. */
export async function sessionsOnAPhone(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock);
  const main = page.getByRole("main");
  const rows = main.locator('[data-slot="session-row"]');
  await expect(rows).toHaveCount(7);
  await expect(main.getByRole("button", { name: "New session" })).toBeVisible();
  await expect(page.getByRole("button", { name: "New session" })).toHaveCount(1);
  // Cards under each other: each rounded on its own, the time, the workspace and the folder under the title.
  expect(await css(rows.first(), "border-top-left-radius")).toBe("16px");
  await expect(rows.first()).toContainText("just now · Projects · shop");
  await expect(rows.locator('[data-slot="session-where"]').first()).toBeHidden();
  await expect(rows.locator('[data-slot="session-active"]').first()).toBeHidden();
  const boxes = await rows.evaluateAll((els) => els.map((el) => el.getBoundingClientRect().toJSON() as { x: number; y: number; width: number; height: number }));
  for (const [i, b] of boxes.entries()) {
    expect(Math.round(b.width)).toBe(366);
    if (i > 0 && i !== 4) expect(Math.round(b.y - (boxes[i - 1]!.y + boxes[i - 1]!.height))).toBe(8);
  }
  await fitsTheWindow(page);
  // With nothing waiting the list starts with its sessions: no line about it and no heading over the one list.
  for (const id of WAITING) await mock.patchSession(id, { state: "idle", currentTurn: null, permissions: [], elicitations: [] });
  await expect(main.getByText("Needs your answer")).toBeHidden();
  await expect(main.getByText("No session is waiting for you.")).toBeHidden();
  await expect(main.getByRole("heading", { name: "Recent" })).toBeHidden();
  await expect(rows).toHaveCount(7);
}

/**
 * On a phone a session's state is a small chip under its title, before the time, as in the sidebar: no chip takes
 * room from a title, and every title of the list shows whole.
 */
export async function chipUnderTheTitle(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock);
  const rows = page.getByRole("main").locator('[data-slot="session-row"]');
  await expect(rows).toHaveCount(7);
  const titles = rows.locator("span.truncate.font-semibold");
  await expect(titles).toHaveCount(7);
  for (const t of await titles.all()) expect(await t.evaluate((el) => el.scrollWidth <= el.clientWidth), await t.innerText()).toBe(true);
  const row = rows.filter({ hasText: "Run the migration on the laptop" });
  const chip = row.locator('[data-slot="badge"]').filter({ visible: true });
  await expect(chip).toHaveCount(1);
  await expect(chip).toHaveText("1 waiting");
  const [t, c] = [(await row.locator("span.truncate.font-semibold").boundingBox())!, (await chip.boundingBox())!];
  expect(c.y).toBeGreaterThanOrEqual(t.y + t.height - 1);
  expect(Math.abs(c.x - t.x)).toBeLessThanOrEqual(1);
  expect(Math.round(c.height)).toBe(18);
  // An idle session has no chip, and its line starts with the time.
  await expect(rows.filter({ hasText: "Long refactor" }).locator('[data-slot="badge"]').filter({ visible: true })).toHaveCount(0);
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(rows.locator('[data-slot="badge"]').filter({ visible: true }), `${scheme} chips under the titles`);
  }
}

const liveMessage = (page: Page) => page.locator('[data-live="true"]');
const chunk = (n: number, text: string) => ({ n, ts: 1_797_431_400_000 + n, update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text }, messageId: "msg_live" } });

/** A chat opened in the middle of a reply shows what was written so far: the router sends its recent live frames again. */
export async function openedInTheMiddleOfAReply(page: Page, mock: MockClient): Promise<void> {
  // The reply began before this page looked at the session.
  await mock.patchSession(S_LONG, { state: "running", currentTurn: { turnId: "trn_live", startedAt: Date.now(), promptId: null } });
  await mock.ephemeral(S_LONG, [chunk(1, "The limiter ")]);
  await mock.ephemeral(S_LONG, [chunk(2, "is in.")]);
  await openSignedIn(page, mock, chat(S_LONG));
  await expect(page.getByText("Step 450 of the long refactor.")).toBeVisible();
  await expect(liveMessage(page)).toHaveText("The limiter is in.");
  await expect(page.locator('[data-slot="working-line"]')).toHaveText("Claude is writing");
  // The socket drops and comes back: the text is there once, not twice and not gone.
  await mock.closeViewers(1001);
  await expect.poll(async () => (await mock.frames()).filter((f) => f.type === "session.subscribe" && f.sessionId === S_LONG).length, { timeout: 10_000 }).toBe(2);
  await mock.ephemeral(S_LONG, [chunk(3, " Tests next.")]);
  await expect(liveMessage(page)).toHaveText("The limiter is in. Tests next.");
  // The turn ends. The router keeps its live frames for an hour and sends them to a page that subscribes afterwards:
  // the page knows them for a turn that is over and shows the message once, as its record.
  await mock.emit(S_LONG, "acp.update", "msg:msg_live:0", { update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text: "The limiter is in. Tests next." }, messageId: "msg_live" }, source: "transcript", promptId: null, recordUuid: null, truncated: null });
  await mock.emit(S_LONG, "turn.ended", "turn:trn_live:end", { turnId: "trn_live", stopReason: "end_turn", error: null });
  await mock.patchSession(S_LONG, { state: "idle", currentTurn: null });
  await expect(liveMessage(page)).toHaveCount(0);
  await page.reload();
  await expect(page.locator('[data-slot="msg-assistant"]').last()).toHaveText("The limiter is in. Tests next.");
  await expect(liveMessage(page)).toHaveCount(0);
}

/**
 * A subscribe sent in the middle of a reply (a gap in the events) keeps the live text in order. The viewer socket runs
 * through the test, which loses one frame on its way to the page and holds the page's subscribe back, so that a live
 * frame is on its way while the subscribe is: the moment the page used to get wrong.
 */
export async function liveTextOverASubscribe(page: Page, mock: MockClient): Promise<void> {
  const gate: { loseNextEvents: boolean; holdNextSubscribe: boolean; sendHeld: (() => void) | null } = { loseNextEvents: false, holdNextSubscribe: false, sendHeld: null };
  await page.routeWebSocket(/\/v1\/ws\/view$/, (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((message) => {
      if (gate.holdNextSubscribe && typeof message === "string" && message.includes('"session.subscribe"')) {
        gate.holdNextSubscribe = false;
        gate.sendHeld = () => server.send(message);
        return;
      }
      server.send(message);
    });
    server.onMessage((message) => {
      if (gate.loseNextEvents && typeof message === "string" && message.includes('"session.events"') && message.includes('"replay":null')) {
        gate.loseNextEvents = false;
        return;
      }
      ws.send(message);
    });
  });
  await openSignedIn(page, mock, chat(S_LONG));
  await expect(page.getByText("Step 450 of the long refactor.")).toBeVisible();
  // Every text the live message shows, in order.
  await page.evaluate(() => {
    const seen: string[] = [];
    (window as unknown as { __live: string[] }).__live = seen;
    new MutationObserver(() => {
      const text = (document.querySelector('[data-live="true"]')?.textContent ?? "").trim();
      if (text && seen[seen.length - 1] !== text) seen.push(text);
    }).observe(document.body, { childList: true, subtree: true, characterData: true });
  });
  await mock.patchSession(S_LONG, { state: "running", currentTurn: { turnId: "trn_live", startedAt: Date.now(), promptId: null } });
  await mock.ephemeral(S_LONG, [chunk(1, "One, ")]);
  await mock.ephemeral(S_LONG, [chunk(2, "two, ")]);
  await expect(liveMessage(page)).toHaveText("One, two,");
  // Event 451 is lost on its way; 452 shows the gap and the page subscribes again from 450. The test holds that
  // subscribe back.
  const tool = (key: string, update: Record<string, unknown>) => mock.emit(S_LONG, "acp.update", key, { update, source: "transcript", promptId: null, recordUuid: null, truncated: null });
  gate.loseNextEvents = true;
  gate.holdNextSubscribe = true;
  await tool("tool:toolu_gap", { sessionUpdate: "tool_call", toolCallId: "toolu_gap", title: "Read ratelimit.go", kind: "read", status: "pending" });
  await tool("tool:toolu_gap:result", { sessionUpdate: "tool_call_update", toolCallId: "toolu_gap", status: "completed" });
  await expect.poll(() => gate.sendHeld !== null).toBe(true);
  // The router has not read the subscribe yet and relays the next piece of the reply: it continues the text.
  await mock.ephemeral(S_LONG, [chunk(3, "three")]);
  await expect(liveMessage(page)).toHaveText("One, two, three");
  // Now the subscribe arrives: the ack, the missing events, the live frames again from the first, then the next piece.
  gate.sendHeld!();
  await expect(page.locator('[data-slot="tool-row"]')).toContainText("Read ratelimit.go");
  await mock.ephemeral(S_LONG, [chunk(4, ", four")]);
  await expect(liveMessage(page)).toHaveText("One, two, three, four");
  expect((await mock.frames()).filter((f) => f.type === "session.subscribe" && f.sessionId === S_LONG).map((f) => f.sinceSeq)).toEqual([450, 450]);
  // At no moment did the page show the pieces in another order.
  const seen = await page.evaluate(() => (window as unknown as { __live: string[] }).__live);
  expect(seen.length).toBeGreaterThanOrEqual(3);
  for (const text of seen) expect("One, two, three, four".startsWith(text), `live text ${JSON.stringify(text)}`).toBe(true);
}

// The mode picker on the hub's route (files-api.md §10.9, D-143).

const picker = (page: Page) => page.locator('[data-slot="mode-picker"]');
const messages = (page: Page) => page.locator('[data-slot="chat"]');
const toastWith = (page: Page, text: string) => page.locator('[data-slot="toast"]').filter({ hasText: text });
const modeCalls = async (mock: MockClient, id: string) => (await mock.log()).filter((r) => r.method === "POST" && r.path === `/v1/sessions/${id}/agent-mode`).map((r) => r.body);

/** Opens the picker's menu and picks a mode by its name. */
async function pickMode(page: Page, name: string): Promise<void> {
  await picker(page).click();
  const menu = page.getByRole("menu");
  await settled(menu);
  await menu.getByRole("menuitemradio", { name: new RegExp(`^${name}`) }).click();
  await expect(menu).toHaveCount(0);
}

/** Records every state the picker shows from now on ("changing", "waiting" or "" for none). */
export async function watchPicker(page: Page): Promise<() => Promise<string[]>> {
  await page.evaluate(() => {
    const seen: string[] = [];
    (window as unknown as { __picker: string[] }).__picker = seen;
    const note = () => {
      const state = document.querySelector('[data-slot="mode-picker"]')?.getAttribute("data-state-change") ?? "";
      if (seen[seen.length - 1] !== state) seen.push(state);
    };
    note();
    new MutationObserver(note).observe(document.body, { subtree: true, attributes: true, attributeFilter: ["data-state-change"], childList: true });
  });
  return () => page.evaluate(() => (window as unknown as { __picker: string[] }).__picker);
}

/**
 * A session its machine holds: a pick shows as "Changing…" until the agent runs in it, then by its name. A refusal
 * leaves the mode as it was, with the device's word in the chat and in a toast. The picker is a keyboard stop with a
 * ring, its menu reads in both themes and fits the window.
 */
export async function modeOnItsMachine(page: Page, mock: MockClient, size: Size, browserName: string): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  const mode = picker(page);
  await expect(mode).toHaveAccessibleName("Mode: Accept edits. Change mode");
  await inTheNewLook(mode);
  // A phone's header has room for the mark; from 640 px the picker names the mode.
  if (size === "phone") expect((await mode.boundingBox())!.width).toBeLessThanOrEqual(64);
  else await expect(mode).toHaveText("Accept edits");
  // The keyboard reaches it from the session's actions and opens its menu; Escape gives the focus back.
  await page.getByRole("button", { name: "Session actions" }).focus();
  await page.keyboard.press(`Shift+${tabKey(browserName)}`);
  await expect(mode).toBeFocused();
  expect(await css(mode, "box-shadow"), "focus ring").not.toBe("none");
  await page.keyboard.press("Enter");
  const menu = page.getByRole("menu");
  await settled(menu);
  await expect(menu.getByRole("menuitemradio", { name: /^Accept edits/ })).toHaveAttribute("aria-checked", "true");
  await fitsTheWindow(page);
  expect((await menu.boundingBox())!.x).toBeGreaterThanOrEqual(0);
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(menu.locator('[data-slot="dropdown-menu-label"], [role="menuitemradio"] .grid > span, p'), `${scheme} mode menu text`);
  }
  await page.keyboard.press("Escape");
  await expect(menu).toHaveCount(0);
  await expect(mode).toBeFocused();
  // A pick: "Changing…" until the agent runs in it, then its name. The agent's record of it is in the chat.
  const states = await watchPicker(page);
  await pickMode(page, "Plan");
  await expect(mode).toHaveAccessibleName("Mode: Plan. Change mode");
  expect(await states()).toEqual(["", "changing", ""]);
  expect(await modeCalls(mock, S_DEMO)).toEqual([{ agentModeId: "plan" }]);
  await expect(messages(page)).toContainText("Mode: Plan");
  // The device refuses the next pick: the mode stays, and its word is in the chat and in a toast (the chat may be
  // scrolled far from its end).
  await mock.patchSession(S_DEMO, { mockRefuseAgentMode: 'The agent went to the mode "plan", not "acceptEdits".' });
  await pickMode(page, "Accept edits");
  const notice = messages(page).locator('[data-slot="chat-notice"]').filter({ hasText: "Mode not changed" });
  await expect(notice).toContainText('The agent went to the mode "plan", not "acceptEdits".');
  await expect(toastWith(page, 'Mode not changed. The agent went to the mode "plan", not "acceptEdits".')).toBeVisible();
  await expect(mode).toHaveAccessibleName("Mode: Plan. Change mode");
  expect(await modeCalls(mock, S_DEMO)).toEqual([{ agentModeId: "plan" }, { agentModeId: "acceptEdits" }]);
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(notice, `${scheme} refusal notice`);
  }
  await fitsTheWindow(page);
}

/**
 * Accept edits approves by itself: on the laptop the passkey comes first, then the one request; a mode that asks
 * first needs none. The router decides by the device that would run the session, so its 403 asks too. What it
 * refuses is said in words, and the picker shows the mode as it was.
 */
export async function modeAsksFirst(page: Page, mock: MockClient): Promise<void> {
  await mock.patchSession(S_LAPTOP, { canSetAgentMode: true });
  await openSignedIn(page, mock, chat(S_LAPTOP));
  const mode = picker(page);
  await expect(mode).toHaveAccessibleName("Mode: Ask me. Change mode");
  await mode.click();
  const menu = page.getByRole("menu");
  await settled(menu);
  await expect(menu).toContainText(new RegExp(`On your laptop, Accept edits asks for ${UNLOCK.source} too\\.`));
  await menu.getByRole("menuitemradio", { name: /^Accept edits/ }).click();
  await confirmStepUp(page);
  await expect(mode).toHaveAccessibleName("Mode: Accept edits. Change mode");
  expect(await modeCalls(mock, S_LAPTOP)).toEqual([{ agentModeId: "acceptEdits" }]);
  // Back to a mode that asks first: no passkey.
  await mock.staleStepUp();
  await pickMode(page, "Ask me");
  await expect(mode).toHaveAccessibleName("Mode: Ask me. Change mode");
  await expect(page.getByRole("dialog", { name: "Confirm it is you" })).toHaveCount(0);
  expect(await modeCalls(mock, S_LAPTOP)).toEqual([{ agentModeId: "acceptEdits" }, { agentModeId: "default" }]);

  // A session the page has on the cloud machine, which the router would run on the laptop: its 403 asks for the passkey.
  await mock.patchSession(S_MAIN, { canSetAgentMode: true });
  await page.goto(chat(S_MAIN));
  await expect(mode).toHaveAccessibleName("Mode: Ask me. Change mode");
  await mock.fail({ method: "POST", path: `/v1/sessions/${S_MAIN}/agent-mode`, status: 403, code: "step_up_required" });
  await pickMode(page, "Accept edits");
  await confirmStepUp(page);
  await expect(mode).toHaveAccessibleName("Mode: Accept edits. Change mode");
  expect(await modeCalls(mock, S_MAIN)).toEqual([{ agentModeId: "acceptEdits" }, { agentModeId: "acceptEdits" }]);
  // What the router refuses is said in words; the mode stays.
  await mock.fail({ method: "POST", path: `/v1/sessions/${S_MAIN}/agent-mode`, status: 409, code: "invalid_state", details: { state: "handoff" } });
  await pickMode(page, "Plan");
  await expect(toastWith(page, "The session is starting or moving. Pick the mode again in a moment.")).toBeVisible();
  await expect(mode).toHaveAccessibleName("Mode: Accept edits. Change mode");
  await mock.fail({ method: "POST", path: `/v1/sessions/${S_MAIN}/agent-mode`, status: 422, code: "invalid_request", details: { field: "agentModeId", reason: "not_offered" } });
  await pickMode(page, "Plan");
  await expect(toastWith(page, "Claude does not offer this mode in this session.")).toBeVisible();
  await expect(mode).toHaveAccessibleName("Mode: Accept edits. Change mode");
}

/**
 * The router asks for the step-up by the device that would run the session, not by where the page shows it: an idle
 * session that never ran under Lunafold shows on no machine and runs next on its laptop (modes.md §1). A mode that
 * approves by itself asks for the passkey there, through the router's 403.
 */
export async function modeAsksByTheRunner(page: Page, mock: MockClient): Promise<void> {
  await mock.patchSession(S_LONG, { where: "none", canSetAgentMode: true });
  await openSignedIn(page, mock, chat(S_LONG));
  const mode = picker(page);
  await expect(mode).toHaveAccessibleName("Mode: Ask me. Change mode");
  await pickMode(page, "Accept edits");
  await confirmStepUp(page);
  await expect(mode).toHaveAccessibleName("Mode: Accept edits, applies with the next message. Change mode");
  expect(await modeCalls(mock, S_LONG)).toEqual([{ agentModeId: "acceptEdits" }, { agentModeId: "acceptEdits" }]);
}

/** With no device holding the session the router keeps the pick: it shows as chosen and applies with the next message. */
export async function modeWithTheNextMessage(page: Page, mock: MockClient): Promise<void> {
  await mock.patchSession(S_LONG, { canSetAgentMode: true });
  await openSignedIn(page, mock, chat(S_LONG));
  const mode = picker(page);
  await expect(mode).toHaveAccessibleName("Mode: Ask me. Change mode");
  await pickMode(page, "Plan");
  await expect(toastWith(page, "Plan applies with the next message.")).toBeVisible();
  await expect(mode).toHaveAccessibleName("Mode: Plan, applies with the next message. Change mode");
  await expect(messages(page)).not.toContainText("Mode: Plan");
  await mode.click();
  const menu = page.getByRole("menu");
  await settled(menu);
  await expect(menu.getByRole("menuitemradio", { name: /^Plan/ })).toHaveAttribute("aria-checked", "true");
  await expect(menu.locator('[data-slot="mode-note"]')).toHaveText("Plan applies with the next message.");
  await page.keyboard.press("Escape");
  // The next message takes it before its prompt runs.
  await page.getByRole("textbox", { name: "Message", exact: true }).fill("Plan the next step");
  await page.getByRole("button", { name: "Send" }).click();
  await expect(messages(page)).toContainText("Mode: Plan");
  await expect(mode).toHaveAccessibleName("Mode: Plan. Change mode");
}

// Round 4 of the new look: the chosen mode at a glance, and one glow in the chat.

/**
 * The mode menu marks the chosen mode with a violet check and a fill of its own, in both themes, where no row is under
 * the pointer or the keyboard. The other rows have no fill.
 */
export async function modeMenuMarksTheChoice(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await picker(page).click();
  const menu = page.getByRole("menu");
  await settled(menu);
  const items = menu.getByRole("menuitemradio");
  const chosen = menu.getByRole("menuitemradio", { name: /^Accept edits/ });
  await expect(chosen).toHaveAttribute("aria-checked", "true");
  // One check in the menu, beside the marks of the modes.
  const check = ".lucide-check";
  await expect(items.locator(check)).toHaveCount(1);
  expect((await chosen.locator(check).boundingBox())!.width).toBeGreaterThanOrEqual(14);
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    const fills = async () => items.evaluateAll((els, mark) => els.map((el) => [el.getAttribute("aria-checked"), getComputedStyle(el).backgroundColor, getComputedStyle(el.querySelector(mark) ?? el).color]), check);
    await expect
      .poll(async () => {
        const all = await fills();
        const [mark] = all.filter(([checked]) => checked === "true");
        const others = all.filter(([checked]) => checked !== "true");
        // A fill that is not see-through on the chosen row only, and a check that is violet, not grey: far more blue
        // than red or green.
        const [r, g, b] = mark![2]!.match(/\d+/g)!.map(Number) as [number, number, number];
        return { chosen: mark![1] !== "rgba(0, 0, 0, 0)", others: others.every(([, fill]) => fill === "rgba(0, 0, 0, 0)"), violet: b - Math.max(r, g) >= 60 };
      }, { message: `${scheme} mode menu` })
      .toEqual({ chosen: true, others: true, violet: true });
    await readable(chosen.locator(".grid > span"), `${scheme} chosen mode`);
  }
  await page.keyboard.press("Escape");
  await expect(menu).toHaveCount(0);
}

/**
 * One glow in the chat: the owner's bubble has none, the open permission card keeps its own. The agent's input on the
 * card is a box of its own, with an edge and a fill that differs from the card's wash, and its text reads.
 */
export async function oneGlowInTheChat(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  const card = page.locator('[data-slot="permission-card"] [data-slot="card"]');
  await expect(card).toBeVisible();
  const bubbles = messages(page).locator('[data-slot="msg-user"]');
  await expect(bubbles).toHaveCount(2);
  const input = card.locator("pre");
  await expect(input).toContainText('"command": "go test ./gateway/..."');
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    for (const shadow of await bubbles.evaluateAll((els) => els.map((el) => getComputedStyle(el).boxShadow))) expect(shadow, scheme).toBe("none");
    expect(await css(card, "box-shadow"), scheme).toMatch(/rgba?\((?!0, 0, 0, 0\))/);
    expect(parseFloat(await css(input, "border-top-width")), scheme).toBeGreaterThanOrEqual(1);
    expect(await css(input, "border-top-style"), scheme).toBe("solid");
    await expect.poll(async () => (await css(input, "background-color")) !== (await css(card, "background-color")), { message: scheme }).toBe(true);
    await readable(input, `${scheme} permission input`);
  }
}
