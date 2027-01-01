import type { Locator, Page } from "@playwright/test";
import { expect, leaveApp, openSignedIn, test, UNLOCK, type MockClient } from "./fixtures.ts";
import { copyOf, openedLate, SHIFT_MAX } from "./loading-cases.ts";
import { keyboardReachesAll, named, noSidewaysScroll, readable, shot, stands, wants, wholeShot, type Size } from "./look.ts";
import { DASHBOARD_SCENES, HARD_NAMES, type DashboardScene } from "./mock/dashboard.ts";
import { NS, S_MAIN } from "./mock/ids.ts";

// The first screen of the page without sessions of our own (contracts/DECISIONS.md D-1060 to D-1064): is everything up to
// date, what needs a yes, what runs, the projects and the machines. In cases that hold at every size: dashboard.spec.ts runs
// them in both phone browsers, dashboard.laptop.spec.ts at 1440x900.

export const screen = (page: Page) => page.locator('[data-slot="workspace-screen"]');
const title = (page: Page) => screen(page).getByRole("heading", { name: "My workspace", level: 1, exact: true });
const line = (page: Page) => screen(page).locator('[data-slot="workspace-state"]');
const part = (page: Page, name: string) => screen(page).getByRole("region", { name, exact: true });
const rows = (page: Page) => part(page, "Projects").locator('[data-slot="project-row"]');
const machines = (page: Page) => part(page, "Machines").locator('[data-slot="machine-row"]');
const machine = (page: Page, name: string) => machines(page).filter({ has: page.getByRole("link", { name, exact: true }) });
const jobs = (page: Page) => screen(page).locator('[data-slot="job-line"]');
const job = (page: Page, name: string, on: string) => screen(page).getByRole("listitem", { name: `${name} on ${on}`, exact: true });
const asks = (page: Page) => screen(page).locator('[data-slot="workspace-asks"]');
/** What needs him, one part each: a card, or a line that opens to one. */
const cards = (page: Page) => asks(page).locator('[data-part="needs"]').getByRole("region").filter({ visible: true });
const values = (page: Page) => screen(page).locator('[data-slot="values-ask"]');
const back = (page: Page) => page.locator('[data-slot="app-main"] [data-slot="back-link"]');
const FINE = "Everything is up to date.";

async function open(page: Page, mock: MockClient, scene: DashboardScene): Promise<void> {
  await mock.dashboard(scene);
  await openSignedIn(page, mock);
  await expect(title(page)).toBeVisible();
  await expect(machines(page).first()).toBeVisible();
}

/** What stands at the place of each project, by its name. */
const places = async (page: Page): Promise<Record<string, string>> =>
  Object.fromEntries(await rows(page).evaluateAll((all) => all.map((r) => [r.querySelector("a")!.textContent, r.querySelector('[data-slot="project-place"]')!.textContent])));

/** A day on which all is well: one calm sentence, the projects and where they are, the machines, and nothing else. */
export async function allIsWell(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "well");
  await expect(line(page)).toHaveText(FINE);
  await expect(line(page).getByRole("link")).toHaveCount(0);
  await expect(screen(page).getByRole("heading")).toHaveText(["My workspace", "Projects", "Machines"]);
  await expect(asks(page)).toHaveCount(0);
  await expect(part(page, "Projects")).toContainText("Open with any tool");
  // Every computer has all of them, and the server has the two that ran there.
  const [everywhere, there] = ["All computers", "All computers + gpu-box"];
  expect(await places(page)).toEqual({ "ml-training": there, backend: there, dashboard: everywhere, website: everywhere });
  await expect(rows(page).getByRole("link")).toHaveText(["ml-training", "backend", "dashboard", "website"]);
  await expect(machines(page).getByRole("link")).toHaveText(["MacBook Air", "My PC", "gpu-box"]);
  await expect(machines(page).locator('[data-slot="machine-word"]')).toHaveText(["On", "On", "On"]);
  await expect(machine(page, "My PC")).toContainText("RTX 4090");
  await expect(machine(page, "gpu-box")).toContainText("H100");
  // No tabs and no side list, and one gear at every size.
  await expect(page.getByRole("navigation")).toHaveCount(0);
  await expect(screen(page).getByRole("link", { name: "Settings", exact: true }).filter({ visible: true })).toHaveCount(1);
  // One column on a phone; from 768 px the two lists begin at the same height.
  const [left, right] = [(await part(page, "Projects").boundingBox())!, (await part(page, "Machines").boundingBox())!];
  if (page.viewportSize()!.width < 768) {
    expect(right.y).toBeGreaterThan(left.y + left.height);
    expect(right.x).toBe(left.x);
  } else {
    expect(right.y).toBe(left.y);
    expect(right.x).toBeGreaterThan(left.x + left.width);
  }
  await noSidewaysScroll(page);
}

