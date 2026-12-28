import { NS, S_DEMO, S_ELICIT, S_ERROR, S_LAPTOP, S_LONG, S_MAIN, S_PAUSED } from "./mock/ids.ts";
import { confirmStepUp, expect, idOf, leaveApp, openSignedIn, shiftOf, test, unlockOf, type MockClient } from "./fixtures.ts";
import { settled, shot, SHOTS_DIR } from "./kit-cases.ts";
import { PHONE } from "./look.ts";
import { SCENE } from "./mock/home.ts";
import type { Page } from "@playwright/test";
import { aTallQuestionOpensAtItsBeginning, claudeAsksOnce, claudeAsksSeveral, claudeShowsItsPlan, quickQuestion, theRestOpensInPlace, theTappedLineStays, whatARealAgentDid, whatOpensIsSeen } from "./agent-cases.ts";
import {
  aPromptAfterAPause,
  aPromptShowsAtOnce,
  aPromptThatDidNotLeave,
  box,
  chatContent,
  commandsAndFiles,
  copiesCode,
  liveTextOverASubscribe,
  modeAsksByTheRunner,
  modeAsksFirst,
  modeListMarksTheChoice,
  modeOnItsMachine,
  modePicker,
  modeWithTheNextMessage,
  movesWithOneTap,
  namesStandWhole,
  onePanelAsks,
  openedInTheMiddleOfAReply,
  pastedPicture,
  photosAndFiles,
  questionCard,
  queuedPrompts,
  send,
  sessionMenu,
  streamedReply,
  theReplyNeverJumps,
  theReplyStaysAboveWhatWaited,
  twoTapsOnSend,
  workingStates,
} from "./session-cases.ts";
import { chat, permission } from "./shell-cases.ts";

test.use({ ourSessions: true });

// A session over the viewer WebSocket (stream.md §3, §4 and §8 to §10; files-api.md §10), in both phone browsers.
// session.laptop.spec.ts has the parts that look different on a laptop and a tablet, long.spec.ts a session of days.

async function requests(mock: MockClient, method: string, path: string) {
  return (await mock.log()).filter((r) => r.method === method && r.path === path);
}
const banner = (page: Page) => page.locator('[data-slot="composer"] [data-slot="session-banner"]');
const bar = (page: Page) => page.locator('[data-slot="session-bar"]');

test("a chat renders canonical events and keeps agent HTML inert", async ({ page, mock }) => {
  let dialogs = 0;
  page.on("dialog", (d) => {
    dialogs++;
    void d.dismiss();
  });
  await openSignedIn(page, mock, chat(S_MAIN));
  await expect(page.getByText("timer.Reset(wait)")).toBeVisible();
  await expect(page.locator("table").first()).toContainText("10 events/s");
  const link = page.getByRole("link", { name: "the design note" });
  await expect(link).toHaveAttribute("rel", /noopener/);
  await expect(page.locator("main script")).toHaveCount(0);
  await expect(page.getByText("Read debounce.go")).toBeVisible();
  await expect(permission(page)).toContainText("Run go test ./...");
  expect(dialogs).toBe(0);
  // The viewer subscribed to the session from the newest page's last seq (stream.md §4).
  const frames = await mock.frames();
  const sub = frames.find((f) => f.type === "session.subscribe" && f.sessionId === S_MAIN);
  expect(sub?.sinceSeq).toBe(113);
});

test("allowing a cloud permission needs no passkey and the queue moves on", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat(S_MAIN));
  await permission(page).getByRole("button", { name: "Allow", exact: true }).click();
  await expect(permission(page)).toContainText("Answer: Allow");
  const [answer] = await requests(mock, "POST", `/v1/sessions/${S_MAIN}/permissions/per_01m9zm4j1023cc1e44xz2renc6`);
  expect(answer?.body).toEqual({ outcome: { outcome: "selected", optionId: "allow_once" } });
  expect((await mock.log()).some((r) => r.path.startsWith("/v1/auth/login"))).toBe(false);
  // The tool result arrives (folded in the line of the command), the turn ends and the first queued prompt runs.
  await page.locator('[data-slot="tool-row"][data-group="run"] summary').last().click();
  await expect(page.getByText("all 42 tests passed")).toBeVisible();
  await expect(page.getByText("Done: Also update the sync tests.")).toBeVisible({ timeout: 10_000 });
});

