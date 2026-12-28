import type { Locator, Page } from "@playwright/test";
import { expect, idOf, openSignedIn, shiftOf, unlock, unlockOf, type MockClient } from "./fixtures.ts";
import { tabKey } from "./kit-cases.ts";
import { css, keyboardReachesAll, named, noSidewaysScroll, readable } from "./look.ts";
import { FIRST, SCENE, SECOND_COMPUTER } from "./mock/home.ts";
import { S_DEMO, S_ELICIT, S_LAPTOP, S_LONG, S_MAIN, SETUP_CODE } from "./mock/ids.ts";

// Home and the page of what needs the owner (src/ui/home), in cases that hold at more than one size: home.spec.ts runs
// them at 390x844 in both phone browsers, home.laptop.spec.ts at 1440x900, 1100x800 and 820x1180.

export const homeParts = (page: Page) => {
  const main = page.getByRole("main");
  const needs = main.locator('[data-slot="home-needs"]');
  return {
    main,
    needs,
    /** Every card of the panel that asks: the open one, and the lines of the others. */
    cards: main.locator('[data-slot="needs-panel"] > section'),
    open: main.locator('[data-slot="need-open"]'),
    /** The projects with their sessions. */
    tree: main.locator('[data-slot="home-recent"]'),
    projects: main.locator('[data-slot="home-project"]'),
    /** The rows of sessions that go on, and of the ones that are done. */
    going: main.locator('[data-slot="going-row"]'),
    done: main.locator('[data-slot="session-row"]'),
    rowOf: (id: string) => main.locator(`[data-slot="home-recent"] [data-session="${id}"]`),
    machines: main.locator('[data-slot="home-machines"]'),
  };
};

/** What makes room for something slides to its new place, and what has gone fades out: all of it is there, or gone, now. */
export const inPlace = (page: Page) =>
  expect
    .poll(() =>
      page
        .locator('[data-slot="home-screen"], [data-slot="workspace-screen"], [data-slot="needs-screen"]')
        .first()
        .evaluate((el) =>
          el
            .getAnimations({ subtree: true })
            .filter((a) => a.effect?.getTiming().iterations !== Infinity)
            .map((a) => {
              const { target } = a.effect as KeyframeEffect;
              return `${a instanceof CSSTransition ? a.transitionProperty : a instanceof CSSAnimation ? a.animationName : "script"} of ${target?.getAttribute("data-slot") ?? target?.textContent}`;
            }),
        ),
    )
    .toEqual([]);

/** Requests that change something, by their path. */
export const posts = async (mock: MockClient, path: string) => (await mock.log()).filter((r) => r.method !== "GET" && r.path === path);

/** The sessions of the seed and the demo that wait for an answer. */
const WAITING = [S_DEMO, S_ELICIT, S_MAIN, S_LAPTOP];
/** The seed's idle session: its title, when it was done, and the machine it ran on by name. */
const LONG_ROW = /^Long refactorDone .+cloud$/;

/**
 * Home beside the sidebar. What needs an answer comes first, the one that has waited longest open and the others a line
 * each; then every project with what goes on there, what was done last and where, by the machine's name; then the
 * machines. One column at every width, never wider than one can read.
 */
export async function homeOverview(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock);
  const { main, needs, cards, open, tree, projects, going, done, rowOf, machines } = homeParts(page);
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("My workspace");
  // The sidebar has the New session button; the screen does not repeat it.
  await expect(page.locator('[data-slot="sidebar"]')).toBeVisible();
  await expect(page.getByRole("button", { name: "New session" })).toHaveCount(1);
  await expect(main.getByRole("button", { name: "New session" })).toHaveCount(0);
  // What needs an answer: who asks, in which session, what, and on which machine.
  await expect(needs.getByRole("heading", { level: 2 })).toHaveText("Needs you · 9");
  await expect(cards).toHaveCount(3);
  await expect(open).toHaveText(/^Claude asks in Run the migration on the laptopMay I run this command on Studio MacBook\?Run make migrate.*make migrate/);
  await expect(cards.nth(1)).toHaveText("Claude asks to run a commandFix the sync debounce");
  await expect(cards.nth(2)).toHaveText("Claude asks a questionPush the release branch");
  await expect(needs.getByRole("link", { name: "6 more: see all" })).toHaveAttribute("href", "#/needs");
  await cards.nth(1).getByRole("button").click();
  await expect(open).toHaveText("Claude asks in Fix the sync debounceMay I run this command on cloud?Run go test ./...AllowRejectAlways allow");
  await cards.nth(2).getByRole("button").click();
  await expect(open).toHaveText(/^Claude asks in Push the release branchWhich branch should I push to\?/);
  await expect(open).toHaveCount(1);
  // The projects, the last used first and those without a session after them; what goes on in each before what is done,
  // and how many more go on.
  await expect(projects.getByRole("link").and(page.locator("[data-project-link]"))).toHaveText(["shop", "lunafold", "ideas", "lunafold-docs", "Website"]);
  await expect(projects.nth(0)).toHaveText("shopAdd rate limiting to the APINeeds youcloud");
  const more = projects.nth(1).getByRole("link", { name: "3 more in progress" });
  await expect(more).toHaveAttribute("href", /#\/p\/prj_[0-9a-z]+$/);
  await expect(going).toHaveCount(3);
  await expect(done).toHaveText([LONG_ROW]);
  await expect(machines.locator('[data-slot="machine-row"]')).toHaveText([/^Studio MacBook/, /^cloud/]);
  // One column of the same width under the big line, in the middle of the room there is.
  await inPlace(page);
  const room = (await main.boundingBox())!;
  const boxes = await Promise.all([needs.locator('[data-slot="needs-panel"]'), tree, machines].map(async (part) => (await part.boundingBox())!));
  const width = Math.min(760, room.width - (page.viewportSize()!.width >= 1024 ? 64 : 48));
  for (const [i, b] of boxes.entries()) {
    expect(Math.round(b.width)).toBe(width);
    expect(Math.abs(b.x + b.width / 2 - (room.x + room.width / 2))).toBeLessThanOrEqual(8);
    if (i > 0) expect(b.y).toBeGreaterThan(boxes[i - 1]!.y + boxes[i - 1]!.height);
  }
  await noSidewaysScroll(page);
  await readable(page, tree, "home, the projects");
  await readable(page, needs, "home, what asks");
  await named(main);
  // A row is a link. The keyboard reaches it, its ring is drawn inside the row, and Enter opens the session.
  const long = rowOf(S_LONG).locator("a[data-row-link]");
  await more.focus();
  await page.keyboard.press(`Shift+${tabKey(browserName)}`);
  await expect(long).toBeFocused();
  expect(await long.evaluate((el) => getComputedStyle(el, "::after").boxShadow)).toContain("inset");
  await page.emulateMedia({ reducedMotion: "reduce" });
  expect(parseFloat(await css(done.first(), "transition-duration"))).toBeLessThan(0.001);
  await page.emulateMedia({ reducedMotion: "no-preference" });
  await page.keyboard.press("Enter");
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("Long refactor");
  await page.goBack();
  await expect(done).toHaveCount(1);
  // What waited is answered: it stands with the others that are done.
  for (const id of WAITING) await mock.patchSession(id, { state: "idle", currentTurn: null, permissions: [], elicitations: [] });
  await expect(needs.getByText("Claude asks")).toHaveCount(0);
  await expect(rowOf(S_DEMO)).toHaveText(/^Add rate limiting to the APIDone .+cloud$/);
  // Nothing needs the owner: the page starts with the projects, with no panel and no sentence about it.
  await mock.home("quiet");
  await page.reload();
  await expect(going).toHaveText([/^Find the flaky sync testWorking/]);
  await expect(done).toHaveCount(3);
  await expect(needs).toHaveCount(0);
  await expect(main.getByText("Nothing needs you now.")).toHaveCount(0);
}

