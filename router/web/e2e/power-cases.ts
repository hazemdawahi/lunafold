import type { Locator, Page } from "@playwright/test";
import type { MachinePower } from "../src/contract.ts";
import { confirmStepUp, expect, leaveApp, openSignedIn, type MockClient } from "./fixtures.ts";
import { signInOn } from "./machines-cases.ts";
import { named, noSidewaysScroll, readable, shot, type Size } from "./look.ts";
import { SCENE } from "./mock/home.ts";

// One Stop and one Start for a server of the owner's own (contracts/power.md §14), and "Start and send" in a session whose
// server is off (modes.md §8.1): the cases that hold at phone size and at laptop size. power.spec.ts runs them in both phone
// browsers, power.laptop.spec.ts at 1440x900. The mock hub takes the first step of a stop or a start by itself, and every
// other one when a test says so (mock/power.ts).

/** The server of the scenes, "build-box". */
export const SERVER = "dev_01m3f0e8y8fyaaajtar921sh8d";
const AWS_BILL = "AWS bills no computing time while it is stopped, only its disks and any fixed address. What you reserved stays billed.";
const NAME32 = "build-box-in-the-cellar-number-2";

export const card = (page: Page): Locator => page.locator('[data-slot="machine-card"]');
const line = (page: Page): Locator => page.locator('[data-slot="machine-now"]');
const button = (within: Locator, name: string): Locator => within.getByRole("button", { name, exact: true });
const question = (page: Page): Locator => page.getByRole("alertdialog", { name: "Stop build-box?", exact: true });
const box = (page: Page): Locator => page.locator('[data-slot="composer"]');
const field = (page: Page): Locator => box(page).getByRole("textbox", { name: "Message" });

const posts = async (mock: MockClient, end: string) => (await mock.log()).filter((r) => r.method === "POST" && r.path.endsWith(end)).map((r) => r.body);
const stops = (mock: MockClient) => posts(mock, `/v1/machines/${SERVER}/stop`);
const starts = (mock: MockClient) => posts(mock, `/v1/machines/${SERVER}/start`);

/** Counts the owner's own taps and clicks in the page from here on. */
async function tapsOf(page: Page): Promise<() => Promise<number>> {
  await page.evaluate(() => {
    const w = window as unknown as { __taps: number };
    w.__taps = 0;
    window.addEventListener("click", (e) => void (e.isTrusted && w.__taps++), true);
  });
  return () => page.evaluate(() => (window as unknown as { __taps: number }).__taps);
}

/** The page of the scene's server, with its power at a step. */
export async function openServer(page: Page, mock: MockClient, power: Partial<MachinePower> | null, scene: "busy" | "quiet" = "quiet"): Promise<void> {
  await mock.home(scene);
  await mock.power(power);
  await openSignedIn(page, mock, `/#/machines/${SERVER}`);
  await expect(card(page)).toBeVisible();
}

/** One tap on Stop. The replies end first, then everything is saved, then it goes off; no question comes. */
export async function aStopIsOneTap(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, { state: "on" }, "busy");
  const taps = await tapsOf(page);
  await button(card(page), "Stop").click();
  // One of the replies asks him: that one ends only with his answer, and the line leads there.
  await expect(line(page)).toHaveText(/ needs you first$/);
  await expect(line(page).getByRole("link")).toHaveAttribute("href", `#/s/${SCENE.charts}`);
  expect(await taps()).toBe(1);
  expect(await stops(mock)).toEqual([{}]);
  await expect(page.getByRole("alertdialog")).toHaveCount(0);

  // One reply is left: the line leads there, and it can be cut or waited for.
  await mock.power({ waitsFor: [SCENE.sync] });
  await expect(line(page).getByRole("link")).toHaveAttribute("href", `#/s/${SCENE.sync}`);
  await expect(line(page)).toContainText("Waits for the reply in ");
  await expect(button(card(page), "Stop now")).toBeVisible();
  await expect(button(card(page), "Keep it on")).toBeVisible();

  await mock.power({ step: "saving", waitsFor: undefined, left: { files: 214, bytes: 9_000_000 } });
  await expect(line(page)).toHaveText("Saving, 214 files left");
  await expect(button(card(page), "Keep it on")).toBeVisible();
  await expect(button(card(page), "Stop now")).toHaveCount(0);

  await mock.power({ step: "going_off", left: undefined });
  await expect(line(page)).toHaveText("Going off");
  await expect(button(card(page), "Keep it on")).toHaveCount(0);
  // The button's place is kept, and there is nothing to tap.
  await expect(button(card(page), "Stop")).toHaveAttribute("aria-busy", "true");

  await mock.power({ state: "off", since: Date.now() - 7_200_000 });
  await expect(line(page)).toHaveText(/^Off\s· 2 h ago$/);
  await expect(card(page)).toContainText(AWS_BILL);
  await expect(button(card(page), "Start")).toBeEnabled();
  expect(await stops(mock)).toEqual([{}]);
}

