import { join } from "node:path";
import type { Locator, Page } from "@playwright/test";
import { CONFIRM, expect, leaveApp, openSignedIn, UNLOCK, type MockClient } from "./fixtures.ts";
import { ADMIN_REQUEST_ID, ADMIN_USER_CODE, S_MAIN, SETUP_CODE } from "./mock/ids.ts";

// The shared parts (src/ui/kit.tsx) and the screens before sign-in (src/ui/auth), in cases that hold at phone size and
// at laptop size: kit.spec.ts runs them at 390x844 in both phone browsers, kit.laptop.spec.ts at 1440x900.

export type Size = "phone" | "laptop";

export const VIOLET = "rgb(107, 75, 216)";
export const WHITE = "rgb(255, 255, 255)";

const chat = (id: string) => `/#/s/${id}`;
const css = (target: Locator, property: string) => target.evaluate((el, p) => getComputedStyle(el).getPropertyValue(p), property);
const pageWidth = (page: Page) => page.evaluate(() => document.documentElement.scrollWidth);

/** Safari moves the focus to buttons with Option+Tab; Tab alone stops at fields only. */
export const tabKey = (browserName: string) => (browserName === "webkit" ? "Alt+Tab" : "Tab");

/** Where the pictures of the redone parts go; unset, their test is skipped (as in shell-cases.ts). */
export const SHOTS_DIR = process.env.LF_SHOTS_DIR ?? "";

export async function shot(page: Page, name: string): Promise<void> {
  // No button is drawn as hovered; then let transitions and fonts settle.
  await page.mouse.move(1, 1);
  await page.waitForTimeout(350);
  await page.screenshot({ path: join(SHOTS_DIR, `${name}.png`), animations: "disabled" });
}

/**
 * The contrast of each element's text with what is painted behind it. The colors are laid over each other on a
 * canvas, as the page paints them: every background from the root down, then the text color with its transparency.
 */
export function contrast(texts: Locator): Promise<number[]> {
  return texts.evaluateAll((els) =>
    els.map((el) => {
      const ctx = Object.assign(document.createElement("canvas"), { width: 1, height: 1 }).getContext("2d", { willReadFrequently: true })!;
      const paint = (color: string): number[] => {
        ctx.fillStyle = "#010203";
        ctx.fillStyle = color;
        if (ctx.fillStyle === "#010203") throw new Error(`the canvas cannot read ${color}`);
        ctx.fillRect(0, 0, 1, 1);
        return [...ctx.getImageData(0, 0, 1, 1).data].slice(0, 3);
      };
      const layers: string[] = [];
      for (let n: Element | null = el; n; n = n.parentElement) layers.unshift(getComputedStyle(n).backgroundColor);
      let behind = paint("#ffffff");
      for (const color of layers) behind = paint(color);
      const text = paint(getComputedStyle(el).color);
      const luminance = (rgb: number[]) => {
        const [r, g, b] = rgb.map((v) => (v / 255 <= 0.03928 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4)) as [number, number, number];
        return 0.2126 * r + 0.7152 * g + 0.0722 * b;
      };
      const [hi, lo] = [luminance(text), luminance(behind)].sort((a, b) => b - a) as [number, number];
      return (hi + 0.05) / (lo + 0.05);
    }),
  );
}

/**
 * How far each element's edge (its top border) stands out from what is painted behind it, as `contrast` measures a
 * text: 1 to 1 is an edge no one sees.
 */
export function edgeContrast(targets: Locator): Promise<number[]> {
  return targets.evaluateAll((els) =>
    els.map((el) => {
      const ctx = Object.assign(document.createElement("canvas"), { width: 1, height: 1 }).getContext("2d", { willReadFrequently: true })!;
      const paint = (color: string): number[] => {
        ctx.fillStyle = "#010203";
        ctx.fillStyle = color;
        if (ctx.fillStyle === "#010203") throw new Error(`the canvas cannot read ${color}`);
        ctx.fillRect(0, 0, 1, 1);
        return [...ctx.getImageData(0, 0, 1, 1).data].slice(0, 3);
      };
      const layers: string[] = [];
      for (let n: Element | null = el; n; n = n.parentElement) layers.unshift(getComputedStyle(n).backgroundColor);
      let behind = paint("#ffffff");
      for (const color of layers) behind = paint(color);
      const edge = paint(getComputedStyle(el).borderTopColor);
      const luminance = (rgb: number[]) => {
        const [r, g, b] = rgb.map((v) => (v / 255 <= 0.03928 ? v / 255 / 12.92 : ((v / 255 + 0.055) / 1.055) ** 2.4)) as [number, number, number];
        return 0.2126 * r + 0.7152 * g + 0.0722 * b;
      };
      const [hi, lo] = [luminance(edge), luminance(behind)].sort((a, b) => b - a) as [number, number];
      return (hi + 0.05) / (lo + 0.05);
    }),
  );
}

