import { onBothSides, test } from "./fixtures.ts";
import {
  aLook,
  anOpenLineFollows,
  aStop,
  aStopThatReachesNobody,
  everyStateReads,
  itsMachineGoesAway,
  itsMachineSleeps,
  names,
  needsAYes,
  nothingWithoutAJob,
  oneOfEachKind,
  pictures,
  sixty,
  theListHasItsRoom,
  theSameCommandTwice,
  twoAtOnce,
  twoWhileTheLaptopSleeps,
  whileTheHubIsAway,
  withoutASession,
} from "./jobs-cases.ts";
import { PHONE, SHOTS_DIR } from "./look.ts";

// The commands that run on the owner's machines, in both phone browsers (jobs-cases.ts).

test.use({ viewport: PHONE });

onBothSides(() => {
  test("phone: without a job there is nothing, and nothing is loaded for it", async ({ page, mock }) => {
    await nothingWithoutAJob(page, mock);
  });

  test("phone: a job shows before the first session", async ({ page, mock }) => {
    await withoutASession(page, mock);
  });

  test("phone: two at once on two machines, and Stop asks for the right one", async ({ page, mock }) => {
    await twoAtOnce(page, mock);
  });

  test("phone: two that run and end while the laptop that asked for them sleeps", async ({ page, mock }) => {
    await twoWhileTheLaptopSleeps(page, mock);
  });

  test("phone: one of each kind, the trouble over what runs", async ({ page, mock }) => {
    await oneOfEachKind(page, mock);
  });

  test("phone: every state has its words, in both themes and for the keyboard", async ({ page, mock, browserName }) => {
    await everyStateReads(page, mock, browserName);
  });

  test("phone: a tap shows where it runs, who asked, and the last lines", async ({ page, mock }) => {
    await aLook(page, mock);
  });

  test("phone: an open line has the last lines of the job as it is now", async ({ page, mock }) => {
    await anOpenLineFollows(page, mock);
  });

  test("phone: the same command in two projects is told apart", async ({ page, mock }) => {
    await theSameCommandTwice(page, mock);
  });

  test("phone: no time runs on while the hub is away", async ({ page, mock }) => {
    await whileTheHubIsAway(page, mock);
  });

  test("phone: Stop asks once, and says Stopping until the machine answers", async ({ page, mock }) => {
    await aStop(page, mock);
  });

  test("phone: a Stop for a machine that is away stops nothing, now and later", async ({ page, mock }) => {
    await aStopThatReachesNobody(page, mock);
  });

  test("phone: a job of a computer that sleeps goes on when it wakes", async ({ page, mock }) => {
    await itsMachineSleeps(page, mock);
  });

  test("phone: a job of a server that is away is shown as it was", async ({ page, mock }) => {
    await itsMachineGoesAway(page, mock);
  });

  test("phone: sixty jobs are three lines, and what failed among the rest is said", async ({ page, mock }) => {
    await sixty(page, mock);
  });

  test("phone: a page that opens again has the room of the list from the start", async ({ page, mock }) => {
    await theListHasItsRoom(page, mock);
  });

  test("phone: a very long name and right-to-left letters have their room", async ({ page, mock }) => {
    await names(page, mock);
  });
});

// Without them the question stands on the same screen (dashboard-cases.ts, five jobs).
test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("phone: a start that needs the yes leads to the values of its project", async ({ page, mock, authenticator }) => {
    await needsAYes(page, mock, authenticator);
  });
});

test("phone: pictures of the states", async ({ page, mock, browserName }) => {
  test.skip(!SHOTS_DIR || browserName !== "chromium", "set LF_SHOTS_DIR to take them");
  test.setTimeout(120_000);
  await pictures(page, mock, PHONE);
});