test("allowing a laptop permission asks for the passkey first", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat(S_LAPTOP));
  await expect(permission(page)).toContainText(`asks for ${await unlockOf(page)}`);
  await permission(page).getByRole("button", { name: "Allow", exact: true }).click();
  // The button runs the device's own prompt; a browser that wants a tap of its own for it shows the sheet.
  const sheet = page.getByRole("dialog", { name: "Confirm it is you" });
  await expect(sheet.or(permission(page).getByText("Answer:"))).toBeVisible();
  if (await sheet.isVisible()) await confirmStepUp(page);
  await expect(permission(page)).toContainText("Answer: Allow");
  const paths = (await mock.log()).map((r) => r.path);
  expect(paths.indexOf("/v1/auth/login/verify")).toBeGreaterThanOrEqual(0);
  expect(paths.indexOf("/v1/auth/login/verify")).toBeLessThan(paths.indexOf(`/v1/sessions/${S_LAPTOP}/permissions/per_01m9zm4j1023cc1e44xz2renc9`));
});

test("a second answer from another viewer is shown as resolved", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat(S_MAIN));
  await expect(permission(page)).toContainText("Run go test ./...");
  await mock.emit(S_MAIN, "permission.resolved", "perm:per_01m9zm4j1023cc1e44xz2renc6:resolved", {
    requestId: "per_01m9zm4j1023cc1e44xz2renc6",
    outcome: { outcome: "selected", optionId: "reject_once" },
    by: "viewer",
    principal: { kind: "web_session", id: "wss_01m840t5e8v7egcs3fjs3mmhp5" },
  });
  await expect(permission(page)).toContainText("Answer: Reject");
  await expect(permission(page).getByRole("button")).toHaveCount(0);
});

test("a prompt streams the reply and ends the turn", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat(S_LONG));
  await expect(page.getByText("Step 450 of the long refactor.")).toBeVisible();
  await page.getByLabel("Message").fill("Add a burst test");
  await send(page).click();
  await expect(page.getByLabel("Message")).toHaveValue("");
  await expect(page.getByRole("button", { name: "Stop the reply" })).toBeVisible();
  await expect(page.getByText("Done: Add a burst test.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Stop the reply" })).toBeHidden();
  const [prompt] = await requests(mock, "POST", `/v1/sessions/${S_LONG}/prompt`);
  const body = prompt?.body as { idempotencyKey: string; content: unknown };
  expect(body.content).toEqual([{ type: "text", text: "Add a burst test" }]);
  expect(body.idempotencyKey).toMatch(/^[0-9a-z]{26}$/);
});

test("a prompt that failed with 503 is resent with the same idempotency key", async ({ page, mock }) => {
  await mock.fail({ method: "POST", path: `/v1/sessions/${S_LONG}/prompt`, status: 503, code: "unavailable", retryAfterMs: 200 });
  await openSignedIn(page, mock, chat(S_LONG));
  await page.getByLabel("Message").fill("Retry me");
  await send(page).click();
  await expect(page.getByText("Done: Retry me.")).toBeVisible();
  const sent = await requests(mock, "POST", `/v1/sessions/${S_LONG}/prompt`);
  expect(sent).toHaveLength(2);
  expect((sent[0]!.body as { idempotencyKey: string }).idempotencyKey).toBe((sent[1]!.body as { idempotencyKey: string }).idempotencyKey);
});

test("live ephemeral text shows while streaming and the canonical message replaces it", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat(S_LONG));
  await expect(page.getByText("Step 450 of the long refactor.")).toBeVisible();
  await mock.ephemeral(S_LONG, [{ n: 1, ts: Date.now(), update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text: "Partial answer" }, messageId: "msg_live1" } }]);
  await expect(page.getByText("Partial answer")).toBeVisible();
  await mock.emit(S_LONG, "acp.update", "msg:msg_live1:0", {
    update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text: "Partial answer, now complete." }, messageId: "msg_live1" },
    source: "transcript",
    promptId: null,
    recordUuid: null,
    truncated: null,
  });
  await expect(page.getByText("Partial answer, now complete.")).toBeVisible();
  await expect(page.getByText("Partial answer", { exact: true })).toHaveCount(0);
});

test("a reply stays above the message that waited behind it, also before its record is there", async ({ page, mock }) => {
  await theReplyStaysAboveWhatWaited(page, mock);
});

test("prompts queue while a turn waits; a queued prompt can be removed", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat(S_MAIN));
  const queue = page.getByLabel("Queued prompts");
  await expect(queue).toContainText("Also update the sync tests");
  await expect(queue).toContainText("sending…");
  await page.getByLabel("Message").fill("And bump the version");
  await send(page).click();
  await expect(queue).toContainText("And bump the version");
  await queue.locator('[data-slot="queue-item"]', { hasText: "And bump the version" }).getByRole("button", { name: "Remove from queue" }).click();
  await expect(queue).not.toContainText("And bump the version");
  expect((await mock.log()).some((r) => r.method === "DELETE" && r.path.startsWith(`/v1/sessions/${S_MAIN}/queue/prm_`))).toBe(true);
});

