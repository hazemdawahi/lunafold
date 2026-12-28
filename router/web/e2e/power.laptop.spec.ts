import { onBothSides, test } from "./fixtures.ts";
import { LAPTOP, SHOTS_DIR } from "./look.ts";
import {
  aFailedStopIsSeen,
  aLongName,
  aMessageNeverStartsAServer,
  aPickAsksForTheUnlock,
  aRefusedStartSendsNothing,
  aStartIsOneTapAndTheUnlock,
  aStopIsCutShortOrTakenBack,
  aStopIsOneTap,
  anOlderHub,
  backAfterAnHour,
  eachChangeIsHeardOnce,
  everyStateReads,
  filesThatWouldBeLost,
  oneQuestionForAllThatIsLost,
  pictures,
  startAndSend,
  theHubKnowsMore,
  thePageGoesAfterTheTap,
  theStartKey,
  whyNot,
} from "./power-cases.ts";

// Stop and Start of a server, and "Start and send", at 1440x900 (power-cases.ts).

test.use({ viewport: LAPTOP });

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("laptop: a server stops with one tap: its replies end, everything is saved, and it goes off", async ({ page, mock }) => {
    await aStopIsOneTap(page, mock);
  });
});

test("laptop: a stop is cut short with Stop now, and taken back with Keep it on", async ({ page, mock }) => {
  await aStopIsCutShortOrTakenBack(page, mock);
});

test("laptop: a server starts with one tap and the unlock, on its page and in the list", async ({ page, mock }) => {
  await aStartIsOneTapAndTheUnlock(page, mock);
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("laptop: one question names all that a stop ends, and follows the server while it is open", async ({ page, mock }) => {
    await oneQuestionForAllThatIsLost(page, mock);
  });
});

test("laptop: files that cannot be saved are named before they are lost", async ({ page, mock }) => {
  await filesThatWouldBeLost(page, mock);
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("laptop: a program that only the hub knows of is asked about in the same way", async ({ page, mock }) => {
    await theHubKnowsMore(page, mock);
  });
});

test("laptop: a start that failed says why and leads to the provider, and a server without a way says why it stays on", async ({ page, mock }) => {
  await whyNot(page, mock);
});

onBothSides(() => {
  test("laptop: a stop that failed is seen on the server's page and in the list", async ({ page, mock }) => {
    await aFailedStopIsSeen(page, mock);
  });
});

test("laptop: the start key is one line with one tap, and one more takes it back", async ({ page, mock }) => {
  await theStartKey(page, mock);
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("laptop: Start and send is one tap and the unlock, and the message goes once", async ({ page, mock }) => {
    await startAndSend(page, mock);
  });

  test("laptop: a refused start sends nothing and keeps the message", async ({ page, mock }) => {
    await aRefusedStartSendsNothing(page, mock);
  });

  test("laptop: a page that goes right after the tap has sent its message, once", async ({ page, mock }) => {
    await thePageGoesAfterTheTap(page, mock);
  });

  test("laptop: a message alone never starts a server", async ({ page, mock }) => {
    await aMessageNeverStartsAServer(page, mock);
  });

  test("laptop: a pick of a server that is off asks for the unlock", async ({ page, mock }) => {
    await aPickAsksForTheUnlock(page, mock);
  });
});

test("laptop: a page that comes back after an hour shows how the server is now", async ({ page, mock }) => {
  await backAfterAnHour(page, mock);
});

test("laptop: an older hub has the card of before", async ({ page, mock }) => {
  await anOlderHub(page, mock);
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("laptop: a name of 32 characters has its room", async ({ page, mock }) => {
    await aLongName(page, mock);
  });
});

test("laptop: a screen reader hears each change of the state once", async ({ page, mock }) => {
  await eachChangeIsHeardOnce(page, mock);
});

test("laptop: every state reads in both themes", async ({ page, mock }) => {
  await everyStateReads(page, mock);
});

test("laptop: pictures of every state", async ({ page, mock, browserName }) => {
  test.skip(!SHOTS_DIR || browserName !== "chromium", "set LF_SHOTS_DIR to take them");
  test.setTimeout(180_000);
  await pictures(page, mock, LAPTOP);
});
