import type { Page } from "@playwright/test";
import { expect, leaveApp, onBothSides, test, type MockClient } from "./fixtures.ts";
import { LAPTOP, PHONE, shot, SHOTS_DIR, TABLET, wants, wantsWidth, wholeShot, type Size } from "./look.ts";
import { signInOn, waitsInItsShape } from "./machines-cases.ts";
import { aRowGoes, backToTheRow, datesKeepTheirTime, emptyListSaysSo, mainActions, openedInAnotherApp, rows, SETTINGS_ON_THEIR_WAY, SETTINGS_SCREENS, settingsScreen, settingsSheets, theSlowLineMovesNothing } from "./settings-cases.ts";

// Settings and its pages on a tablet, 820x1180 (the sidebar collapsed to icons), and at laptop size, 1440x900. The
// Playwright project "chromium-laptop" runs this file; settings.spec.ts has the phone.

for (const size of [TABLET, LAPTOP]) {
  test.describe(`${size.width} wide`, () => {
    test.use({ viewport: size });

    onBothSides(() => {
      for (const screen of SETTINGS_SCREENS) {
        test(`${screen.title} in one column beside the sidebar, readable and reachable by keyboard`, async ({ page, mock, browserName }) => {
          await settingsScreen(page, mock, screen, browserName);
        });
      }

      test("what stands in for Settings and its pages has their shape, and they fade in", async ({ page, mock, browserName }) => {
        test.slow();
        await waitsInItsShape(page, mock, SETTINGS_ON_THEIR_WAY(mock.ourSessions), browserName);
      });
    });

    test("a list that the hub is slow with says so where it moves nothing", async ({ page, mock }) => {
      await theSlowLineMovesNothing(page, mock);
    });

    test("a browser that is signed out leaves the list at once, and what stands under it is seen to come up", async ({ page, mock }) => {
      await aRowGoes(page, mock);
    });

    test("the keyboard goes into a page of Settings and back to the row it used", async ({ page, mock }) => {
      await backToTheRow(page, mock);
    });

    test("the sheets under Settings are readable, reachable by keyboard and give the focus back", async ({ page, mock, browserName }) => {
      await settingsSheets(page, mock, browserName);
    });

    test("the main actions of Passkeys and File apps say their words, as wide as those", async ({ page, mock }) => {
      await mainActions(page, mock);
    });

    test("an empty list under Settings says what will come there, and then has it", async ({ page, mock }) => {
      await emptyListSaysSo(page, mock);
    });
  });
}

test.describe("1440 wide, in English", () => {
  test.use({ viewport: LAPTOP, locale: "en-US" });

  test("a date under Settings has no seconds, and its time stays on one line with its AM or PM", async ({ page, mock }) => {
    await datesKeepTheirTime(page, mock);
  });
});

test.describe("pictures of Settings", () => {
  test.use({ deviceScaleFactor: 2, locale: "en-US" });

  // `LF_SHOTS_DIR=<dir> npx playwright test settings.laptop -g pictures` writes them: every page of Settings and its
  // sheets at 390, 820 and 1440 px, dark and light, on its way, loaded, empty and failing.
  test("Settings, its pages and their sheets", async ({ page, mock }) => {
    test.skip(SHOTS_DIR === "", "LF_SHOTS_DIR=<dir> writes them");
    test.setTimeout(900_000);
    for (const size of [PHONE, TABLET, LAPTOP].filter((s) => wantsWidth(s.width))) {
      for (const scheme of ["dark", "light"] as const) await pictures(page, mock, size, scheme);
    }
  });
});

/** Another browser that is signed in, as the hub would know it. */
const OTHER = "Mozilla/5.0 (Linux; Android 17; Pixel Tablet) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36";

