import type { Page } from "@playwright/test";
import { expect, leaveApp, openSignedIn, signInButton, signOut, unlock, UNLOCK, type MockClient } from "./fixtures.ts";
import { homeParts, posts } from "./home-cases.ts";
import { SCENE } from "./mock/home.ts";
import { box, send } from "./session-cases.ts";
import { chat, messages, permission, replyHasEnded, workingLine } from "./shell-cases.ts";

// A tap that arrives, once (src/state/sending.ts): what the owner has sent and what he has answered gets to the hub
// through a tunnel, over a page that was closed and from two tabs, and never twice. sending.spec.ts runs the cases in both
// phone browsers, sending.laptop.spec.ts at 1440x900.

const ANSWERS = `/v1/sessions/${SCENE.search}/permissions/*`;
const PROMPT = `/v1/sessions/${SCENE.checkout}/prompt`;
const MINUTE = 60_000;
/** The page knows that its hub is away, or has it again, after its own waits. */
const AWAY = { timeout: 20_000 };

const mine = (page: Page) => messages(page).locator('[data-slot="msg-user"]');
const rowNow = (page: Page, id: string) => homeParts(page).rowOf(id).locator('[data-slot="row-now"]');
const yes = (page: Page) => homeParts(page).open.getByRole("button", { name: "Yes", exact: true });
const answers = async (mock: MockClient) => (await mock.log()).filter((r) => r.method === "POST" && r.path.startsWith(ANSWERS.slice(0, -1)));
const noToast = (page: Page) => expect(page.locator('[data-slot="toast"]')).toHaveCount(0);

interface Kept {
  id: string;
  at: number;
}

/** What this browser keeps for the hub. */
const kept = (page: Page): Promise<Kept[]> =>
  page.evaluate(
    () =>
      new Promise<Kept[]>((resolve, reject) => {
        const open = indexedDB.open("lunafold-taps", 1);
        open.onupgradeneeded = () => void open.result.createObjectStore("taps", { keyPath: "id" });
        open.onerror = () => reject(open.error);
        open.onsuccess = () => {
          const all = open.result.transaction("taps").objectStore("taps").getAll();
          all.onerror = () => reject(all.error);
          all.onsuccess = () => {
            open.result.close();
            resolve(all.result as Kept[]);
          };
        };
      }),
  );

/** Nothing gets to the hub any more, and the page knows it. */
async function intoTheTunnel(page: Page, mock: MockClient): Promise<void> {
  await mock.offline(true);
  await expect(page.locator('[data-slot="offline-line"]').first()).toBeVisible(AWAY);
}

/** Allow in a tunnel: the card stays and says it, more taps do nothing, and the answer goes by itself when the hub is back. */
export async function allowInATunnel(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  const { open, cards } = homeParts(page);
  await expect(open).toContainText("npm run bench -- search");
  await intoTheTunnel(page, mock);
  await yes(page).click();
  const sending = open.getByRole("button", { name: "Yes, sending", exact: true });
  await expect(sending).toBeVisible();
  // Its words can be read, beside the ring: a button that only turns says nothing of why.
  expect(await sending.evaluate((el) => getComputedStyle(el).webkitTextFillColor)).not.toBe("rgba(0, 0, 0, 0)");
  await expect(open.getByRole("button", { name: "No", exact: true })).toHaveCount(0);
  await expect(rowNow(page, SCENE.search)).toHaveText("Yes, sending");
  await sending.click({ force: true });
  await expect(open).toContainText("npm run bench -- search");
  await mock.clearLog();
  await mock.offline(false);
  await expect(open).toContainText("npm run migrate", AWAY);
  await expect(cards.filter({ hasText: "npm run bench" })).toHaveCount(0);
  await expect(rowNow(page, SCENE.search)).toHaveText(/^(Working|Done)/);
  expect(await answers(mock)).toHaveLength(1);
  await expect.poll(() => kept(page)).toEqual([]);
  await noToast(page);
}

