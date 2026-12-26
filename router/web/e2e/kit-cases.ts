import { join } from "node:path";
import type { Locator, Page } from "@playwright/test";
import { expect, leaveApp, openSignedIn, unlockOf, type MockClient } from "./fixtures.ts";
import { ADMIN_REQUEST_ID, ADMIN_USER_CODE, NS, S_MAIN } from "./mock/ids.ts";

// The shared parts (src/ui/kit.tsx), in cases that hold at phone size and at laptop size: kit.spec.ts runs them at
// 390x844 in both phone browsers, kit.laptop.spec.ts at 1440x900.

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

/** Tab moves the focus round inside a dialog, never out of it; gives the names of the controls it stopped at. */
export async function tabsStayInside(page: Page, dialog: Locator, browserName: string, presses: number): Promise<Set<string>> {
  const seen = new Set<string>();
  for (let i = 0; i < presses; i++) {
    await page.keyboard.press(tabKey(browserName));
    const where = await dialog.evaluate((el) => {
      const a = document.activeElement;
      if (!a || !el.contains(a)) return null;
      const named = document.getElementById(a.getAttribute("aria-labelledby") ?? "");
      return a === el ? "(the dialog)" : (a.getAttribute("aria-label") ?? (named ?? a).textContent ?? a.tagName).trim();
    });
    expect(where, `where the focus is after ${i + 1} Tab`).not.toBeNull();
    seen.add(where!);
  }
  return seen;
}

