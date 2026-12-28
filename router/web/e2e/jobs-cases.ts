import type { Locator, Page } from "@playwright/test";
import type { JobView } from "../src/contract.ts";
import { expect, openSignedIn, shiftOf, unlockOf, type Authenticator, type MockClient } from "./fixtures.ts";
import { settled } from "./kit-cases.ts";
import { drawnAt, keyboardReachesAll, named, noSidewaysScroll, readable, shot, stands, type Size } from "./look.ts";
import { COMPUTER, liveShot, SERVER } from "./machines-cases.ts";
import { NS } from "./mock/ids.ts";
import { PC } from "./mock/picture.ts";
import { KEY } from "./values-cases.ts";

// The commands that run on the owner's machines, a line each on the first screen (contracts/jobs.md §10, §12), with sessions
// of our own and without. In cases that hold at every size: jobs.spec.ts runs them at 390x844 in both phone browsers,
// jobs.laptop.spec.ts at 1440x900. The workspace is the sample one: MacBook Air asks, My PC and gpu-box run.

const MIN = 60_000;
const jobs = (page: Page) => page.locator('[data-slot="home-jobs"]');
const lines = (page: Page) => jobs(page).locator('[data-slot="job-line"]');
const line = (page: Page, name: string, on: string) => jobs(page).getByRole("listitem", { name: `${name} on ${on}`, exact: true });
const now = (of: Locator) => of.locator('[data-slot="job-now"]');
const opener = (of: Locator) => of.locator("[data-row-link]");

type Job = Partial<JobView> & Pick<JobView, "deviceId">;
const from = { deviceId: COMPUTER };
/** The page reads its clock every 30 seconds, so a minute has begun a little more than that before. */
const ago = (min: number) => Date.now() - min * MIN - 35_000;
const train = (over: Partial<JobView> = {}): Job => ({ deviceId: PC, name: "python train.py", startedAt: ago(128), from, ...over });
const tests = (over: Partial<JobView> = {}): Job => ({ deviceId: SERVER, name: "pytest", cwd: "demo", startedAt: ago(3), from, ...over });

async function open(page: Page, mock: MockClient, list: Job[], printed: Record<string, string> = {}): Promise<JobView[]> {
  await mock.picture();
  const made = await mock.jobs({ jobs: list, printed });
  await openSignedIn(page, mock);
  await expect(lines(page)).toHaveCount(Math.min(3, list.length));
  return made;
}
const stops = async (mock: MockClient) => (await mock.log()).filter((r) => r.method === "POST" && r.path.endsWith("/stop")).map((r) => r.path);

/** Without a job there is nothing on the page, and nothing is loaded or asked for. One that comes is there at once. */
export async function nothingWithoutAJob(page: Page, mock: MockClient): Promise<void> {
  const loaded: string[] = [];
  page.on("request", (r) => void (/\/assets\/jobs-|\/jobs\b/.test(r.url()) && loaded.push(r.url())));
  await mock.picture();
  await openSignedIn(page, mock);
  await expect(page.getByRole("region", { name: "Projects" })).toBeVisible();
  await expect(page.locator('[data-slot="home-jobs"]')).toHaveCount(0);
  await expect(page.getByRole("heading", { name: /jobs|running/i })).toHaveCount(0);
  expect(loaded).toEqual([]);
  await mock.jobs({ jobs: [train()] });
  await expect(line(page, "python train.py", "My PC")).toBeVisible();
  // It stands over the projects.
  await stands(page);
  const [mine, projects] = [(await jobs(page).boundingBox())!, (await page.getByRole("region", { name: "Projects" }).boundingBox())!];
  expect(mine.y + mine.height).toBeLessThanOrEqual(projects.y + 1);
  await mock.jobs({ jobs: [] });
  await expect(page.locator('[data-slot="home-jobs"]')).toHaveCount(0);
}

/** Whoever has no session yet sees his jobs too. */
export async function withoutASession(page: Page, mock: MockClient): Promise<void> {
  await mock.home("first");
  await mock.jobs({ jobs: [tests()], presence: { [SERVER]: "online" } });
  await openSignedIn(page, mock);
  await expect(lines(page)).toHaveCount(1);
  await expect(now(lines(page))).toContainText("3 min");
}