/** On a phone Home is one column between two round buttons, which stay while the page goes under them. */
export async function homeOnAPhone(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock);
  const { main, needs, tree, going, done, machines } = homeParts(page);
  const panel = needs.locator('[data-slot="needs-panel"]');
  await expect(panel).toBeVisible();
  await inPlace(page);
  await expect(main.getByRole("button", { name: "New session" })).toBeVisible();
  await expect(page.getByRole("button", { name: "New session" })).toHaveCount(1);
  // Panels under each other: rounded on their own, with the same margin at both sides.
  for (const part of [panel, tree, machines]) {
    expect(await css(part, "border-top-left-radius")).toBe("26px");
    const b = (await part.boundingBox())!;
    expect([Math.round(b.x), Math.round(b.width)]).toEqual([16, 358]);
  }
  const bottom = async (part: Locator) => ((b) => Math.round(b.y + b.height))((await part.boundingBox())!);
  expect(Math.round((await tree.boundingBox())!.y) - (await bottom(panel))).toBe(14);
  expect(Math.round((await machines.boundingBox())!.y) - (await bottom(tree))).toBe(14);
  // What it does now and the machine's name stand under a session's title.
  await expect(done).toHaveText([LONG_ROW]);
  await noSidewaysScroll(page);
  // Under the buttons: the big line goes, and its words come between them.
  const small = main.locator('[data-slot="moon-head"] b');
  await expect.poll(() => css(small, "opacity")).toBe("0");
  await main.locator('[data-slot="page-scroll"]').evaluate((el) => el.scrollTo(0, 200));
  await expect.poll(() => css(small, "opacity")).toBe("1");
  await expect(small).toHaveText("My workspace");
  const [gear, plus] = [(await main.getByRole("link", { name: "Settings" }).boundingBox())!, (await main.getByRole("button", { name: "New session" }).boundingBox())!];
  expect([gear.y, plus.y, gear.width, plus.width].map(Math.round)).toEqual([8, 8, 44, 44]);
  // With nothing waiting the page starts with its projects.
  await mock.home("quiet");
  await page.reload();
  await expect(going).toHaveCount(1);
  await expect(needs).toHaveCount(0);
  await expect(main.getByText("Nothing needs you now.")).toHaveCount(0);
  await expect(done).toHaveCount(3);
}

/** A session's title shows whole on its row, on a phone too: a long one takes a second line. What it does now is a word. */
export async function titlesShowWhole(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  const { main, going, done, rowOf } = homeParts(page);
  await expect(going).toHaveCount(7);
  await mock.patchSession(SCENE.sync, { title: "Find out why the sync test fails once in twenty runs" });
  const row = rowOf(SCENE.sync);
  await expect(row.locator("a[data-row-link]")).toHaveText("Find out why the sync test fails once in twenty runs");
  for (const t of await main.locator("a[data-row-link]").all()) expect(await t.evaluate((el) => el.scrollWidth <= el.clientWidth && el.scrollHeight <= el.clientHeight), await t.innerText()).toBe(true);
  // Where it runs stands at the right end of the row, for every row at the same place.
  const ends = await main.locator('[data-slot="home-recent"] [data-session]').evaluateAll((rows) =>
    rows.map((r) => {
      const name = r.querySelector('[data-slot="row-where"] bdi, [data-pick="machine-pick"] bdi')!.getBoundingClientRect();
      return Math.round(r.getBoundingClientRect().right - name.right);
    }),
  );
  expect(new Set(ends).size, ends.join(" ")).toBe(1);
  // A state is a word, in violet where it needs the owner; what is done says when, and only what works has a line.
  await expect(row.locator('[data-slot="row-now"]')).toHaveText("Working");
  await expect(row.locator('[data-slot="making"]')).toBeVisible();
  await expect(rowOf(SCENE.search).locator('[data-slot="row-now"]')).toHaveText("Needs you");
  await expect(rowOf(SCENE.notes).locator('[data-slot="row-now"]')).toHaveText("Waits until it wakes");
  for (const now of await done.locator('[data-slot="row-now"]').allTextContents()) expect(now).toMatch(/^Done /);
  await expect(main.locator('[data-slot="home-recent"] [data-slot="making"]')).toHaveCount(1);
  await expect(main.locator('[data-slot="home-recent"] [data-slot="badge"]')).toHaveCount(0);
}

/**
 * The narrowest phone, 320 px, where two things do not fit beside each other on every row. On a session's row what it
 * does keeps its words, and the machine's name is the one that ends in "…". On a machine's own row the name stays
 * whole, and what is to say about it goes under the name.
 */
