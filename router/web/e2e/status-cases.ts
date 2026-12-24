import { join } from "node:path";
import type { Locator, Page } from "@playwright/test";
import { confirmStepUp, expect, leaveApp, openSignedIn, type MockClient } from "./fixtures.ts";
import { contrast, dotsEndTheirLine, edgeContrast, linesOf, settled, tabKey } from "./kit-cases.ts";
import { NS } from "./mock/ids.ts";

// The Status place and everything under More (src/ui/status, src/ui/more), in cases that hold at phone size and at
// laptop size: status.look.spec.ts runs them at 390x844 in both phone browsers, status.laptop.spec.ts at 1440x900 and
// on a tablet, 820x1180.

export interface Size {
  width: number;
  height: number;
}
export const PHONE: Size = { width: 390, height: 844 };
export const TABLET: Size = { width: 820, height: 1180 };
export const LAPTOP: Size = { width: 1440, height: 900 };

/** Where the pictures of the redone screens go; unset, their test is skipped (as in shell-cases.ts). */
export const SHOTS_DIR = process.env.LF_SHOTS_DIR ?? "";
/** `LF_SHOTS_ONLY=status,settings` takes only the scenes whose names start so; `LF_SHOTS_WIDTHS=390,1440` only those widths. */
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

/**
 * The files opened in another app, as the Files screen records them in the browser (src/files/records.ts): the list
 * under More shows them. The page keeps them from one test to the next, so a test sets all of them: none, or these.
 */
export async function openedInAnotherApp(page: Page, paths: string[]): Promise<void> {
  await page.evaluate(
    ({ ns, paths }) =>
      new Promise<void>((resolve, reject) => {
        const req = indexedDB.open("lunafold", 1);
        req.onupgradeneeded = () => {
          for (const name of ["drafts", "openInApp", "shares"]) if (!req.result.objectStoreNames.contains(name)) req.result.createObjectStore(name);
        };
        req.onerror = () => reject(req.error);
        req.onsuccess = () => {
          const tx = req.result.transaction("openInApp", "readwrite");
          const store = tx.objectStore("openInApp");
          store.clear();
          paths.forEach((path, i) =>
            store.put({ namespace: ns, path, version: 42 + i, contentId: "", name: path.split("/").pop(), openedAt: Date.now() - (3 + i) * 3_600_000, lockId: null }, `${ns}\u0000${path}`),
          );
          tx.oncomplete = () => {
            req.result.close();
            resolve();
          };
          tx.onerror = () => reject(tx.error);
        };
      }),
    { ns: NS, paths },
  );
}

export interface StatusOverlay {
  /** Fields laid over the router's machine; null lets the router's own through again. */
  machine(fields: Record<string, unknown> | null): void;
  /** The warnings shown instead of the router's, or made from them; null shows the router's again. */
  warnings(list: unknown[] | ((router: unknown[]) => unknown[]) | null): void;
}

/**
 * Machine states and warnings the mock router has no route to: what the page reads and what it is pushed is changed
 * on the way, `GET /v1/status` and the `status.changed` frames alike. Call it before the page opens.
 */
export async function statusOverlay(page: Page): Promise<StatusOverlay> {
  let machine: Record<string, unknown> | null = null;
  let warnings: unknown[] | ((router: unknown[]) => unknown[]) | null = null;
  type Status = { machine: Record<string, unknown>; warnings: unknown[] };
  const patch = (status: Status): Status => ({
    ...status,
    machine: machine ? { ...status.machine, ...machine } : status.machine,
    warnings: typeof warnings === "function" ? warnings(status.warnings) : (warnings ?? status.warnings),
  });
  await page.route("**/v1/status", async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: patch((await res.json()) as Status) });
  });
  await page.routeWebSocket(/\/v1\/ws\/view/, (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((m) => server.send(m));
    server.onMessage((m) => {
      if (typeof m !== "string") return ws.send(m);
      const msg = JSON.parse(m) as { type?: string; status?: Status };
      ws.send(msg.type === "status.changed" && msg.status ? JSON.stringify({ ...msg, status: patch(msg.status) }) : m);
    });
  });
  return { machine: (m) => void (machine = m), warnings: (w) => void (warnings = w) };
}