/** Stop now cuts the replies, and Keep it on takes the stop back without an unlock. */
export async function aStopIsCutShortOrTakenBack(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, { state: "stopping", step: "reply", waitsFor: [SCENE.sync] }, "busy");
  await button(card(page), "Stop now").click();
  await expect(line(page)).toHaveText("Saving, 214 files left");
  expect(await stops(mock)).toEqual([{ now: true }]);
  await button(card(page), "Keep it on").click();
  await expect(button(card(page), "Stop")).toBeEnabled();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  expect(await starts(mock)).toEqual([{}]);
}

/** One tap on Start and the device's own unlock: no sheet between, and the hub is asked once. */
export async function aStartIsOneTapAndTheUnlock(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, { state: "off" });
  const start = button(card(page), "Start");
  await expect(start).not.toHaveCSS("pointer-events", "none");
  // What the prompt needs is fetched while the button shows.
  await expect.poll(async () => (await posts(mock, "/v1/auth/login/options")).length).toBeGreaterThan(0);
  const taps = await tapsOf(page);
  await start.click();
  await expect(line(page)).toHaveText("Starting");
  expect(await taps()).toBe(1);
  expect(await starts(mock)).toEqual([{}]);
  await mock.power({ state: "on" });
  await expect(line(page)).toHaveText("Ready");
  await expect(button(card(page), "Stop")).toBeEnabled();

  // The list has the same two words.
  await mock.power({ state: "off" });
  await page.goto("/#/machines");
  const row = page.getByRole("region", { name: "build-box", exact: true });
  await expect(row).toContainText("Off");
  await button(row, "Start build-box").click();
  await expect(row).toContainText("Starting");
  expect(await starts(mock)).toEqual([{}, {}]);
  await mock.power({ state: "stopping", step: "saving" });
  await expect(row).toContainText("Saving everything");
  await expect(row.getByRole("button")).toHaveCount(0);
}

/** Programs that would end and disks that would be erased are one question with one yes; what it says follows the server. */
export async function oneQuestionForAllThatIsLost(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, { state: "on", erases: "yes", programs: [{ name: "train.py", since: 1 }] });
  const stop = button(card(page), "Stop");
  await stop.click();
  await expect(question(page)).toContainText("This program ends:");
  await expect(question(page)).toContainText("train.py");
  await expect(question(page)).toContainText("Stopping it erases its local disks.");
  await button(question(page), "Cancel").click();
  await expect(question(page)).toHaveCount(0);
  await expect(stop).toBeFocused();
  expect(await stops(mock)).toEqual([]);

  await stop.click();
  // Another one began while he reads.
  await mock.power({ programs: [{ name: "train.py", since: 1 }, { name: "tensorboard", since: 2 }] });
  await expect(question(page)).toContainText("tensorboard");
  await button(question(page), "Stop").click();
  await expect(question(page)).toHaveCount(0);
  await expect(line(page)).toContainText("Waits for the reply in ");
  expect(await stops(mock)).toEqual([{ endPrograms: true, eraseOK: true }]);

  // Somebody else stops it while the question is open: it goes, and does not come back.
  await mock.power({ state: "on" });
  await stop.click();
  await expect(question(page)).toBeVisible();
  await mock.power({ state: "stopping", step: "saving" });
  await expect(question(page)).toHaveCount(0);
  await mock.power({ state: "on" });
  await expect(stop).toBeEnabled();
  await expect(question(page)).toHaveCount(0);
  expect(await stops(mock)).toHaveLength(1);
}

