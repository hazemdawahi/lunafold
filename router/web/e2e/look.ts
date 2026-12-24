import { join } from "node:path";
import type { Locator, Page } from "@playwright/test";
import { expect } from "./fixtures.ts";
import { contrast, settled, tabKey } from "./kit-cases.ts";

// What every screen must hold at every width, in both themes: nothing wider than the window, every text readable,
// every control named and reachable with the keyboard, with a ring. The *-cases.ts files of the places use these.

export interface Size {
  width: number;
  height: number;
}
export const PHONE: Size = { width: 390, height: 844 };
export const TABLET: Size = { width: 820, height: 1180 };
export const LAPTOP: Size = { width: 1440, height: 900 };

/** Where the pictures of a place go; unset, their test is skipped (as in shell-cases.ts). */
export const SHOTS_DIR = process.env.LF_SHOTS_DIR ?? "";
/** `LF_SHOTS_ONLY=machine,settings` takes only the scenes whose names start so; `LF_SHOTS_WIDTHS=390,1440` only those widths. */
const ONLY = (process.env.LF_SHOTS_ONLY ?? "").split(",").filter(Boolean);
const WIDTHS = (process.env.LF_SHOTS_WIDTHS ?? "").split(",").filter(Boolean).map(Number);

export const wants = (scene: string) => ONLY.length === 0 || ONLY.some((p) => scene.startsWith(p));
export const wantsWidth = (width: number) => WIDTHS.length === 0 || WIDTHS.includes(width);

export async function shot(page: Page, name: string): Promise<void> {
  // No button is drawn as hovered; then let transitions and fonts settle.
  await page.mouse.move(1, 1);
  await page.waitForTimeout(350);
  await page.screenshot({ path: join(SHOTS_DIR, `${name}.png`), animations: "disabled" });
}

/** The whole of a screen longer than the window: the window is made as tall as the screen for one picture. */
export async function wholeShot(page: Page, name: string, size: Size): Promise<void> {
  const height = await page.locator('[data-slot="page-scroll"]').evaluate((el) => Math.ceil(el.scrollHeight + el.getBoundingClientRect().top));
  const tabs = size.width < 768 ? 60 : 0;
  if (height + tabs <= size.height) return;
  await page.setViewportSize({ width: size.width, height: height + tabs });
  await shot(page, name);
  await page.setViewportSize(size);
}

/**
 * Waits until nothing of the page moves any more, but for what goes round for ever. Two frames in a row: what is asked for in
 * the first one begins in the second.
 */
export async function stands(page: Page): Promise<void> {
  const still = () =>
    page.evaluate(async () => {
      for (let i = 0; i < 2; i++) {
        if (document.getAnimations().some((a) => a.playState === "running" && a.effect?.getComputedTiming().iterations !== Infinity)) return false;
        await new Promise((done) => requestAnimationFrame(done));
      }
      return true;
    });
  await expect.poll(still, { timeout: 15_000 }).toBe(true);
}

export const css = (target: Locator, property: string) => target.evaluate((el, p) => getComputedStyle(el).getPropertyValue(p), property);

/** The page at another size, once it is drawn: what follows the sidebar moves in that frame (ui/sessions/columnLeft.ts). */
export async function drawnAt(page: Page, size: Partial<Size>): Promise<void> {
  await page.setViewportSize({ ...page.viewportSize()!, ...size });
  await page.evaluate(() => new Promise<void>((done) => requestAnimationFrame(() => requestAnimationFrame(() => done()))));
}

/** Nothing is wider than the window, the screen's own scrolling column included. */
export async function noSidewaysScroll(page: Page): Promise<void> {
  const wide = await page.evaluate(() => {
    const out: string[] = [];
    if (document.documentElement.scrollWidth > window.innerWidth) out.push(`page: ${document.documentElement.scrollWidth} > ${window.innerWidth}`);
    for (const el of document.querySelectorAll<HTMLElement>('[data-slot="page-scroll"]')) if (el.scrollWidth > el.clientWidth) out.push(`column: ${el.scrollWidth} > ${el.clientWidth}`);
    return out;
  });
  expect(wide).toEqual([]);
}

