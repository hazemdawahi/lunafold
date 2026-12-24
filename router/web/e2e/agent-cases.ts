import type { Locator, Page } from "@playwright/test";
import { expect, leaveApp, openSignedIn, type MockClient } from "./fixtures.ts";
import { keyboardReachesAll, noSidewaysScroll, readable } from "./look.ts";
import { SCENE } from "./mock/home.ts";
import { NS, S_ELICIT } from "./mock/ids.ts";
import { listensTo, replies, scroller, toBottom } from "./session-cases.ts";
import { chat, messages, permission } from "./shell-cases.ts";

// A session with what a real agent sends: its tool calls as the transcript has them (contracts/agents.md §3.3), its
// requests and its questions as its adapter sends them. session.spec.ts runs these on a phone in Chromium and WebKit,
// session.laptop.spec.ts at laptop size.

const ID = SCENE.checkout;
const file = (path: string) => `@@LF_SPACE:${NS}@@/shop/${path}`;
const rows = (page: Page) => messages(page).locator('[data-slot="tool-row"]');
const question = (page: Page) => page.getByRole("region", { name: "Question from the agent" });
const pause = (page: Page) => page.waitForTimeout(450); // a card that has just come takes no answer for a moment

let next = 0;
const update = (mock: MockClient, key: string, u: Record<string, unknown>) => mock.emit(ID, "acp.update", key, { update: u, source: "transcript", promptId: null, recordUuid: null, truncated: null });
const says = (mock: MockClient, text: string) => update(mock, `msg:said${++next}:0`, { sessionUpdate: "agent_message_chunk", content: { type: "text", text }, messageId: `said${next}` });

/** One call and its answer, each a record of its own: a change stands in the call, and the answer only confirms it. */
async function does(mock: MockClient, title: string, kind: string, rawInput: Record<string, unknown>, answer: string, { content = [], failed = false }: { content?: unknown[]; failed?: boolean } = {}): Promise<void> {
  const toolCallId = `toolu_real${++next}`;
  const locations = typeof rawInput.file_path === "string" ? [{ path: rawInput.file_path }] : [];
  await update(mock, `tool:${toolCallId}`, { sessionUpdate: "tool_call", toolCallId, title, kind, status: "in_progress", rawInput, locations, content });
  await update(mock, `tool:${toolCallId}:result`, { sessionUpdate: "tool_call_update", toolCallId, status: failed ? "failed" : "completed", content: [{ type: "content", content: { type: "text", text: answer } }] });
}

async function open(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, chat(ID));
  await expect(page.getByText("The checkout has three steps")).toBeVisible();
}

/** The agent waits for an answer: its request as the hub relays it, and as the session holds it. */
async function asks(mock: MockClient, what: { permission: Record<string, unknown> } | { question: Record<string, unknown> }): Promise<void> {
  const requestId = `req_real${++next}`;
  const [type, key, field, data] = "permission" in what ? (["permission.requested", "perm", "permissions", { ...what.permission, source: "acp" }] as const) : (["elicitation.requested", "elic", "elicitations", what.question] as const);
  await mock.emit(ID, type, `${key}:${requestId}`, { requestId, ...data });
  await mock.patchSession(ID, { state: "awaiting_permission", pendingInputs: 1, currentTurn: { turnId: "trn_real", startedAt: Date.now() - 60_000, promptId: null }, [field]: [{ requestId, requestedAt: Date.now(), seq: 1, ...data }] });
}

const OLD = "  return totalOf(cart) - cart.discount;";
const NEW = "  return totalOf(cart);";

/**
 * What the agent did, from its own records: a change stands open as a diff, what it read is code with its numbers, a
 * command has its answer and the number it ended with, and its list of tasks is the plan.
 */
