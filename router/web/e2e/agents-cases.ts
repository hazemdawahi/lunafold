import type { Page } from "@playwright/test";
import { expect, idOf, leaveApp, openSignedIn, unlock, type MockClient } from "./fixtures.ts";
import { settled } from "./kit-cases.ts";
import { cutNames, keyboardReachesAll, noSidewaysScroll } from "./look.ts";
import { NS, S_LONG, S_MAIN } from "./mock/ids.ts";
import { choose, field, openRoom, room, SESSION, start, starts, words, workIn } from "./new-session-cases.ts";
import { box, replies, send } from "./session-cases.ts";
import { chat, messages } from "./shell-cases.ts";

// Any agent switched on (contracts/agents.md §3.12, handoff.md §13), in cases that hold at every size: the list and the
// page of one, its sign-in, a start with it, and another agent that goes on with an open conversation. agents.spec.ts
// runs them on both phones and once at laptop size in WebKit, agents.laptop.spec.ts on a laptop.

const LIST = "/#/settings/agents";
const slot = (page: Page, name: string) => page.locator(`[data-slot="${name}"]`);
const search = (page: Page) => page.getByRole("searchbox", { name: "Search agents" });
const row = (page: Page, name: string) => slot(page, "agent-row").filter({ hasText: new RegExp(`^${name}`) });
/** An agent's row on its page, for one machine. */
const at = (page: Page, machine: string) => slot(page, "agent-machine").filter({ hasText: machine });
const asked = async (mock: MockClient, path: RegExp) => (await mock.log()).filter((r) => r.method !== "GET" && path.test(r.path)).map((r) => [r.method, r.path, r.body]);

/** A hub that knows other agents, with a computer and a server that are on. */
async function hubWith(mock: MockClient, kinds: string[]): Promise<void> {
  for (const kind of ["laptop", "machine"]) await mock.patchDevice(kind, { presence: "online" });
  await mock.addedAgents(kinds);
}

/** What the bar of an open session says its agent is. */
const agentField = (page: Page) => slot(page, "session-bar").getByRole("button", { name: /^Agent/ });
const sheet = (page: Page, name: string) => page.getByRole("dialog", { name: `Go on with ${name}` });
const goesOnLine = (page: Page) => slot(page, "goes-on");
const banner = (page: Page) => slot(page, "agent-change");
/** The conversation of a session that has said nothing for a while, on the server. */
const openIdle = (page: Page, mock: MockClient) => openSignedIn(page, mock, chat(S_LONG));

/** Taps another agent in the bar of the open session: its question comes. On a phone the agents stand beside the models. */
async function askFor(page: Page, name: string): Promise<void> {
  await agentField(page).click();
  const list = slot(page, "pick-rows");
  await settled(list);
  await list.locator('[data-slot="agent-option"], [data-slot="model-option"]').filter({ hasText: name }).first().click();
  await settled(sheet(page, name));
}