/**
 * For each match of `pattern` in a text of `scope` (one text node): on how many lines the page shows it. 1 for each
 * is a text that no line breaks.
 */
export function linesOf(scope: Locator, pattern: RegExp): Promise<number[]> {
  return scope.evaluate(
    (root, [source, flags]) => {
      const out: number[] = [];
      const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
      for (let t = walker.nextNode(); t; t = walker.nextNode()) {
        for (const m of t.textContent!.matchAll(new RegExp(source, flags.includes("g") ? flags : `${flags}g`))) {
          const range = document.createRange();
          range.setStart(t, m.index);
          range.setEnd(t, m.index + m[0].length);
          out.push(new Set([...range.getClientRects()].map((r) => Math.round(r.top))).size);
        }
      }
      return out;
    },
    [pattern.source, pattern.flags] as const,
  );
}

/**
 * For each middle dot between the parts of a line in `scope`: whether it stands on the line of the word before it.
 * A dot that starts a line is false.
 */
export function dotsEndTheirLine(scope: Locator): Promise<boolean[]> {
  return scope.evaluate((root) => {
    const chars: Array<[Text, number]> = [];
    const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
    for (let t = walker.nextNode() as Text | null; t; t = walker.nextNode() as Text | null) for (let i = 0; i < t.length; i++) chars.push([t, i]);
    const top = ([t, i]: [Text, number]) => {
      const range = document.createRange();
      range.setStart(t, i);
      range.setEnd(t, i + 1);
      return Math.round(range.getClientRects()[0]?.top ?? Number.NaN);
    };
    const out: boolean[] = [];
    chars.forEach((c, k) => {
      if (c[0].data[c[1]] !== "·") return;
      let j = k - 1;
      while (j >= 0 && /\s/.test(chars[j]![0].data[chars[j]![1]]!)) j--;
      if (j >= 0) out.push(top(chars[j]!) === top(c));
    });
    return out;
  });
}

/** Every text is readable: 4.5 to 1 at least. Asked again while a theme change still fades the colors over. */
async function readable(texts: Locator, what: string): Promise<void> {
  expect(await texts.count(), what).toBeGreaterThan(0);
  await expect.poll(async () => Math.min(...(await contrast(texts))), { message: what }).toBeGreaterThanOrEqual(4.5);
}

/** The opening animation of a dialog is over: it stands where it belongs and hears a click beside it. */
export async function settled(target: Locator): Promise<void> {
  await expect(target).toBeVisible();
  await expect.poll(() => target.evaluate((el) => el.getAnimations().filter((a) => a.playState === "running").length)).toBe(0);
}

/** A screen before the app: new look, one column on a phone, a card in the middle of a wider window. */
async function authLayout(page: Page, size: Size): Promise<void> {
  const view = page.viewportSize()!;
  const screen = page.locator('[data-slot="auth-screen"]');
  const card = page.locator('[data-slot="auth-card"]');
  await expect(card).toBeVisible();
  // Not inside the old screens' wrapper, where Tailwind's reset is undone.
  expect(await screen.evaluate((el) => el.closest(".lf-legacy") === null)).toBe(true);
  expect(await css(page.getByRole("heading", { level: 1 }), "margin-top")).toBe("0px");
  // Nothing is wider than the window.
  expect(await pageWidth(page)).toBe(view.width);
  const box = (await card.boundingBox())!;
  expect(Math.abs(box.x + box.width / 2 - view.width / 2)).toBeLessThanOrEqual(1);
  if (size === "laptop") {
    // A card in the middle of the window, not a phone's column at the top of an empty page.
    expect(await css(card, "border-top-width")).toBe("1px");
    expect(box.width).toBeLessThanOrEqual(417);
    expect(Math.abs(box.y + box.height / 2 - view.height / 2)).toBeLessThanOrEqual(2);
    expect(box.y).toBeGreaterThan(80);
  } else {
    expect(await css(card, "border-top-width")).toBe("0px");
    expect(box.x).toBeGreaterThanOrEqual(16);
    expect(box.x + box.width).toBeLessThanOrEqual(view.width - 16);
    expect(box.y + box.height).toBeLessThanOrEqual(view.height);
  }
}