/** Each thing that can be with the files of the machines: the one sentence, where a tap on it leads, and the word at a machine. */
const SENTENCES: ReadonlyArray<{ scene: DashboardScene; says: string; to?: string; at?: [machine: string, word: string] }> = [
  { scene: "asleep", says: FINE, at: ["MacBook Air", "Asleep"] },
  { scene: "away-files", says: "3 files are only on MacBook Air. They come when it is on.", at: ["MacBook Air", "Asleep"] },
  { scene: "folder-missing", says: "The folder dev is missing on My PC.", to: "My PC", at: ["My PC", "Its folder is missing"] },
  { scene: "storage-full", says: "41,200 files wait for room in your hub.", at: ["MacBook Air", "On"] },
  { scene: "moving", says: "Getting 212 files.", at: ["gpu-box", "On"] },
  { scene: "unknown", says: "", at: ["My PC", "On"] },
  // Its card stands right under it.
  { scene: "delete", says: "A big delete on My PC waits for your answer." },
  { scene: "one-computer", says: FINE, at: ["MacBook Air", "On"] },
];

export async function oneSentence(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "well");
  const top = async () => (await part(page, "Projects").boundingBox())!.y;
  const calm = await top();
  for (const { scene, says, to, at } of SENTENCES) {
    await test.step(scene, async () => {
      await mock.dashboard(scene);
      await expect(line(page)).toHaveText(says);
      if (at) await expect(machine(page, at[0]).locator('[data-slot="machine-word"]')).toHaveText(at[1]);
      await expect(line(page).getByRole("link")).toHaveCount(to ? 1 : 0);
      if (to) {
        const [link, row] = [line(page).getByRole("link"), machine(page, to).getByRole("link")];
        expect(await link.getAttribute("href")).toBe(await row.getAttribute("href"));
      }
      // A line of one row has its room also while nobody knows: nothing under it moves for that.
      if (scene === "unknown") await expect.poll(top).toBe(calm);
    });
  }
}

/** The sentence follows the machines, and goes with the connection: a page that is not there does not say that all is well. */
export async function neverCalmWithoutTheHub(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "well");
  await expect(line(page)).toHaveText(FINE);
  await mock.patchDevice("machine", { fileSync: { reportedAt: Date.now(), state: "moving", up: 1, down: 0 } });
  await expect(line(page)).toHaveText("Sending 1 file.");
  await mock.patchDevice("machine", { fileSync: { reportedAt: Date.now(), state: "in_sync", up: 0, down: 0 } });
  await expect(line(page)).toHaveText(FINE);
  await expect.poll(() => page.evaluate(() => localStorage.getItem("lunafold.last") !== null), { timeout: 10_000 }).toBe(true);

  await mock.offline(true);
  await expect(line(page)).toHaveText("");
  // What it knew stays.
  await expect(rows(page)).toHaveCount(4);
  await mock.offline(false);
  await expect(line(page)).toHaveText(FINE, { timeout: 20_000 });

  // The copy of last time shows the lists at once, and says nothing about today.
  await mock.delay(4000);
  await page.reload();
  await expect(rows(page)).toHaveCount(4);
  await expect(line(page)).not.toContainText(FINE);
  await mock.delay(0);
  await expect(line(page)).toHaveText(FINE, { timeout: 20_000 });
}

/** One computer and no server: its name is the place, and nothing speaks of what is not there. */
export async function oneComputer(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "one-computer");
  await expect(machines(page)).toHaveCount(1);
  expect(new Set(Object.values(await places(page)))).toEqual(new Set(["MacBook Air"]));
  await expect(screen(page)).not.toContainText(/server/i);
}

/** An empty folder says what to do, in one line each, with the folder's own name. */
export async function emptyFolder(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "empty");
  await expect(rows(page)).toHaveCount(0);
  await expect(screen(page).locator('[data-slot="no-project"] p')).toHaveText(["What you put into dev syncs by itself. A git repository in it shows here as a project.", "Open with any tool."]);
  await expect(line(page)).toHaveText(FINE);
  // The first one that comes takes its place.
  await mock.projects([{ root: "shop" }]);
  await expect(rows(page).getByRole("link")).toHaveText(["shop"]);
  await expect(screen(page).locator('[data-slot="no-project"]')).toHaveCount(0);
}

