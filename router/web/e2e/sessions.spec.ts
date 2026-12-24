import { NS, S_ELICIT, S_ERROR, S_LAPTOP, S_LONG, S_MAIN, S_PAUSED } from "./mock/ids.ts";
import { confirmStepUp, expect, openSignedIn, test, UNLOCK, type MockClient } from "./fixtures.ts";
import type { Page } from "@playwright/test";
import projectsExample from "../../../contracts/examples/files-api/ProjectsResponse.json" with { type: "json" };
import type { Project, SessionSummary } from "../src/contract.ts";

// Sessions list and chat over the viewer WebSocket (stream.md §3–§4, §8–§10; files-api.md §10).

const chat = (id: string) => `/#/s/${id}`;
const permission = (page: Page) => page.getByRole("region", { name: "Permission request" });

// No screen shows projects yet: this keeps the mock's as the router's (files-api.md §6.1, stream.md §6).
test("the mock router has the projects of the contracts, ahead of the sessions and again when one changed", async ({ page, mock }) => {
  const frames: Array<{ type: string; spaceId?: string; projects?: Project[]; sessions?: SessionSummary[] }> = [];
  page.on("websocket", (ws) => ws.on("framereceived", (f) => void frames.push(JSON.parse(String(f.payload)))));
  await openSignedIn(page, mock);
  const { projects } = (await (await page.request.get("/v1/projects")).json()) as { projects: Project[] };
  expect(projects).toEqual(projectsExample.projects);
  const pushed = () => frames.filter((f) => f.type === "projects.changed" || f.type === "sessions.changed");
  await expect.poll(() => pushed().map((f) => f.type)).toEqual(["projects.changed", "projects.changed", "sessions.changed"]);
  expect(pushed().flatMap((f) => f.projects ?? [])).toEqual(projects);
  for (const s of pushed()[2]!.sessions!) expect(projects.find((p) => p.projectId === s.projectId)?.root).toBe("lunafold");

  const shop = projects.find((p) => p.root === "shop")!;
  const rename = (name: string | null) =>
    page.evaluate(async ([id, body]) => (await fetch(`/v1/projects/${id}`, { method: "PATCH", headers: { "Content-Type": "application/json", "Lunafold-Request": "1" }, body: body! })).json(), [shop.projectId, JSON.stringify({ name })]);
  expect(await rename("Store")).toEqual({ ...shop, name: "Store" });
  await expect.poll(() => pushed().at(-1)?.projects?.find((p) => p.root === "shop")?.name).toBe("Store");
  expect(await rename(null)).toEqual(shop);
  expect((await page.request.get(`/v1/projects?spaceId=${NS}`)).ok()).toBe(true);
});

async function requests(mock: MockClient, method: string, path: string) {
  return (await mock.log()).filter((r) => r.method === method && r.path === path);
}

test("the list shows sessions that need an answer first", async ({ page, mock }) => {
  await openSignedIn(page, mock);
  await expect(page.getByText("Needs your answer")).toBeVisible();
  const items = page.locator('[data-slot="session-row"]');
  await expect(items).toHaveCount(6);
  await expect(items.first()).toContainText("waiting");
  await expect(page.getByText("Recent")).toBeVisible();
  await expect(page.locator('[data-slot="session-row"]', { hasText: "Long refactor" })).toBeVisible();
});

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
  // The tool result arrives (folded in the tool card), the turn ends and the first queued prompt runs.
  await expect(page.getByText("all 42 tests passed")).toBeAttached();
  await expect(page.getByText("Done: Also update the sync tests.")).toBeVisible({ timeout: 10_000 });
});

test("allowing a laptop permission asks for the passkey first", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat(S_LAPTOP));
  await expect(permission(page)).toContainText(new RegExp(`Allowing runs it on your laptop and asks for ${UNLOCK.source}\\.`));
  await permission(page).getByRole("button", { name: "Allow", exact: true }).click();
  await confirmStepUp(page);
  await expect(permission(page)).toContainText("Answer: Allow");
  const paths = (await mock.log()).map((r) => r.path);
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
  await page.getByRole("button", { name: "Send" }).click();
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
  await page.getByRole("button", { name: "Send" }).click();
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