/** Adds an agent, watches it being installed, signs in, and it turns to Ready by itself. */
export async function addsAndSignsIn(page: Page, mock: MockClient): Promise<void> {
  await hubWith(mock, []);
  await openSignedIn(page, mock, "/#/settings");
  await expect(slot(page, "agents")).toContainText("Claude");
  await page.getByRole("link", { name: "Your agents", exact: true }).click();
  await expect(slot(page, "your-agents").locator('[data-slot="agent-row"]')).toHaveCount(1);
  await search(page).fill("goose");
  await expect(slot(page, "agent-row")).toHaveCount(1);
  await row(page, "Goose").getByRole("link").click();

  const its = slot(page, "agent-page");
  await expect(its.getByRole("heading", { name: "Goose", exact: true })).toBeVisible();
  await expect(slot(page, "agent-works")).toHaveText("Works on Studio MacBook and cloud.");
  await noSidewaysScroll(page);
  await unlock(page, () => its.getByRole("button", { name: /^Add with / }).click());
  await expect(at(page, "Studio MacBook")).toContainText("Installing");
  await expect(at(page, "cloud")).toContainText("Installing");
  expect(await asked(mock, /^\/v1\/agents/)).toEqual([["POST", "/v1/agents", { kind: "goose" }]]);

  // Each machine says when it is through. On the computer one tap opens the maker's page there.
  await mock.agentOn("machine", "goose", { state: "ready" });
  await expect(at(page, "cloud")).toContainText("Ready");
  await mock.agentOn("laptop", "goose", { state: "sign_in" });
  const signIn = at(page, "Studio MacBook").locator('[data-slot="sign-in"]');
  await signIn.getByRole("button", { name: /^Sign in on Studio MacBook/ }).click();
  await expect(signIn).toContainText("Look at your Studio MacBook.");
  await signIn.getByRole("button", { name: "Cancel", exact: true }).click();
  await signIn.getByRole("button", { name: /^Sign in on Studio MacBook/ }).click();
  await expect(signIn).toContainText("Look at your Studio MacBook.");
  const path = `/v1/devices/${await idOf(page, "Studio MacBook")}/agents/goose/sign-in`;
  expect(await asked(mock, /sign-in/)).toEqual([["POST", path, { methodId: "browser" }], ["POST", `${path}/cancel`, {}], ["POST", path, { methodId: "browser" }]]);
  await mock.agentOn("laptop", "goose", { state: "ready", signingIn: null });
  await expect(at(page, "Studio MacBook")).toContainText("Ready");
  await expect(slot(page, "sign-in")).toHaveCount(0);

  // The list has it with the owner's own now.
  await page.goBack();
  await expect(slot(page, "your-agents").locator('[data-slot="agent-row"]').filter({ hasText: "Goose" })).toContainText("Ready");
}

/** The sign-in of a server opens on a computer, or is a line to type there. One that no computer can reach has a line for its console. Remove asks once. */
export async function signsInForAServer(page: Page, mock: MockClient): Promise<void> {
  await hubWith(mock, ["goose"]);
  await mock.agentOn("machine", "goose", { state: "sign_in" });
  await openSignedIn(page, mock, `${LIST}/goose`);
  const signIn = at(page, "cloud").locator('[data-slot="sign-in"]');
  await unlock(page, () => signIn.getByRole("button", { name: /^Sign in for cloud/ }).click());
  await expect(signIn).toContainText("Look at your Studio MacBook.");
  await signIn.getByRole("button", { name: "Cancel", exact: true }).click();
  // No window may open there, so the line that does the same stands under the button (D-982).
  await expect(signIn.getByRole("button", { name: /^Sign in for cloud/ })).toBeVisible();
  await expect(signIn.locator('[data-slot="copy-line"]')).toContainText("lunafold agent login goose --on user@server");
  await mock.patchDevice("machine", { addedVia: "line" });
  await expect(signIn.locator('[data-slot="copy-line"]')).toContainText("docker exec -it lunafold-machine lunafold agent login goose");
  await expect(signIn.getByRole("button", { name: /^Sign in for cloud/ })).toHaveCount(0);
  await noSidewaysScroll(page);
  await cutNames(page.locator("body"));
  await slot(page, "agent-page").getByRole("button", { name: "Remove", exact: true }).click();
  const question = page.getByRole("alertdialog", { name: "Remove Goose?" }).or(page.getByRole("dialog", { name: "Remove Goose?" }));
  await expect(question).toContainText("so does its sign-in or key");
  // The unlock of a moment ago counts for this one too.
  await question.getByRole("button", { name: /^Remove/ }).click();
  await expect(question).toHaveCount(0);
  await expect(slot(page, "agent-works")).toBeVisible();
  expect(await asked(mock, /^\/v1\/agents/)).toEqual([["DELETE", "/v1/agents/goose", null]]);
}