/** The warning `cleanup_failing` as the router raises it (router/src/control/maintenance.ts, D-336). */
export function cleanupFailing(now: number): Record<string, unknown> {
  const error = "R2 list objects: 503 Service Unavailable";
  return {
    code: "cleanup_failing",
    message: `The router's cleanup keeps failing while removing unused data: ${error}`,
    details: { part: "gc", failures: 4, since: now - 7_200_000, retryAt: now + 480_000, error },
    deviceId: null,
  };
}

// What every redone screen of the two places must hold.

const screenOf = (page: Page, slot: string) => page.locator(`[data-slot="${slot}"]`);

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

/** The screen is drawn with the new components, outside the old screens' wrapper, under its own top bar. */
async function newLook(page: Page, screen: Locator, title: string): Promise<void> {
  await expect(screen.locator('[data-slot="screen-header"] h1')).toHaveText(title);
  expect(await screen.evaluate((el) => el.closest(".lf-legacy") === null)).toBe(true);
  await noSidewaysScroll(page);
}

/** Every button and link has a name, the ones that show only an icon too. */
async function named(scope: Locator): Promise<void> {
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
 * The keyboard reaches every control in `scope`, in order, and each shows a focus ring while it has the focus: its
 * box shadow or outline differs from the one it has without the focus. A group of radio buttons is one stop.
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
      return targets
        .map((t) => {
          const s = getComputedStyle(t);
          // An outline whose style is none draws nothing, whatever its width says.
          const outline = s.outlineStyle === "none" || parseFloat(s.outlineWidth) === 0 ? "no outline" : `${s.outlineStyle} ${s.outlineWidth} ${s.outlineColor}`;
          return `${s.boxShadow} | ${outline}`;
        })
        .join(" / ");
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

// The cases.

/**
 * The status screen in the new look at the window's width: one column on a phone, two where the screen is 768 px wide
 * or more; the machine card as the one entry of the place where the machines go; named controls, readable text, every
 * control reachable with the keyboard. The sizes sheet opens from the keyboard and gives the focus back.
 */
export async function statusScreen(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await openSignedIn(page, mock, "/#/status");
  const screen = screenOf(page, "status-screen");
  const card = screen.getByRole("region", { name: "Cloud machine" });
  await expect(card).toContainText("Running");
  await newLook(page, screen, "Status");
  await expect(screen.locator('[data-slot="machine-list"] > [data-slot="machine-card"]')).toHaveCount(1);
  const where = (await screen.getByRole("region", { name: "Where new sessions start" }).boundingBox())!;
  const counts = (await screen.getByRole("region", { name: "Sessions", exact: true }).boundingBox())!;
  const machine = (await card.boundingBox())!;
  if ((await screen.evaluate((el) => el.getBoundingClientRect().width)) >= 768) {
    // The counts and the storage beside the mode and the machine.
    expect(counts.x).toBeGreaterThan(where.x + where.width);
    expect(Math.abs(counts.y - where.y)).toBeLessThanOrEqual(1);
  } else {
    // One column: the machine under the mode, the counts under the machine, all as wide as the column.
    expect(machine.y).toBeGreaterThan(where.y + where.height);
    expect(counts.y).toBeGreaterThan(machine.y + machine.height);
    expect(Math.round(counts.width)).toBe(Math.round(where.width));
  }
  await named(screen);
  await readable(page, screen, "status");
  await keyboardReachesAll(page, screen, browserName);

  const change = card.getByRole("button", { name: "Change size" });
  await change.focus();
  await page.keyboard.press("Enter");
  const sheet = page.getByRole("dialog", { name: "Machine size" });
  await settled(sheet);
  await expect(sheet.getByRole("radio")).toHaveCount(3);
  await expect(sheet.getByRole("radio", { name: /\bcurrent\b/ })).toBeChecked();
  await named(sheet);
  await readable(page, sheet, "sizes");
  await keyboardReachesAll(page, sheet, browserName);
  await page.keyboard.press("Escape");
  await expect(sheet).toHaveCount(0);
  await expect(change).toBeFocused();
  await noSidewaysScroll(page);
}

/** A cleanup that keeps failing shows in the warnings like the others: its message with the reason, then when it began and when it tries again. */
export async function cleanupWarning(page: Page, mock: MockClient): Promise<void> {
  const overlay = await statusOverlay(page);
  const warning = cleanupFailing(Date.now());
  overlay.warnings([warning]);
  await openSignedIn(page, mock, "/#/status");
  const item = page.locator('[data-slot="status-warnings"] [data-slot="warning"]');
  await expect(item).toHaveCount(1);
  await expect(item).toContainText(String(warning.message));
  await expect(item).toContainText("cleanup_failing · 4 failures in a row, the first 2 h ago · next try in 8 min");
  await noSidewaysScroll(page);
  await readable(page, item, "warning");
}

/**
 * A lower "Keep file history" (config.md §6, D-334). The router refuses it with what would go; the question names the
 * two values, the numbers and the day, starts on the answer that keeps, and Escape keeps. Only "Delete older history"
 * sends the same request again, with the confirmation.
 */
/** A field the keyboard reaches at the foot of a phone's screen scrolls fully into view, clear of the tab bar. */
export async function fieldsClearOfTheTabBar(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await openSignedIn(page, mock, "/#/more/settings");
  await page.getByLabel("Machine run time").focus();
  await page.keyboard.press(tabKey(browserName));
  const spend = page.getByLabel("API spend");
  await expect(spend).toBeFocused();
  const bar = (await page.locator('[data-slot="bottom-tabs"]').boundingBox())!;
  // Safari scrolls to a field with an animation: asked until it stands.
  await expect.poll(async () => Math.round((await spend.boundingBox())!.y + (await spend.boundingBox())!.height) <= Math.round(bar.y)).toBe(true);
}

/** The history question keeps the keys that move the focus inside it, Option+Tab in Safari too, round both buttons. */
export async function historyQuestionKeys(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await openSignedIn(page, mock, "/#/more/settings", { stepUp: true });
  const history = page.getByLabel("Keep file history");
  await history.fill("1");
  await page.getByRole("button", { name: "Save" }).click();
  const dialog = page.getByRole("alertdialog", { name: "Keep file history for 1 day instead of 30?" });
  await settled(dialog);
  const keep = dialog.getByRole("button", { name: "Keep 30 days" });
  const remove = dialog.getByRole("button", { name: "Delete older history" });
  await expect(keep).toBeFocused();
  await page.keyboard.press(tabKey(browserName));
  await expect(remove).toBeFocused();
  await page.keyboard.press(tabKey(browserName));
  await expect(keep).toBeFocused();
  await page.keyboard.press(`Shift+${tabKey(browserName)}`);
  await expect(remove).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  await expect(history).toBeFocused();
}

export async function historyQuestion(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await openSignedIn(page, mock, "/#/more/settings");
  const history = page.getByLabel("Keep file history");
  await expect(history).toHaveValue("30");
  const save = page.getByRole("button", { name: "Save" });
  const patches = async () => (await mock.log()).filter((r) => r.method === "PATCH" && r.path === "/v1/settings").map((r) => [r.query, r.body]);

  await history.fill("1");
  const refused = page.waitForResponse((r) => r.url().includes("/v1/settings") && r.request().method() === "PATCH");
  await save.click();
  await confirmStepUp(page);
  const details = ((await (await refused).json()) as { error: { details: { cutoffAt: number; versions: number; deletedPaths: number } } }).error.details;
  expect(details.versions).toBeGreaterThan(0);
  const day = await page.evaluate((at) => new Date(at).toLocaleDateString(undefined, { year: "numeric", month: "long", day: "numeric" }), details.cutoffAt);
  const dialog = page.getByRole("alertdialog", { name: "Keep file history for 1 day instead of 30?" });
  // It opens with the motion of the app's other questions.
  expect(parseFloat(await dialog.evaluate((el) => getComputedStyle(el).animationDuration))).toBeGreaterThan(0.1);
  await settled(dialog);
  const plural = (n: number, one: string, many: string) => `${n.toLocaleString("en-US")} ${n === 1 ? one : many}`;
  const deleted = details.deletedPaths > 0 ? ` and ${plural(details.deletedPaths, "item", "items")} in Recently deleted` : "";
  const said = `History from before ${day} is deleted for good within the hour: ${plural(details.versions, "earlier version", "earlier versions")}${deleted}.`;
  // A number and its noun are joined by a no-break space.
  const escaped = (text: string) => text.replace(/[.*+?^${}()|[\]\\]/g, "\\$&").replace(/ /g, "\\s");
  await expect(dialog).toHaveAccessibleDescription(new RegExp(`^${escaped(said)}\\s*${escaped("This cannot be undone: raising the value later brings nothing back.")}$`));
  await expect(dialog.getByRole("button")).toHaveText(["Delete older history", "Keep 30 days"]);
  await expect(dialog.getByRole("button", { name: "Keep 30 days" })).toBeFocused();
  await named(dialog);
  await readable(page, dialog, "history question");
  await keyboardReachesAll(page, dialog, browserName);
  await noSidewaysScroll(page);
  // A click beside it is no answer; Escape keeps: the field shows the stored value again and has the focus.
  await page.mouse.click(4, 4);
  await page.waitForTimeout(300);
  await expect(dialog).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(dialog).toHaveCount(0);
  await expect(history).toHaveValue("30");
  await expect(history).toBeFocused();
  await expect(page.getByText("Your router did not accept this value.")).toHaveCount(0);
  expect(await patches()).toEqual([["", { historyRetentionDays: 1 }]]);

  // Asked again, the owner deletes: the same request once more, confirmed. This time the system asks for less motion,
  // and the question opens at once.
  await page.emulateMedia({ reducedMotion: "reduce" });
  await history.fill("1");
  await save.click();
  await expect(dialog).toBeVisible();
  expect(parseFloat(await dialog.evaluate((el) => getComputedStyle(el).animationDuration))).toBeLessThan(0.001);
  await page.emulateMedia({ reducedMotion: "no-preference" });
  await dialog.getByRole("button", { name: "Delete older history" }).click();
  await expect(page.getByRole("status").filter({ hasText: "Settings saved." })).toBeVisible();
  await expect(dialog).toHaveCount(0);
  expect(await patches()).toEqual([
    ["", { historyRetentionDays: 1 }],
    ["", { historyRetentionDays: 1 }],
    ["?confirmHistoryRetentionDays=1", { historyRetentionDays: 1 }],
  ]);
  await page.reload();
  await expect(page.getByLabel("Keep file history")).toHaveValue("1");
}

/** The screens under More: route, `data-slot` and title. */
export const MORE_SCREENS: ReadonlyArray<{ route: string; slot: string; title: string; ready: (screen: Locator) => Locator }> = [
  { route: "/#/more", slot: "more-screen", title: "More", ready: (s) => s.getByRole("button", { name: "Sign out" }) },
  { route: "/#/more/settings", slot: "settings-screen", title: "Settings", ready: (s) => s.getByLabel("Recent sessions") },
  { route: "/#/more/app-passwords", slot: "app-passwords-screen", title: "App passwords", ready: (s) => s.locator('[data-slot="list-row"]').first() },
  { route: "/#/more/opened", slot: "opened-screen", title: "Opened in other apps", ready: (s) => s.locator('[data-slot="hint"], [data-slot="list"]').first() },
  { route: "/#/more/devices", slot: "devices-screen", title: "Devices", ready: (s) => s.locator('[data-slot="list-row"]').first() },
  { route: "/#/more/passkeys", slot: "passkeys-screen", title: "Passkeys", ready: (s) => s.locator('[data-slot="list-row"]').first() },
  { route: "/#/more/web-sessions", slot: "web-sessions-screen", title: "Signed-in browsers", ready: (s) => s.locator('[data-slot="list-row"]').first() },
];

/**
 * A screen under More in the new look at the window's width. On a phone the More screen is the menu, and each screen
 * has a back arrow to it; where the screen is 672 px wide or more a rail beside the screen names the open one.
 */
export async function moreScreen(page: Page, mock: MockClient, which: (typeof MORE_SCREENS)[number], browserName: string): Promise<void> {
  await openSignedIn(page, mock, which.route);
  const screen = screenOf(page, which.slot);
  await expect(which.ready(screen)).toBeVisible();
  await newLook(page, screen, which.title);
  const rail = screen.getByRole("navigation", { name: "More" }).and(screen.locator('[data-slot="more-rail"]'));
  const menu = screen.locator('[data-slot="more-menu"]');
  const back = screen.locator('[data-slot="screen-header"]').getByRole("link", { name: "Back" });
  if ((await screen.evaluate((el) => el.getBoundingClientRect().width)) >= 672) {
    await expect(rail).toBeVisible();
    await expect(rail.getByRole("link")).toHaveText(["Settings", "Connect a file app", "Opened in other apps", "Devices", "Passkeys", "Signed-in browsers"]);
    await expect(rail.locator('[aria-current="page"]')).toHaveCount(which.slot === "more-screen" ? 0 : 1);
    await expect(menu).toBeHidden();
    await expect(back).toBeHidden();
  } else {
    await expect(rail).toBeHidden();
    if (which.slot === "more-screen") await expect(menu.getByRole("link")).toHaveCount(6);
    else await expect(back).toHaveAttribute("href", "#/more");
  }
  await named(screen);
  await readable(page, screen, which.title);
  await keyboardReachesAll(page, screen, browserName);
}

/**
 * The sheets of the screens under More, opened from the keyboard: named controls, readable text, every control
 * reachable, and Escape gives the focus back to the button that opened them. Last the app password shown once.
 */
export async function moreSheets(page: Page, mock: MockClient, browserName: string): Promise<void> {
  const check = async (opener: Locator, name: string) => {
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
  };
  const rows = page.locator('[data-slot="list-row"]');
  await openSignedIn(page, mock, "/#/more/devices");
  await check(rows.filter({ hasText: "Studio MacBook" }).getByRole("button", { name: "Rename" }), "Rename device");
  await page.goto("/#/more/passkeys");
  await check(rows.first().getByRole("button", { name: "Rename" }), "Rename passkey");
  await check(page.getByRole("button", { name: "Add a passkey" }), "Add a passkey");
  await page.goto("/#/more/app-passwords");
  await expect(rows).toHaveCount(1);
  await check(page.getByRole("button", { name: "Create app password" }), "New app password");
  await page.getByRole("button", { name: "Create app password" }).click();
  await page.getByRole("dialog", { name: "New app password" }).getByPlaceholder("iPhone Owlfiles").fill("Tablet");
  await page.getByRole("dialog", { name: "New app password" }).getByRole("button", { name: "Create" }).click();
  await confirmStepUp(page);
  const shown = page.getByRole("dialog", { name: "Connect a file app" });
  await settled(shown);
  await named(shown);
  await readable(page, shown, "app password shown once");
  await keyboardReachesAll(page, shown, browserName);
  await noSidewaysScroll(page);
  await shown.getByRole("button", { name: "Done" }).click();
  await expect(shown).toHaveCount(0);
}

// Round 4 of the new look: the units of the settings, the words of the top bar's actions, the presence chips, the
// dates and an empty list.

const css = (target: Locator, property: string) => target.evaluate((el, p) => getComputedStyle(el).getPropertyValue(p), property);

/**
 * Each number of the settings shows its unit inside its box, at the right, clear of the number. A phone's box is as wide
 * as its card; from 640 px a box is as wide as a number needs. The units read at 4.5 to 1 on the box, light and dark.
 */
export async function settingsUnits(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/more/settings");
  const history = page.getByLabel("Keep file history");
  await expect(history).toHaveValue("30");
  const units = page.locator('[data-slot="settings-screen"] [data-slot="field-unit"]');
  await expect(units).toHaveText(["days", "minutes", "minutes", "minutes", "USD", "days", "files", "%", "seconds", "GiB"]);
  // For the eye only: the hint under the box says the unit to a screen reader.
  await expect(units.first()).toHaveAttribute("aria-hidden", "true");
  const box = (await history.boundingBox())!;
  const unit = (await units.nth(5).boundingBox())!;
  expect(unit.x).toBeGreaterThan(box.x + box.width / 2);
  expect(unit.x + unit.width).toBeLessThanOrEqual(box.x + box.width);
  expect(unit.y).toBeGreaterThanOrEqual(box.y);
  expect(unit.y + unit.height).toBeLessThanOrEqual(box.y + box.height);
  // The number is clear of the unit: the box keeps room for it at its right.
  expect(parseFloat(await css(history, "padding-right"))).toBeGreaterThan(unit.width);
  const card = (await page.locator('[data-slot="card"]').filter({ has: history }).boundingBox())!;
  if (page.viewportSize()!.width >= 640) expect(box.width).toBeLessThanOrEqual(193);
  else expect(box.width).toBeGreaterThan(card.width - 40);
  // Each unit on its box's own fill, over what is behind the box.
  const ratios = () =>
    units.evaluateAll((els) =>
      els.map((el) => {
        const ctx = Object.assign(document.createElement("canvas"), { width: 1, height: 1 }).getContext("2d", { willReadFrequently: true })!;
        const paint = (color: string): number[] => {
          ctx.fillStyle = color;
          ctx.fillRect(0, 0, 1, 1);
          return [...ctx.getImageData(0, 0, 1, 1).data].slice(0, 3);
        };
        const input = el.parentElement!.querySelector("input")!;
        const layers: string[] = [];
        for (let n: Element | null = input; n; n = n.parentElement) layers.unshift(getComputedStyle(n).backgroundColor);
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
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await expect.poll(async () => Math.min(...(await ratios())), { message: `units, ${scheme}` }).toBeGreaterThanOrEqual(4.5);
  }
}

/**
 * The top bar's actions of a folder, Passkeys and App passwords: from 768 px the icon and the word, on a phone the icon
 * alone in a square of 44 px, as large as the back arrow. The name stays the same at every width. App passwords' is
 * the icon alone at every width: the card's "Create app password" says the same in words. From 768 px an action ends
 * where the page's cards end.
 */
export async function headerActionWords(page: Page, mock: MockClient): Promise<void> {
  await mock.signIn(page.context());
  const wide = page.viewportSize()!.width >= 768;
  for (const [route, name, word, cards] of [
    [`/#/files/${NS}?path=docs`, "Upload files", "Upload", '[data-slot="file-rows"]'],
    ["/#/more/passkeys", "Add a passkey", "Add a passkey", '[data-slot="list"]'],
    ["/#/more/app-passwords", "New app password", null, '[data-slot="card"]'],
  ] as const) {
    await page.emulateMedia({ colorScheme: "light" });
    await leaveApp(page);
    await page.goto(route);
    const header = page.locator('[data-slot="screen-header"]');
    const button = header.getByRole("button", { name, exact: true });
    await expect(button).toBeVisible();
    await expect(page.locator(cards).first()).toBeVisible();
    const box = (await button.boundingBox())!;
    if (word === null) {
      // No second name for the action the card names: the icon alone, in a square or a circle.
      await expect(button).toHaveText("");
      expect(Math.round(box.width), name).toBe(Math.round(box.height));
      await expect(page.getByRole("button", { name: "Create app password" })).toBeVisible();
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
}

/** A sleeping laptop and an offline machine are no trouble: their chips are grey, an online one green; "not seen yet". */
export async function presenceChips(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/more/devices");
  const rows = page.locator('[data-slot="list-row"]');
  const laptop = rows.filter({ hasText: "Studio MacBook" }).locator('[data-slot="badge"]');
  const machine = rows.filter({ hasText: "cloud" }).locator('[data-slot="badge"]');
  await expect(laptop).toHaveText("sleeping");
  await expect(laptop).toHaveAttribute("data-tone", "muted");
  await expect(machine).toHaveText("offline");
  await expect(machine).toHaveAttribute("data-tone", "muted");
  await expect(rows.filter({ hasText: "cloud" })).toContainText("not seen yet");
  await expect(page.getByText("seen never")).toHaveCount(0);
  await readable(page, page.locator('[data-slot="devices-screen"] [data-slot="list"]'), "devices");
  await mock.patchDevice("laptop", { presence: "online" });
  await page.reload();
  await expect(laptop).toHaveText("online");
  await expect(laptop).toHaveAttribute("data-tone", "green");
}

/**
 * A date with its time under More: no seconds, and its time and AM or PM on one line, the narrow phone's too, with the
 * "at" Safari says before the time. A middle dot between the parts of a line ends a line, never starts one. On a
 * phone a row's button stands on a line of its own under the text.
 */
export async function datesKeepTheirTime(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/more/web-sessions");
  const list = page.locator('[data-slot="web-sessions-screen"] [data-slot="list"]');
  await expect(list.locator('[data-slot="list-row"]').first()).toBeVisible();
  await expect(list).not.toContainText(/\d:\d\d:\d\d/);
  // Each time on the screen: the lines its text stands on.
  const lines = await list.evaluate((root) => {
    const out: number[] = [];
    const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
    for (let t = walker.nextNode(); t; t = walker.nextNode()) {
      for (const m of t.textContent!.matchAll(/\d{1,2}:\d\d\s*[AP]M/g)) {
        const range = document.createRange();
        range.setStart(t, m.index);
        range.setEnd(t, m.index + m[0].length);
        out.push(new Set([...range.getClientRects()].map((r) => Math.round(r.top))).size);
      }
    }
    return out;
  });
  expect(lines.length).toBeGreaterThanOrEqual(2);
  expect(lines).toEqual(lines.map(() => 1));
  const withAt = await linesOf(list, /(?:at\s)?\d{1,2}:\d\d\s*[AP]M/g);
  expect(withAt).toEqual(withAt.map(() => 1));
  const dots = await dotsEndTheirLine(list);
  expect(dots.length).toBeGreaterThanOrEqual(2);
  expect(dots).toEqual(dots.map(() => true));
  // A short part of the line, "active just now" or "used 4 d ago", is not cut in two either.
  const when = /(?:used|active)(?:\s(?:\d+|just|now|d|h|min|ago|never))+/g;
  const active = await linesOf(list, when);
  if (page.viewportSize()!.width < 512) {
    const row = list.locator('[data-slot="list-row"]').first();
    const meta = (await row.locator('[data-slot="list-row-meta"]').boundingBox())!;
    const button = (await row.getByRole("button", { name: "Sign out" }).boundingBox())!;
    expect(button.y).toBeGreaterThanOrEqual(meta.y + meta.height);
  }
  await page.goto("/#/more/passkeys");
  const passkeys = page.locator('[data-slot="passkeys-screen"] [data-slot="list"]');
  await expect(passkeys.locator('[data-slot="list-row"]').first()).toBeVisible();
  const passkeyDots = await dotsEndTheirLine(passkeys);
  expect(passkeyDots.length).toBeGreaterThanOrEqual(2);
  expect(passkeyDots).toEqual(passkeyDots.map(() => true));
  const parts = [...active, ...(await linesOf(passkeys, when))];
  expect(parts.length).toBeGreaterThanOrEqual(2);
  expect(parts).toEqual(parts.map(() => 1));
}

/** An empty list under More says so in a dashed frame with an icon over the words, which read at 4.5 to 1. */
export async function emptyListFramed(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/more/opened");
  await openedInAnotherApp(page, []);
  await page.reload();
  const hint = page.locator('[data-slot="opened-screen"] [data-slot="hint"]');
  await expect(hint).toHaveText("Files you open in another app show up here until you replace them.");
  expect(await css(hint, "border-top-style")).toBe("dashed");
  await expect(hint.locator('[aria-hidden="true"] svg')).toHaveCount(1);
  await readable(page, hint, "the empty list's note");
  // The frame shows on the night background too, not only on the light one.
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await expect.poll(async () => Math.min(...(await edgeContrast(hint))), { message: `the frame's edge, ${scheme}` }).toBeGreaterThanOrEqual(1.4);
  }
}

/** Where the rail shows, the keyboard moves between the screens of More and stays on the rail's link it used. */
export async function railKeepsTheFocus(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/more/settings");
  const rail = page.locator('[data-slot="more-rail"]');
  await expect(rail).toBeVisible();
  await rail.getByRole("link", { name: "Devices" }).focus();
  await page.keyboard.press("Enter");
  await expect(page.locator('[data-slot="devices-screen"] [data-slot="list-row"]').first()).toBeVisible();
  const devices = page.locator('[data-slot="more-rail"]').getByRole("link", { name: "Devices" });
  await expect(devices).toHaveAttribute("aria-current", "page");
  await expect(devices).toBeFocused();
}

export { expect, openSignedIn, type MockClient };
