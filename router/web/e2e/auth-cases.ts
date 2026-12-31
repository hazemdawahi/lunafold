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

/** How a browser without a passkey gets in, wherever the page says it. */
export const HOW_IN = "Type lunafold open --new on a computer with Lunafold.";

const KNOWN = `/setup#code=${SETUP_CODE}&has=passkey`;
const newPasskey = (page: Page): Locator => page.getByRole("button", { name: "Make a passkey for this browser", exact: true });

/** The link for a hub that has a passkey already: the sign-in is the main button, a new passkey the second one. */
export async function knownHub(page: Page, mock: MockClient, size: Size): Promise<void> {
  await page.goto(KNOWN);
  expect(new URL(page.url()).hash).toBe("");
  const screen = page.locator('[data-slot="auth-screen"]');
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Lunafold");
  await expect(screen.locator("button")).toHaveText([`Sign in with ${await unlockOf(page)}`, "Make a passkey for this browser"]);
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await authLayout(page, size);
    await expect.poll(() => css(signInButton(page), "background-color"), { message: scheme }).toBe(VIOLET);
    await readable(screen.locator("button"), `${scheme} buttons`);
  }
  await readsOnTheGround(page, screen, "text of a link for a hub with a passkey");
  expect((await mock.state()).setupCode).toBe(SETUP_CODE);
}

