import { expect, openSignedIn, test } from "./fixtures.ts";
import { ADMIN_REQUEST_ID, ADMIN_USER_CODE, S_MAIN, SETUP_CODE } from "./mock/ids.ts";
import { aBusyButtonKeepsTheFocus, approveAndStepUp, confirmIsAnAlertDialog, dialogsOpenWithoutMotion, focusBackAfterConfirmAndPasskey, mainButtonLook, setup, spinnerStandsStill, sheetKeepsTheFocus, shot, SHOTS_DIR, signIn, toastsAreAnnounced } from "./kit-cases.ts";

// The shared parts (sheets, dialogs, toasts, buttons, fields) and the screens before sign-in at laptop size, 1440x900,
// and on a tablet, 820x1180. The Playwright project "chromium-laptop" runs this file; kit.spec.ts has the phone.

test.describe("before sign-in", () => {
  test.use({ withCredential: false });

  test("laptop: the sign-in screen is a card in the middle of the window, in both themes", async ({ page }) => {
    await signIn(page, "laptop");
  });

  test("laptop: the setup screen has a labelled field and the main button", async ({ page }) => {
    await setup(page, "laptop");
  });
});

test("laptop: the approve screen; its passkey dialog is in the middle, keeps the focus and gives it back", async ({ page, mock, browserName }) => {
  await approveAndStepUp(page, mock, "laptop", browserName);
});

test("laptop: a sheet is a dialog in the middle without the phone's handle; it keeps the focus, closes on Escape and gives the focus back", async ({ page, mock, browserName }) => {
  await sheetKeepsTheFocus(page, mock, "laptop", browserName);
});

test("laptop: a confirm is an alert dialog that starts on Cancel", async ({ page, mock, browserName }) => {
  await confirmIsAnAlertDialog(page, mock, "laptop", browserName);
});

test("laptop: a busy button keeps the focus, and a passkey dialog in the middle of its action gives it back", async ({ page, mock }) => {
  await aBusyButtonKeepsTheFocus(page, mock);
});

test("laptop: a toast is announced to a screen reader and takes no taps", async ({ page, mock }) => {
  await toastsAreAnnounced(page, mock);
});

test("laptop: the main button is the brand's violet with white text, light and dark", async ({ page, mock }) => {
  await mainButtonLook(page, mock, "laptop");
});

test("laptop: a passkey dialog that follows a confirm gives the focus back to what opened the confirm", async ({ page, mock }) => {
  await focusBackAfterConfirmAndPasskey(page, mock);
});

test("laptop: with reduced motion a busy button's spinner stands still", async ({ page, mock }) => {
  await spinnerStandsStill(page, mock);
});

test("laptop: with reduced motion a dialog opens at once", async ({ page, mock }) => {
  await dialogsOpenWithoutMotion(page, mock);
});

test.describe("tablet", () => {
  test.use({ viewport: { width: 820, height: 1180 } });

  test.describe("before sign-in", () => {
    test.use({ withCredential: false });

    test("the sign-in screen is a card in the middle", async ({ page }) => {
      await signIn(page, "laptop");
    });
  });

  test("the approve screen is a card and its passkey dialog is in the middle", async ({ page, mock, browserName }) => {
    await approveAndStepUp(page, mock, "laptop", browserName);
  });

  test("a confirm is a dialog in the middle", async ({ page, mock, browserName }) => {
    await confirmIsAnAlertDialog(page, mock, "laptop", browserName);
  });
});

