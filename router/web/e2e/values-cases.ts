import type { Page } from "@playwright/test";
import { expect, openSignedIn, unlockOf, type Authenticator, type MockClient } from "./fixtures.ts";
import { settled } from "./kit-cases.ts";
import { noSidewaysScroll, readable } from "./look.ts";
import { COMPUTER, SERVER } from "./machines-cases.ts";
import { NS, S_LONG } from "./mock/ids.ts";
import { openRoom, room, runOn, SESSION, start, words, workIn } from "./new-session-cases.ts";
import { chat } from "./shell-cases.ts";

// The values of a project on a server (contracts/values.md §5): the folder's card that asks for them once, and the row on
// the server's page. In cases that hold at every size: values.spec.ts runs them at 390x844 in both phone browsers,
// values.laptop.spec.ts at 1440x900.

export const KEY = `B${"C".repeat(86)}`;
const NEW_KEY = `B${"D".repeat(86)}`;
const DOCS = { spaceId: NS, root: "docs" };
const NAMES = { ".env": ["DATABASE_URL", "STRIPE_KEY", "SESSION_SECRET"], ".env.local": ["MAIL_TOKEN", "SENTRY_DSN", "ADMIN_EMAIL"] };
const SCHEMES = ["dark", "light"] as const;

/** The project's two files with their six names, sealed for the server's key or not yet. */
const files = (project: { spaceId: string; root: string }, sealed = true) =>
  Object.entries(NAMES).map(([name, names]) => ({ ...project, name, names, by: COMPUTER, at: 1, copies: sealed ? [{ to: SERVER, version: 1, sealKey: KEY, by: COMPUTER, at: 1 }] : [] }));

const VALUES = { group: "values", count: 1, names: ["6 values in 2 files"] };
export const HOOKS = { group: "hooks", count: 2, names: ["PreToolUse", "PostToolUse"] };
const asked = (over: Record<string, unknown> = {}) => ({ deviceId: SERVER, root: "docs", files: 2, names: 6, ready: true, signIns: [], ...over });

/** The server can take values, and the project of the folder `docs` has six. */
export async function withValues(mock: MockClient, more: unknown[] = [], name = "build-box"): Promise<void> {
  await mock.patchDevice("machine", { sealKey: KEY, name });
  await mock.values({ files: files(DOCS) });
  await mock.folderCommands("docs", { groups: [VALUES, ...more], changes: [], values: asked() });
}

/** Starts a session in `docs` on the server: the card comes. */
export async function startInDocs(page: Page, on = "build-box"): Promise<void> {
  await openRoom(page);
  await workIn(page, "docs");
  await runOn(page, on);
  await words(page).fill("Tidy the notes");
  await start(page).click();
}

export const card = (page: Page) => room(page).getByRole("region", { name: "First time on build-box" });
const startButton = async (page: Page) => card(page).getByRole("button", { name: `Start with ${await unlockOf(page)}` });
const everywhere = (page: Page) => card(page).getByRole("checkbox", { name: "On all my machines" });

/** What the card costs, in order. */
async function sent(mock: MockClient): Promise<string[]> {
  return (await mock.log()).flatMap((r) => {
    if (r.method === "POST" && r.path === "/v1/values/yes/options") return [`options ${JSON.stringify(r.body)}`];
    if (r.method === "POST" && r.path === "/v1/values/yes") return ["yes"];
    if (r.method === "POST" && r.path === "/v1/auth/login/verify") return ["step-up"];
    return r.method === "POST" && r.path.endsWith("/trust") ? ["trust"] : [];
  });
}
const optionsFor = (deviceId: string | null) => `options ${JSON.stringify({ project: DOCS, deviceId })}`;