/** The sign-in screen, and the moment before it while the page asks the router who is signed in. */
export async function signIn(page: Page, size: Size): Promise<void> {
  // The first moment of a start: logo and spinner in the same frame, no button yet.
  let answer!: () => void;
  const held = new Promise<void>((resolve) => (answer = resolve));
  await page.route("**/v1/auth/me", async (route) => {
    await held;
    await route.continue();
  });
  await page.goto("/");
  await expect(page.locator('[data-slot="auth-screen"]').getByRole("status", { name: "Loading" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Sign in with passkey" })).toHaveCount(0);
  expect(await page.locator('[data-slot="auth-screen"]').evaluate((el) => el.closest(".lf-legacy") === null)).toBe(true);
  answer();
  const button = page.getByRole("button", { name: "Sign in with passkey" });
  await expect(button).toBeVisible();
  await page.unroute("**/v1/auth/me");
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("Lunafold");
    await authLayout(page, size);
    // The main button is the brand's violet with white text in both themes.
    expect(await css(button, "background-color"), scheme).toBe(VIOLET);
    expect(await css(button, "color"), scheme).toBe(WHITE);
    await readable(page.locator('[data-slot="auth-screen"]').locator("h1, h1 span, p, code, button"), `${scheme} sign-in text`);
  }
}

/** The setup screen: a labelled field with its hint, in the same frame. */
export async function setup(page: Page, size: Size): Promise<void> {
  await page.goto(`/setup#code=${SETUP_CODE}`);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Set up Lunafold");
  const name = page.getByLabel("Passkey name");
  await expect(name).toHaveAccessibleName("Passkey name");
  await expect(name).toHaveAccessibleDescription("Shown in your passkey list, for example “iPhone”.");
  const create = page.getByRole("button", { name: "Create passkey" });
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await authLayout(page, size);
    expect(await css(create, "background-color"), scheme).toBe(VIOLET);
    expect(await css(create, "color"), scheme).toBe(WHITE);
    await readable(page.locator('[data-slot="auth-screen"]').locator("h1, h1 span, p, label, input, button"), `${scheme} setup text`);
  }
  // The field and the button are one size, and the field shows the ring when it has the focus.
  const field = (await name.boundingBox())!;
  expect(Math.round(field.height)).toBe(size === "phone" ? 44 : 40);
  await create.focus();
  const atRest = await css(name, "box-shadow");
  await name.focus();
  expect(await css(name, "box-shadow")).not.toBe(atRest);
  // Without a name there is nothing to create.
  await name.fill("  ");
  await expect(create).toBeDisabled();
}

async function tabsStayInside(page: Page, dialog: Locator, browserName: string, presses: number): Promise<Set<string>> {
  const seen = new Set<string>();
  for (let i = 0; i < presses; i++) {
    await page.keyboard.press(tabKey(browserName));
    const where = await dialog.evaluate((el) => {
      const a = document.activeElement;
      if (!a || !el.contains(a)) return null;
      return a === el ? "(the dialog)" : (a.getAttribute("aria-label") ?? a.textContent ?? a.tagName).trim();
    });
    expect(where, `where the focus is after ${i + 1} Tab`).not.toBeNull();
    seen.add(where!);
  }
  return seen;
}

/** A sheet from the bottom of a phone, a dialog in the middle of a wider window. */
async function frame(page: Page, dialog: Locator, size: Size, maxWidth: number): Promise<void> {
  const view = page.viewportSize()!;
  await settled(dialog);
  const box = (await dialog.boundingBox())!;
  const grabber = dialog.locator(':scope > div[aria-hidden="true"]').first();
  if (size === "phone") {
    expect(Math.round(box.x)).toBe(0);
    expect(Math.round(box.width)).toBe(view.width);
    expect(Math.round(box.y + box.height)).toBe(view.height);
    await expect(grabber).toBeVisible();
  } else {
    expect(Math.abs(box.x + box.width / 2 - view.width / 2)).toBeLessThanOrEqual(1);
    expect(Math.abs(box.y + box.height / 2 - view.height / 2)).toBeLessThanOrEqual(1);
    expect(box.width).toBeLessThanOrEqual(maxWidth);
    expect(box.width).toBeGreaterThan(380);
    // The phone's handle has no place in a window.
    await expect(grabber).toBeHidden();
  }
  expect(await pageWidth(page)).toBe(view.width);
}

/**
 * The approve screen and the passkey sheet over it: the sheet keeps the focus inside, closes on Escape and gives the
 * focus back to the button that asked.
 */
export async function approveAndStepUp(page: Page, mock: MockClient, size: Size, browserName: string): Promise<void> {
  await mock.signIn(page.context());
  await page.goto(`/approve#${ADMIN_REQUEST_ID}`);
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("Approve laptop request");
  await expect(page.locator('dl[aria-label="Request details"]')).toContainText("Studio MacBook");
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await authLayout(page, size);
    await readable(page.locator('[data-slot="auth-screen"]').locator("h1, p, dt, dd, label, button"), `${scheme} approve text`);
  }
  const code = page.getByLabel("Code shown in your terminal");
  await expect(code).toHaveAccessibleDescription("8 letters and digits. Approving asks for your passkey.");
  await code.fill(ADMIN_USER_CODE);
  const approve = page.getByRole("button", { name: "Approve" });
  await approve.focus();
  await page.keyboard.press("Enter");
  const sheet = page.getByRole("dialog", { name: "Confirm it is you" });
  await frame(page, sheet, size, 448);
  await expect(sheet).toHaveAccessibleDescription(new RegExp(`^Approve the command-line request\\. This asks for ${UNLOCK.source}\\.$`));
  // The dialog has the focus, and Tab goes round its three controls without leaving it.
  await expect(sheet).toBeFocused();
  const seen = await tabsStayInside(page, sheet, browserName, 7);
  expect([...seen].sort()).toEqual(expect.arrayContaining(["Cancel", "Close", expect.stringMatching(CONFIRM)]));
  // The page behind is out of reach for a screen reader too.
  await expect(page.getByRole("button", { name: "Deny" })).toHaveCount(0);
  const confirm = sheet.getByRole("button", { name: CONFIRM });
  expect(await css(confirm, "background-color")).toBe(VIOLET);
  expect(await css(confirm, "color")).toBe(WHITE);
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(sheet.locator("h2, p, button:not([aria-label])"), `${scheme} passkey sheet text`);
  }
  // Escape closes it; the request is cancelled and the focus is back on the button that opened it.
  await page.keyboard.press("Escape");
  await expect(sheet).toHaveCount(0);
  await expect(page.getByRole("alert")).toHaveText("Passkey confirmation was cancelled.");
  await expect(approve).toBeFocused();
  expect((await mock.log()).some((r) => r.path.endsWith("/approve"))).toBe(false);
}

