import type { Locator, Page } from "@playwright/test";
import { confirmStepUp, expect, idOf, leaveApp, openSignedIn, unlockOf, type MockClient } from "./fixtures.ts";
import { contrast, settled, tabKey, VIOLET, WHITE } from "./kit-cases.ts";
import { css, cutNames, drawnAt } from "./look.ts";
import { SCENE } from "./mock/home.ts";
import { S_DEMO, S_ELICIT, S_LAPTOP, S_LONG, S_MAIN } from "./mock/ids.ts";
import { PICTURE } from "./mock/picture.ts";
import { chat, messages, permission, replyHasEnded, workingLine } from "./shell-cases.ts";

// A session (src/ui/sessions) in cases that hold at every size: its messages, a reply while it is written, the
// question card, the session menu, the mode picker, the prompt box, and live text over a subscribe in the middle of a
// reply. session.spec.ts runs them at 390x844 in both phone browsers, session.laptop.spec.ts at 1440x900 and 820x1180.

export type Size = "phone" | "tablet" | "laptop";

const height = async (target: Locator) => Math.round((await target.boundingBox())!.height);
const SCHEMES = ["dark", "light"] as const;
export const scroller = (page: Page) => page.locator('[data-slot="chat-scroll"]');
export const toBottom = (page: Page) => scroller(page).evaluate((el) => Math.round(el.scrollHeight - el.scrollTop - el.clientHeight));
export const box = (page: Page) => page.getByRole("textbox", { name: "Message", exact: true });
export const send = (page: Page) => page.getByRole("button", { name: "Send", exact: true });
export const replies = (page: Page) => messages(page).locator('[data-slot="msg-assistant"]');
const mine = (page: Page) => messages(page).locator('[data-slot="msg-user"]');

interface Box {
  x: number;
  y: number;
  width: number;
  height: number;
}

/** Where three parts stand in one and the same frame: a page that still moves cannot set them apart. */
async function threeBoxes(a: Locator, b: Locator, c: Locator): Promise<[Box, Box, Box]> {
  const all = await Promise.all([a.elementHandle(), b.elementHandle(), c.elementHandle()]);
  return a.page().evaluate((els): [Box, Box, Box] => {
    const box = (el: Element | null): Box => el!.getBoundingClientRect().toJSON() as Box;
    return [box(els[0]!), box(els[1]!), box(els[2]!)];
  }, all);
}

/** The page hears the session's live pieces: a reply that begins before that is never seen while it is written. */
export async function listensTo(mock: MockClient, sessionId: string): Promise<void> {
  await expect.poll(async () => (await mock.frames()).some((f) => f.type === "session.subscribe" && f.sessionId === sessionId)).toBe(true);
}

/** Nothing is wider than the window. */
export async function fitsTheWindow(page: Page): Promise<void> {
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
}

/** Every text is readable: 4.5 to 1 at least. Asked again while a theme change still fades the colors over. */
export async function readable(texts: Locator, what: string): Promise<void> {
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
 * The question card: the permission card's sibling, in the look of what asks on Home. Its fields are the app's fields, a
 * problem is said at its field, every control is a keyboard stop with a ring, and an answer leaves the card as a line of
 * history.
 */
export async function questionCard(page: Page, mock: MockClient, size: Size, browserName: string): Promise<void> {
  await openSignedIn(page, mock, chat(S_ELICIT));
  const card = page.getByRole("region", { name: "Question from the agent" });
  await expect(card).toContainText("Which branch should I push to?");
  await inTheNewLook(card);
  // The panel that asks: rounded, in the column of the conversation, inside the window.
  const frame = card.locator('[data-slot="card"]');
  expect(await css(frame, "border-top-left-radius")).toBe("26px");
  const column = (await messages(page).boundingBox())!;
  const at = (await card.boundingBox())!;
  expect(at.x).toBeGreaterThanOrEqual(column.x);
  expect(at.x + at.width).toBeLessThanOrEqual(column.x + column.width + 1);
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
  // Fields and answers are as high as each other: 48 px for a thumb, 44 px from 768 px. The main one is the brand's violet.
  for (const control of [branch, tag, submit, decline, cancel]) expect(await height(control)).toBe(size === "phone" ? 48 : 44);
  expect(await css(submit, "background-color")).toBe(VIOLET);
  expect(await css(submit, "color")).toBe(WHITE);
  // The answers stand in one row, in this order, inside the panel.
  const [s, d, c] = await threeBoxes(submit, decline, cancel);
  expect([Math.round(d.y), Math.round(c.y)]).toEqual([Math.round(s.y), Math.round(s.y)]);
  expect(d.x).toBeGreaterThan(s.x + s.width);
  expect(c.x).toBeGreaterThan(d.x + d.width);
  expect(c.x + c.width).toBeLessThanOrEqual(at.x + at.width);
  // The fields keep to a width one reads at a glance.
  if (size !== "phone") expect((await tag.boundingBox())!.width).toBeLessThanOrEqual(448);
  // The host of an address stands out from the rest of it, and it is no link.
  await expect(card.locator(".host")).toHaveText("phish.example");
  expect(await css(card.locator(".host"), "background-color")).not.toBe(await css(card.locator(".mono"), "background-color"));
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(card.locator('label, [data-slot="question-text"], p, button'), `${scheme} question card text`);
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
 * The session menu: rows that say what they are called and what they do, in a dialog that names the session. It is a
 * sheet on a phone and a panel at its three dots from 768 px, as the menu of a folder or a file. Rename opens a sheet in
 * its place: the field has the focus, Close leaves it unsaved, Enter saves.
 */
export async function sessionMenu(page: Page, mock: MockClient, size: Size, browserName: string): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(page.getByRole("region", { name: "Permission request" })).toBeVisible();
  // Opened with the keyboard: Safari gives a clicked button no focus, and the dialog gives the focus back to what had it.
  const opener = page.getByRole("button", { name: "Session actions" });
  await opener.focus();
  await page.keyboard.press("Enter");
  const menu = page.getByRole("dialog", { name: "Session", exact: true });
  await settled(menu);
  await inTheNewLook(menu);
  await expect(menu).toHaveAccessibleDescription("Add rate limiting to the API");
  const rows = menu.locator('[data-slot="menu-row"]');
  // Where the session runs is no action of the menu: it is the machine in its bar.
  await expect(rows).toHaveCount(3);
  for (const [i, name] of ["Rename", "Archive", "Delete forever"].entries()) await expect(rows.nth(i)).toHaveAccessibleName(name);
  await expect(menu.getByRole("button", { name: "Archive" })).toHaveAccessibleDescription("Takes it out of the list. Projects has it under Archived sessions.");
  await expect(menu.getByRole("button", { name: "Delete forever" })).toHaveAccessibleDescription("This cannot be undone.");
  if (size !== "phone") {
    // At its dots: a little under them and under the bar beside them, which is higher, and it ends where they end.
    const [at, from, bar] = [(await menu.boundingBox())!, (await opener.boundingBox())!, (await page.locator('[data-slot="session-bar"]').boundingBox())!];
    const foot = Math.max(from.y + from.height, bar.y + bar.height);
    expect(at.y - foot).toBeGreaterThanOrEqual(4);
    expect(at.y - foot).toBeLessThanOrEqual(12);
    expect(Math.abs(at.x + at.width - from.x - from.width)).toBeLessThanOrEqual(1);
  }
  // Each row is a full-width target a thumb can hit, and the one that cannot be undone stands apart, below a line.
  const inside = (await (size === "phone" ? menu.locator('[data-slot="modal-body"]') : menu).boundingBox())!;
  for (const b of await rows.evaluateAll((els) => els.map((el) => el.getBoundingClientRect().toJSON() as { width: number; height: number }))) {
    expect(b.height).toBeGreaterThanOrEqual(44);
    expect(b.width).toBeGreaterThan(inside.width - 60);
  }
  await expect(menu.getByRole("separator")).toBeVisible();
  expect((await menu.getByRole("separator").boundingBox())!.y).toBeGreaterThan((await rows.nth(1).boundingBox())!.y);
  expect((await menu.getByRole("separator").boundingBox())!.y).toBeLessThan((await rows.nth(2).boundingBox())!.y);
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(menu.locator('h2, p, [data-slot="menu-row"] span.block'), `${scheme} session menu text`);
  }
  await fitsTheWindow(page);
  // The keyboard walks the rows, each with a ring.
  await menu.focus();
  await tabTo(page, browserName, menu.getByRole("button", { name: "Rename" }), "Rename");
  await tabTo(page, browserName, menu.getByRole("button", { name: "Archive" }), "Archive");
  await menu.getByRole("button", { name: "Rename" }).focus();
  // Rename takes the menu's place: the field has the focus and says what an empty title does.
  await page.keyboard.press("Enter");
  const sheet = page.getByRole("dialog", { name: "Rename this session" });
  await expect(menu).toHaveCount(0);
  const title = sheet.getByLabel("Title");
  await expect(title).toBeFocused();
  await expect(title).toHaveValue("Add rate limiting to the API");
  await expect(title).toHaveAccessibleDescription("Leave it empty to go back to the agent's title.");
  expect(await height(title)).toBeGreaterThanOrEqual(size === "phone" ? 44 : 40);
  // Close saves nothing, and the focus is back on the dots.
  await title.fill("Not saved");
  await sheet.getByRole("button", { name: "Close" }).click();
  await expect(sheet).toHaveCount(0);
  await expect(opener).toBeFocused();
  expect((await mock.log()).filter((r) => r.method === "PATCH")).toEqual([]);
  // Enter in the field saves, the sheet closes and the focus is back on the button that opened the menu.
  await opener.click();
  await menu.getByRole("button", { name: "Rename" }).click();
  await sheet.getByLabel("Title").fill("Rate limits for the public API");
  await page.keyboard.press("Enter");
  await expect(sheet).toHaveCount(0);
  await expect(page.locator('[data-slot="screen-header"]')).toContainText("Rate limits for the public API");
  expect((await mock.log()).filter((r) => r.method === "PATCH").map((r) => [r.path, r.body])).toEqual([[`/v1/sessions/${S_DEMO}`, { title: "Rate limits for the public API" }]]);
  await expect(opener).toBeFocused();
}