test.describe("pictures of the redone parts", () => {
  test.use({ deviceScaleFactor: 2 });

  // `LF_SHOTS_DIR=<dir> npx playwright test kit.laptop -g pictures` writes them: every part at 390, 820 and 1440 px,
  // dark and light.
  test("sign-in, setup, approve, the passkey sheet, a sheet, a confirm, a choice and toasts", async ({ page, mock }) => {
    test.skip(SHOTS_DIR === "", "LF_SHOTS_DIR=<dir> writes them");
    test.setTimeout(300_000);
    const sizes = [
      { width: 390, height: 844 },
      { width: 820, height: 1180 },
      { width: 1440, height: 900 },
    ];
    for (const size of sizes) {
      for (const scheme of ["dark", "light"] as const) {
        const name = (scene: string) => `${scene}-${size.width}-${scheme}`;
        await mock.reset();
        await page.context().clearCookies();
        await page.setViewportSize(size);
        await page.emulateMedia({ colorScheme: scheme });

        // The first moment of a start: the answer to "who is signed in" is held back for the picture.
        let answer!: () => void;
        const held = new Promise<void>((resolve) => (answer = resolve));
        await page.route("**/v1/auth/me", async (route) => {
          await held;
          await route.continue();
        });
        await page.goto("/");
        await expect(page.getByRole("status", { name: "Loading" })).toBeVisible();
        await shot(page, name("start"));
        answer();
        await expect(page.getByRole("button", { name: "Sign in with passkey" })).toBeVisible();
        await page.unroute("**/v1/auth/me");
        await shot(page, name("sign-in"));

        await page.goto(`/setup#code=${SETUP_CODE}`);
        await expect(page.getByRole("button", { name: "Create passkey" })).toBeVisible();
        await shot(page, name("setup"));

        await mock.signIn(page.context());
        await page.goto(`/approve#${ADMIN_REQUEST_ID}`);
        await expect(page.locator('dl[aria-label="Request details"]')).toContainText("Studio MacBook");
        await page.getByLabel("Code shown in your terminal").fill(ADMIN_USER_CODE);
        await shot(page, name("approve"));
        await page.getByRole("button", { name: "Approve" }).click();
        await expect(page.getByRole("dialog", { name: "Confirm it is you" })).toBeVisible();
        await shot(page, name("step-up"));
        await page.keyboard.press("Escape");

        await openSignedIn(page, mock, `/#/s/${S_MAIN}`);
        await expect(page.getByRole("region", { name: "Permission request" })).toBeVisible();
        await page.getByRole("button", { name: "Session actions" }).click();
        const menu = page.getByRole("dialog", { name: "Session" });
        await expect(menu).toBeVisible();
        await shot(page, name("sheet-menu"));
        await menu.getByRole("button", { name: "Delete forever" }).click();
        await expect(page.getByRole("alertdialog", { name: "Delete this session for good?" })).toBeVisible();
        await shot(page, name("confirm"));
        await page.keyboard.press("Escape");
        await page.keyboard.press("Escape");
        await expect(menu).toHaveCount(0);
        await page.locator('[data-slot="session-banner"]').getByRole("button", { name: "Switch to laptop" }).click();
        await expect(page.getByRole("alertdialog", { name: "Switch to your laptop?" })).toBeVisible();
        await shot(page, name("choose"));
        await page.keyboard.press("Escape");

        await page.goto("/#/sessions");
        // The one New session button: the screen's own on a phone, the sidebar's from 768 px.
        await page.getByRole("button", { name: "New session" }).click();
        const form = page.getByRole("dialog", { name: "New session" });
        await form.getByPlaceholder("Space root").fill("projects/app");
        await form.getByPlaceholder("What should the agent do?").fill("Add rate limiting to the public API.");
        await shot(page, name("sheet-form"));
        await page.keyboard.press("Escape");

        await page.goto(`/#/s/${S_MAIN}`);
        await page.getByRole("button", { name: "Session actions" }).click();
        await menu.getByRole("button", { name: "Archive" }).click();
        await expect(page.getByRole("status").filter({ hasText: "Archived." })).toBeVisible();
        await mock.fail({ method: "PATCH", path: `/v1/sessions/${S_MAIN}`, status: 503, code: "unavailable" });
        await page.getByRole("button", { name: "Session actions" }).click();
        await menu.getByRole("button", { name: "Unarchive" }).click();
        await expect(page.locator('[data-slot="toast"][data-kind="error"]')).toBeVisible();
        await page.keyboard.press("Escape");
        await expect(menu).toHaveCount(0);
        await shot(page, name("toasts"));
      }
    }
  });
});
