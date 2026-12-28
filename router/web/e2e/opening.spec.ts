import { test } from "./fixtures.ts";
import { PHONE } from "./look.ts";
import { lateFontsMoveNothing, theMoonGoesToItsPlace, theOpeningFades, theOpeningStandsStill } from "./opening-cases.ts";

// How the app opens, in both phone browsers.

test.use({ ourSessions: true, viewport: PHONE });

test("phone: the opening's moon goes from the middle to its place on Home, and the rest fades in around it", async ({ page, mock }) => {
  await theMoonGoesToItsPlace(page, mock);
});

test("phone: over a screen without a moon the opening fades", async ({ page, mock }) => {
  await theOpeningFades(page, mock);
});

test("phone: with reduced motion the opening is one still picture", async ({ page, mock }) => {
  await theOpeningStandsStill(page, mock);
});

// A test for each: a browser can keep the fonts of the page before.
for (const [screen, at] of [["Machines", "/#/machines"], ["Home", "/#/"]] as const) {
  test(`phone: nothing moves on ${screen} when the page's fonts come late`, async ({ page, mock, browserName }) => {
    test.skip(browserName === "webkit" && process.platform === "linux", "WebKit finds the bold stand-in by its name on an Apple device, and not on Linux");
    await lateFontsMoveNothing(page, mock, at);
  });
}
