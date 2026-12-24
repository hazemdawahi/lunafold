import type { Locator, Page } from "@playwright/test";
import { expect, signInButton, unlockOf, type Authenticator, type MockClient } from "./fixtures.ts";
import { readsOnTheGround } from "./home-cases.ts";
import { contrast, frame, settled, tabsStayInside, VIOLET, WHITE } from "./kit-cases.ts";
import { css, noSidewaysScroll } from "./look.ts";
import { ADMIN_REQUEST_ID, ADMIN_USER_CODE, SETUP_CODE } from "./mock/ids.ts";

// The screens before the app (src/ui/auth) and the sheet that asks for the device's unlock, in cases that hold at phone
// size and at laptop size: auth.spec.ts runs them at 390x844 in both phone browsers, auth.laptop.spec.ts at 1440x900
// and 820x1180.

export type Size = "phone" | "laptop";

/** Every text is readable: 4.5 to 1 at least. Asked again while a theme change still fades the colors over. */
async function readable(texts: Locator, what: string): Promise<void> {
  expect(await texts.count(), what).toBeGreaterThan(0);
  await expect.poll(async () => Math.min(...(await contrast(texts))), { message: what }).toBeGreaterThanOrEqual(4.5);
}

/** A screen before the app: the moon, the title and what follows, one column in the middle of the app's own ground. */
async function authLayout(page: Page, size: Size): Promise<void> {
  const view = page.viewportSize()!;
  const screen = page.locator('[data-slot="auth-screen"]');
  const card = page.locator('[data-slot="auth-card"]');
  await expect(card).toBeVisible();
  await expect(screen.locator('[data-slot="light"]')).toBeVisible();
  // Not inside the old screens' wrapper, where Tailwind's reset is undone.
  expect(await screen.evaluate((el) => el.closest(".lf-legacy") === null)).toBe(true);
  expect(await css(page.getByRole("heading", { level: 1 }), "margin-top")).toBe("0px");
  // Nothing is wider than the window.
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(view.width);
  await noSidewaysScroll(page);
  const parts = await card.locator("> *").evaluateAll((els) => els.map((el) => el.getBoundingClientRect().toJSON() as DOMRect));
  const [left, right, bottom] = [Math.min(...parts.map((r) => r.left)), Math.max(...parts.map((r) => r.right)), Math.max(...parts.map((r) => r.bottom))];
  const moon = (await card.locator('[data-slot="moon"]').boundingBox())!;
  for (const middle of [(left + right) / 2, moon.x + moon.width / 2]) expect(Math.abs(middle - view.width / 2)).toBeLessThanOrEqual(1);
  // Everything is in view, with a margin at both sides.
  expect(moon.y).toBeGreaterThan(48);
  expect(left).toBeGreaterThanOrEqual(16);
  expect(right).toBeLessThanOrEqual(view.width - 16);
  expect(bottom).toBeLessThanOrEqual(view.height);
  if (size === "laptop") {
    // In the middle of the window, not a phone's column at the top of an empty page.
    expect(right - left).toBeLessThanOrEqual(417);
    expect(Math.abs((moon.y + bottom) / 2 - view.height / 2)).toBeLessThanOrEqual(view.height / 10);
  }
}

/** The sign-in screen, and the moment before it while the page asks the router who is signed in. */
export async function signIn(page: Page, size: Size): Promise<void> {
  // The first moment of a start: the moon in the middle and no button yet. A wait of more than 2 seconds says what for.
  let answer!: () => void;
  const held = new Promise<void>((resolve) => (answer = resolve));
  await page.route("**/v1/auth/me", async (route) => {
    await held;
    await route.continue();
  });
  await page.goto("/");
  const opening = page.locator('[data-slot="opening"]');
  const moon = opening.locator(".lf-moon");
  await expect(moon).toBeVisible();
  await expect(page.locator('[data-slot="splash"]')).toHaveCount(1);
  await expect(signInButton(page)).toHaveCount(0);
  const at = (await moon.boundingBox())!;
  const view = page.viewportSize()!;
  expect(Math.abs(at.x + at.width / 2 - view.width / 2)).toBeLessThanOrEqual(1);
  expect(Math.abs(at.y + at.height / 2 - view.height * 0.41)).toBeLessThanOrEqual(1);
  await expect(opening.getByText("Reaching your hub…")).toBeVisible();
  answer();
  const button = signInButton(page);
  await expect(button).toBeVisible();
  await expect(opening).toHaveCount(0);
  await expect(page.locator('[data-slot="splash"]')).toHaveCount(0);
  await page.unroute("**/v1/auth/me");
  const screen = page.locator('[data-slot="auth-screen"]');
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("Lunafold");
    await authLayout(page, size);
    // The main button is the brand's violet with white text in both themes.
    await expect.poll(() => css(button, "background-color"), { message: scheme }).toBe(VIOLET);
    expect(await css(button, "color"), scheme).toBe(WHITE);
    await readable(button, `${scheme} sign-in button`);
  }
  await readsOnTheGround(page, screen, "sign-in text");
}

/** The one button of the setup page, which names the unlock of the device: "Use Face ID". */
export const setupButton = (page: Page): Locator => page.getByRole("button", { name: /^Use ./ });

