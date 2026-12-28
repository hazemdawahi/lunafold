import { onBothSides, test } from "./fixtures.ts";
import { PHONE, SHOTS_DIR } from "./look.ts";
import {
  aBigOneIsNotReplaced,
  aDeletedOneIsGone,
  aFileHasItsPage,
  aFolderIsOneLine,
  aLongListStaysPut,
  aNewSessionSaysItToo,
  anOlderHub,
  aSessionNeedsNoLine,
  aWayIsOneCommand,
  everyLineReads,
  filesHaveTheBigOnes,
  nothingJumps,
  offlineTakesThePlace,
  thePickSaysWhatComesAlong,
  theOnlyCopyIsNamed,
  theSessionSaysWhatComes,
  theSessionStaysQuiet,
  pictures,
} from "./big-files-cases.ts";

// Where big files are and what comes, in both phone browsers (big-files-cases.ts).

test.use({ viewport: PHONE });

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("phone: a session says what its server waits for, and says nothing once it is there", async ({ page, mock }) => {
    await theSessionSaysWhatComes(page, mock);
  });

  test("phone: a session has no line for another project, for a computer, and for a result that comes home", async ({ page, mock }) => {
    await theSessionStaysQuiet(page, mock);
  });

  test("phone: a session opens when the line cannot be downloaded", async ({ page, mock }) => {
    await aSessionNeedsNoLine(page, mock);
  });

  test("phone: one line stands under the head while the hub is away", async ({ page, mock }) => {
    await offlineTakesThePlace(page, mock);
  });
});

onBothSides(() => {
  test("phone: big files stand in their folder, with their size and where they are", async ({ page, mock }) => {
    await filesHaveTheBigOnes(page, mock, "phone");
  });
});

test("phone: a big file's page says where it is and brings it with one tap", async ({ page, mock }) => {
  await aFileHasItsPage(page, mock, "phone");
});

test("phone: a folder of data is one line, with the same words at its top", async ({ page, mock }) => {
  await aFolderIsOneLine(page, mock);
});

test("phone: a big file that was deleted is gone, and its old version does not come back", async ({ page, mock }) => {
  await aDeletedOneIsGone(page, mock);
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("phone: the list of machines has one hint, and the choice stays open", async ({ page, mock }) => {
    await thePickSaysWhatComesAlong(page, mock);
  });

  test("phone: a new session's list of machines has the same hint", async ({ page, mock }) => {
    await aNewSessionSaysItToo(page, mock);
  });

  test("phone: with an older hub everything is as it was", async ({ page, mock }) => {
    await anOlderHub(page, mock);
  });
});

test("phone: before a server is removed the question names what is only on it", async ({ page, mock }) => {
  await theOnlyCopyIsNamed(page, mock);
});

test("phone: a file without a way says which command opens one", async ({ page, mock }) => {
  await aWayIsOneCommand(page, mock);
});

test("phone: a file sent from the page never takes the place of a big one", async ({ page, mock }) => {
  await aBigOneIsNotReplaced(page, mock);
});

test("phone: 5,000 of them scroll while the hub has news", async ({ page, mock, browserName }) => {
  await aLongListStaysPut(page, mock, browserName);
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("phone: every line reads in both themes, with long and odd names", async ({ page, mock }) => {
    await everyLineReads(page, mock, "phone");
  });
});

test("phone: nothing jumps when a folder with big files opens", async ({ page, mock }) => {
  await nothingJumps(page, mock);
});

test("phone: pictures of every state", async ({ page, mock }) => {
  test.skip(!SHOTS_DIR, "set LF_SHOTS_DIR to take them");
  test.setTimeout(180_000);
  await pictures(page, mock, PHONE);
});