/** A sheet from the bottom of a phone, a dialog in the middle of a wider window. */
export async function frame(page: Page, dialog: Locator, size: Size, maxWidth: number): Promise<void> {
  const view = page.viewportSize()!;
  await settled(dialog);
  const box = (await dialog.boundingBox())!;
  const grabber = dialog.locator('[data-slot="sheet-handle"][aria-hidden="true"]');
  if (size === "phone") {
    expect(Math.round(box.x)).toBe(0);
    expect(Math.round(box.width)).toBe(view.width);
    expect(Math.round(box.y + box.height)).toBe(view.height);
    // What can be pulled down has a handle. A question goes with its answer alone, and has none.
    if ((await dialog.getAttribute("role")) === "alertdialog") await expect(grabber).toHaveCount(0);
    else await expect(grabber).toBeVisible();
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

/** The three dots of a session, and its menu: a sheet on a phone, a panel at the dots from 768 px. */
const dots = (page: Page) => page.getByRole("button", { name: "Session actions" });
const sessionMenu = (page: Page) => page.getByRole("dialog", { name: "Session", exact: true });

/**
 * A sheet that a screen opens, and gives the focus back to the session's dots: its menu on a phone; from 768 px, where a
 * menu is no sheet, what its Rename opens. `open` does it with the keyboard.
 */
function sheetOf(page: Page, size: Size) {
  const press = async () => {
    await dots(page).focus();
    await page.keyboard.press("Enter");
  };
  if (size === "phone") return { sheet: sessionMenu(page), open: press, first: sessionMenu(page), stops: ["Rename", "Archive", "Delete forever", "Close"], stop: "Archive" };
  const sheet = page.getByRole("dialog", { name: "Rename this session" });
  const open = async () => {
    await press();
    await sessionMenu(page).getByRole("button", { name: "Rename" }).press("Enter");
  };
  // The one field of it is what it was opened for.
  return { sheet, open, first: sheet.getByLabel("Title"), stops: ["Save", "Close"], stop: "Save" };
}

/** A sheet opened by a screen: the frame, the focus kept inside and given back, Escape, a click beside it. */
export async function sheetKeepsTheFocus(page: Page, mock: MockClient, size: Size, browserName: string): Promise<void> {
  await openSignedIn(page, mock, chat(S_MAIN));
  const { sheet, open, first, stops, stop } = sheetOf(page, size);
  await open();
  await frame(page, sheet, size, 496);
  await expect(first).toBeFocused();
  const seen = await tabsStayInside(page, sheet, browserName, 9);
  expect([...seen]).toEqual(expect.arrayContaining(stops));
  // A control with the focus shows it with a ring.
  await sheet.getByRole("button", { name: stop }).focus();
  await page.keyboard.press(tabKey(browserName));
  await page.keyboard.press(`Shift+${tabKey(browserName)}`);
  await expect(sheet.getByRole("button", { name: stop })).toBeFocused();
  expect(await css(sheet.getByRole("button", { name: stop }), "box-shadow")).not.toBe("none");
  // The chat behind it is out of reach.
  await expect(page.getByRole("textbox", { name: "Message" })).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(sheet).toHaveCount(0);
  await expect(dots(page)).toBeFocused();
  // Its Close button and a click beside it close it too.
  await open();
  await sheet.getByRole("button", { name: "Close" }).click();
  await expect(sheet).toHaveCount(0);
  await open();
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
  await openSignedIn(page, mock, "/#/machines/hub", { stepUp: true });
  await mock.staleStepUp();
  const history = page.getByLabel("Keep file history");
  await expect(history).toHaveValue("30");
  await history.fill("45");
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
  // Nothing was saved: one request went out, and the hub refused it.
  const sent = async () => (await mock.log()).filter((r) => r.method === "PATCH" && r.path === "/v1/settings").length;
  const saved = page.locator('[data-slot="toast"]', { hasText: "Settings saved." });
  expect(await sent()).toBe(1);
  await expect(saved).toHaveCount(0);
  // And the button works again: its request goes out once more, and the unlock is asked for again. That is the sheet as
  // before, or the device's own prompt in the button's tap once its code is there (shared/UnlockButton.tsx): the tests'
  // authenticator answers that one, and the change is saved.
  await page.keyboard.press("Enter");
  await expect.poll(sent).toBeGreaterThanOrEqual(2);
  await expect(sheet.or(saved).first()).toBeVisible();
}

/** confirm(): an alert dialog over what asked. It starts on Cancel and only an answer or Escape closes it. */
export async function confirmIsAnAlertDialog(page: Page, mock: MockClient, size: Size, browserName: string): Promise<void> {
  await openSignedIn(page, mock, chat(S_MAIN));
  await dots(page).click();
  const menu = sessionMenu(page);
  const opener = menu.getByRole("button", { name: "Delete forever" });
  await opener.focus();
  await page.keyboard.press("Enter");
  const dialog = page.getByRole("alertdialog", { name: "Delete this session for good?" });
  await frame(page, dialog, size, 496);
  await expect(dialog).toHaveAccessibleDescription(/its events and its agent files are removed from Lunafold and cannot be restored\.$/);
  await expect(dialog.getByRole("button")).toHaveText(["Delete forever", "Cancel"]);
  await expect(dialog.getByRole("button", { name: "Cancel" })).toBeFocused();
  // Two short answers: one row in a window, under each other on a phone.
  const tops = await dialog.getByRole("button").evaluateAll((els) => els.map((el) => Math.round(el.getBoundingClientRect().top)));
  expect(tops[1]! > tops[0]!, `the answers at ${tops.join(" and ")}`).toBe(size === "phone");
  // The menu it came from is out of reach until the question is answered.
  await expect(menu).toHaveCount(0);
  await tabsStayInside(page, dialog, browserName, 5);
  // The answer that cannot be undone is red words in an outline, and nothing of it is violet.
  const [bad, no] = [dialog.getByRole("button", { name: "Delete forever" }), dialog.getByRole("button", { name: "Cancel" })];
  expect(await css(bad, "background-color")).toBe("rgba(0, 0, 0, 0)");
  expect(await css(bad, "border-top-style")).toBe("solid");
  expect(await css(bad, "color")).not.toBe(await css(no, "color"));
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(dialog.locator("h2, [data-slot=alert-dialog-description], button"), `${scheme} confirm text`);
  }
  // A click beside it is not an answer.
  await page.mouse.click(8, 8);
  await page.waitForTimeout(300);
  await expect(dialog).toBeVisible();
  // Escape is "no": nothing was deleted. A phone's sheet is back in reach and its button has the focus again; a panel went
  // when the question came, and its dots have it.
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  if (size === "phone") await expect(opener).toBeFocused();
  else await expect(dots(page)).toBeFocused();
  await expect(menu).toHaveCount(size === "phone" ? 1 : 0);
  expect((await mock.log()).some((r) => r.method === "DELETE")).toBe(false);
}

/**
 * A question that a sheet asks stands over the sheet, which waits: out of reach until the answer, and after a "no" as it
 * was, with the focus on the button that asked.
 */
export async function sheetWaitsUnderItsQuestion(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, `/#/file/${NS}?path=README.md&full=1`);
  await page.getByRole("button", { name: "File actions" }).click();
  await page.getByRole("dialog", { name: "README.md" }).getByRole("button", { name: "Rename or move" }).click();
  const sheet = page.getByRole("dialog", { name: "Rename or move" });
  await settled(sheet);
  // A place whose files can make tools run code.
  const folder = sheet.getByRole("textbox", { name: "Folder" });
  await folder.fill(".vscode");
  await sheet.getByRole("button", { name: "Save" }).focus();
  await page.keyboard.press("Enter");
  const question = page.getByRole("alertdialog", { name: "Change a protected file?" });
  await settled(question);
  await expect(sheet).toHaveCount(0);
  await page.keyboard.press("Escape");
  await expect(question).toHaveCount(0);
  await expect(folder).toHaveValue(".vscode");
  await expect(sheet.getByRole("button", { name: "Save" })).toBeFocused();
  expect((await mock.log()).some((r) => r.path === `/v1/ns/${NS}/commit`)).toBe(false);
}

