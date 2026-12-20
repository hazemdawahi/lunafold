import { join } from "node:path";
import type { Page } from "@playwright/test";
import { expect, openSignedIn, type MockClient } from "./fixtures.ts";
import { S_DEMO, S_LONG, S_MAIN } from "./mock/ids.ts";

// The chat cases that hold at phone size and at laptop size (docs/LAUNCH.md items 10, 11 and 14): shell.spec.ts runs
// them at 390x844, shell.laptop.spec.ts at 1440x900.

export const chat = (id: string) => `/#/s/${id}`;
export const messages = (page: Page) => page.locator('[data-slot="chat"]');
export const permission = (page: Page) => page.getByRole("region", { name: "Permission request" });
export const workingLine = (page: Page) => page.locator('[data-slot="working-line"]');

/**
 * Where the screenshots for the owner's approval go; unset, their tests are skipped. They are not part of the repo:
 * `LF_SHOTS_DIR=<dir> npx playwright test shell` writes them.
 */
export const SHOTS_DIR = process.env.LF_SHOTS_DIR ?? "";

export async function shot(page: Page, name: string): Promise<void> {
  // Let transitions and fonts settle.
  await page.waitForTimeout(300);
  await page.screenshot({ path: join(SHOTS_DIR, `${name}.png`), animations: "disabled" });
}

/** The demo session's chat: Markdown messages, tool rows, the permission card, the working line and the composer. */
export async function chatContent(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(messages(page).locator('[data-slot="msg-user"]')).toHaveText([/^Add rate limiting to the public API/, "Run them, and commit if they pass."]);
  // The chat opens at its newest message and keeps showing it when the prompt box grows and takes room.
  const toBottom = () => page.locator('[data-slot="chat-scroll"]').evaluate((el) => Math.round(el.scrollHeight - el.scrollTop - el.clientHeight));
  await expect(permission(page)).toBeVisible();
  await expect.poll(toBottom).toBe(0);
  const before = (await page.getByLabel("Message").boundingBox())!.height;
  await page.getByLabel("Message").fill("one\ntwo\nthree\nfour\nfive\nsix");
  expect((await page.getByLabel("Message").boundingBox())!.height).toBeGreaterThan(before + 80);
  await expect.poll(toBottom).toBe(0);
  await page.getByLabel("Message").fill("");
  // Markdown: a numbered list, a code block and a table.
  const replies = messages(page).locator('[data-slot="msg-assistant"]');
  await expect(replies).toHaveCount(3);
  await expect(replies.nth(0).locator("ol > li")).toHaveCount(4);
  await expect(replies.nth(1).locator("pre.md-code")).toContainText("func (b *bucket) take");
  await expect(replies.nth(1).locator("table")).toContainText("Retry-After: 1");
  // Tool calls are rows that open to their input and output.
  const tools = messages(page).locator('[data-slot="tool-row"]');
  await expect(tools).toHaveCount(3);
  await expect(tools.nth(0)).toContainText("Read gateway/middleware/auth.go");
  await expect(tools.nth(0).getByText("func keyOf")).toBeHidden();
  await tools.nth(0).locator("summary").click();
  await expect(tools.nth(0).getByText("func keyOf")).toBeVisible();
  // The open permission, and under the last message what the agent is doing now.
  await expect(permission(page)).toContainText("go test ./gateway/...");
  await expect(permission(page).getByRole("button")).toHaveText(["Allow", "Always allow", "Reject"]);
  await expect(workingLine(page)).toHaveText("Claude is waiting for you");
  await expect(page.getByLabel("Message")).toBeVisible();
  // An answer goes through the existing flow; the turn ends and the line goes away.
  await permission(page).getByRole("button", { name: "Allow", exact: true }).click();
  await expect(permission(page)).toContainText("Answer: Allow");
  const answers = (await mock.log()).filter((r) => r.method === "POST" && r.path.startsWith(`/v1/sessions/${S_DEMO}/permissions/`));
  expect(answers.map((r) => r.body)).toEqual([{ outcome: { outcome: "selected", optionId: "allow_once" } }]);
  await expect(workingLine(page)).toHaveText("");
}