/** One tap and one prompt give the values and trust the folder; the page never says a name to the hub. */
export async function oneTapDoesBoth(page: Page, mock: MockClient, authenticator: Authenticator): Promise<void> {
  await withValues(mock, [HOOKS]);
  await openSignedIn(page, mock);
  await startInDocs(page);
  await settled(card(page));
  await expect(card(page).getByRole("heading")).toHaveText("First time on build-box");
  await expect(card(page).getByRole("status")).toHaveText(["docs gets the 6 values from its .env files. Everything that runs on build-box can read them.", "docs can run commands: 2 hooks (PreToolUse, PostToolUse)."]);
  await expect(card(page).getByRole("button")).toHaveText(["6 values", `Start with ${await unlockOf(page)}`, "Start without the values", "Not now"]);
  await expect(everywhere(page)).not.toBeChecked();
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(page, card(page), `${scheme} card with values`);
  }
  await noSidewaysScroll(page);
  // What the passkey signs is there before the tap: Safari runs a passkey only close to it.
  await expect.poll(() => sent(mock)).toEqual([optionsFor(SERVER)]);

  // No name stands on the card before a tap on the count.
  const count = card(page).getByRole("button", { name: "6 values" });
  await expect(card(page)).not.toContainText("STRIPE_KEY");
  await count.click();
  await expect(card(page).getByRole("listitem")).toHaveText([".env: DATABASE_URL, STRIPE_KEY, SESSION_SECRET", ".env.local: MAIL_TOKEN, SENTRY_DSN, ADMIN_EMAIL"]);
  await count.click();
  await expect(card(page).getByRole("listitem")).toHaveCount(0);

  const before = (await authenticator.calls()).get;
  await (await startButton(page)).click();
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
  expect((await authenticator.calls()).get).toBe(before + 1);
  expect(await sent(mock)).toEqual([optionsFor(SERVER), "yes", "trust"]);
  const said = JSON.stringify((await mock.log()).map((r) => [r.path, r.query, r.body]));
  for (const name of Object.values(NAMES).flat()) expect(said).not.toContain(name);
}

/** "Start without them" is one prompt too, and no yes. */
export async function startsWithout(page: Page, mock: MockClient, authenticator: Authenticator): Promise<void> {
  await withValues(mock);
  await openSignedIn(page, mock);
  await startInDocs(page);
  await expect(card(page).getByRole("status")).toHaveCount(1);
  const before = (await authenticator.calls()).get;
  await card(page).getByRole("button", { name: "Start without them" }).click();
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
  expect((await authenticator.calls()).get).toBe(before + 1);
  expect(await sent(mock)).toEqual([optionsFor(SERVER), "step-up", "trust"]);
}

/** The yes stands and the start did not get through: the card stays, and the next tap needs no prompt. */
export async function theSecondRequestFails(page: Page, mock: MockClient, authenticator: Authenticator): Promise<void> {
  await withValues(mock);
  await openSignedIn(page, mock);
  await startInDocs(page);
  await mock.fail({ method: "POST", path: "/v1/session-requests/*", status: 503, code: "unavailable" });
  await (await startButton(page)).click();
  await expect(page.locator('[data-slot="toast"]')).toContainText("Your hub is busy.");
  await expect(card(page).getByRole("button")).toHaveText(["6 values", "Start", "Not now"]);
  await expect(everywhere(page)).toHaveCount(0);
  const before = (await authenticator.calls()).get;
  await card(page).getByRole("button", { name: "Start", exact: true }).click();
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
  expect((await authenticator.calls()).get).toBe(before);
  expect(await sent(mock)).toEqual([optionsFor(SERVER), "yes", "trust", "trust"]);
}

/** The switch asks the hub for another text: one for every machine. */
export async function onAllMyMachines(page: Page, mock: MockClient, authenticator: Authenticator): Promise<void> {
  await withValues(mock);
  await openSignedIn(page, mock);
  await startInDocs(page);
  await expect.poll(() => sent(mock)).toEqual([optionsFor(SERVER)]);
  await everywhere(page).check();
  await expect.poll(() => sent(mock)).toEqual([optionsFor(SERVER), optionsFor(null)]);
  const before = (await authenticator.calls()).get;
  await (await startButton(page)).click();
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
  expect((await authenticator.calls()).get).toBe(before + 1);
  expect(await sent(mock)).toEqual([optionsFor(SERVER), optionsFor(null), "yes", "trust"]);
}