// The conversation itself: its messages, a reply while it is written, and the line that says what the agent does.

/** The demo session: Markdown messages, steps, the permission card, the working line and the prompt box. */
export async function chatContent(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(mine(page)).toHaveText([/^Add rate limiting to the public API/, "Run them, and commit if they pass."]);
  // The chat opens at its newest message and keeps showing it when the prompt box grows and takes room.
  await expect(permission(page)).toBeVisible();
  await expect.poll(() => toBottom(page)).toBe(0);
  const before = (await box(page).boundingBox())!.height;
  await box(page).fill("one\ntwo\nthree\nfour\nfive\nsix");
  expect((await box(page).boundingBox())!.height).toBeGreaterThan(before + 80);
  await expect.poll(() => toBottom(page)).toBe(0);
  await box(page).fill("");
  // Markdown: a numbered list, a code block with its language and colours, and a table.
  await expect(replies(page)).toHaveCount(3);
  await expect(replies(page).nth(0).locator("ol > li")).toHaveCount(4);
  const code = replies(page).nth(1).locator('[data-slot="code-block"]');
  await expect(code.locator("pre.md-code")).toContainText("func (b *bucket) take");
  await expect(code.locator(".code-word")).toHaveText("go");
  await expect(code.locator(".hl-k").first()).toHaveText("func");
  await expect(replies(page).nth(1).locator("table")).toContainText("Retry-After: 1");
  // What the agent did is one line each; the call that asks stands on its card alone.
  const tools = messages(page).locator('[data-slot="tool-row"]');
  await expect(tools).toHaveCount(2);
  await expect(tools.nth(0).locator("summary")).toHaveText("Read auth.go");
  await expect(tools.nth(1).locator("summary")).toContainText("Wrote ratelimit.go");
  // A line opens to the file by its whole path, and to what came back.
  await expect(tools.nth(0).getByText("func keyOf")).toHaveCount(0);
  await tools.nth(0).locator("summary").click();
  await expect(tools.nth(0).getByText("func keyOf")).toBeVisible();
  await expect(tools.nth(0).getByRole("link", { name: /gateway\/middleware\/auth\.go$/ })).toBeVisible();
  // The open permission, and in the prompt box what the agent is doing now.
  await expect(permission(page)).toContainText("go test ./gateway/...");
  await expect(permission(page).getByRole("button")).toHaveText(["Yes", "No", "Yes, and don't ask again for go test commands"]);
  await expect(workingLine(page)).toHaveText("Claude is waiting for you");
  await expect(box(page)).toBeVisible();
  // An answer goes through the existing flow; the turn ends and the line goes away.
  await permission(page).getByRole("button", { name: "Yes", exact: true }).click();
  await expect(permission(page)).toContainText("Answer: Yes");
  const sent = (await mock.log()).filter((r) => r.method === "POST" && r.path.startsWith(`/v1/sessions/${S_DEMO}/permissions/`));
  expect(sent.map((r) => r.body)).toEqual([{ outcome: { outcome: "selected", optionId: "allow-once" } }]);
  await replyHasEnded(page);
  // The command that was allowed is a line of its own now, after the answer.
  await expect(tools).toHaveCount(3);
  await expect(tools.nth(2).locator("summary")).toContainText("Ran go test ./gateway/...");
}

