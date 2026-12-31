import type { Locator, Page } from "@playwright/test";
import { confirmStepUp, expect, idOf, leaveApp, openSignedIn, shiftOf, test, unlockOf, type MockClient } from "./fixtures.ts";
import { settled, shot, SHOTS_DIR } from "./kit-cases.ts";
import { LAPTOP, PHONE } from "./look.ts";
import { NS, S_DEMO } from "./mock/ids.ts";
import { agentsWithModels, answeredBeforeItsCode, awayMovesNothing, bar, choose, field, modelsByTheirNames, namesAFile, neverWithoutTheWords, newSessionPictures, newSessionRoom, noLineThroughAnother, openRoom, pickEverything, pickWhereItRuns, room, runOn, roomOnItsColumn, SESSION, start, starts, takenBack, theFirstWordComesLate, theWaitInTheSameRoom, wait, whatAProjectStartsWith, words, workIn } from "./new-session-cases.ts";
import { expectLayout } from "./shell-cases.ts";

test.use({ ourSessions: true });

// Starting a session (files-api.md §10.3): New session, the wait for a machine, and a folder whose own files can run
// commands (D-344), in both phone browsers. new-session.laptop.spec.ts has it at laptop and tablet size.

test("starts a session and opens it once created; a lost connection and a failed read do not end the wait (files-api.md §10.3)", async ({ page, mock }) => {
  await mock.home("busy");
  await openSignedIn(page, mock);
  await openRoom(page);
  await words(page).fill("Summarise the plan");
  // Nothing is pushed any more, and three failures use up one read and its two retries: the request itself is read.
  await mock.delay(60_000, { path: "/v1/ws/view" });
  await mock.closeViewers(1001);
  await mock.fail({ method: "GET", path: "/v1/session-requests/*", status: 503, code: "unavailable", times: 3 });
  await start(page).click();
  await expect(wait(page)).toBeVisible();
  await expect(page).toHaveURL(SESSION, { timeout: 20_000 });
  // One request, for the folder the form named: the project used last.
  expect(await starts(mock)).toMatchObject([{ agent: "claude", spaceId: NS, cwd: "lunafold", prompt: [{ type: "text", text: "Summarise the plan" }], agentModeId: "default" }]);
  expect((await mock.log()).filter((r) => r.method === "GET" && r.path.startsWith("/v1/session-requests/")).length).toBeGreaterThan(3);
});

const HOOKS = { group: "hooks", count: 2, names: ["PreToolUse", "PostToolUse"] };
const SERVERS = { group: "mcp", count: 3, names: ["github", "postgres", "sentry"] };

/** Fills New session for the folder `docs` and starts it. */
async function startInDocs(page: Page, prompt = "Tidy the notes", macSleeps = true): Promise<void> {
  await openRoom(page);
  await workIn(page, "docs");
  // No session was in this folder yet: it starts on the Mac, and the owner picks another machine while that sleeps.
  if (macSleeps) await runOn(page);
  await words(page).fill(prompt);
  await start(page).click();
}

/** The question of a folder's own commands, on the page of the start. */
const question = (page: Page, name = "Trust docs for Claude?") => room(page).getByRole("region", { name });
/** The same by itself, over any page: the start was left. */
const asked = (page: Page) => page.getByRole("dialog", { name: "Trust docs for Claude?" });
const trusts = async (mock: MockClient) => (await mock.log()).filter((r) => r.method === "POST" && r.path.endsWith("/trust"));