/** The hub took the answer and its word got lost: the page asks again, and "already answered" is the yes it waited for. */
export async function theAnswerGotLost(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  const { open, cards } = homeParts(page);
  await expect(open).toContainText("npm run bench -- search");
  await mock.lose({ method: "POST", path: ANSWERS });
  await yes(page).click();
  await expect(open).toContainText("npm run migrate");
  await expect.poll(async () => (await answers(mock)).length).toBe(2);
  const [first, second] = await answers(mock);
  expect(second).toEqual(first);
  await expect(rowNow(page, SCENE.search)).toHaveText(/^(Working|Done)/);
  await expect(cards.filter({ hasText: "npm run bench" })).toHaveCount(0);
  await expect.poll(() => kept(page)).toEqual([]);
  await noToast(page);
}

/** A slow answer: the card goes at the tap and does not come back; after two seconds its row says what is still on its way. */
export async function aSlowAnswer(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  const { open, cards } = homeParts(page);
  await expect(open).toContainText("npm run bench -- search");
  await mock.delay(6000, { method: "POST", path: ANSWERS });
  await yes(page).click();
  await expect(open).toContainText("npm run migrate");
  await expect(rowNow(page, SCENE.search)).toHaveText("Working");
  await expect(rowNow(page, SCENE.search)).toHaveText("Yes, sending");
  // The hub still lists the request: whatever else it says meanwhile, the card stays away.
  await mock.patchSession(SCENE.search, { lastActivityAt: Date.now() });
  await expect(rowNow(page, SCENE.search)).toHaveText("Yes, sending");
  await expect(cards.filter({ hasText: "npm run bench" })).toHaveCount(0);
  await expect(rowNow(page, SCENE.search)).toHaveText(/^(Working|Done)/, { timeout: 10_000 });
  expect(await answers(mock)).toHaveLength(1);
}

/** A message whose page was closed in a tunnel, and one that the hub had already: the next page sends both, each once. */
export async function aMessageOverAClosedPage(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, chat(SCENE.checkout));
  await expect(mine(page)).toHaveCount(1);
  await intoTheTunnel(page, mock);
  await box(page).fill("Write that down for the team");
  await send(page).click();
  await expect(mine(page).last()).toHaveText("Write that down for the team");
  await expect.poll(async () => (await kept(page)).length).toBe(1);
  const next = await page.context().newPage();
  await page.close();
  await mock.offline(false);
  await next.goto(chat(SCENE.checkout));
  await expect(next.getByText("Done: Write that down for the team.")).toBeVisible({ timeout: 30_000 });
  await expect(mine(next)).toHaveCount(2);
  // The page that closed may have had its last try in the air: the next one asks again when that one's time is over.
  await expect.poll(() => kept(next), { timeout: 30_000 }).toEqual([]);

  // The hub takes this one, every answer of it gets lost, and the page closes.
  await mock.clearLog();
  await mock.lose({ method: "POST", path: PROMPT, times: 2 });
  await box(next).fill("And tell them why");
  await send(next).click();
  await expect.poll(async () => (await posts(mock, PROMPT)).length).toBeGreaterThan(0);
  const last = await next.context().newPage();
  await next.close();
  await last.goto(chat(SCENE.checkout));
  await expect(last.getByText("Done: And tell them why.")).toBeVisible({ timeout: 30_000 });
  await expect.poll(() => kept(last), { timeout: 30_000 }).toEqual([]);
  await expect(mine(last)).toHaveCount(3);
  await expect(mine(last).filter({ hasText: "And tell them why" })).toHaveCount(1);
  const keys = (await posts(mock, PROMPT)).map((r) => (r.body as { idempotencyKey: string }).idempotencyKey);
  expect(new Set(keys).size).toBe(1);
}

/** Two tabs of one browser come out of the tunnel together: one of them sends the answer, and both show that it is given. */
export async function twoTabsSendOnce(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  const other = await page.context().newPage();
  await other.goto("/");
  for (const p of [page, other]) await expect(homeParts(p).open).toContainText("npm run bench -- search");
  await intoTheTunnel(page, mock);
  await yes(page).click();
  await expect(homeParts(page).open.getByRole("button", { name: "Yes, sending", exact: true })).toBeVisible();
  await expect.poll(async () => (await kept(page)).length).toBe(1);
  await mock.clearLog();
  await mock.offline(false);
  for (const p of [page, other]) {
    await expect(homeParts(p).open).toContainText("npm run migrate", { timeout: 30_000 });
    await expect(rowNow(p, SCENE.search)).toHaveText(/^(Working|Done)/);
    await noToast(p);
  }
  await expect.poll(() => kept(page)).toEqual([]);
  expect(await answers(mock)).toHaveLength(1);
}