/** Code is copied as it is, whatever its colours are, and the button says so. */
export async function copiesCode(page: Page, mock: MockClient): Promise<void> {
  // What a page puts on the clipboard, on every browser alike.
  await page.addInitScript(() => {
    const copied: string[] = [];
    Object.defineProperty(window, "__copied", { value: copied });
    Object.defineProperty(navigator, "clipboard", { value: { writeText: async (text: string) => void copied.push(text) } });
  });
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  const code = replies(page).nth(1).locator('[data-slot="code-block"]');
  await expect(code.locator(".hl-k").first()).toBeVisible();
  const copy = code.getByRole("button", { name: "Copy the code" });
  await copy.click();
  await expect(code.getByRole("button", { name: "Copied" })).toBeVisible();
  expect(await page.evaluate(() => (window as unknown as { __copied: string[] }).__copied)).toEqual([await code.locator("pre code").textContent()]);
  await expect(copy).toBeVisible();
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
  await box(page).fill("Add a burst test");
  await send(page).click();
  const final = "Done: Add a burst test. I updated one file and ran the tests.";
  await expect(messages(page).locator('[data-slot="msg-assistant"]:not([data-live])').last()).toHaveText(final);
  await expect(page.locator('[data-live="true"]')).toHaveCount(0);
  await replyHasEnded(page);
  await expect(page.getByRole("button", { name: "Stop the reply" })).toBeHidden();
  const seen = await page.evaluate(() => (window as unknown as { __seen: { live: string[]; working: string[] } }).__seen);
  // The text grew piece by piece: several states, each the start of the reply and longer than the one before.
  expect(seen.live.length).toBeGreaterThanOrEqual(3);
  for (const [i, text] of seen.live.entries()) {
    expect(final.startsWith(text), `live text ${JSON.stringify(text)}`).toBe(true);
    if (i > 0) expect(text.length).toBeGreaterThan(seen.live[i - 1]!.length);
  }
  // Meanwhile the line in the prompt box said so.
  expect(seen.working).toContain("Claude is writing");
}

const REPLY = `Found it. The discount was taken off **twice**, once in the cart and once at checkout.

1. The cart shows the right price, so nobody noticed
2. The receipt is wrong by the discount

\`\`\`ts
export function toPay(cart: Cart): number {
  return cart.total;
}
\`\`\`

${["The cart takes it off", "Then the checkout takes it off", "Then the receipt takes the same discount off", "Then the mail to the customer says the sum of the receipt", "Then the books of the month have a sum that nobody has ever paid", "Then somebody has to look for a day why the bank and the books do not agree"].map((line) => `- ${line} again.`).join("\n")}

I'll change \`checkout.ts\` and run the test again.`;

/**
 * The reply never jumps, in a short session and in one that is longer than the window: from its first piece to its
 * record and past the end of its turn it is one element, no line of it ever goes down, and once it is written nothing
 * moves at all, no word from one line to the next either.
 */
export async function theReplyNeverJumps(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, chat(SCENE.checkout));
  await expect(page.getByText("The checkout has three steps")).toBeVisible();
  await oneReplyNeverJumps(page, mock, SCENE.checkout);
  await leaveApp(page);
  await mock.reset();
  await openSignedIn(page, mock, chat(S_LONG));
  await expect(page.getByText("Step 450 of the long refactor.")).toBeVisible();
  await oneReplyNeverJumps(page, mock, S_LONG);
}

async function oneReplyNeverJumps(page: Page, mock: MockClient, sessionId: string): Promise<void> {
  interface Frame {
    /** Where the first line of the reply stands. */
    top: number;
    /** It is still the element it was. */
    same: boolean;
    live: boolean;
    letters: number;
    working: boolean;
    /** Each paragraph: its words, and how long each of its lines is. */
    lines: Array<{ words: string; lines: string }>;
  }
  await page.evaluate(() => {
    const seen: Frame[] = [];
    const linesOf = (el: Element) =>
      [...el.querySelectorAll("p")].map((p) => {
        const words = document.createRange();
        words.selectNodeContents(p);
        return { words: p.textContent!, lines: [...words.getClientRects()].map((r) => Math.round(r.width)).join(" ") };
      });
    (window as unknown as { __frames: typeof seen }).__frames = seen;
    let first: Element | null = null;
    const look = () => {
      const list = document.querySelectorAll('[data-slot="msg-assistant"]');
      const last = list[list.length - 1];
      if (first || last?.getAttribute("data-live") === "true") {
        first ??= last!;
        const p = last!.querySelector("p");
        if (p) seen.push({ top: p.getBoundingClientRect().top, same: last === first, live: last!.hasAttribute("data-live"), letters: last!.textContent!.length, working: document.querySelector('[data-slot="working-line"] .state-words') !== null, lines: linesOf(last!) });
      }
      requestAnimationFrame(look);
    };
    requestAnimationFrame(look);
  });
  await listensTo(mock, sessionId);
  await mock.stream(sessionId, REPLY, 40);
  await expect(replies(page).last()).toContainText("run the test again.", { timeout: 15_000 });
  await replyHasEnded(page);
  await page.waitForTimeout(900);
  const frames = await page.evaluate(() => (window as unknown as { __frames: Frame[] }).__frames);
  expect(frames.length).toBeGreaterThan(20);
  expect(frames.every((f) => f.same), "one element").toBe(true);
  expect(frames.some((f) => f.live) && !frames.at(-1)!.live, "written, then done").toBe(true);
  // The words come out a few at a time, not in pieces.
  const grown = frames.slice(1).map((f, i) => f.letters - frames[i]!.letters);
  expect(Math.max(...grown)).toBeLessThan(60);
  // Lines come in under it, so it can only go up, and never by more than two lines at once. That holds when the turn
  // ends and its line in the box goes: the room it leaves stays empty.
  for (let i = 1; i < frames.length; i++) {
    const step = frames[i]!.top - frames[i - 1]!.top;
    expect(step, `frame ${i} of ${frames.length}: down`).toBeLessThanOrEqual(0.6);
    expect(step, `frame ${i} of ${frames.length}: a jump`).toBeGreaterThan(-60);
  }
  expect(frames.some((f) => f.working) && !frames.at(-1)!.working).toBe(true);
  // Once the last word is there and its line has come in, nothing moves any more.
  const written = frames.findIndex((f) => f.letters === frames.at(-1)!.letters);
  const rest = frames.slice(written).map((f) => Math.round(f.top));
  expect(new Set(rest.slice(Math.min(30, rest.length - 5))).size, "nothing moves after the end").toBe(1);
  // The lines keep their breaks as well: a paragraph that has all its words does not break anew, not when the next one
  // begins and not when the reply has ended.
  for (let i = 1; i < frames.length; i++) {
    for (const [n, was] of frames[i - 1]!.lines.entries()) {
      const now = frames[i]!.lines[n];
      if (now?.words === was.words) expect(now.lines, `frame ${i} of ${frames.length}: the lines of "${was.words}"`).toBe(was.lines);
    }
  }
}

