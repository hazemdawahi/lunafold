import { aLongFolder, aServerStopsInPlace, theFocusComesBackAfterATap, theFolderMakesRoom, theListsComeFirst, theSidebarStandsStill, theTabsOfAProject } from "./calm-cases.ts";
import { test } from "./fixtures.ts";

test.use({ ourSessions: true });

// What comes first and what keeps its place, beside the sidebar at 1440x900.

test("laptop: the lists and the first question come before the code of the other screens", async ({ page, mock }) => {
  await theListsComeFirst(page, mock);
});

test("laptop: a long folder draws what is seen, and the way back finds the reader's place", async ({ page, mock }) => {
  await aLongFolder(page, mock);
});

test("laptop: a file comes in beside its folder, whose columns go to the room that is left, and back", async ({ page, mock }) => {
  await theFolderMakesRoom(page, mock);
});

test("laptop: from a project to its files and back its two tabs stay at their place", async ({ page, mock }) => {
  await theTabsOfAProject(page, mock);
});

test("laptop: a server that stops moves nothing on its page, and a no leaves the keyboard on Stop", async ({ page, mock }) => {
  await aServerStopsInPlace(page, mock);
});

test("laptop: a session at work moves nothing in the sidebar", async ({ page, mock }) => {
  await theSidebarStandsStill(page, mock);
});

test("laptop: what a click opened gives the focus back to what was clicked", async ({ page, mock }) => {
  await theFocusComesBackAfterATap(page, mock, false);
});
