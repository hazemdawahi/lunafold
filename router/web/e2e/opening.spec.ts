import { test } from "./fixtures.ts";
import { PHONE } from "./look.ts";
import { lateFontsMoveNothing, theMoonGoesToItsPlace, theOpeningFades, theOpeningStandsStill } from "./opening-cases.ts";

// How the app opens, in both phone browsers.

test.use({ viewport: PHONE });

test("phone: the opening's moon goes from the middle to its place on Home, and the rest fades in around it", async ({ page, mock }) => {
  await theMoonGoesToItsPlace(page, mock);
});

test("phone: over a screen without a moon the opening fades", async ({ page, mock }) => {
  await theOpeningFades(page, mock);
});

test("phone: with reduced motion the opening is one still picture", async ({ page, mock }) => {
  await theOpeningStandsStill(page, mock);
});

test("phone: nothing moves when the page's fonts come late", async ({ page, mock }) => {
  await lateFontsMoveNothing(page, mock, "/#/machines");
  await lateFontsMoveNothing(page, mock, "/#/");
});