/** A sheet opened by a screen (the session menu): the frame, the focus kept inside and given back, Escape, a click beside it. */
export async function sheetKeepsTheFocus(page: Page, mock: MockClient, size: Size, browserName: string): Promise<void> {
  await openSignedIn(page, mock, chat(S_MAIN));
  const opener = page.getByRole("button", { name: "Session actions" });
  await opener.focus();
  await page.keyboard.press("Enter");
  const sheet = page.getByRole("dialog", { name: "Session" });
  await frame(page, sheet, size, 512);
  await expect(sheet).toBeFocused();
  const seen = await tabsStayInside(page, sheet, browserName, 9);
  expect([...seen]).toEqual(expect.arrayContaining(["Rename", "Archive", "Delete forever", "Close"]));
  // A control with the focus shows it: the menu's rows with a ring, like the Close button (the menu is redone; its
  // old buttons showed an outline).
  await sheet.getByRole("button", { name: "Archive" }).focus();
  await page.keyboard.press(tabKey(browserName));
  await page.keyboard.press(`Shift+${tabKey(browserName)}`);
  await expect(sheet.getByRole("button", { name: "Archive" })).toBeFocused();
  expect(await css(sheet.getByRole("button", { name: "Archive" }), "box-shadow")).not.toBe("none");
  // The chat behind it is out of reach.
  await expect(page.getByRole("textbox", { name: "Message" })).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(sheet).toHaveCount(0);
  await expect(opener).toBeFocused();
  // Its Close button and a click beside it close it too.
  await opener.click();
  await sheet.getByRole("button", { name: "Close" }).click();
  await expect(sheet).toHaveCount(0);
  await opener.click();
  await settled(sheet);
  await page.mouse.click(8, 8);
  await expect(sheet).toHaveCount(0);
  await expect(page.getByRole("textbox", { name: "Message" })).toBeVisible();
}