/** What a machine says when it goes wrong, one sentence each, and an add that the hub does not take. */
export async function saysWhatWentWrong(page: Page, mock: MockClient): Promise<void> {
  await hubWith(mock, ["goose"]);
  await mock.agentOn("laptop", "goose", { state: "failed", problem: "disk_full" });
  await openSignedIn(page, mock, LIST);
  await expect(row(page, "Goose")).toContainText("Ready on cloud. Did not start on Studio MacBook");
  await row(page, "Goose").getByRole("link").click();
  await expect(at(page, "Studio MacBook")).toContainText("The disk of Studio MacBook is full. Make room there, and it goes on.");
  await mock.agentOn("laptop", "goose", { state: "failed", problem: "node_missing" });
  await expect(at(page, "Studio MacBook")).toContainText("Goose needs a newer Node.js on Studio MacBook.");
  await unlock(page, () => at(page, "Studio MacBook").getByRole("button", { name: /^Try again/ }).click());
  await expect.poll(() => asked(mock, /^\/v1\/agents/)).toEqual([["POST", "/v1/agents", { kind: "goose" }]]);
  await mock.agentOn("laptop", "goose", { state: "sign_in", problem: "sign_in_failed" });
  await expect(at(page, "Studio MacBook").getByRole("alert")).toHaveText("The sign-in did not work. Try it again.");

  await mock.fail({ method: "POST", path: "/v1/agents", status: 413, code: "too_large", details: { limitName: "addedAgentsMax", limit: 10 } });
  await page.goto(`${LIST}/cline`);
  await slot(page, "agent-page").getByRole("button", { name: /^Add with / }).click();
  await expect(slot(page, "toast").filter({ hasText: "You have 10 agents. Remove one first." })).toBeVisible();
  await expect(slot(page, "agent-page").getByRole("button", { name: /^Add with / })).toBeVisible();
}

/** Forty agents and more, a search without a result, a long name, and one that tries to look like another. */
export async function aLongList(page: Page, mock: MockClient): Promise<void> {
  const long = "The helper that my whole family uses for every small thing at home and at work";
  await hubWith(mock, ["my-long", "my-fake", ...Array.from({ length: 14 }, (_, i) => `my-n${i}`)]);
  // Files of the owner's own, on one computer.
  await mock.agentOn("machine", "my-long", null);
  await mock.agentOn("machine", "my-fake", null);
  await mock.agentOn("laptop", "my-long", { name: long, state: "ready" });
  await mock.agentOn("laptop", "my-fake", { name: "\u200bCla\u200bude", state: "ready" });
  for (let i = 0; i < 14; i++) await mock.agentOn("laptop", `my-n${i}`, { name: `Helper ${i}`, state: "ready" });
  await openSignedIn(page, mock, LIST);
  await expect(row(page, "Helper 13")).toContainText("added by you");
  await expect.poll(() => slot(page, "agent-row").count()).toBeGreaterThanOrEqual(40);
  await noSidewaysScroll(page);
  await cutNames(page.locator("body"));
  // The real one, and the one of the owner's file, which says so in its name.
  await expect(slot(page, "agent-row").filter({ hasText: "Claude (added by you)" })).toHaveCount(1);
  for (const label of ["not tested", "experimental", "beta"]) await expect(slot(page, "agents-screen")).not.toContainText(label, { ignoreCase: true });

  await search(page).fill("no agent of this name");
  await expect(slot(page, "agent-row")).toHaveCount(0);
  await expect(slot(page, "agents-screen").getByRole("status").filter({ hasText: "No agent has these words." })).toBeVisible();
  await search(page).fill("family");
  await expect(slot(page, "agent-row")).toHaveCount(1);

  // Where a session starts, it has the same words.
  await page.goto("/#/");
  await openRoom(page);
  await field(page, "Agent").click();
  const list = slot(page, "pick-rows");
  await settled(list);
  await expect(list.locator('[data-slot="agent-option"]').filter({ hasText: "Claude (added by you)" })).toHaveCount(1);
  await noSidewaysScroll(page);
}

/** The keyboard reaches every row and the button of a page. */
export async function byKeyboard(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await hubWith(mock, ["goose"]);
  await openSignedIn(page, mock, `${LIST}/cline`);
  await expect(slot(page, "agent-works")).toBeVisible();
  await keyboardReachesAll(page, slot(page, "agent-page"), browserName);
}