export async function whatARealAgentDid(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await mock.emit(ID, "turn.started", "turn:real:start", { turnId: "real", promptId: "prm_real", source: "viewer", prompt: [{ type: "text", text: "The receipt has the wrong sum. Fix it." }] });
  await says(mock, "I'll look at how the sum is made.");
  await does(mock, "TaskCreate", "think", { subject: "Find where the sum is made", description: "x", activeForm: "Finding it" }, "Task #1 created successfully: Find where the sum is made");
  await does(mock, "TaskCreate", "think", { subject: "Fix the receipt", description: "x", activeForm: "Fixing the receipt" }, "Task #2 created successfully: Fix the receipt");
  await does(mock, `Read ${file("src/receipt.ts")}`, "read", { file_path: file("src/receipt.ts"), offset: 40 }, `40\texport function sumOf(cart: Cart): number {\n41\t${OLD}\n42\t}`);
  await does(mock, "discount", "search", { pattern: "discount" }, "Found 2 files\nsrc/cart.ts\nsrc/receipt.ts");
  await does(mock, `Edit ${file("src/receipt.ts")}`, "edit", { file_path: file("src/receipt.ts"), old_string: OLD, new_string: NEW, replace_all: false }, `The file ${file("src/receipt.ts")} has been updated successfully.`, { content: [{ type: "diff", path: file("src/receipt.ts"), oldText: OLD, newText: NEW }] });
  await does(mock, "npm test", "execute", { command: "npm test", description: "Run the tests of the shop" }, "Exit code 1\nexpected 90 to be 80", { failed: true });
  await does(mock, "TaskUpdate", "think", { taskId: "1", status: "completed" }, "Updated task #1 status");
  await does(mock, "TaskUpdate", "think", { taskId: "2", status: "in_progress" }, "Updated task #2 status");
  await says(mock, "One test expects the old sum.");
  await open(page, mock);
  await expect(replies(page).last()).toHaveText("One test expects the old sum.");
  // Its tasks are the plan, and have no rows of their own.
  const plan = messages(page).getByRole("region", { name: "Plan" });
  await expect(plan).toContainText("1 of 2");
  await expect(plan.getByRole("listitem")).toHaveText([/Find where the sum is made/, /Fixing the receipt/]);
  await expect(messages(page)).not.toContainText("TaskCreate");
  // The change stands open; the word that it was made does not.
  const change = rows(page).filter({ has: page.locator('[data-slot="diff"]') });
  await expect(change.locator(".diff-row")).toHaveText([/totalOf\(cart\) - cart\.discount/, /return totalOf\(cart\);/]);
  await expect(change.locator("mark")).toHaveText(" - cart.discount");
  await expect(messages(page)).not.toContainText("updated successfully");
  // What it read: the lines with their own numbers and colours, under the path from the session's folder on.
  const look = rows(page).filter({ hasText: "Read 1 file, searched once" });
  await look.locator("summary").first().click();
  await look.locator("summary", { hasText: "Read receipt.ts" }).click();
  const part = look.locator('[data-slot="file-part"]');
  await expect(part.getByRole("link", { name: "Open src/receipt.ts" })).toBeVisible();
  await expect(part.locator(".diff-row > i")).toHaveText(["40", "41", "42"]);
  await expect(part.locator(".hl-k").first()).toHaveText("export");
  // The command, its answer, and how it ended.
  const run = rows(page).filter({ hasText: "Ran npm test" });
  await expect(run.locator("summary")).toContainText("failed");
  await run.locator("summary").click();
  await expect(run.locator(".step-about")).toHaveText("Run the tests of the shop");
  await expect(run.locator(".command-output pre")).toHaveText("expected 90 to be 80");
  await expect(run.locator(".command-exit")).toHaveText("Exit code 1");
  await noSidewaysScroll(page);
  // What is out of sight takes a new theme's colours when it shows again: only this turn is looked at.
  for (const part of (await messages(page).locator('[data-slot="passage"]').all()).slice(2)) await readable(page, part, "what the agent did");
}