/** One on a computer and one on a server at the same moment: two lines, each with its machine, and Stop asks for the right one. */
export async function twoAtOnce(page: Page, mock: MockClient): Promise<void> {
  const [training, testing] = await open(page, mock, [train({ done: 12, total: 40 }), tests()]);
  const [t, p] = [line(page, "python train.py", "My PC"), line(page, "pytest", "gpu-box")];
  await expect(now(t)).toHaveText("My PC · 12 of 40 · 2 h 8 min");
  await expect(now(p)).toHaveText("gpu-box · 3 min");
  // Only the one that counts has a bar.
  await expect(t.getByRole("progressbar", { name: "python train.py on My PC" })).toHaveAttribute("aria-valuenow", "30");
  await expect(p.getByRole("progressbar")).toHaveCount(0);

  // One fails while the other runs: it stays in sight, and the other goes on.
  await mock.jobs({ jobs: [{ ...training!, done: 13 }, { ...testing!, endedAt: Date.now(), failed: true }] });
  await expect(now(p)).toHaveText("gpu-box · failed after 3 min");
  await expect(now(t)).toContainText("13 of 40");
  await expect(p.getByRole("button", { name: /^Stop/ })).toHaveCount(0);

  // The same name on both machines: the one that was asked for ends, and no other.
  const [mine, other] = await mock.jobs({ jobs: [tests({ deviceId: PC }), tests()] });
  await line(page, "pytest", "gpu-box").getByRole("button", { name: "Stop pytest on gpu-box" }).click();
  await expect(line(page, "pytest", "My PC").getByRole("group")).toHaveCount(0);
  await line(page, "pytest", "gpu-box").getByRole("group", { name: "Stop pytest?" }).getByRole("button", { name: "Stop it" }).click();
  await expect(now(line(page, "pytest", "gpu-box"))).toHaveText("gpu-box · stopped after 3 min");
  await expect(now(line(page, "pytest", "My PC"))).toHaveText("My PC · 3 min");
  expect(await stops(mock)).toEqual([`/v1/devices/${SERVER}/jobs/${other!.jobId}/stop`]);
  expect(mine!.jobId).not.toBe(other!.jobId);
}

/**
 * Both were asked for from one laptop, and it sleeps: they run, they end, and each line has its own machine and its own last
 * lines. A line that is open says how its job ended without another tap.
 */
export async function twoWhileTheLaptopSleeps(page: Page, mock: MockClient): Promise<void> {
  const [training, testing] = await open(page, mock, [train({ done: 12, total: 40 }), tests({ done: 31, total: 42, tests: true })], { "python train.py": "epoch 12/40\n", pytest: "test_api.py ....\n" });
  await mock.jobs({ presence: { [COMPUTER]: "sleeping" } });
  const [t, p] = [line(page, "python train.py", "My PC"), line(page, "pytest", "gpu-box")];
  const printed = (of: Locator) => of.getByRole("region", { name: "Last lines" });
  for (const of of [t, p]) {
    await opener(of).click();
    await expect(of.locator('[data-slot="job-details"]')).toContainText("from MacBook Air");
  }
  await expect(now(t)).toHaveText("My PC · 12 of 40 · 2 h 8 min");
  await expect(now(p)).toHaveText("gpu-box · 31 of 42 tests · 3 min");
  await expect(printed(t)).toHaveText("epoch 12/40");
  await expect(printed(p)).toHaveText("test_api.py ....");

  const over = { endedAt: Date.now(), done: undefined, total: undefined, tests: undefined };
  await mock.jobs({ jobs: [{ ...training!, ...over }, { ...testing!, ...over, failed: true }], printed: { "python train.py": "epoch 40/40\nsaved\n", pytest: "1 failed, 41 passed\n" } });
  await expect(now(t)).toHaveText("My PC · done after 2 h 8 min");
  await expect(now(p)).toHaveText("gpu-box · failed after 3 min");
  await expect(printed(t)).toHaveText("epoch 40/40\nsaved");
  await expect(printed(p)).toHaveText("1 failed, 41 passed");
  // What failed stands over what went well, also while the laptop sleeps on.
  await expect(lines(page).locator("[data-row-link]")).toHaveText(["pytest", "python train.py"]);
  expect((await mock.log()).filter((r) => r.path.endsWith("/output"))).toHaveLength(4);
}

/** A job of each kind: what needs the owner, then the trouble, then what goes on, then the rest, the newest first in each. */
export async function oneOfEachKind(page: Page, mock: MockClient): Promise<void> {
  const over = (name: string, endedAt: number, how: Partial<JobView>) => train({ name, startedAt: ago(200), endedAt: ago(endedAt), ...how });
  await open(page, mock, [
    over("make done", 10, {}),
    over("make stopped", 20, { stoppedBy: "owner" }),
    train({ name: "make run", startedAt: ago(90) }),
    train({ name: "make wait", startedAt: ago(5), waits: "data" }),
    over("make fail", 100, { failed: true }),
    over("make cut", 110, { lost: true }),
    over("make nothing", 120, { failed: true, notStarted: "setup" }),
    tests({ name: "make yes", startedAt: ago(180), waits: "env" }),
  ]);
  // What runs has a place among the three, however much went wrong before it.
  const names = lines(page).locator("[data-row-link]");
  await expect(names).toHaveText(["make yes", "make fail", "make run"]);
  const rest = jobs(page).locator('[data-slot="jobs-rest"]');
  await expect(rest).toHaveText("and 5 more, 2 failed");
  await rest.click();
  await expect(names).toHaveText(["make yes", "make fail", "make cut", "make nothing", "make wait", "make run", "make done", "make stopped"]);
  // Why it was cut off is one tap away.
  const cut = line(page, "make cut", "My PC");
  await opener(cut).click();
  await expect(cut.locator('[data-slot="job-note"]')).toHaveText(["My PC went away while it ran, so nobody knows how it ended."]);
}