export async function namesGiveWay(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  const { tree, rowOf, machines } = homeParts(page);
  const cut = (el: Element) => el.scrollWidth > el.clientWidth;
  await expect(rowOf(SCENE.notes).locator('[data-slot="row-now"]')).toHaveText("Waits until it wakes");
  for (const now of await tree.locator('[data-slot="row-now"]').all()) expect(await now.evaluate(cut), await now.innerText()).toBe(false);
  // The longest of both stand on this row: the name gives way, and it still ends where the other names end.
  const where = rowOf(SCENE.notes).locator('[data-pick="machine-pick"] > span');
  await expect(where).toHaveText("MacBook Air");
  expect(await where.evaluate(cut)).toBe(true);
  expect(await where.evaluate((el) => Math.round(el.getBoundingClientRect().width))).toBeGreaterThanOrEqual(56);
  const ends = await tree.locator("[data-session]").evaluateAll((rows) =>
    rows.map((r) => Math.round(r.getBoundingClientRect().right - r.querySelector('[data-slot="row-where"], [data-pick="machine-pick"] > span')!.getBoundingClientRect().right)),
  );
  expect(new Set(ends).size, ends.join(" ")).toBe(1);
  // A machine's row: its name whole. "3 sessions" has room beside it, "Asleep since 18:20" stands under it.
  const rows = machines.locator('[data-slot="machine-row"]');
  await expect(rows).toHaveText([/^Studio MacBook/, /^MacBook Air/, /^build-box/, /^render-box/]);
  for (const row of await rows.all()) expect(await row.locator("a[data-machine-link]").evaluate(cut), await row.innerText()).toBe(false);
  const under = (name: string) =>
    rows.filter({ hasText: name }).evaluate((row) => row.querySelector('[data-slot="machine-now"]')!.getBoundingClientRect().top >= row.querySelector("a")!.getBoundingClientRect().bottom - 1);
  await expect(rows.filter({ hasText: "build-box" })).toHaveText("build-box3 sessions");
  expect(await under("build-box")).toBe(false);
  await expect(rows.filter({ hasText: "MacBook Air" })).toHaveText(/^MacBook AirAsleep since /);
  expect(await under("MacBook Air")).toBe(true);
  await noSidewaysScroll(page);
}

/**
 * While the hub cannot be reached the page shows how it was, and nobody knows whether a session still works: the piece
 * of gold that goes along its line is gone, and the line keeps its place. It goes along again when the hub is back.
 */
export async function theLineStandsStill(page: Page, mock: MockClient): Promise<void> {
  await mock.home("quiet");
  await openSignedIn(page, mock);
  const { going } = homeParts(page);
  const line = going.locator('[data-slot="making"]');
  const away = page.locator('[data-slot="offline-line"]');
  await expect(going).toHaveText([/^Find the flaky sync testWorking/]);
  await expect(line.locator("i")).toBeVisible();
  expect(await line.locator("i").evaluate((el) => el.getAnimations().length)).toBe(1);
  const before = (await line.boundingBox())!;
  await mock.offline(true);
  await expect(away).toBeVisible({ timeout: 15_000 });
  await expect(line.locator("i")).toBeHidden();
  await expect(going).toHaveText([/^Find the flaky sync testWorking/]);
  expect([(await line.boundingBox())!.width, (await line.boundingBox())!.height]).toEqual([before.width, before.height]);
  await mock.offline(false);
  await expect(away).toHaveCount(0, { timeout: 20_000 });
  await expect(line.locator("i")).toBeVisible();
}

/** Taps on the page, as a finger or a mouse does them; the unlock of the device counts as one. */
export class Taps {
  n = 0;
  constructor(private readonly page: Page) {}
  async on(target: Locator): Promise<void> {
    this.n++;
    await target.click();
  }
  async withUnlock(target: Locator): Promise<void> {
    this.n += 2;
    await unlock(this.page, () => target.click());
  }
}

/**
 * The things of every day, from the moment Home shows, in at most two taps. Each shows its answer at once: the card
 * goes, the next one opens in its place, and the session's row says what it does now.
 */
export async function dailyTasks(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  const { main, cards, open, rowOf } = homeParts(page);
  const count = page.locator('[data-slot="nav-count"]');
  const taps = new Taps(page);
  const answer = (name: string) => open.getByRole("button", { name, exact: true });
  const now = (id: string) => rowOf(id).locator('[data-slot="row-now"]');

  // Seeing what needs him: none.
  await expect(open).toContainText("npm run bench -- search");
  await expect(count).toHaveText("8");
  expect(taps.n).toBe(0);

  // Opening yesterday's session: one, on a day with more to do in its project than fits.
  await taps.on(rowOf(SCENE.checkout).locator("a[data-row-link]"));
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("Explain the checkout");
  expect(taps.n).toBe(1);
  await page.goBack();
  await expect(open).toContainText("npm run bench -- search");
  taps.n = 0;

  // Allowing a command on a server: one, and the hub has not answered yet when the next card is there.
  await mock.delay(1500, { method: "POST", path: `/v1/sessions/${SCENE.search}/permissions/*` });
  await taps.on(answer("Yes"));
  await expect(open).toContainText("May I run this command on Studio MacBook?");
  await expect(now(SCENE.search)).toHaveText("Working");
  await expect(count).toHaveText("7");
  expect(await posts(mock, `/v1/sessions/${SCENE.search}/permissions/${await requestOf(page, SCENE.search)}`)).toHaveLength(1);
  expect(taps.n).toBe(1);

  // On his computer: the same button, and the device's own unlock, which the card names. Two.
  await expect(open).toContainText(`Allowing asks for ${await unlockOf(page)}.`);
  taps.n = 0;
  await taps.withUnlock(answer("Yes"));
  await expect(open).toContainText("Which library should draw the chart?");
  await expect(now(SCENE.orders)).not.toHaveText("Needs you");
  expect(taps.n).toBe(2);

  // Answering a question with choices: one. The choices are equal, and look equal.
  taps.n = 0;
  const looks = await open.getByRole("button").evaluateAll((els) => els.map((el) => getComputedStyle(el).backgroundColor));
  expect(new Set(looks).size).toBe(1);
  await taps.on(open.getByRole("button", { name: /^Chart\.js/ }));
  await expect(open).toContainText("Today's limit on servers is used up.");
  await expect(cards).toHaveCount(3);
  await expect.poll(async () => (await mock.log()).filter((r) => r.path.includes("/elicitations/")).map((r) => r.body)).toEqual([{ response: { action: "accept", content: { question_0: "Chart.js" } } }]);
  expect(taps.n).toBe(1);

  // Moving a session to the computer: the machine's name on its row, and the machine. Two, and it says so at once.
  taps.n = 0;
  await taps.on(rowOf(SCENE.sync).getByRole("button", { name: "Machine: build-box" }));
  await taps.on(page.getByRole("button", { name: /Studio MacBook/ }).last());
  await expect(now(SCENE.sync)).toHaveText("Moves to Studio MacBook after this reply");
  const deviceId = await idOf(page, "Studio MacBook");
  await expect.poll(async () => (await posts(mock, `/v1/sessions/${SCENE.sync}/run-on`)).map((r) => r.body)).toEqual([{ deviceId, when: "turn_end" }]);
  expect(taps.n).toBe(2);
}

