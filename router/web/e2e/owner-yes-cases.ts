import type { Locator, Page } from "@playwright/test";
import { watchPicker } from "./chat-cases.ts";
import { expect, openSignedIn, UNLOCK, type Authenticator, type MockClient } from "./fixtures.ts";
import { contrast, settled, tabKey, VIOLET } from "./kit-cases.ts";
import { S_DEMO, S_LAPTOP, S_LONG } from "./mock/ids.ts";

// The five permission modes (modes.md §6.1) and the owner's yes to Auto mode and Bypass permissions (auth.md §4.5), in
// cases that hold at every size: owner-yes.spec.ts runs them at 390x844 in both phone browsers,
// owner-yes.laptop.spec.ts at 1440x900.

export const chat = (id: string) => `/#/s/${id}`;
export const picker = (page: Page) => page.locator('[data-slot="mode-picker"]');
export const card = (page: Page, mode = "Bypass permissions") => page.getByRole("dialog", { name: `Use ${mode}?` });
const messages = (page: Page) => page.locator('[data-slot="chat"]');
const toastWith = (page: Page, text: string) => page.locator('[data-slot="toast"]').filter({ hasText: text });
const passkeySheet = (page: Page) => page.getByRole("dialog", { name: "Confirm it is you" });
const startsIn = (page: Page) => page.getByLabel("New sessions start in");
const SCHEMES = ["dark", "light"] as const;
const css = (target: Locator, property: string) => target.evaluate((el, p) => getComputedStyle(el).getPropertyValue(p), property);

/** The requests that a mode costs, in order: the passkey's two, the picks, the default, the new sessions. */
async function sent(mock: MockClient): Promise<string[]> {
  const known: Array<[RegExp, (body: Record<string, unknown>) => string]> = [
    [/^POST \/v1\/auth\/login\/options$/, (b) => (b.ownerYes ? "yes: options" : "passkey: options")],
    [/^POST \/v1\/auth\/login\/verify$/, () => "verify"],
    [/^POST \/v1\/sessions\/[^/]+\/agent-mode$/, (b) => `pick ${String(b.agentModeId)}`],
    [/^PATCH \/v1\/settings$/, (b) => `default ${JSON.stringify(b)}`],
    [/^POST \/v1\/sessions$/, (b) => `start in ${String(b.agentModeId)}`],
    [/^DELETE \/v1\/owner-yes$/, () => "turn off"],
  ];
  return (await mock.log()).flatMap((r) => known.filter(([route]) => route.test(`${r.method} ${r.path}`)).map(([, say]) => say((r.body ?? {}) as Record<string, unknown>)));
}

export async function pick(page: Page, name: string): Promise<void> {
  const menu = page.getByRole("menu");
  // A tap while a closing menu still fades out is the menu's own outside tap.
  await expect(menu).toHaveCount(0);
  await picker(page).click();
  await settled(menu);
  await menu.getByRole("menuitemradio", { name: new RegExp(`^${name}`) }).click();
  await expect(menu).toHaveCount(0);
}

async function readable(texts: Locator, what: string): Promise<void> {
  expect(await texts.count(), what).toBeGreaterThan(0);
  await expect.poll(async () => Math.min(...(await contrast(texts))), { message: what }).toBeGreaterThanOrEqual(4.5);
}

async function fitsTheWindow(page: Page): Promise<void> {
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
}

/** The gold chip: Bypass permissions is on, by its name where there is room and in gold everywhere. */
async function inGold(page: Page): Promise<void> {
  await expect(picker(page)).toHaveAttribute("data-tone", "gold");
  const rgb = () =>
    picker(page).evaluate((el) => {
      const ctx = Object.assign(document.createElement("canvas"), { width: 1, height: 1 }).getContext("2d")!;
      ctx.fillStyle = getComputedStyle(el).color;
      ctx.fillRect(0, 0, 1, 1);
      return [...ctx.getImageData(0, 0, 1, 1).data];
    });
  // Gold, not grey or violet: far more red than blue, and more green than blue.
  await expect.poll(async () => rgb().then(([r, g, b]) => r! - b! > 60 && g! > b!)).toBe(true);
}