const choice = (label: string, description?: string) => ({ const: label, title: label, ...(description ? { description } : {}) });
const own = { type: "string", title: "Other", description: "Type your own answer, or add a note to the option you chose above (optional)." };
const form = (message: string, list: Array<Record<string, unknown>>) => ({ message, requestedSchema: { type: "object", properties: Object.fromEntries(list.flatMap((q, i) => [[`question_${i}`, q], [`question_${i}_custom`, own]])) }, toolCallId: "toolu_asked" });
const LIBRARY = { type: "string", title: "Library", oneOf: [choice("Recharts (Recommended)", "Made for React, and the dashboard uses it already"), choice("Chart.js", "Draws on a canvas"), choice("Plain SVG", "Nothing to install, more code to keep")] };
const answersOf = async (mock: MockClient) => (await mock.log()).filter((r) => r.method === "POST" && r.path.startsWith(`/v1/sessions/${ID}/elicitations/`)).map((r) => (r.body as { response: unknown }).response);

/** A question of Claude's: one tap on a choice that says what it means, or one's own words. */
export async function claudeAsksOnce(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await mock.home("busy");
  await asks(mock, { question: form("Which library should draw the chart?", [LIBRARY]) });
  await open(page, mock);
  const card = question(page);
  await expect(card.getByRole("heading")).toHaveText("Which library should draw the chart?");
  await expect(card.locator("select")).toHaveCount(0);
  const choices = card.locator('[data-slot="answers"] button');
  await expect(choices).toHaveText([/^Recharts.*uses it already$/, /^Chart\.js/, /^Plain SVG/]);
  for (const b of await choices.all()) expect((await b.boundingBox())!.height).toBeGreaterThanOrEqual(48);
  await noSidewaysScroll(page);
  await readable(page, card, "a question of Claude's");
  await keyboardReachesAll(page, card, browserName);
  await pause(page);
  await card.getByLabel("Your own words").fill("D3, if it stays small");
  await card.getByRole("button", { name: "Send your words" }).click();
  await expect(card).toContainText("Answered: D3, if it stays small");
  // Another one, with one tap.
  await asks(mock, { question: form("Which library should draw the map?", [LIBRARY]) });
  await pause(page);
  await card.last().getByRole("button", { name: /^Chart\.js/ }).click();
  await expect(card.last()).toContainText("Answered: Chart.js");
  expect(await answersOf(mock)).toEqual([
    { action: "accept", content: { question_0_custom: "D3, if it stays small" } },
    { action: "accept", content: { question_0: "Chart.js" } },
  ]);
}

/** A form with one choice in it, from any other tool: its choices are its buttons, and one tap answers it whole, as on Home. */
export async function quickQuestion(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  const names = ["Recharts", "Chart.js", "Plain SVG"];
  await asks(mock, { question: { message: "Which library should draw the chart?", requestedSchema: { type: "object", properties: { choice: { type: "string", title: "Library", enum: names, enumNames: names } }, required: ["choice"] }, toolCallId: null } });
  await open(page, mock);
  const card = question(page);
  await expect(card.getByRole("button")).toHaveText([...names, "Decline", "Cancel"]);
  await expect(card.locator("input, select")).toHaveCount(0);
  await pause(page);
  await card.getByRole("button", { name: "Chart.js" }).click();
  await expect(card).toContainText("Answered: Chart.js");
  expect(await answersOf(mock)).toEqual([{ action: "accept", content: { choice: "Chart.js" } }]);
}

/** Several questions are answered together. They open at the first one, however tall they are. */
export async function claudeAsksSeveral(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await asks(mock, {
    question: form("Please answer the following questions.", [
      { ...LIBRARY, description: "Which library should draw the chart?" },
      { type: "array", title: "Days", description: "Which days should it show?", items: { anyOf: [choice("Weekdays"), choice("Weekends"), choice("Holidays", "With their names")] } },
    ]),
  });
  await open(page, mock);
  const card = question(page);
  await opensAtItsBeginning(page, card);
  await readable(page, card, "several questions");
  const send = card.getByRole("button", { name: "Send the answers" });
  await expect(send).toBeDisabled();
  await card.getByRole("radio", { name: /^Recharts/ }).check();
  await card.getByRole("radio", { name: /^Plain SVG/ }).check();
  await expect(card.getByRole("radio", { name: /^Recharts/ })).not.toBeChecked();
  await card.getByRole("checkbox", { name: "Weekdays" }).check();
  await card.getByRole("checkbox", { name: /^Holidays/ }).check();
  await noSidewaysScroll(page);
  await pause(page);
  await send.click();
  await expect(card).toContainText("Claude asked 2 questions");
  await expect(card).toContainText("Library: Plain SVG");
  await expect(card).toContainText("Days: Weekdays, Holidays");
  expect(await answersOf(mock)).toEqual([{ action: "accept", content: { question_0: "Plain SVG", question_1: ["Weekdays", "Holidays"] } }]);
}