/** The one request of a session of the scene, as the hub has it. */
async function requestOf(page: Page, sessionId: string): Promise<string> {
  const log = (await (await page.request.get("/__mock/log")).json()) as Array<{ path: string }>;
  return log.find((r) => r.path.startsWith(`/v1/sessions/${sessionId}/permissions/`))!.path.split("/").at(-1)!;
}

/** The requests a real agent sends, as claude-agent-acp makes them: more than a command in one line. */
const REAL = {
  question: {
    message: "Which library should draw the chart?",
    requestedSchema: {
      type: "object",
      properties: {
        question_0: {
          type: "string",
          title: "Library",
          oneOf: [
            { const: "Recharts (Recommended)", title: "Recharts (Recommended)", description: "Made for React, and the dashboard uses it already" },
            { const: "Chart.js", title: "Chart.js", description: "Draws on a canvas, many kinds of charts" },
            { const: "Plain SVG", title: "Plain SVG", description: "Nothing to install, more code to keep" },
          ],
        },
        question_0_custom: { type: "string", title: "Other", description: "Type your own answer, or add a note to the option you chose above (optional)." },
      },
    },
  },
  edit: (was: string, now: string) => ({
    toolCall: { toolCallId: "toolu_edit", name: "Edit", title: "Edit src/total.js", kind: "edit", status: "pending", rawInput: { replace_all: false, file_path: "/data/spaces/dev/shop/src/total.js", old_string: was, new_string: now } },
    options: [
      { optionId: "allow-once", name: "Yes", kind: "allow_once" },
      { optionId: "allow-with-updates", name: "Yes, allow all edits during this session", kind: "allow_always" },
      { optionId: "reject", name: "No", kind: "reject_once" },
    ],
  }),
  plan: {
    toolCall: {
      toolCallId: "toolu_plan",
      name: "ExitPlanMode",
      title: "Approve Plan",
      kind: "switch_mode",
      status: "pending",
      rawInput: { plan: "# Make the product search fast\n\n1. **Measure it.** Run `npm run bench` three times and write the numbers down.\n2. **An index by word.** Build a map from word to products once.\n3. **Keep it fresh.** Update the map when a product changes.\n4. **Measure again.** The goal is under 20 ms.\n\nI will not change the page itself." },
    },
    options: [
      { optionId: "exit-plan-accept-edits", name: "Yes, auto-accept edits", kind: "allow_always" },
      { optionId: "exit-plan-default", name: "Yes, manually approve edits", kind: "allow_once" },
      { optionId: "reject", name: "No, keep planning", kind: "reject_once" },
    ],
  },
};

/**
 * What a real agent asks is read and answered on its card: a question whose choices say what they mean, with a way to
 * one's own words; a change to a file as the lines that go and come; the plan at the end of Plan mode. What is long is
 * whole on the page before anything can allow it.
 */
export async function realRequests(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await mock.signIn(page.context());
  const requestedAt = Date.now() - 600_000;
  // Each request has an id of its own, as the hub gives it: what was opened for one says nothing about the next.
  let n = 0;
  const asks = (request: object) => mock.patchSession(SCENE.search, { permissions: [{ requestId: `per_01m9zm4d4rancj3y4msgagehn${++n}`, requestedAt, seq: 1, ...request }], elicitations: [] });
  await mock.patchSession(SCENE.search, { permissions: [], elicitations: [{ requestId: "eli_01m9zm4d4rancj3y4msgagehn7", requestedAt, seq: 1, toolCallId: "toolu_question", ...REAL.question }] });
  await openSignedIn(page, mock);
  const { main, open, rowOf } = homeParts(page);
  const answers = open.locator('[data-slot="answers"] button');
  const wide = page.viewportSize()!.width >= 768;

  // The choices with what each means, under each other on a phone, beside each other on a laptop.
  await expect(open.getByRole("heading", { level: 3 })).toHaveText("Which library should draw the chart?");
  await expect(answers).toHaveText(["Recharts (Recommended)Made for React, and the dashboard uses it already", "Chart.jsDraws on a canvas, many kinds of charts", "Plain SVGNothing to install, more code to keep"]);
  await inPlace(page);
  const at = await answers.evaluateAll((els) => els.map((el) => el.getBoundingClientRect()).map(({ x, y, height }) => ({ x: Math.round(x), y: Math.round(y), height })));
  expect(new Set(at.map((b) => (wide ? b.y : b.x))).size).toBe(1);
  expect(Math.min(...at.map((b) => b.height))).toBeGreaterThanOrEqual(44);
  await readsOnTheGround(page, main, "a question with its choices");
  await expect(open.getByRole("link", { name: "Answer in your own words" })).toHaveAttribute("href", `#/s/${SCENE.search}`);
  await answers.filter({ hasText: "Chart.js" }).click();
  await expect(open).toContainText("npm run migrate");
  await expect.poll(async () => (await mock.log()).filter((r) => r.path.includes("/elicitations/")).map((r) => r.body)).toEqual([{ response: { action: "accept", content: { question_0: "Chart.js" } } }]);

  // A change to a file: the lines, and not the names of the fields that hold them.
  await expect(rowOf(SCENE.search).locator('[data-slot="row-now"]')).toHaveText(/^Done/);
  await mock.home("busy");
  await asks(REAL.edit("  const sum = add(items);\n  return sum;", "  const sum = add(items, tax);\n  return sum;"));
  await page.reload();
  await expect(open.getByRole("heading", { level: 3 })).toHaveText("May I change this file on build-box?");
  await expect(open.locator('[data-slot="request-path"]')).toHaveText("/data/spaces/dev/shop/src/total.js");
  await expect(open.locator("[data-kind]")).toHaveText(["−  const sum = add(items);", "+  const sum = add(items, tax);", "  return sum;"]);
  await expect(open.locator("ins mark")).toHaveText([", tax"]);
  await expect(open).not.toContainText(/old_string|new_string|replace_all|Edit src/);
  await expect(answers).toHaveText(["Yes", "No", "Yes, allow all edits during this session"]);
  await inPlace(page);
  await readsOnTheGround(page, main, "a change to a file");
  await noSidewaysScroll(page);

  // A long one is folded, with no answer that allows, and then whole.
  await asks(REAL.edit("one", Array.from({ length: 40 }, (_, i) => `line ${i + 1} of the new text, which is long enough to need a second line on a phone`).join("\n")));
  await expect(answers).toHaveText(["Show all 41 lines", "No"]);
  await answers.first().click();
  await expect(answers).toHaveText(["Yes", "No", "Yes, allow all edits during this session"]);
  await expect(open.locator("[data-kind]")).toHaveCount(41);
  expect(await open.locator('[data-slot="request-words"]').evaluate((el) => el.scrollHeight <= el.clientHeight)).toBe(true);
  await noSidewaysScroll(page);

  // The plan reads like one, and the answer to press is the one that goes on asking.
  await asks(REAL.plan);
  await expect(open.getByRole("heading", { level: 3 })).toHaveText("May I start with this plan on build-box?");
  await expect(answers).toHaveText(["Show the whole plan", "No, keep planning"]);
  await answers.first().click();
  await expect(answers).toHaveText(["Yes, manually approve edits", "No, keep planning", "Yes, auto-accept edits"]);
  await expect(open.locator('[data-slot="request-plan"]')).toContainText("I will not change the page itself.");
  await expect(open.locator('[data-slot="request-plan"]')).not.toContainText("**");
  await page.mouse.move(1, 1);
  await inPlace(page);
  const grounds = await answers.evaluateAll((els) => els.map((el) => getComputedStyle(el).backgroundColor));
  expect([grounds[1] === grounds[2], grounds[0] === grounds[1]]).toEqual([true, false]);
  await readsOnTheGround(page, main, "a plan");
}