test("stop cancels the reply and its open permission", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat(S_MAIN));
  await page.getByRole("button", { name: "Stop the reply" }).click();
  await expect(permission(page)).toContainText("Answer:");
  await expect(page.getByRole("button", { name: "Stop the reply" })).toBeHidden();
  expect(await requests(mock, "POST", `/v1/sessions/${S_MAIN}/cancel`)).toHaveLength(1);
});

test("an elicitation form validates, then submits typed values", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat(S_ELICIT));
  const card = page.getByRole("region", { name: "Question from the agent" });
  await expect(card).toContainText("Which branch should I push to?");
  // A URL with user info is shown with its real host marked (auth.md §9).
  await expect(card).toContainText("phish.example");
  await expect(card.getByRole("link")).toHaveCount(0);
  await card.getByLabel("Tag").fill("v");
  await card.getByRole("button", { name: "Submit" }).click();
  await expect(card.getByRole("alert").first()).toBeVisible();
  expect(await requests(mock, "POST", `/v1/sessions/${S_ELICIT}/elicitations/eli_01m9zm4k083khznb8rysdtkv9m`)).toHaveLength(0);
  await card.getByLabel("Branch").selectOption("release/0.1");
  await card.getByLabel("Tag").fill("v0.1.0");
  await card.getByRole("button", { name: "Submit" }).click();
  await expect(card.getByRole("button", { name: "Submit" })).toBeHidden();
  const [sent] = await requests(mock, "POST", `/v1/sessions/${S_ELICIT}/elicitations/eli_01m9zm4k083khznb8rysdtkv9m`);
  expect(sent?.body).toEqual({ response: { action: "accept", content: { branch: "release/0.1", tag: "v0.1.0", notify: true } } });
});

test("the viewer reconnects and resubscribes from the last seq it has", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat(S_LONG));
  await expect(page.getByText("Step 450 of the long refactor.")).toBeVisible();
  await mock.closeViewers(1001);
  await expect
    .poll(async () => (await mock.frames()).filter((f) => f.type === "session.subscribe" && f.sessionId === S_LONG).map((f) => f.sinceSeq), { timeout: 10_000 })
    .toEqual([450, 450]);
  await mock.emit(S_LONG, "acp.update", "msg:msg_after:0", {
    update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text: "Back after the reconnect." }, messageId: "msg_after" },
    source: "transcript",
    promptId: null,
    recordUuid: null,
    truncated: null,
  });
  await expect(page.getByText("Back after the reconnect.")).toBeVisible();
});

test("earlier pages load on demand; purged history says so", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat(S_LONG));
  await expect(page.getByText("Step 251 of the long refactor.")).toBeVisible();
  await expect(page.getByText("Step 250 of the long refactor.")).toHaveCount(0);
  await page.getByRole("button", { name: "Load earlier messages" }).click();
  await expect(page.getByText("Step 51 of the long refactor.")).toBeAttached();
  expect((await mock.log()).some((r) => r.path === `/v1/sessions/${S_LONG}/events` && r.query.includes("beforeSeq=251"))).toBe(true);

  await page.goto(chat(S_MAIN));
  await expect(permission(page)).toBeVisible();
  await page.getByRole("button", { name: "Load earlier messages" }).click();
  await expect(page.getByText("Older messages were removed after the retention period.")).toBeVisible();
});

// Where a session runs is the machine in its bar (modes.md §4.1, D-129): the list of machines, one tap, no question.

const moves = async (mock: MockClient) => (await requests(mock, "POST", `/v1/sessions/${S_MAIN}/run-on`)).map((r) => r.body);
async function moveTo(page: Page, name: string): Promise<void> {
  await bar(page).getByRole("button", { name: /^Machine/ }).click();
  await page.locator('[data-slot="machine-option"]', { hasText: name }).click();
}
const lineOf = (page: Page, text: string) => page.locator('[data-slot="chat"] [data-block]').filter({ hasText: text });

test("one tap on the computer in the bar moves a session of the server there", async ({ page, mock }) => {
  await mock.patchDevice("laptop", { presence: "online" });
  await mock.patchSession(S_MAIN, { state: "idle", currentTurn: null, permissions: [], pendingInputs: 0, queue: [] });
  await openSignedIn(page, mock, chat(S_MAIN));
  // A session that is done says nothing over the box, on whatever machine it is.
  await expect(bar(page)).toContainText("cloud");
  await expect(banner(page)).toHaveCount(0);
  await moveTo(page, "Studio MacBook");
  // An idle session sends turn_end too, so a reply that started meanwhile is not cut (D-129).
  await expect(page.getByRole("alertdialog")).toHaveCount(0);
  await expect(bar(page)).toContainText("Studio MacBook");
  await expect(lineOf(page, "Now on Studio MacBook")).toHaveCount(1);
  await expect(banner(page)).toHaveCount(0);
  expect(await moves(mock)).toEqual([{ deviceId: await idOf(page, "Studio MacBook"), when: "turn_end" }]);
});

