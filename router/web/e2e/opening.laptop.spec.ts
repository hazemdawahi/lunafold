import { test } from "./fixtures.ts";
import { lateFontsMoveNothing, theMoonGoesToItsPlace, theOpeningFades } from "./opening-cases.ts";

test.use({ ourSessions: true });

// How the app opens beside the sidebar, at 1440x900.

test("laptop: the opening's moon goes from the middle to its place on Home, and the rest fades in around it", async ({ page, mock }) => {
  await theMoonGoesToItsPlace(page, mock);
});

test("laptop: over a screen without a moon the opening fades", async ({ page, mock }) => {
  await theOpeningFades(page, mock);
});

test("laptop: nothing moves when the page's fonts come late", async ({ page, mock }) => {
  await lateFontsMoveNothing(page, mock, "/#/machines");
});