/** Five rows by the names every screen uses, each with what it does; the two with a price say it, once. */
export async function fiveModes(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await picker(page).click();
  const menu = page.getByRole("menu");
  await settled(menu);
  await expect(menu.getByRole("menuitemradio").locator(".grid > span:first-child")).toHaveText(["Ask meDefault", "Accept edits", "Plan", "Auto mode", "Bypass permissions"]);
  await expect(menu.getByRole("menuitemradio", { name: /^Auto mode/ })).toContainText("A second model checks each action before it runs.");
  await expect(menu.getByRole("menuitemradio", { name: /^Bypass permissions/ })).toContainText("No permission questions: Claude edits files and runs commands by itself.");
  await expect(menu).toContainText(new RegExp(`Auto mode and Bypass permissions ask for ${UNLOCK.source} the first time\\. After that, each is one tap on any machine\\.`));
  // Never "Auto" alone, which is a deployment mode, and never the word for what is behind the device's unlock.
  await expect(menu).not.toContainText(/\bAuto\b(?! mode)/);
  await expect(menu).not.toContainText(/passkey/i);
  const box = (await menu.boundingBox())!;
  expect(box.x).toBeGreaterThanOrEqual(8);
  expect(box.x + box.width).toBeLessThanOrEqual(page.viewportSize()!.width - 8);
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(menu.locator('[data-slot="dropdown-menu-label"], [data-slot="badge"], [role="menuitemradio"] .grid > span, p'), `${scheme} mode menu`);
  }
  // Once the yes stands, the menu has nothing to say about the first time.
  await page.keyboard.press("Escape");
  await expect(menu).toHaveCount(0);
  await mock.ownerYes();
  await picker(page).click();
  await expect(menu).not.toContainText("the first time");
  await expect(menu).toContainText("Claude can still ask you a question of its own.");
}