/** What asks and is taller than the room shows from its beginning, clear of the head; who scrolls on stays where he is. */
async function opensAtItsBeginning(page: Page, card: Locator): Promise<void> {
  const top = async () => Math.round((await card.locator("[data-asks]").boundingBox())!.y - (await scroller(page).boundingBox())!.y);
  const [asked, room] = [(await card.locator("[data-asks]").boundingBox())!.height, (await scroller(page).boundingBox())!.height];
  if (asked < room - 60) {
    await expect(card.locator("[data-asks]")).toBeInViewport({ ratio: 1 });
    return;
  }
  await expect.poll(top).toBe(24);
  await scroller(page).evaluate((el) => {
    el.dispatchEvent(new WheelEvent("wheel", { deltaY: 160, bubbles: true }));
    el.scrollTop += 160;
  });
  await page.waitForTimeout(400);
  expect(await top()).toBe(24 - 160);
}

/**
 * A session of a few words that waits with a question taller than the room: it opens at the beginning of the question,
 * whatever stood in its place before, and also when the question comes long after the words.
 */
export async function aTallQuestionOpensAtItsBeginning(page: Page, mock: MockClient): Promise<void> {
  await page.setViewportSize({ width: 390, height: 659 });
  const question = { method: "GET", path: `/v1/sessions/${S_ELICIT}` };
  for (const [late, what] of [[0], [0], [300], [1200, question]] as [number, typeof question?][]) {
    await leaveApp(page);
    await mock.reset();
    await mock.delay(late, what);
    await openSignedIn(page, mock, chat(S_ELICIT));
    const card = page.getByRole("region", { name: "Question from the agent" });
    await expect(card).toContainText("Which branch should I push to?");
    await opensAtItsBeginning(page, card);
  }
}

const PLAN =`# Make the product search fast

1. **Measure it.** Run the bench three times and write the numbers down.
2. **An index by word.** \`src/search.ts\` reads all products for each search. Build a map from word to products once.
3. **Keep it fresh.** Update the map when a product changes.
4. **Measure again.** The goal is under 20 ms.

I will not change the page itself. It follows [the guide](https://example.com/search).`;

/**
 * The end of Plan mode: the plan with its list and its strong words, its own answers, and the plan to read again
 * afterwards. Beside the answers no address in it is a link, and each is there to read.
 */
export async function claudeShowsItsPlan(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  const toolCall = { toolCallId: "toolu_plan", title: "Approve Plan", kind: "switch_mode", status: "pending", rawInput: { plan: PLAN }, content: [] };
  await update(mock, "tool:toolu_plan", { sessionUpdate: "tool_call", toolCallId: "toolu_plan", title: "ExitPlanMode", kind: "other", status: "in_progress", rawInput: { plan: PLAN }, locations: [], content: [] });
  await asks(mock, {
    permission: {
      toolCall,
      options: [
        { optionId: "edits", name: "Yes, auto-accept edits", kind: "allow_always" },
        { optionId: "default", name: "Yes, manually approve edits", kind: "allow_once" },
        { optionId: "reject", name: "No, keep planning", kind: "reject_once" },
      ],
    },
  });
  await open(page, mock);
  const card = permission(page);
  await expect(card.getByRole("heading").first()).toHaveText("May I start with this plan on build-box?");
  const plan = card.locator('[data-slot="request-plan"]');
  await expect(plan.locator("p > span:first-child")).toHaveText(["1.", "2.", "3.", "4."]);
  await expect(plan.locator("b").first()).toHaveText("Measure it.");
  await expect(plan).toContainText("[the guide](https://example.com/search)");
  await expect(card.getByRole("link")).toHaveCount(0);
  await opensAtItsBeginning(page, card);
  await readable(page, card, "a plan");
  await expect(card.getByRole("button")).toHaveText(["Yes, manually approve edits", "No, keep planning", "Yes, auto-accept edits"]);
  await pause(page);
  await card.getByRole("button", { name: "Yes, manually approve edits" }).click();
  await expect(card).toHaveText("Claude asks to start with its plan. Answer: Yes, manually approve edits");
  const row = rows(page).filter({ hasText: "The plan" });
  await row.locator("summary").click();
  await expect(row.locator("ol > li")).toHaveCount(4);
  await expect(row.locator("ol strong").first()).toHaveText("Measure it.");
}

