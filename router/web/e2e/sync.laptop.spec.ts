import { onBothSides, test } from "./fixtures.ts";
import { fallsBehindAndCatchesUp, filesOfTheProject, filesOnlyThere, onlyWhatDoesNotPass, serverWithoutTheFolder, theLineHasItsPlace } from "./sync-cases.ts";

// How far a machine's files are, beside the sidebar at 1440x900.

test("laptop: a server falls behind and catches up while the owner looks", async ({ page, mock }) => {
  await fallsBehindAndCatchesUp(page, mock);
});

test("laptop: a file that is only on one machine has its line until it has arrived", async ({ page, mock }) => {
  await filesOnlyThere(page, mock);
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("laptop: a project names its own files, and no other", async ({ page, mock }) => {
    await filesOfTheProject(page, mock);
  });
});

onBothSides(() => {
  test("laptop: the lists say only what does not pass by itself", async ({ page, mock }) => {
    await onlyWhatDoesNotPass(page, mock);
  });
});

test("laptop: the sentence has its place before the hub has said it", async ({ page, mock }) => {
  await theLineHasItsPlace(page, mock);
});

test("laptop: a server without the folder says why, and what to type", async ({ page, mock }) => {
  await serverWithoutTheFolder(page, mock);
});
