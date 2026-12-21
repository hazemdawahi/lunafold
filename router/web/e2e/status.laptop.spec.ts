import type { Page } from "@playwright/test";
import { confirmStepUp, expect, leaveApp, openSignedIn, test, type MockClient } from "./fixtures.ts";
import {
  cleanupFailing,
  cleanupWarning,
  datesKeepTheirTime,
  emptyListFramed,
  headerActionWords,
  historyQuestion,
  LAPTOP,
  MORE_SCREENS,
  moreScreen,
  moreSheets,
  openedInAnotherApp,
  PHONE,
  presenceChips,
  railKeepsTheFocus,
  settingsUnits,
  shot,
  SHOTS_DIR,
  statusOverlay,
  statusScreen,
  TABLET,
  wants,
  wantsWidth,
  type Size,
  type StatusOverlay,
} from "./status-cases.ts";

// The Status place and everything under More on a tablet, 820x1180 (the sidebar collapsed to icons), and at laptop
// size, 1440x900. The Playwright project "chromium-laptop" runs this file; status.look.spec.ts has the phone.

for (const size of [TABLET, LAPTOP]) {
  test.describe(`${size.width} wide`, () => {
    test.use({ viewport: size });

    test("the status screen uses the width: the counts and the storage beside the mode and the machine", async ({ page, mock, browserName }) => {
      await statusScreen(page, mock, browserName);
    });

    test("a failing cleanup shows in the warnings with its reason, its first failure and its next try", async ({ page, mock }) => {
      await cleanupWarning(page, mock);
    });

    test("a lower Keep file history asks first; only Delete older history sends the confirmation", async ({ page, mock, browserName }) => {
      await historyQuestion(page, mock, browserName);
    });

    for (const screen of MORE_SCREENS) {
      test(`${screen.title} beside the rail of More, readable and reachable by keyboard`, async ({ page, mock, browserName }) => {
        await moreScreen(page, mock, screen, browserName);
      });
    }

    test("the rail of More keeps the focus on the link the keyboard used", async ({ page, mock }) => {
      await railKeepsTheFocus(page, mock);
    });

    test("the sheets under More are readable, reachable by keyboard and give the focus back", async ({ page, mock, browserName }) => {
      await moreSheets(page, mock, browserName);
    });

    test("each setting shows its unit inside its box, as wide as a number needs", async ({ page, mock }) => {
      await settingsUnits(page, mock);
    });

    test("the top bar's actions of a folder, Passkeys and App passwords say their word", async ({ page, mock }) => {
      await headerActionWords(page, mock);
    });

    test("an empty list under More says so in a dashed frame with an icon", async ({ page, mock }) => {
      await emptyListFramed(page, mock);
    });
  });
}

test.describe("1440 wide, in English", () => {
  test.use({ viewport: LAPTOP, locale: "en-US" });

  test("a sleeping laptop and an offline machine have grey chips; a device never seen is not seen yet", async ({ page, mock }) => {
    await presenceChips(page, mock);
  });

  test("a date under More has no seconds, and its time stays on one line with its AM or PM", async ({ page, mock }) => {
    await datesKeepTheirTime(page, mock);
  });
});

test.describe("pictures of the redone screens", () => {
  test.use({ deviceScaleFactor: 2 });

  // `LF_SHOTS_DIR=<dir> npx playwright test status.laptop -g pictures` writes them: every screen of the two places
  // and their sheets at 390, 820 and 1440 px, dark and light.
  test("status, its sheets and every screen under More", async ({ page, mock }) => {
    test.skip(SHOTS_DIR === "", "LF_SHOTS_DIR=<dir> writes them");
    test.setTimeout(900_000);
    const overlay = await statusOverlay(page);
    for (const size of [PHONE, TABLET, LAPTOP].filter((s) => wantsWidth(s.width))) {
      for (const scheme of ["dark", "light"] as const) {
        await pictures(page, mock, overlay, size, scheme);
      }
    }
  });
});

