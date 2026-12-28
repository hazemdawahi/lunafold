import { aLongFolder, anUprightPhoto, aServerStopsInPlace, aToastOverASheet, theFocusComesBackAfterATap, theListsComeFirst, theTabsOfAProject } from "./calm-cases.ts";
import { test } from "./fixtures.ts";
import { PHONE } from "./look.ts";

test.use({ ourSessions: true });

// What comes first and what keeps its place, in both phone browsers.

test.describe(() => {
  test.use({ viewport: PHONE });

  test("phone: the lists and the first question come before the code of the other screens", async ({ page, mock }) => {
    await theListsComeFirst(page, mock);
  });

  test("phone: a long folder draws what is seen, and the way back finds the reader's place", async ({ page, mock }) => {
    await aLongFolder(page, mock);
  });

  test("phone: from a project to its files and back its two tabs stay at their place", async ({ page, mock }) => {
    await theTabsOfAProject(page, mock);
  });

  test("phone: a server that stops moves nothing on its page, and a no leaves the keyboard on Stop", async ({ page, mock }) => {
    await aServerStopsInPlace(page, mock);
  });

  test("phone: a toast stands over an open sheet, not on its buttons", async ({ page, mock }) => {
    await aToastOverASheet(page, mock);
  });

  test("phone: an upright photo keeps its shape and lies over no word", async ({ page, mock }) => {
    test.slow(); // the page makes a large photo smaller: seconds of work for a busy processor
    await anUprightPhoto(page, mock);
  });

  test("phone: what a tap opened gives the focus back to what was tapped", async ({ page, mock }) => {
    await theFocusComesBackAfterATap(page, mock, true);
  });
});