/** A session starts with another agent, on the machine that was picked: no mode where it has none, and nothing else changed. */
export async function startsWithIt(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await hubWith(mock, ["goose", "cline"]);
  await mock.agentOn("machine", "cline", { state: "installing" });
  await openSignedIn(page, mock);
  await openRoom(page);
  await expect(field(page, "Permissions")).toHaveCount(1);
  const machine = await field(page, "Machine").getAttribute("aria-label");
  await field(page, "Agent").click();
  const list = slot(page, "pick-rows");
  await settled(list);
  await expect(list.locator('[data-slot="agent-option"]')).toHaveText([/^Claude/, /^ClineBeing installed on build-box$/, /^Goose$/]);
  await expect(list.getByRole("link", { name: "Add an agent" })).toHaveAttribute("href", "#/settings/agents");
  await list.locator('[data-slot="agent-option"]').filter({ hasText: "Goose" }).click();
  await expect(list).toHaveCount(0);
  await expect(field(page, "Agent")).toHaveAccessibleName("Agent: Goose");
  await expect(field(page, "Machine")).toHaveAttribute("aria-label", machine!);
  // It names no modes: there is nothing to choose.
  await expect(field(page, "Permissions")).toHaveCount(0);

  await words(page).fill("Tidy the notes");
  await start(page).click();
  await expect(page).toHaveURL(SESSION);
  const [asks] = await starts(mock);
  expect(asks).toMatchObject({ agent: "goose", prompt: [{ type: "text", text: "Tidy the notes" }] });
  expect(asks).not.toHaveProperty("agentModeId");
  await expect(replies(page).last()).toContainText("Done: Tidy the notes.");
}

/** From an agent's own page to a new session with it, on the one machine that has it ready. */
export async function startsFromItsPage(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await hubWith(mock, ["goose"]);
  await mock.agentOn("machine", "goose", { state: "sign_in" });
  await openSignedIn(page, mock, `${LIST}/goose`);
  await slot(page, "agent-page").getByRole("button", { name: "New session with Goose", exact: true }).click();
  await expect(field(page, "Agent")).toHaveAccessibleName("Agent: Goose");
  await expect(field(page, "Machine")).toHaveAccessibleName("Machine: Studio MacBook");
  await words(page).fill("Tidy the notes");
  await start(page).click();
  await expect(page).toHaveURL(SESSION);
  expect((await starts(mock))[0]).toMatchObject({ agent: "goose", deviceId: await idOf(page, "Studio MacBook") });
}

/** One that is not ready on the picked machine says so and where to go; picking a machine leaves the agent as it is. */
export async function notReadyThere(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await hubWith(mock, ["goose"]);
  await mock.agentOn("machine", "goose", { state: "sign_in" });
  await openSignedIn(page, mock);
  await openRoom(page);
  await choose(page, "Agent", "Goose");
  await expect(field(page, "Agent")).toHaveAccessibleName("Agent: Goose");
  // The machine used last cannot start it: nothing goes to another one by itself.
  await expect(field(page, "Machine")).toHaveAccessibleName("Machine: Pick one");
  await expect(room(page)).toContainText("Goose is not signed in on build-box.");
  await expect(room(page).getByRole("link", { name: "Sign in", exact: true })).toHaveAttribute("href", "#/settings/agents/goose");
  // Another machine, where it is ready.
  await choose(page, "Machine", "Studio MacBook");
  await expect(field(page, "Agent")).toHaveAccessibleName("Agent: Goose");
  await expect(room(page)).not.toContainText("is not signed in");
}

/** The question about a folder's own commands names the agent it is for: at a start, and before a change goes on. */
export async function trustNamesTheAgent(page: Page, mock: MockClient): Promise<void> {
  const groups = [{ group: "hooks", count: 1, names: ["PreToolUse"] }];
  await mock.home("busy");
  await hubWith(mock, ["goose"]);
  await mock.folderCommands("docs", { groups, changes: [] });
  await openSignedIn(page, mock);
  await openRoom(page);
  await workIn(page, "docs");
  await choose(page, "Agent", "Goose");
  await choose(page, "Machine", "Studio MacBook");
  await words(page).fill("Tidy the notes");
  await start(page).click();
  const question = room(page).getByRole("region", { name: "Trust docs for Goose?" });
  await expect(question).toBeVisible();
  await unlock(page, () => question.getByRole("button", { name: /^Trust with / }).click());
  await expect(page).toHaveURL(SESSION);

  await leaveApp(page);
  await mock.reset();
  await mock.signIn(page.context());
  await hubWith(mock, ["goose"]);
  const at = Date.now();
  await mock.patchSession(S_LONG, { state: "paused", pausedReason: "trust_needed", trust: { spaceId: NS, cwd: "docs", listedAt: at, groups, changes: [] }, agentChange: { agent: "goose", state: "waiting", at } });
  await page.goto(chat(S_LONG));
  await expect(page.getByRole("heading", { name: "Trust docs for Goose?", exact: true })).toBeVisible();
  await expect(banner(page)).toContainText("Goose goes on once you trust this folder.");
}