test("agent, model and machine stand whole in the bar, the longest names too, on the narrowest phone too", async ({ page, mock }) => {
  await namesStandWhole(page, mock, [320, 360, 390, 430]);
});

test("a busy session moves when its reply ends: the reply finishes on the server, then the session moves", async ({ page, mock }) => {
  await movesWithOneTap(page, mock);
  // The reply goes on, and it can still be stopped and answered.
  await expect(page.getByRole("button", { name: "Stop the reply" })).toBeVisible();
  await permission(page).getByRole("button", { name: "Allow", exact: true }).click();
  await expect(lineOf(page, "Now on Studio MacBook")).toHaveCount(1, { timeout: 10_000 });
  await expect(bar(page)).toContainText("Studio MacBook");
  await expect(banner(page)).toHaveCount(0);
  // Nothing was cut, so nothing is continued.
  await expect(lineOf(page, "Stopped")).toHaveCount(0);
  await expect(page.locator('details[data-slot="sys-note"]')).toHaveCount(0);
});

test("Move now cuts the reply, with no question, and the move reads as one (handoff.md §2.1, §11)", async ({ page, mock }) => {
  await movesWithOneTap(page, mock);
  await banner(page).getByRole("button", { name: "Move now" }).click();
  await expect(page.getByRole("alertdialog")).toHaveCount(0);
  await expect(page.getByText("Picked up where I left off: the files are as I left them.")).toBeVisible();
  await expect(bar(page)).toContainText("Studio MacBook");
  const deviceId = await idOf(page, "Studio MacBook");
  expect(await moves(mock)).toEqual([{ deviceId, when: "turn_end" }, { deviceId, when: "now" }]);
  // The cut turn ends once, after its records, then the one marker, then the note; the agent's interrupt marker of
  // the cut is not shown as the owner's interrupt.
  const texts = (await page.locator('[data-slot="chat"] [data-block]').allTextContents()).map((t) => t.replace(/\s+/g, " ").trim());
  const at = (s: string) => texts.findIndex((t) => t === s);
  expect(texts.filter((t) => t === "Stopped")).toHaveLength(1);
  expect(texts.filter((t) => t === "Now on Studio MacBook")).toHaveLength(1);
  expect(at("Stopped")).toBeGreaterThan(texts.findIndex((t) => t.includes("Answer:")));
  expect(at("Now on Studio MacBook")).toBe(at("Stopped") + 1);
  expect(texts[at("Now on Studio MacBook") + 1]).toMatch(/^Lunafold asked the agent to continue/);
  await expect(page.getByText("Request interrupted by user")).toHaveCount(0);
  // Lunafold's prompt is no message of the owner's: a closed note that opens to the full text, shown once.
  await expect(page.locator('[data-slot="msg-user"]', { hasText: "Lunafold stopped your last turn" })).toHaveCount(0);
  const note = page.locator('details[data-slot="sys-note"]');
  await expect(note).toHaveCount(1);
  const full = note.getByText("Lunafold stopped your last turn before it ended, and now continues this session on your laptop. A permission request you made was cancelled;", { exact: false });
  await expect(full).toBeHidden();
  await note.getByText("Lunafold asked the agent to continue").click();
  await expect(full).toBeVisible();
});

test("retry clears an error", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat(S_ERROR));
  await expect(banner(page)).toHaveAttribute("role", "alert");
  await expect(banner(page)).toContainText("Claude could not resume the session on cloud.");
  // It is said once: the conversation has it after that, as something that happened.
  const line = page.locator('[data-slot="chat-alert"]');
  await expect(line).toHaveCount(0);
  await banner(page).getByRole("button", { name: "Retry" }).click();
  await expect(banner(page)).toHaveCount(0);
  await expect(line).toHaveText("claude could not resume the session after 3 attempts");
  expect(await requests(mock, "POST", `/v1/sessions/${S_ERROR}/retry`)).toHaveLength(1);
});

test("paused and error reasons are explained", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat(S_PAUSED));
  await expect(banner(page)).toContainText("The newest part of this session is still on Studio MacBook. Retry once it is online.");
  await expect(banner(page).getByRole("button", { name: "Retry" })).toBeVisible();
  await page.goto(chat(S_ERROR));
  await expect(banner(page)).toContainText("claude could not resume the session after 3 attempts");
  // A paused reason the page does not know yet still shows, as text.
  await mock.patchSession(S_PAUSED, { pausedReason: "some_new_reason" });
  await page.goto(chat(S_PAUSED));
  await expect(banner(page)).toContainText("This session waits.");
});