/** The minute after setup: the computer has not said hello, and the page claims nothing. */
export async function firstMinute(page: Page, mock: MockClient): Promise<void> {
  await mock.home("setup");
  await mock.projects([]);
  await openSignedIn(page, mock);
  await expect(screen(page).locator('[data-slot="no-project"]')).toHaveText("MacBook Pro is connecting. That takes a few seconds.");
  await expect(line(page)).toHaveText("");
  await mock.patchDevice("laptop", { presence: "online", lastSeenAt: Date.now(), fileSync: { reportedAt: Date.now(), state: "in_sync", up: 0, down: 0 } });
  await expect(screen(page).locator('[data-slot="no-project"]')).toContainText("What you put into dev syncs by itself. A git repository in it shows here as a project.");
  await expect(line(page)).toHaveText(FINE);
}

/** Sixty projects with hard names: the last used, the way to the rest, and nothing wider than the window. */
export async function manyProjects(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "many");
  const shown = page.viewportSize()!.width < 768 ? 8 : 10;
  await expect(rows(page)).toHaveCount(shown);
  // The name is whole for a screen reader, also where the row cuts it.
  await expect(rows(page).getByRole("link").first()).toHaveText(HARD_NAMES[0]!);
  for (const [i, name] of HARD_NAMES.entries()) await expect(rows(page).nth(i)).toContainText(name);
  // Each place stands whole: only a name may be cut.
  expect(await rows(page).locator('[data-slot="project-place"]').evaluateAll((all) => all.filter((el) => el.scrollWidth > el.clientWidth + 1).length)).toBe(0);
  await noSidewaysScroll(page);
  await part(page, "Projects").getByRole("link", { name: `${60 - shown} more projects`, exact: true }).click();
  await expect(page.locator('[data-slot="projects-screen"] h1')).toHaveText("Projects");
  await expect(page.locator('[data-slot="projects-screen"] [data-slot="project-row"]').filter({ hasText: "project-54" })).toHaveCount(1);
  await noSidewaysScroll(page);
}

/** The page of all projects finds one of sixty while one types, in any script, and the keyboard goes on into what it found. */
export async function findsAProject(page: Page, mock: MockClient): Promise<void> {
  await mock.dashboard("many");
  await openSignedIn(page, mock, "/#/projects");
  const list = page.locator('[data-slot="projects-screen"]');
  const found = list.locator('[data-slot="project-row"] [data-row-link]');
  const field = list.getByRole("searchbox", { name: "Search projects", exact: true });
  await expect(found.filter({ hasText: "project-54" })).toBeVisible();
  await field.fill("project-31");
  await expect(found).toHaveText(["project-31"]);
  await field.fill(HARD_NAMES[2]!.slice(0, 4));
  await expect(found).toHaveText([HARD_NAMES[2]!]);
  await field.fill("no such thing");
  await expect(found).toHaveCount(0);
  await expect(list.getByRole("status")).toBeVisible();
  await readable(page, list, "nothing found");
  await list.getByRole("button", { name: "Clear the search" }).click();
  await expect(field).toBeFocused();
  await page.keyboard.type("bakery");
  await expect(found).toHaveText([HARD_NAMES[0]!]);
  await page.keyboard.press("ArrowDown");
  await expect(found).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.locator('[data-slot="app-main"] h1')).toHaveText(HARD_NAMES[0]!);
  await noSidewaysScroll(page);
}