async function pictures(page: Page, mock: MockClient, size: Size, scheme: "dark" | "light"): Promise<void> {
  const name = (scene: string) => `${scene}-${size.width}-${scheme}`;
  /** Signed in and off the app, with nothing kept from last time: the same address again would not load the page anew. */
  const ready = async (before?: () => Promise<void>) => {
    await leaveApp(page);
    await mock.reset();
    await page.context().clearCookies();
    await page.evaluate(() => localStorage.clear());
    await page.setViewportSize(size);
    await page.emulateMedia({ colorScheme: scheme });
    await mock.home("busy");
    await before?.();
    await signInOn(page, size);
  };
  const fresh = async (route: string, before?: () => Promise<void>) => {
    await ready(before);
    await page.goto(route);
    await expect(page.locator('[data-slot="screen-header"]').first()).toBeVisible();
  };

  if (wants("settings")) {
    await fresh("/#/settings", async () => {
      await page.request.post("/__mock/login", { data: {}, headers: { "User-Agent": OTHER } });
      await mock.models();
    });
    await expect(page.locator('[data-slot="settings-page"]', { hasText: "Signed-in browsers" })).toContainText("This one and 1 more");
    await shot(page, name("settings"));
    await wholeShot(page, name("settings-whole"), size);
    // The lists are on their way: a skeleton stands for each value.
    await ready();
    for (const path of ["passkeys", "web-sessions", "app-passwords"]) await mock.delay(60_000, { method: "GET", path: `/v1/${path}` });
    await page.goto("/#/settings");
    await expect(page.locator('[data-slot="settings-page"]')).toHaveCount(3);
    await page.waitForTimeout(700);
    await shot(page, name("settings-loading"));
    await page.goto("/#/settings/passkeys");
    await expect(page.locator('main [aria-busy="true"]')).toBeAttached();
    await page.waitForTimeout(700);
    await shot(page, name("settings-passkeys-loading"));
    // The hub is there, and slow: after 2 seconds a line says so.
    await expect(page.locator('[data-slot="slow-line"]')).toBeVisible();
    await shot(page, name("settings-passkeys-slow"));
    await mock.delay(0);
  }

  if (wants("file-apps")) {
    await fresh("/#/settings/file-apps");
    await expect(rows(page)).toHaveCount(1);
    await openedInAnotherApp(page, ["docs/budget.xlsx", "docs/plan.md"]);
    await page.reload();
    await expect(page.locator('[data-slot="opened-in-apps"] [data-slot="list-row"]')).toHaveCount(2);
    await shot(page, name("file-apps"));
    await wholeShot(page, name("file-apps-whole"), size);
    await page.getByRole("button", { name: "Create app password" }).click();
    const sheet = page.getByRole("dialog", { name: "New app password" });
    await sheet.getByPlaceholder("iPhone Owlfiles").fill("iPad Owlfiles");
    await shot(page, name("file-apps-new"));
    await sheet.getByRole("button", { name: "Create" }).click();
    await expect(page.getByRole("dialog", { name: "Connect a file app" }).getByLabel("App password")).toBeVisible();
    await shot(page, name("file-apps-shown"));
    await page.keyboard.press("Escape");
    // None yet.
    await openedInAnotherApp(page, []);
    await rows(page).filter({ hasText: "Files app" }).getByRole("button", { name: /^Revoke/ }).click();
    await page.getByRole("alertdialog").getByRole("button", { name: "Revoke" }).click();
    await rows(page).filter({ hasText: "iPad Owlfiles" }).getByRole("button", { name: /^Revoke/ }).click();
    await page.getByRole("alertdialog").getByRole("button", { name: "Revoke" }).click();
    await page.reload();
    await expect(page.getByText("None yet.")).toBeVisible();
    await shot(page, name("file-apps-empty"));
  }

  if (wants("passkeys")) {
    await fresh("/#/settings/passkeys");
    await expect(rows(page)).toHaveCount(1);
    await shot(page, name("passkeys"));
    await page.getByRole("button", { name: "Add a passkey" }).click();
    await expect(page.getByRole("dialog", { name: "Add a passkey" })).toBeVisible();
    await shot(page, name("passkeys-add"));
    await page.keyboard.press("Escape");
    await page.getByRole("button", { name: "Get a setup link" }).click();
    await expect(page.getByRole("dialog", { name: "Setup link" }).getByLabel("Setup link")).toBeVisible();
    await shot(page, name("passkeys-link"));
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await page.getByRole("button", { name: "Delete iPhone" }).click();
    await expect(page.getByRole("alertdialog")).toBeVisible();
    await shot(page, name("passkeys-delete"));
    await page.keyboard.press("Escape");
    // The hub does not answer for the list, as a hub that is busy does (503): the page says so in its own words.
    await ready(() => mock.fail({ method: "GET", path: "/v1/passkeys", status: 503, code: "unavailable", times: 20 }));
    await page.goto("/#/settings/passkeys");
    await expect(page.getByRole("button", { name: "Try again" })).toBeVisible({ timeout: 20_000 });
    await shot(page, name("passkeys-failing"));
  }

  if (wants("browsers")) {
    // Another browser is signed in too, and something changed on the account.
    await fresh("/#/settings/browsers", async () => {
      await page.request.post("/__mock/login", { data: {}, headers: { "User-Agent": OTHER } });
      await mock.warnings(["security_event"]);
    });
    await expect(rows(page)).toHaveCount(2);
    await shot(page, name("browsers"));
    await rows(page).nth(1).getByRole("button", { name: "Sign out Chrome on Android" }).click();
    await expect(page.getByRole("alertdialog")).toBeVisible();
    await shot(page, name("browsers-sign-out"));
    await page.keyboard.press("Escape");
  }
}