/** Each state, with its words. */
const STATES: ReadonlyArray<[scene: string, words: string, over: () => Partial<JobView>]> = [
  ["ready", "getting ready", () => ({ waits: "setup" })],
  ["data", "waiting for data", () => ({ waits: "data" })],
  ["runs", "14 min", () => ({ startedAt: ago(14) })],
  ["counts", "312 of 500 tests · 14 min", () => ({ startedAt: ago(14), done: 312, total: 500, tests: true })],
  ["done", "done after 14 min", () => ({ startedAt: ago(20), endedAt: ago(6) })],
  ["failed", "failed after 14 min", () => ({ startedAt: ago(20), endedAt: ago(6), failed: true })],
  ["cut", "was cut off after 14 min", () => ({ startedAt: ago(20), endedAt: ago(6), lost: true })],
  ["not-started", "did not start", () => ({ startedAt: ago(20), endedAt: ago(6), failed: true, notStarted: "files" })],
];

export async function everyStateReads(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await open(page, mock, [train()]);
  for (const [, words, over] of STATES) {
    // On a computer and on a server alike.
    await mock.jobs({ jobs: [train(over()), tests(over())] });
    await expect(now(line(page, "python train.py", "My PC"))).toHaveText(`My PC · ${words}`);
    await expect(now(line(page, "pytest", "gpu-box"))).toHaveText(`gpu-box · ${words}`);
    const runs = over().endedAt === undefined;
    await expect(jobs(page).getByRole("button", { name: /^Stop / })).toHaveCount(runs ? 2 : 0);
    await stands(page);
    await readable(page, jobs(page), words);
  }
  // A server that waits for the owner stands first, and everything can be reached and has a name.
  await mock.jobs({ jobs: [train({ startedAt: ago(1) }), tests({ waits: "env", startedAt: ago(90) }), train({ name: "make data", endedAt: ago(1), failed: true })], printed: { "python train.py": "epoch 1\n" } });
  await expect(lines(page).locator('[data-slot="job-now"]')).toHaveText(["gpu-box · needs your yes", /^My PC\s·\sfailed/, "My PC · 1 min"]);
  await opener(lines(page).nth(2)).click();
  await expect(lines(page).nth(2).getByRole("region", { name: "Last lines" })).toHaveText("epoch 1");
  await stands(page);
  await readable(page, jobs(page), "an open line");
  await named(jobs(page));
  await noSidewaysScroll(page);
  await keyboardReachesAll(page, jobs(page), browserName);
}

/** The line leads to the server's page with the question for the values of its project: one yes is all it takes. */
export async function needsAYes(page: Page, mock: MockClient, authenticator: Authenticator): Promise<void> {
  await mock.picture();
  await mock.patchDevice("machine", { sealKey: KEY });
  const project = { spaceId: NS, root: "search-model" };
  const file = { ...project, name: ".env", names: ["HF_TOKEN", "WANDB_KEY"], by: COMPUTER, at: 1, copies: [] };
  await mock.values({ files: [file] });
  await mock.jobs({ jobs: [train({ deviceId: SERVER, waits: "env", startedAt: ago(1) })] });
  await openSignedIn(page, mock);
  const waits = line(page, "python train.py", "gpu-box");
  await expect(now(waits)).toHaveText("gpu-box · needs your yes");
  const yes = waits.getByRole("link", { name: "needs your yes" });
  // A tap on the name opens the line, though the link right under it is 44 px high to a thumb.
  await opener(waits).click({ timeout: 5_000 });
  await expect(opener(waits)).toHaveAttribute("aria-expanded", "true");
  await opener(waits).click();
  await stands(page);
  const { x, y, width, height } = (await yes.boundingBox())!;
  for (const at of [-19, 23]) expect(await yes.evaluate((el, [px, py]) => el === document.elementFromPoint(px!, py!), [x + width / 2, y + height / 2 + at])).toBe(true);
  await yes.click();
  const values = page.getByRole("region", { name: "Values", exact: true });
  const before = (await authenticator.calls()).get;
  const give = page.getByRole("alertdialog", { name: "Give search-model its 2 values?" });
  await give.getByRole("button", { name: `Give with ${await unlockOf(page)}` }).click();
  await expect(values.getByRole("listitem")).toHaveText(/^search-model2 values/);
  await expect(values.getByRole("button", { name: "Take back the values of search-model" })).toBeVisible();
  expect((await authenticator.calls()).get).toBe(before + 1);

  // It asks once, for the tap: the same page asks nothing by itself.
  await mock.values({ files: [file] });
  await page.goto("/#/");
  await expect(waits).toBeVisible();
  await page.goto(`/#/machines/${SERVER}`);
  await expect(values.getByRole("button", { name: "Give the values of search-model" })).toBeVisible();
  await expect(give).toHaveCount(0);

  // The hub knows no values of the project when he presses: the page asks nothing, and also not on a visit for another reason.
  await mock.values({ files: [] });
  await page.goto("/#/");
  await yes.click();
  await expect(page.getByRole("heading", { name: "gpu-box" })).toBeVisible();
  await expect(values).toHaveCount(0);
  await page.goto("/#/");
  await expect(waits).toBeVisible();
  await mock.values({ files: [file] });
  await page.goto(`/#/machines/${SERVER}`);
  await expect(values.getByRole("button", { name: "Give the values of search-model" })).toBeVisible();
  await expect(give).toHaveCount(0);
}

