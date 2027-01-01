import { onBothSides, test } from "./fixtures.ts";
import { PHONE } from "./look.ts";
import { fallsBehindAndCatchesUp, filesOfTheProject, filesOnlyThere, onlyWhatDoesNotPass, serverWithoutTheFolder, theLineHasItsPlace } from "./sync-cases.ts";

// How far a machine's files are, at phone size, 390x844, in both phone browsers.

test.use({ viewport: PHONE });

test("a server falls behind and catches up while the owner looks", async ({ page, mock }) => {
  await fallsBehindAndCatchesUp(page, mock);
});

test("a file that is only on one machine has its line until it has arrived", async ({ page, mock }) => {
  await filesOnlyThere(page, mock);
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("a project names its own files, and no other", async ({ page, mock }) => {
    await filesOfTheProject(page, mock);
  });
});

onBothSides(() => {
  test("the lists say only what does not pass by itself", async ({ page, mock }) => {
    await onlyWhatDoesNotPass(page, mock);
  });
});

test("the sentence has its place before the hub has said it", async ({ page, mock }) => {
  await theLineHasItsPlace(page, mock);
});

test("a server without the folder says why, and what to type", async ({ page, mock }) => {
  await serverWithoutTheFolder(page, mock);
});