/** A reply shows while it is written (stream.md §8.6), then the canonical message takes its place. */
export async function streamedReply(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, chat(S_LONG));
  await expect(page.getByText("Step 450 of the long refactor.")).toBeVisible();
  // Every text the live message and the working line show, in order.
  await page.evaluate(() => {
    const seen = { live: [] as string[], working: [] as string[] };
    (window as unknown as { __seen: typeof seen }).__seen = seen;
    const note = (list: string[], text: string) => {
      if (text && list[list.length - 1] !== text) list.push(text);
    };
    new MutationObserver(() => {
      note(seen.live, document.querySelector('[data-live="true"]')?.textContent ?? "");
      note(seen.working, document.querySelector('[data-slot="working-line"]')?.textContent ?? "");
    }).observe(document.body, { childList: true, subtree: true, characterData: true });
  });
  await page.getByLabel("Message").fill("Add a burst test");
  await page.getByRole("button", { name: "Send" }).click();
  const final = "Done: Add a burst test. I updated one file and ran the tests.";
  await expect(messages(page).locator('[data-slot="msg-assistant"]:not([data-live])').last()).toHaveText(final);
  await expect(page.locator('[data-live="true"]')).toHaveCount(0);
  await expect(workingLine(page)).toHaveText("");
  await expect(page.getByRole("button", { name: "Stop the reply" })).toBeHidden();
  const seen = await page.evaluate(() => (window as unknown as { __seen: { live: string[]; working: string[] } }).__seen);
  // The text grew piece by piece: several states, each the start of the reply and longer than the one before.
  expect(seen.live.length).toBeGreaterThanOrEqual(3);
  for (const [i, text] of seen.live.entries()) {
    expect(final.startsWith(text), `live text ${JSON.stringify(text)}`).toBe(true);
    if (i > 0) expect(text.length).toBeGreaterThan(seen.live[i - 1]!.length);
  }
  // Meanwhile the line under the messages said so.
  expect(seen.working).toContain("Claude is writing");
}

/** The working line says what the agent does: thinking, a tool with its title, writing, waiting for the owner. */
export async function workingStates(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, chat(S_LONG));
  await expect(page.getByText("Step 450 of the long refactor.")).toBeVisible();
  await expect(workingLine(page)).toHaveText("");
  await mock.patchSession(S_LONG, { state: "running", currentTurn: { turnId: "trn_working", startedAt: Date.now(), promptId: null } });
  await expect(workingLine(page)).toHaveText("Claude is thinking");
  await mock.ephemeral(S_LONG, [{ n: 1, ts: Date.now(), update: { sessionUpdate: "tool_call", toolCallId: "toolu_working", title: "Run go vet ./...", kind: "execute", status: "in_progress" } }]);
  await expect(workingLine(page)).toHaveText("Claude is running a tool: Run go vet ./...");
  await mock.ephemeral(S_LONG, [{ n: 2, ts: Date.now(), update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text: "All clean." }, messageId: "msg_working" } }]);
  await expect(workingLine(page)).toHaveText("Claude is writing");
  await mock.patchSession(S_LONG, { state: "awaiting_permission" });
  await expect(workingLine(page)).toHaveText("Claude is waiting for you");
  // A turn in a terminal has no live updates: the line says why nothing streams.
  await mock.patchSession(S_LONG, { state: "running", kind: "tui", where: "laptop" });
  await mock.emit(S_LONG, "acp.update", "msg:msg_working:0", {
    update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text: "All clean." }, messageId: "msg_working" },
    source: "transcript",
    promptId: null,
    recordUuid: null,
    truncated: null,
  });
  await mock.emit(S_LONG, "acp.update", "tool:toolu_working:result", { update: { sessionUpdate: "tool_call_update", toolCallId: "toolu_working", status: "completed" }, source: "transcript", promptId: null, recordUuid: null, truncated: null });
  await expect(workingLine(page)).toHaveText("Claude is working in your terminal. Each message shows when it is complete.");
  await mock.patchSession(S_LONG, { state: "idle", currentTurn: null });
  await expect(workingLine(page)).toHaveText("");
}