/** The working line says what the agent does: thinking, a tool with its title, writing, waiting for the owner. */
export async function workingStates(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, chat(S_LONG));
  await expect(page.getByText("Step 450 of the long refactor.")).toBeVisible();
  await expect(workingLine(page)).toHaveText("");
  await mock.patchSession(S_LONG, { state: "running", currentTurn: { turnId: "trn_working", startedAt: Date.now(), promptId: null } });
  await expect(workingLine(page)).toHaveText("Claude is thinking");
  // The gold line under it goes along while it works, and how long it has worked stands beside it.
  await expect(workingLine(page).locator(".making[data-open]")).toBeVisible();
  await expect(page.locator(".state-time")).toHaveText(/^\d+ s$/);
  await mock.ephemeral(S_LONG, [{ n: 1, ts: Date.now(), update: { sessionUpdate: "tool_call", toolCallId: "toolu_working", title: "Run go vet ./...", kind: "execute", status: "in_progress" } }]);
  await expect(workingLine(page)).toHaveText("Claude is running a tool: Run go vet ./...");
  await expect(page.locator(".state-place")).toHaveText("cloud");
  await mock.ephemeral(S_LONG, [{ n: 2, ts: Date.now(), update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text: "All clean." }, messageId: "msg_working" } }]);
  await expect(workingLine(page)).toHaveText("Claude is writing");
  await mock.patchSession(S_LONG, { state: "awaiting_permission" });
  await expect(workingLine(page)).toHaveText("Claude is waiting for you");
  await expect(workingLine(page).locator(".making[data-open]")).toHaveCount(0);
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
  await replyHasEnded(page);
}

// The prompt box.

/** A prompt is a message the moment it is sent; the box says after a moment what is being waited for. */
export async function aPromptShowsAtOnce(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, chat(SCENE.checkout));
  await expect(page.getByText("The checkout has three steps")).toBeVisible();
  await mock.delay(3200, { method: "POST", path: `/v1/sessions/${SCENE.checkout}/prompt` });
  await box(page).fill("Write that down for the team");
  await send(page).click();
  // At once, long before the hub has answered.
  await expect(mine(page).last()).toHaveText("Write that down for the team", { timeout: 400 });
  await expect(box(page)).toHaveValue("");
  await mine(page).last().evaluate((el) => void ((el as Element & { __sent?: boolean }).__sent = true));
  // The hub does not have it yet: no machine is waited for.
  await expect(workingLine(page)).toHaveText("Reaching your hub…", { timeout: 4000 });
  await expect(page.getByText("Done: Write that down for the team.")).toBeVisible({ timeout: 10_000 });
  // It is the very element it was when the record came.
  expect(await mine(page).last().evaluate((el) => (el as Element & { __sent?: boolean }).__sent === true)).toBe(true);
  await expect(mine(page)).toHaveCount(2);
}

/**
 * After a pause its machine starts the agent anew for a prompt, and the hub has the prompt in its queue and calls the state a
 * move (modes.md §5.2). Nothing moves: the message stays where it was sent, and its machine is named as before.
 */
export async function aPromptAfterAPause(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await mock.startsAgain(3600);
  await openSignedIn(page, mock, chat(SCENE.checkout));
  await expect(page.getByText("The checkout has three steps")).toBeVisible();
  await box(page).fill("Write that down for the team");
  await send(page).click();
  const said = mine(page).last();
  await expect(said).toHaveText("Write that down for the team");
  await said.evaluate((el) => void ((el as Element & { __sent?: boolean }).__sent = true));
  // Everything the box and the bar say from here to the answer. The hub changes its word three times meanwhile.
  await page.evaluate(() => {
    const seen = ((window as unknown as { __said: string[] }).__said = []) as string[];
    const note = () => {
      for (const el of document.querySelectorAll('[data-slot="session-banner"], [data-slot="queue-item"], [data-slot="working-line"], [data-chip="machine"], [data-pick="machine-pick"]')) {
        const text = el.textContent!.trim();
        if (text && !seen.includes(text)) seen.push(text);
      }
    };
    note();
    new MutationObserver(note).observe(document.querySelector('[data-slot="session-screen"]')!, { childList: true, subtree: true, characterData: true });
  });
  await expect(workingLine(page)).toHaveText("Waiting for build-box…", { timeout: 4000 });
  await expect(page.locator('[data-slot="queue-item"]')).toHaveCount(0);
  await expect(page.getByText("Done: Write that down for the team.")).toBeVisible({ timeout: 10_000 });
  const heard = await page.evaluate(() => (window as unknown as { __said: string[] }).__said);
  expect(heard).toContain("Machinebuild-box");
  expect(heard.filter((x) => /Mov|Write that down|MacBook/.test(x))).toEqual([]);
  expect(await mine(page).last().evaluate((el) => (el as Element & { __sent?: boolean }).__sent === true)).toBe(true);
  await expect(mine(page)).toHaveCount(2);
  // Home says of it what it says of every session that works.
  await expect(page.getByRole("button", { name: "Stop the reply" })).toBeHidden();
  await mock.startsAgain(6000);
  await box(page).fill("Now the tests");
  await send(page).click();
  await expect(mine(page).last()).toHaveText("Now the tests");
  await page.goto("/#/");
  await expect(page.locator(`[data-slot="going-row"][data-session="${SCENE.checkout}"] [data-slot="row-now"]`)).toHaveText("Working", { timeout: 4000 });
}

/** One that did not leave says why, and goes again under the same key; its words can be taken back. */
export async function aPromptThatDidNotLeave(page: Page, mock: MockClient): Promise<void> {
  const prompts = async () => (await mock.log()).filter((r) => r.path === `/v1/sessions/${S_LONG}/prompt`).map((r) => (r.body as { idempotencyKey: string }).idempotencyKey);
  await mock.fail({ method: "POST", path: `/v1/sessions/${S_LONG}/prompt`, status: 409, code: "queue_full", details: { limit: 20 }, times: 2 });
  await openSignedIn(page, mock, chat(S_LONG));
  await box(page).fill("Tidy up");
  await send(page).click();
  const lost = page.locator('[data-slot="not-sent"]');
  await expect(lost).toContainText("Not sent. The queue is full (20 messages).");
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(lost.locator("p, b, button"), `${scheme} not sent`);
  }
  await lost.getByRole("button", { name: "Edit" }).click();
  await expect(lost).toHaveCount(0);
  await expect(box(page)).toHaveValue("Tidy up");
  await expect(mine(page).filter({ hasText: "Tidy up" })).toHaveCount(0);
  await send(page).click();
  await expect(lost).toBeVisible();
  await lost.getByRole("button", { name: "Try again" }).click();
  await expect(page.getByText("Done: Tidy up.")).toBeVisible();
  const keys = await prompts();
  expect(keys).toHaveLength(3);
  expect(keys[2]).toBe(keys[1]);
  expect(keys[1]).not.toBe(keys[0]);
}