/** Who signs out takes back what the hub has not got: the next sign-in sends nothing of it. */
export async function signedOutInBetween(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, chat(SCENE.checkout));
  await expect(mine(page)).toHaveCount(1);
  // The hub is there, and cannot take a message: the page goes on trying.
  await mock.fail({ method: "POST", path: PROMPT, status: 503, code: "unavailable", times: 99 });
  await box(page).fill("Write that down for the team");
  await send(page).click();
  await expect.poll(async () => (await posts(mock, PROMPT)).length).toBeGreaterThan(1);
  expect(await kept(page)).toHaveLength(1);
  await page.goto("/#/settings");
  await signOut(page);
  await expect(signInButton(page)).toBeVisible();
  await expect.poll(() => kept(page)).toEqual([]);
  await mock.clearLog();
  await leaveApp(page);
  await openSignedIn(page, mock, chat(SCENE.checkout));
  await expect(mine(page)).toHaveCount(1);
  // Long enough for a page that would send it when it starts and when its hub is there.
  await page.waitForTimeout(3000);
  expect(await posts(mock, PROMPT)).toEqual([]);
  await expect(mine(page)).toHaveCount(1);
  await expect(box(page)).toHaveValue("");
}

/** An Allow is good for fifteen minutes: a page that opens just before sends it, one just after asks again without a word. */
export async function fifteenMinutes(page: Page, mock: MockClient, seconds: number, goes: boolean): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  await expect(homeParts(page).open).toContainText("npm run bench -- search");
  await intoTheTunnel(page, mock);
  await yes(page).click();
  await expect.poll(async () => (await kept(page)).length).toBe(1);
  const [{ at }] = (await kept(page)) as [Kept];
  const next = await page.context().newPage();
  // The page goes on trying until it is closed. A try on its way at that moment would come after the log was cleared.
  await page.route(/\/v1\//, (route) => route.abort());
  await page.close();
  await mock.clearLog();
  await mock.offline(false);
  await next.clock.setFixedTime(at + seconds * 1000);
  await next.goto("/");
  if (goes) {
    await expect(homeParts(next).open).toContainText("npm run migrate", { timeout: 30_000 });
    await expect.poll(async () => (await answers(mock)).length).toBe(1);
  } else {
    await expect(yes(next)).toBeEnabled({ timeout: 30_000 });
    await expect(homeParts(next).open).toContainText("npm run bench -- search");
    await expect(rowNow(next, SCENE.search)).toHaveText("Needs you");
    expect(await answers(mock)).toEqual([]);
  }
  await expect.poll(() => kept(next)).toEqual([]);
  await noToast(next);
}

/** A message older than a day is not sent by itself: its words are in the box again, with the day they are from. */
export async function anOldMessage(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, chat(SCENE.checkout));
  await expect(mine(page)).toHaveCount(1);
  await intoTheTunnel(page, mock);
  await box(page).fill("Write that down for the team");
  await send(page).click();
  await expect.poll(async () => (await kept(page)).length).toBe(1);
  const [{ at }] = (await kept(page)) as [Kept];
  const next = await page.context().newPage();
  // The page goes on trying until it is closed. A try on its way at that moment would come after the log was cleared.
  await page.route(/\/v1\//, (route) => route.abort());
  await page.close();
  await mock.clearLog();
  await mock.offline(false);
  await next.clock.setFixedTime(at + 3 * 24 * 60 * MINUTE);
  await next.goto(chat(SCENE.checkout));
  await expect(box(next)).toHaveValue("Write that down for the team", { timeout: 30_000 });
  await expect(next.locator('[data-slot="wrote"]')).toHaveText(/^You wrote this on \w+day\. Send it now\?$/);
  await expect(mine(next)).toHaveCount(1);
  expect(await posts(mock, PROMPT)).toEqual([]);
  // One tap sends it, as a message of now.
  await send(next).click();
  await expect(next.getByText("Done: Write that down for the team.")).toBeVisible();
  await expect(next.locator('[data-slot="wrote"]')).toHaveCount(0);
  await expect.poll(() => kept(next)).toEqual([]);
}