/** A tap opens the line in its place: where it runs, who asked, what to know, and its last lines, once. */
export async function aLook(page: Page, mock: MockClient): Promise<void> {
  const text = `${"\x1b[32mepoch\x1b[0m"} 11\nepoch 12 ${"loss=0.123456789".repeat(20)}\n`;
  await open(page, mock, [train({ done: 12, total: 40, notes: ["sleeps", "packages"] }), tests()], { "python train.py": text });
  const t = line(page, "python train.py", "My PC");
  await mock.clearLog();
  await expect(opener(t)).toHaveAttribute("aria-expanded", "false");
  await opener(t).click();
  await expect(opener(t)).toHaveAttribute("aria-expanded", "true");
  const details = t.locator('[data-slot="job-details"]');
  await expect(details.locator("p").first()).toHaveText(/^my-workspace\/search-model\s·\sfrom MacBook Air\s·\ssince .*\d:\d/);
  await expect(details.locator('[data-slot="job-note"]')).toHaveText([
    "My PC can fall asleep by itself. The command then waits, and goes on when it wakes.",
    "Lunafold did not install the packages of search-model on My PC.",
  ]);
  const output = details.getByRole("region", { name: "Last lines" });
  await expect(output).toHaveText(/^epoch 11\nepoch 12 loss=/);
  await stands(page);
  await noSidewaysScroll(page);
  expect(await output.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(0);

  // The computer that asked for it is one no more.
  await mock.jobs({ jobs: [train({ jobId: (await t.getAttribute("data-part"))!, done: 12, total: 40, from: { deviceId: "dev_01m2h6rpe8nq3q1hhw4qwhkr9z" } })] });
  await expect(details.locator("p").first()).toContainText("from a computer that you removed");

  // What it prints meanwhile comes when somebody asks for it, and not by itself.
  await mock.jobs({ printed: { "python train.py": `${text}epoch 13\n` } });
  await mock.jobs({ jobs: [train({ jobId: (await t.getAttribute("data-part"))!, done: 13, total: 40 })] });
  await expect(now(t)).toContainText("13 of 40");
  await expect(output).not.toContainText("epoch 13");
  await details.getByRole("button", { name: "Look again" }).click();
  await expect(output).toContainText("epoch 13");
  expect((await mock.log()).filter((r) => r.path.endsWith("/output"))).toHaveLength(2);

  // A start that ended without a command says why.
  await mock.jobs({ jobs: [tests({ endedAt: ago(1), failed: true, notStarted: "setup" })], printed: { pytest: "uv could not install the packages." } });
  const p = line(page, "pytest", "gpu-box");
  await opener(p).click();
  await expect(p.getByRole("region", { name: "Last lines" })).toHaveText("uv could not install the packages.");
  await opener(p).click();
  await expect(p.locator('[data-slot="job-details"]')).toHaveCount(0);
  for (const word of ["job_", "process", "keeper", "exit code"]) await expect(jobs(page)).not.toContainText(word);
}

/** An open line has the lines of the job as it is now: once it begins, once it has ended, and once its machine is back. */
export async function anOpenLineFollows(page: Page, mock: MockClient): Promise<void> {
  const say = (text: string) => ({ printed: { "python train.py": text } });
  const [start] = await open(page, mock, [train({ waits: "data" })], say("waiting for data/ (12 GB left)\n").printed);
  const t = line(page, "python train.py", "My PC");
  const output = t.getByRole("region", { name: "Last lines" });
  const looks = async () => (await mock.log()).filter((r) => r.path.endsWith("/output")).length;
  await opener(t).click();
  await expect(output).toHaveText("waiting for data/ (12 GB left)");
  const { waits: _, ...begun } = start!;
  await mock.jobs({ jobs: [begun], ...say("epoch 1/40\n") });
  await expect(output).toHaveText("epoch 1/40");
  // While its machine is away nobody is asked, and what stands there stays.
  await mock.jobs({ presence: { [PC]: "sleeping" }, ...say("epoch 1/40\nepoch 2/40\n") });
  await expect(now(t)).toContainText("is asleep");
  await expect(output).toHaveText("epoch 1/40");
  expect(await looks()).toBe(2);
  await mock.jobs({ presence: { [PC]: "online" } });
  await expect(output).toHaveText("epoch 1/40\nepoch 2/40");

  // The answer to an earlier look comes after the one that has the end, and changes nothing any more.
  let late = () => {};
  await page.route("**/output?*", async (route) => {
    const early = await route.fetch();
    await new Promise<void>((done) => (late = done));
    await route.fulfill({ response: early });
  }, { times: 1 });
  await t.getByRole("button", { name: "Look again" }).click();
  await expect.poll(looks).toBe(4);
  await mock.jobs({ jobs: [{ ...begun, endedAt: Date.now(), failed: true }], ...say("epoch 2/40\ntorch.OutOfMemoryError: CUDA out of memory.\n") });
  await expect(now(t)).toHaveText("My PC · failed after 2 h 8 min");
  await expect(output).toContainText("CUDA out of memory.");
  const answered = page.waitForResponse("**/output?*");
  late();
  await (await answered).finished();
  await stands(page);
  await expect(output).toContainText("CUDA out of memory.");
  expect(await looks()).toBe(5);
}

/** The same command in two projects on one machine: the project tells them apart, in the line and where Stop asks. */
export async function theSameCommandTwice(page: Page, mock: MockClient): Promise<void> {
  const [, search] = await open(page, mock, [tests({ name: "npm test" }), tests({ name: "npm test", cwd: "search-model", startedAt: ago(14) }), train({ name: "npm test" })]);
  const [demo, other] = [line(page, "npm test in demo", "gpu-box"), line(page, "npm test in search-model", "gpu-box")];
  await expect(now(demo)).toHaveText("gpu-box · demo · 3 min");
  await expect(now(other)).toHaveText("gpu-box · search-model · 14 min");
  // On another machine it is alone.
  await expect(now(line(page, "npm test", "My PC"))).toHaveText("My PC · 2 h 8 min");
  await other.getByRole("button", { name: "Stop npm test in search-model on gpu-box" }).click();
  const asks = other.getByRole("group", { name: "Stop npm test in search-model?" });
  await expect(asks.locator("p")).toHaveText("Stop npm test in search-model?");
  await noSidewaysScroll(page);
  await asks.getByRole("button", { name: "Stop it" }).click();
  await expect(now(other)).toHaveText("gpu-box · search-model · stopped after 14 min");
  await expect(now(demo)).toHaveText("gpu-box · demo · 3 min");
  expect(await stops(mock)).toEqual([`/v1/devices/${SERVER}/jobs/${search!.jobId}/stop`]);
}

/** While the hub cannot be reached nobody knows how a job goes on: its time stands still, and goes on with the hub. */
export async function whileTheHubIsAway(page: Page, mock: MockClient): Promise<void> {
  await page.clock.install({ time: new Date() });
  await open(page, mock, [train({ done: 12, total: 40 }), tests()]);
  await mock.offline(true);
  await page.clock.runFor(5 * MIN);
  await expect(page.locator('[data-slot="offline-line"]')).toContainText("Offline.");
  await page.clock.fastForward(3 * 60 * MIN);
  await page.clock.runFor(MIN);
  await expect(now(line(page, "python train.py", "My PC"))).toHaveText("My PC · 12 of 40 · 2 h 8 min");
  await expect(now(line(page, "pytest", "gpu-box"))).toHaveText("gpu-box · 3 min");
  await mock.offline(false);
  // The page tries again by itself, at a time that nobody knows. In each round a try begins, and then has a real second to get through.
  await expect(async () => {
    await page.clock.runFor(10_000);
    await expect(now(line(page, "pytest", "gpu-box"))).toHaveText(/^gpu-box\s·\s3\sh\s\d+\smin$/, { timeout: 1000 });
  }).toPass({ timeout: 20_000 });
}

/** Stop asks once in its place, and says "Stopping" until the machine has answered. */
export async function aStop(page: Page, mock: MockClient): Promise<void> {
  const [training] = await open(page, mock, [train()]);
  const t = line(page, "python train.py", "My PC");
  const stop = t.getByRole("button", { name: "Stop python train.py on My PC" });
  await stop.click();
  const asks = t.getByRole("group", { name: "Stop python train.py?" });
  await expect(asks).toContainText("Stop python train.py?");
  await asks.getByRole("button", { name: "Cancel" }).click();
  await expect(asks).toHaveCount(0);
  expect(await stops(mock)).toEqual([]);

  // With the keyboard, and with a machine that needs a while.
  await mock.delay(2500, { method: "POST", path: "/v1/devices/*" });
  await stop.focus();
  await page.keyboard.press("Enter");
  await expect(asks).toBeFocused();
  await asks.getByRole("button", { name: "Stop it" }).focus();
  await page.keyboard.press("Enter");
  await expect(t.getByRole("status")).toHaveText("Stopping");
  await expect(t.getByRole("button", { name: /^Stop/ })).toHaveCount(0);
  await expect(now(t)).toHaveText("My PC · stopped after 2 h 8 min");
  await expect(t.getByText("Stopping")).toHaveCount(0);
  expect(await stops(mock)).toHaveLength(1);

  // It is asked for already, also on another page: a second Stop has no sense.
  await mock.jobs({ jobs: [train({ jobId: training!.jobId, asOf: Date.now() + 1000, stoppedBy: "owner" })] });
  await page.reload();
  await expect(t.getByRole("status")).toHaveText("Stopping");
  await expect(t.getByRole("button", { name: /^Stop/ })).toHaveCount(0);
}

/** A machine that is not there is not asked: nothing was stopped, and the page says so. */
export async function aStopThatReachesNobody(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, [tests()]);
  const p = line(page, "pytest", "gpu-box");
  const stopIt = async () => {
    await p.getByRole("button", { name: "Stop pytest on gpu-box" }).click();
    await p.getByRole("button", { name: "Stop it" }).click();
  };
  // Its answer was lost: nobody knows, and the page does not say that nothing happened.
  await mock.fail({ method: "POST", path: "/v1/devices/*", status: 503, code: "unavailable" });
  await stopIt();
  await expect(p.getByRole("alert")).toHaveText("gpu-box did not answer. It can still stop: look again in a moment.");
  await mock.jobs({ presence: { [SERVER]: "offline" } });
  await expect(now(p)).toContainText("gpu-box is offline");
  await expect(p.getByRole("alert")).toHaveCount(0);
  await stopIt();
  await expect(p.getByRole("alert")).toHaveText("gpu-box is offline. Nothing was stopped.");
  // The Stop is not sent later either.
  const sent = await stops(mock);
  await mock.jobs({ presence: { [SERVER]: "online" } });
  await expect(now(p)).toHaveText("gpu-box · 3 min");
  expect(await stops(mock)).toEqual(sent);
  // What was said then holds no more, and does not come back with the next night.
  await expect(p.getByRole("alert")).toHaveCount(0);
  await mock.jobs({ presence: { [SERVER]: "offline" } });
  await expect(now(p)).toContainText("gpu-box is offline");
  await expect(p.getByRole("alert")).toHaveCount(0);
}