/**
 * Two sessions that work take turns in being the newest, every few seconds. While Home is looked at its projects and
 * their rows keep their places; the next time it opens what was used last is on top again.
 */
export async function rowsKeepTheirPlaces(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await mock.signIn(page.context());
  const works = (id: string, ago = 0) => mock.patchSession(id, { state: "running", errorReason: null, errorMessage: null, permissions: [], elicitations: [], lastActivityAt: Date.now() - ago });
  await works(SCENE.upgrade, 30_000);
  await openSignedIn(page, mock);
  const { tree, rowOf } = homeParts(page);
  const order = () => tree.locator("[data-session], [data-project-link]").evaluateAll((els) => els.map((el) => el.getAttribute("data-session") ?? el.textContent!));
  await expect(rowOf(SCENE.upgrade).locator('[data-slot="row-now"]')).toHaveText("Working");
  await inPlace(page);
  const before = await order();
  expect(before.slice(0, 3)).toEqual(["lunafold", SCENE.sync, SCENE.upgrade]);
  const line = (await rowOf(SCENE.sync).boundingBox())!;
  for (const id of [SCENE.upgrade, SCENE.sync, SCENE.upgrade, SCENE.search]) {
    await works(id);
    await page.waitForTimeout(150);
    expect((await order()).filter((x) => x !== SCENE.search)).toEqual(before.filter((x) => x !== SCENE.search));
    expect((await rowOf(SCENE.sync).boundingBox())!.x).toBe(line.x);
  }
  await expect(rowOf(SCENE.search).locator('[data-slot="row-now"]')).toHaveText("Working");
  // Another look: the project used last, and in it the session that wrote last.
  await page.goto("/#/machines");
  await expect(page.locator('[data-slot="machines-screen"]')).toBeVisible();
  await page.goto("/#/");
  await expect(rowOf(SCENE.sync)).toBeVisible();
  expect((await order())[0]).toBe("shop");
  const again = await order();
  expect(again.indexOf(SCENE.upgrade)).toBeLessThan(again.indexOf(SCENE.sync));
}

/**
 * A computer has fallen asleep in the middle of a reply, and the hub has a machine that would go on: one card says so,
 * and one tap moves the session there. Nothing moves before that tap.
 */
export async function sleepCard(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await mock.signIn(page.context());
  const server = await idOf(page, "build-box");
  await mock.patchSession(SCENE.notes, { continueOn: server });
  const asked = async () => (await posts(mock, `/v1/sessions/${SCENE.notes}/run-on`)).map((r) => r.body);
  await openSignedIn(page, mock);
  const { open, rowOf } = homeParts(page);
  // By its name, as there is another computer.
  await expect(open).toHaveText("Turn the ideas into tasksMacBook Air is asleep. This session waits.Continue on build-box");
  await expect(rowOf(SCENE.notes).locator('[data-slot="row-now"]')).toHaveText("Waits until it wakes");
  await page.waitForTimeout(500);
  expect(await asked()).toEqual([]);
  await open.getByRole("button", { name: "Continue on build-box" }).click();
  await expect(open).toContainText("npm run bench -- search");
  // Nobody has to let go of it: it is there with the hub's answer, and goes on.
  await expect(rowOf(SCENE.notes).getByRole("button", { name: "Machine: build-box" })).toBeVisible();
  await expect(rowOf(SCENE.notes).locator('[data-slot="row-now"]')).toHaveText("Done just now", { timeout: 10_000 });
  expect(await asked()).toEqual([{ deviceId: server, when: "turn_end" }]);
}

/**
 * A computer that sleeps where no other machine can go on: one card for all that wait for it, with what helps and the way
 * to them. It goes by itself once the computer is back.
 */
export async function wakesTheComputer(page: Page, mock: MockClient): Promise<void> {
  await mock.home("quiet");
  const air = { state: "paused", pausedReason: "laptop_away", where: "none", runnerDeviceId: null, lease: null, lastHolderDeviceId: SECOND_COMPUTER, registeredByDeviceId: SECOND_COMPUTER };
  await mock.patchSession(SCENE.trip, { ...air, lastActivityAt: Date.now() - 60_000 });
  await openSignedIn(page, mock);
  const { needs, cards, open } = homeParts(page);
  await expect(needs.getByRole("heading", { level: 2 })).toHaveText("Needs you · 1");
  await expect(open).toHaveText("Plan the January tripMacBook Air is asleep. This session waits.Open MacBook Air, and it goes on.Open the session");
  // Another one waits for the same computer: the same card, and the count is the same.
  await mock.patchSession(SCENE.readme, { ...air, lastActivityAt: Date.now() });
  await expect(open).toHaveText("Write a README for the CLI and 1 moreMacBook Air is asleep. 2 sessions wait.Open MacBook Air, and they go on.Show the sessions");
  await expect(cards).toHaveCount(1);
  await expect(needs.getByRole("heading", { level: 2 })).toHaveText("Needs you · 1");
  await readsOnTheGround(page, needs, "a computer that sleeps");
  await open.getByRole("link", { name: "Show the sessions" }).click();
  const there = page.locator('[data-slot="machine-page"]');
  await expect(there.getByRole("heading", { level: 1 })).toHaveText("MacBook Air");
  await expect(there.locator('[data-slot="session-row"]')).toHaveText([/^Write a README for the CLI/, /^Plan the January trip/]);
  await page.goBack();
  await expect(open).toContainText("MacBook Air is asleep.");
  for (const id of [SCENE.trip, SCENE.readme]) await mock.patchSession(id, { state: "idle", pausedReason: null, where: "laptop" });
  await expect(needs).toHaveCount(0);
}