/** Stop is for the reply that the owner saw: its repeat, after a lost word, never ends the one that came next. */
export async function stopMeetsTheNextReply(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  const path = `/v1/sessions/${SCENE.checkout}/cancel`;
  await openSignedIn(page, mock, chat(SCENE.checkout));
  await expect(mine(page)).toHaveCount(1);
  // A reply that goes on until it is stopped: the tap is meant for this one, however long the browser takes for it.
  const first = "trn_01m4ct3ve8hmpcbsmmqz5y0f1r";
  await mock.patchSession(SCENE.checkout, { state: "running", currentTurn: { turnId: first, startedAt: Date.now(), promptId: null } });
  const stop = page.getByRole("button", { name: "Stop the reply", exact: true });
  await expect(stop).toBeVisible();
  await box(page).fill("Then write the summary");
  await send(page).click();
  await expect.poll(async () => (await posts(mock, PROMPT)).length).toBe(1);
  await mock.lose({ method: "POST", path });
  await stop.click();
  await expect(page.getByText("Done: Then write the summary. I updated one file and ran the tests.")).toBeVisible({ timeout: 15_000 });
  const stops = await posts(mock, path);
  expect([...new Set(stops.map((r) => (r.body as { turnId: string }).turnId))]).toEqual([first]);
  await replyHasEnded(page);
}

/** After his answer nothing in the conversation asks him for it any more, though the hub does not have it yet. */
export async function answeredInTheConversation(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, chat(SCENE.search));
  const card = permission(page);
  const allow = card.getByRole("button", { name: "Yes", exact: true });
  await expect(workingLine(page)).toHaveText("Claude is waiting for you");
  // The line can stand before the conversation is there: without its card there is nothing to answer in the tunnel.
  await expect(allow).toBeVisible();
  await intoTheTunnel(page, mock);
  await allow.click();
  await expect(card.getByRole("button", { name: "Yes, sending", exact: true })).toBeVisible();
  await expect(workingLine(page)).toHaveText("Your answer is on its way");
  await mock.offline(false);
  await expect(card).toHaveText("Claude asks to run a command. Answer: Yes", AWAY);
  await expect(workingLine(page)).not.toContainText("Your answer");
}

/** On his computer an Allow needs the unlock, and the unlock needs the hub: the card says so, and opens nothing by itself. */
export async function noUnlockWithoutTheHub(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, chat(SCENE.orders));
  const card = permission(page);
  await expect(card).toContainText("npm run migrate");
  await intoTheTunnel(page, mock);
  await expect(card).toContainText("No connection. Unlocking needs your hub.");
  const allow = card.getByRole("button", { name: /^(Yes|Allow)$/ });
  // It looks as if it could not be used, and says so to a screen reader. It keeps the focus of whoever has it.
  await expect(allow).toHaveAttribute("aria-disabled", "true");
  await allow.click({ force: true });
  await expect(card).toContainText("npm run migrate");
  expect(await kept(page)).toEqual([]);
  await mock.clearLog();
  await mock.offline(false);
  await expect(card).toContainText(new RegExp(`^.*Allowing asks for ${UNLOCK.source}\\.`), AWAY);
  await expect(allow).not.toHaveAttribute("aria-disabled");
  await page.waitForTimeout(2000);
  expect((await mock.log()).filter((r) => r.path.startsWith("/v1/auth/login"))).toEqual([]);
  // His own tap opens it, and the answer goes with it.
  await unlock(page, () => card.getByRole("button", { name: /^(Yes|Allow)$/ }).click());
  await expect(card).toHaveText("Claude asks to run a command. Answer: Yes");
}

/** The link breaks right after the unlock that an Allow asks for: he shows his face once, and his answer counts once. */
export async function theUnlockGotLost(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, chat(SCENE.orders));
  const card = permission(page);
  await expect(card).toContainText("npm run migrate");
  const sent = async (path: string) => (await mock.log()).filter((r) => r.method === "POST" && r.path.startsWith(path)).length;
  await expect.poll(() => sent("/v1/auth/login/options")).toBeGreaterThan(0);
  await mock.clearLog();
  await mock.lose({ method: "POST", path: "/v1/auth/login/verify" });
  await card.getByRole("button", { name: /^(Yes|Allow)$/ }).click();
  await expect(card).toHaveText("Claude asks to run a command. Answer: Yes", AWAY);
  // The second check finds that the first one counted. No other prompt came, and the page is still signed in.
  expect([await sent("/v1/auth/login/verify"), await sent("/v1/sessions/")]).toEqual([2, 1]);
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await noToast(page);
}
