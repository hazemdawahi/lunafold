import { setupButton } from "./auth-cases.ts";
import { expect, leaveApp, openSignedIn, signInButton, test } from "./fixtures.ts";
import { ADMIN_REQUEST_ID, ADMIN_USER_CODE, S_MAIN, SETUP_CODE } from "./mock/ids.ts";
import { aBusyButtonKeepsTheFocus, confirmIsAnAlertDialog, dialogsOpenWithoutMotion, focusBackAfterConfirmAndPasskey, longAnswersStandUnderEachOther, mainButtonLook, spinnerStandsStill, sheetKeepsTheFocus, sheetPlaysItsWayOut, sheetWaitsUnderItsQuestion, shot, SHOTS_DIR, toastsAreAnnounced, undoInAToast } from "./kit-cases.ts";

// The shared parts (sheets, dialogs, toasts, buttons, fields) at laptop size, 1440x900, and on a tablet, 820x1180. The
// Playwright project "chromium-laptop" runs this file; kit.spec.ts has the phone, auth.laptop.spec.ts the screens
// before sign-in.

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("laptop: a dialog plays its way out and is gone at once with reduced motion", async ({ page, mock }) => {
    await sheetPlaysItsWayOut(page, mock, "laptop");
  });

  test("laptop: Undo in a toast does back what was done with one click", async ({ page, mock }) => {
    await undoInAToast(page, mock);
  });

  test("laptop: a sheet is a dialog in the middle without the phone's handle; it keeps the focus, closes on Escape and gives the focus back", async ({ page, mock, browserName }) => {
    await sheetKeepsTheFocus(page, mock, "laptop", browserName);
  });

  test("laptop: a confirm is an alert dialog that starts on Cancel", async ({ page, mock, browserName }) => {
    await confirmIsAnAlertDialog(page, mock, "laptop", browserName);
  });
});

test("laptop: answers that do not fit in one row of a question stand under each other", async ({ page, mock }) => {
  await longAnswersStandUnderEachOther(page, mock);
});

test("laptop: a busy button keeps the focus, and a passkey dialog in the middle of its action gives it back", async ({ page, mock }) => {
  await aBusyButtonKeepsTheFocus(page, mock);
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("laptop: a toast is announced to a screen reader and takes no taps", async ({ page, mock }) => {
    await toastsAreAnnounced(page, mock);
  });
});

test("laptop: the main button is the brand's violet with white text, light and dark", async ({ page, mock }) => {
  await mainButtonLook(page, mock, "laptop");
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("laptop: a passkey dialog that follows a confirm gives the focus back to what opened the confirm", async ({ page, mock }) => {
    await focusBackAfterConfirmAndPasskey(page, mock, "laptop");
  });

  test("laptop: with reduced motion a busy button's spinner stands still", async ({ page, mock }) => {
    await spinnerStandsStill(page, mock, "laptop");
  });

  test("laptop: with reduced motion a dialog opens at once", async ({ page, mock }) => {
    await dialogsOpenWithoutMotion(page, mock, "laptop");
  });
});

test("laptop: a sheet waits under the question it asks, and is as it was after a no", async ({ page, mock }) => {
  await sheetWaitsUnderItsQuestion(page, mock);
});

test.describe("tablet", () => {
  test.use({ viewport: { width: 820, height: 1180 } });

  test.describe("with sessions of our own", () => {
    test.use({ ourSessions: true });

    test("a confirm is a dialog in the middle", async ({ page, mock, browserName }) => {
      await confirmIsAnAlertDialog(page, mock, "laptop", browserName);
    });
  });

  test("answers that do not fit in one row of a question stand under each other", async ({ page, mock }) => {
    await longAnswersStandUnderEachOther(page, mock);
  });
});

test.describe("pictures of the redone parts", () => {
  test.use({ deviceScaleFactor: 2 });

  // `LF_SHOTS_DIR=<dir> npx playwright test kit.laptop -g pictures` writes them: every part at 390, 820 and 1440 px,
  // dark and light.
  test("sign-in, setup, approve, the passkey sheet, a sheet, a confirm and toasts", async ({ page, mock }) => {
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
        // Each round is a first start: nothing is kept from the one before it.
        await leaveApp(page);
        await mock.reset();
        await page.context().clearCookies();
        await page.evaluate(() => localStorage.clear());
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
        await expect(page.locator('[data-slot="opening"]').getByText("Reaching your hub…")).toBeVisible();
        await shot(page, name("start"));
        answer();
        await expect(signInButton(page)).toBeVisible();
        await page.unroute("**/v1/auth/me");
        await shot(page, name("sign-in"));

        await page.goto(`/setup#code=${SETUP_CODE}`);
        await expect(setupButton(page)).toBeVisible();
        await shot(page, name("setup"));
        await page.goto(`/setup#code=${SETUP_CODE}&has=passkey`);
        await expect(signInButton(page)).toBeVisible();
        await shot(page, name("setup-known"));
        await page.goto("/setup#code=short");
        await expect(page.getByRole("alert")).toBeVisible();
        await shot(page, name("setup-damaged"));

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

        await page.goto("/#/");
        // The one New session button: the screen's own on a phone, the sidebar's from 768 px.
        await page.getByRole("button", { name: "New session" }).click();
        const form = page.getByRole("dialog", { name: "New session" });
        await form.getByRole("textbox").fill("Add rate limiting to the public API.");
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