/** What the hub refuses is put back, with one line; a session that stopped starts again under the finger. */
export async function putBackAndRetry(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  const { cards, open, rowOf } = homeParts(page);
  const path = `/v1/sessions/${SCENE.search}/permissions/*`;
  await mock.delay(700, { method: "POST", path });
  await mock.fail({ method: "POST", path, status: 422, code: "invalid_request" });
  await expect(open).toContainText("npm run bench -- search");
  await open.getByRole("button", { name: "Yes", exact: true }).click();
  await expect(open).toContainText("npm run migrate");
  await expect(page.locator('[data-slot="toast"]')).toHaveText(/^Not answered\. /);
  await expect(page.locator('[data-slot="toast"]')).toHaveCount(1);
  // It is open again at its place, over the one that came after it: a second "Yes" on the same spot is for the same command.
  await expect(open).toContainText("npm run bench -- search");
  await expect(cards.nth(1)).toHaveText("Claude asks to run a commandRename a column of the orders");
  await expect(rowOf(SCENE.search).locator('[data-slot="row-now"]')).toHaveText("Needs you");
  await open.getByRole("button", { name: "Yes", exact: true }).click();
  await expect(rowOf(SCENE.search).locator('[data-slot="row-now"]')).toHaveText("Working");

  await page.goto("/#/needs");
  await cards.filter({ hasText: "Upgrade the dependencies" }).getByRole("button").click();
  await expect(open).toHaveText(/^Upgrade the dependenciesClaude crashed on build-box and could not restart\.claude ended with code 1/);
  await open.getByRole("button", { name: "Retry" }).click();
  await expect(cards.filter({ hasText: "Upgrade the dependencies" })).toHaveCount(0);
  expect(await posts(mock, `/v1/sessions/${SCENE.upgrade}/retry`)).toHaveLength(1);
}

/**
 * Nothing moves away under a finger. A request that comes in while a card is open goes under it, also one that would
 * stand first; the open card keeps its place. And the card that has just come takes no answer for a moment: the second
 * of two quick taps does not allow what nobody has read.
 */
export async function nothingMovesUnderAFinger(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  const { cards, open, tree } = homeParts(page);
  const allow = open.getByRole("button", { name: "Yes", exact: true });
  await expect(open).toContainText("npm run bench -- search");
  // The card stands and takes an answer.
  await expect(open.locator('[data-slot="answers"]')).not.toHaveCSS("pointer-events", "none");
  await inPlace(page);
  const before = (await allow.boundingBox())!;
  // One more session asks; its request is older than the one that is open, so it stands first in the list of the hub.
  const session = (await (await page.request.get(`/v1/sessions/${SCENE.search}`)).json()) as { permissions: unknown[] };
  await mock.patchSession(SCENE.checkout, { state: "awaiting_permission", lastActivityAt: Date.now() - 3_600_000, permissions: session.permissions });
  await expect(cards.nth(1)).toHaveText(/Explain the checkout$/);
  await expect(open).toContainText("Speed up the product search");
  expect((await allow.boundingBox())!).toEqual(before);
  // Two quick taps at one place: the first answers, the second meets a card that takes none yet.
  await page.mouse.click(before.x + before.width / 2, before.y + before.height / 2, { clickCount: 2, delay: 20 });
  await expect(open).toContainText("Explain the checkout");
  await page.waitForTimeout(700);
  expect((await mock.log()).filter((r) => r.path.includes("/permissions/")).map((r) => r.path.split("/")[3])).toEqual([SCENE.search]);
  // What stands under the panel is at its new place after that, right under it, and nothing of the card that went is left.
  await inPlace(page);
  await expect(page.locator('[data-slot="needs-panel"] > :not(section, a, i)')).toHaveCount(0);
  await expect(page.locator('[data-slot="needs-panel"] > i')).toBeHidden();
  const [panel, rows] = [(await cards.first().locator("..").boundingBox())!, (await tree.boundingBox())!];
  expect(Math.round(rows.y - panel.y - panel.height)).toBeGreaterThanOrEqual(14);
  expect(Math.round(rows.y - panel.y - panel.height)).toBeLessThanOrEqual(16);
}

