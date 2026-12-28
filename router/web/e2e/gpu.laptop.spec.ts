import { onBothSides, test } from "./fixtures.ts";
import {
  aRestartIsOneTap,
  aSessionStartsMeanwhile,
  doNotRestart,
  everyReasonIsSaid,
  everyStateReads,
  fromSetupToReady,
  longNamesHaveRoom,
  noRestartHere,
  pictures,
  programsAreAskedAbout,
  theNameInLists,
} from "./gpu-cases.ts";
import { LAPTOP, SHOTS_DIR } from "./look.ts";

// A server's graphics card on its page, at 1440x900 (gpu-cases.ts).

test.use({ viewport: LAPTOP });

onBothSides(() => {
  test("laptop: the card goes from its setup to ready without a tap", async ({ page, mock }) => {
    await fromSetupToReady(page, mock);
  });
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("laptop: a restart is one tap, waits for the reply, and the server is never Offline", async ({ page, mock }) => {
    await aRestartIsOneTap(page, mock);
  });
});

test("laptop: programs that a restart ends are named first", async ({ page, mock }) => {
  await programsAreAskedAbout(page, mock);
});

test("laptop: without a restart the server's own command stands there, and an older hub has no line", async ({ page, mock }) => {
  await noRestartHere(page, mock);
});

test("laptop: a kernel that is not whole is said before a Stop", async ({ page, mock }) => {
  await doNotRestart(page, mock);
});

test("laptop: every reason has the server's own words", async ({ page, mock }) => {
  await everyReasonIsSaid(page, mock);
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("laptop: the list has the card's name, and says when it is not ready", async ({ page, mock }) => {
    await theNameInLists(page, mock);
  });
});

test("laptop: long names and many cards have their room", async ({ page, mock }) => {
  await longNamesHaveRoom(page, mock);
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("laptop: a session goes on while the card is set up", async ({ page, mock }) => {
    await aSessionStartsMeanwhile(page, mock);
  });
});

test("laptop: every state reads in both themes", async ({ page, mock }) => {
  await everyStateReads(page, mock);
});

test("laptop: pictures of five states", async ({ page, mock, browserName }) => {
  test.skip(!SHOTS_DIR || browserName !== "chromium", "set LF_SHOTS_DIR to take them");
  await pictures(page, mock, LAPTOP);
});