/** The owner closes the browser's prompt: nothing is sent, nothing is reported, and the card is as it was. */
export async function thePromptIsClosed(page: Page, mock: MockClient): Promise<void> {
  await withValues(mock);
  await openSignedIn(page, mock);
  await startInDocs(page);
  await expect.poll(() => sent(mock)).toEqual([optionsFor(SERVER)]);
  await page.evaluate(() => {
    const real = navigator.credentials.get.bind(navigator.credentials);
    navigator.credentials.get = async () => {
      navigator.credentials.get = real;
      await new Promise((r) => setTimeout(r, 400));
      throw new DOMException("The owner closed the prompt", "NotAllowedError");
    };
  });
  await (await startButton(page)).click();
  // The text for the next tap is there again.
  await expect.poll(() => sent(mock)).toEqual([optionsFor(SERVER), optionsFor(SERVER)]);
  await expect(page.locator('[data-slot="toast"]')).toHaveCount(0);
  await expect(card(page).getByRole("alert")).toHaveCount(0);
  await (await startButton(page)).click();
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
}

/** The hub asks its oldest passkey: where this browser has another one, the card names the phone or computer. */
export async function namesTheOtherPasskey(page: Page, mock: MockClient): Promise<void> {
  await mock.olderPasskey("Work phone");
  await withValues(mock);
  await openSignedIn(page, mock);
  await startInDocs(page);
  await expect(card(page)).toContainText("Confirm once with “Work phone”, which you signed in with first. Do it there, or scan the code that shows here.");
  await expect(card(page)).toContainText("No longer have it? Run npx lunafold init --recover on your computer.");
  await expect(card(page).getByRole("button", { name: "Start", exact: true })).toBeVisible();
  await noSidewaysScroll(page);
}

/** The server has another key than when the card came: one line says why, and what is signed is for the new key. */
export async function theServerHasANewKey(page: Page, mock: MockClient, authenticator: Authenticator): Promise<void> {
  await withValues(mock);
  await openSignedIn(page, mock);
  await startInDocs(page);
  await expect.poll(() => sent(mock)).toEqual([optionsFor(SERVER)]);
  await mock.patchDevice("machine", { sealKey: NEW_KEY });
  await expect(card(page).getByRole("alert")).toHaveText("build-box has a new key, so it asks you once more.");
  await expect.poll(() => sent(mock)).toEqual([optionsFor(SERVER), optionsFor(SERVER)]);
  const before = (await authenticator.calls()).get;
  await (await startButton(page)).click();
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
  expect((await authenticator.calls()).get).toBe(before + 1);
  const { yeses } = (await (await page.request.get("/v1/values")).json()) as { yeses: Array<{ statement: string }> };
  expect(yeses.map((y) => (JSON.parse(y.statement) as { keys: unknown }).keys)).toEqual([[{ deviceId: SERVER, sealKey: NEW_KEY }]]);
}

/** Another device answered while the card was open: it goes, and nothing asks for a passkey. */
export async function answeredElsewhere(page: Page, mock: MockClient, authenticator: Authenticator): Promise<void> {
  await withValues(mock);
  await openSignedIn(page, mock, "/", { stepUp: true });
  await startInDocs(page);
  await expect(card(page)).toBeVisible();
  const before = (await authenticator.calls()).get;
  const { path } = (await mock.log()).find((r) => r.method === "GET" && r.path.startsWith("/v1/session-requests/"))!;
  const answered = await page.evaluate(async (path) => {
    const { trust } = (await (await fetch(path)).json()) as { trust: { listedAt: number } };
    const res = await fetch(`${path}/trust`, { method: "POST", headers: { "Lunafold-Request": "1", "Content-Type": "application/json" }, body: JSON.stringify({ listedAt: trust.listedAt }) });
    return res.status;
  }, path);
  expect(answered).toBe(200);
  await expect(card(page)).toHaveCount(0);
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
  expect((await authenticator.calls()).get).toBe(before);
  expect(await sent(mock)).toEqual([optionsFor(SERVER), "trust"]);
}

/** Without a network the card stays, with one line that says why; back online the same tap works. */
export async function withoutANetwork(page: Page, mock: MockClient): Promise<void> {
  await withValues(mock);
  await openSignedIn(page, mock);
  await startInDocs(page);
  await expect.poll(() => sent(mock)).toEqual([optionsFor(SERVER)]);
  await mock.offline(true);
  await (await startButton(page)).click();
  await expect(page.locator('[data-slot="toast"]').first()).toContainText("Your hub did not answer. Check the connection.");
  await expect(card(page)).toBeVisible();
  await mock.offline(false);
  await expect(async () => {
    if (await card(page).isVisible()) await (await startButton(page)).click({ timeout: 1000 });
    await expect(page).toHaveURL(SESSION, { timeout: 5000 });
  }).toPass({ timeout: 25_000 });
}

