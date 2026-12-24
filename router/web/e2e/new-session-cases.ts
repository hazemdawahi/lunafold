import type { Locator, Page } from "@playwright/test";
import { expect, idOf, leaveApp, openSignedIn, type MockClient } from "./fixtures.ts";
import { settled, VIOLET, WHITE } from "./kit-cases.ts";
import { css, cutNames, drawnAt, keyboardReachesAll, named, noSidewaysScroll, readable, stands, wants } from "./look.ts";
import { SCENE, type Scene } from "./mock/home.ts";
import { NS } from "./mock/ids.ts";

// New session (src/ui/sessions/NewSession.tsx) in cases that hold at every size: new-session.spec.ts runs them at 390x844
// in both phone browsers, new-session.laptop.spec.ts at 1440x900 and 820x1180.

export type Size = "phone" | "tablet" | "laptop";

export const SESSION = /#\/s\/[0-9a-f-]{36}$/;

/** New session: the whole screen of a phone, the main column from 768 px, a dialog to a screen reader. */
export const room = (page: Page) => page.getByRole("dialog", { name: "New session" });
export const words = (page: Page) => room(page).getByRole("textbox", { name: "What would you like to build?" });
export const start = (page: Page) => room(page).getByRole("button", { name: "Start", exact: true });
/** A field of the bar that opens a list: "Machine: build-box". */
export const field = (page: Page, label: string) => room(page).getByRole("button", { name: new RegExp(`^${label}: `) });
/** What the bar says, field by field: "Machine build-box". An old value on its way out is not what it says. */
export const bar = (page: Page) =>
  room(page)
    .locator('[data-slot="bar"] > *')
    .evaluateAll((els) =>
      els.map((el) => {
        const now = el.cloneNode(true) as Element;
        for (const gone of now.querySelectorAll("[data-gone]")) gone.remove();
        return [...now.children].map((part) => part.textContent!.replace(/\s+/g, " ").trim()).filter(Boolean).join(" ");
      }),
    );
/** What a start waits for: the first line of the prompt box. */
export const wait = (page: Page) => room(page).locator('[data-slot="start-wait"]');

const height = async (target: Locator) => Math.round((await target.boundingBox())!.height);

/** The room is there, and all that comes in with it stands at its place. */
export async function openRoom(page: Page): Promise<void> {
  await page.getByRole("button", { name: "New session" }).first().click();
  await settled(room(page));
  await room(page).evaluate((el) => Promise.all(el.getAnimations({ subtree: true }).map((a) => (a.effect?.getComputedTiming().iterations === Infinity ? null : a.finished.catch(() => null)))).then(() => undefined));
}

/**
 * The room's edges, [left, top, width, height], when it lies exactly on the main column and the sidebar stands still;
 * null while the sidebar opens or folds, or the room is not where the column is. Both are read in one look.
 */
export const roomOnItsColumn = (page: Page): Promise<number[] | null> =>
  page.evaluate(() => {
    const shell = document.querySelector('[data-slot="app-shell"]')!;
    const moving = shell.getAnimations({ subtree: true }).some((a) => a instanceof CSSTransition && /^(width|left|right)$/.test(a.transitionProperty));
    const [room, column] = ['[role="dialog"][aria-label="New session"]', '[data-slot="app-column"]'].map((q) => {
      const box = document.querySelector(q)!.getBoundingClientRect();
      return [box.left, box.top, box.width, box.height].map(Math.round);
    });
    return moving || room!.join() !== column!.join() ? null : room!;
  });

/** Picks a list's row: one tap, and the list goes by itself. */
export async function choose(page: Page, label: string, row: string | RegExp): Promise<void> {
  await field(page, label).click();
  const list = page.locator('[data-slot="pick-rows"]');
  await list.locator("[data-pick-row]").filter({ hasText: row }).first().click();
  await expect(list).toHaveCount(0);
}

/** Picks a folder of the linked one by its folders, as an owner does whose project has had no session yet. */
export async function workIn(page: Page, folder: string): Promise<void> {
  await field(page, "Project").click();
  const list = page.locator('[data-slot="pick-rows"]');
  await list.getByRole("button", { name: "Another folder" }).click();
  // From the project it opens at, up to the linked folder.
  const up = list.locator('[data-slot="folder-up"]');
  while ((await up.textContent()) !== "All projects") await up.click();
  await list.locator('[data-slot="folder-row"]').filter({ hasText: folder }).click();
  await list.getByRole("button", { name: `Work in ${folder}` }).click();
  await expect(list).toHaveCount(0);
  await expect(field(page, "Project")).toHaveAccessibleName(`Project: ${folder}`);
}

/** The computer that a new session would start on sleeps: one tap on a machine that is on, by its name. */
export async function runOn(page: Page, name = "cloud"): Promise<void> {
  await room(page).getByRole("group", { name: "Machines that are on" }).getByRole("button", { name }).click();
  await expect(field(page, "Machine")).toHaveAccessibleName(`Machine: ${name}`);
}

/** A part that is redone: not inside the old screens' wrapper and made of none of their class names. */
async function inTheNewLook(part: Locator): Promise<void> {
  expect(await part.evaluate((el) => el.closest(".lf-legacy") === null && el.querySelector(".lf-legacy, .btn, .field, .actions, .banner, .check, .input-card") === null)).toBe(true);
}