/** The mode picker in the chat header (item 11): shown only when the router offers the change. */
export async function modePicker(page: Page, mock: MockClient): Promise<void> {
  const picker = page.locator('[data-slot="mode-picker"]');
  // Today's router offers no route: the header names the mode and changes nothing.
  await openSignedIn(page, mock, chat(S_MAIN));
  await expect(permission(page)).toBeVisible();
  await expect(picker).toHaveCount(0);
  await expect(page.locator('[data-slot="mode-label"]')).toContainText("Ask before edits");
  // A router that offers it marks the session.
  await mock.patchSession(S_MAIN, { canSetAgentMode: true });
  await expect(picker).toHaveAccessibleName("Mode: Ask before edits. Change mode");
  await picker.click();
  const menu = page.getByRole("menu");
  await expect(menu.getByRole("menuitemradio")).toHaveText([/^Ask before edits/, /^Accept edits/, /^Plan only/]);
  await expect(menu.getByRole("menuitemradio", { name: /Ask before edits/ })).toHaveAttribute("aria-checked", "true");
  // The wording promises no silence: anything new still asks.
  await expect(menu.getByRole("menuitemradio", { name: /Accept edits/ })).toContainText("Approves edits and simple file commands. Anything new still asks on your phone.");
  await expect(menu).toContainText("In every mode Claude can stop and ask you.");
  await expect(menu).not.toContainText(/never|will not|won't/i);
  await menu.getByRole("menuitemradio", { name: /Accept edits/ }).click();
  await expect(picker).toHaveAccessibleName("Mode: Accept edits. Change mode");
  const sent = (await mock.log()).filter((r) => r.method === "POST" && r.path === `/v1/sessions/${S_MAIN}/agent-mode`);
  expect(sent.map((r) => r.body)).toEqual([{ agentModeId: "acceptEdits" }]);
  expect(sent[0]!.csrf).toBe("1");
  // The runner's report of the new mode is part of the history.
  await expect(messages(page)).toContainText("Agent mode: acceptEdits");
}

// The one layout (src/ui/shell/AppShell.tsx): the screen is the same element at every width, with the sidebar, the
// tabs and an open document coming and going around it.

export interface Size {
  width: number;
  height: number;
}
/** A phone, the same phone on its side (wider than a tablet's 768 px), a tablet and a laptop. */
export const PHONE: Size = { width: 390, height: 844 };
export const PHONE_TURNED: Size = { width: 844, height: 390 };
export const TABLET: Size = { width: 820, height: 1180 };
export const LAPTOP: Size = { width: 1440, height: 900 };

const layoutOf = (width: number) => (width < 768 ? "phone" : width < 1024 ? "tablet" : "laptop");
export const shell = (page: Page) => page.locator('[data-slot="app-shell"]');
export const scroller = (page: Page) => page.locator('[data-slot="chat-scroll"]');
export const toNewest = (page: Page) => scroller(page).evaluate((el) => Math.round(el.scrollHeight - el.scrollTop - el.clientHeight));

type Marked = Element & { __kept?: boolean };
/** Marks an element; `kept` says later whether the page still shows that very element: it was not built again. */
export async function mark(page: Page, selector: string): Promise<void> {
  await page.locator(selector).evaluate((el) => void ((el as Marked).__kept = true));
}
export const kept = (page: Page, selector: string) => page.locator(selector).evaluate((el) => (el as Marked).__kept === true);

/** How often the page asked the router for a session: its detail, its events, and the live subscription. */
export async function sessionRequests(mock: MockClient, id: string): Promise<{ detail: number; events: number; subscribed: number }> {
  const gets = (await mock.log()).filter((r) => r.method === "GET");
  const frames = await mock.frames();
  return {
    detail: gets.filter((r) => r.path === `/v1/sessions/${id}`).length,
    events: gets.filter((r) => r.path === `/v1/sessions/${id}/events`).length,
    subscribed: frames.filter((f) => f.type === "session.subscribe" && f.sessionId === id).length,
  };
}

/** The layout for the window's width is the one shown, and nothing is wider than the window. */
export async function expectLayout(page: Page, size: Size): Promise<void> {
  const layout = layoutOf(size.width);
  await expect(shell(page)).toHaveAttribute("data-layout", layout);
  const sidebar = page.locator('[data-slot="sidebar"]');
  if (layout === "phone") await expect(sidebar).toHaveCount(0);
  else await expect(sidebar).toHaveAttribute("data-state", layout === "tablet" ? "collapsed" : "expanded");
  // One main element at every width, with the screen in it (an open dialog hides it from getByRole, as it should).
  await expect(page.locator("main")).toHaveCount(1);
  await expect(page.locator('main[data-slot="app-main"] [data-slot="screen-header"]')).toHaveCount(1);
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
}

/**
 * Crossing the width keeps the chat: its place, a half written prompt with the caret where it was, and the session is
 * not asked for again. `sizes` starts with the size the chat opens at.
 */
export async function widthKeepsTheChat(page: Page, mock: MockClient, sizes: Size[]): Promise<void> {
  await mock.demo();
  await page.setViewportSize(sizes[0]!);
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(permission(page)).toBeVisible();
  await expect.poll(() => toNewest(page)).toBe(0);
  // A place that is neither the top nor the newest message, and a prompt with the caret in its middle.
  await scroller(page).evaluate((el) => el.scrollTo(0, 88));
  const box = page.getByLabel("Message");
  await box.fill("a half written prompt");
  await box.evaluate((el: HTMLTextAreaElement) => el.setSelectionRange(6, 6));
  await mark(page, '[data-slot="chat-scroll"]');
  await mark(page, 'textarea[aria-label="Message"]');
  const asked = { detail: 1, events: 1, subscribed: 1 };
  await expect.poll(() => sessionRequests(mock, S_DEMO)).toEqual(asked);
  for (const size of sizes.slice(1)) {
    const at = `${size.width}x${size.height}`;
    await page.setViewportSize(size);
    await expectLayout(page, size);
    await expect(page.getByRole("main").locator('[data-slot="session-screen"]'), `${at}: the main landmark`).toHaveCount(1);
    // The same chat, not one built again for this layout.
    expect(await kept(page, '[data-slot="chat-scroll"]'), `${at}: the chat's list`).toBe(true);
    expect(await kept(page, 'textarea[aria-label="Message"]'), `${at}: the prompt box`).toBe(true);
    await expect(box).toHaveValue("a half written prompt");
    expect(await box.evaluate((el: HTMLTextAreaElement) => el.selectionStart), `${at}: the caret`).toBe(6);
    // Still near the place it was at (the lines wrap anew at each width), and not sent to the newest message: the
    // chat counts as being at its newest message within 80 px of its end.
    const top = await scroller(page).evaluate((el) => Math.round(el.scrollTop));
    expect(top, `${at}: the place in the chat`).toBeGreaterThan(0);
    expect(top, `${at}: the place in the chat`).toBeLessThan(320);
    expect(await toNewest(page), `${at}: the place in the chat`).toBeGreaterThan(80);
    await expect(permission(page)).toBeAttached();
  }
  expect(await sessionRequests(mock, S_DEMO)).toEqual(asked);
}

/** An open sheet with a typed field stays open, with the field as it was, when the width changes. */
export async function widthKeepsASheet(page: Page, mock: MockClient, sizes: Size[]): Promise<void> {
  await mock.demo();
  await page.setViewportSize(sizes[0]!);
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(permission(page)).toBeVisible();
  // A sheet of the screen: the session's menu, on its rename step.
  await page.getByRole("button", { name: "Session actions" }).click();
  const menu = page.getByRole("dialog", { name: "Session" });
  await menu.getByRole("button", { name: "Rename" }).click();
  await menu.getByLabel("Title").fill("A title that is not saved yet");
  for (const size of sizes.slice(1)) {
    await page.setViewportSize(size);
    await expectLayout(page, size);
    await expect(menu.getByLabel("Title"), `${size.width} wide`).toHaveValue("A title that is not saved yet");
  }
  expect((await mock.log()).filter((r) => r.method === "PATCH")).toEqual([]);
  await page.keyboard.press("Escape");
  await expect(menu).toHaveCount(0);
}

/** A file opens over the dimmed page: nothing behind it can be used, and Escape or a tap outside closes it. */
export async function fileOverThePage(page: Page, mock: MockClient): Promise<void> {
  const panel = page.locator('[data-slot="doc-panel"]');
  const backdrop = page.locator('[data-slot="doc-backdrop"]');
  const main = page.locator('[data-slot="app-main"]');
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(permission(page)).toBeVisible();
  const link = messages(page).getByRole("link", { name: "docs/rate-limits.md" });
  // Opened with the keyboard, as someone who cannot tap does.
  await link.focus();
  await page.keyboard.press("Enter");
  const layer = page.getByRole("dialog", { name: "Open file" });
  await expect(layer.getByRole("heading", { name: "Rate limits" })).toBeVisible();
  await expect(layer).toHaveAttribute("aria-modal", "true");
  // The page behind is dimmed, from edge to edge, and cannot be used: the chat's header and Send are under the dim.
  await expect(backdrop).toBeVisible();
  const dim = (await backdrop.boundingBox())!;
  const view = page.viewportSize()!;
  expect([dim.x, dim.y, dim.width, dim.height]).toEqual([0, 0, view.width, view.height]);
  // Black at half strength or more, however the browser writes it.
  expect(await backdrop.evaluate((el) => getComputedStyle(el).backgroundColor)).toMatch(/^(rgba\(0, 0, 0, |oklab\(0 0 0 \/ )0\.[5-9]/);
  await expect(main).toHaveAttribute("inert", "");
  await expect(page.locator('[data-slot="sidebar-wrapper"]')).toHaveAttribute("inert", "");
  // The layer slides in from the right: measured once it stands still, at the window's right edge.
  await panel.evaluate((el) => Promise.all(el.getAnimations().map((a) => a.finished)));
  const over = (await panel.boundingBox())!;
  expect(Math.round(over.x + over.width)).toBe(view.width);
  expect(over.x).toBeGreaterThan(100);
  const send = (await page.getByRole("button", { name: "Send" }).boundingBox())!;
  const under = [Math.min(send.x + send.width / 2, over.x - 2), send.y + send.height / 2];
  expect(await page.evaluate(([x, y]) => document.elementFromPoint(x!, y!)?.closest("[data-slot]")?.getAttribute("data-slot"), under)).toBe("doc-backdrop");
  // The focus came into the layer and stays in it: Tab goes round its controls.
  const inLayer = () => page.evaluate(() => !!document.activeElement?.closest('[data-slot="doc-panel"]'));
  await expect.poll(inLayer).toBe(true);
  const names: string[] = [];
  for (let i = 0; i < 12; i++) {
    await page.keyboard.press("Tab");
    expect(await inLayer(), `after ${i + 1} Tab`).toBe(true);
    names.push(await page.evaluate(() => document.activeElement?.getAttribute("aria-label") ?? document.activeElement?.textContent ?? ""));
  }
  // Every control is a stop, links too (Safari's own Tab passes links by), and after the last comes the first.
  expect(names.slice(0, 8)).toEqual(["Edit", "Open in Files", "Close", "ratelimit.go", "Edit", "Open in Files", "Close", "ratelimit.go"]);
  await page.keyboard.press("Shift+Tab");
  expect(await page.evaluate(() => document.activeElement?.getAttribute("aria-label"))).toBe("Close");
  // Escape closes it, and the focus is back on the link that opened it.
  await page.keyboard.press("Escape");
  await expect(panel).toHaveCount(0);
  await expect(backdrop).toHaveCount(0);
  await expect(main).not.toHaveAttribute("inert", "");
  await expect(link).toBeFocused();
  // A tap outside closes it too.
  await page.keyboard.press("Enter");
  await expect(layer.getByRole("heading", { name: "Rate limits" })).toBeVisible();
  await page.mouse.click(over.x - 40, over.y + over.height / 2);
  await expect(panel).toHaveCount(0);
  await expect(permission(page)).toBeVisible();
}

/** An error thrown while a screen renders stays in the screen: the places and the other screens go on working. */
export async function brokenScreen(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(permission(page)).toBeVisible();
  // The router says something the chat cannot draw: a queue that is no list throws while the screen renders.
  await mock.patchSession(S_DEMO, { queue: 7 });
  const failed = page.locator('[data-slot="screen-error"]');
  await expect(failed).toContainText("This screen failed to show.");
  await expect(failed.getByRole("button", { name: "Reload" })).toBeVisible();
  await expect(shell(page)).toBeVisible();
}