/** Three servers: each project says which of them have it, and the one without a project says so, here, in the list and on its page. */
export async function threeServers(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "servers");
  expect(await places(page)).toEqual({ "ml-training": "All computers + gpu-box + render-box", backend: "All computers + gpu-box", dashboard: "All computers", website: "All computers + render-box" });
  await expect(machines(page).getByRole("link")).toHaveText(["MacBook Air", "My PC", "gpu-box", "render-box", "spare-box"]);
  const empty = "No projects yet.";
  await expect(screen(page).getByText(empty)).toHaveCount(1);
  await expect(machine(page, "spare-box")).toContainText(empty);
  // With letters twice as large a fact goes under the name, and the name stands whole.
  const letters = (size: string) => page.evaluate((s) => document.documentElement.style.setProperty("font-size", s, "important"), size);
  await letters("32px");
  for (const name of ["gpu-box", "render-box", "spare-box"]) expect(await machine(page, name).getByRole("link").evaluate((a) => a.scrollWidth - a.clientWidth), name).toBeLessThanOrEqual(1);
  await noSidewaysScroll(page);
  await letters("");
  await part(page, "Machines").getByRole("link", { name: "Machines", exact: true }).click();
  const list = page.locator('[data-slot="machines-screen"]');
  for (const name of ["gpu-box", "render-box", "spare-box"]) await expect(list.getByRole("link", { name, exact: true })).toBeVisible();
  await list.getByRole("link", { name: "spare-box", exact: true }).click();
  await expect(page.locator('[data-slot="machine-page"] h1')).toHaveText("spare-box");
  await expect(page.locator('[data-slot="machine-page"]')).toContainText(empty);
}

/** His sentence: the model trains on the desktop, the tests run on the server, and the MacBook is closed. */
export async function twoJobs(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "two-jobs");
  await expect(line(page)).toHaveText(FINE);
  await expect(part(page, "Running now")).toBeVisible();
  await expect(jobs(page)).toHaveCount(2);
  await expect(job(page, "python train.py", "My PC")).toContainText("64 of 100");
  await expect(job(page, "pytest", "gpu-box")).toContainText("3 min");
  await expect(machine(page, "MacBook Air")).toContainText("Asleep");
  await expect(asks(page)).toHaveCount(0);
}

/** The names of the lines in sight, from the top. */
const jobNames = (page: Page) => jobs(page).locator("[data-row-link]").allTextContents();

/** Five jobs: what needs a yes, what failed, what runs. The first one leads to its card, one unlock gives the values, and the card says what comes next. */
export async function fiveJobs(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "five-jobs");
  await expect(part(page, "Running now")).toBeVisible();
  await expect.poll(() => jobNames(page)).toEqual(["npm run import", "npm run migrate", "pytest"]);
  await expect(job(page, "npm run migrate", "My PC")).toContainText("failed after 1 min");
  await expect(values(page)).toHaveCount(1);
  await expect(values(page).getByRole("heading")).toHaveText("Give dashboard its 3 values?");
  await expect(values(page)).toContainText("gpu-box");
  await job(page, "npm run import", "gpu-box").getByRole("link", { name: "waits for its values", exact: true }).click();
  await expect(values(page).getByRole("heading")).toBeFocused();
  await expect(values(page)).toBeInViewport();
  await stands(page);
  await values(page).getByRole("button", { name: UNLOCK }).click();
  // The job waits until the server has them, and the card with it.
  await expect(values(page).getByRole("heading")).toHaveText("dashboard gets its 3 values");
  await expect(values(page)).toContainText("The job starts when they are there.");
  await expect(values(page).getByRole("button")).toHaveCount(0);
  const log = await mock.log();
  expect(log.filter((r) => r.method === "POST" && r.path === "/v1/values/yes")).toHaveLength(1);
  // The computer that has them goes to sleep before it could send them.
  await mock.patchDevice("laptop", { presence: "sleeping" });
  await expect(values(page)).toContainText("They come when MacBook Air is awake. Then the job starts.");
  // It has them, and runs.
  await mock.dashboard("two-jobs");
  await expect(jobs(page)).toHaveCount(2);
  await expect(values(page)).toHaveCount(0);
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByRole("alertdialog")).toHaveCount(0);
}

/** Three of five have a line. One tap shows the rest at the place of its words, under a heading that stays, and one takes them away again. */
export async function threeLinesOfFive(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "five-jobs");
  await expect(jobs(page)).toHaveCount(3);
  await stands(page);
  await part(page, "Running now").getByRole("button", { name: "and 2 more", exact: true }).click();
  await expect.poll(() => jobNames(page)).toEqual(["npm run import", "npm run migrate", "pytest", "npm run build", "python train.py"]);
  await expect(page).toHaveURL(/\/(#\/)?$/);
  // Only what runs or waits can be stopped.
  await expect(jobs(page).getByText("To stop it, on a computer:")).toHaveCount(4);
  await part(page, "Running now").getByRole("button", { name: "Show less", exact: true }).click();
  await expect(jobs(page)).toHaveCount(3);
  await noSidewaysScroll(page);
}

/** Jobs that are over do not run now: the heading says so. The hub is asked for values only while a job waits for some. */
export async function jobsOver(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "jobs-over");
  await expect(part(page, "Jobs")).toBeVisible();
  await expect(part(page, "Running now")).toHaveCount(0);
  await expect(jobs(page)).toHaveCount(2);
  for (const job of await jobs(page).all()) await expect(job).toContainText("done");
  await mock.dashboard("well");
  await expect(jobs(page)).toHaveCount(0);
  await expect(part(page, "Jobs")).toHaveCount(0);
  expect((await mock.log()).filter((r) => r.path === "/v1/values")).toEqual([]);
}