/** The names of a bar that do not stand whole. One may take a second line, but nothing of it may be missing. */
export const cutNames = (bar: Locator): Promise<string[]> =>
  bar.locator('[data-slot="field-value"] > :not([data-gone])').evaluateAll((els) => els.filter((el) => el.scrollWidth > el.clientWidth || el.scrollHeight > el.clientHeight + 3).map((el) => el.textContent!));

/** The screen is drawn with the new components, outside the old screens' wrapper, under its own top bar. */
export async function newLook(page: Page, screen: Locator, title: string): Promise<void> {
  await expect(screen.locator('[data-slot="screen-header"] h1')).toHaveText(title);
  expect(await screen.evaluate((el) => el.closest(".lf-legacy") === null)).toBe(true);
  await noSidewaysScroll(page);
}

/** Every button and link has a name, the ones that show only an icon too. */
export async function named(scope: Locator): Promise<void> {
  for (const control of [...(await scope.getByRole("button").all()), ...(await scope.getByRole("link").all())]) await expect(control).toHaveAccessibleName(/\S/);
}

/** The texts in `scope` that read at less than 4.5 to 1 against what is painted behind them. */
async function lowContrast(scope: Locator): Promise<string[]> {
  await scope.evaluate((root) => {
    for (const el of root.querySelectorAll("[data-probe]")) el.removeAttribute("data-probe");
    for (const el of root.querySelectorAll<HTMLElement>("*")) {
      const own = [...el.childNodes].some((c) => c.nodeType === Node.TEXT_NODE && c.textContent!.trim() !== "");
      // A control that cannot be used has no contrast to keep (WCAG 1.4.3).
      if (!own || el.closest('[aria-hidden="true"], :disabled, [aria-disabled="true"]') || el.getClientRects().length === 0) continue;
      if (getComputedStyle(el).visibility !== "visible") continue;
      el.setAttribute("data-probe", "");
    }
  });
  const probes = scope.locator("[data-probe]");
  const [ratios, texts] = await Promise.all([contrast(probes), probes.allTextContents()]);
  return ratios.flatMap((r, i) => (r < 4.5 ? [`${texts[i]!.trim().slice(0, 48)}: ${r.toFixed(2)}`] : []));
}

/** Every text reads at 4.5 to 1 or more, in the dark and in the light theme. Asked again while a theme fades over. */
export async function readable(page: Page, scope: Locator, what: string): Promise<void> {
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await expect.poll(() => lowContrast(scope), { message: `${what}, ${scheme}` }).toEqual([]);
  }
}

/**
 * An action of a screen's top bar, on the open page: from 768 px the icon and the word, on a phone the icon alone in a
 * square of 44 px, as large as the back arrow. The name stays the same at every width. With no `word` it is the icon
 * alone at every width. From 768 px an action ends where the page's `cards` end.
 */
export async function headerAction(page: Page, { name, word, cards }: { name: string; word: string | null; cards: string }): Promise<void> {
  const wide = page.viewportSize()!.width >= 768;
  const header = page.locator('[data-slot="screen-header"]');
  const button = header.getByRole("button", { name, exact: true });
  await expect(button).toBeVisible();
  await expect(page.locator(cards).first()).toBeVisible();
  const box = (await button.boundingBox())!;
  if (word === null) {
    await expect(button).toHaveText("");
    expect(Math.round(box.width), name).toBe(Math.round(box.height));
  } else if (wide) {
    await expect(button.getByText(word, { exact: true })).toBeVisible();
    expect(box.width, name).toBeGreaterThan(box.height * 2);
    await readable(page, button, name);
  } else {
    await expect(button.getByText(word, { exact: true })).toBeHidden();
    expect(Math.round(box.width), name).toBe(Math.round(box.height));
  }
  if (wide) {
    const card = (await page.locator(cards).first().boundingBox())!;
    expect(Math.abs(box.x + box.width - (card.x + card.width)), `${name}: its right edge and the cards'`).toBeLessThanOrEqual(1);
  } else {
    expect(Math.round(box.height), name).toBe(44);
    expect(Math.round((await header.getByRole("link", { name: "Back" }).boundingBox())!.height), "Back").toBe(44);
  }
}

/**
 * The keyboard reaches every control in `scope`, in order, and each shows a focus ring while it has the focus: its
 * box shadow or outline differs from the one it has without the focus. A group of radio buttons is one stop. The link
 * of a row covers the whole row: its ring is on what covers it.
 */