test("Retry is offered only for the paused reasons a retry clears (modes.md §3.3)", async ({ page, mock }) => {
  await mock.patchSession(S_PAUSED, { pausedReason: "open_in_stale_terminal" });
  await openSignedIn(page, mock, chat(S_PAUSED));
  await expect(banner(page)).toContainText("Open in a terminal on Studio MacBook. Close that terminal to go on here.");
  await expect(banner(page).getByRole("button")).toHaveCount(0);
  await mock.patchSession(S_PAUSED, { pausedReason: "laptop_away" });
  await expect(banner(page)).toContainText("Studio MacBook is asleep. This session waits.");
  await expect(banner(page).getByRole("button")).toHaveCount(0);
  await mock.patchSession(S_PAUSED, { pausedReason: "space_too_large" });
  await expect(banner(page)).toContainText("The folder is too big for cloud's disk. Make room there, then retry.");
  await banner(page).getByRole("button", { name: "Retry" }).click();
  await expect(banner(page)).toHaveCount(0);
  expect(await requests(mock, "POST", `/v1/sessions/${S_PAUSED}/retry`)).toHaveLength(1);
});

test("a session that does not exist says so, and has the way to Home", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat("00000000-0000-4000-8000-000000000000"));
  const line = page.getByText("This session is gone.");
  await expect(line).toBeVisible();
  // Its words end before the moon that stands beside them.
  const words = await line.evaluate((el) => {
    const range = document.createRange();
    range.selectNodeContents(el);
    return Math.max(...[...range.getClientRects()].map((r) => r.right));
  });
  expect(words).toBeLessThan((await page.locator('[data-slot="moon"]').boundingBox())!.x);
  await page.getByRole("main").getByRole("link", { name: "My workspace" }).click();
  await expect(page).toHaveURL(/#\/$/);
});

test("a session whose messages do not come says so, and one tap asks for them again", async ({ page, mock }) => {
  await mock.home("busy");
  // Neither over HTTP nor over the socket.
  await page.routeWebSocket(/\/v1\/ws\/view$/, (ws) => void ws.close());
  const broken = new RegExp(`/v1/sessions/${SCENE.checkout}(/events.*)?$`);
  await page.route(broken, (route) => route.fulfill({ status: 500, contentType: "application/json", body: JSON.stringify({ error: { code: "internal", message: "internal", retryable: false } }) }));
  await openSignedIn(page, mock, chat(SCENE.checkout));
  const failed = page.locator('[data-slot="not-loaded"]');
  await expect(failed).toContainText("This session could not be loaded.", { timeout: 20_000 });
  await expect(page.getByText("No messages yet")).toHaveCount(0);
  await page.unroute(broken);
  await failed.getByRole("button", { name: "Try again" }).click();
  await expect(page.getByText("The checkout has three steps")).toBeVisible();
  await expect(failed).toHaveCount(0);
});

test("a prompt that waits for its folder's trust asks in the chat, and runs after the tap (D-348)", async ({ page, mock }) => {
  const queue = [{ promptId: "prm_01m9zm4d4rancj3y4msgagehn7", content: [{ type: "text", text: "Run the checks" }], from: { kind: "web_session", id: "w" }, queuedAt: 1, state: "queued" }];
  const trust = { spaceId: NS, cwd: "docs", listedAt: 7, groups: [{ group: "hooks", count: 1, names: ["Stop"] }], changes: [{ group: "hooks", name: "Stop", change: "added" }] };
  await mock.patchSession(S_LONG, { state: "paused", pausedReason: "trust_needed", queue, trust });
  // It waits on the page of all that needs the owner, too, by the same words.
  await openSignedIn(page, mock, "/#/needs");
  await expect(page.locator('[data-slot="need-card"], [data-slot="need-line"], [data-slot="need-open"]', { hasText: "Long refactor" }).first()).toBeVisible();
  await page.goto(chat(S_LONG));
  const asks = page.locator('[data-slot="chat-scroll"] [data-slot="session-banner"]');
  await expect(asks.getByRole("heading")).toHaveText("Trust what is new in docs?");
  await expect(asks).toContainText("New: 1 hook (Stop).");
  await asks.getByRole("button", { name: `Trust with ${await unlockOf(page)}` }).click();
  await expect(page.locator('[data-slot="chat"]')).toContainText("Done: Run the checks.");
  const trusts = (await mock.log()).filter((r) => r.method === "POST" && r.path.endsWith("/trust"));
  expect(trusts.map((r) => [r.path, r.body])).toEqual([[`/v1/sessions/${S_LONG}/trust`, { listedAt: 7 }]]);
});