/**
 * A button stays in place while its action runs: it is busy, not disabled, so it keeps the focus. The passkey sheet
 * that the router asks for in the middle of the action gives the focus back to it.
 */
export async function aBusyButtonKeepsTheFocus(page: Page, mock: MockClient): Promise<void> {
  // The page takes its last passkey confirmation for fresh; the router does not, and says so after the request.
  await openSignedIn(page, mock, "/#/more/settings", { stepUp: true });
  await mock.staleStepUp();
  const recent = page.getByLabel("Recent sessions");
  await expect(recent).toHaveValue("14");
  await recent.fill("30");
  const save = page.getByRole("button", { name: "Save" });
  await save.focus();
  await page.keyboard.press("Enter");
  const sheet = page.getByRole("dialog", { name: "Confirm it is you" });
  await settled(sheet);
  expect((await mock.log()).filter((r) => r.method === "PATCH" && r.path === "/v1/settings")).toHaveLength(1);
  await page.keyboard.press("Escape");
  await expect(sheet).toHaveCount(0);
  await expect(save).toBeFocused();
  await expect(save).toBeEnabled();
  // Nothing was saved, and the button works again.
  await page.keyboard.press("Enter");
  await expect(sheet).toBeVisible();
}

/** confirm(): an alert dialog over the sheet that asked. It starts on Cancel and only an answer or Escape closes it. */
export async function confirmIsAnAlertDialog(page: Page, mock: MockClient, size: Size, browserName: string): Promise<void> {
  await openSignedIn(page, mock, chat(S_MAIN));
  await page.getByRole("button", { name: "Session actions" }).click();
  const sheet = page.getByRole("dialog", { name: "Session" });
  const opener = sheet.getByRole("button", { name: "Delete forever" });
  await opener.focus();
  await page.keyboard.press("Enter");
  const dialog = page.getByRole("alertdialog", { name: "Delete this session for good?" });
  await frame(page, dialog, size, 448);
  await expect(dialog).toHaveAccessibleDescription(/its events and its agent files are removed from Lunafold and cannot be restored\.$/);
  await expect(dialog.getByRole("button")).toHaveText(["Delete forever", "Cancel"]);
  await expect(dialog.getByRole("button", { name: "Cancel" })).toBeFocused();
  // The sheet under it waits: out of reach until the question is answered.
  await expect(page.getByRole("dialog", { name: "Session" })).toHaveCount(0);
  await tabsStayInside(page, dialog, browserName, 5);
  // The answer that cannot be undone is red with white text.
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(dialog.locator("h2, [data-slot=alert-dialog-description], button"), `${scheme} confirm text`);
  }
  // A click beside it is not an answer.
  await page.mouse.click(8, 8);
  await page.waitForTimeout(300);
  await expect(dialog).toBeVisible();
  // Escape is "no": nothing was deleted, the sheet is back in reach and its button has the focus again.
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  await expect(sheet).toBeVisible();
  await expect(opener).toBeFocused();
  expect((await mock.log()).some((r) => r.method === "DELETE")).toBe(false);
}

