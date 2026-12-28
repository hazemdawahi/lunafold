import { allIsWell, emptyFolder, everyWay, findsAProject, firstMinute, fiveJobs, forEverybody, jobsOver, manyProjects, neverCalmWithoutTheHub, nothingMoves, noWordOfSessions, oneComputer, oneSentence, opensWithoutTheHub, pictures, storageFull, threeLinesOfFive, threeServers, twoJobs, whatNeedsAYes } from "./dashboard-cases.ts";
import { test } from "./fixtures.ts";
import { LAPTOP, SHOTS_DIR, wantsWidth } from "./look.ts";

// The first screen of the page without sessions of our own, at laptop size (dashboard-cases.ts says what each case holds).

test.use({ viewport: LAPTOP });

test("laptop: a calm day has one sentence, the projects with their place and the machines", async ({ page, mock }) => {
  await allIsWell(page, mock);
});

test("laptop: one sentence says how the files are, and leads to the machine that needs somebody", async ({ page, mock }) => {
  test.setTimeout(60_000);
  await oneSentence(page, mock);
});

test("laptop: without the hub's own answer nothing says that all is up to date", async ({ page, mock }) => {
  test.setTimeout(90_000);
  await neverCalmWithoutTheHub(page, mock);
});

test("laptop: one computer and nothing else", async ({ page, mock }) => {
  await oneComputer(page, mock);
});

test("laptop: an empty folder says what to do", async ({ page, mock }) => {
  await emptyFolder(page, mock);
});

test("laptop: the minute after setup claims nothing until the computer is there", async ({ page, mock }) => {
  await firstMinute(page, mock);
});

test("laptop: sixty projects with hard names", async ({ page, mock }) => {
  await manyProjects(page, mock);
});

test("laptop: the page of all projects finds one of sixty as one types", async ({ page, mock }) => {
  await findsAProject(page, mock);
});

test("laptop: three servers with different projects, and one with none", async ({ page, mock }) => {
  await threeServers(page, mock);
});

test("laptop: two jobs on two machines while the computer sleeps", async ({ page, mock }) => {
  await twoJobs(page, mock);
});

test("laptop: five jobs, the one that needs a yes first, and one unlock gives its values", async ({ page, mock }) => {
  await fiveJobs(page, mock);
});

test("laptop: of five jobs three have a line, and the rest open in place", async ({ page, mock }) => {
  await threeLinesOfFive(page, mock);
});

test("laptop: jobs that are over do not run now", async ({ page, mock }) => {
  await jobsOver(page, mock);
});

test("laptop: all that needs a yes stands there whole, and nothing of an agent's sign-in", async ({ page, mock }) => {
  await whatNeedsAYes(page, mock);
});

test("laptop: the hub's card stands there while it has no room", async ({ page, mock }) => {
  await storageFull(page, mock);
});

test("laptop: each row leads to its page, and the arrow back", async ({ page, mock }) => {
  await everyWay(page, mock);
});

test("laptop: keyboard, contrast and a narrow window", async ({ page, mock, browserName }) => {
  test.setTimeout(120_000);
  await forEverybody(page, mock, browserName);
});

test("laptop: nothing jumps when the hub's answer comes, whatever it says", async ({ page, mock }) => {
  test.setTimeout(240_000);
  await nothingMoves(page, mock);
});

test("laptop: opened while the hub is away it has the lists of last time, and no shape in the place of an answer", async ({ page, mock }) => {
  test.setTimeout(60_000);
  await opensWithoutTheHub(page, mock);
});

test("laptop: no screen has a word of sessions of our own", async ({ page, mock }) => {
  test.setTimeout(240_000);
  await noWordOfSessions(page, mock);
});

test("laptop: pictures of each scene", async ({ page, mock, browserName }) => {
  test.skip(!SHOTS_DIR || !wantsWidth(LAPTOP.width), "set LF_SHOTS_DIR to write them");
  test.setTimeout(300_000);
  await pictures(page, mock, LAPTOP, browserName);
});