/** A start that was left asks by itself, as a sheet over the page the owner is on. */
export async function asksAfterItWasLeft(page: Page, mock: MockClient, authenticator: Authenticator): Promise<void> {
  await withValues(mock);
  await openSignedIn(page, mock);
  await startInDocs(page);
  await expect(room(page)).toHaveAttribute("data-step", "waiting");
  await room(page).getByRole("button", { name: "Close" }).click();
  const sheet = page.getByRole("dialog", { name: "First time on build-box" });
  await settled(sheet);
  await expect(sheet.getByRole("status")).toHaveText("docs gets the 6 values from its .env files. Everything that runs on build-box can read them.");
  const before = (await authenticator.calls()).get;
  await sheet.getByRole("button", { name: `Start with ${await unlockOf(page)}` }).click();
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
  expect((await authenticator.calls()).get).toBe(before + 1);
  expect(await sent(mock)).toEqual([optionsFor(SERVER), "yes", "trust"]);
}

/** A prompt in a session waits for the same yes, on the page of all that needs the owner and at the end of the chat. */
export async function asksInTheChat(page: Page, mock: MockClient, authenticator: Authenticator): Promise<void> {
  const queue = [{ promptId: "prm_01m9zm4d4rancj3y4msgagehn7", content: [{ type: "text", text: "Run the checks" }], from: { kind: "web_session", id: "w" }, queuedAt: 1, state: "queued" }];
  await withValues(mock);
  await mock.patchSession(S_LONG, { state: "paused", pausedReason: "trust_needed", queue, trust: { spaceId: NS, cwd: "docs", listedAt: 7, groups: [VALUES], changes: [], values: asked({ ready: false, signIns: ["ANTHROPIC_API_KEY"] }) } });
  await openSignedIn(page, mock, "/#/needs");
  await expect(page.getByText("First time on build-box").first()).toBeVisible();
  await page.goto(chat(S_LONG));
  const asks = page.locator('[data-slot="chat-scroll"] [data-slot="session-banner"]');
  await expect(asks.getByRole("heading")).toHaveText("First time on build-box");
  await expect(asks).toContainText("docs gets the 6 values from its .env files. Everything that runs on build-box can read them. The computer that had them last is asleep or away, so this session may start without them. They come when a computer that has them is back. Claude could use ANTHROPIC_API_KEY to sign in.");
  const before = (await authenticator.calls()).get;
  await asks.getByRole("button", { name: `Start with ${await unlockOf(page)}` }).click();
  await expect(page.locator('[data-slot="chat"]')).toContainText("Done: Run the checks.");
  expect((await authenticator.calls()).get).toBe(before + 1);
  expect((await sent(mock)).filter((s) => !s.startsWith("options"))).toEqual(["yes", "trust"]);
}

const values = (page: Page) => page.getByRole("region", { name: "Values", exact: true });