/** Files that cannot be saved are named, and the yes is for exactly those. */
export async function filesThatWouldBeLost(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, { state: "not_stopped", erases: "yes", result: { class: "would_erase", message: "" }, left: { files: 3, bytes: 9, names: ["demo/data/big.bin", "demo/notes.md"], digest: "d1" } });
  await expect(line(page)).toHaveText("Not stopped, still on");
  await expect(card(page)).toContainText("some files are not saved");
  await button(card(page), "Stop").click();
  for (const text of ["demo/data/big.bin", "demo/notes.md", "and 1 more"]) await expect(question(page)).toContainText(text);
  await button(question(page), "Stop without them").click();
  await expect.poll(() => stops(mock)).toEqual([{ eraseOK: true, loseLeft: "d1" }]);
}

/** What only the hub knows yet is asked in the same question. */
export async function theHubKnowsMore(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, { state: "on" });
  await mock.fail({ method: "POST", path: `/v1/machines/${SERVER}/stop`, status: 409, code: "machine_busy", details: { programs: [{ name: "train.py", since: 1 }] } });
  await button(card(page), "Stop").click();
  await expect(question(page)).toContainText("train.py");
  await button(question(page), "Stop").click();
  await expect(line(page)).toContainText("Waits for the reply in ");
  expect(await stops(mock)).toEqual([{}, { endPrograms: true }]);
}

/** A start that failed: the provider's reason, and the way to its page. A server without a way says why it has no Stop. */
export async function whyNot(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, { state: "not_started", result: { class: "no_capacity", message: "Insufficient capacity." } });
  await expect(line(page)).toHaveText("Did not start");
  await expect(card(page)).toContainText("AWS has no room for it now. Try again later.");
  await expect(card(page).getByRole("link", { name: "Open AWS" })).toHaveAttribute("href", /^https:\/\/console\.aws\.amazon\.com\//);
  await expect(button(card(page), "Start")).toBeEnabled();

  await mock.power({ state: "off", can: { start: false, stop: false, restart: false }, key: "none", asleep: true });
  await expect(card(page)).toContainText("Wake one of your computers to start it.");
  await expect(card(page).getByRole("button")).toHaveCount(0);

  await mock.power({ state: "on", noPlan: "grouped", key: "ready", can: { start: false, stop: false, restart: false } });
  await expect(card(page)).toContainText("Its group at AWS would replace it, so it stays on.");
  await expect(card(page).getByRole("button")).toHaveCount(0);
  await expect(card(page)).not.toContainText("It is always on");
}

/** A stop that failed is seen where every machine stands, too: the server runs on, and costs. */
export async function aFailedStopIsSeen(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, { state: "not_stopped", result: { class: "protected", message: "" } });
  await expect(line(page)).toHaveText("Not stopped, still on");
  await expect(card(page)).toContainText("It is protected at AWS. Take that off there first.");
  await page.goto("/#/machines");
  const row = page.getByRole("region", { name: "build-box", exact: true });
  await expect(row).toContainText("Not stopped, still on");
  await expect(button(row, "Stop build-box")).toBeEnabled();
  await page.goto("/#/");
  await expect(page.getByRole("region", { name: "Your machines", exact: true })).toContainText("build-boxNot stopped");
}

/** The start key is one line with one tap, and one more takes it back; where the provider has none nothing hints at it. */
export async function theStartKey(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, { state: "off", key: "none", keyOffer: true });
  const offer = page.locator('[data-slot="start-key"]');
  await expect(offer).toContainText("Start and stop it with your computers off, too?");
  const taps = await tapsOf(page);
  await button(offer, "Allow").click();
  await expect(offer).toContainText("Soon it starts and stops with your computers off, too.");
  expect(await taps()).toBe(1);
  expect(await posts(mock, `/v1/machines/${SERVER}/start-key`)).toEqual([{}]);
  await expect(button(card(page), "Start")).toBeEnabled();
  await mock.power({ key: "ready" });
  await expect(offer).toContainText("It starts and stops with your computers off, too.");
  await button(offer, "Don't allow").click();
  await expect(offer).toContainText("Start and stop it with your computers off, too?");
  expect((await mock.log()).filter((r) => r.method === "DELETE" && r.path === `/v1/devices/${SERVER}/start-key`)).toHaveLength(1);
  await mock.power(null);
  await mock.power({ state: "off", provider: "hetzner", key: "none" });
  await expect(card(page)).toContainText("Hetzner bills this server until you delete it, on or off.");
  await expect(card(page)).not.toContainText("computers off");
}