/** Everything that needs a yes stands there whole, and nothing about an agent's sign-in. */
export async function whatNeedsAYes(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "delete");
  await expect(asks(page).locator('[data-slot="guard-card"]')).toBeVisible();
  await mock.warnings(["multiple_credentials", "agent_auth_failed"]);
  // The panel stands over the lists.
  await stands(page);
  expect(await screen(page).evaluate((el) => el.querySelector('[data-slot="workspace-asks"]')!.getBoundingClientRect().bottom <= el.querySelector('[data-slot="workspace-projects"]')!.getBoundingClientRect().top)).toBe(true);
  // A computer that asks to join says so by itself, and stands there once that is closed.
  await mock.join({ name: "Studio PC", os: "windows" });
  await expect(page.getByRole("dialog", { name: "Add Studio PC?" })).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(cards(page)).toHaveCount(2);
  await expect(asks(page)).toContainText("Studio PC");
  await expect(screen(page)).not.toContainText(/sign.?in/i);
  // With everything at once none is folded away.
  await mock.warnings();
  await expect(asks(page)).toContainText("Finder was sent without encryption");
  const said = Number(/\d+/.exec((await screen(page).locator("#workspace-needs").textContent())!)![0]);
  expect(said).toBeGreaterThan(4);
  await expect(cards(page)).toHaveCount(said);
  await expect(asks(page).getByRole("link", { name: /more/ })).toHaveCount(0);
}

/** The hub's room is the one card that is not a need: it stands there while the hub asks, and has no place before its download is here. */
export async function storageFull(page: Page, mock: MockClient): Promise<void> {
  const over = () => screen(page).evaluate((el) => el.querySelector('[data-slot="workspace-projects"]')!.getBoundingClientRect().top - el.querySelector('[data-slot="workspace-state"]')!.getBoundingClientRect().bottom);
  await open(page, mock, "well");
  await expect(line(page)).toHaveText(FINE);
  const calm = await over();
  let comes = (): void => undefined;
  const held = new Promise<void>((done) => (comes = done));
  await page.route("**/assets/*.js", async (route) => {
    await held;
    await route.continue();
  });
  await mock.dashboard("storage-full");
  await expect(line(page)).toHaveText(/wait for room/);
  await stands(page);
  // In the last frame of a movement Safari says 23.9999 of 24.
  await expect.poll(over).toBe(calm);
  comes();
  await expect(asks(page).locator('[data-slot="storage-card"]')).toBeVisible();
  await expect(cards(page)).toHaveCount(0);
  await mock.dashboard("well");
  await expect(asks(page)).toHaveCount(0);
}

/** Each row leads to its page, and the arrow back to the first screen. */
export async function everyWay(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, "well");
  const ways: Array<[Locator, string]> = [
    [part(page, "Projects").getByRole("link", { name: "Projects", exact: true }), "Projects"],
    [rows(page).getByRole("link", { name: "backend", exact: true }), "backend"],
    [part(page, "Machines").getByRole("link", { name: "Machines", exact: true }), "Machines"],
    [machine(page, "gpu-box").getByRole("link"), "gpu-box"],
    [screen(page).getByRole("link", { name: "Settings", exact: true }).filter({ visible: true }), "Settings"],
  ];
  for (const [link, to] of ways) {
    await link.click();
    await expect(page.locator('[data-slot="app-main"]').getByRole("heading", { level: 1, name: to, exact: true })).toBeVisible();
    await back(page).click();
    await expect(title(page)).toBeVisible();
  }
  await part(page, "Machines").getByRole("link", { name: "Add a machine", exact: true }).click();
  await expect(page.locator('[data-slot="app-main"]').getByRole("heading", { level: 1, name: "Machines", exact: true })).toBeVisible();
}