/**
 * What comes out of a line that is opened near the end comes into sight, and its own line never leaves it. When it is
 * closed it goes back to where it was. Both are movements.
 */
export async function whatOpensIsSeen(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await says(mock, Array.from({ length: 24 }, (_, i) => `Note ${i + 1}: this part of the shop needs no change.`).join("\n\n"));
  await does(mock, `Read ${file("src/receipt.ts")}`, "read", { file_path: file("src/receipt.ts") }, Array.from({ length: 90 }, (_, i) => `${i + 1}\texport const line${i + 1} = ${i + 1};`).join("\n"));
  await does(mock, "npm test", "execute", { command: "npm test" }, Array.from({ length: 9 }, (_, i) => `ok ${i + 1}`).join("\n"));
  await open(page, mock);
  const place = async (part: Locator) => {
    const [b, room] = [(await part.boundingBox())!, (await scroller(page).boundingBox())!];
    return { top: Math.round(b.y - room.y), under: Math.round(b.y + b.height - (room.y + room.height)) };
  };
  // Short: all of it is seen, and nothing moves farther than that takes.
  const run = rows(page).filter({ hasText: "Ran npm test" });
  const line = run.locator("summary");
  expect((await place(line)).under, "the line is at the foot of the room").toBeGreaterThan(-60);
  const before = await place(line);
  await line.evaluate((el) => {
    const tops: number[] = [];
    const moves: string[] = [];
    Object.assign(window, { __tops: tops, __moves: moves });
    const animate = Element.prototype.animate;
    Element.prototype.animate = function (frames, options) {
      if (this.classList.contains("chat-inside")) moves.push(String((frames as Keyframe[])[0]!.transform));
      return animate.call(this, frames, options);
    };
    const look = () => {
      tops.push(el.getBoundingClientRect().top);
      requestAnimationFrame(look);
    };
    look();
  });
  await line.click();
  await expect(run.locator(".command-output pre")).toHaveText(/^ok 1\n[^]*ok 9$/);
  // The words fade out over the last 22 px: its frame ends over that.
  const frame = run.locator('[data-slot="command"]');
  await expect.poll(async () => (await place(frame)).under).toBeLessThanOrEqual(-22);
  await page.waitForTimeout(300);
  expect((await place(frame)).under).toBeGreaterThanOrEqual(-48);
  const seen = await place(run);
  expect(seen.top).toBeGreaterThanOrEqual(23);
  // One movement, and only upwards.
  const tops = await page.evaluate(() => (window as unknown as { __tops: number[] }).__tops);
  for (let i = 1; i < tops.length; i++) expect(tops[i]! - tops[i - 1]!, `frame ${i} of ${tops.length}`).toBeLessThanOrEqual(0.6);
  // Closed again it is back at its place, and it went there from where it was.
  await line.click();
  const moves = () => page.evaluate(() => (window as unknown as { __moves: string[] }).__moves);
  await expect.poll(async () => (await moves()).length).toBe(1);
  expect(Math.abs(parseFloat((await moves())[0]!.slice("translateY(".length)) - (seen.top - before.top))).toBeLessThanOrEqual(1);
  await expect.poll(async () => Math.abs((await place(line)).top - before.top)).toBeLessThanOrEqual(1);
  // Taller than the room: its line goes up to the edge, and no farther.
  const size = page.viewportSize()!;
  await page.setViewportSize({ width: size.width, height: 560 });
  await page.waitForTimeout(300);
  const read = rows(page).filter({ hasText: "Read receipt.ts" });
  expect((await place(read)).top).toBeGreaterThan(100);
  await read.locator("summary").click();
  await expect(read.locator(".diff-row").first()).toBeVisible();
  await expect.poll(async () => (await place(read)).top).toBe(24);
  // Who reads on from there is not taken back.
  await scroller(page).evaluate((el) => {
    el.dispatchEvent(new WheelEvent("wheel", { deltaY: 90, bubbles: true }));
    el.scrollTop += 90;
  });
  await page.waitForTimeout(400);
  expect((await place(read)).top).toBe(24 - 90);
  // The last line of the page is open and all of it is seen: he is at the end still, and the next words are followed.
  await page.setViewportSize(size);
  await page.waitForTimeout(300);
  await scroller(page).evaluate((el) => {
    el.dispatchEvent(new WheelEvent("wheel", { deltaY: 900, bubbles: true }));
    el.scrollTo(0, el.scrollHeight);
  });
  await line.click();
  await expect.poll(async () => (await place(frame)).under).toBeLessThanOrEqual(-22);
  await page.waitForTimeout(500);
  await listensTo(mock, ID);
  await mock.stream(ID, "The next words are followed.", 20);
  await expect(replies(page).last()).toHaveText("The next words are followed.");
  await expect(replies(page).last()).toBeInViewport({ ratio: 1 });
  await expect.poll(() => toBottom(page)).toBeLessThanOrEqual(1);
}