test("a folder whose files run commands waits for one tap with the passkey, then the session opens (D-344)", async ({ page, mock, authenticator }) => {
  await mock.folderCommands("docs", { groups: [HOOKS, SERVERS], changes: [] });
  await openSignedIn(page, mock);
  await startInDocs(page);
  // The question stands under the owner's words: its title, one line, and two buttons. The first names the device's unlock.
  const card = question(page);
  const trust = `Trust with ${await unlockOf(page)}`;
  await expect(card.getByRole("status")).toHaveText("It can run commands: 2 hooks (PreToolUse, PostToolUse), 3 MCP servers (github, postgres, ...).");
  await expect(card.getByRole("button")).toHaveText([trust, "Not now"]);
  await expect(room(page).locator('[data-slot="start-message"]')).toHaveText("Tidy the notes");
  // Nothing starts while it waits.
  await page.waitForTimeout(1500);
  await expect(page).toHaveURL(/\/(#\/)?$/);
  await expect(card).toBeVisible();
  // One tap: the button runs the passkey itself, with no sheet between, before the router hears it.
  const before = (await authenticator.calls()).get;
  await card.getByRole("button", { name: trust }).click();
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
  await expect(page.getByRole("dialog", { name: "Confirm it is you" })).toHaveCount(0);
  expect((await authenticator.calls()).get).toBe(before + 1);
  const paths = (await mock.log()).map((r) => `${r.method} ${r.path}`);
  expect(paths.findIndex((p) => /^POST \/v1\/session-requests\/req_[^/]+\/trust$/.test(p))).toBeGreaterThan(paths.indexOf("POST /v1/auth/login/verify"));
  expect((await trusts(mock)).map((r) => r.body)).toEqual([{ listedAt: expect.any(Number) }]);
});

test("on a phone on its side the question of a folder is in view with both its answers", async ({ page, mock }) => {
  await page.setViewportSize({ width: 844, height: 390 });
  await mock.folderCommands("docs", { groups: [HOOKS, SERVERS], changes: [] });
  await openSignedIn(page, mock);
  await startInDocs(page);
  const card = question(page);
  await expect(card.getByRole("status")).toBeInViewport({ ratio: 1 });
  for (const b of await card.getByRole("button").all()) await expect(b).toBeInViewport({ ratio: 1 });
  await card.getByRole("button", { name: "Not now" }).click();
  await expect(words(page)).toHaveValue("Tidy the notes");
});

test("a folder trusted before asks only about what is new, and a tap that came late reads the list again", async ({ page, mock }) => {
  await mock.folderCommands("docs", { groups: [{ group: "hooks", count: 1, names: ["SessionStart"] }], changes: [{ group: "hooks", name: "SessionStart", change: "added" }] });
  await openSignedIn(page, mock, "/", { stepUp: true });
  await startInDocs(page);
  const card = question(page, "Trust what is new in docs?");
  const trust = card.getByRole("button", { name: `Trust with ${await unlockOf(page)}` });
  await expect(card.getByRole("status")).toHaveText("New: 1 hook (SessionStart).");
  await mock.fail({ method: "POST", path: "/v1/session-requests/*", status: 409, code: "invalid_state", details: { state: "pending" } });
  await trust.click();
  await expect.poll(async () => (await trusts(mock)).length).toBe(1);
  await expect(card).toBeVisible();
  await expect(room(page).getByRole("alert")).toHaveCount(0);
  await expect(page.locator('[data-slot="toast"]')).toHaveCount(0);
  await trust.click();
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
});

test("Not now gives the form back with its words, and starts nothing", async ({ page, mock }) => {
  await mock.folderCommands("docs", { groups: [{ group: "env", count: 1, names: ["ANTHROPIC_BASE_URL"] }], changes: [] });
  await openSignedIn(page, mock);
  await startInDocs(page, "Write the release notes");
  await expect(question(page)).toContainText("1 environment variable (ANTHROPIC_BASE_URL)");
  await question(page).getByRole("button", { name: "Not now" }).click();
  await expect(words(page)).toHaveValue("Write the release notes");
  await expect(field(page, "Project")).toHaveAccessibleName("Project: docs");
  expect(await trusts(mock)).toEqual([]);
  expect((await takenBack(mock)).length).toBe(1);
  // Another start is another request, not the cancelled one again.
  await start(page).click();
  await expect(question(page)).toBeVisible();
  const [first, second] = await starts(mock);
  expect(second!.idempotencyKey).not.toBe(first!.idempotencyKey);
});

test("a start that was left comes back when the folder needs the owner, and Home keeps the question", async ({ page, mock }) => {
  await mock.folderCommands("docs", { groups: [HOOKS], changes: [] });
  await openSignedIn(page, mock);
  await startInDocs(page);
  await expect(room(page)).toHaveAttribute("data-step", "waiting");
  await room(page).getByRole("button", { name: "Close" }).click();
  await expect(room(page)).toHaveCount(0);
  await expect(asked(page)).toBeVisible();
  // Closed again it waits with what needs the owner, also after a reload, until it is answered.
  await asked(page).getByRole("button", { name: "Close" }).click();
  await expect(asked(page)).toHaveCount(0);
  await page.goto("/#/needs");
  const card = page.locator('[data-slot="need-card"]', { hasText: "Trust docs for Claude?" });
  await expect(card).toBeVisible();
  await page.reload();
  // One card is open; the others are one line each.
  const open = card.getByRole("button", { name: "Open the question" });
  await expect(card).toBeVisible();
  if (!(await open.isVisible())) await card.getByRole("button").first().click();
  await expect(card).toContainText("2 hooks (PreToolUse, PostToolUse)");
  await open.click();
  await asked(page)
    .getByRole("button", { name: `Trust with ${await unlockOf(page)}` })
    .click();
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
  await page.goto("/#/needs");
  await expect(page.locator('[data-slot="need-card"]').first()).toBeVisible();
  await expect(card).toHaveCount(0);
});

test("a question that opened by itself takes the start back too, and the words are in the form again", async ({ page, mock }) => {
  await mock.folderCommands("docs", { groups: [HOOKS], changes: [] });
  await openSignedIn(page, mock);
  await startInDocs(page, "Tidy the notes and the plans");
  await expect(room(page)).toHaveAttribute("data-step", "waiting");
  await room(page).getByRole("button", { name: "Close" }).click();
  await asked(page).getByRole("button", { name: "Not now" }).click();
  await expect(words(page)).toHaveValue("Tidy the notes and the plans");
  await expect(field(page, "Project")).toHaveAccessibleName("Project: docs");
  expect((await takenBack(mock)).length).toBe(1);
  expect(await trusts(mock)).toEqual([]);
});

test("a start that fails is said in the form and nowhere else; one that fails after it was left waits on Home until it is closed", async ({ page, mock }) => {
  await mock.home("quiet");
  await mock.failStarts();
  await openSignedIn(page, mock);
  const card = page.locator('[data-slot="need-card"]', { hasText: "A new session in docs did not start." });
  await startInDocs(page, "Tidy the notes and the plans", false);
  await expect(room(page).getByRole("alert")).toHaveText("Not started. npm is missing");
  await expect(words(page)).toHaveValue("Tidy the notes and the plans");
  // Read there, it is closed at the hub too: Home has nothing to say about it.
  await expect.poll(async () => (await takenBack(mock)).length).toBe(1);
  await room(page).getByRole("button", { name: "Close" }).click();
  await expect(room(page)).toHaveCount(0);
  await expect(card).toHaveCount(0);

  await openRoom(page);
  await start(page).click();
  await expect(room(page)).toHaveAttribute("data-step", "waiting");
  await room(page).getByRole("button", { name: "Close" }).click();
  await expect(card).toBeVisible();
  await expect(card).toContainText("npm is missing");
  await expect(page.locator('[data-slot="nav-count"]')).toHaveText("1");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  // The next one has the words of the one that failed, and that one is closed with the tap.
  await card.getByRole("button", { name: "New session" }).click();
  await expect(words(page)).toHaveValue("Tidy the notes and the plans");
  await expect.poll(async () => (await takenBack(mock)).length).toBe(2);

  // It is there at the next start of the app as well, also on a device that never had the words.
  await start(page).click();
  await expect(room(page)).toHaveAttribute("data-step", "waiting");
  await room(page).getByRole("button", { name: "Close" }).click();
  await expect(card).toBeVisible();
  await page.reload();
  await expect(card).toBeVisible();
  await card.getByRole("button", { name: "Close" }).click();
  await expect(card).toHaveCount(0);
  await expect(page.locator('[data-slot="nav-count"]')).toHaveCount(0);
  await expect.poll(async () => (await takenBack(mock)).length).toBe(3);
  await page.reload();
  await expect(page.locator('[data-slot="session-row"]').first()).toBeVisible();
  await expect(card).toHaveCount(0);
});

test("a mode picked for one new session is not kept for the next one (D-377), and a plugin prompt asks for the passkey", async ({ page, mock }) => {
  await mock.home("busy");
  await openSignedIn(page, mock);
  await openRoom(page);
  await expect(field(page, "Permissions")).toHaveAccessibleName("Permissions: Ask me");
  await choose(page, "Permissions", "Accept edits");
  await start(page).click();
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
  await expect(room(page)).toHaveCount(0);
  await page.getByRole("textbox", { name: "Message", exact: true }).fill("/plugin install notes@market");
  await page.getByRole("button", { name: "Send" }).click();
  await confirmStepUp(page);
  await expect(page.locator('[data-slot="chat"]')).toContainText("/plugin install notes@market");
  await page.goto("/#/");
  await openRoom(page);
  await expect(field(page, "Permissions")).toHaveAccessibleName("Permissions: Ask me");
  // Nor does this browser keep it anywhere: after a reload it is the owner's default again.
  await page.reload();
  await openRoom(page);
  await expect(field(page, "Permissions")).toHaveAccessibleName("Permissions: Ask me");
});

test("two taps start a session in the project used last", async ({ page, mock }) => {
  await mock.home("busy");
  await openSignedIn(page, mock);
  await page.getByRole("button", { name: "New session" }).tap();
  await start(page).tap();
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
  expect(await starts(mock)).toMatchObject([{ agent: "claude", spaceId: NS, cwd: "lunafold", prompt: null, agentModeId: "default" }]);
  // Without a first message the session's page is there with its empty box.
  await expect(room(page)).toHaveCount(0);
  await expect(page.getByRole("textbox", { name: "Message", exact: true })).toBeVisible();
  // It has taken the place of New session in the history: one step back is the page he came from.
  await page.waitForTimeout(500);
  await expect(page).toHaveURL(SESSION);
  await page.goBack();
  await expect(page.locator('[data-slot="home-screen"]')).toBeVisible();
  await expect(room(page)).toHaveCount(0);
});

test("a start that failed gives the form back with its words and one line; the same start again is the same request", async ({ page, mock }) => {
  await mock.home("busy");
  await openSignedIn(page, mock);
  await openRoom(page);
  await words(page).fill("Write the release notes");
  await mock.fail({ method: "POST", path: "/v1/sessions", status: 409, code: "conflict", times: 1 });
  await start(page).click();
  const problem = room(page).getByRole("alert");
  await expect(problem).toHaveText(/^Not started\. /);
  await expect(words(page)).toHaveValue("Write the release notes");
  await expect(page).toHaveURL(/\/(#\/)?$/);
  // Typing takes the line away: it was about the start before.
  await start(page).click();
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
  const [first, second] = await starts(mock);
  expect(second).toEqual(first);
});

test("a start that is closed goes on, and one that fails then says so and keeps the words", async ({ page, mock }) => {
  await mock.home("busy");
  await openSignedIn(page, mock);
  await openRoom(page);
  await words(page).fill("Write the release notes");
  await start(page).click();
  await expect(room(page)).toHaveAttribute("data-step", "waiting");
  await room(page).getByRole("button", { name: "Close" }).click();
  await expect(room(page)).toHaveCount(0);
  // Nothing was taken back: the session comes, and the owner stays where he is.
  await expect.poll(async () => (await mock.log()).filter((r) => /^\/v1\/session-requests\//.test(r.path)).every((r) => r.method === "GET")).toBe(true);
  // It has no title yet: its first words stand for one.
  await expect(page.getByRole("link", { name: /^Write the release notes/ }).first()).toBeVisible();
  await expect(page).toHaveURL(/\/(#\/)?$/);
  await openRoom(page);
  await expect(words(page)).toHaveValue("");

  await words(page).fill("Upgrade the server");
  await mock.fail({ method: "POST", path: "/v1/sessions", status: 409, code: "conflict", times: 1 });
  // The hub answers once it is closed, however long the tap takes: an answer before that would stand in the form.
  let answers!: () => void;
  const closed = new Promise<void>((resolve) => (answers = resolve));
  await page.route(/\/v1\/sessions$/, async (route) => {
    if (route.request().method() === "POST") await closed;
    await route.fallback();
  });
  await start(page).click();
  await room(page).getByRole("button", { name: "Close" }).click();
  await expect(room(page)).toHaveCount(0);
  answers();
  await expect(page.locator('[data-slot="toast"]')).toContainText("Not started.");
  await openRoom(page);
  await expect(words(page)).toHaveValue("Upgrade the server");
});

test("a start that its machine holds up goes on with one tap on another one", async ({ page, mock }) => {
  await agentsWithModels(mock);
  await openSignedIn(page, mock);
  await openRoom(page);
  await words(page).fill("Write the release notes");
  await mock.holdStarts("machine_start_failed");
  await start(page).click();
  await expect(wait(page)).toContainText("build-box did not start.");
  await mock.holdStarts(false);
  await room(page).getByRole("button", { name: "Start on Studio MacBook" }).click();
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
  const [first, second] = await starts(mock);
  expect(first).toMatchObject({ deviceId: await idOf(page, "build-box") });
  expect(second).toEqual({ ...first, idempotencyKey: expect.any(String), deviceId: await idOf(page, "Studio MacBook") });
  expect(second!.idempotencyKey).not.toBe(first!.idempotencyKey);
  expect((await takenBack(mock)).length).toBe(1);
});

test("machine and model are picked with one tap each, and the request has them", async ({ page, mock }) => {
  await pickEverything(page, mock);
});

test("every model has its whole name with its version, in the list and in the bar", async ({ page, mock }) => {
  await modelsByTheirNames(page, mock, [320, 360, 390]);
});

test("when the machine used last sleeps, the ones that are on are one tap each", async ({ page, mock }) => {
  await pickWhereItRuns(page, mock);
});

test("no frame is without the owner's words, from the tap to the session", async ({ page, mock }) => {
  await neverWithoutTheWords(page, mock);
});

test("a machine that begins late: the session's page has the owner's words at their place and says what it waits for", async ({ page, mock }) => {
  await theFirstWordComesLate(page, mock);
});

test("a word with @ names a file of the folder, one with / says when the commands come, and Escape puts the list away", async ({ page, mock }) => {
  await namesAFile(page, mock);
});

test("the hub out of reach is one line beside the way out, and nothing moves for it", async ({ page, mock }) => {
  await awayMovesNothing(page, mock);
});

test("a photo goes along: its picture is in the first message at once, and in the request once the hub has it", async ({ page, mock }) => {
  await mock.home("busy");
  await openSignedIn(page, mock);
  await openRoom(page);
  const png = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==", "base64");
  await room(page).locator('[data-slot="attach-input"]').setInputFiles({ name: "screen.png", mimeType: "image/png", buffer: png });
  await expect(room(page).getByRole("img", { name: "screen.png" })).toBeVisible();
  await words(page).fill("Fix this");
  // Closing New session loses nothing, the photo included.
  await room(page).getByRole("button", { name: "Close" }).click();
  await openRoom(page);
  await expect(words(page)).toHaveValue("Fix this");
  await expect(room(page).getByRole("img", { name: "screen.png" })).toBeVisible();
  await start(page).click();
  await expect(room(page).locator('[data-slot="start-message"]').getByRole("img", { name: "screen.png" })).toBeVisible();
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
  expect((await starts(mock))[0]!.prompt).toEqual([
    { type: "image", mimeType: "image/png", data: "", uri: expect.stringMatching(/^lunafold-blob:[0-9a-f]{64}$/) },
    { type: "text", text: "Fix this" },
  ]);
  await expect(page.locator('main [data-slot="msg-user"]').getByRole("button", { name: /^Your picture/ })).toBeVisible();
});

test("Back on a phone closes New session and keeps the page and the words", async ({ page, mock }) => {
  await mock.home("busy");
  await openSignedIn(page, mock);
  await page.goto("/#/projects");
  await expect(page.locator('[data-slot="projects-screen"]')).toBeVisible();
  await openRoom(page);
  await words(page).fill("An idea for later");
  await page.goBack();
  await expect(room(page)).toHaveCount(0);
  await expect(page).toHaveURL(/#\/projects$/);
  await openRoom(page);
  await expect(words(page)).toHaveValue("An idea for later");
  // The Close button leaves no entry of its own behind: Back leaves the page.
  await room(page).getByRole("button", { name: "Close" }).click();
  await expect(room(page)).toHaveCount(0);
  await page.goBack();
  await expect(page).toHaveURL(/\/(#\/)?$/);
});

test("New session opened from the sidebar stays, with its words and its picks, when the sidebar goes and comes", async ({ page, mock }) => {
  await mock.demo();
  const turned = { width: 844, height: 390 };
  await page.setViewportSize(turned);
  await openSignedIn(page, mock, `/#/s/${S_DEMO}`);
  await expect(page.locator('main [data-slot="session-screen"]')).toBeVisible();
  await page.locator('[data-slot="sidebar"]').getByRole("button", { name: "New session" }).click();
  await settled(room(page));
  // A phone on its side has room for the form alone: all of it is in view.
  await expect(start(page)).toBeInViewport({ ratio: 1 });
  await workIn(page, "docs");
  await words(page).fill("Start with the tests");
  for (const [size, layout] of [[PHONE, "phone"], [LAPTOP, "laptop"], [turned, "tablet"]] as const) {
    await page.setViewportSize(size);
    await expect(page.locator('[data-slot="app-shell"]')).toHaveAttribute("data-layout", layout);
    // The page under it is whole at every width: its sidebar, its one main element and its top bar.
    await expectLayout(page, size);
    // It fills what the sidebar leaves. The sidebar takes a moment to open or fold: the two are read in one look, once
    // it stands still.
    let box: number[] | null = null;
    await expect.poll(async () => (box = await roomOnItsColumn(page)), `${size.width} wide`).not.toBeNull();
    expect(box!.slice(1), `${size.width} wide`).toEqual([0, size.width - box![0]!, size.height]);
    await expect(field(page, "Project"), `${size.width} wide`).toHaveAccessibleName("Project: docs");
    await expect(words(page), `${size.width} wide`).toHaveValue("Start with the tests");
    await expect(start(page)).toBeInViewport({ ratio: 1 });
  }
  expect(await starts(mock)).toEqual([]);
});

test("nothing in New session jumps while a slow hub answers, and a long wait says so", async ({ page, mock }) => {
  await mock.home("busy");
  await openSignedIn(page, mock);
  const shift = await shiftOf(page, async () => {
    await leaveApp(page);
    await page.evaluate(() => localStorage.removeItem("lunafold.last"));
    await mock.delay(1200);
    await mock.delay(0, { path: "/v1/auth/me" });
    await page.goto("/");
    await openRoom(page);
    // The four fields wait in their own shape, and what is typed meanwhile stays.
    await expect(room(page).locator('[data-slot="bar"] [aria-busy="true"]')).toHaveCount(4);
    await words(page).fill("Write the release notes");
    await expect.poll(() => bar(page), { timeout: 10_000 }).toEqual(["Project lunafold", "Agent Claude", "Machine build-box", "Model Opus 5.6"]);
    await expect(words(page)).toHaveValue("Write the release notes");
    await page.waitForTimeout(600);
    await mock.delay(0);
  });
  if (shift) expect(shift.sum, shift.what.join("\n")).toBeLessThan(0.02);

  // Before the hub has said a word there is nothing to start; after 2 seconds the page says what it waits for.
  await leaveApp(page);
  await page.evaluate(() => localStorage.removeItem("lunafold.last"));
  await mock.delay(60_000);
  await mock.delay(0, { path: "/v1/auth/me" });
  await page.goto("/");
  await openRoom(page);
  await expect(start(page)).toBeDisabled();
  await expect(room(page).locator('[data-slot="slow-line"]')).toHaveText("Reaching your hub…");
  await mock.delay(0);
});

test.describe(() => {
  test.use({ viewport: PHONE });

  test("phone: New session fills the screen and says what it starts with", async ({ page, mock, browserName }) => {
    await newSessionRoom(page, mock, "phone", browserName);
    await openRoom(page);
    expect(await room(page).boundingBox()).toEqual({ x: 0, y: 0, width: PHONE.width, height: PHONE.height });
  });

  test("phone: the wait for the session is the same dialog, where the start can be taken back", async ({ page, mock }) => {
    await theWaitInTheSameRoom(page, mock);
  });

  test("phone: a tap before its code is there is answered at once, and the room takes the place of its picture", async ({ page, mock }) => {
    await answeredBeforeItsCode(page, mock, "phone");
  });

  test("phone: what a project starts with stands in New session alone, in whole words, and what is picked is kept", async ({ page, mock }) => {
    await whatAProjectStartsWith(page, mock);
  });

  test("phone: it opens over Home and closes with the moon at its place, and no line is read through another", async ({ page, mock }) => {
    await noLineThroughAnother(page, mock);
  });

  test("phone: with the keyboard up Start stays over the keys, however long the text is", async ({ page, mock }) => {
    // Safari and Chrome tell the page of the keyboard through `visualViewport` alone: a stand-in for it.
    await page.addInitScript(() => {
      const view = Object.assign(new EventTarget(), { width: 390, height: 844, offsetTop: 0, offsetLeft: 0, pageTop: 0, pageLeft: 0, scale: 1 });
      Object.defineProperty(window, "visualViewport", { value: view, configurable: true });
      Object.defineProperty(window, "__keyboard", { value: (px: number) => (Object.assign(view, { height: 844 - px }), view.dispatchEvent(new Event("resize"))) });
    });
    const keyboard = async (px: number) => {
      await page.evaluate((h) => (window as unknown as { __keyboard: (px: number) => void }).__keyboard(h), px);
      await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))));
    };
    const foot = async (of: Locator) => [(await of.boundingBox())!].map((b) => Math.round(b.y + b.height))[0]!;
    await mock.home("busy");
    await openSignedIn(page, mock);
    await openRoom(page);
    await words(page).tap();
    const long = Array.from({ length: 24 }, (_, i) => `Line ${i + 1}`).join("\n");
    await words(page).fill(long);
    const free = (await words(page).boundingBox())!.height;
    await keyboard(336);
    expect(await foot(start(page))).toBeLessThanOrEqual(PHONE.height - 336);
    // On a phone of this size the field is as high as before, so the text in it stays where it is.
    expect((await words(page).boundingBox())!.height).toBe(free);
    // A small phone: the field gives way, never the button.
    await keyboard(844 - 330);
    expect(await foot(start(page))).toBeLessThanOrEqual(330);
    // The end of the text, where he types, is in view.
    await page.keyboard.press("End");
    await page.keyboard.type("!");
    expect(await words(page).evaluate((el: HTMLTextAreaElement) => Math.round(el.scrollHeight - el.clientHeight - el.scrollTop))).toBeLessThanOrEqual(1);
  });

  // `LF_SHOTS_DIR=<dir> npx playwright test e2e/new-session.spec.ts -g pictures` writes them: every state, dark and light.
  test("pictures in Safari's engine: New session", async ({ page, mock, browserName }) => {
    test.skip(SHOTS_DIR === "" || browserName !== "webkit", "LF_SHOTS_DIR=<dir> writes them, in the iPhone (WebKit) project");
    test.setTimeout(600_000);
    for (const scheme of ["dark", "light"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await newSessionPictures(page, mock, (scene) => shot(page, `webkit-${scene}-390-${scheme}`));
    }
  });
});