/** The first pick of Bypass permissions opens one card. "Not now", Escape and a cancelled unlock change nothing. */
export async function aNoChangesNothing(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(picker(page)).toHaveAccessibleName("Mode: Accept edits. Change mode");
  await pick(page, "Bypass permissions");
  const dialog = card(page);
  await settled(dialog);
  await expect(dialog).toHaveAccessibleDescription("Claude can run any command your account can run, without asking you, on every machine you use.");
  await expect(dialog).toContainText(new RegExp(`Confirm once with ${UNLOCK.source}\\. After that, Auto mode and Bypass permissions are one tap on every machine\\.`));
  await expect(dialog.getByRole("switch", { name: "Also for new sessions" })).not.toBeChecked();
  await expect(dialog).not.toContainText(/passkey/i);
  // What the passkey signs is there before the tap: Safari runs a passkey only close to it.
  await expect.poll(() => sent(mock)).toEqual(["yes: options"]);
  expect(await css(dialog.getByRole("button", { name: "Use Bypass permissions" }), "background-color")).toBe(VIOLET);
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(dialog.locator("h2, h2 + p > span, [data-slot=owner-yes-note] p, label > span > span, [data-slot=modal-actions] button"), `${scheme} card`);
  }
  await fitsTheWindow(page);

  // Three ways to say no: nothing is sent, and the focus is back on the picker.
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  await expect(picker(page)).toBeFocused();
  await pick(page, "Bypass permissions");
  await dialog.getByRole("button", { name: "Not now" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(picker(page)).toHaveAccessibleName("Mode: Accept edits. Change mode");
  await pick(page, "Bypass permissions");
  await page.evaluate(() => {
    const real = navigator.credentials.get.bind(navigator.credentials);
    const cancelled = async () => {
      navigator.credentials.get = real;
      throw new DOMException("The owner closed the prompt", "NotAllowedError");
    };
    navigator.credentials.get = cancelled;
  });
  await dialog.getByRole("button", { name: "Use Bypass permissions" }).click();
  await expect(dialog.getByRole("button", { name: "Use Bypass permissions" })).not.toHaveAttribute("aria-busy", "true");
  await expect(dialog).toBeVisible();
  await expect(page.locator('[data-slot="toast"]')).toHaveCount(0);
  expect((await sent(mock)).filter((s) => s !== "yes: options")).toEqual([]);
  // The next tap of the button is a new try.
  await dialog.getByRole("button", { name: "Use Bypass permissions" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(picker(page)).toHaveAccessibleName("Mode: Bypass permissions. Change mode");
}

/**
 * The yes: the card's button opens the device's unlock itself, once. After it both modes are one tap, in another session
 * on another machine, and after a reload, with no card and no passkey.
 */
export async function oneYesThenOneTap(page: Page, mock: MockClient, authenticator: Authenticator): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await pick(page, "Bypass permissions");
  const dialog = card(page);
  await settled(dialog);
  const before = (await authenticator.calls()).get;
  // One unlock, with no sheet between, then the pick that opened the card.
  await dialog.getByRole("button", { name: "Use Bypass permissions" }).focus();
  await page.keyboard.press("Enter");
  await expect(dialog).toHaveCount(0);
  await expect(passkeySheet(page)).toHaveCount(0);
  expect((await authenticator.calls()).get).toBe(before + 1);
  await expect(messages(page)).toContainText("Mode: Bypass permissions");
  await expect(picker(page)).toHaveAccessibleName("Mode: Bypass permissions. Change mode");
  expect((await sent(mock)).filter((s) => s !== "yes: options")).toEqual(["verify", "pick bypassPermissions"]);
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await inGold(page);
    await readable(picker(page), `${scheme} gold chip`);
  }

  // From now on one tap, for the other mode, on a laptop, and after a reload.
  await mock.staleStepUp();
  await mock.patchSession(S_LAPTOP, { canSetAgentMode: true });
  await page.goto(chat(S_LAPTOP));
  await page.reload();
  await expect(picker(page)).toHaveAccessibleName("Mode: Ask me. Change mode");
  await mock.clearLog();
  await pick(page, "Auto mode");
  await expect(picker(page)).toHaveAccessibleName("Mode: Auto mode. Change mode");
  await expect(picker(page)).not.toHaveAttribute("data-tone", "gold");
  await expect(card(page, "Auto mode")).toHaveCount(0);
  await expect(passkeySheet(page)).toHaveCount(0);
  expect(await sent(mock)).toEqual(["pick auto"]);
}

/**
 * The yes covers the smaller thing too (D-378): Accept edits and an Allow on a laptop ask for no passkey while it stands,
 * whatever the age of the last one, and the card of the question says so.
 */
export async function yesCoversTheLaptop(page: Page, mock: MockClient): Promise<void> {
  await mock.ownerYes();
  await mock.patchSession(S_LAPTOP, { canSetAgentMode: true });
  await openSignedIn(page, mock, chat(S_LAPTOP));
  const question = page.getByRole("region", { name: "Permission request" });
  await expect(question).toContainText("Allowing runs it on your laptop.");
  await picker(page).click();
  await expect(page.getByRole("menu")).not.toContainText("Accept edits asks for");
  await page.keyboard.press("Escape");
  await expect(page.getByRole("menu")).toHaveCount(0);
  await pick(page, "Accept edits");
  await expect(picker(page)).toHaveAccessibleName("Mode: Accept edits. Change mode");
  await question.getByRole("button", { name: "Allow", exact: true }).click();
  await expect(question).toContainText("Answer: Allow");
  await expect(passkeySheet(page)).toHaveCount(0);
  expect(await sent(mock)).toEqual(["pick acceptEdits"]);
}

/**
 * "Also for new sessions" makes the mode the default: New session starts on it, here and in another browser, and the
 * session starts in it with one tap. The default is the owner's setting, never the browser's memory (D-377).
 */
export async function alsoForNewSessions(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await pick(page, "Bypass permissions");
  const dialog = card(page);
  await expect(dialog).toContainText("New sessions start in Bypass permissions, on every machine.");
  await dialog.getByText("Also for new sessions").click();
  await expect(dialog.getByRole("switch")).toBeChecked();
  await dialog.getByRole("button", { name: "Use Bypass permissions" }).click();
  await expect(picker(page)).toHaveAccessibleName("Mode: Bypass permissions. Change mode");
  await expect.poll(async () => (await sent(mock)).filter((s) => s !== "yes: options").sort()).toEqual(['default {"newSessionModes":{"claude":"bypassPermissions"}}', "pick bypassPermissions", "verify"]);
  await picker(page).click();
  await expect(page.getByRole("menuitemradio", { name: /^Bypass permissions/ })).toContainText("Default");
  await expect(page.getByRole("menuitemradio", { name: /^Ask me/ })).not.toContainText("Default");
  await page.keyboard.press("Escape");
  await expect(page.getByRole("menu")).toHaveCount(0);

  // Another browser: a context of its own, with nothing in its storage.
  const other = await page.context().browser()!.newContext({ ...(page.viewportSize() ? { viewport: page.viewportSize()! } : {}), baseURL: new URL(page.url()).origin, serviceWorkers: "block" });
  try {
    const there = await other.newPage();
    await openSignedIn(there, mock, "/#/sessions");
    await there.getByRole("button", { name: "New session" }).click();
    const sheet = there.getByRole("dialog", { name: "New session" });
    await expect(sheet.getByLabel("Permission mode")).toHaveValue("bypassPermissions");
    await mock.clearLog();
    await sheet.getByRole("button", { name: "Start session" }).click();
    await expect(there).toHaveURL(/#\/s\/[0-9a-f-]{36}$/, { timeout: 15_000 });
    await expect(picker(there)).toHaveAccessibleName("Mode: Bypass permissions. Change mode");
    await inGold(there);
    expect(await sent(mock)).toEqual(["start in bypassPermissions"]);
  } finally {
    await other.close();
  }
}

/** New session in one of the two modes asks with the same card; a no gives the form back as it was, and starts nothing. */
export async function newSessionAsksOnce(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/sessions");
  await page.getByRole("button", { name: "New session" }).click();
  const sheet = page.getByRole("dialog", { name: "New session" });
  await sheet.getByLabel("Permission mode").selectOption("auto");
  await expect(sheet.getByLabel("Permission mode")).toHaveAccessibleDescription("A second model checks each action before it runs.");
  await sheet.getByLabel("First prompt").fill("Tidy the notes");
  const start = sheet.getByRole("button", { name: "Start session" });
  await start.focus();
  await page.keyboard.press("Enter");
  const dialog = card(page, "Auto mode");
  await settled(dialog);
  await expect(dialog).toHaveAccessibleDescription("A second model checks each action before it runs, and Claude can still ask you.");
  await dialog.getByRole("button", { name: "Not now" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(start).toBeFocused();
  await expect(sheet.getByLabel("Permission mode")).toHaveValue("auto");
  await expect(sheet.getByLabel("First prompt")).toHaveValue("Tidy the notes");
  await expect(sheet.getByRole("alert")).toHaveCount(0);
  expect((await sent(mock)).filter((s) => s !== "yes: options")).toEqual([]);
  await start.click();
  await dialog.getByRole("button", { name: "Use Auto mode" }).click();
  await expect(page).toHaveURL(/#\/s\/[0-9a-f-]{36}$/, { timeout: 15_000 });
  await expect(picker(page)).toHaveAccessibleName("Mode: Auto mode. Change mode");
  expect((await sent(mock)).filter((s) => s !== "yes: options")).toEqual(["verify", "start in auto"]);
}

/** Accept edits where the laptop runs the new session, awake or not: the router asks for the passkey, unless the yes stands. */
export async function newSessionOnTheLaptop(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/sessions");
  const start = async () => {
    await page.getByRole("button", { name: "New session" }).click();
    const sheet = page.getByRole("dialog", { name: "New session" });
    await sheet.getByLabel("Permission mode").selectOption("acceptEdits");
    await sheet.getByRole("button", { name: "Start session" }).click();
  };
  for (const presence of ["sleeping", "online"]) {
    await mock.patchDevice("laptop", { presence });
    await start();
    await expect(passkeySheet(page)).toHaveAccessibleDescription(/^Start this session\./);
    await page.keyboard.press("Escape");
    await expect(passkeySheet(page)).toHaveCount(0);
    await expect(page.getByRole("dialog", { name: "New session" })).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog", { name: "New session" })).toHaveCount(0);
  }
  await mock.ownerYes();
  await start();
  await expect(page).toHaveURL(/#\/s\/[0-9a-f-]{36}$/, { timeout: 15_000 });
  await expect(passkeySheet(page)).toHaveCount(0);
}

/**
 * The settings: the default is saved at once and alone, with no passkey; a mode that needs the yes asks with the card,
 * without its switch. The yes shows with its date, and one tap takes it back: the default and every session go to a mode
 * that asks, and the next pick asks again.
 */
export async function settingsRow(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, "/#/more/settings");
  await expect(startsIn(page)).toHaveValue("default");
  await expect(startsIn(page).locator("option")).toHaveText(["Ask me", "Accept edits", "Plan", "Auto mode", "Bypass permissions"]);
  await expect(page.getByRole("button", { name: "Turn off" })).toHaveCount(0);
  await startsIn(page).selectOption("plan");
  await expect.poll(() => sent(mock)).toEqual(['default {"newSessionModes":{"claude":"plan"}}']);
  await expect(startsIn(page)).toHaveAccessibleDescription("Claude reads and plans. It asks before it changes anything.");
  await expect(page.getByRole("button", { name: "Save" })).toBeDisabled();
  // Accept edits approves by itself, so as a default it asks for the unlock once the last one is old; a no changes nothing.
  await mock.staleStepUp();
  await startsIn(page).selectOption("acceptEdits");
  await expect(passkeySheet(page)).toHaveAccessibleDescription(/^Start new sessions in this mode\./);
  await page.keyboard.press("Escape");
  await expect(startsIn(page)).toHaveValue("plan");

  // The card, and a no: the row shows the saved mode again.
  await startsIn(page).selectOption("bypassPermissions");
  const dialog = card(page);
  await settled(dialog);
  await expect(dialog.getByRole("switch")).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(startsIn(page)).toHaveValue("plan");
  await startsIn(page).selectOption("bypassPermissions");
  await dialog.getByRole("button", { name: "Use Bypass permissions" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(startsIn(page)).toHaveValue("bypassPermissions");
  const day = await page.evaluate(() => new Date().toLocaleDateString(undefined, { dateStyle: "long" }));
  const row = page.locator('[data-slot="owner-yes"]');
  await expect(row).toContainText(`Auto mode and Bypass permissions are on for all your machines since ${day}.`);
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(row.locator("p, button"), `${scheme} the yes in the settings`);
  }
  // A machine that refused it, since it does not know the passkey, is named: there it is not on.
  await mock.ownerYes("laptop");
  await expect(row).toContainText(/^Auto mode and Bypass permissions are on since .+, but not on .+, which refused them\. The session there says why\./);
  await expect(row).not.toContainText("all your machines");
  await mock.ownerYes();
  await expect(row).toContainText("for all your machines");

  // Taken back with one tap, on every machine: a running session is in Ask me at once.
  await mock.patchSession(S_DEMO, { agentModeId: "bypassPermissions" });
  await mock.staleStepUp();
  await mock.clearLog();
  await page.getByRole("button", { name: "Turn off" }).click();
  await expect(toastWith(page, "Auto mode and Bypass permissions are off. Sessions in them ask you again.")).toBeVisible();
  await expect(row).toHaveCount(0);
  await expect(startsIn(page)).toHaveValue("default");
  await expect(startsIn(page)).toBeFocused();
  await expect(passkeySheet(page)).toHaveCount(0);
  expect(await sent(mock)).toEqual(["turn off"]);
  await page.goto(chat(S_DEMO));
  await expect(picker(page)).toHaveAccessibleName("Mode: Ask me. Change mode");
  await expect(picker(page)).not.toHaveAttribute("data-tone", "gold");
  await pick(page, "Auto mode");
  await expect(card(page, "Auto mode")).toBeVisible();
}

const LEASE = { sessionId: S_LONG, epoch: 1, holderDeviceId: "dev_01m3f0e8y8fyaaajtar921sh8d", kind: "acp", status: "active", grantedAt: 1, expiresAt: 4_000_000_000_000 };

/**
 * An agent serves the two modes only when it was opened for them (modes.md §6.1). At rest the device gives the session
 * back and the pick is there with the next message. In a reply it waits for a question or for the end, and the page says
 * so instead of turning "Changing…" for minutes. A machine that does not take the mode says why, and nothing else is said.
 */
export async function appliesWhenItCan(page: Page, mock: MockClient): Promise<void> {
  await mock.ownerYes();
  await mock.patchSession(S_LONG, { canSetAgentMode: true, lease: LEASE });
  await openSignedIn(page, mock, chat(S_LONG));
  const mode = picker(page);
  await expect(mode).toHaveAccessibleName("Mode: Ask me. Change mode");
  // At rest: "Changing…" while the device holds the session, then the pick, kept for the next message.
  const states = await watchPicker(page);
  await pick(page, "Bypass permissions");
  await expect(mode).toHaveAccessibleName("Mode: Bypass permissions, applies with the next message. Change mode");
  expect(await states()).toEqual(["", "changing", "waiting"]);
  await inGold(page);
  await page.getByRole("textbox", { name: "Message", exact: true }).fill("Go on");
  await page.getByRole("button", { name: "Send" }).click();
  await expect(mode).toHaveAccessibleName("Mode: Bypass permissions. Change mode");

  // In a reply with no question open.
  await mock.patchSession(S_LONG, { agentModeId: "default", state: "running", lease: LEASE, currentTurn: { turnId: "trn_long", startedAt: Date.now(), promptId: null } });
  await expect(mode).toHaveAccessibleName("Mode: Ask me. Change mode");
  await mock.patchSession(S_LONG, { mockRefuseAgentMode: "Your laptop does not take Auto mode from the web app." });
  await pick(page, "Auto mode");
  await expect(toastWith(page, "Mode not changed. Your laptop does not take Auto mode from the web app.")).toBeVisible();
  await expect(mode).toHaveAccessibleName("Mode: Ask me. Change mode");
  const when = "Auto mode applies at Claude's next question or when this reply ends";
  await expect(toastWith(page, when)).toHaveCount(0);
  await pick(page, "Auto mode");
  await expect(toastWith(page, `${when}.`)).toBeVisible();
  await expect(mode).toHaveAccessibleName(`Mode: ${when.replace(" applies", ", applies")}. Change mode`);
  await mode.click();
  await expect(page.getByRole("menu").locator('[data-slot="mode-note"]')).toHaveText(`${when}.`);
  await page.keyboard.press("Escape");
  await expect(page.getByRole("menu")).toHaveCount(0);
  await page.getByRole("button", { name: "Stop the reply" }).click();
  await expect(mode).toHaveAccessibleName("Mode: Auto mode, applies with the next message. Change mode");
}

/**
 * The machine cut the reply, and its next agent starts for longer than the page waits: it gets the mode there, and nothing
 * is said. The header names the mode all the while, on a phone by its mark, and does not say that the session moves.
 */
export async function silentWhileTheNextAgentStarts(page: Page, mock: MockClient): Promise<void> {
  await mock.ownerYes();
  await mock.patchSession(S_LONG, { canSetAgentMode: true, state: "running", lease: LEASE, currentTurn: { turnId: "trn_long", startedAt: Date.now(), promptId: null } });
  await openSignedIn(page, mock, chat(S_LONG));
  const mode = picker(page);
  await expect(mode).toHaveAccessibleName("Mode: Ask me. Change mode");
  const states = await watchPicker(page);
  await pick(page, "Bypass permissions");
  await mock.patchSession(S_LONG, { state: "handoff" });
  await expect(mode).toHaveCount(0);
  const label = page.locator('[data-slot="mode-label"]');
  await expect(label).toBeVisible();
  await expect(label).toHaveText("Mode: Bypass permissions");
  await expect(label.locator("svg")).toBeVisible();
  await expect(page.locator("header").filter({ has: label })).toContainText("Changing mode");
  await fitsTheWindow(page);
  await page.waitForTimeout(3500);
  await expect(page.locator('[data-slot="toast"]')).toHaveCount(0);
  expect(await states()).toEqual(["", "changing", ""]);
}

/** A session with no prompt yet keeps its agent, which no other could resume: the pick is there with the first message. */
export async function appliesToTheFirstMessage(page: Page, mock: MockClient): Promise<void> {
  await mock.ownerYes();
  await openSignedIn(page, mock, "/#/sessions");
  await page.getByRole("button", { name: "New session" }).click();
  await page.getByRole("dialog", { name: "New session" }).getByRole("button", { name: "Start session" }).click();
  await expect(page).toHaveURL(/#\/s\/[0-9a-f-]{36}$/, { timeout: 15_000 });
  await expect(page.getByText("No messages yet.", { exact: false })).toBeVisible();
  await pick(page, "Bypass permissions");
  await expect(toastWith(page, "Bypass permissions applies with the next message.")).toBeVisible();
  await expect(picker(page)).toHaveAccessibleName("Mode: Bypass permissions, applies with the next message. Change mode");
  await page.getByRole("textbox", { name: "Message", exact: true }).fill("Tidy the notes");
  await page.getByRole("button", { name: "Send" }).click();
  await expect(picker(page)).toHaveAccessibleName("Mode: Bypass permissions. Change mode");
}

/** A router that answers without the text to sign (an older one) gave a step-up, never a yes: the page says so and stops. */
export async function olderHub(page: Page, mock: MockClient, authenticator: Authenticator): Promise<void> {
  await mock.demo();
  await page.route("**/v1/auth/login/options", async (route) => {
    const response = await route.fetch();
    const { statement: _statement, ...rest } = (await response.json()) as Record<string, unknown>;
    await route.fulfill({ response, json: rest });
  });
  await openSignedIn(page, mock, chat(S_DEMO));
  await pick(page, "Bypass permissions");
  await card(page).getByRole("button", { name: "Use Bypass permissions" }).click();
  await expect(toastWith(page, "Your hub is older than this page. Update Lunafold, then try again.")).toBeVisible();
  await expect(card(page)).toBeVisible();
  expect((await authenticator.calls()).get).toBe(0);
  expect((await sent(mock)).filter((s) => s !== "yes: options")).toEqual([]);
}

/** The router has the last word: a yes that was just taken back elsewhere brings the card, and the pick goes on after it. */
export async function refusedBringsTheCard(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await mock.ownerYes();
  await openSignedIn(page, mock, chat(S_DEMO));
  await mock.fail({ method: "POST", path: `/v1/sessions/${S_DEMO}/agent-mode`, status: 422, code: "invalid_request", details: { field: "agentModeId", reason: "not_allowed" } });
  await pick(page, "Bypass permissions");
  await card(page).getByRole("button", { name: "Use Bypass permissions" }).click();
  await expect(picker(page)).toHaveAccessibleName("Mode: Bypass permissions. Change mode");
  expect((await sent(mock)).filter((s) => s !== "yes: options")).toEqual(["pick bypassPermissions", "verify", "pick bypassPermissions"]);
}

/** The router asks the oldest passkey. Signed in with another one, the card says which phone or computer it needs. */
export async function namesTheOtherDevice(page: Page, mock: MockClient): Promise<void> {
  await mock.olderPasskey("Work phone");
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await pick(page, "Auto mode");
  const dialog = card(page, "Auto mode");
  await expect(dialog).toContainText("Confirm once with “Work phone”, which you signed in with first. Do it there, or scan the code that shows here. After that, Auto mode and Bypass permissions are one tap on every machine.");
  await expect(dialog).toContainText("No longer have it? Run npx lunafold init --recover on your computer. It signs out every machine and browser.");
  await expect(dialog).not.toContainText(UNLOCK);
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(dialog.locator("[data-slot=owner-yes-note] p, [data-slot=owner-yes-note] span"), `${scheme} card of another phone`);
  }
}

/**
 * The oldest passkey is the one that the most machines know. Before the yes, deleting it can cost both modes there, so the
 * question says so; the other passkeys, and the oldest once the yes stands, are deleted as before.
 */
export async function deletingTheOldestPasskey(page: Page, mock: MockClient): Promise<void> {
  await mock.olderPasskey("Work phone");
  await openSignedIn(page, mock, "/#/more/passkeys");
  const ask = async (name: string) => {
    await page.getByRole("listitem").filter({ hasText: name }).getByRole("button", { name: "Delete" }).click();
    const dialog = page.getByRole("alertdialog", { name: `Delete “${name}”?` });
    await expect(dialog).toBeVisible();
    const text = await dialog.textContent();
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
    return text;
  };
  const warning = "Some of your machines may know only this one for Auto mode and Bypass permissions: use one of those modes once before you delete it.";
  const [mine] = (await page.getByRole("listitem").allTextContents()).filter((t) => !t.includes("Work phone"));
  expect(await ask("Work phone")).toContain(warning);
  expect(await ask(/^(.+?)(this browser|added)/.exec(mine!)![1]!)).not.toContain(warning);
  await mock.ownerYes();
  await expect.poll(() => ask("Work phone")).not.toContain(warning);
}

/** The card with the keyboard alone: the switch, the button and "Not now" in order, each with a ring, and Space flips the switch. */
export async function cardByKeyboard(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await picker(page).focus();
  await page.keyboard.press("Enter");
  await settled(page.getByRole("menu"));
  await page.keyboard.press("End");
  await expect(page.getByRole("menuitemradio", { name: /^Bypass permissions/ })).toBeFocused();
  await page.keyboard.press("Enter");
  const dialog = card(page);
  await settled(dialog);
  const stops = [dialog.getByRole("switch"), dialog.getByRole("button", { name: "Use Bypass permissions" }), dialog.getByRole("button", { name: "Not now" }), dialog.getByRole("button", { name: "Close" })];
  for (const stop of stops) {
    await page.keyboard.press(tabKey(browserName));
    await expect(stop).toBeFocused();
    expect(await css(stop, "box-shadow"), "focus ring").not.toBe("none");
  }
  await stops[0]!.focus();
  await page.keyboard.press("Space");
  await expect(stops[0]!).toBeChecked();
  await stops[2]!.focus();
  await page.keyboard.press("Enter");
  await expect(dialog).toHaveCount(0);
  await expect(picker(page)).toBeFocused();
  expect((await sent(mock)).filter((s) => s !== "yes: options")).toEqual([]);
}