/** A computer that sleeps: what was last known, with its time, and it goes on by itself. */
export async function itsMachineSleeps(page: Page, mock: MockClient): Promise<void> {
  const [training] = await open(page, mock, [train({ done: 12, total: 40, notes: ["sleeps"] })], { "python train.py": "epoch 12\n" });
  const t = line(page, "python train.py", "My PC");
  await mock.jobs({ presence: { [PC]: "sleeping" } });
  await expect(now(t)).toHaveText(/^My PC is asleep\s·\s12 of 40 at .*\d:\d/);
  await expect(t.getByRole("progressbar")).toHaveCount(0);
  await opener(t).click();
  await expect(t.locator('[data-slot="job-note"]')).toHaveText(["My PC is asleep. It goes on when it wakes."]);
  await expect(t.getByText("Its last lines are on My PC, which is asleep.")).toBeVisible();
  // For the whole night, and not only until its connection has ended.
  await mock.jobs({ presence: { [PC]: "asleep" }, jobs: [{ ...training!, done: 13 }] });
  await expect(now(t)).toHaveText(/^My PC is asleep\s·\s13 of 40 at .*\d:\d/);
  await t.getByRole("button", { name: "Stop python train.py on My PC" }).click();
  await t.getByRole("button", { name: "Stop it" }).click();
  await expect(t.getByRole("alert")).toHaveText("My PC is asleep. Nothing was stopped.");
  await expect(t.locator('[data-slot="job-note"]')).toHaveText(["My PC is asleep. It goes on when it wakes."]);
  await stands(page);
  await readable(page, jobs(page), "its machine sleeps");
  await mock.jobs({ presence: { [PC]: "online" } });
  await expect(now(t)).toHaveText("My PC · 13 of 40 · 2 h 8 min");
  await expect(t.getByRole("region", { name: "Last lines" })).toHaveText("epoch 12");
}