/**
 * choose() with answers that do not fit in one row of the dialog (a file that is uploaded and is there already): they
 * stand under each other, each as wide as the dialog lets it, as on a phone. None is left alone in a row of its own.
 */
export async function longAnswersStandUnderEachOther(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, `/#/files/${NS}?path=docs`);
  await page.locator("input[type=file][multiple]").setInputFiles({ name: "hello.txt", mimeType: "text/plain", buffer: Buffer.from("mine\n") });
  const dialog = page.getByRole("alertdialog", { name: "hello.txt is already there" });
  await frame(page, dialog, "laptop", 496);
  const answers = dialog.getByRole("button");
  await expect(answers).toHaveText(["Keep both, choose later", "Replace it with mine", "Cancel"]);
  const boxes = await answers.evaluateAll((els) => els.map((el) => el.getBoundingClientRect()).map((r) => ({ left: Math.round(r.left), right: Math.round(r.right), top: Math.round(r.top), bottom: Math.round(r.bottom) })));
  const foot = (await dialog.locator('[data-slot="alert-dialog-footer"]').boundingBox())!;
  for (const [i, b] of boxes.entries()) {
    // Each from the foot's left edge to its right one, and under the one before.
    expect([b.left, b.right], `answer ${i + 1}`).toEqual([boxes[0]!.left, boxes[0]!.right]);
    expect(b.right - b.left, `answer ${i + 1}`).toBeGreaterThan(foot.width - 48);
    if (i > 0) expect(b.top, `answer ${i + 1}`).toBeGreaterThanOrEqual(boxes[i - 1]!.bottom);
  }
  // The question starts on Cancel as any other, and Escape is "no": after the commit that the hub refused, which is why
  // the page asks, no other one goes out, and the file is as it was.
  await expect(dialog.getByRole("button", { name: "Cancel" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  await page.waitForTimeout(300);
  expect((await mock.log()).filter((r) => r.path === `/v1/ns/${NS}/commit`)).toHaveLength(1);
  await expect(page.locator('a[data-slot="file-row"]', { hasText: "hello.txt" })).toContainText("12 B");
}

/**
 * toast(): each toast is added to a polite live region, an error as an alert; it takes no taps but on its one button,
 * and motion can be off.
 */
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
  // Once it has slid in, it stands over a phone's tabs, inside the window, and lets taps through to what is under it.
  await expect.poll(async () => Math.round((await status.boundingBox())!.y + (await status.boundingBox())!.height)).toBe(view.height - 88);
  const box = (await status.boundingBox())!;
  expect(box.x).toBeGreaterThanOrEqual(0);
  expect(box.x + box.width).toBeLessThanOrEqual(view.width);
  expect(Math.abs(box.x + box.width / 2 - view.width / 2)).toBeLessThanOrEqual(2);
  expect(await css(status, "pointer-events")).toBe("none");
  expect(await css(status.getByRole("button", { name: "Undo" }), "pointer-events")).toBe("auto");
  // In the page's own font, whatever sonner's styles set on the list.
  expect(await css(status, "font-family")).toBe(await css(page.locator("body"), "font-family"));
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

/** Undo in a toast does back what was done, with one tap, and the toast goes with it. */
export async function undoInAToast(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, chat(S_MAIN));
  await page.getByRole("button", { name: "Session actions" }).click();
  await page.getByRole("dialog", { name: "Session" }).getByRole("button", { name: "Archive" }).click();
  const toast = page.locator('[data-slot="toast"]').filter({ hasText: "Archived." });
  await toast.getByRole("button", { name: "Undo" }).click();
  await expect(toast).toHaveCount(0);
  await expect.poll(async () => (await mock.log()).filter((r) => r.method === "PATCH").map((r) => r.body)).toEqual([{ archived: true }, { archived: false }]);
  await page.getByRole("button", { name: "Session actions" }).click();
  await expect(page.getByRole("dialog", { name: "Session" }).getByRole("button", { name: "Archive", exact: true })).toBeVisible();
}

/**
 * A sheet plays its way out: for a moment it is still there, on its way, and cannot be used; then it is gone and the
 * focus is back. With less motion it is gone at once.
 */
export async function sheetPlaysItsWayOut(page: Page, mock: MockClient, size: Size): Promise<void> {
  await openSignedIn(page, mock, chat(S_MAIN));
  const { open } = sheetOf(page, size);
  const sheet = page.locator(`[role="dialog"][aria-label="${size === "phone" ? "Session" : "Rename this session"}"]`);
  /**
   * How the sheet left from the key on, and how long that takes. It is looked at when the page changes and not in each frame:
   * a busy machine may draw none of them.
   */
  const leaves = async () => {
    await open();
    await settled(sheet);
    await sheet.evaluate((el) => {
      const seen = { names: [] as string[], ms: 0 };
      (window as unknown as { __out: typeof seen }).__out = seen;
      new MutationObserver(() => {
        if (!el.isConnected || !el.hasAttribute("data-leaving")) return;
        const name = getComputedStyle(el).animationName;
        if (!seen.names.includes(name)) seen.names.push(name);
        for (const move of el.getAnimations()) seen.ms = Math.max(seen.ms, Number(move.effect?.getTiming().duration));
      }).observe(document.body, { attributes: true, childList: true, subtree: true });
    });
    await page.keyboard.press("Escape");
    await expect(sheet).toHaveCount(0);
    await expect(dots(page)).toBeFocused();
    return page.evaluate(() => (window as unknown as { __out: { names: string[]; ms: number } }).__out);
  };
  const moving = await leaves();
  expect(moving.names).toEqual([expect.stringMatching(/out/)]);
  expect(moving.ms).toBeGreaterThanOrEqual(100);
  await page.emulateMedia({ reducedMotion: "reduce" });
  expect(await leaves()).toEqual({ names: [], ms: 0 });
}

/**
 * On a phone a finger pulls a sheet down by its top: it follows the finger, comes back when it is let go early, and
 * goes away past a quarter of its height. Its buttons keep their taps.
 */
export async function sheetFollowsTheFinger(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, chat(S_MAIN));
  await page.getByRole("button", { name: "Session actions" }).click();
  const sheet = page.getByRole("dialog", { name: "Session" });
  await settled(sheet);
  const top = (await sheet.boundingBox())!;
  const head = sheet.locator('[data-slot="modal-header"]');
  /** A finger on the sheet's top that goes down by `by` px in small slow steps; `up` lets go. */
  const pull = async (by: number, up: boolean) => {
    await head.evaluate(
      async (el, [by, up]) => {
        const box = el.getBoundingClientRect();
        const at = { x: box.x + box.width / 2, y: box.y + 8 };
        const send = (type: string, y: number) =>
          el.dispatchEvent(new PointerEvent(type, { bubbles: true, cancelable: true, pointerId: 7, pointerType: "touch", isPrimary: true, clientX: at.x, clientY: y, button: type === "pointermove" ? -1 : 0, buttons: type === "pointerup" ? 0 : 1 }));
        send("pointerdown", at.y);
        for (let i = 1; i <= 10; i++) {
          send("pointermove", at.y + (by * i) / 10);
          await new Promise((r) => setTimeout(r, 20));
        }
        // It stood still before it was let go: no flick.
        await new Promise((r) => setTimeout(r, 60));
        send("pointermove", at.y + by);
        if (up) send("pointerup", at.y + by);
      },
      [by, up] as const,
    );
  };
  await pull(60, false);
  expect(Math.round((await sheet.boundingBox())!.y - top.y)).toBe(60);
  await head.dispatchEvent("pointerup", { pointerId: 7, pointerType: "touch", isPrimary: true, clientY: top.y + 68, bubbles: true });
  await expect.poll(async () => Math.round((await sheet.boundingBox())!.y)).toBe(Math.round(top.y));
  await expect(sheet.getByRole("button", { name: "Rename" })).toBeVisible();
  await pull(Math.ceil(top.height / 4) + 24, true);
  await expect(sheet).toHaveCount(0);
  await expect(page.getByRole("textbox", { name: "Message" })).toBeVisible();
}