/** The keyboard reaches all, every text reads in both themes, and a window of 320 px holds it. */
export async function forEverybody(page: Page, mock: MockClient, browserName: string): Promise<void> {
  for (const scene of ["five-jobs", "servers", "many", "kept"] as const) {
    await open(page, mock, scene);
    await stands(page);
    await named(screen(page));
    await readable(page, screen(page), scene);
    if (scene === "servers") await keyboardReachesAll(page, screen(page), browserName);
    const size = page.viewportSize()!;
    await page.setViewportSize({ width: 320, height: size.height });
    await noSidewaysScroll(page);
    await page.setViewportSize(size);
    await leaveApp(page);
  }
}

// ------------------------------------------------------------------ the words of every screen

/** What belongs to sessions of our own, and to the screen that this side does not have. */
const NOT_HERE = [/\b(sessions?|chats?|repl(y|ies)|allow|deny|your agents?|agents?|notifications?|prompts?|home)\b/gi, /(?<!\.)\b(Claude|Codex|OpenCode|Antigravity)\b/g];

/** What may name an agent all the same: it is about the agent's own program, setup and conversations on a machine. Each stands here whole. */
const MAY: readonly (string | RegExp)[] = [
  "Each git repository in your folder is a project, and so is each folder where your agent ran.",
  // In the table of a machine.
  /Claude Code\s+\d+\.\d+\.\d+/g,
  // Warnings.
  "Claude Code has another version here than on your other machines",
  "Claude Code's hooks are off here",
  "Lunafold does not hear from it in the terminal here until they are on again.",
  "12 files of your Claude Code setup do not sync",
];

const SCREENS: readonly string[] = [
  "#/",
  "#/projects",
  `#/files/${NS}`,
  `#/files/${NS}?path=backend`,
  `#/files/${NS}?path=backend&show=locks`,
  `#/deleted/${NS}`,
  `#/file/${NS}?path=backend%2FREADME.md&full=1`,
  `#/file/${NS}?path=backend%2FREADME.md&full=1&show=versions`,
  "#/machines",
  "#/machines?connect",
  "#/machines/hub",
  "#/needs",
  "#/needs?show=files",
  `#/s/${S_MAIN}`,
  "#/settings",
  "#/settings/agents",
  "#/settings/passkeys",
  "#/settings/browsers",
  "#/settings/file-apps",
  "#/share?error=too_large",
];

/** All that a person can read or hear on the page: the text, and the names of buttons, fields and pictures. */
const textOf = (page: Page) =>
  page.evaluate(() => {
    const names = [...document.querySelectorAll("[aria-label], [title], [placeholder], [alt]")].flatMap((el) => ["aria-label", "title", "placeholder", "alt"].map((a) => el.getAttribute(a) ?? ""));
    return [document.title, document.body.innerText, ...names].join("\n");
  });

async function wordsOn(page: Page, addresses: readonly string[], about = ""): Promise<Record<string, string[]>> {
  const found: Record<string, string[]> = {};
  for (const at of addresses) {
    // From outside each time: the screen before it says nothing any more.
    await leaveApp(page);
    await page.goto(`/${at}`);
    await expect(page.locator('[data-slot="app-main"] h1').first()).toBeVisible();
    await expect(page.locator('[data-slot="skeleton"]')).toHaveCount(0);
    let text = await textOf(page);
    for (const sentence of MAY) text = text.replaceAll(sentence, " ");
    const words = NOT_HERE.flatMap((not) => [...text.matchAll(not)]).map((m) => text.slice(Math.max(0, m.index - 60), m.index + 60).replace(/\s+/g, " "));
    if (words.length > 0) found[about + at] = [...new Set(words)];
  }
  return found;
}

/** Every screen, on a day on which something of each kind stands there, and then with every warning that the hub has. */
export async function noWordOfSessions(page: Page, mock: MockClient): Promise<void> {
  await mock.dashboard("five-jobs");
  await openSignedIn(page, mock);
  await expect(machines(page).first()).toBeVisible();
  const own = await page.locator('[data-slot="project-row"] a, [data-slot="machine-row"] a').evaluateAll((all) => all.map((a) => a.getAttribute("href")!));
  const found = await wordsOn(page, [...SCREENS, ...own]);
  await mock.warnings();
  Object.assign(found, await wordsOn(page, ["#/", "#/projects", "#/machines", "#/machines/hub", "#/settings", ...own], "with warnings "));
  expect(found).toEqual({});
}