/** What comes out of a line is a download, and a reply may go on meanwhile: the line that was tapped stays under the finger. */
export async function theTappedLineStays(page: Page, mock: MockClient): Promise<void> {
  let come = (): void => undefined;
  const held = new Promise<void>((resolve) => (come = resolve));
  await page.route(/\/assets\/StepDetails-[^/]*\.js$/, async (route) => {
    await held;
    await route.continue();
  });
  await mock.home("busy");
  await says(mock, Array.from({ length: 24 }, (_, i) => `Note ${i + 1}: this part of the shop needs no change.`).join("\n\n"));
  await does(mock, "npm test", "execute", { command: "npm test" }, "ok 1\nok 2");
  await open(page, mock);
  await listensTo(mock, ID);
  const run = rows(page).filter({ hasText: "Ran npm test" });
  const line = run.locator("summary");
  await line.click();
  const before = (await line.boundingBox())!.y;
  await mock.stream(ID, "It passes.\n\nBoth tests are green.\n\nNothing else needs a change.", 20);
  await expect(replies(page).last()).toContainText("Nothing else needs a change.");
  await expect(run.locator(".command-output")).toHaveCount(0);
  expect(Math.abs((await line.boundingBox())!.y - before), "the line stays while a reply comes under it").toBeLessThanOrEqual(1);
  come();
  await expect(run.locator(".command-output pre")).toHaveText("ok 1\nok 2");
  await expect(line).toBeInViewport({ ratio: 1 });
}

/** A long answer at the end of the conversation: the rest of it opens in place, and the page does not run away. */
export async function theRestOpensInPlace(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await does(mock, "npm test", "execute", { command: "npm test" }, Array.from({ length: 60 }, (_, i) => `ok ${i + 1}`).join("\n"));
  await open(page, mock);
  const run = rows(page).filter({ hasText: "Ran npm test" });
  await run.locator("summary").click();
  const output = run.locator(".command-output pre");
  // Of a long answer the end shows: that is where a command says how it went.
  await expect(output).toHaveText(/^ok 49\n[^]*ok 60$/);
  const top = async () => Math.round((await run.locator('[data-slot="command"]').boundingBox())!.y);
  await run.getByRole("button", { name: "Show all 60 lines" }).scrollIntoViewIfNeeded();
  await page.waitForTimeout(300);
  const before = await top();
  await run.getByRole("button", { name: "Show all 60 lines" }).click();
  await expect(output).toHaveText(/^ok 1\n[^]*ok 60$/);
  await page.waitForTimeout(400);
  expect(Math.abs((await top()) - before)).toBeLessThanOrEqual(1);
}