/** While a reply runs, a prompt waits over the words: it can go now, be taken back, or be taken out. */
export async function queuedPrompts(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(permission(page)).toBeVisible();
  const queue = page.getByLabel("Queued prompts");
  const rows = queue.locator('[data-slot="queue-item"]');
  // Nothing is typed: Stop stands in the place of Send. With words both are there.
  const stop = page.getByRole("button", { name: "Stop the reply" });
  await expect(stop).toBeVisible();
  await box(page).fill("Then write the release notes");
  await expect.poll(async () => (await stop.boundingBox())!.x + 40 <= (await send(page).boundingBox())!.x).toBe(true);
  await send(page).click();
  await expect(rows).toHaveText([/^Then write the release notes/]);
  await box(page).fill("And bump the version");
  await send(page).click();
  await expect(rows).toHaveCount(2);
  await expect(queue.getByRole("button", { name: "Send now" })).toHaveCount(1);
  for (const button of await queue.getByRole("button").all()) {
    const hit = await button.evaluate((el) => el.getBoundingClientRect().height + 2 * Math.max(0, -(parseFloat(getComputedStyle(el, "::after").top) || 0)));
    expect(hit).toBeGreaterThanOrEqual(43);
  }
  // Taken back: its words stand over what is typed since.
  await box(page).fill("typed since");
  await rows.nth(1).getByRole("button", { name: "Edit" }).click();
  await expect(rows).toHaveCount(1);
  await expect(box(page)).toHaveValue("And bump the version\n\ntyped since");
  await expect(box(page)).toBeFocused();
  // Send now ends the reply; the hub runs the next prompt after it.
  await queue.getByRole("button", { name: "Send now" }).click();
  await expect(page.getByText("Done: Then write the release notes.")).toBeVisible({ timeout: 10_000 });
  expect((await mock.log()).filter((r) => r.path === `/v1/sessions/${S_DEMO}/cancel`)).toHaveLength(1);
  await expect(queue).toHaveCount(0);
}

/**
 * A message that waited starts in the moment the reply before it ends, seconds before the hub has the records of that one.
 * In no frame is that reply gone, or below the message.
 */
export async function theReplyStaysAboveWhatWaited(page: Page, mock: MockClient): Promise<void> {
  await mock.lateRecords(3500);
  await openSignedIn(page, mock, chat(S_LONG));
  await expect(page.getByText("Step 450 of the long refactor.")).toBeVisible();
  await box(page).fill("The first of two");
  await send(page).click();
  await expect(replies(page).last()).toContainText("Done: The first of two.");
  await messages(page).evaluate((list) => {
    const seen = { frames: 0, waited: 0, wrong: [] as string[] };
    const look = () => {
      const all = [...list.querySelectorAll('[data-slot="msg-user"], [data-slot="msg-assistant"]')].map((el) => el.textContent ?? "");
      const reply = all.findIndex((text) => text.startsWith("Done: The first of two."));
      const next = all.indexOf("And the second");
      seen.frames++;
      if (next >= 0) seen.waited++;
      if (reply < 0 || (next >= 0 && next < reply)) seen.wrong.push(all.slice(-3).join(" | "));
      requestAnimationFrame(look);
    };
    look();
    (window as unknown as { __order: typeof seen }).__order = seen;
  });
  await box(page).fill("And the second");
  await send(page).click();
  await expect(replies(page).last()).toContainText("Done: And the second. I updated one file and ran the tests.", { timeout: 10_000 });
  // The first record is there now, and what the page kept of the reply is gone: one of it stays.
  await page.waitForTimeout(4500);
  const seen = await page.evaluate(() => (window as unknown as { __order: { frames: number; waited: number; wrong: string[] } }).__order);
  expect(seen.wrong).toEqual([]);
  expect(seen.waited).toBeGreaterThan(20);
  await expect(messages(page).getByText("Done: The first of two.")).toHaveCount(1);
}

/**
 * Two quick taps on Send are one prompt, and end no reply. The first one empties the box, and Stop comes over Send: for a
 * moment it takes no tap, and the words keep the focus. Then it is there for who wants it.
 */
export async function twoTapsOnSend(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  const stop = page.getByRole("button", { name: "Stop the reply" });
  const asked = async (what: string) => (await mock.log()).filter((r) => r.method === "POST" && r.path === `/v1/sessions/${S_DEMO}/${what}`).length;
  await expect(stop).toBeVisible();
  await box(page).fill("And bump the version");
  // What a second tap at the place of the first would meet, in each frame of the 350 ms after it.
  const meets = send(page).evaluate(
    (el) =>
      new Promise<string[]>((done) => {
        const { x, y, width, height } = el.getBoundingClientRect();
        const met = new Set<string>();
        const look = (since: number) => {
          if (performance.now() - since > 350) return done([...met]);
          met.add(document.elementFromPoint(x + width / 2, y + height / 2)?.closest("button")?.getAttribute("aria-label") ?? "no button");
          requestAnimationFrame(() => look(since));
        };
        el.addEventListener("click", () => requestAnimationFrame(() => look(performance.now())), { once: true });
      }),
  );
  await send(page).click();
  expect(await meets).toEqual(["no button"]);
  await expect(box(page)).toHaveValue("");
  await expect(box(page)).toBeFocused();
  expect([await asked("prompt"), await asked("cancel")]).toEqual([1, 0]);
  await stop.click();
  await expect.poll(() => asked("cancel")).toBe(1);
}

/** A picture of so many pixels, as a file a browser made. */
export async function pngOf(page: Page, width: number, height: number): Promise<Buffer> {
  const bytes = await page.evaluate(
    async ([w, h]) => {
      const c = Object.assign(document.createElement("canvas"), { width: w, height: h });
      const to = c.getContext("2d")!;
      const sky = to.createLinearGradient(0, 0, w!, h!);
      sky.addColorStop(0, "#7b5ce6");
      sky.addColorStop(1, "#f2c14e");
      to.fillStyle = sky;
      to.fillRect(0, 0, w!, h!);
      const blob = await new Promise<Blob>((done) => c.toBlob((b) => done(b!), "image/png"));
      return [...new Uint8Array(await blob.arrayBuffer())];
    },
    [width, height] as const,
  );
  return Buffer.from(bytes);
}