/** Another agent goes on with an open conversation, the page stays one, and the first agent comes back. */
export async function changesAndChangesBack(page: Page, mock: MockClient): Promise<void> {
  await hubWith(mock, ["goose"]);
  await openIdle(page, mock);
  await expect(messages(page)).toContainText("Step 450 of the long refactor.");
  // What is typed goes along.
  await box(page).fill("And now the docs");
  await askFor(page, "Goose");
  await expect(sheet(page, "Goose")).toContainText("It gets this conversation as text, and your files are the same.");
  await expect(slot(page, "goes-to")).toHaveText(/^The conversation goes to .+\.$/);
  await sheet(page, "Goose").getByRole("button", { name: "Go on", exact: true }).click();
  await expect(sheet(page, "Goose")).toHaveCount(0);
  await expect(goesOnLine(page)).toHaveText("Goose goes on from here.");
  await expect(page).not.toHaveURL(new RegExp(S_LONG));
  await expect(page).toHaveURL(SESSION);
  await expect(agentField(page)).toHaveAccessibleName(/^Agent: Goose|Goose/);
  // What was said is there without a scroll: the new part alone does not fill the page.
  await expect(messages(page)).toContainText("Step 450 of the long refactor.");
  await expect(messages(page)).not.toContainText("handed over as text");
  // It has messages, and Goose has no mode to name.
  await expect(slot(page, "no-messages")).toHaveCount(0);
  await expect(slot(page, "mode-label")).toHaveCount(0);
  await expect(box(page)).toHaveValue("And now the docs");
  await send(page).click();
  await expect(replies(page).last()).toContainText("Done: And now the docs.");
  // Also when he opens it again.
  await page.reload();
  await expect(replies(page).last()).toContainText("Done: And now the docs.");
  await expect(goesOnLine(page)).toHaveText("Goose goes on from here.");
  await expect(messages(page)).toContainText("Step 450 of the long refactor.");

  // The first agent's part is over the line, and it goes back to its first message.
  await expect
    .poll(
      async () => {
        await slot(page, "chat-scroll").evaluate((el) => {
          el.dispatchEvent(new WheelEvent("wheel", { deltaY: -4000, bubbles: true }));
          el.scrollTop -= 4000;
        });
        return messages(page).textContent();
      },
      { timeout: 30_000 },
    )
    .toContain("Step 1 of the long refactor.");
  await expect(goesOnLine(page)).toHaveCount(1);

  // Back to Claude: its maker is told once, and Goose's is not told again.
  await askFor(page, "Claude");
  await expect(slot(page, "goes-to")).toContainText("Anthropic");
  await sheet(page, "Claude").getByRole("button", { name: "Go on", exact: true }).click();
  await expect(goesOnLine(page).last()).toHaveText("Claude goes on from here.");
  await askFor(page, "Goose");
  await expect(slot(page, "goes-to")).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(sheet(page, "Goose")).toHaveCount(0);
}