/** A server that is away: the last known state, and the end that the hub kept of a job that is over. */
export async function itsMachineGoesAway(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, [tests({ endedAt: ago(1), failed: true }), train({ deviceId: SERVER })], { pytest: "1 failed, 41 passed\n" });
  await mock.jobs({ presence: { [SERVER]: "offline" } });
  const [p, t] = [line(page, "pytest", "gpu-box"), line(page, "python train.py", "gpu-box")];
  await expect(now(t)).toHaveText(/^gpu-box is offline\s·\swas running at .*\d:\d/);
  await opener(t).click();
  await expect(t.locator('[data-slot="job-note"]')).toHaveText([/^gpu-box is offline\. This is how it was at .*\d:\d.*\.$/]);
  await expect(now(p)).toHaveText("gpu-box · failed after 2 min");
  await opener(p).click();
  await expect(p.getByRole("region", { name: "Last lines" })).toHaveText("1 failed, 41 passed");
}

/** Sixty of them: three lines, one for the rest that says what went wrong there, and the line that was opened stays. */
export async function sixty(page: Page, mock: MockClient): Promise<void> {
  const many = Array.from({ length: 60 }, (_, i) => train({ name: `python run-${i}.py`, startedAt: ago(100 + i), ...(i >= 10 ? { endedAt: ago(i), ...(i % 10 === 0 ? { failed: true as const } : {}) } : {}) }));
  await open(page, mock, many);
  await expect(lines(page).locator("[data-row-link]")).toHaveText(["python run-10.py", "python run-20.py", "python run-0.py"]);
  const rest = jobs(page).locator('[data-slot="jobs-rest"]');
  await expect(rest).toHaveText("and 57 more, 3 failed");
  await rest.click();
  await expect(lines(page)).toHaveCount(60);
  await expect(rest).toHaveAttribute("aria-expanded", "true");
  await stands(page);
  await noSidewaysScroll(page);
  // Far down in the list, "Show less" leads back to where it begins.
  await rest.click();
  await expect(lines(page)).toHaveCount(3);
  await stands(page);
  await expect(lines(page).first()).toBeInViewport({ ratio: 1 });
  await expect(rest).toBeInViewport({ ratio: 1 });

  // The opened line keeps a place when others come, and so does the newest that runs.
  const third = line(page, "python run-20.py", "My PC");
  const made = await mock.jobs({ jobs: many });
  await opener(third).click();
  await mock.jobs({ jobs: [tests({ startedAt: ago(1) }), tests({ name: "make", endedAt: ago(1), failed: true }), ...made] });
  await expect(lines(page).locator("[data-row-link]")).toHaveText(["make", "pytest", "python run-20.py"]);
  await expect(third.locator('[data-slot="job-details"]')).toBeVisible();
  await expect(rest).toHaveText("and 59 more, 4 failed");
  await mock.jobs({ jobs: [tests(), train(), train({ name: "make", endedAt: ago(1) }), train({ name: "lint", endedAt: ago(2) })] });
  await expect(rest).toHaveText("and 1 more");
}