/** Every text on the ground and on its panels against the pixels behind it: 4.5 to 1, or 3 to 1 for the big line. */
export async function readsOnTheGround(page: Page, scope: Locator, what: string): Promise<void> {
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme, reducedMotion: "reduce" });
    // A busy browser takes a frame or two to put the other colours on: the words have them now.
    await expect.poll(() => page.evaluate(() => new Promise<boolean>((done) => requestAnimationFrame(() => requestAnimationFrame(() => done(parseInt(getComputedStyle(document.body).color.slice(4), 10) > 128)))))).toBe(scheme === "dark");
    // Nothing moves any more: a picture of a moving page can be a frame old.
    await expect.poll(() => page.evaluate(() => document.getAnimations().filter((a) => a.playState === "running").length)).toBe(0);
    await page.waitForTimeout(250);
    const texts = await scope.evaluate((root) => {
      const out: Array<{ text: string; color: string; big: boolean; x: number; y: number; w: number; h: number }> = [];
      // What scrolls fades out under the phone's head and behind its tabs: it is read where it stands clear of both.
      const box = (selector: string) => document.querySelector(selector)?.getBoundingClientRect();
      const from = (box("[data-under] > [data-slot='moon-head']")?.bottom ?? -Infinity) + 14;
      const to = (box("[data-slot='bottom-tabs']")?.top ?? Infinity) - 52;
      const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
      for (let t = walker.nextNode(); t; t = walker.nextNode()) {
        const el = t.parentElement!;
        if (!t.textContent!.trim() || !el.checkVisibility({ opacityProperty: true, visibilityProperty: true })) continue;
        const range = document.createRange();
        range.selectNodeContents(t);
        for (const r of range.getClientRects()) {
          // Whole in the window: a line that its edge cuts has no picture to be read in.
          if (r.width < 3 || r.top < 0 || r.bottom > innerHeight || r.left < 0) continue;
          if (el.closest("[data-slot='page-scroll']") && (r.top < from || r.bottom > to)) continue;
          const at = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
          if (!at || !(el.contains(at) || at.contains(el))) continue;
          out.push({ text: t.textContent!.trim().slice(0, 40), color: getComputedStyle(el).color, big: parseFloat(getComputedStyle(el).fontSize) >= 24, x: r.left, y: r.top, w: r.width, h: r.height });
        }
      }
      return out;
    });
    expect(texts.length, what).toBeGreaterThan(0);
    // The same page without its words: what is behind them.
    const bare = await page.addStyleTag({ content: "* { color: transparent !important; -webkit-text-fill-color: transparent !important; } main svg { visibility: hidden !important; }" });
    await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done))));
    const picture = (await page.screenshot({ scale: "css" })).toString("base64");
    await bare.evaluate((el) => (el as unknown as Element).remove());
    const low = await page.evaluate(
      async ({ picture, texts }) => {
        const img = new Image();
        img.src = `data:image/png;base64,${picture}`;
        await img.decode();
        const [sheet, one] = [img, { width: 1, height: 1 }].map(({ width, height }) => Object.assign(document.createElement("canvas"), { width, height }).getContext("2d", { willReadFrequently: true })!) as [CanvasRenderingContext2D, CanvasRenderingContext2D];
        sheet.drawImage(img, 0, 0);
        const lin = (v: number) => (v / 255 <= 0.03928 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4);
        const light = (r: number, g: number, b: number) => 0.2126 * lin(r) + 0.7152 * lin(g) + 0.0722 * lin(b);
        const bad: string[] = [];
        for (const t of texts) {
          const px = sheet.getImageData(Math.max(0, Math.floor(t.x)), Math.max(0, Math.floor(t.y)), Math.max(1, Math.ceil(t.w)), Math.max(1, Math.ceil(t.h))).data;
          const ratios: number[] = [];
          for (let i = 0; i < px.length; i += 4 * 7) {
            one.fillStyle = `rgb(${px[i]} ${px[i + 1]} ${px[i + 2]})`;
            one.fillRect(0, 0, 1, 1);
            const behind = one.getImageData(0, 0, 1, 1).data;
            one.fillStyle = t.color;
            one.fillRect(0, 0, 1, 1);
            const front = one.getImageData(0, 0, 1, 1).data;
            const [a, b] = [light(front[0]!, front[1]!, front[2]!), light(behind[0]!, behind[1]!, behind[2]!)].sort((x, y) => y - x) as [number, number];
            ratios.push((a + 0.05) / (b + 0.05));
          }
          // The worst twentieth: the edge of a panel behind a word is no reason.
          const worst = ratios.sort((a, b) => a - b)[Math.floor(ratios.length * 0.05)]!;
          if (worst < (t.big ? 3 : 4.5)) bad.push(`${t.text}: ${worst.toFixed(2)}`);
        }
        return bad;
      },
      { picture, texts },
    );
    expect(low, `${what}, ${scheme}`).toEqual([]);
  }
  await page.emulateMedia({ colorScheme: null, reducedMotion: "no-preference" });
}

/**
 * The page of all that needs the owner: the same panel, with every line. It is read and answered with the keyboard
 * alone: each answer gives the focus to the next card. When nothing is left the page says so, with the way back.
 */
export async function answeredOneByOne(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, "/#/needs");
  const { main, cards, open } = homeParts(page);
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("Needs you");
  await expect(open).toContainText("npm run bench -- search");
  await expect(cards).toHaveCount(8);
  await noSidewaysScroll(page);
  // Where a line needs two, a machine's name is not broken at its hyphen.
  const name = cards.filter({ hasText: "Claude crashed" }).locator("bdi").filter({ hasText: /^build-box$/ });
  expect(await name.evaluate((el) => el.getClientRects().length)).toBe(1);
  await named(main);
  await readable(page, main.locator('[data-slot="needs-panel"]'), "what needs you");
  await keyboardReachesAll(page, main.locator('[data-slot="needs-panel"]'), browserName);
  // Every other card opens from its line, one at a time, with its words and its answers.
  const said: Array<[RegExp, Array<string | RegExp>]> = [
    [/^Claude asks to run a command.*Rename a column/, ["Yes", "No", "Yes, and don't ask again for npm run migrate commands"]],
    [/^Claude asks a question/, [/^Recharts.+uses it already$/, /^Chart\.js.+canvas$/, /^Plain SVG.+keep$/]],
    [/^Today's limit on servers is used up/, ["Change the limit", "Open the session"]],
    [/^Claude crashed on build-box/, ["Retry", "Open the session"]],
    [/^MacBook Air is asleep/, ["Open the session"]],
    [/^412 files were deleted on MacBook Air/, ["Restore the files", "Delete everywhere"]],
    [/^ideas\.md changed on two machines/, ["Keep Studio MacBook’s", "Keep MacBook Air’s"]],
  ];
  for (const [line, answers] of said) {
    await cards.filter({ hasText: line }).getByRole("button").click();
    await expect(open).toHaveCount(1);
    await expect(open.locator('[data-slot="answers"] > *')).toHaveText(answers);
    await readable(page, open, String(line));
  }
  // From the first on, with the keyboard: the answer, and the next card has the focus.
  await cards.first().getByRole("button").click();
  await expect(open).toContainText("npm run bench -- search");
  await page.waitForTimeout(500);
  await open.getByRole("button", { name: "No", exact: true }).focus();
  await page.keyboard.press("Enter");
  await expect(open).toContainText("npm run migrate");
  await expect(open.getByRole("heading", { level: 3 })).toBeFocused();
  await expect(cards).toHaveCount(7);
  // Nothing is left.
  await mock.home("quiet");
  await page.reload();
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("Nothing needs you now.");
  await readsOnTheGround(page, main, "nothing needs you");
  await main.getByRole("link", { name: "My workspace" }).click();
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("My workspace");
}

/** What a computer says of an agent: it is there and signed in, or it is missing. */
export const agent = (kind: string, there = true) => ({ agent: kind, kind: there ? "subscription" : "none", method: null, ok: there, cliVersion: there ? "2.1.327" : null, adapterVersion: null, credentialSetAt: null, loginExpiresAt: null, warnings: [], checkedAt: Date.now() });

/** The computer's program says hello, with its agents. */
export const hello = (mock: MockClient, ...agents: ReturnType<typeof agent>[]) => mock.patchDevice("laptop", { presence: "online", lastSeenAt: Date.now(), agents });

/** This tab makes the first passkey of a workspace that is just being set up, and shows Home. */
export async function justSetUp(page: Page, mock: MockClient): Promise<void> {
  await mock.reset({ fresh: true });
  await mock.home("setup");
  await page.goto(`/setup#code=${SETUP_CODE}`);
  await page.getByRole("button", { name: /^Use ./ }).click();
  // The page of the setup link shows Home already, for the moment until the one at "/" is in its place.
  await page.waitForURL("/#/");
  await expect(page.locator('[data-slot="home-first"]')).toBeVisible();
}