export const starts = async (mock: MockClient) => (await mock.log()).filter((r) => r.method === "POST" && r.path === "/v1/sessions").map((r) => r.body as Record<string, unknown>);
export const takenBack = async (mock: MockClient) => (await mock.log()).filter((r) => r.method === "DELETE").map((r) => r.path);

/** New session from the keyboard on: what it starts with, the permission mode, and a folder picked from the hub's own. */
export async function newSessionRoom(page: Page, mock: MockClient, size: Size, browserName: string): Promise<void> {
  await openSignedIn(page, mock);
  // The one New session button: the screen's own on a phone, the sidebar's from 768 px.
  const opener = page.getByRole("button", { name: "New session" });
  await opener.focus();
  await page.keyboard.press("Enter");
  const dialog = room(page);
  await settled(dialog);
  await inTheNewLook(dialog);
  await expect(dialog.getByRole("heading", { level: 1 })).toHaveText("What would you like to build?");
  // With a keyboard one types at once; a phone keeps its own down until the field is tapped.
  await expect(size === "phone" ? dialog : words(page)).toBeFocused();
  await expect(words(page)).toHaveAttribute("placeholder", "Fix the failing checkout test");
  // Where there is one agent and the hub names no models, both are said, and are no button that does nothing.
  expect((await bar(page)).map((f) => f.split(" ")[0])).toEqual(["Project", "Agent", "Machine", "Model"]);
  await expect(dialog.locator('[data-slot="bar"]').getByRole("button")).toHaveText([/^Project/, /^Machine/]);

  const phone = size === "phone";
  expect(await height(field(page, "Project"))).toBe(56);
  expect(await height(field(page, "Permissions"))).toBe(48);
  expect(await height(start(page))).toBe(phone ? 48 : 44);
  for (const name of ["Close", "Add a photo or a file"]) expect(await height(dialog.getByRole("button", { name })), name).toBe(44);
  expect(await css(start(page), "background-color")).toBe(VIOLET);
  expect(await css(start(page), "color")).toBe(WHITE);

  // The mode is the one that asks, and there is no "Agent default" (D-341): a session starts with one tap. Its hints are
  // the ones of a session's own mode picker, and promise no silence.
  await expect(field(page, "Permissions")).toHaveAccessibleName("Permissions: Ask me");
  await field(page, "Permissions").click();
  const modes = page.locator('[data-slot="mode-option"]');
  await expect(modes).toHaveText([
    "Ask meDefaultClaude asks before it edits a file or runs a command.",
    "Accept editsApproves edits and simple file commands. Other commands still ask you.",
    "PlanClaude reads and plans. It asks before it changes anything.",
    "Auto modeA second model checks each action before it runs.",
    "Bypass permissionsNo permission questions: Claude edits files and runs commands by itself.",
  ]);
  expect(await modes.evaluateAll((els) => els.map((el) => el.getAttribute("aria-pressed")))).toEqual(["true", "false", "false", "false", "false"]);
  await readable(page, page.locator('[data-slot="pick-rows"]'), "the modes");
  await modes.nth(1).click();
  await expect(field(page, "Permissions")).toHaveAccessibleName("Permissions: Accept edits");

  await readable(page, dialog, "New session");
  await named(dialog);
  // Every linked folder is offered, with its projects under its name. Escape closes the list alone.
  await field(page, "Project").click();
  const folders = page.locator('[data-slot="pick-rows"]');
  await expect(folders.locator('[role="group"] > p')).toHaveText(["Projects", "Notes"]);
  await page.keyboard.press("Escape");
  await expect(folders).toHaveCount(0);
  await expect(dialog).toBeVisible();
  // The folder comes from the hub's own: none is typed, so none can be wrong. It has had no session yet, and the
  // computer it would start on sleeps: nothing starts until the owner says where.
  await workIn(page, "docs");
  await expect(start(page)).toBeDisabled();
  await runOn(page);
  await noSidewaysScroll(page);
  // The panel shows the ring of its text field; every other control has its own.
  const panel = dialog.locator('[data-slot="new-session-form"]');
  await words(page).focus();
  const ringed = await css(panel, "box-shadow");
  await start(page).focus();
  expect(await css(panel, "box-shadow")).not.toBe(ringed);
  await words(page).evaluate((el) => el.setAttribute("disabled", ""));
  await keyboardReachesAll(page, dialog, browserName);
  await words(page).evaluate((el) => el.removeAttribute("disabled"));
  await dialog.getByRole("button", { name: "Close" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(opener).toBeFocused();
}

/** The wait for the session is the same dialog, and there the start can still be taken back. */
export async function theWaitInTheSameRoom(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock);
  const opener = page.getByRole("button", { name: "New session" });
  await opener.focus();
  await page.keyboard.press("Enter");
  const dialog = room(page);
  await choose(page, "Permissions", "Accept edits");
  await workIn(page, "docs");
  await runOn(page);
  // No machine takes the request until the owner takes it back.
  await mock.holdStarts();
  await dialog.evaluate((el) => el.setAttribute("data-seen", "the form"));
  const answered = page.waitForResponse((r) => new URL(r.url()).pathname === "/v1/sessions" && r.request().method() === "POST");
  await start(page).click();
  const request = (await (await answered).json()) as { requestId: string };
  // Exactly what the page shows, and nothing the hub does not know yet: a model.
  expect(await starts(mock)).toEqual([{ idempotencyKey: expect.any(String), agent: "claude", spaceId: NS, cwd: "docs", prompt: null, agentModeId: "acceptEdits", deviceId: await idOf(page, "cloud") }]);
  // The same dialog goes on as the first picture of the session, and says what it waits for.
  await expect(dialog).toHaveAttribute("data-seen", "the form");
  await expect(dialog).toHaveAttribute("data-step", "waiting");
  await inTheNewLook(dialog);
  await expect(wait(page)).toHaveText(/^Starting /);
  await expect(dialog).toBeFocused();
  await expect(words(page)).toHaveCount(0);
  await readable(page, dialog, "the start");
  await named(dialog);
  await noSidewaysScroll(page);
  await dialog.getByRole("button", { name: "Cancel" }).click();
  // Taken back once, and the form is there again as it was.
  await expect(words(page)).toBeVisible();
  expect(await takenBack(mock)).toEqual([`/v1/session-requests/${request.requestId}`]);
  await expect(field(page, "Project")).toHaveAccessibleName("Project: docs");
  await expect(field(page, "Permissions")).toHaveAccessibleName("Permissions: Accept edits");
  await dialog.getByRole("button", { name: "Close" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(opener).toBeFocused();
}

/**
 * A tap on New session before its code is there (the page was not idle yet, or the line is slow): the room's picture
 * answers at once, with the question and the panel in their places, and the room that takes its place stands exactly
 * there and comes in no second time. From the tap on no frame is without the room.
 */
export async function answeredBeforeItsCode(page: Page, mock: MockClient, size: Size): Promise<void> {
  await mock.home("busy");
  let arrive!: () => void;
  const held = new Promise<void>((done) => (arrive = done));
  await page.route("**/assets/newSession-*.js", async (route) => {
    await held;
    await route.continue();
  });
  await openSignedIn(page, mock);
  const opener = page.getByRole("button", { name: "New session" }).first();
  await opener.focus();
  await page.keyboard.press("Enter");
  const picture = page.locator('[data-slot="new-session-room"][data-waiting]');
  await expect(picture).toBeVisible();
  // It is the room's picture, no dialog yet: the button that opened it keeps the focus.
  await expect(room(page)).toHaveCount(0);
  await expect(opener).toBeFocused();
  await expect(picture.getByRole("heading", { level: 1 })).toHaveText("What would you like to build?");
  await expect(picture.locator('[data-slot="bar"] [aria-busy="true"]')).toHaveText(["Project", "Agent", "Machine", "Model"]);
  await expect(picture.getByRole("button", { name: "Start" })).toBeDisabled();
  await readable(page, picture, "New session before its code");
  await noSidewaysScroll(page);
  // Its way in is over: from here on nothing of it may fade or move again.
  await stands(page);

  const PARTS = ['[data-slot="moon-line"] h1','[data-slot="moon"]', '[data-slot="bar"]', "textarea", 'button[aria-label="Close"]'];
  const places = () =>
    page.evaluate((parts) => {
      const here = document.querySelector('[data-slot="new-session-room"]')!;
      const box = (el: Element) => [el.getBoundingClientRect()].map((b) => [b.left, b.top, b.width, b.height])[0]!;
      const start = [...here.querySelectorAll("button")].find((b) => b.textContent!.trim() === "Start")!;
      return [box(here), ...parts.map((q) => box(here.querySelector(q)!)), ...[...here.querySelectorAll('[data-slot="bar"] > *')].map(box), box(start)];
    }, PARTS);
  const before = await places();
  await page.evaluate(() => {
    const seen = { frames: 0, without: 0, again: 0 };
    Object.defineProperty(window, "__room", { value: seen });
    const look = () => {
      const here = document.querySelector('[data-slot="new-session-room"]');
      const parts = here ? [here, here.querySelector("h1"), here.querySelector('[data-slot="moon"]'), here.querySelector('[data-slot="new-session-waiting"], [data-slot="new-session-form"]')] : [];
      seen.frames++;
      if (!here) seen.without++;
      else if (parts.some((p) => !p || getComputedStyle(p).opacity !== "1" || !/^(none|0px)$/.test(getComputedStyle(p).translate))) seen.again++;
      requestAnimationFrame(look);
    };
    look();
  });

  arrive();
  const dialog = room(page);
  await expect(dialog).toBeVisible();
  await expect(picture).toHaveCount(0);
  // With a keyboard one types at once; a phone keeps its own down until the field is tapped.
  await expect(size === "phone" ? dialog : words(page)).toBeFocused();
  // The machine and the model are the ones that the project's last session ran with, by their exact names.
  await expect.poll(() => bar(page)).toEqual(["Project lunafold", "Agent Claude", "Machine build-box", "Model Opus 5.6"]);
  const after = await places();
  expect(after.length).toBe(before.length);
  // The same, but for the part of a pixel that the height of a font ends on.
  const moved = after.flatMap((b, i) => (b.some((n, k) => Math.abs(n - before[i]![k]!) > 1) ? [`${before[i]!.join(" ")} to ${b.join(" ")}`] : []));
  expect(moved).toEqual([]);
  await page.waitForTimeout(500);
  const watched = () => page.evaluate(() => (window as unknown as { __room: { frames: number; without: number; again: number } }).__room);
  await expect.poll(async () => (await watched()).frames).toBeGreaterThan(10);
  const seen = await watched();
  expect([seen.without, seen.again]).toEqual([0, 0]);
  // The room knows who opened it, although its picture stood between them.
  await dialog.getByRole("button", { name: "Close" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(opener).toBeFocused();
}

/**
 * New session opens over Home and closes again: the moon stands still, and at no moment are the big line of the one and of
 * the other read through each other.
 */
export async function noLineThroughAnother(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  await expect(page.locator('[data-slot="home-screen"]').getByRole("heading", { level: 1 })).toHaveText("My workspace");
  await page.evaluate(() => {
    const seen = { frames: 0, both: 0, moons: [] as string[] };
    Object.defineProperty(window, "__lines", { value: seen });
    const opacity = (el: Element | null): number => (el ? Number(getComputedStyle(el).opacity) * opacity(el.parentElement) : 1);
    const look = () => {
      const room = document.querySelector('[data-slot="new-session-room"]');
      if (room) {
        seen.frames++;
        // What is under the room shows as far as the room does not cover it.
        const under = 1 - opacity(room);
        seen.both = Math.max(seen.both, Math.min(under, opacity(room.querySelector("h1"))));
        const at = room.querySelector('[data-slot="moon"]')!.getBoundingClientRect();
        const place = [at.left, at.top].map((n) => Math.round(n * 10) / 10).join(" ");
        if (!seen.moons.includes(place)) seen.moons.push(place);
      }
      requestAnimationFrame(look);
    };
    look();
  });
  const moonOf = (scope: Locator) => scope.locator('[data-slot="moon"]').evaluate((el) => [el.getBoundingClientRect().left, el.getBoundingClientRect().top].map((n) => Math.round(n * 10) / 10).join(" "));
  const home = await moonOf(page.locator('[data-slot="home-screen"]'));
  await openRoom(page);
  await room(page).getByRole("button", { name: "Close" }).click();
  await expect(room(page)).toHaveCount(0);
  const seen = await page.evaluate(() => (window as unknown as { __lines: { frames: number; both: number; moons: string[] } }).__lines);
  expect(seen.frames).toBeGreaterThan(5);
  expect(seen.both).toBeLessThan(0.3);
  expect(seen.moons).toEqual([home]);
}

/** A busy day with two agents, each with its models, and four machines. */
export async function agentsWithModels(mock: MockClient): Promise<void> {
  await mock.home("busy");
  await mock.agents();
  await mock.models();
}

/**
 * A session starts as the owner says: one tap a pick, the value that changed is seen, and the request has all of them. The
 * next session of the project is as this one, without a pick.
 */
export async function pickEverything(page: Page, mock: MockClient): Promise<void> {
  await agentsWithModels(mock);
  await openSignedIn(page, mock);
  await openRoom(page);
  await expect.poll(() => bar(page)).toEqual(["Project lunafold", "Agent Claude", "Machine build-box", "Model Opus 5.6"]);
  await field(page, "Machine").click();
  const machines = page.locator('[data-slot="machine-option"]');
  // Computers first. What is not simply there says so, and cannot be picked; nothing says "Online".
  await expect(machines).toHaveText(["Studio MacBook", "MacBook AirAsleep", "build-box16 CPUs", "render-boxOffline"]);
  expect(await machines.evaluateAll((els) => els.map((el) => [el.tagName, el.querySelector('[data-slot="chosen"]') !== null]))).toEqual([["BUTTON", false], ["DIV", false], ["BUTTON", true], ["DIV", false]]);
  await readable(page, page.locator('[data-slot="pick-rows"]'), "the machines");
  await machines.first().click();
  await expect(page.locator('[data-slot="pick-rows"]')).toHaveCount(0);
  await expect(field(page, "Machine")).toHaveAccessibleName("Machine: Studio MacBook");
  await expect(field(page, "Machine").locator("[data-new]")).toHaveText("Studio MacBook");
  // A model brings its agent.
  await choose(page, "Model", "GPT-6.3 Astra");
  expect(await bar(page)).toEqual(["Project lunafold", "Agent Codex", "Machine Studio MacBook", "Model GPT-6.3 Astra"]);
  await words(page).fill("Write the release notes");
  await start(page).click();
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
  await expect(room(page)).toHaveCount(0);
  const [first] = await starts(mock);
  expect(first).toMatchObject({ agent: "codex", cwd: "lunafold", deviceId: await idOf(page, "Studio MacBook"), modelId: "gpt-6.3-astra" });
  await expect(page.locator('main [data-slot="session-bar"]')).toContainText("Studio MacBook");
}

/**
 * Every model stands in the list by its whole name with its version, and its grey note is in the line of the name, the
 * same way in every row. What is picked stands whole in the bar, here and at the top of the project.
 */
export async function modelsByTheirNames(page: Page, mock: MockClient, widths: readonly number[]): Promise<void> {
  await mock.picture();
  await openSignedIn(page, mock);
  await openRoom(page);
  await expect.poll(() => bar(page)).toEqual(["Project search-model", "Agent Codex", "Machine gpu-box", "Model GPT-6.3 Astra"]);
  await field(page, "Model").click();
  const rows = page.locator('[data-slot="pick-rows"] [data-slot="model-option"]');
  await expect(rows).toHaveText(["DefaultCodex picks", "Opus 5.6For hard, long work", "Sonnet 5.6For everyday work", "Haiku 5.5Quick answers", "GPT-6.3 AstraFor hard, long work", "GPT-6.2 SolFor everyday work"]);
  for (const width of widths) {
    await drawnAt(page, { width });
    const odd = await rows.evaluateAll((els) =>
      els.flatMap((el) => {
        const [name, note] = [...el.querySelector(".type-row")!.parentElement!.children].map((part) => part.getBoundingClientRect());
        const inLine = note && note.left > name!.right && note.top < name!.bottom && note.right < el.getBoundingClientRect().right;
        return inLine && name!.height < 30 ? [] : [`${el.textContent} at ${innerWidth}`];
      }),
    );
    expect(odd).toEqual([]);
  }
  await rows.filter({ hasText: "GPT-6.3 Astra" }).click();
  await expect(rows).toHaveCount(0);
  const whole = async (names: Locator) => {
    for (const width of widths) {
      await drawnAt(page, { width });
      expect(await cutNames(names), `at ${width}`).toEqual([]);
    }
  };
  expect(await bar(page)).toEqual(["Project search-model", "Agent Codex", "Machine gpu-box", "Model GPT-6.3 Astra"]);
  await whole(room(page).locator('[data-slot="bar"]'));
  await page.keyboard.press("Escape");
  await expect(room(page)).toHaveCount(0);
  await page.goto("/#/projects");
  await page.getByRole("main").getByRole("link", { name: "search-model" }).first().click();
  await expect(page.locator('[data-slot="project-screen"] [data-slot="session-row"]').first()).toBeVisible();
  const project = page.locator('[data-slot="choices"]');
  // A phone says them in New session alone (whatAProjectStartsWith).
  if (page.viewportSize()!.width < 768) return expect(project).toHaveCount(0);
  await expect(project.locator('[data-slot="field-value"] > :not([data-gone])')).toHaveText(["Codex", "gpu-box", "GPT-6.3 Astra"]);
  await whole(project);
}

/**
 * What a project's next session starts with stands beside the button that starts it: at the top of the project's page, and
 * on a phone, whose page has no such button, in New session alone. The values are whole words, and what is picked there New
 * session starts with, also when it is opened again.
 */
export async function whatAProjectStartsWith(page: Page, mock: MockClient): Promise<void> {
  await agentsWithModels(mock);
  await openSignedIn(page, mock, `/#/p/${NS}?root=lunafold`);
  await expect(page.locator('[data-slot="project-screen"] [data-slot="session-row"]').first()).toBeVisible();
  const phone = page.viewportSize()!.width < 768;
  const top = page.locator('[data-slot="choices"]');
  await expect(top).toHaveCount(phone ? 0 : 1);
  if (phone) await openRoom(page);
  const choices = phone ? room(page).locator('[data-slot="bar"]') : top;
  const values = choices.locator('[data-slot="field-value"] > :not([data-gone])');
  const project = phone ? ["lunafold"] : [];
  await expect(values).toHaveText([...project, "Claude", "build-box", "Opus 5.6"]);
  expect(await cutNames(choices)).toEqual([]);
  await choices.getByRole("button", { name: /^Machine: / }).click();
  await page.locator('[data-slot="machine-option"]').filter({ hasText: "Studio MacBook" }).click();
  await expect(values).toHaveText([...project, "Claude", "Studio MacBook", "Opus 5.6"]);
  expect(await cutNames(choices)).toEqual([]);
  if (phone) await room(page).getByRole("button", { name: "Close" }).click();
  await expect(room(page)).toHaveCount(0);
  await openRoom(page);
  expect(await bar(page)).toEqual(["Project lunafold", "Agent Claude", "Machine Studio MacBook", "Model Opus 5.6"]);
  if (!phone) return;
  // On the narrowest phone the machine's name gives way, never the agent's.
  await page.setViewportSize({ width: 320, height: 640 });
  expect(await cutNames(choices)).not.toContain("Claude");
  await noSidewaysScroll(page);
}

/** The machine used last sleeps: nothing is picked in its place, and the ones that are on are one tap each. */
export async function pickWhereItRuns(page: Page, mock: MockClient): Promise<void> {
  await agentsWithModels(mock);
  // In lunafold the last session is on the computer now.
  await mock.forgetSession(SCENE.sync);
  await mock.forgetSession(SCENE.upgrade);
  await mock.patchDevice("laptop", { presence: "sleeping" });
  await openSignedIn(page, mock, `/#/p/${NS}?root=lunafold`);
  await openRoom(page);
  await expect(field(page, "Machine")).toHaveAccessibleName("Machine: Pick one");
  const note = room(page).locator('[data-slot="machine-note"]');
  await expect(note.locator("p")).toHaveText("Studio MacBook is asleep. Pick where this one runs.");
  await expect(start(page)).toBeDisabled();
  const there = note.getByRole("group", { name: "Machines that are on" }).getByRole("button");
  await expect(there).toHaveText(["build-box"]);
  await readable(page, room(page), "a machine that sleeps");
  await there.click();
  await expect(note).toHaveCount(0);
  await expect(field(page, "Machine")).toHaveAccessibleName("Machine: build-box");
  await start(page).click();
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
  const [first] = await starts(mock);
  expect(first).toMatchObject({ cwd: "lunafold", deviceId: await idOf(page, "build-box") });
}

/**
 * A machine may take its time with the first word: the hub keeps the prompt in the session's queue until then. The
 * session's page has the owner's words at their place all the same, says what it waits for, and draws them once: the
 * element that stood there is the one that stays when their record comes.
 */
export async function theFirstWordComesLate(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await mock.lateFirst(6000);
  await openSignedIn(page, mock);
  await openRoom(page);
  await words(page).fill("Sort the results by price");
  await start(page).click();
  // Where they stand once they have gone up.
  const bubble = room(page).locator('[data-slot="start-message"]');
  await settled(bubble);
  const before = (await bubble.locator(".you-words").boundingBox())!;
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
  await expect(room(page)).toHaveCount(0, { timeout: 3000 });
  const main = page.locator('main [data-slot="session-screen"]');
  const said = main.locator('[data-slot="msg-user"]');
  await expect(said).toHaveText("Sort the results by price");
  await settled(main);
  const after = (await said.locator(".you-words").boundingBox())!;
  expect([after.x, after.y, after.width].map(Math.round)).toEqual([before.x, before.y, before.width].map(Math.round));
  // It is a message, not one that waits over the box, and nobody asks for a first one.
  await expect(main.locator('[data-slot="queue-item"]')).toHaveCount(0);
  await expect(main.getByText("No messages yet")).toHaveCount(0);
  await expect(main.getByText(/^Waiting for /)).toBeVisible();
  await said.evaluate((el) => el.setAttribute("data-seen", ""));
  await expect(main.locator('[data-slot="msg-assistant"]')).toContainText("Done", { timeout: 15_000 });
  await expect(said).toHaveCount(1);
  await expect(said).toHaveAttribute("data-seen", "");
  await expect(main.getByText(/^Waiting for /)).toHaveCount(0);
}

/** "@" names a file of the folder that is picked, and "/" says what it will do: the lists of a session's own box. */
export async function namesAFile(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock);
  await openRoom(page);
  await workIn(page, "docs");
  // Its computer sleeps: with the machine picked, the form is as high as on any other day.
  await runOn(page);
  const box = words(page);
  await box.click();
  await page.keyboard.type("Read @");
  const list = page.getByRole("listbox", { name: "Files" });
  await expect(list.getByRole("option").first()).toBeVisible();
  const names = await list.getByRole("option").allTextContents();
  expect(names).toContain("hello.txt");
  // It hangs right under the line that is typed, over all that is there, and inside the window, once it has come up to its place.
  await settled(list);
  const [field, hung] = [(await box.boundingBox())!, (await list.boundingBox())!];
  expect(hung.y - field.y).toBeGreaterThan(30);
  expect(hung.y - field.y).toBeLessThan(70);
  expect(hung.x + hung.width).toBeLessThanOrEqual(page.viewportSize()!.width);
  expect(hung.y + hung.height).toBeLessThanOrEqual(page.viewportSize()!.height);
  expect(await list.getByRole("option").evaluateAll((els) => els.filter((el) => el.contains(document.elementFromPoint(el.getBoundingClientRect().left + 30, el.getBoundingClientRect().top + 23))).length)).toBeGreaterThan(1);
  await readable(page, list, "the files");
  await expect(box).toHaveAttribute("aria-activedescendant", (await list.getByRole("option", { selected: true }).getAttribute("id"))!);
  // Escape puts the list away and nothing else; another word opens it again.
  await page.keyboard.press("Escape");
  await expect(list).toHaveCount(0);
  await expect(room(page)).toBeVisible();
  await page.keyboard.type("pl");
  await expect(list).toHaveCount(0);
  for (let i = 0; i < 3; i++) await page.keyboard.press("Backspace");
  await page.keyboard.type("@he");
  await expect(list.getByRole("option")).toHaveText(["hello.txt"]);
  // After many lines there is no room under the last one: the list goes over it, and hides nothing that is typed.
  await box.fill(`${"A line\n".repeat(30)}@`);
  await page.keyboard.press("End");
  await expect(list.getByRole("option").first()).toBeVisible();
  await settled(list);
  const last = (await box.boundingBox())!;
  const over = (await list.boundingBox())!;
  const phone = page.viewportSize()!.width < 768;
  if (!phone) expect(over.y).toBeGreaterThan(last.y);
  expect(over.y).toBeGreaterThanOrEqual(0);
  expect(over.y + over.height).toBeLessThanOrEqual(page.viewportSize()!.height);
  await box.fill("Read @he");
  await page.keyboard.press("End");
  await expect(list.getByRole("option")).toHaveText(["hello.txt"]);
  // Enter takes the file, where it would start the session otherwise, and the text goes on behind it.
  await page.keyboard.press("Enter");
  await page.keyboard.type("aloud");
  await expect(box).toHaveValue("Read @hello.txt aloud");
  await expect(list).toHaveCount(0);
  expect(await starts(mock)).toEqual([]);
  await box.fill("");
  await page.keyboard.type("/");
  await expect(page.getByRole("status").filter({ hasText: "The agent names its commands once it runs." })).toBeVisible();
}

/** The hub goes out of reach and comes back: one line in the row of the way out says so, and nothing moves. */
export async function awayMovesNothing(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  await openRoom(page);
  await words(page).fill("Sort the results by price");
  const places = () => room(page).evaluate((el) => ["h1", '[data-slot="new-session-form"]', "textarea", 'button[aria-label="Close"]'].map((q) => [el.querySelector(q)!.getBoundingClientRect()].map((b) => [b.left, b.top, b.width, b.height].map(Math.round).join(" "))[0]));
  const before = await places();
  await mock.offline(true);
  const line = room(page).locator('[data-slot="offline-line"]');
  await expect(line).toBeVisible({ timeout: 20_000 });
  expect(await places()).toEqual(before);
  const [at, close] = [(await line.boundingBox())!, (await room(page).getByRole("button", { name: "Close" }).boundingBox())!];
  // Beside the way out, and over nothing: neither that button nor the big line.
  expect(at.x >= close.x + close.width || at.x + at.width <= close.x).toBe(true);
  expect(at.y + at.height).toBeLessThanOrEqual((await room(page).getByRole("heading", { level: 1 }).boundingBox())!.y);
  await readable(page, line, "the hub is away");
  await noSidewaysScroll(page);
  await mock.offline(false);
  // The page asks again by itself, too: the line can be gone before the tap.
  await line.getByRole("button", { name: "Try again" }).click({ timeout: 3000 }).catch(() => undefined);
  await expect(line).toHaveCount(0, { timeout: 20_000 });
  expect(await places()).toEqual(before);
}

/**
 * The words are in sight from the tap to the session: no frame is without them, and the session's own page has them at
 * the very place where they stood before.
 */
export async function neverWithoutTheWords(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  await openRoom(page);
  const text = "Sort the results by price";
  await words(page).fill(text);
  await page.evaluate((text) => {
    const seen: { blank: string[]; frames: number; places: Record<string, string> } = { blank: [], frames: 0, places: {} };
    Object.defineProperty(window, "__words", { value: seen });
    /** What is left of an element's opacity under everything that holds it. */
    const opacity = (el: Element | null): number => (el ? Number(getComputedStyle(el).opacity) * opacity(el.parentElement) : 1);
    const look = () => {
      const places = [...document.querySelectorAll<HTMLElement>('[data-slot="new-session-form"] textarea, [data-slot="start-message"], [data-slot="msg-user"]')];
      const shown = places.filter((el) => {
        const r = el.getBoundingClientRect();
        return (el instanceof HTMLTextAreaElement ? el.value : el.textContent!).trim() === text && r.height > 0 && r.top >= 0 && r.bottom <= innerHeight && opacity(el) > 0;
      });
      seen.frames++;
      // Two that fade over each other are one to the eye.
      if (shown.reduce((sum, el) => sum + opacity(el), 0) < 0.35) {
        const what = places.map((el) => `${el.dataset.slot ?? "form"} ${opacity(el).toFixed(2)} at ${Math.round(el.getBoundingClientRect().top)}: ${el instanceof HTMLTextAreaElement ? el.value : el.textContent}`);
        seen.blank.push(`frame ${seen.frames}, ${location.hash.slice(0, 4)}, room ${document.querySelector('[data-slot="new-session-room"]')?.getAttribute("data-step") ?? "gone"}: ${what.join(" | ")}`);
      }
      for (const el of shown) {
        const bubble = el.querySelector<HTMLElement>(".you-words");
        if (!bubble) continue;
        const r = bubble.getBoundingClientRect();
        seen.places[el.dataset.slot!] = [r.top, r.right, r.width, r.height].map(Math.round).join(" ");
      }
      requestAnimationFrame(look);
    };
    look();
  }, text);
  await start(page).click();
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
  await expect(room(page)).toHaveCount(0, { timeout: 10_000 });
  await expect(page.locator('main [data-slot="msg-assistant"]')).toContainText("Done");
  const seen = await page.evaluate(() => (window as unknown as { __words: { blank: string[]; frames: number; places: Record<string, string> } }).__words);
  // One frame of a machine that stands still for a moment is nothing that an eye sees. The log of the run says what stood there.
  if (seen.blank.length > 0) console.log(`WITHOUT THE WORDS: ${seen.blank.join("\n")}`);
  expect(seen.blank.length, seen.blank.join("\n")).toBeLessThanOrEqual(1);
  expect(seen.frames).toBeGreaterThan(5);
  expect(seen.places["start-message"]).toBeTruthy();
  expect(seen.places["msg-user"]).toBe(seen.places["start-message"]);
}

/**
 * A picture of every state of New session, each on a hub and a page that are new: before its code and before the hub's
 * first word, the form and its lists, the start and what holds it up, the first day, and what it says when something
 * fails. `take` writes the picture of a scene; `LF_SHOTS_ONLY=new-session-list` takes only the scenes that begin so.
 */
export async function newSessionPictures(page: Page, mock: MockClient, take: (scene: string) => Promise<void>): Promise<void> {
  const text = "Sort the results by price";
  /** A day on a new hub, and the page signed in at `at` with nothing remembered. `hub` changes the day first. */
  const day = async (scene: Scene, hub: () => Promise<unknown> = async () => undefined, at = "/") => {
    await leaveApp(page);
    await page.evaluate(() => localStorage.clear());
    await mock.reset();
    await page.context().clearCookies();
    await mock.home(scene);
    await hub();
    await openSignedIn(page, mock, at);
  };
  /** Two agents, each with its models. */
  const picks = async () => {
    await mock.agents();
    await mock.models();
  };
  const typed = async () => {
    await openRoom(page);
    await words(page).fill(text);
  };
  const rows = page.locator('[data-slot="pick-rows"]');

  // Loading: the room before its code is there, and its fields before the hub has said a word.
  if (wants("new-session-before-code")) {
    let arrive!: () => void;
    const held = new Promise<void>((done) => (arrive = done));
    const code = "**/assets/newSession-*.js";
    await day("busy", () =>
      page.route(code, async (route) => {
        await held;
        await route.continue();
      }),
    );
    await page.getByRole("button", { name: "New session" }).first().click();
    await settled(page.locator('[data-slot="new-session-room"][data-waiting]'));
    await take("new-session-before-code");
    arrive();
    await settled(room(page));
    await page.unroute(code);
  }
  if (wants("new-session-loading")) {
    await day("busy");
    await leaveApp(page);
    await page.evaluate(() => localStorage.removeItem("lunafold.last"));
    await mock.delay(60_000);
    await mock.delay(0, { path: "/v1/auth/me" });
    await page.goto("/");
    await openRoom(page);
    await expect(room(page).locator('[data-slot="slow-line"]')).toBeVisible();
    await take("new-session-loading");
    await mock.delay(0);
  }

  // Loaded: the form as it opens, with words and the models of two agents, and each of its lists.
  if (wants("new-session-form")) {
    await day("busy");
    await openRoom(page);
    await take("new-session-form");
  }
  if (wants("new-session-typed")) {
    await day("busy", picks);
    await typed();
    await take("new-session-typed");
  }
  for (const [list, label] of [["project", "Project"], ["agent", "Agent"], ["machine", "Machine"], ["model", "Model"], ["mode", "Permissions"]] as const) {
    const folders = list === "project" && wants("new-session-list-folders");
    if (!wants(`new-session-list-${list}`) && !folders) continue;
    await day("busy", picks);
    await typed();
    await field(page, label).click();
    await expect(rows.locator("[data-pick-row]").first()).toBeVisible();
    if (wants(`new-session-list-${list}`)) await take(`new-session-list-${list}`);
    if (!folders) continue;
    await rows.getByRole("button", { name: "Another folder" }).click();
    await expect(rows.locator('[data-slot="folder-row"]').first()).toBeVisible();
    await take("new-session-list-folders");
  }
  if (wants("new-session-names-a-file")) {
    await day("busy", picks);
    await openRoom(page);
    await words(page).click();
    await page.keyboard.type("Say what changed in @");
    await expect(page.getByRole("listbox", { name: "Files" }).getByRole("option").first()).toBeVisible();
    await take("new-session-names-a-file");
  }
  if (wants("new-session-changed")) {
    await day("busy", picks);
    await typed();
    await choose(page, "Machine", "Studio MacBook");
    await expect(field(page, "Machine").locator("[data-new]")).toHaveText("Studio MacBook");
    await take("new-session-changed");
  }
  if (wants("new-session-pick-machine")) {
    // The machine used last in the project sleeps: nothing is picked in its place.
    const hub = async () => {
      await picks();
      await mock.forgetSession(SCENE.sync);
      await mock.forgetSession(SCENE.upgrade);
      await mock.patchDevice("laptop", { presence: "sleeping" });
    };
    await day("busy", hub, `/#/p/${NS}?root=lunafold`);
    await typed();
    await expect(room(page).locator('[data-slot="machine-note"]')).toBeVisible();
    await take("new-session-pick-machine");
  }

  // The start: on its way, held up by its machine, and asked about its folder's own commands.
  const started = async () => {
    await typed();
    await start(page).click();
    await expect(room(page)).toHaveAttribute("data-step", /^(waiting|trust)$/);
  };
  if (wants("new-session-start")) {
    await day("busy", () => mock.holdStarts());
    await started();
    await expect(wait(page)).toBeVisible();
    await settled(room(page).locator(".dock"));
    // A picture puts what moves without an end back to its beginning: the gold line stands still on its way instead.
    await page.evaluate(() => {
      for (const a of document.getAnimations()) if (a.effect?.getComputedTiming().iterations === Infinity) Object.assign(a, { currentTime: 1100, playbackRate: 0 });
    });
    await take("new-session-start");
  }
  if (wants("new-session-held")) {
    const hub = async () => {
      await picks();
      await mock.holdStarts("machine_start_failed");
    };
    await day("busy", hub);
    await started();
    await expect(room(page).getByRole("button", { name: /^Start on / }).first()).toBeVisible();
    await take("new-session-held");
  }
  if (wants("new-session-trust")) {
    const commands = [
      { group: "hooks", count: 2, names: ["PreToolUse", "PostToolUse"] },
      { group: "mcp", count: 3, names: ["github", "postgres", "sentry"] },
    ];
    await day("busy", () => mock.folderCommands("shop", { groups: commands, changes: [] }), `/#/p/${NS}?root=shop`);
    await started();
    await expect(room(page).locator('[data-slot="trust-card"]')).toBeVisible();
    await take("new-session-trust");
  }

  // Empty: the first day, with no session and no project yet.
  if (wants("new-session-first")) {
    await day("first");
    await openRoom(page);
    await take("new-session-first");
  }

  // Failing: a start the hub did not take, a folder list that did not come, and no way to the hub.
  if (wants("new-session-failed")) {
    await day("busy", () => mock.fail({ method: "POST", path: "/v1/sessions", status: 503, code: "unavailable", times: 9 }));
    await typed();
    await start(page).click();
    await expect(room(page).getByRole("alert")).toBeVisible({ timeout: 20_000 });
    await take("new-session-failed");
  }
  if (wants("new-session-folders-failed")) {
    await day("busy");
    await typed();
    await field(page, "Project").click();
    await mock.fail({ method: "GET", path: `/v1/ns/${NS}/*`, status: 503, code: "unavailable", times: 9 });
    await rows.getByRole("button", { name: "Another folder" }).click();
    await expect(rows.getByRole("alert")).toBeVisible({ timeout: 20_000 });
    await take("new-session-folders-failed");
  }
  if (wants("new-session-offline")) {
    await day("busy");
    await typed();
    await mock.offline(true);
    await expect(room(page).locator('[data-slot="offline-line"]')).toBeVisible({ timeout: 20_000 });
    await take("new-session-offline");
    await mock.offline(false);
  }
}