async function pictures(page: Page, mock: MockClient, overlay: StatusOverlay, size: Size, scheme: "dark" | "light"): Promise<void> {
  const name = (scene: string) => `${scene}-${size.width}-${scheme}`;
  /** The whole of a screen longer than the window: the window is made as tall as the screen for one picture. */
  const whole = async (scene: string) => {
    const height = await page.locator('[data-slot="page-scroll"]').evaluate((el) => Math.ceil(el.scrollHeight + el.getBoundingClientRect().top));
    const tabs = size.width < 768 ? 60 : 0;
    if (height + tabs <= size.height) return;
    await page.setViewportSize({ width: size.width, height: height + tabs });
    await shot(page, name(`${scene}-whole`));
    await page.setViewportSize(size);
  };
  const fresh = async (route: string, before?: () => Promise<void>) => {
    overlay.machine(null);
    overlay.warnings(null);
    // Off the app first: the same address again would not load the page anew.
    await leaveApp(page);
    await mock.reset();
    await page.context().clearCookies();
    await page.setViewportSize(size);
    await page.emulateMedia({ colorScheme: scheme });
    await before?.();
    await openSignedIn(page, mock, route);
  };
  const card = page.getByRole("region", { name: "Cloud machine" });
  const rows = page.locator('[data-slot="list-row"]');

  if (wants("status")) {
    await fresh("/#/status");
    await expect(card).toContainText("Running");
    // The mock's first push may carry the counts of its seed; a refresh reads the ones it serves.
    await page.getByRole("button", { name: "Refresh" }).click();
    await expect(page.locator('[data-slot="session-counts"]')).toContainText("total6");
    await shot(page, name("status"));
    await whole("status");
    await page.getByRole("button", { name: "Change size" }).click();
    const sizes = page.getByRole("dialog", { name: "Machine size" });
    await sizes.getByText("Medium: 2 performance CPUs, 4 GB").click();
    await shot(page, name("status-sizes"));
    await page.keyboard.press("Escape");
    await expect(sizes).toHaveCount(0);
  }

  if (wants("warnings")) {
    // The router's warning beside a cleanup that keeps failing.
    await fresh("/#/status", async () => overlay.warnings((router) => [...router, cleanupFailing(Date.now())]));
    const warnings = page.locator('[data-slot="status-warnings"]');
    await expect(warnings.locator('[data-slot="warning"]')).toHaveCount(2);
    await warnings.scrollIntoViewIfNeeded();
    await shot(page, name("status-warnings"));
  }

  if (wants("machine")) {
    // A machine that failed to start and is tried again, then one that was never set up.
    await fresh("/#/status", async () =>
      overlay.machine({
        state: "failed",
        startedAt: null,
        retry: { attempt: 2, nextAt: Date.now() + 3_600_000 },
        lastError: { code: "machine_insufficient_capacity", message: "no capacity for this size in iad", retryable: true, details: { region: "iad" } },
        usageToday: { day: "2026-12-19", runS: 5400, apiCostUsd: 1.25 },
      }),
    );
    await expect(card).toContainText("Failed to start");
    await card.scrollIntoViewIfNeeded();
    await shot(page, name("machine-failed"));
    await fresh("/#/status", async () => overlay.machine({ provider: "fly", state: "not_configured", size: null, region: null, startedAt: null }));
    await expect(card).toContainText("Not set up");
    await card.scrollIntoViewIfNeeded();
    await shot(page, name("machine-not-set-up"));
  }

  if (wants("more")) {
    await fresh("/#/more");
    await expect(page.getByRole("button", { name: "Sign out" })).toBeVisible();
    await shot(page, name("more"));
  }

  if (wants("settings")) {
    await fresh("/#/more/settings");
    await expect(page.getByLabel("Recent sessions")).toHaveValue("14");
    await shot(page, name("settings"));
    await whole("settings");
    await page.getByLabel("Recent sessions").fill("0");
    await page.getByLabel("Wait for an answer").fill("90");
    await expect(page.getByText("Allowed: 1–365 days.")).toBeVisible();
    await shot(page, name("settings-changed"));
    // A lower Keep file history: the question before older history is deleted.
    await page.getByLabel("Recent sessions").fill("14");
    await page.getByLabel("Wait for an answer").fill("60");
    await page.getByLabel("Keep file history").fill("1");
    await page.getByRole("button", { name: "Save" }).click();
    await confirmStepUp(page);
    const question = page.getByRole("alertdialog", { name: "Keep file history for 1 day instead of 30?" });
    await expect(question).toBeVisible();
    await shot(page, name("settings-history-question"));
    await page.keyboard.press("Escape");
  }

  if (wants("app-password")) {
    await fresh("/#/more/app-passwords");
    await expect(rows).toHaveCount(1);
    await shot(page, name("app-passwords"));
    await page.getByRole("button", { name: "Create app password" }).click();
    const sheet = page.getByRole("dialog", { name: "New app password" });
    await sheet.getByPlaceholder("iPhone Owlfiles").fill("iPad Owlfiles");
    await sheet.getByLabel("All spaces").uncheck();
    await sheet.getByLabel("Projects").check();
    await shot(page, name("app-password-new"));
    await sheet.getByRole("button", { name: "Create" }).click();
    await confirmStepUp(page);
    await expect(page.getByRole("dialog", { name: "Connect a file app" }).getByLabel("App password")).toBeVisible();
    await shot(page, name("app-password-shown"));
    await page.keyboard.press("Escape");
  }

  if (wants("opened")) {
    await fresh("/#/more/opened");
    await openedInAnotherApp(page, []);
    await page.reload();
    await expect(page.getByText("Files you open in another app show up here until you replace them.")).toBeVisible();
    await shot(page, name("opened-empty"));
    await openedInAnotherApp(page, ["docs/budget.xlsx", "docs/plan.md"]);
    await page.reload();
    await expect(rows).toHaveCount(2);
    await shot(page, name("opened"));
  }

  if (wants("device")) {
    await fresh("/#/more/devices");
    await expect(rows).toHaveCount(2);
    await shot(page, name("devices"));
    await rows.filter({ hasText: "Studio MacBook" }).getByRole("button", { name: "Rename" }).click();
    await expect(page.getByRole("dialog", { name: "Rename device" })).toBeVisible();
    await shot(page, name("device-rename"));
    await page.keyboard.press("Escape");
  }

  if (wants("passkey")) {
    await fresh("/#/more/passkeys");
    await expect(rows).toHaveCount(1);
    await shot(page, name("passkeys"));
    await page.getByRole("button", { name: "Add a passkey" }).click();
    await expect(page.getByRole("dialog", { name: "Add a passkey" })).toBeVisible();
    await shot(page, name("passkey-add"));
    await page.keyboard.press("Escape");
    await page.getByRole("button", { name: "Get a setup link" }).click();
    await confirmStepUp(page);
    await expect(page.getByRole("dialog", { name: "Setup link" }).getByLabel("Setup link")).toBeVisible();
    await shot(page, name("passkey-setup-link"));
    await page.keyboard.press("Escape");
  }

  if (wants("web-sessions")) {
    // Another browser is signed in too.
    await fresh("/#/more/web-sessions", () => mock.signIn(page.context()));
    await expect(rows).toHaveCount(2);
    await shot(page, name("web-sessions"));
  }
}