/** toast(): each toast is added to a polite live region, an error as an alert; it takes no taps and motion can be off. */
export async function toastsAreAnnounced(page: Page, mock: MockClient): Promise<void> {
  const view = page.viewportSize()!;
  await openSignedIn(page, mock, chat(S_MAIN));
  const toast = page.locator('[data-slot="toast"]');
  // The live region is there before the first toast, so that a screen reader hears the first one too.
  const region = page.locator('section[aria-live="polite"]');
  await expect(region).toHaveCount(1);
  await expect(toast).toHaveCount(0);
  await page.getByRole("button", { name: "Session actions" }).click();
  await page.getByRole("dialog", { name: "Session" }).getByRole("button", { name: "Archive" }).click();
  const status = region.getByRole("status").filter({ hasText: "Archived." });
  await expect(status).toBeVisible();
  await expect(status).toHaveAttribute("data-slot", "toast");
  // Once it has slid in, it stands over the prompt box, inside the window, and lets taps through to what is under it.
  await expect.poll(async () => Math.round((await status.boundingBox())!.y + (await status.boundingBox())!.height)).toBe(view.height - 76);
  const box = (await status.boundingBox())!;
  expect(box.x).toBeGreaterThanOrEqual(0);
  expect(box.x + box.width).toBeLessThanOrEqual(view.width);
  expect(Math.abs(box.x + box.width / 2 - view.width / 2)).toBeLessThanOrEqual(2);
  expect(await css(status, "pointer-events")).toBe("none");
  expect(await pageWidth(page)).toBe(view.width);
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(status, `${scheme} toast text`);
  }
  // A failure is an alert in the same region.
  await mock.fail({ method: "PATCH", path: `/v1/sessions/${S_MAIN}`, status: 503, code: "unavailable" });
  await page.getByRole("button", { name: "Session actions" }).click();
  await page.getByRole("dialog", { name: "Session" }).getByRole("button", { name: "Unarchive" }).click();
  const alert = region.getByRole("alert");
  await expect(alert).toBeVisible();
  await expect(alert).toHaveAttribute("data-kind", "error");
  await expect(toast).toHaveCount(2);
  // Less motion: the toasts do not slide.
  await page.emulateMedia({ reducedMotion: "reduce" });
  expect(await page.locator("[data-sonner-toast]").first().evaluate((el) => getComputedStyle(el).transitionDuration)).toBe("0s");
  // A toast leaves on its own.
  await expect(status).toHaveCount(0, { timeout: 10_000 });
}

/**
 * The main button, the passkey sheet's: the brand's violet with white text in the light and in the dark theme, in
 * the app's size. (It was measured against the old look's "btn primary" too, until the last old screen went.)
 */
export async function mainButtonLook(page: Page, mock: MockClient, size: Size): Promise<void> {
  const look = (target: Locator) =>
    target.evaluate((el) => {
      const s = getComputedStyle(el);
      return { background: s.backgroundColor, color: s.color, radius: s.borderTopLeftRadius, height: Math.round(el.getBoundingClientRect().height), weight: s.fontWeight, size: s.fontSize };
    });
  await mock.signIn(page.context());
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    // A fresh page each time: the same address again would only change its hash.
    await leaveApp(page);
    await page.goto(`/approve#${ADMIN_REQUEST_ID}`);
    await page.getByLabel("Code shown in your terminal").fill(ADMIN_USER_CODE);
    await page.getByRole("button", { name: "Approve" }).click();
    await settled(page.getByRole("dialog", { name: "Confirm it is you" }));
    const button = await look(page.getByRole("dialog", { name: "Confirm it is you" }).getByRole("button", { name: CONFIRM }));
    expect(button, scheme).toEqual({ background: VIOLET, color: WHITE, radius: "16px", height: size === "phone" ? 44 : 40, weight: "600", size: size === "phone" ? "15px" : "14px" });
  }
}

/** Less motion when the system asks for it: a dialog opens at once. */
export async function dialogsOpenWithoutMotion(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, chat(S_MAIN));
  const sheet = page.getByRole("dialog", { name: "Session" });
  const duration = () => sheet.evaluate((el) => parseFloat(getComputedStyle(el).animationDuration));
  await page.getByRole("button", { name: "Session actions" }).click();
  await expect(sheet).toBeVisible();
  expect(await duration()).toBeGreaterThan(0.1);
  await page.keyboard.press("Escape");
  await expect(sheet).toHaveCount(0);
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.getByRole("button", { name: "Session actions" }).click();
  await expect(sheet).toBeVisible();
  expect(await duration()).toBeLessThan(0.001);
}

