import { openTheUnlockSheet } from "./auth-cases.ts";
import { expect, leaveApp, openSignedIn, signInButton, test, unlockOf } from "./fixtures.ts";
import { S_MAIN } from "./mock/ids.ts";
import {
  aBusyButtonKeepsTheFocus,
  confirmIsAnAlertDialog,
  dialogsOpenWithoutMotion,
  focusBackAfterConfirmAndPasskey,
  mainButtonLook,
  settled,
  sheetFollowsTheFinger,
  sheetKeepsTheFocus,
  sheetPlaysItsWayOut,
  sheetWaitsUnderItsQuestion,
  shot,
  SHOTS_DIR,
  spinnerStandsStill,
  tabStaysInDialogs,
  toastsAreAnnounced,
  undoInAToast,
} from "./kit-cases.ts";

// The shared parts (sheets, dialogs, toasts, buttons, fields) at phone size, 390x844, in both phone browsers.
// kit.laptop.spec.ts has the same cases at laptop size; auth.spec.ts has the screens before sign-in.

test.use({ viewport: { width: 390, height: 844 } });

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("phone: a sheet plays its way out and is gone at once with reduced motion", async ({ page, mock }) => {
    await sheetPlaysItsWayOut(page, mock, "phone");
  });

  test("phone: a sheet follows the finger that pulls it down, comes back or goes away", async ({ page, mock }) => {
    await sheetFollowsTheFinger(page, mock);
  });

  test("phone: Undo in a toast does back what was done with one tap", async ({ page, mock }) => {
    await undoInAToast(page, mock);
  });

  test("phone: a sheet keeps the focus inside, closes on Escape and gives the focus back", async ({ page, mock, browserName }) => {
    await sheetKeepsTheFocus(page, mock, "phone", browserName);
  });

  test("phone: a confirm is an alert dialog that starts on Cancel", async ({ page, mock, browserName }) => {
    await confirmIsAnAlertDialog(page, mock, "phone", browserName);
  });
});

test("phone: a busy button keeps the focus, and a passkey sheet in the middle of its action gives it back", async ({ page, mock }) => {
  await aBusyButtonKeepsTheFocus(page, mock);
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("phone: a toast is announced to a screen reader and takes no taps", async ({ page, mock }) => {
    await toastsAreAnnounced(page, mock);
  });
});

test("phone: the main button is the brand's violet with white text, light and dark", async ({ page, mock }) => {
  await mainButtonLook(page, mock, "phone");
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("phone: a passkey sheet that follows a confirm gives the focus back to what opened the confirm", async ({ page, mock }) => {
    await focusBackAfterConfirmAndPasskey(page, mock, "phone");
  });

  test("phone: the keyboard goes round inside a confirm and a sheet, Option+Tab in Safari too", async ({ page, mock, browserName }) => {
    await tabStaysInDialogs(page, mock, browserName);
  });

  test("phone: with reduced motion a busy button's spinner stands still", async ({ page, mock }) => {
    await spinnerStandsStill(page, mock, "phone");
  });

  test("phone: with reduced motion a dialog opens at once", async ({ page, mock }) => {
    await dialogsOpenWithoutMotion(page, mock, "phone");
  });
});

test("phone: a sheet waits under the question it asks, and is as it was after a no", async ({ page, mock }) => {
  await sheetWaitsUnderItsQuestion(page, mock);
});

test("phone: turned on its side, the sheet from the bottom is the same dialog, now in the middle", async ({ page, mock }) => {
  await mock.signIn(page.context());
  const sheet = await openTheUnlockSheet(page);
  await sheet.evaluate((el) => el.setAttribute("data-seen", "before the turn"));
  const box = async () => (await sheet.boundingBox())!;
  expect(Math.round((await box()).y + (await box()).height)).toBe(844);
  // On its side a phone is wider than 768 px. The element is the one from before, so nothing in it was lost.
  await page.setViewportSize({ width: 844, height: 390 });
  await expect(sheet).toHaveAttribute("data-seen", "before the turn");
  await expect.poll(async () => Math.abs((await box()).x + (await box()).width / 2 - 844 / 2)).toBeLessThanOrEqual(1);
  expect((await box()).width).toBeLessThanOrEqual(496);
  // It fits the low window.
  expect((await box()).y).toBeGreaterThanOrEqual(0);
  expect((await box()).y + (await box()).height).toBeLessThanOrEqual(390);
  await expect(sheet.getByRole("button", { name: `Confirm with ${await unlockOf(page)}` })).toBeVisible();
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(sheet).toHaveAttribute("data-seen", "before the turn");
  await expect.poll(async () => Math.round((await box()).y + (await box()).height)).toBe(844);
});

// `LF_SHOTS_DIR=<dir> npx playwright test e2e/kit.spec.ts -g pictures` writes them, next to the ones of kit.laptop.spec.ts.
test("pictures in Safari's engine: sign-in, the passkey sheet, a sheet with fields, a confirm and toasts", async ({ page, mock, browserName }) => {
  test.skip(SHOTS_DIR === "" || browserName !== "webkit", "LF_SHOTS_DIR=<dir> writes them, in the iPhone (WebKit) project");
  test.setTimeout(120_000);
  for (const scheme of ["dark", "light"] as const) {
    const name = (scene: string) => `webkit-${scene}-390-${scheme}`;
    await leaveApp(page);
    await mock.reset();
    await page.context().clearCookies();
    await page.evaluate(() => localStorage.clear());
    await page.emulateMedia({ colorScheme: scheme });
    await page.goto("/");
    await expect(signInButton(page)).toBeVisible();
    await shot(page, name("sign-in"));

    await mock.signIn(page.context());
    await openTheUnlockSheet(page);
    await shot(page, name("step-up"));
    await page.keyboard.press("Escape");

    await page.goto("/#/");
    await page.getByRole("main").getByRole("button", { name: "New session" }).click();
    const form = page.getByRole("dialog", { name: "New session" });
    await form.getByRole("textbox").fill("Add rate limiting to the public API.");
    await settled(form);
    await shot(page, name("sheet-form"));
    await page.keyboard.press("Escape");

    await openSignedIn(page, mock, `/#/s/${S_MAIN}`);
    await page.getByRole("button", { name: "Session actions" }).click();
    const menu = page.getByRole("dialog", { name: "Session" });
    await menu.getByRole("button", { name: "Delete forever" }).click();
    await settled(page.getByRole("alertdialog", { name: "Delete this session for good?" }));
    await shot(page, name("confirm"));
    await page.keyboard.press("Escape");
    await menu.getByRole("button", { name: "Archive" }).click();
    await expect(page.getByRole("status").filter({ hasText: "Archived." })).toBeVisible();
    await shot(page, name("toasts"));
  }
});