test("prompts queue while a turn waits; a queued prompt can be removed", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat(S_MAIN));
  const queue = page.getByLabel("Queued prompts");
  await expect(queue).toContainText("Also update the sync tests");
  await expect(queue).toContainText("sending…");
  await page.getByLabel("Message").fill("And bump the version");
  await page.getByRole("button", { name: "Send" }).click();
  await expect(queue).toContainText("And bump the version");
  await queue.locator('[data-slot="queue-item"]',{ hasText: "And bump the version" }).getByRole("button", { name: "Remove from queue" }).click();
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
  await page.getByRole("button", { name: "Load earlier messages" }).click();
  await expect(page.getByText("Older messages were removed after the retention period.")).toBeVisible();
});

const switchBodies = async (mock: MockClient) => (await requests(mock, "POST", `/v1/sessions/${S_MAIN}/bring-back`)).map((r) => r.body);

test("Switch to laptop moves a cloud session to the laptop", async ({ page, mock }) => {
  await mock.patchSession(S_MAIN, { state: "idle", currentTurn: null, permissions: [], queue: [] });
  await openSignedIn(page, mock, chat(S_MAIN));
  const banner = page.locator('[data-slot="session-banner"]',{ hasText: "On the cloud machine." });
  await expect(banner).toContainText("It stays there until you switch it to your laptop.");
  await expect(banner).not.toContainText("your next prompt starts it");
  await banner.getByRole("button", { name: "Switch to laptop" }).click();
  // An idle session asks once and sends turn_end, so a reply that started meanwhile is not cut (D-129).
  const dialog = page.getByRole("alertdialog", { name: "Switch to your laptop?" });
  await expect(dialog).toContainText("The session moves from the cloud machine to your laptop.");
  await dialog.getByRole("button", { name: "Switch", exact: true }).click();
  await expect(page.locator('[data-slot="screen-header"]')).toContainText("laptop");
  await expect(banner).toHaveCount(0);
  expect(await switchBodies(mock)).toEqual([{ when: "turn_end" }]);
  // The session menu offers the switch only while the session stays on the cloud machine.
  await page.getByRole("button", { name: "Session actions" }).click();
  await expect(page.getByRole("dialog", { name: "Session" }).getByRole("button", { name: "Rename" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Switch to laptop" })).toHaveCount(0);
});

test("a busy session offers to switch when the reply ends: the reply finishes on the cloud machine, then the session moves", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat(S_MAIN));
  await expect(permission(page)).toContainText("Run go test ./...");
  await page.locator('[data-slot="session-banner"]',{ hasText: "Working on the cloud machine." }).getByRole("button", { name: "Switch to laptop" }).click();
  const dialog = page.getByRole("alertdialog", { name: "Switch to your laptop?" });
  await expect(dialog).toContainText("the reply stops on the cloud machine now and continues on your laptop");
  await expect(dialog.getByRole("button", { name: "Switch when this reply ends" })).toHaveClass(/primary/);
  await expect(dialog.getByRole("button", { name: "Stop and switch now" })).toBeVisible();
  await dialog.getByRole("button", { name: "Switch when this reply ends" }).click();
  const waiting = page.locator('[data-slot="session-banner"]',{ hasText: "Moving to your laptop when this reply ends." });
  await expect(waiting.getByRole("button", { name: "Stop and switch now" })).toBeVisible();
  await expect(page.locator('[data-slot="screen-header"]')).toContainText("cloud");
  expect(await switchBodies(mock)).toEqual([{ when: "turn_end" }]);
  // The reply goes on: once it ends on the cloud machine, the session moves with no continuation.
  await permission(page).getByRole("button", { name: "Allow", exact: true }).click();
  await expect(page.getByText("all 42 tests passed")).toBeAttached();
  await expect(page.locator('[data-slot="screen-header"]')).toContainText("laptop", { timeout: 10_000 });
  await expect(waiting).toHaveCount(0);
  const texts = await page.locator('[data-slot="chat"] > *').allTextContents();
  expect(texts.filter((t) => t === "Stopped")).toHaveLength(0);
  expect(texts.filter((t) => t === "Moved to your laptop")).toHaveLength(1);
  await expect(page.locator('details[data-slot="sys-note"]')).toHaveCount(0);
});

test("Stop and switch now replaces a switch that waits for the reply, after a confirm", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat(S_MAIN));
  await page.locator('[data-slot="session-banner"]',{ hasText: "Working on the cloud machine." }).getByRole("button", { name: "Switch to laptop" }).click();
  await page.getByRole("alertdialog", { name: "Switch to your laptop?" }).getByRole("button", { name: "Switch when this reply ends" }).click();
  await page.locator('[data-slot="session-banner"]',{ hasText: "Moving to your laptop when this reply ends." }).getByRole("button", { name: "Stop and switch now" }).click();
  const dialog = page.getByRole("alertdialog", { name: "Stop and switch now?" });
  await expect(dialog).toContainText("The reply stops on the cloud machine and continues on your laptop.");
  await dialog.getByRole("button", { name: "Stop and switch now" }).click();
  await expect(page.getByText("Picked up where I left off: the files are as I left them.")).toBeVisible();
  await expect(page.locator('[data-slot="screen-header"]')).toContainText("laptop");
  expect(await switchBodies(mock)).toEqual([{ when: "turn_end" }, { when: "now" }]);
});