/** The server's page: a project that has them, one that was started without, and the way back for both. */
export async function theServersPage(page: Page, mock: MockClient, authenticator: Authenticator): Promise<void> {
  // The sessions of the seed ran in "lunafold" on the server; nothing ran in "docs" there.
  const lunafold = { spaceId: NS, root: "lunafold" };
  await mock.projects([{ root: "docs", name: "docs" }, { root: "lunafold", name: "lunafold" }, { root: "never", name: "never" }]);
  await mock.patchDevice("machine", { sealKey: KEY });
  // Only a session was started there without values: nothing else offers them on this page, so without sessions both are given.
  const yeses = [DOCS, ...(mock.ourSessions ? [] : [lunafold])].map((project) => ({ project, deviceId: SERVER }));
  await mock.values({ files: [...files(DOCS, false), ...files(lunafold, mock.ourSessions), ...files({ spaceId: NS, root: "never" })], yeses });
  await openSignedIn(page, mock, `/#/machines/${SERVER}`);
  const rows = values(page).getByRole("listitem");
  const waiting = "6 values, waiting until Studio MacBook is awakeTake back";
  await expect(rows).toHaveText([`docs${waiting}`, mock.ourSessions ? "lunafold6 values, not givenGive" : `lunafold${waiting}`]);
  await expect(values(page)).not.toContainText("STRIPE_KEY");
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(page, values(page), `${scheme} values of a server`);
  }
  await noSidewaysScroll(page);

  // The computer wakes up: the page says what is still missing, and looks again by itself until it is there.
  await mock.patchDevice("laptop", { presence: "online" });
  await expect(rows.first()).toHaveText("docs6 values, not there yetTake back");
  await mock.values({ files: [...files(DOCS), ...files(lunafold), ...files({ spaceId: NS, root: "never" })], yeses });
  await expect(rows.first()).toHaveText("docs6 valuesTake back");

  // Give: one question and one prompt.
  const before = (await authenticator.calls()).get;
  if (mock.ourSessions) {
    await rows.nth(1).getByRole("button", { name: "Give the values of lunafold" }).click();
    const give = page.getByRole("alertdialog", { name: "Give lunafold its 6 values?" });
    await expect(give).toContainText("Everything that runs on cloud can read them.");
    await give.getByRole("button", { name: `Give with ${await unlockOf(page)}` }).click();
    await expect(give).toHaveCount(0);
  }
  await expect(rows.nth(1)).toHaveText("lunafold6 valuesTake back");
  const prompts = before + (mock.ourSessions ? 1 : 0);
  expect((await authenticator.calls()).get).toBe(prompts);

  // The names, and the computer's values once more.
  await rows.nth(1).getByRole("button", { name: "6 values" }).click();
  const names = page.getByRole("dialog", { name: "The values of lunafold" });
  await expect(names.getByRole("listitem").first()).toHaveText(".env: DATABASE_URL, STRIPE_KEY, SESSION_SECRET");
  await names.getByRole("button", { name: "Use my computer's values" }).click();
  await expect(names).toHaveCount(0);
  await expect(page.locator('[data-slot="toast"]')).toContainText("cloud takes your computer's values.");
  expect((await mock.log()).filter((r) => r.path === "/v1/values/again").map((r) => r.body)).toEqual([{ deviceId: SERVER, ...lunafold }]);

  // Take back: one question, no prompt. No session ran in docs, so its row goes; lunafold can be given again.
  await rows.first().getByRole("button", { name: "Take back the values of docs" }).click();
  const back = page.getByRole("alertdialog", { name: "Take back the values of docs?" });
  await expect(back).toContainText("cloud takes them out of the files of docs.");
  await back.getByRole("button", { name: "Cancel" }).click();
  await expect(back).toHaveCount(0);
  await expect(rows).toHaveCount(2);
  await rows.first().getByRole("button", { name: "Take back the values of docs" }).click();
  await back.getByRole("button", { name: "Take back" }).click();
  await expect(rows).toHaveText(["lunafold6 valuesTake back"]);
  await expect(back).toHaveCount(0);
  expect((await authenticator.calls()).get).toBe(prompts);
}

/** Nothing stands there where no project has values, for a computer, and with a hub from before them. */
export async function noRowWithoutValues(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, `/#/machines/${SERVER}`);
  const rename = page.getByRole("button", { name: "Rename" });
  await expect(rename).toBeVisible();
  await expect(values(page)).toHaveCount(0);
  // A server without a key costs no request.
  expect((await mock.log()).filter((r) => r.path === "/v1/values")).toEqual([]);
  await mock.patchDevice("machine", { sealKey: KEY });
  await expect.poll(async () => (await mock.log()).filter((r) => r.path === "/v1/values").length).toBe(1);
  await expect(rename).toBeVisible();
  await expect(values(page)).toHaveCount(0);
  await mock.fail({ method: "GET", path: "/v1/values", status: 404, code: "not_found" });
  await page.reload();
  await expect(rename).toBeVisible();
  await expect(page.locator('[data-slot="toast"]')).toHaveCount(0);
  await page.goto(`/#/machines/${COMPUTER}`);
  await expect(rename).toBeVisible();
  await expect(values(page)).toHaveCount(0);
}