/** While a reply runs there are two times to do it; one that waits can be taken back. */
export async function whenThisReplyEnds(page: Page, mock: MockClient): Promise<void> {
  await hubWith(mock, ["goose"]);
  await mock.patchSession(S_LONG, { state: "running", currentTurn: { turnId: "trn_runs", startedAt: Date.now(), promptId: null } });
  await openIdle(page, mock);
  await askFor(page, "Goose");
  await expect(sheet(page, "Goose").getByRole("button", { name: "Now", exact: true })).toBeVisible();
  await sheet(page, "Goose").getByRole("button", { name: "When this reply ends", exact: true }).click();
  await expect(banner(page)).toContainText("Goose goes on when this reply ends.");
  await expect(box(page), "what he sends now is for Goose").toHaveAttribute("placeholder", "Message Goose");
  await banner(page).getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(banner(page)).toHaveCount(0);
  await expect(box(page)).toHaveAttribute("placeholder", "Message Claude");

  await askFor(page, "Goose");
  await sheet(page, "Goose").getByRole("button", { name: "When this reply ends", exact: true }).click();
  await expect(banner(page)).toContainText("Goose goes on when this reply ends.");
  await mock.patchSession(S_LONG, { state: "idle", currentTurn: null });
  await expect(goesOnLine(page)).toHaveText("Goose goes on from here.");
  expect((await asked(mock, /\/agent$/)).map(([, , body]) => body)).toMatchObject([{ agent: "goose", when: "turn_end" }, { agent: "goose", when: "turn_end" }]);
}

/** A change that failed says why in a sentence, the first agent is still there, and it can be tried again. */
export async function theOldOneIsStillThere(page: Page, mock: MockClient): Promise<void> {
  await hubWith(mock, ["goose"]);
  await openIdle(page, mock);
  for (const [code, why] of [["agent_start_failed", "did not answer"], ["agent_not_signed_in", "is not signed in there"], ["agent_not_available", "could not start there"]] as const) {
    await mock.agentChanges({ fails: code });
    await askFor(page, "Goose");
    await sheet(page, "Goose").getByRole("button", { name: "Go on", exact: true }).click();
    await expect(banner(page)).toHaveText(`Goose ${why}. Claude is still here.Try again`);
    await expect(banner(page)).toHaveAttribute("role", "alert");
    await expect(box(page)).toHaveAttribute("placeholder", "Message Claude");
  }
  await expect(page).toHaveURL(new RegExp(S_LONG));
  await expect(goesOnLine(page)).toHaveCount(0);
  await box(page).fill("Still you?");
  await send(page).click();
  await expect(replies(page).last()).toContainText("Done: Still you?");

  // What the hub does not take stands in the sheet, which stays.
  await mock.agentChanges("answers");
  await banner(page).getByRole("button", { name: "Try again", exact: true }).click();
  await mock.fail({ method: "POST", path: `/v1/sessions/${S_LONG}/agent`, status: 409, code: "agent_not_available", details: { reason: "device_outdated" } });
  await sheet(page, "Goose").getByRole("button", { name: "Go on", exact: true }).click();
  await expect(sheet(page, "Goose").getByRole("alert")).toHaveText("Update Lunafold on cloud first.");
  await sheet(page, "Goose").getByRole("button", { name: "Go on", exact: true }).click();
  await expect(goesOnLine(page)).toHaveText("Goose goes on from here.");
}

/** The sign-in that is missing stands in the question, and once it is there the button is. */
export async function signsInOnTheWay(page: Page, mock: MockClient): Promise<void> {
  await hubWith(mock, ["goose"]);
  await mock.agentOn("machine", "goose", { state: "sign_in" });
  await openIdle(page, mock);
  await askFor(page, "Goose");
  await expect(slot(page, "agent-lacks")).toContainText("Goose is not signed in on cloud.");
  await expect(sheet(page, "Goose").getByRole("button", { name: "Go on", exact: true })).toHaveCount(0);
  await expect(slot(page, "agent-lacks").getByRole("button", { name: /^Sign in for cloud/ })).toBeVisible();
  await noSidewaysScroll(page);
  await mock.agentOn("machine", "goose", { state: "ready" });
  await expect(slot(page, "agent-lacks")).toHaveCount(0);
  await sheet(page, "Goose").getByRole("button", { name: "Go on", exact: true }).click();
  await expect(goesOnLine(page)).toHaveText("Goose goes on from here.");
}