/**
 * The main button, the passkey sheet's: the brand's violet with white text in the light and in the dark theme, in
 * the app's size, as a pill.
 */
export async function mainButtonLook(page: Page, mock: MockClient, size: Size): Promise<void> {
  const look = (target: Locator) =>
    target.evaluate((el) => {
      const s = getComputedStyle(el);
      const height = Math.round(el.getBoundingClientRect().height);
      return { background: s.backgroundColor, color: s.color, pill: parseFloat(s.borderTopLeftRadius) >= height / 2, height, weight: s.fontWeight, size: s.fontSize };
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
    const button = await look(page.getByRole("dialog", { name: "Confirm it is you" }).getByRole("button", { name: `Confirm with ${await unlockOf(page)}` }));
    expect(button, scheme).toEqual({ background: VIOLET, color: WHITE, pill: true, height: size === "phone" ? 48 : 44, weight: "600", size: size === "phone" ? "16px" : "15px" });
  }
}

/** Less motion when the system asks for it: a dialog opens at once. */
export async function dialogsOpenWithoutMotion(page: Page, mock: MockClient, size: Size): Promise<void> {
  await openSignedIn(page, mock, chat(S_MAIN));
  const { sheet, open, first } = sheetOf(page, size);
  const duration = (of: Locator) => of.evaluate((el) => parseFloat(getComputedStyle(el).animationDuration));
  await open();
  await expect(sheet).toBeVisible();
  expect(await duration(sheet)).toBeGreaterThan(0.1);
  // Its keys are its own once it has the focus, which is a moment after it shows.
  await expect(first).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(sheet).toHaveCount(0);
  await page.emulateMedia({ reducedMotion: "reduce" });
  await open();
  await expect(sheet).toBeVisible();
  expect(await duration(sheet)).toBeLessThan(0.001);
  if (size === "phone") return;
  // A menu's panel too.
  await expect(first).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(sheet).toHaveCount(0);
  await dots(page).click();
  expect(await duration(sessionMenu(page))).toBeLessThan(0.001);
}

/**
 * A session's menu, its Delete forever: a confirm, and then (without a recent step-up) the passkey sheet. `opener` is what
 * has the focus once both are gone: the row of a phone's sheet, or the dots of a panel, which goes with the question.
 */
async function deleteTheSession(page: Page, mock: MockClient, size: Size): Promise<{ opener: Locator; confirm: Locator; answer: Locator }> {
  await openSignedIn(page, mock, chat(S_MAIN), { stepUp: false });
  await dots(page).click();
  const row = sessionMenu(page).getByRole("button", { name: "Delete forever" });
  await row.focus();
  await page.keyboard.press("Enter");
  const confirm = page.getByRole("alertdialog");
  await settled(confirm);
  return { opener: size === "phone" ? row : dots(page), confirm, answer: confirm.getByRole("button", { name: "Delete forever", exact: true }) };
}

/**
 * A confirm whose answer asks for the passkey: Escape on the passkey sheet gives the focus back to what opened the
 * confirm, though the confirm's button that opened the sheet is gone by then.
 */
export async function focusBackAfterConfirmAndPasskey(page: Page, mock: MockClient, size: Size): Promise<void> {
  const { opener, answer } = await deleteTheSession(page, mock, size);
  await answer.focus();
  await page.keyboard.press("Enter");
  const sheet = page.getByRole("dialog", { name: "Confirm it is you" });
  await settled(sheet);
  await page.keyboard.press("Escape");
  await expect(sheet).toHaveCount(0);
  await expect(opener).toBeFocused();
  expect((await mock.log()).some((r) => r.method === "DELETE")).toBe(false);
}

/**
 * The keys that move the focus (Option+Tab in Safari, which moves to buttons and links) go round inside a dialog: a
 * confirm opens on Cancel, its last button, and the next stop is its first answer, not the page behind; a sheet keeps
 * the focus the same way.
 */
export async function tabStaysInDialogs(page: Page, mock: MockClient, browserName: string): Promise<void> {
  const key = tabKey(browserName);
  const { confirm, answer } = await deleteTheSession(page, mock, "phone");
  const cancel = confirm.getByRole("button", { name: "Cancel" });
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
  const unlock = `Confirm with ${await unlockOf(page)}`;
  expect(stops).toEqual([unlock, "Cancel", "Close", unlock, "Cancel", "Close"]);
}

/**
 * With less motion a busy button's spinner stands still. It is the button behind the passkey sheet: the row of a phone's
 * menu, or, where a menu goes with its question, the one that makes a folder in a protected place.
 */
export async function spinnerStandsStill(page: Page, mock: MockClient, size: Size): Promise<void> {
  await page.emulateMedia({ reducedMotion: "reduce" });
  if (size === "phone") await (await deleteTheSession(page, mock, size)).answer.click();
  else {
    await openSignedIn(page, mock, `/#/files/${NS}?path=.claude`, { stepUp: false });
    await page.getByRole("button", { name: "Folder actions" }).click();
    await page.getByRole("button", { name: "New folder" }).click();
    const sheet = page.getByRole("dialog", { name: "New folder" });
    await sheet.getByLabel("Name").fill("hooks");
    await sheet.getByRole("button", { name: "Create" }).click();
  }
  await settled(page.getByRole("dialog", { name: "Confirm it is you" }));
  // Behind the sheet, so hidden from the accessibility tree: found by its look.
  const spinner = page.locator('.spinner[aria-label="Working"]');
  await expect(spinner).toHaveCount(1);
  expect(await spinner.evaluate((el) => [getComputedStyle(el).animationName, el.getAnimations().length])).toEqual(["none", 0]);
  await page.emulateMedia({ reducedMotion: "no-preference" });
  expect(await spinner.evaluate((el) => getComputedStyle(el).animationName)).toBe("spin");
}