/**
 * Opened again, the page has the room of the list from the start: what stands under it is not pushed down when the hub has
 * answered. Only Chromium can measure it.
 */
export async function theListHasItsRoom(page: Page, mock: MockClient): Promise<void> {
  const three = [train(), tests(), tests({ name: "make data", waits: "data" })];
  const jumped: Record<string, string[]> = {};
  for (const [name, list] of Object.entries({ one: three.slice(0, 1), three, five: [...three, train({ name: "make", endedAt: ago(1) }), train({ name: "lint", endedAt: ago(2) })] })) {
    await mock.picture();
    await mock.jobs({ jobs: list });
    await (name === "one" ? openSignedIn(page, mock) : page.reload());
    await expect(lines(page)).toHaveCount(Math.min(3, list.length));
    await expect.poll(() => page.evaluate(() => (JSON.parse(localStorage.getItem("lunafold.last") ?? "{}") as { jobs?: number }).jobs)).toBe(list.length);
    const shift = await shiftOf(page, async () => {
      await mock.delay(600);
      await page.reload();
      await expect(page.getByRole("region", { name: "Projects" })).toBeVisible();
      await expect(lines(page)).toHaveCount(Math.min(3, list.length));
      await stands(page);
      await mock.delay(0);
    });
    if (shift && shift.sum >= 0.02) jumped[`${name}: ${shift.sum.toFixed(3)}`] = shift.what;
  }
  expect(jumped).toEqual({});
}

const LONG = "python tools/prepare_the_whole_corpus_of_the_last_ten_years.py";
const RTL = "python تدريب.py";