/** The session of the scene that rests on the server, whose power is at a step. */
async function openSessionThere(page: Page, mock: MockClient, power: Partial<MachinePower>): Promise<void> {
  await mock.home("quiet");
  await mock.power(power);
  await openSignedIn(page, mock, `/#/s/${SCENE.checkout}`);
  await expect(field(page)).toBeVisible();
}
const prompts = (mock: MockClient) => posts(mock, `/v1/sessions/${SCENE.checkout}/prompt`) as Promise<Array<{ idempotencyKey: string; content: Array<{ text: string }> }>>;

/** "Start and send" is one tap and the unlock: the server starts, and the message waits there for it. */
export async function startAndSend(page: Page, mock: MockClient): Promise<void> {
  await openSessionThere(page, mock, { state: "off" });
  await expect(box(page)).toContainText("build-box is off.");
  await expect(button(box(page), "Send")).toHaveCount(0);
  await field(page).fill("And the refunds?");
  const taps = await tapsOf(page);
  await button(box(page), "Start and send").click();
  await expect(field(page)).toHaveValue("");
  expect(await taps()).toBe(1);
  // In this order, each once.
  const sent = (await mock.log()).filter((r) => r.method === "POST" && /\/(start|prompt)$/.test(r.path)).map((r) => r.path.split("/").at(-1));
  expect(sent).toEqual(["start", "prompt"]);
  await expect(box(page)).toContainText("build-box is starting. This session waits.");
  await expect(box(page)).toContainText("And the refunds?");

  await mock.power({ state: "on" });
  await expect(page.getByRole("log").or(page.locator('[data-slot="chat-scroll"]')).first()).toContainText("And the refunds?");
  await expect(box(page)).not.toContainText("is starting");
  expect(await prompts(mock)).toHaveLength(1);
}

/** The start is refused: the message stays in the box, and nothing was sent. The next try sends it once. */
export async function aRefusedStartSendsNothing(page: Page, mock: MockClient): Promise<void> {
  await openSessionThere(page, mock, { state: "off" });
  await mock.fail({ method: "POST", path: `/v1/machines/${SERVER}/start`, status: 409, code: "invalid_state", details: { state: "no_way" } });
  await field(page).fill("And the refunds?");
  await button(box(page), "Start and send").click();
  await expect(page.getByText("Wake one of your computers, then try again.")).toBeVisible();
  await expect(field(page)).toHaveValue("And the refunds?");
  expect(await prompts(mock)).toEqual([]);

  // The start goes through, and the answer to the message is lost: it stays in the box, and goes out again as the same one.
  await mock.fail({ method: "POST", path: `/v1/sessions/${SCENE.checkout}/prompt`, status: 500, code: "internal", times: 4 });
  await button(box(page), "Start and send").click();
  await expect.poll(async () => (await prompts(mock)).length, { timeout: 25_000 }).toBeGreaterThan(0);
  await expect(button(box(page), "Send")).toBeEnabled({ timeout: 25_000 });
  await expect(field(page)).toHaveValue("And the refunds?");
  await button(box(page), "Send").click();
  await expect(field(page)).toHaveValue("");
  await expect(box(page)).toContainText("This session waits.");
  expect(new Set((await prompts(mock)).map((p) => p.idempotencyKey)).size).toBe(1);
  expect(await starts(mock)).toHaveLength(2);
}

/** The page goes right after the tap: the server starts and the message is there, once. */
export async function thePageGoesAfterTheTap(page: Page, mock: MockClient): Promise<void> {
  await openSessionThere(page, mock, { state: "off" });
  await field(page).fill("And the refunds?");
  await mock.delay(1500, { method: "POST", path: `/v1/machines/${SERVER}/start` });
  const asked = page.waitForRequest((r) => r.url().endsWith(`/v1/machines/${SERVER}/start`));
  await button(box(page), "Start and send").click();
  await asked;
  await leaveApp(page);
  await expect.poll(async () => (await prompts(mock)).length).toBe(1);
  await expect.poll(async () => (await starts(mock)).length).toBe(1);
  await mock.delay(0);
  await page.goto(`/#/s/${SCENE.checkout}`);
  await expect(box(page)).toContainText("And the refunds?");
  await expect(field(page)).toHaveValue("");
}