/**
 * Photos and files go with a prompt: a large photo is made as large as Claude reads it, a file gets a free name in the
 * session's folder, and the message shows both. What was chosen can be taken out again.
 */
export async function photosAndFiles(page: Page, mock: MockClient): Promise<void> {
  // What the page sends as a picture, to look at its size.
  await page.addInitScript(() => {
    const sent: Blob[] = [];
    Object.defineProperty(window, "__sent", { value: sent });
    const real = window.fetch.bind(window);
    window.fetch = (input, init) => {
      if (init?.method === "PUT" && String(input).startsWith("/v1/blobs/") && init.body instanceof Blob && init.body.type.startsWith("image/")) sent.push(init.body);
      return real(input, init);
    };
  });
  await mock.home("busy");
  await openSignedIn(page, mock, chat(SCENE.checkout));
  await expect(page.getByText("The checkout has three steps")).toBeVisible();
  const input = page.locator('[data-slot="attach-input"]');
  await input.setInputFiles([
    { name: "receipt.png", mimeType: "image/png", buffer: await pngOf(page, 3200, 1600) },
    { name: "README.md", mimeType: "text/markdown", buffer: Buffer.from("# Orders of May\n") },
    { name: "wrong.txt", mimeType: "text/plain", buffer: Buffer.from("x") },
  ]);
  const chips = page.locator('[data-slot="attached"]');
  await expect(chips).toHaveCount(3);
  await expect(chips.nth(0).locator("img")).toHaveAttribute("alt", "receipt.png");
  await page.getByRole("button", { name: "Take out wrong.txt" }).click();
  await expect(chips).toHaveCount(2);
  await expect(page.locator('[data-slot="attached"][data-state="ready"]')).toHaveCount(2);
  // Nothing is in the folder before the prompt leaves.
  expect((await mock.log()).filter((r) => r.path.endsWith("/commit"))).toEqual([]);
  await box(page).fill("The sum on this receipt is wrong.");
  await fitsTheWindow(page);
  await send(page).click();
  await expect(chips).toHaveCount(0);
  await expect(page.getByText("Done: The sum on this receipt is wrong.")).toBeVisible({ timeout: 10_000 });
  // One message with the picture, the file and the words; the line that names the file is not among them.
  const message = mine(page).last();
  await expect(message.locator(".you-words")).toHaveText("The sum on this receipt is wrong.");
  await expect(message.getByRole("link", { name: "README (2).md" })).toHaveAttribute("href", /doc=.*shop%2FREADME%20\(2\)\.md|doc=.*shop%2FREADME\+?%20?.*2/);
  await expect.poll(() => message.locator("img").evaluate((i: HTMLImageElement) => [i.complete, i.naturalWidth > 0])).toEqual([true, true]);
  const log = await mock.log();
  const [commit] = log.filter((r) => r.path.endsWith("/commit")).slice(-1);
  expect((commit!.body as { changes: Array<{ path: string; base: unknown }> }).changes.map((c) => [c.path, c.base])).toEqual([["shop/README (2).md", { absent: true }]]);
  const content = (log.filter((r) => r.path.endsWith("/prompt")).at(-1)!.body as { content: Array<Record<string, string>> }).content;
  expect(content.map((c) => c.type)).toEqual(["image", "text"]);
  expect(content[0]).toMatchObject({ data: "", uri: expect.stringMatching(/^lunafold-blob:[0-9a-f]{64}$/) as unknown });
  expect(content[1]!.text).toBe('The sum on this receipt is wrong.\n\n@"README (2).md"');
  // The hub got a photo of at most 2,576 pixels on its long side.
  const sizes = await page.evaluate(async () => {
    const all = await Promise.all((window as unknown as { __sent: Blob[] }).__sent.map((b) => createImageBitmap(b)));
    return all.map((b) => [b.width, b.height]);
  });
  expect(sizes).toEqual([[2576, 1288]]);
  // A tap shows it as large as the window; Escape puts it away.
  await message.getByRole("button", { name: /Show it larger/ }).click();
  const whole = page.locator('[data-slot="picture-whole"]');
  await expect(whole.locator("img")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(whole).toHaveCount(0);
}

/** A picture in the clipboard goes with the prompt, and words that are pasted stay words. */
export async function pastedPicture(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, chat(SCENE.checkout));
  await expect(page.getByText("The checkout has three steps")).toBeVisible();
  const png = [...(await pngOf(page, 60, 40))];
  const paste = (withWords: boolean) =>
    box(page).evaluate(
      (el, [bytes, words]) => {
        const data = new DataTransfer();
        data.items.add(new File([new Uint8Array(bytes as number[])], "image.png", { type: "image/png" }));
        if (words) data.setData("text/plain", "copied words");
        el.dispatchEvent(new ClipboardEvent("paste", { clipboardData: data, bubbles: true, cancelable: true }));
      },
      [png, withWords] as const,
    );
  await paste(true);
  await expect(page.locator('[data-slot="attached"]')).toHaveCount(0);
  await paste(false);
  await expect(page.locator('[data-slot="attached"][data-state="ready"]')).toHaveCount(1);
  // A picture alone is a message too.
  await send(page).click();
  await expect(mine(page).last().locator("img")).toBeVisible();
  await expect(mine(page).last().locator(".you-words")).toHaveCount(0);
}

/** "/" lists what the agent can do, "@" the files of the session's folder, one folder at a time; the text keeps the focus. */
export async function commandsAndFiles(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(permission(page)).toBeVisible();
  const text = box(page);
  await text.click();
  await page.keyboard.type("/");
  const commands = page.getByRole("listbox", { name: "Commands" });
  await expect(commands.getByRole("option")).toHaveText([/^\/review/, /^\/compact/, /^\/init/]);
  await expect(commands.getByRole("option").first()).toHaveAttribute("aria-selected", "true");
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(commands.locator('[role="option"] > span'), `${scheme} commands`);
  }
  await fitsTheWindow(page);
  await page.keyboard.press("ArrowDown");
  await expect(text).toHaveAttribute("aria-activedescendant", (await commands.getByRole("option").nth(1).getAttribute("id"))!);
  await page.keyboard.press("Enter");
  await expect(text).toHaveValue("/compact ");
  await expect(commands).toHaveCount(0);
  await expect(text).toBeFocused();
  // Files: a folder opens in the list, a file closes it. Escape puts the list away and leaves the words.
  await text.fill("");
  await page.keyboard.type("Compare @");
  const files = page.getByRole("listbox", { name: "Files" });
  await expect(files.getByRole("option")).toHaveText(["docs/", "gateway/"]);
  await page.keyboard.type("doc");
  await expect(files.getByRole("option")).toHaveText(["docs/"]);
  await page.keyboard.press("Tab");
  await expect(text).toHaveValue("Compare @docs/");
  await files.getByRole("option", { name: "rate-limits.md" }).click();
  await expect(text).toHaveValue("Compare @docs/rate-limits.md ");
  await expect(files).toHaveCount(0);
  await page.keyboard.type("with @gate");
  await expect(files.getByRole("option")).toHaveText(["gateway/"]);
  await page.keyboard.press("Escape");
  await expect(files).toHaveCount(0);
  await expect(text).toHaveValue("Compare @docs/rate-limits.md with @gate");
  // A name that is not in this folder is looked for one folder down, and the list says where it is.
  await text.fill("");
  await page.keyboard.type("Compare @rate");
  await expect(files.getByRole("option")).toHaveText([/^rate-limits\.md\s*in docs$/]);
  await page.keyboard.press("Enter");
  await expect(text).toHaveValue("Compare @docs/rate-limits.md ");
  // Nothing to choose from is a sentence, which a screen reader says, and no empty list.
  await page.keyboard.type("and @nowhere");
  await expect(page.getByRole("status").filter({ hasText: "No file has that name here or one folder down." })).toBeVisible();
  await expect(files).toHaveCount(0);
  await text.fill("");
  await page.keyboard.type("/nothing");
  await expect(page.getByRole("status").filter({ hasText: "No command has that name." })).toBeVisible();
  await expect(commands).toHaveCount(0);
}