test("a move that cuts a turn reads as one move, and Lunafold's continuation prompt is a note (handoff.md §2.1, §11)", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat(S_MAIN));
  await expect(permission(page)).toContainText("Run go test ./...");
  await page.getByRole("button", { name: "Session actions" }).click();
  await page.getByRole("dialog", { name: "Session" }).getByRole("button", { name: "Switch to laptop" }).click();
  await page.getByRole("alertdialog", { name: "Switch to your laptop?" }).getByRole("button", { name: "Stop and switch now" }).click();
  await expect(page.getByText("Picked up where I left off: the files are as I left them.")).toBeVisible();
  expect(await switchBodies(mock)).toEqual([{ when: "now" }]);
  // The cut turn ends once, after its records, then the one marker, then the note; the agent's interrupt marker of
  // the cut is not shown as the owner's interrupt.
  const lines = page.locator('[data-slot="chat"] > *');
  const texts = await lines.allTextContents();
  const at = (s: string) => texts.findIndex((t) => t === s);
  expect(texts.filter((t) => t === "Stopped")).toHaveLength(1);
  expect(texts.filter((t) => t === "Moved to your laptop")).toHaveLength(1);
  expect(at("Stopped")).toBeGreaterThan(texts.findIndex((t) => t.includes("Run go test ./...")));
  expect(at("Moved to your laptop")).toBe(at("Stopped") + 1);
  expect(texts[at("Moved to your laptop") + 1]).toMatch(/^Lunafold asked the agent to continue/);
  await expect(page.getByText("Request interrupted by user")).toHaveCount(0);
  await expect(page.getByText("Moved to another runner")).toHaveCount(0);
  // Lunafold's prompt is no message of the owner's: a closed note that opens to the full text, shown once.
  await expect(page.locator('[data-slot="msg-user"]',{ hasText: "Lunafold stopped your last turn" })).toHaveCount(0);
  const note = page.locator('details[data-slot="sys-note"]');
  await expect(note).toHaveCount(1);
  const full = note.getByText("Lunafold stopped your last turn before it ended, and now continues this session on your laptop. A permission request you made was cancelled;", { exact: false });
  await expect(full).toBeHidden();
  await note.getByText("Lunafold asked the agent to continue").click();
  await expect(full).toBeVisible();
});

test("retry clears an error", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat(S_ERROR));
  await expect(page.getByText("Stopped by an error.")).toBeVisible();
  await page.getByRole("button", { name: "Retry" }).first().click();
  await expect(page.getByText("Stopped by an error.")).toBeHidden();
  expect(await requests(mock, "POST", `/v1/sessions/${S_ERROR}/retry`)).toHaveLength(1);
});