/** Where nothing can start the server now, a message waits for it, and the box says what helps. */
export async function aMessageNeverStartsAServer(page: Page, mock: MockClient): Promise<void> {
  await openSessionThere(page, mock, { state: "off", can: { start: false, stop: false, restart: false }, asleep: true });
  await expect(box(page)).toContainText("build-box is off. What you send waits. Wake one of your computers to start it.");
  await field(page).fill("Later is fine");
  await button(box(page), "Send").click();
  await expect(box(page)).toContainText("Later is fine");
  expect(await starts(mock)).toEqual([]);

  // A computer wakes: what waits there needs a start and nothing more.
  await mock.power({ can: { start: true, stop: false, restart: false }, asleep: undefined });
  await button(box(page), "Start").click();
  await expect(box(page)).toContainText("build-box is starting.");
  expect(await starts(mock)).toHaveLength(1);
  expect(await prompts(mock)).toHaveLength(1);
}

/** A pick of a server that is off is the owner's Start: it asks for the unlock, and a no changes nothing. */
export async function aPickAsksForTheUnlock(page: Page, mock: MockClient): Promise<void> {
  await mock.home("quiet");
  await mock.power({ state: "off" });
  await openSignedIn(page, mock, `/#/s/${SCENE.readme}`);
  await mock.patchSession(SCENE.readme, { state: "paused", pausedReason: "laptop_away", continueOn: SERVER });
  const go = button(box(page), "Continue on build-box");
  await expect(box(page)).toContainText("build-box is off and starts first.");
  await go.click();
  const sheet = page.getByRole("dialog", { name: "Confirm it is you" });
  await button(sheet, "Cancel").click();
  await expect(go).toBeVisible();
  expect(await posts(mock, "/run-on")).toEqual([]);
  await go.click();
  await confirmStepUp(page);
  await expect.poll(async () => (await posts(mock, "/run-on")).length).toBe(1);
  await expect(go).toHaveCount(0);
}

/** A page that was away for an hour shows how the server is now, and no button works before that. */
export async function backAfterAnHour(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, { state: "on" });
  await expect(button(card(page), "Stop")).toBeEnabled();
  await mock.offline(true);
  await mock.power({ state: "off", since: Date.now() - 3_600_000 });
  await mock.offline(false);
  await expect(line(page)).toHaveText(/^Off\s· 1 h ago$/, { timeout: 20_000 });
  await expect(button(card(page), "Start")).toBeEnabled();
  await expect(button(card(page), "Stop")).toHaveCount(0);

  // Opened anew, it is the same from the first moment on: the copy of last time says so, and its button waits for the hub.
  await page.waitForTimeout(2500);
  await leaveApp(page);
  await mock.delay(4000);
  await page.goto(`/#/machines/${SERVER}`);
  await expect(line(page)).toHaveText(/^Off\s· 1 h ago$/);
  await expect(card(page)).toContainText(AWS_BILL);
  await expect(button(card(page), "Start")).toBeDisabled();
  await mock.delay(0);
  await expect(button(card(page), "Start")).toBeEnabled({ timeout: 10_000 });
}

/** A hub that knows nothing of `power`: its server is always on, or has the old two buttons. */
export async function anOlderHub(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, null);
  await mock.patchMachine({ alwaysOn: true, state: "ready" });
  await expect(card(page)).toContainText("It is always on: Lunafold does not start or stop it.");
  await expect(card(page).getByRole("button")).toHaveCount(0);
  await expect(page.locator('[data-slot="power-notes"]')).toHaveCount(0);
  await mock.patchMachine({ alwaysOn: false, state: "stopped" });
  // One that asks for the unlock all the same gets it.
  await mock.fail({ method: "POST", path: "/v1/machine/start", status: 403, code: "step_up_required" });
  await button(card(page), "Start").click();
  await confirmStepUp(page);
  await expect(button(card(page), "Stop")).toBeEnabled({ timeout: 10_000 });
  expect(await starts(mock)).toEqual([]);
}

/** A name of 32 characters has its room on the card, in its question and in the list. */
export async function aLongName(page: Page, mock: MockClient): Promise<void> {
  await mock.home("quiet");
  await mock.patchDevice("machine", { name: NAME32 });
  await mock.power({ state: "stopping", step: "reply", waitsFor: [SCENE.checkout] });
  await openSignedIn(page, mock, `/#/machines/${SERVER}`);
  for (const name of ["Stop now", "Keep it on"]) await expect(button(card(page), name)).toBeInViewport({ ratio: 1 });
  await noSidewaysScroll(page);
  await mock.power({ state: "on", programs: [{ name: "train.py", since: 1 }] });
  await button(card(page), "Stop").click();
  const asks = page.getByRole("alertdialog", { name: `Stop ${NAME32}?` });
  await expect(button(asks, "Stop")).toBeInViewport({ ratio: 1 });
  await button(asks, "Cancel").click();
  await page.goto("/#/machines");
  await expect(button(page.getByRole("region", { name: NAME32, exact: true }), `Stop ${NAME32}`)).toBeInViewport({ ratio: 1 });
  await noSidewaysScroll(page);
  await mock.power({ state: "off" });
  await page.goto(`/#/s/${SCENE.checkout}`);
  await field(page).fill("Go on");
  await expect(button(box(page), "Start and send")).toBeInViewport({ ratio: 1 });
  await noSidewaysScroll(page);
}