/** A move is one tap on another machine in the bar; a reply that runs ends first, and one more tap cuts it. */
export async function movesWithOneTap(page: Page, mock: MockClient): Promise<void> {
  const calls = async () => (await mock.log()).filter((r) => r.method === "POST" && r.path === `/v1/sessions/${S_MAIN}/run-on`).map((r) => r.body);
  await mock.patchDevice("laptop", { presence: "online" });
  await openSignedIn(page, mock, chat(S_MAIN));
  await expect(permission(page)).toContainText("Run go test ./...");
  const bar = page.locator('[data-slot="session-bar"]');
  const banner = page.locator('[data-slot="composer"] [data-slot="session-banner"]');
  // Where it runs is in the bar, and nothing over the box says it again.
  await expect(bar).toContainText("cloud");
  await expect(banner).toHaveCount(0);
  await bar.getByRole("button", { name: /^Machine/ }).click();
  await page.locator('[data-slot="machine-option"]', { hasText: "Studio MacBook" }).click();
  await expect(banner).toContainText("Moves to Studio MacBook when this reply ends.");
  await expect(page.getByRole("alertdialog")).toHaveCount(0);
  expect(await calls()).toEqual([{ deviceId: await idOf(page, "Studio MacBook"), when: "turn_end" }]);
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(banner.locator("p, button"), `${scheme} banner`);
  }
}

/**
 * A model is named with its version, and every name in the bar stands whole at every width. On a phone the agent and its
 * model share a field and take the room that the machine's name leaves; a name that is longer still takes a second line.
 */
export async function namesStandWhole(page: Page, mock: MockClient, widths: readonly number[]): Promise<void> {
  const phone = widths[0]! < 768;
  const says = (agent: string, machine: string, model: string | null) => (phone ? [model ? `${agent} ${model}` : agent, machine] : [agent, machine, model ?? "Default"]);
  const runsWith = (name: string) => ({ configOptions: [{ id: "model", name: "Model", category: "model", type: "select", currentValue: "now", options: [{ value: "now", name }] }] });
  await mock.picture();
  await openSignedIn(page, mock);
  const bar = page.locator('main [data-slot="session-bar"]');
  const sessions: Array<[id: string, another: string | null, names: string[]]> = [
    [PICTURE.train, null, says("Codex", "gpu-box", "GPT-6.3 Astra")],
    [PICTURE.page, null, says("Claude", "MacBook Air", "Opus 5.6")],
    [PICTURE.data, null, says("OpenCode", "My PC", null)],
    [PICTURE.train, "GPT-5.3 Codex", says("Codex", "gpu-box", "GPT-5.3 Codex")],
    [PICTURE.page, "Opus 5.6 (1M context)", says("Claude", "MacBook Air", "Opus 5.6 (1M context)")],
  ];
  for (const [id, another, names] of sessions) {
    if (another) await mock.patchSession(id, runsWith(another));
    await page.goto(chat(id));
    await expect(bar.locator('[data-slot="field-value"] > :not([data-gone])')).toHaveText(names);
    for (const width of widths) {
      await drawnAt(page, { width });
      const at = `${names.join(", ")} at ${width}`;
      expect(await cutNames(bar), at).toEqual([]);
      expect(await bar.evaluate((el) => Math.max(...[...el.children].map((f) => f.getBoundingClientRect().right)) - el.getBoundingClientRect().right), at).toBeLessThan(1);
      // The names of today stand in one line, from the usual narrow phone on.
      if (width >= 360 && !another?.includes("(")) expect(await height(bar), at).toBe(56);
    }
  }
}

