import { confirmStepUp, expect, openSignedIn, test } from "./fixtures.ts";
import {
  cleanupFailing,
  cleanupWarning,
  datesKeepTheirTime,
  emptyListFramed,
  fieldsClearOfTheTabBar,
  headerActionWords,
  historyQuestion,
  historyQuestionKeys,
  MORE_SCREENS,
  moreScreen,
  moreSheets,
  PHONE,
  presenceChips,
  settingsUnits,
  shot,
  SHOTS_DIR,
  statusOverlay,
  statusScreen,
} from "./status-cases.ts";

// The Status place and everything under More at phone size, 390x844, in both phone browsers: the new look, one screen
// at a time with the tabs at the bottom. status.laptop.spec.ts has the same cases on a tablet and a laptop, and the
// pictures.

test.use({ viewport: PHONE });

test("phone: the status screen in one column, readable and reachable by keyboard; the sizes sheet gives the focus back", async ({ page, mock, browserName }) => {
  await statusScreen(page, mock, browserName);
});

test("phone: a failing cleanup shows in the warnings with its reason, its first failure and its next try", async ({ page, mock }) => {
  await cleanupWarning(page, mock);
});

test("phone: a lower Keep file history asks first; only Delete older history sends the confirmation", async ({ page, mock, browserName }) => {
  await historyQuestion(page, mock, browserName);
});

test("phone: the keys that move the focus go round the history question's two buttons, Option+Tab in Safari too", async ({ page, mock, browserName }) => {
  await historyQuestionKeys(page, mock, browserName);
});

test("phone: a field the keyboard reaches at the foot of the screen shows whole, clear of the tab bar", async ({ page, mock, browserName }) => {
  await fieldsClearOfTheTabBar(page, mock, browserName);
});

for (const screen of MORE_SCREENS) {
  test(`phone: ${screen.title} in the new look, readable and reachable by keyboard`, async ({ page, mock, browserName }) => {
    await moreScreen(page, mock, screen, browserName);
  });
}

test("phone: the sheets under More are readable, reachable by keyboard and give the focus back", async ({ page, mock, browserName }) => {
  await moreSheets(page, mock, browserName);
});

test("phone: each setting shows its unit inside its box, which is as wide as the card", async ({ page, mock }) => {
  await settingsUnits(page, mock);
});

test("phone: the top bar's actions of a folder, Passkeys and App passwords are icons alone", async ({ page, mock }) => {
  await headerActionWords(page, mock);
});

test("phone: a sleeping laptop and an offline machine have grey chips; a device never seen is not seen yet", async ({ page, mock }) => {
  await presenceChips(page, mock);
});

test("phone: an empty list under More says so in a dashed frame with an icon", async ({ page, mock }) => {
  await emptyListFramed(page, mock);
});

test.describe("in English", () => {
  test.use({ locale: "en-US" });

  test("phone: a date under More has no seconds, and its time stays on one line with its AM or PM", async ({ page, mock }) => {
    await datesKeepTheirTime(page, mock);
  });
});

test.describe("pictures in Safari", () => {
  test.use({ deviceScaleFactor: 2 });

  // `LF_SHOTS_DIR=<dir> npx playwright test status.look -g pictures --project webkit-iphone`; status.laptop.spec.ts
  // takes every screen in Chromium.
  test("status, its warnings and sheets, the history question and More", async ({ page, mock, browserName }) => {
    test.skip(SHOTS_DIR === "" || browserName !== "webkit", "LF_SHOTS_DIR=<dir> writes them, in WebKit");
    test.setTimeout(300_000);
    const overlay = await statusOverlay(page);
    overlay.warnings((router) => [...router, cleanupFailing(Date.now())]);
    for (const scheme of ["dark", "light"] as const) {
      const name = (scene: string) => `webkit-${scene}-390-${scheme}`;
      await page.emulateMedia({ colorScheme: scheme });
      await mock.reset();
      await page.context().clearCookies();
      await openSignedIn(page, mock, "/#/status");
      await expect(page.getByRole("region", { name: "Cloud machine" })).toContainText("Running");
      await shot(page, name("status"));
      await page.locator('[data-slot="status-warnings"]').scrollIntoViewIfNeeded();
      await shot(page, name("status-warnings"));
      await page.getByRole("button", { name: "Change size" }).click();
      await expect(page.getByRole("dialog", { name: "Machine size" }).getByRole("radio")).toHaveCount(3);
      await shot(page, name("status-sizes"));
      await page.keyboard.press("Escape");
      await page.goto("/#/more");
      await expect(page.getByRole("button", { name: "Sign out" })).toBeVisible();
      await shot(page, name("more"));
      await page.goto("/#/more/settings");
      await page.getByLabel("Keep file history").fill("1");
      await page.getByRole("button", { name: "Save" }).click();
      await confirmStepUp(page);
      await expect(page.getByRole("alertdialog", { name: "Keep file history for 1 day instead of 30?" })).toBeVisible();
      await shot(page, name("settings-history-question"));
      await page.keyboard.press("Escape");
      await page.goto("/#/more/app-passwords");
      await expect(page.locator('[data-slot="list-row"]')).toHaveCount(1);
      await shot(page, name("app-passwords"));
    }
  });
});