/** A screen reader hears each change of the state once, and none of the counts between. */
export async function eachChangeIsHeardOnce(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, { state: "on" });
  const status = page.locator('[data-slot="power-change"]');
  await expect(status).toHaveCount(1);
  await expect(status).toHaveText("");
  await status.evaluate((el) => {
    const heard: string[] = [];
    (window as unknown as { __heard: string[] }).__heard = heard;
    new MutationObserver(() => heard.push(el.textContent ?? "")).observe(el, { childList: true, characterData: true, subtree: true });
  });
  await button(card(page), "Stop").click();
  for (const files of [214, 90, 3]) {
    await mock.power({ step: "saving", left: { files, bytes: 1 } });
    await expect(line(page)).toHaveText(`Saving, ${files} files left`);
  }
  await mock.power({ step: "going_off", left: undefined });
  await expect(line(page)).toHaveText("Going off");
  await mock.power({ state: "off" });
  await expect(status).toHaveText("build-box is off");
  expect(await page.evaluate(() => (window as unknown as { __heard: string[] }).__heard)).toEqual(["build-box stops", "build-box is off"]);
}

/** The states that a picture shows. */
export const STATES: Record<string, Partial<MachinePower>> = {
  "on-key-offer": { state: "on", key: "none", keyOffer: true },
  "on-key-ready": { state: "on", key: "ready" },
  "waits-for-a-reply": { state: "stopping", step: "reply", waitsFor: [SCENE.checkout] },
  saving: { state: "stopping", step: "saving", left: { files: 214, bytes: 9_000_000 } },
  "going-off": { state: "stopping", step: "going_off" },
  off: { state: "off", since: Date.now() - 7_200_000, key: "none", keyOffer: true },
  starting: { state: "starting" },
  "did-not-start": { state: "not_started", result: { class: "no_capacity", message: "" } },
  "not-stopped": { state: "not_stopped", result: { class: "timeout", message: "" } },
  "no-way": { state: "on", noPlan: "grouped", can: { start: false, stop: false, restart: false } },
};

/** Every state reads well in both themes, and every button has a name. */
export async function everyStateReads(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, STATES.off!);
  for (const [name, power] of Object.entries(STATES)) {
    await mock.power(null);
    await mock.power(power);
    await expect(card(page)).toBeVisible();
    await named(card(page));
    await readable(page, card(page), name);
    await expect(card(page)).not.toContainText(/\$|€|\bper hour\b|\bhours\b|\bvCPU\b/);
  }
}

export async function pictures(page: Page, mock: MockClient, size: Size): Promise<void> {
  await page.setViewportSize(size);
  await openServer(page, mock, STATES.off!);
  await signInOn(page, size);
  await page.reload();
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    for (const [name, power] of Object.entries(STATES)) {
      await mock.power(null);
      await mock.power(power);
      await page.waitForTimeout(500);
      await shot(page, `${size.width}-${scheme}-${name}`);
    }
    await mock.power(null);
    await mock.power({ state: "on", erases: "yes", programs: [{ name: "train.py", since: 1 }] });
    await button(card(page), "Stop").click();
    await expect(question(page)).toBeVisible();
    await shot(page, `${size.width}-${scheme}-question`);
    await button(question(page), "Cancel").click();
    await mock.power(null);
    await mock.power(STATES.off!);
    await page.goto(`/#/s/${SCENE.checkout}`);
    await field(page).fill("And how do refunds work?");
    await shot(page, `${size.width}-${scheme}-start-and-send`);
    await field(page).fill("");
    await page.goto("/#/machines");
    await expect(page.getByRole("region", { name: "build-box", exact: true })).toContainText("Off");
    await shot(page, `${size.width}-${scheme}-list`);
    await page.goto(`/#/machines/${SERVER}`);
  }
}