/** The setup screen: one button and nothing to fill in, in the same frame. */
export async function setup(page: Page, size: Size): Promise<void> {
  await page.goto(`/setup#code=${SETUP_CODE}`);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Set up Lunafold");
  const screen = page.locator('[data-slot="auth-screen"]');
  const use = setupButton(page);
  await expect(use).toHaveText(`Use ${await unlockOf(page)}`);
  await expect(screen.locator("button, a, input")).toHaveCount(1);
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await authLayout(page, size);
    await expect.poll(() => css(use, "background-color"), { message: scheme }).toBe(VIOLET);
    expect(await css(use, "color"), scheme).toBe(WHITE);
    await readable(use, `${scheme} setup button`);
  }
  await readsOnTheGround(page, screen, "setup text");
  expect(Math.round((await use.boundingBox())!.height)).toBe(size === "phone" ? 48 : 44);
}

/** One tap on the setup page: the passkey, by the name of the device, and Home. */
export async function setsUp(page: Page, mock: MockClient, authenticator: Authenticator, unlock: string, name: string): Promise<void> {
  await mock.home("setup");
  await page.goto(`/setup#code=${SETUP_CODE}`);
  expect(new URL(page.url()).hash).toBe("");
  await expect(setupButton(page)).toHaveText(`Use ${unlock}`);
  await setupButton(page).click();
  // The page leaves /setup with location.replace("/#/") once signed in.
  await expect(page).toHaveURL(/\/#\/$/);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("No sessions yet.");
  expect((await authenticator.calls()).create).toBe(1);
  const state = await mock.state();
  expect([state.passkeys, state.setupCode.startsWith("used-")]).toEqual([1, true]);
  const log = await mock.log();
  expect(log.find((r) => r.path === "/v1/auth/register/options")?.body).toEqual({ setupCode: SETUP_CODE });
  expect((log.find((r) => r.path === "/v1/auth/register/verify")?.body as { name?: string }).name).toBe(name);
  // What setup reads next, on the computer.
  const status = (await (await page.request.get("/v1/status")).json()) as { passkeys: unknown };
  expect(status.passkeys).toEqual({ newest: { name, createdAt: expect.any(Number) } });
}

/**
 * The approve screen and the sheet over it that asks for the device's unlock, by its own name: the sheet keeps the
 * focus inside, closes on Escape and gives the focus back to the button that asked.
 */
export async function approveAndStepUp(page: Page, mock: MockClient, size: Size, browserName: string): Promise<void> {
  await mock.signIn(page.context());
  await page.goto(`/approve#${ADMIN_REQUEST_ID}`);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Approve this command");
  await expect(page.locator('dl[aria-label="Request details"]')).toContainText("Studio MacBook");
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await authLayout(page, size);
  }
  const code = page.getByLabel("Code shown in your terminal");
  await expect(code).toHaveAccessibleDescription(`8 letters and digits. Approving asks for ${await unlockOf(page)}.`);
  await code.fill(ADMIN_USER_CODE);
  await readsOnTheGround(page, page.locator('[data-slot="auth-screen"]'), "approve text");
  const approve = page.getByRole("button", { name: "Approve" });
  await approve.focus();
  await page.keyboard.press("Enter");
  const unlock = await unlockOf(page);
  const sheet = page.getByRole("dialog", { name: "Confirm it is you" });
  await frame(page, sheet, size, 496);
  await expect(sheet).toHaveAccessibleDescription(`Approve the command-line request. This asks for ${unlock}.`);
  // The dialog has the focus, and Tab goes round its three controls without leaving it.
  await expect(sheet).toBeFocused();
  const seen = await tabsStayInside(page, sheet, browserName, 7);
  expect([...seen].sort()).toEqual(expect.arrayContaining(["Cancel", "Close", `Confirm with ${unlock}`]));
  // The page behind is out of reach for a screen reader too.
  await expect(page.getByRole("button", { name: "Deny" })).toHaveCount(0);
  const confirm = sheet.getByRole("button", { name: `Confirm with ${unlock}` });
  await expect.poll(() => css(confirm, "background-color")).toBe(VIOLET);
  expect(await css(confirm, "color")).toBe(WHITE);
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(sheet.locator("h2, p, button:not([aria-label])"), `${scheme} unlock sheet text`);
  }
  // Escape closes it; the request is cancelled and the focus is back on the button that opened it.
  await page.keyboard.press("Escape");
  await expect(sheet).toHaveCount(0);
  await expect(page.getByRole("alert")).toHaveText("Not approved: the unlock was cancelled.");
  await expect(approve).toBeFocused();
  expect((await mock.log()).some((r) => r.path.endsWith("/approve"))).toBe(false);
}

/** Opens the approve screen and asks for the unlock: the sheet, standing still. */
export async function openTheUnlockSheet(page: Page): Promise<Locator> {
  await page.goto(`/approve#${ADMIN_REQUEST_ID}`);
  await page.getByLabel("Code shown in your terminal").fill(ADMIN_USER_CODE);
  await page.getByRole("button", { name: "Approve" }).click();
  const sheet = page.getByRole("dialog", { name: "Confirm it is you" });
  await settled(sheet);
  return sheet;
}