/** More > Devices, the cloud machine's Revoke: a confirm, and then (without a recent step-up) the passkey sheet. */
async function revokeTheMachine(page: Page, mock: MockClient): Promise<{ revoke: Locator; confirm: Locator }> {
  await openSignedIn(page, mock, "/#/more/devices", { stepUp: false });
  const revoke = page.locator('[data-slot="list-row"]', { hasText: "cloud" }).first().getByRole("button", { name: "Revoke", exact: true });
  await revoke.focus();
  await page.keyboard.press("Enter");
  const confirm = page.getByRole("alertdialog");
  await settled(confirm);
  return { revoke, confirm };
}

/**
 * A confirm whose answer asks for the passkey: Escape on the passkey sheet gives the focus back to what opened the
 * confirm, though the confirm's button that opened the sheet is gone by then.
 */
export async function focusBackAfterConfirmAndPasskey(page: Page, mock: MockClient): Promise<void> {
  const { revoke, confirm } = await revokeTheMachine(page, mock);
  await confirm.getByRole("button", { name: "Revoke", exact: true }).focus();
  await page.keyboard.press("Enter");
  const sheet = page.getByRole("dialog", { name: "Confirm it is you" });
  await settled(sheet);
  await page.keyboard.press("Escape");
  await expect(sheet).toHaveCount(0);
  await expect(revoke).toBeFocused();
}

/**
 * The keys that move the focus (Option+Tab in Safari, which moves to buttons and links) go round inside a dialog: a
 * confirm opens on Cancel, its last button, and the next stop is its first answer, not the page behind; a sheet keeps
 * the focus the same way.
 */
export async function tabStaysInDialogs(page: Page, mock: MockClient, browserName: string): Promise<void> {
  const key = tabKey(browserName);
  const { confirm } = await revokeTheMachine(page, mock);
  const cancel = confirm.getByRole("button", { name: "Cancel" });
  const answer = confirm.getByRole("button", { name: "Revoke", exact: true });
  await expect(cancel).toBeFocused();
  await page.keyboard.press(key);
  await expect(answer).toBeFocused();
  await page.keyboard.press(key);
  await expect(cancel).toBeFocused();
  await page.keyboard.press(`Shift+${key}`);
  await expect(answer).toBeFocused();
  await answer.press("Enter");
  const sheet = page.getByRole("dialog", { name: "Confirm it is you" });
  await settled(sheet);
  const inside = () => sheet.evaluate((el) => el.contains(document.activeElement));
  const stops: string[] = [];
  for (let i = 0; i < 6; i++) {
    await page.keyboard.press(key);
    expect(await inside(), `stop ${i + 1}`).toBe(true);
    stops.push(await page.evaluate(() => document.activeElement?.getAttribute("aria-label") ?? document.activeElement?.textContent?.trim() ?? ""));
  }
  // Its three buttons, twice round.
  const round = [expect.stringMatching(CONFIRM), "Cancel", "Close"];
  expect(stops).toEqual([...round, ...round]);
}

/** With less motion a busy button's spinner stands still (the button behind the passkey sheet is busy). */
export async function spinnerStandsStill(page: Page, mock: MockClient): Promise<void> {
  await page.emulateMedia({ reducedMotion: "reduce" });
  const { confirm } = await revokeTheMachine(page, mock);
  await confirm.getByRole("button", { name: "Revoke", exact: true }).click();
  await settled(page.getByRole("dialog", { name: "Confirm it is you" }));
  // Behind the sheet, so hidden from the accessibility tree: found by its look.
  const spinner = page.locator('.spinner[aria-label="Working"]');
  await expect(spinner).toHaveCount(1);
  expect(await spinner.evaluate((el) => [getComputedStyle(el).animationName, el.getAnimations().length])).toEqual(["none", 0]);
  await page.emulateMedia({ reducedMotion: "no-preference" });
  expect(await spinner.evaluate((el) => getComputedStyle(el).animationName)).toBe("spin");
}