/** No passkey of the hub is in this browser: it makes one with the code. Then it is signed in. */
export async function madeForThisBrowser(page: Page, mock: MockClient): Promise<void> {
  await page.goto(KNOWN);
  const before = (await mock.state()).passkeys;
  await newPasskey(page).click();
  await expect(page).toHaveURL(/\/#\/$/);
  await expect(page.locator('[data-slot="workspace-screen"]')).toBeVisible();
  const state = await mock.state();
  expect([state.passkeys, state.setupCode.startsWith("used-")]).toEqual([before + 1, true]);
}

/** The person's passkey ended, as with the computer that made it: the page says so, and not that he is signed out. */
export async function passkeyIsGone(page: Page, mock: MockClient): Promise<void> {
  for (const address of ["/", KNOWN]) {
    await mock.fail({ method: "POST", path: "/v1/auth/login/verify", status: 401, code: "unauthorized" });
    await page.goto(address);
    await signInButton(page).click();
    await expect(page.getByText("This passkey does not work here any more. Make a new one.", { exact: true })).toBeVisible();
    await expect(page.getByText("You are signed out.")).toHaveCount(0);
    await expect(signInButton(page)).toBeVisible();
  }
}

/** Signed in already: no screen of the setup, no request about a passkey, and the address is that of the page. */
export async function noFlash(page: Page, mock: MockClient): Promise<void> {
  await mock.signIn(page.context());
  let answer!: () => void;
  const held = new Promise<void>((resolve) => (answer = resolve));
  await page.route("**/v1/auth/me", async (route) => {
    await held;
    await route.continue();
  });
  await page.goto(KNOWN);
  await expect(page.locator('[data-slot="opening"]').getByText("Reaching your hub…")).toBeVisible();
  await expect(page.locator('[data-slot="auth-screen"]')).toHaveCount(0);
  answer();
  await expect(page.locator('[data-slot="workspace-screen"]')).toBeVisible();
  await expect(page).toHaveURL((url) => url.pathname === "/");
  await page.unroute("**/v1/auth/me");
  expect((await mock.log()).filter((r) => /auth\/(register|login)/.test(r.path))).toEqual([]);
  expect((await mock.state()).setupCode).toBe(SETUP_CODE);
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
  await isIn(page, mock);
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

/** The hub gets the next request of this path, and its answer never comes to the page. */
async function losesNext(page: Page, path: string): Promise<void> {
  await page.route(`**${path}`, async (route) => {
    await route.fetch();
    await page.context().clearCookies();
    await route.abort("connectionreset");
  }, { times: 1 });
}

/** One tap with a code that nobody has used: the passkey reaches the hub, and the page hears nothing of it. */
async function tapUnheard(page: Page, mock: MockClient, says: string | RegExp = "did not answer"): Promise<void> {
  await setupButton(page).click();
  await expect(page.getByRole("status")).toContainText(says);
  expect((await mock.state()).passkeys).toBe(1);
}

/** The next tap finds the code used: the page says where the passkey may be, and what to do when it was somebody else. */
async function mayBeThere(page: Page, mock: MockClient, passkeys = 1): Promise<void> {
  await setupButton(page).click();
  const said = page.getByRole("alert");
  await expect(said).toContainText("Your passkey may be there already. Sign in with it.");
  await expect(said).toContainText("Does that not work? Somebody else may have used the code.");
  await expect(said).toContainText(HOW_IN);
  await expect(setupButton(page)).toHaveCount(0);
  expect((await mock.state()).passkeys).toBe(passkeys);
}

/** How often the hub was asked for the options of a new passkey. Each time with a used code counts there as a failed try. */
const optionsAsked = async (mock: MockClient): Promise<number> => (await mock.log()).filter((r) => r.path === "/v1/auth/register/options").length;

/** The first screen of a hub that has nothing yet, on either side. */
const isIn = (page: Page, mock: MockClient): Promise<void> => expect(page.getByRole("heading", { level: 1 })).toHaveText(mock.ourSessions ? "No sessions yet." : "My workspace");

async function signsInHere(page: Page, mock: MockClient): Promise<void> {
  await page.getByRole("button", { name: "Sign in on this device", exact: true }).click();
  await signInButton(page).click();
  await isIn(page, mock);
}

/** The answer to the new passkey gets lost once. After a reload, when the code is gone from the address, the same way in is there. */
export async function lostAnswer(page: Page, mock: MockClient): Promise<void> {
  await mock.reset({ fresh: true });
  await losesNext(page, "/v1/auth/register/verify");
  await page.goto(`/setup#code=${SETUP_CODE}`);
  await tapUnheard(page, mock);
  await mayBeThere(page, mock);
  // Once ahead of the first tap and once for the second one.
  expect(await optionsAsked(mock)).toBe(2);
  await readsOnTheGround(page, page.locator('[data-slot="auth-screen"]'), "a passkey that may be there");
  await page.reload();
  await expect(page.getByRole("alert")).toContainText("This setup link has no code.");
  await signsInHere(page, mock);
}

/** Lost twice: the answer to the passkey, then the one to the next question. */
export async function lostTwice(page: Page, mock: MockClient): Promise<void> {
  await mock.reset({ fresh: true });
  await losesNext(page, "/v1/auth/register/verify");
  await page.goto(`/setup#code=${SETUP_CODE}`);
  await tapUnheard(page, mock);
  await losesNext(page, "/v1/auth/register/options");
  await setupButton(page).click();
  await expect.poll(() => optionsAsked(mock)).toBe(2);
  await expect(page.getByRole("status")).toContainText("did not answer");
  await mayBeThere(page, mock);
  expect(await optionsAsked(mock)).toBe(3);
  await signsInHere(page, mock);
}

/** The connection breaks under the answer. A browser may send the passkey a second time by itself, which the hub refuses. */
export async function connectionBreaks(page: Page, mock: MockClient): Promise<void> {
  await mock.reset({ fresh: true });
  await page.goto(`/setup#code=${SETUP_CODE}`);
  await mock.lose({ method: "POST", path: "/v1/auth/register/verify" });
  await tapUnheard(page, mock, /did not answer|the connection broke/);
  await mayBeThere(page, mock);
  await signsInHere(page, mock);
}

/** The hub has the passkey, and what comes back is no word of it: it was busy, or something on the way answers in its place. */
export async function unsureAnswer(page: Page, mock: MockClient, status: 502 | 503): Promise<void> {
  await mock.reset({ fresh: true });
  await page.route("**/v1/auth/register/verify", async (route) => {
    await route.fetch();
    await page.context().clearCookies();
    if (status === 503) await route.fulfill({ status, json: { error: { code: "unavailable", message: "busy", retryable: true } } });
    else await route.fulfill({ status, contentType: "text/html", body: "<h1>Bad gateway</h1>" });
  }, { times: 1 });
  await page.goto(`/setup#code=${SETUP_CODE}`);
  await tapUnheard(page, mock, "Try again in a moment.");
  await mayBeThere(page, mock);
  await signsInHere(page, mock);
}

/** The passkey never left the phone, or came too late, and somebody else was faster: the page says that this can be, too. */
export async function neverArrived(page: Page, mock: MockClient, why: "no network" | "too late"): Promise<void> {
  await mock.reset({ fresh: true });
  const verify = "/v1/auth/register/verify";
  if (why === "no network") await page.route(`**${verify}`, (route) => route.abort("internetdisconnected"), { times: 1 });
  else await mock.fail({ method: "POST", path: verify, status: 400, code: "invalid_request", details: { field: "ceremonyId" } });
  await page.goto(`/setup#code=${SETUP_CODE}`);
  await setupButton(page).click();
  await expect(page.getByRole("status")).toContainText(why === "no network" ? "did not answer" : "That took too long, or the connection broke.");
  await mock.useCode();
  await mayBeThere(page, mock, 0);
}