/** The mode picker of a session: shown only when the router offers the change. */
export async function modePicker(page: Page, mock: MockClient): Promise<void> {
  // Today's router offers no route: the prompt box names the mode and changes nothing.
  await openSignedIn(page, mock, chat(S_MAIN));
  await expect(permission(page)).toBeVisible();
  await expect(picker(page)).toHaveCount(0);
  await expect(page.locator('[data-slot="mode-label"]')).toContainText("Ask me");
  // A router that offers it marks the session.
  await mock.patchSession(S_MAIN, { canSetAgentMode: true });
  await expect(picker(page)).toHaveAccessibleName("Mode: Ask me. Change mode");
  await picker(page).click();
  const list = modeList(page);
  await expect(list.locator('[data-slot="mode-option"]')).toHaveText([/^Ask me/, /^Accept edits/, /^Plan/, /^Auto mode/, /^Bypass permissions/]);
  await expect(modeRow(page, "Ask me")).toHaveAttribute("aria-pressed", "true");
  // The wording promises no silence: other commands still ask.
  await expect(modeRow(page, "Accept edits")).toContainText("Approves edits and simple file commands. Other commands still ask you.");
  await expect(list).toContainText("Claude can still ask you a question of its own.");
  await expect(list).not.toContainText(/never|will not|won't/i);
  await modeRow(page, "Accept edits").click();
  await expect(picker(page)).toHaveAccessibleName("Mode: Accept edits. Change mode");
  const sent = (await mock.log()).filter((r) => r.method === "POST" && r.path === `/v1/sessions/${S_MAIN}/agent-mode`);
  expect(sent.map((r) => r.body)).toEqual([{ agentModeId: "acceptEdits" }]);
  expect(sent[0]!.csrf).toBe("1");
  // The runner's report of the new mode is part of the history.
  await expect(messages(page)).toContainText("Mode: Accept edits");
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

export const picker = (page: Page) => page.locator('[data-slot="mode-picker"]');
/** The list of the modes: a sheet on a phone, a popover from 768 px. New session and the settings have the same one. */
export const modeList = (page: Page) => page.getByRole("dialog", { name: "Permission mode" });
/** A mode's row, which begins with its name. */
export const modeRow = (page: Page, name: string) => modeList(page).locator('[data-slot="mode-option"]').filter({ hasText: new RegExp(`^${name}`) });
const toastWith = (page: Page, text: string) => page.locator('[data-slot="toast"]').filter({ hasText: text });
const modeCalls = async (mock: MockClient, id: string) => (await mock.log()).filter((r) => r.method === "POST" && r.path === `/v1/sessions/${id}/agent-mode`).map((r) => r.body);

/** Opens the picker's list and picks a mode by its name. */
export async function pickMode(page: Page, name: string): Promise<void> {
  // A tap while a closing list still fades out is the list's own outside tap.
  await expect(modeList(page)).toHaveCount(0);
  await picker(page).click();
  await settled(modeList(page));
  await modeRow(page, name).click();
  await expect(modeList(page)).toHaveCount(0);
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
 * ring, its list reads in both themes and fits the window.
 */
export async function modeOnItsMachine(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  const mode = picker(page);
  await expect(mode).toHaveAccessibleName("Mode: Accept edits. Change mode");
  await inTheNewLook(mode);
  // Under the words of the prompt there is room for its name, at every width.
  await expect(mode).toHaveText("Accept edits");
  expect((await mode.boundingBox())!.height).toBeGreaterThanOrEqual(44);
  // The keyboard reaches it after the button for photos and files and opens its list; Escape gives the focus back.
  await page.getByRole("button", { name: "Add a photo or a file" }).focus();
  await page.keyboard.press(tabKey(browserName));
  await expect(mode).toBeFocused();
  expect(await css(mode, "box-shadow"), "focus ring").not.toBe("none");
  await page.keyboard.press("Enter");
  const list = modeList(page);
  await settled(list);
  await expect(modeRow(page, "Accept edits")).toHaveAttribute("aria-pressed", "true");
  await fitsTheWindow(page);
  expect((await list.boundingBox())!.x).toBeGreaterThanOrEqual(0);
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(list.locator('h2, [data-slot="mode-option"] span:not(:has(span)), p'), `${scheme} text of the modes`);
  }
  await page.keyboard.press("Escape");
  await expect(list).toHaveCount(0);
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
  await settled(modeList(page));
  await expect(modeList(page)).toContainText(`On your computer, Accept edits asks for ${await unlockOf(page)} too.`);
  await modeRow(page, "Accept edits").click();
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
  await expect(toastWith(page, "This session does not have this mode.")).toBeVisible();
  await expect(mode).toHaveAccessibleName("Mode: Accept edits. Change mode");
}

/**
 * The router asks for the step-up by the device that would run the session, not by where the page shows it: a session
 * that never ran under Lunafold is on no machine, and runs next on its laptop (modes.md §1). A mode that approves by
 * itself asks for the passkey there, through the router's 403.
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
  await settled(modeList(page));
  await expect(modeRow(page, "Plan")).toHaveAttribute("aria-pressed", "true");
  await expect(modeList(page).locator('[data-slot="mode-note"]')).toHaveText("Plan applies with the next message.");
  await page.keyboard.press("Escape");
  // The next message takes it before its prompt runs.
  await box(page).fill("Plan the next step");
  await send(page).click();
  await expect(messages(page)).toContainText("Mode: Plan");
  await expect(mode).toHaveAccessibleName("Mode: Plan. Change mode");
}

/** The list marks the chosen mode as every list marks its choice, with one gold disc, in both themes, beside the marks of the modes. */
export async function modeListMarksTheChoice(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await picker(page).click();
  const list = modeList(page);
  await settled(list);
  const rows = list.locator('[data-slot="mode-option"]');
  const disc = list.locator('[data-slot="chosen"]');
  await expect(modeRow(page, "Accept edits")).toHaveAttribute("aria-pressed", "true");
  expect(await rows.evaluateAll((els) => els.filter((el) => el.getAttribute("aria-pressed") === "true").length)).toBe(1);
  await expect(disc).toHaveCount(1);
  await expect(modeRow(page, "Accept edits").locator('[data-slot="chosen"]')).toHaveCount(1);
  expect((await disc.boundingBox())!.width).toBeGreaterThanOrEqual(14);
  // Each mode has its own mark, and only the one in which nothing asks is gold.
  await expect(rows.locator("svg.lucide-shield, svg.lucide-pencil, svg.lucide-list, svg.lucide-shield-check, svg.lucide-zap")).toHaveCount(5);
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    await expect.poll(() => css(disc, "background-color"), { message: `${scheme} disc` }).toBe("rgb(242, 193, 78)");
    await readable(modeRow(page, "Accept edits").locator("span:not(:has(span))"), `${scheme} chosen mode`);
  }
  await page.keyboard.press("Escape");
  await expect(list).toHaveCount(0);
}

/**
 * One thing asks in the chat: the panel of the open permission has a ground of its own, and the owner's bubble is calm.
 * The agent's command on the panel is a box of its own, whose fill differs from the panel's, and all of it reads.
 */
export async function onePanelAsks(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  const card = page.locator('[data-slot="permission-card"] [data-slot="card"]');
  await expect(card).toBeVisible();
  const bubbles = mine(page).locator(".you-words");
  await expect(bubbles).toHaveCount(2);
  const input = card.locator('[data-slot="request-box"]');
  await expect(input).toHaveText("go test ./gateway/...");
  // Every other field the agent sent stands under it, by its name.
  await expect(card.locator('[data-slot="request-rest"]')).toHaveText(/description\s*Run the gateway tests/);
  for (const scheme of SCHEMES) {
    await page.emulateMedia({ colorScheme: scheme });
    for (const shadow of await bubbles.evaluateAll((els) => els.map((el) => getComputedStyle(el).boxShadow))) expect(shadow, scheme).toBe("none");
    await expect.poll(async () => (await css(card, "background-color")) !== (await css(page.locator("body"), "background-color")), { message: scheme }).toBe(true);
    await expect.poll(async () => (await css(input, "background-color")) !== (await css(card, "background-color")), { message: scheme }).toBe(true);
    await readable(card.locator('[data-slot="request-box"], p, h3, button, dt, dd'), `${scheme} permission`);
    await readable(bubbles, `${scheme} your words`);
    await readable(messages(page).locator(".said p, .said li, .said td, .said th, .steps summary, .code-word, .md-code span"), `${scheme} the conversation`);
    await readable(page.locator(".session-name h1, .session-name p"), `${scheme} the head`);
  }
}