test("a session you come back to is there at once, as you left it, and is not loaded again", async ({ page, mock }) => {
  await mock.home("busy");
  await openSignedIn(page, mock, chat(SCENE.checkout));
  await expect(page.getByText("The checkout has three steps")).toBeVisible();
  await page.goto(chat(SCENE.readme));
  await expect(page.getByText("The README is written")).toBeVisible();
  await mock.delay(4000);
  await page.goBack();
  // Long before the hub answers.
  await expect(page.getByText("The checkout has three steps")).toBeVisible({ timeout: 2000 });
  await mock.delay(0);
  // What came meanwhile comes over the socket, from where the page was.
  await expect.poll(async () => (await mock.frames()).filter((f) => f.type === "session.subscribe" && f.sessionId === SCENE.checkout).length).toBe(2);
  expect(await requests(mock, "GET", `/v1/sessions/${SCENE.checkout}/events`)).toHaveLength(1);
});

// The parts of a session at one phone size, 390x844.
test.describe(() => {
  test.use({ viewport: PHONE });

  test("phone: the chat shows Markdown messages, steps, the permission card and the working line", async ({ page, mock }) => {
    await chatContent(page, mock);
    // Nothing is wider than the phone: a table or a code block scrolls inside its own box, not the chat.
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
    expect(await page.locator('[data-slot="chat-scroll"]').evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0);
    const edges = await page.locator('[data-slot="chat"] [data-block] > *, [data-slot="chat"] pre, [data-slot="chat"] .table-wrap').evaluateAll((els) => els.map((el) => el.getBoundingClientRect().right));
    expect(edges.length).toBeGreaterThan(10);
    for (const right of edges) expect(right).toBeLessThanOrEqual(390 - 20 + 1);
  });

  test("phone: a wide table scrolls in its own frame, and no word of it is cut", async ({ page, mock }) => {
    const table = "| File | Function | What it does | Lines |\n|---|---|---|---|\n| `src/receipt.ts` | `sumOf` | Takes the discount off once more | 64 |";
    await mock.home("busy");
    await mock.emit(SCENE.checkout, "acp.update", "msg:wide:0", { update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text: `${table}\n\n- [x] Read it\n- [ ] Fix it` }, messageId: "wide" }, source: "transcript", promptId: null, recordUuid: null, truncated: null });
    await openSignedIn(page, mock, chat(SCENE.checkout));
    const frame = page.locator(".table-wrap");
    await expect(frame).toBeVisible();
    expect(await frame.evaluate((el) => el.scrollWidth > el.clientWidth + 40)).toBe(true);
    // A short value stands on one line; its row is as high as the words of the long one need.
    const lines = (cell: string) => frame.locator(cell).evaluate((el) => Math.round((el.getBoundingClientRect().height - 18) / parseFloat(getComputedStyle(el).lineHeight)));
    expect(await lines("th:nth-child(2)")).toBe(1);
    expect(await frame.locator("td code").first().evaluate((el) => el.getClientRects().length)).toBe(1);
    expect(await lines("td:nth-child(3)")).toBeLessThanOrEqual(3);
    // A task has its box beside its words, on one line.
    const task = page.locator("li[data-task]").first();
    await expect(task.getByRole("img", { name: "Done:" })).toBeVisible();
    expect((await task.boundingBox())!.height).toBeLessThan(40);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
  });

  test("phone: while the keyboard is up the bar gives its room to the words", async ({ page, mock }) => {
    await page.addInitScript(() => {
      const view = Object.assign(new EventTarget(), { width: 390, height: 844, offsetTop: 0, offsetLeft: 0, pageTop: 0, pageLeft: 0, scale: 1 });
      Object.defineProperty(window, "visualViewport", { value: view, configurable: true });
      Object.defineProperty(window, "__keyboard", { value: (px: number) => (Object.assign(view, { height: 844 - px }), view.dispatchEvent(new Event("resize"))) });
    });
    const keyboard = (px: number) => page.evaluate((h) => (window as unknown as { __keyboard: (px: number) => void }).__keyboard(h), px);
    await mock.home("busy");
    await openSignedIn(page, mock, chat(SCENE.checkout));
    const newest = page.getByText("a slow mail server never holds up a customer", { exact: false });
    await expect(newest).toBeVisible();
    await box(page).click();
    await keyboard(336);
    await expect(bar(page)).toBeHidden();
    await expect(page.locator(".session-name h1")).toBeVisible();
    // The title and the box leave most of what is in sight to the conversation, at its end.
    expect((await page.locator('[data-slot="chat-scroll"]').boundingBox())!.height).toBeGreaterThan((844 - 336) * 0.55);
    await expect(newest).toBeInViewport({ ratio: 1 });
    await box(page).blur();
    await keyboard(0);
    await expect(bar(page)).toBeVisible();
    await expect(newest).toBeInViewport({ ratio: 1 });
  });

  test("phone: what a real agent did reads as steps: a change, what it read, a command and its plan", async ({ page, mock }) => {
    await whatARealAgentDid(page, mock);
  });

  test("phone: a question of Claude's has its choices with what they mean, and a field for one's own words", async ({ page, mock, browserName }) => {
    await claudeAsksOnce(page, mock, browserName);
  });

  test("phone: several questions open at the first one and are answered together", async ({ page, mock }) => {
    await claudeAsksSeveral(page, mock);
  });

  test("phone: the end of Plan mode shows the plan, and keeps it", async ({ page, mock }) => {
    await claudeShowsItsPlan(page, mock);
  });

  test("phone: a session opens at the beginning of a question that is taller than the room, however late it comes", async ({ page, mock }) => {
    await aTallQuestionOpensAtItsBeginning(page, mock);
  });

  test("phone: what comes out of an opened line comes into sight", async ({ page, mock }) => {
    await whatOpensIsSeen(page, mock);
  });

  test("phone: an opened line stays under the finger while its content and a reply are on their way", async ({ page, mock }) => {
    await theTappedLineStays(page, mock);
  });

  test("phone: the rest of a long answer opens in place", async ({ page, mock }) => {
    await theRestOpensInPlace(page, mock);
  });

  test("phone: a reply shows while it is written", async ({ page, mock }) => {
    await streamedReply(page, mock);
  });

  test("phone: a reply never jumps, from its first piece to the end of its turn", async ({ page, mock }) => {
    await theReplyNeverJumps(page, mock);
  });

  test("phone: the working line says what Claude is doing now", async ({ page, mock }) => {
    await workingStates(page, mock);
  });

  test("phone: a prompt is a message at once, and the same one when its record comes", async ({ page, mock }) => {
    await aPromptShowsAtOnce(page, mock);
  });

  test("phone: a prompt after a pause stays where it was sent while its machine starts the agent, and nothing is said to move", async ({ page, mock }) => {
    await aPromptAfterAPause(page, mock);
  });

  test("phone: a prompt that did not leave says why; Edit takes it back, Try again sends the same one", async ({ page, mock }) => {
    await aPromptThatDidNotLeave(page, mock);
  });

  test("phone: queued prompts go now, come back into the box, or go away", async ({ page, mock }) => {
    await queuedPrompts(page, mock);
  });

  test("phone: two quick taps on Send are one prompt, and do not stop the reply", async ({ page, mock }) => {
    await twoTapsOnSend(page, mock);
  });

  test("phone: photos and files go with a prompt, and the message shows them", async ({ page, mock }) => {
    test.slow(); // the page makes a large photo smaller: seconds of work for a busy processor
    await photosAndFiles(page, mock);
  });

  test("phone: + asks for the camera, photos or files where the system does not ask itself", async ({ page, mock, browserName }) => {
    await mock.home("busy");
    await openSignedIn(page, mock, chat(SCENE.checkout));
    const plus = page.getByRole("button", { name: "Add a photo or a file" });
    await expect(plus).toBeVisible();
    if (browserName === "webkit") {
      // An iPhone has its own menu for a file field: photo library, camera, files.
      const chooser = page.waitForEvent("filechooser");
      await plus.click();
      expect((await chooser).isMultiple()).toBe(true);
      return;
    }
    await plus.click();
    const sheet = page.getByRole("dialog", { name: "Add to your message" });
    await expect(sheet.getByRole("button", { name: /Camera|Photos|Files/ })).toHaveText(["Camera", "Photos", "Files"]);
    const input = page.locator('[data-slot="attach-input"]');
    const chooser = page.waitForEvent("filechooser");
    await sheet.getByRole("button", { name: "Photos" }).click();
    await (await chooser).setFiles([]);
    expect([await input.getAttribute("accept"), await input.getAttribute("capture")]).toEqual(["image/*", null]);
    await expect(sheet).toHaveCount(0);
  });

  test("phone: a pasted picture goes along, pasted words stay words", async ({ page, mock }) => {
    await pastedPicture(page, mock);
  });

  test("phone: / lists the agent's commands and @ the session's files", async ({ page, mock }) => {
    await commandsAndFiles(page, mock);
  });

  test("phone: Enter is a new line, and Send sends", async ({ page, mock }) => {
    await openSignedIn(page, mock, chat(S_LONG));
    await box(page).click();
    await page.keyboard.type("one");
    await page.keyboard.press("Enter");
    await page.keyboard.type("two");
    await expect(box(page)).toHaveValue("one\ntwo");
    // The keyboard stays: the text keeps the focus when Send is tapped.
    await send(page).click();
    await expect(box(page)).toBeFocused();
    await expect(box(page)).toHaveValue("");
  });

  test("phone: code is copied as it is", async ({ page, mock }) => {
    await copiesCode(page, mock);
  });

  test("phone: the mode picker changes the mode of an open session, only where the router offers it", async ({ page, mock }) => {
    await modePicker(page, mock);
  });

  test("phone: the question card is the permission card's sibling, with the app's fields and its answers in a row", async ({ page, mock, browserName }) => {
    await questionCard(page, mock, "phone", browserName);
  });

  test("phone: a question that a few buttons answer whole has them as buttons", async ({ page, mock }) => {
    await quickQuestion(page, mock);
  });

  test("phone: the session menu says what each action does; Rename opens in its place", async ({ page, mock, browserName }) => {
    await sessionMenu(page, mock, "phone", browserName);
  });

  test("a chat opened in the middle of a reply shows what was written so far, also after the socket came back", async ({ page, mock }) => {
    await openedInTheMiddleOfAReply(page, mock);
  });

  test("a subscribe sent in the middle of a reply keeps the live text in order", async ({ page, mock }) => {
    await liveTextOverASubscribe(page, mock);
  });

  test("phone: the mode picker changes the mode on the session's machine; a refusal keeps the mode and says why", async ({ page, mock, browserName }) => {
    await modeOnItsMachine(page, mock, browserName);
  });

  test("the mode picker asks for the passkey first where a mode approves by itself on the laptop, and says what the router refused", async ({ page, mock }) => {
    await modeAsksFirst(page, mock);
  });

  test("a mode picked while no device holds the session shows as chosen and applies with the next message", async ({ page, mock }) => {
    await modeWithTheNextMessage(page, mock);
  });

  test("the passkey is asked by the device that would run the session: one that never ran, which runs next on its laptop", async ({ page, mock }) => {
    await modeAsksByTheRunner(page, mock);
  });

  test("phone: the list of the modes marks the chosen one with the gold disc, in both themes", async ({ page, mock }) => {
    await modeListMarksTheChoice(page, mock);
  });

  test("phone: one panel asks in the chat, the command on it is a box of its own, and everything reads in both themes", async ({ page, mock }) => {
    await onePanelAsks(page, mock);
  });

  test("phone: a session comes in without a jump, whatever is slow", async ({ page, mock, browserName }) => {
    test.skip(browserName === "webkit", "Safari does not measure layout shifts");
    await mock.home("busy");
    await openSignedIn(page, mock, "/#/");
    await expect(page.locator('[data-slot="screen-header"]').first()).toBeVisible();
    await mock.delay(500, { path: `/v1/sessions/${SCENE.checkout}` });
    await mock.delay(900, { path: `/v1/sessions/${SCENE.checkout}/events` });
    const shift = await shiftOf(page, async () => {
      await page.goto("/__mock/blank");
      await page.goto(chat(SCENE.checkout));
      await expect(page.getByText("The checkout has three steps")).toBeVisible();
      await page.waitForTimeout(500);
    });
    expect(shift!.sum, shift!.what.join("\n")).toBeLessThan(0.02);
  });

  // `LF_SHOTS_DIR=<dir> npx playwright test e2e/session.spec.ts -g pictures` writes them, next to the ones of
  // session.laptop.spec.ts and new-session.spec.ts.
  test("pictures in Safari's engine: the question card and the session menu", async ({ page, mock, browserName }) => {
    test.skip(SHOTS_DIR === "" || browserName !== "webkit", "LF_SHOTS_DIR=<dir> writes them, in the iPhone (WebKit) project");
    test.setTimeout(120_000);
    for (const scheme of ["dark", "light"] as const) {
      const name = (scene: string) => `webkit-${scene}-390-${scheme}`;
      await leaveApp(page);
      await mock.reset();
      await page.context().clearCookies();
      await page.evaluate(() => localStorage.clear());
      await page.emulateMedia({ colorScheme: scheme });
      await mock.demo();

      await openSignedIn(page, mock, chat(S_ELICIT));
      const question = page.getByRole("region", { name: "Question from the agent" });
      await question.getByLabel("Tag").fill("v");
      await question.getByRole("button", { name: "Submit" }).click();
      await expect(question.getByRole("alert").first()).toBeVisible();
      await shot(page, name("question-error"));

      await page.goto(chat(S_DEMO));
      await expect(permission(page)).toBeVisible();
      await page.getByRole("button", { name: "Session actions" }).click();
      await settled(page.getByRole("dialog", { name: "Session" }));
      await shot(page, name("menu"));
      await page.keyboard.press("Escape");
    }
  });
});