test("paused and error reasons are explained", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat(S_PAUSED));
  await expect(page.getByText("Paused.")).toBeVisible();
  await expect(page.getByText("This session's state is only on your laptop, which is offline or could not send it.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Retry" }).first()).toBeVisible();
  await page.goto(chat(S_ERROR));
  await expect(page.getByRole("alert").first()).toContainText("claude could not resume the session after 3 attempts");
  // A paused reason the page does not know yet still shows, as text.
  await mock.patchSession(S_PAUSED, { pausedReason: "some_new_reason" });
  await page.goto(chat(S_PAUSED));
  await expect(page.getByText("Paused.")).toBeVisible();
});

test("Retry is offered only for the paused reasons a retry clears (modes.md §3.3)", async ({ page, mock }) => {
  await mock.patchSession(S_PAUSED, { pausedReason: "open_in_stale_terminal" });
  await openSignedIn(page, mock, chat(S_PAUSED));
  await expect(page.getByText("Open in a terminal on your laptop that Lunafold cannot drive.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Retry" })).toHaveCount(0);
  await mock.patchSession(S_PAUSED, { pausedReason: "laptop_away" });
  await expect(page.getByText("Your laptop is asleep or offline. Open it, and this session goes on.")).toBeVisible();
  await expect(page.getByRole("button", { name: "Retry" })).toHaveCount(0);
  await mock.patchSession(S_PAUSED, { pausedReason: "space_too_large" });
  await expect(page.getByText("The folder is too large for the cloud machine's disk.")).toBeVisible();
  await page.getByRole("button", { name: "Retry" }).first().click();
  await expect(page.getByText("Paused.")).toBeHidden();
  expect(await requests(mock, "POST", `/v1/sessions/${S_PAUSED}/retry`)).toHaveLength(1);
});

test("after a reconnect, sessions the new snapshot does not list leave the list (stream.md §6)", async ({ page, mock }) => {
  await openSignedIn(page, mock);
  const long = page.locator('[data-slot="session-row"]', { hasText: "Long refactor" });
  await expect(long).toBeVisible();
  await expect(page.locator('[data-slot="session-row"]')).toHaveCount(6);
  await mock.forgetSession(S_LONG);
  await mock.closeViewers(1001);
  await expect(long).toHaveCount(0, { timeout: 10_000 });
  await expect(page.locator('[data-slot="session-row"]')).toHaveCount(5);
});

test("a session that does not exist says so", async ({ page, mock }) => {
  await openSignedIn(page, mock, chat("00000000-0000-4000-8000-000000000000"));
  await expect(page.getByText("This session does not exist anymore.")).toBeVisible();
});

test("starts a session and opens it once created; a failed poll does not end the wait (files-api.md §10.3)", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/sessions");
  await page.getByRole("button", { name: "New session" }).click();
  const sheet = page.getByRole("dialog", { name: "New session" });
  await sheet.getByPlaceholder("What should the agent do?").fill("Summarise the plan");
  // Three failures use up one poll and its two retries.
  await mock.fail({ method: "GET", path: "/v1/session-requests/*", status: 503, code: "unavailable", times: 3 });
  await sheet.getByRole("button", { name: "Start session" }).click();
  await expect(page.getByRole("dialog", { name: "Starting a session" })).toBeVisible();
  await expect(page).toHaveURL(/#\/s\/[0-9a-f-]{36}$/, { timeout: 15_000 });
  const log = await mock.log();
  const posts = log.filter((r) => r.method === "POST" && r.path === "/v1/sessions");
  expect(posts).toHaveLength(1);
  expect(posts[0]!.body).toMatchObject({ agent: "claude", cwd: "", prompt: [{ type: "text", text: "Summarise the plan" }], agentModeId: "default" });
  expect(log.filter((r) => r.method === "GET" && r.path.startsWith("/v1/session-requests/")).length).toBeGreaterThan(3);
});

const HOOKS = { group: "hooks", count: 2, names: ["PreToolUse", "PostToolUse"] };
const SERVERS = { group: "mcp", count: 3, names: ["github", "postgres", "sentry"] };