/** The copy that the page has written for its next start, with the room that stood over the lists. */
async function keptBy(page: Page): Promise<string> {
  await expect.poll(async () => (JSON.parse(await copyOf(page)) as { above?: object | null }).above).toBeTruthy();
  return copyOf(page);
}

/** Nothing on it jumps when the hub's answer comes, whatever it says: with nothing kept from last time, and with the copy. Only Chromium can measure it. */
export async function nothingMoves(page: Page, mock: MockClient): Promise<void> {
  const jumped: Record<string, string[]> = {};
  for (const scene of DASHBOARD_SCENES) {
    await open(page, mock, scene);
    const says = scene === "well" ? FINE : SENTENCES.find((s) => s.scene === scene)?.says;
    for (const start of ["first time", "again"] as const) {
      const copy = start === "again" ? await keptBy(page) : "";
      // The last answer that the screen waits for.
      const copies = page.waitForResponse((r) => new URL(r.url()).pathname.endsWith("/conflicts"));
      const ready = async () => {
        await copies;
        await expect(machines(page).first()).toBeVisible();
        if (says !== undefined) await expect(line(page)).toHaveText(says);
      };
      const shift = await openedLate(page, mock, "", ready, copy);
      if (shift && shift.sum >= SHIFT_MAX) jumped[`${scene}, ${start}: ${shift.sum.toFixed(3)}`] = shift.what;
    }
    await leaveApp(page);
  }
  expect(jumped).toEqual({});
}

/** Opened while the hub is away: the lists of last time under the title, and nothing that stands in for an answer. */
export async function opensWithoutTheHub(page: Page, mock: MockClient): Promise<void> {
  const under = () => screen(page).evaluate((el) => el.querySelector('[data-slot="workspace-projects"]')!.getBoundingClientRect().top - el.querySelector("h1")!.getBoundingClientRect().bottom);
  await open(page, mock, "well");
  await expect(line(page)).toHaveText(FINE);
  const calm = await under();
  await mock.dashboard("delete");
  await expect(cards(page)).toHaveCount(1);
  await stands(page);
  expect(await under()).toBeGreaterThan(calm + 100);
  await expect.poll(async () => (JSON.parse(await copyOf(page)) as { above?: { asks: number } | null }).above?.asks ?? 0, { timeout: 10_000 }).toBeGreaterThan(100);

  await leaveApp(page);
  await mock.delay(60_000, { path: "/v1/ws/view" });
  await page.route("**/v1/**", (route) => route.abort());
  await page.goto("/");
  await expect(rows(page)).toHaveCount(4);
  await expect(page.locator('[data-slot="offline-line"]')).toBeVisible();
  await expect(screen(page).locator('[data-slot="asks-room"]')).toHaveCount(0);
  await stands(page);
  expect(await under()).toBe(calm);
  // The hub is back, and so is what waits for him.
  await mock.delay(0);
  await page.unrouteAll();
  await expect(cards(page)).toHaveCount(1, { timeout: 20_000 });
}

// ------------------------------------------------------------------ pictures

/** A picture of each scene, in both themes, into LF_SHOTS_DIR. */
export async function pictures(page: Page, mock: MockClient, size: Size, browserName: string): Promise<void> {
  for (const scene of [...DASHBOARD_SCENES, "offline", "join"] as const) {
    if (!wants(scene)) continue;
    await open(page, mock, scene === "offline" || scene === "join" ? "well" : scene);
    if (scene === "join") {
      await mock.join({ name: "Studio PC", os: "windows" });
      await page.getByRole("dialog", { name: "Add Studio PC?" }).waitFor();
    }
    if (scene === "offline") {
      // The hub has answered: what the scene before had waiting is gone.
      await expect(line(page)).toHaveText("Everything is up to date.");
      await mock.offline(true);
      await expect(page.locator('[data-slot="offline-line"]').first()).toBeVisible({ timeout: 20_000 });
      await expect(line(page)).toHaveText("");
    }
    if (scene === "five-jobs") await expect(values(page).getByRole("button", { name: UNLOCK })).toBeVisible();
    for (const scheme of ["dark", "light"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      const name = `${scene}-${browserName}-${size.width}-${scheme}`;
      await shot(page, name);
      await wholeShot(page, `${name}-whole`, size);
    }
    await mock.offline(false);
    await leaveApp(page);
  }
}
