import { expect, openSignedIn, test } from "./fixtures.ts";
import { ADMIN_REQUEST_ID, ADMIN_USER_CODE, S_MAIN } from "./mock/ids.ts";
import { aBusyButtonKeepsTheFocus, approveAndStepUp, confirmIsAnAlertDialog, dialogsOpenWithoutMotion, focusBackAfterConfirmAndPasskey, mainButtonLook, settled, setup, sheetKeepsTheFocus, shot, SHOTS_DIR, signIn, spinnerStandsStill, tabStaysInDialogs, toastsAreAnnounced } from "./kit-cases.ts";

// The shared parts (sheets, dialogs, toasts, buttons, fields) and the screens before sign-in at phone size, 390x844,
// in both phone browsers. kit.laptop.spec.ts has the same cases at laptop size.

test.use({ viewport: { width: 390, height: 844 } });

test.describe("before sign-in", () => {
  test.use({ withCredential: false });

  test("phone: the sign-in screen is one column in the new look, in both themes", async ({ page }) => {
    await signIn(page, "phone");
  });

  test("phone: the setup screen has a labelled field and the main button", async ({ page }) => {
    await setup(page, "phone");
  });
});

test("phone: the approve screen; its passkey sheet comes from the bottom, keeps the focus and gives it back", async ({ page, mock, browserName }) => {
  await approveAndStepUp(page, mock, "phone", browserName);
});

test("phone: a sheet keeps the focus inside, closes on Escape and gives the focus back", async ({ page, mock, browserName }) => {
  await sheetKeepsTheFocus(page, mock, "phone", browserName);
});

test("phone: a confirm is an alert dialog that starts on Cancel", async ({ page, mock, browserName }) => {
  await confirmIsAnAlertDialog(page, mock, "phone", browserName);
});

test("phone: a busy button keeps the focus, and a passkey sheet in the middle of its action gives it back", async ({ page, mock }) => {
  await aBusyButtonKeepsTheFocus(page, mock);
});

test("phone: a toast is announced to a screen reader and takes no taps", async ({ page, mock }) => {
  await toastsAreAnnounced(page, mock);
});

test("phone: the main button is the brand's violet with white text, light and dark", async ({ page, mock }) => {
  await mainButtonLook(page, mock, "phone");
});

test("phone: a passkey sheet that follows a confirm gives the focus back to what opened the confirm", async ({ page, mock }) => {
  await focusBackAfterConfirmAndPasskey(page, mock);
});

test("phone: the keyboard goes round inside a confirm and a sheet, Option+Tab in Safari too", async ({ page, mock, browserName }) => {
  await tabStaysInDialogs(page, mock, browserName);
});

test("phone: with reduced motion a busy button's spinner stands still", async ({ page, mock }) => {
  await spinnerStandsStill(page, mock);
});

test("phone: with reduced motion a dialog opens at once", async ({ page, mock }) => {
  await dialogsOpenWithoutMotion(page, mock);
});

test("phone: turned on its side, the sheet from the bottom is the same dialog, now in the middle", async ({ page, mock }) => {
  await mock.signIn(page.context());
  await page.goto(`/approve#${ADMIN_REQUEST_ID}`);
  await page.getByLabel("Code shown in your terminal").fill(ADMIN_USER_CODE);
  await page.getByRole("button", { name: "Approve" }).click();
  const sheet = page.getByRole("dialog", { name: "Confirm it is you" });
  await settled(sheet);
  await sheet.evaluate((el) => el.setAttribute("data-seen", "before the turn"));
  const box = async () => (await sheet.boundingBox())!;
  expect(Math.round((await box()).y + (await box()).height)).toBe(844);
  // On its side a phone is wider than 768 px. The element is the one from before, so nothing in it was lost.
  await page.setViewportSize({ width: 844, height: 390 });
  await expect(sheet).toHaveAttribute("data-seen", "before the turn");
  await expect.poll(async () => Math.abs((await box()).x + (await box()).width / 2 - 844 / 2)).toBeLessThanOrEqual(1);
  expect((await box()).width).toBeLessThanOrEqual(448);
  // It fits the low window.
  expect((await box()).y).toBeGreaterThanOrEqual(0);
  expect((await box()).y + (await box()).height).toBeLessThanOrEqual(390);
  await expect(sheet.getByRole("button", { name: "Confirm with passkey" })).toBeVisible();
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
    await mock.reset();
    await page.context().clearCookies();
    await page.emulateMedia({ colorScheme: scheme });
    await page.goto("/");
    await expect(page.getByRole("button", { name: "Sign in with passkey" })).toBeVisible();
    await shot(page, name("sign-in"));

    await mock.signIn(page.context());
    await page.goto(`/approve#${ADMIN_REQUEST_ID}`);
    await page.getByLabel("Code shown in your terminal").fill(ADMIN_USER_CODE);
    await page.getByRole("button", { name: "Approve" }).click();
    await settled(page.getByRole("dialog", { name: "Confirm it is you" }));
    await shot(page, name("step-up"));
    await page.keyboard.press("Escape");

    await page.goto("/#/sessions");
    await page.getByRole("main").getByRole("button", { name: "New session" }).click();
    const form = page.getByRole("dialog", { name: "New session" });
    await form.getByPlaceholder("Space root").fill("projects/app");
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