export async function keyboardReachesAll(page: Page, scope: Locator, browserName: string): Promise<void> {
  // The ring shows at once, without the transition a hover or a theme change has.
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.mouse.move(0, 0);
  const expected = await scope.evaluate((root) => {
    const shown = (el: Element) => el.getClientRects().length > 0 && getComputedStyle(el).visibility === "visible" && !el.closest("[inert]");
    const controls = [...root.querySelectorAll<HTMLElement>('a[href], button:not(:disabled), input:not(:disabled):not([type="hidden"]), select:not(:disabled), textarea:not(:disabled), [tabindex]:not([tabindex="-1"])')].filter(shown);
    const keys = new Set<string>();
    controls.forEach((el, i) => {
      el.dataset.kbdId = String(i);
      el.dataset.kbd = el instanceof HTMLInputElement && el.type === "radio" ? `radios ${el.name}` : `${el.tagName.toLowerCase()} ${(el.getAttribute("aria-label") ?? el.textContent ?? "").trim().slice(0, 40)} #${i}`;
      keys.add(el.dataset.kbd);
    });
    // Tab starts from a button put in front of the scope.
    const start = document.createElement("button");
    start.dataset.kbdStart = "";
    start.textContent = "start";
    root.prepend(start);
    start.focus();
    return [...keys];
  });
  const look = (id: string) =>
    scope.evaluate(async (root, id) => {
      const el = root.querySelector<HTMLElement>(`[data-kbd-id="${id}"]`)!;
      // A radio button or a box shows its ring itself or on the option around it.
      const targets = el instanceof HTMLInputElement && (el.type === "radio" || el.type === "checkbox") ? [el, el.closest("label") ?? el] : [el];
      // Read once the ring's transition has ended: until then the style is still the one without the focus.
      await new Promise((resolve) => requestAnimationFrame(resolve));
      await Promise.all(targets.flatMap((t) => t.getAnimations()).map((a) => a.finished.catch(() => undefined)));
      const ring = (s: CSSStyleDeclaration) => {
        // An outline whose style is none draws nothing, whatever its width says.
        const outline = s.outlineStyle === "none" || parseFloat(s.outlineWidth) === 0 ? "no outline" : `${s.outlineStyle} ${s.outlineWidth} ${s.outlineColor}`;
        return `${s.boxShadow} | ${outline}`;
      };
      return targets.flatMap((t) => [ring(getComputedStyle(t)), ring(getComputedStyle(t, "::after"))]).join(" / ");
    }, id);
  const reached: string[] = [];
  const focused = new Map<string, string>();
  for (let i = 0; i < expected.length + 5; i++) {
    await page.keyboard.press(tabKey(browserName));
    const at = await scope.evaluate((root) => {
      const a = document.activeElement as HTMLElement | null;
      return a && root.contains(a) && a.dataset.kbdId !== undefined ? { id: a.dataset.kbdId, key: a.dataset.kbd! } : null;
    });
    // Out of the scope, or round to the start again inside a dialog.
    if (!at || reached.includes(at.key)) break;
    reached.push(at.key);
    focused.set(at.id, await look(at.id));
  }
  await scope.evaluate((root) => root.querySelector("[data-kbd-start]")?.remove());
  // Measured once the focus is elsewhere: the same controls without the focus.
  await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
  const noRing: string[] = [];
  for (const [id, style] of focused) if ((await look(id)) === style) noRing.push(`${id}: ${style}`);
  await page.emulateMedia({ reducedMotion: "no-preference" });
  expect(expected.filter((k) => !reached.includes(k)), "controls Tab does not reach").toEqual([]);
  expect(noRing, "controls without a focus ring").toEqual([]);
}

/**
 * A sheet opened from the keyboard: named controls, readable text, every control reachable, and Escape gives the focus
 * back to the button that opened it.
 */
export async function sheetFromTheKeyboard(page: Page, opener: Locator, name: string, browserName: string): Promise<void> {
  await opener.focus();
  await page.keyboard.press("Enter");
  const sheet = page.getByRole("dialog", { name });
  await settled(sheet);
  await named(sheet);
  await readable(page, sheet, name);
  await keyboardReachesAll(page, sheet, browserName);
  await noSidewaysScroll(page);
  await page.keyboard.press("Escape");
  await expect(sheet).toHaveCount(0);
  await expect(opener).toBeFocused();
}