/** A very long name and one with right-to-left letters: whole, in their own place, and nothing scrolls sideways. */
export async function names(page: Page, mock: MockClient): Promise<void> {
  await open(page, mock, [train({ name: LONG, done: 1312, total: 12_000 }), tests({ name: RTL, done: 12, total: 40 })]);
  for (const width of [320, page.viewportSize()!.width]) {
    await drawnAt(page, { width });
    await stands(page);
    await noSidewaysScroll(page);
    for (const l of await lines(page).all()) {
      const [name, stop] = [(await opener(l).boundingBox())!, (await l.getByRole("button", { name: /^Stop / }).boundingBox())!];
      expect(name.x + name.width).toBeLessThanOrEqual(stop.x + 1);
      expect(stop.height).toBeGreaterThanOrEqual(40);
    }
  }
  await expect(now(line(page, RTL, "gpu-box"))).toHaveText("gpu-box · 12 of 40 · 3 min");
  // Two lines of it stand in the list, and all of it once it is open: what a clamp hides makes the text higher than its box.
  const long = opener(line(page, LONG, "My PC"));
  await long.click();
  await expect(long).toHaveAttribute("aria-expanded", "true");
  expect(await long.evaluate((el) => el.firstElementChild!.scrollHeight - el.firstElementChild!.clientHeight)).toBeLessThanOrEqual(2);
  await line(page, LONG, "My PC").getByRole("button", { name: /^Stop / }).click();
  await stands(page);
  await settled(line(page, LONG, "My PC"));
  await noSidewaysScroll(page);
}

/** For the eye: each state in both themes. */
export async function pictures(page: Page, mock: MockClient, size: Size): Promise<void> {
  const text = "epoch 10/40  loss 0.412\nepoch 11/40  loss 0.398\nepoch 12/40  loss 0.391\n";
  const at = async (scene: string, more?: () => Promise<void>) => {
    await stands(page);
    await more?.();
    for (const colorScheme of ["dark", "light"] as const) {
      await page.emulateMedia({ colorScheme });
      await (scene === "two" ? liveShot : shot)(page, `jobs-${scene}-${size.width}-${colorScheme}`);
    }
  };
  await open(page, mock, [train({ done: 12, total: 40, notes: ["sleeps"] }), tests()], { "python train.py": text });
  await at("two");
  const t = line(page, "python train.py", "My PC");
  await opener(t).click();
  await expect(t.getByRole("region", { name: "Last lines" })).toBeVisible();
  await at("look");
  await t.getByRole("button", { name: /^Stop / }).click();
  await at("ask");
  await mock.jobs({ presence: { [PC]: "sleeping" } });
  await expect(now(t)).toContainText("asleep");
  await t.getByRole("button", { name: "Stop it" }).click();
  await expect(t.getByRole("alert")).toBeVisible();
  await at("asleep");
  await mock.jobs({ presence: { [PC]: "online" }, jobs: [tests({ waits: "env" }), train({ waits: "data" }), train({ name: "make data", endedAt: ago(1), failed: true }), ...Array.from({ length: 4 }, (_, i) => tests({ endedAt: ago(5 + i), failed: i < 2 || undefined }))] });
  await expect(lines(page).first()).toContainText("needs your yes");
  await at("waits");
  await mock.jobs({ jobs: [train({ endedAt: ago(1) }), tests({ endedAt: ago(2), lost: true }), tests({ name: "make", endedAt: ago(3), failed: true, notStarted: "setup" })] });
  await expect(lines(page).first()).toContainText("was cut off");
  await at("ended");
  await mock.jobs({ jobs: [tests({ name: "npm test", endedAt: ago(2), failed: true }), tests({ name: "npm test", cwd: "search-model" }), train({ startedAt: ago(552), quietSince: ago(480) })], printed: {} });
  await expect(jobs(page)).toContainText("quiet for 8 h");
  await line(page, "npm test in search-model", "gpu-box").getByRole("button", { name: /^Stop / }).click();
  await at("alike");
  await mock.jobs({ jobs: [train({ name: LONG, done: 1312, total: 12_000 }), tests({ name: RTL, done: 12, total: 40 }), tests({ stoppedBy: "owner" })] });
  await expect(jobs(page)).toContainText("prepare");
  await at("names");
  // Where the line that needs the yes leads to.
  await mock.patchDevice("machine", { sealKey: KEY });
  await mock.values({ files: [{ spaceId: NS, root: "search-model", name: ".env", names: ["HF_TOKEN", "WANDB_KEY"], by: COMPUTER, at: 1, copies: [] }] });
  await mock.jobs({ jobs: [train({ deviceId: SERVER, waits: "env" })] });
  await lines(page).getByRole("link", { name: "needs your yes" }).click();
  await expect(page.getByRole("alertdialog")).toBeVisible();
  await at("yes");
}