/** The first day: the one next step, from the seconds before the computer is there to the agent that it has. */
export async function firstDay(page: Page, mock: MockClient): Promise<void> {
  const { main, machines } = homeParts(page);
  const step = main.locator('[data-slot="home-first"] p');
  const start = main.locator('[data-slot="home-first"]').getByRole("button", { name: "New session" });
  const shift = await shiftOf(page, async () => {
    await justSetUp(page, mock);
    await expect(main.getByRole("heading", { level: 1 })).toHaveText("No sessions yet.");
    await expect(step).toHaveText("MacBook Pro is connecting. That takes a few seconds.");
    await expect(main).not.toContainText(/offline/i);
    await expect(start).toHaveCount(0);
    await page.waitForTimeout(400);
    // It has said hello, and then which agents it has: the step is said once, when it can be.
    await hello(mock);
    await page.waitForTimeout(200);
    await expect(step).toHaveText("MacBook Pro is connecting. That takes a few seconds.");
    await hello(mock, agent("claude", false), agent("codex"));
    await expect(step).toHaveText("On MacBook Pro, type codex in dev and ask something. The answer shows here.");
    await expect(step.locator("code")).toHaveText("codex");
    await page.waitForTimeout(400);
  });
  if (shift) expect(shift.sum, shift.what.join("\n")).toBeLessThan(0.02);
  await expect(start).toBeVisible();
  await expect(machines.locator('[data-slot="machine-row"]')).toHaveText(["MacBook Pro"]);
  await noSidewaysScroll(page);
  await readsOnTheGround(page, main, "the next step");
  // No agent is there: one has to be installed first, and there is nothing to start.
  await hello(mock, agent("claude", false));
  await expect(step).toHaveText("On MacBook Pro, install Claude first. Then start it in dev and ask something. The answer shows here.");
  await expect(start).toHaveCount(0);
  await expect(page.locator('[data-slot="phone-card"]')).toHaveCount(0);
}

const REPLY = "This folder has three projects: a web shop, the notes of a trip, and the program that keeps both in sync. The shop is the largest one.";

/** The owner asks in his terminal: the session opens by itself, the reply is written there, and one link stands under it. */
export async function firstSessionOpens(page: Page, mock: MockClient): Promise<void> {
  await justSetUp(page, mock);
  await mock.status({ connects: ["computer", "server"] });
  await hello(mock, agent("claude"));
  await expect(page.locator('[data-slot="home-first"] code')).toHaveText("claude");
  await mock.terminal();
  await expect(page).toHaveURL(new RegExp(`#/s/${FIRST}$`));
  const chat = page.locator('[data-slot="session-screen"]');
  await expect(chat).toContainText("What is in this folder?");
  const link = chat.getByRole("link", { name: "Add a server" });
  await mock.stream(FIRST, REPLY, 250);
  // As it is written: its beginning is there while its end is not.
  await expect(chat).toContainText("This folder has three");
  await expect(chat).not.toContainText("the largest one");
  await expect(link).toHaveCount(0);
  await expect(chat).toContainText("the largest one.");
  await expect(link).toBeVisible();
  await expect(link).toHaveCount(1);
  // The other way back to Home stays: it has opened once, and does not come again.
  await page.goBack();
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("My workspace");
  await page.waitForTimeout(300);
  await expect(page).toHaveURL(/\/#?\/?$/);
}

/** Where the first session does not open by itself, though this tab made the passkey. */
export async function firstSessionStays(page: Page, mock: MockClient): Promise<void> {
  // Something else is open over Home.
  await justSetUp(page, mock);
  await hello(mock, agent("claude"));
  await page.locator('[data-slot="home-first"]').getByRole("button", { name: "New session" }).click();
  const room = page.getByRole("dialog", { name: "New session" });
  await expect(room).toBeVisible();
  await mock.terminal();
  await page.waitForTimeout(400);
  await expect(room).toBeVisible();
  expect(new URL(page.url()).hash).toBe("#/");
  // Another screen.
  await justSetUp(page, mock);
  await hello(mock, agent("claude"));
  await page.getByRole("link", { name: "Projects" }).first().click();
  await expect(page).toHaveURL(/#\/projects$/);
  await mock.terminal();
  await page.waitForTimeout(400);
  await expect(page).toHaveURL(/#\/projects$/);
  // One of last week, which the computer brings along.
  await justSetUp(page, mock);
  await hello(mock, agent("claude"));
  await mock.terminal(FIRST, Date.now() - 7 * 86_400_000);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("My workspace");
  await page.waitForTimeout(400);
  expect(new URL(page.url()).hash).toBe("#/");
}

/** The link under the first reply: only where the hub takes a server, and gone with the first server or a second session. */
export async function addAServer(page: Page, mock: MockClient): Promise<void> {
  await justSetUp(page, mock);
  // An older hub: it says nothing about its passkeys, and nothing about what it takes.
  await mock.status({ passkeys: null, connects: null });
  await hello(mock, agent("claude"));
  await mock.terminal();
  await expect(page).toHaveURL(new RegExp(`#/s/${FIRST}$`));
  await mock.stream(FIRST, REPLY, 5);
  const chat = page.locator('[data-slot="session-screen"]');
  await expect(chat).toContainText("the largest one.");
  await expect(chat.locator(".box-state")).toHaveAttribute("data-quiet", "true");
  const link = chat.getByRole("link", { name: "Add a server" });
  await expect(link).toHaveCount(0);
  await mock.status({ connects: ["computer"] });
  await page.waitForTimeout(200);
  await expect(link).toHaveCount(0);
  await mock.status({ connects: ["computer", "server"] });
  await expect(link).toBeVisible();
  // 44 px to a thumb: it takes a tap a little over and under itself.
  const { x, y, width, height } = (await link.boundingBox())!;
  for (const at of [y - 4, y + height + 4]) expect(await page.evaluate(([px, py]) => document.elementFromPoint(px!, py!)?.getAttribute("data-slot"), [x + width / 2, at])).toBe("first-reply");
  await readable(page, chat, "the link under the first reply");
  await mock.terminal("a1c0f3d2-1b7e-4c55-9a10-6f2b8d4e0c21");
  await expect(link).toHaveCount(0);
  await mock.forgetSession("a1c0f3d2-1b7e-4c55-9a10-6f2b8d4e0c21");
  await page.reload();
  await expect(link).toBeVisible();
  await link.click();
  await expect(page).toHaveURL(/#\/machines\?connect=1$/);
  await page.goBack();
  await expect(link).toBeVisible();
  await mock.patchMachine({ provider: "own", state: "ready" });
  await expect(link).toHaveCount(0);
}