/** Fills the New session sheet for the folder `docs` and starts it. */
async function startInDocs(page: Page, prompt = "Tidy the notes"): Promise<void> {
  await page.getByRole("button", { name: "New session" }).click();
  const sheet = page.getByRole("dialog", { name: "New session" });
  await sheet.getByLabel("Folder").fill("docs");
  await sheet.getByLabel("First prompt").fill(prompt);
  await sheet.getByRole("button", { name: "Start session" }).click();
}

const question = (page: Page, name = "Trust docs for Claude?") => page.getByRole("dialog", { name });
const trusts = async (mock: MockClient) => (await mock.log()).filter((r) => r.method === "POST" && r.path.endsWith("/trust"));

test("a folder whose files run commands waits for one tap with the passkey, then the session opens (D-344)", async ({ page, mock, authenticator }) => {
  await mock.folderCommands("docs", { groups: [HOOKS, SERVERS], changes: [] });
  await openSignedIn(page, mock, "/#/sessions");
  await startInDocs(page);
  // The question is the dialog: its title, one line, and two buttons beside the X.
  const card = question(page);
  await expect(card.getByRole("status")).toHaveText("It can run commands: 2 hooks (PreToolUse, PostToolUse), 3 MCP servers (github, postgres, ...).");
  await expect(card.getByRole("button")).toHaveText(["Trust with passkey", "Not now", ""]);
  // Nothing starts while it waits.
  await page.waitForTimeout(1500);
  await expect(page).toHaveURL(/#\/sessions$/);
  // One tap: the button runs the passkey itself, with no sheet between, before the router hears it.
  const before = (await authenticator.calls()).get;
  await card.getByRole("button", { name: "Trust with passkey" }).click();
  await expect(page).toHaveURL(/#\/s\/[0-9a-f-]{36}$/, { timeout: 15_000 });
  await expect(page.getByRole("dialog", { name: "Confirm it is you" })).toHaveCount(0);
  expect((await authenticator.calls()).get).toBe(before + 1);
  const paths = (await mock.log()).map((r) => `${r.method} ${r.path}`);
  expect(paths.findIndex((p) => /^POST \/v1\/session-requests\/req_[^/]+\/trust$/.test(p))).toBeGreaterThan(paths.indexOf("POST /v1/auth/login/verify"));
  expect((await trusts(mock)).map((r) => r.body)).toEqual([{ listedAt: expect.any(Number) }]);
});

test("a folder trusted before asks only about what is new, and a tap that came late reads the list again", async ({ page, mock }) => {
  await mock.folderCommands("docs", { groups: [{ group: "hooks", count: 1, names: ["SessionStart"] }], changes: [{ group: "hooks", name: "SessionStart", change: "added" }] });
  await openSignedIn(page, mock, "/#/sessions", { stepUp: true });
  await startInDocs(page);
  const card = question(page, "Trust what is new in docs?");
  await expect(card.getByRole("status")).toHaveText("New: 1 hook (SessionStart).");
  await mock.fail({ method: "POST", path: "/v1/session-requests/*", status: 409, code: "invalid_state", details: { state: "pending" } });
  await card.getByRole("button", { name: "Trust with passkey" }).click();
  await expect.poll(async () => (await trusts(mock)).length).toBe(1);
  await expect(card).toBeVisible();
  await expect(card.getByRole("alert")).toHaveCount(0);
  await expect(page.locator('[data-slot="toast"]')).toHaveCount(0);
  await card.getByRole("button", { name: "Trust with passkey" }).click();
  await expect(page).toHaveURL(/#\/s\/[0-9a-f-]{36}$/, { timeout: 15_000 });
});

test("Not now gives the form back with its words, and starts nothing", async ({ page, mock }) => {
  await mock.folderCommands("docs", { groups: [{ group: "env", count: 1, names: ["ANTHROPIC_BASE_URL"] }], changes: [] });
  await openSignedIn(page, mock, "/#/sessions");
  await startInDocs(page, "Write the release notes");
  await expect(question(page)).toContainText("1 environment variable (ANTHROPIC_BASE_URL)");
  await question(page).getByRole("button", { name: "Not now" }).click();
  const sheet = page.getByRole("dialog", { name: "New session" });
  await expect(sheet.getByLabel("Folder")).toHaveValue("docs");
  await expect(sheet.getByLabel("First prompt")).toHaveValue("Write the release notes");
  expect(await trusts(mock)).toEqual([]);
  expect((await mock.log()).filter((r) => r.method === "DELETE").length).toBe(1);
  // Another start is another request, not the cancelled one again.
  await sheet.getByRole("button", { name: "Start session" }).click();
  await expect(question(page)).toBeVisible();
});

test("a sheet closed during the start comes back when the folder needs the owner, and the list keeps the question", async ({ page, mock }) => {
  await mock.folderCommands("docs", { groups: [HOOKS], changes: [] });
  await openSignedIn(page, mock, "/#/sessions");
  await startInDocs(page);
  await page.getByRole("dialog", { name: "Starting a session" }).getByRole("button", { name: "Close", exact: true }).first().click();
  await expect(question(page)).toBeVisible();
  // Closed again it waits in the list, also after a reload, until it is answered.
  await question(page).getByRole("button", { name: "Close" }).click();
  await expect(question(page)).toHaveCount(0);
  const row = page.locator('[data-slot="sessions-waiting"]').getByRole("button", { name: /^New session in docs/ });
  await expect(row).toContainText("Needs you");
  await page.reload();
  await row.click();
  await question(page).getByRole("button", { name: "Trust with passkey" }).click();
  await expect(page).toHaveURL(/#\/s\/[0-9a-f-]{36}$/, { timeout: 15_000 });
  await page.goto("/#/sessions");
  await expect(page.locator('[data-slot="request-row"]')).toHaveCount(0);
});

test("a prompt that waits for its folder's trust asks in the chat, and runs after the tap (D-348)", async ({ page, mock }) => {
  const queue = [{ promptId: "prm_01m9zm4d4rancj3y4msgagehn7", content: [{ type: "text", text: "Run the checks" }], from: { kind: "web_session", id: "w" }, queuedAt: 1, state: "queued" }];
  const trust = { spaceId: NS, cwd: "docs", listedAt: 7, groups: [{ group: "hooks", count: 1, names: ["Stop"] }], changes: [{ group: "hooks", name: "Stop", change: "added" }] };
  await mock.patchSession(S_LONG, { state: "paused", pausedReason: "trust_needed", queue, trust });
  await openSignedIn(page, mock, "/#/sessions");
  await expect(page.locator('[data-slot="sessions-waiting"] [data-slot="session-row"]', { hasText: "Long refactor" })).toContainText("Needs you");
  await page.goto(chat(S_LONG));
  const banner = page.locator('[data-slot="session-banner"]');
  await expect(banner).toContainText("Trust what is new in docs? New: 1 hook (Stop).");
  await banner.getByRole("button", { name: "Trust with passkey" }).click();
  await expect(page.locator('[data-slot="chat"]')).toContainText("Done: Run the checks.");
  expect((await trusts(mock)).map((r) => [r.path, r.body])).toEqual([[`/v1/sessions/${S_LONG}/trust`, { listedAt: 7 }]]);
});

test("a mode picked for one new session is not kept for the next one (D-377), and a plugin prompt asks for the passkey", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/sessions");
  await page.getByRole("button", { name: "New session" }).click();
  const sheet = page.getByRole("dialog", { name: "New session" });
  await expect(sheet.getByLabel("Permission mode")).toHaveValue("default");
  await sheet.getByLabel("Permission mode").selectOption("acceptEdits");
  await sheet.getByRole("button", { name: "Start session" }).click();
  // The session starts on the laptop, and this mode approves by itself there (D-378).
  await confirmStepUp(page);
  await expect(page).toHaveURL(/#\/s\/[0-9a-f-]{36}$/, { timeout: 15_000 });
  await mock.staleStepUp();
  await page.getByRole("textbox", { name: "Message", exact: true }).fill("/plugin install notes@market");
  await page.getByRole("button", { name: "Send" }).click();
  await confirmStepUp(page);
  await expect(page.locator('[data-slot="chat"]')).toContainText("/plugin install notes@market");
  await page.goto("/#/sessions");
  await page.getByRole("button", { name: "New session" }).click();
  await expect(sheet.getByLabel("Permission mode")).toHaveValue("default");
});