/** A server that is off starts for the change and gets the agent that it lacks, and each step is said. What he sends meanwhile waits for the new agent. */
export async function onAServerThatIsOff(page: Page, mock: MockClient): Promise<void> {
  await hubWith(mock, ["goose"]);
  await mock.agentOn("machine", "goose", { state: "installing" });
  await mock.power({ state: "off" });
  await openIdle(page, mock);
  await askFor(page, "Goose");
  await expect(slot(page, "agent-first")).toHaveText("cloud is off. It starts first and installs Goose.");
  await noSidewaysScroll(page);
  await unlock(page, () => sheet(page, "Goose").getByRole("button", { name: "Start and go on", exact: true }).click());
  await expect(sheet(page, "Goose")).toHaveCount(0);
  await expect(banner(page)).toHaveText("cloud is starting. Goose goes on once it is on.Cancel");
  await expect(slot(page, "session-banner")).toHaveCount(0);
  await box(page).fill("Start with the tests");
  await send(page).click();
  await expect(slot(page, "queue")).toContainText("Start with the tests");
  await mock.power({ state: "on" });
  await expect(banner(page)).toHaveText("Goose is being installed on cloud. Claude stays until it answers.Cancel");
  await mock.agentOn("machine", "goose", { state: "ready" });
  await expect(goesOnLine(page)).toHaveText("Goose goes on from here.");
  await expect(replies(page).last()).toContainText("Done: Start with the tests.");
}

/** The server goes off while a change waits for the reply: the change stays, and Start in the box brings it on. */
export async function itsServerGoesOff(page: Page, mock: MockClient): Promise<void> {
  await hubWith(mock, ["goose"]);
  await mock.power({ state: "on" });
  await openIdle(page, mock);
  const { machine } = (await (await page.request.get("/v1/status")).json()) as { machine: { deviceId: string } };
  await mock.patchSession(S_LONG, { state: "running", runnerDeviceId: machine.deviceId, currentTurn: { turnId: "trn_runs", startedAt: Date.now(), promptId: null } });
  await askFor(page, "Goose");
  await sheet(page, "Goose").getByRole("button", { name: "When this reply ends", exact: true }).click();
  await expect(banner(page)).toContainText("Goose goes on when this reply ends.");
  await mock.power({ state: "off" });
  await expect(banner(page)).toHaveText("cloud is off. Goose goes on once it is on.Cancel");
  await unlock(page, () => slot(page, "composer").getByRole("button", { name: "Start", exact: true }).click());
  await expect(banner(page)).toHaveText("cloud is starting. Goose goes on once it is on.Cancel");
  await mock.power({ state: "on" });
  await expect(goesOnLine(page)).toHaveText("Goose goes on from here.");
}

/** New session: a server that is off can be picked, and its row and the form say that it installs the picked agent first. */
export async function aServerThatLacksIt(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await hubWith(mock, ["goose"]);
  await mock.agentOn("machine", "goose", { state: "installing" });
  await mock.power({ state: "off" });
  await openSignedIn(page, mock);
  await openRoom(page);
  await workIn(page, "shop");
  await choose(page, "Agent", "Goose");
  await field(page, "Machine").click();
  const list = slot(page, "pick-rows");
  await settled(list);
  const its = list.locator('[data-slot="machine-option"]').filter({ hasText: "build-box" });
  await expect(its).toContainText("It starts first and installs Goose.");
  await its.click();
  await expect(field(page, "Machine")).toHaveAccessibleName("Machine: build-box");
  await expect(slot(page, "machine-note")).toHaveText("build-box is off. It starts first and installs Goose, which takes a few minutes.");
}

/** A hub that knows no other agents: nothing to add, nothing to change, all as before. */
export async function anOldHub(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/settings");
  await expect(page.getByRole("heading", { name: "Settings", exact: true })).toBeVisible();
  await expect(page.getByRole("link", { name: "Your agents", exact: true })).toHaveCount(0);
  await page.goto("/#/");
  await openRoom(page);
  await expect(field(page, "Machine")).toBeVisible();
  await expect(field(page, "Agent")).toHaveCount(0);
  await page.goto(chat(S_MAIN));
  await expect(slot(page, "session-bar")).toContainText("Claude");
  await expect(slot(page, "session-bar").locator('[data-slot="agent-pick"]')).toHaveCount(0);
  await expect(slot(page, "agent-option")).toHaveCount(0);
}
