import { join } from "node:path";
import type { Locator, Page } from "@playwright/test";
import { confirmStepUp, expect, idOf, leaveApp, openSignedIn, signInButton, signOut, unlock, type MockClient } from "./fixtures.ts";
import { settled, tabKey } from "./kit-cases.ts";
import { css, keyboardReachesAll, named, newLook, noSidewaysScroll, readable, sheetFromTheKeyboard, shot, SHOTS_DIR, type Size } from "./look.ts";
import { SECOND_COMPUTER } from "./mock/home.ts";

// Machines (src/ui/machines): the list of computers and servers, a machine's page, the hub with its numbers and the
// daily limits, in cases that hold at phone size and at laptop size: machines.spec.ts runs them at 390x844 in both phone
// browsers, machines.laptop.spec.ts at 1440x900 and on a tablet, 820x1180.

export const HUB = "/#/machines/hub";
/** The two machines of the seed: "Studio MacBook" and "cloud". */
export const COMPUTER = "dev_01m2h6rpe8nq3q1hhw4qwhkr9d";
export const SERVER = "dev_01m3f0e8y8fyaaajtar921sh8d";

const list = (page: Page) => page.locator('[data-slot="machines-screen"]');
/** A row of the list by its name: a region of the page under it. The hub has one too. */
export const machineRow = (page: Page, name: string) => list(page).getByRole("region", { name, exact: true });
/** The row of the seed's server. */
export const serverRow = (page: Page) => machineRow(page, "cloud");
/** What a row of the list says of its machine now. */
export const lineOf = (row: Locator) => row.locator('[data-slot="row-line"]');
/** The list's word for a machine that is there and works on nothing. Without sessions of our own it is the first screen's (D-1066). */
export const on = (mock: MockClient): string => (mock.ourSessions ? "Ready" : "On");
/**
 * What that row says while the server is on: "Fix the sync debounce" asks there, "Upgrade the dependencies" stopped there,
 * and "Add the WebDAV lock tests" waits there for what the computer still has of it. Without sessions of our own its
 * connection says it (D-1066), and the seed's server has never connected.
 */
export const serverSays = (mock: MockClient): string => (mock.ourSessions ? "3 sessions, 3 need you" : "Not connected");
export const limitsRow = (page: Page) => page.locator('[data-slot="limits-row"]');
/** What the row says of the limits: the whole of it. */
const limitsLine = (page: Page) => limitsRow(page).locator('[data-slot="row-line"]');
/** What is changed on the hub's page or in a sheet is saved with this button. */
export const save = (page: Page) => page.getByRole("button", { name: "Save", exact: true });

const settingsPatches = async (mock: MockClient) => (await mock.log()).filter((r) => r.method === "PATCH" && r.path === "/v1/settings").map((r) => [r.query, r.body]);

type Status = Record<string, unknown> & { machine: Record<string, unknown>; machines?: Array<Record<string, unknown>>; warnings: unknown[] };

export interface StatusOverlay {
  /** Fields laid over the router's machine; null lets the router's own through again. */
  machine(fields: Record<string, unknown> | null): void;
  /** The warnings shown instead of the router's, or made from them; null shows the router's again. */
  warnings(list: unknown[] | ((router: unknown[]) => unknown[]) | null): void;
  /** What a newer hub says of itself, laid over the status: `connects`, `storage`, one more device. */
  hub(fields: ((router: Status) => Record<string, unknown>) | null): void;
}

/**
 * Machine states, warnings and fields the mock router has no route to: what the page reads and what it is pushed is
 * changed on the way, `GET /v1/status` and the `status.changed` frames alike. Call it before the page opens.
 */
export async function statusOverlay(page: Page): Promise<StatusOverlay> {
  let machine: Record<string, unknown> | null = null;
  let warnings: unknown[] | ((router: unknown[]) => unknown[]) | null = null;
  let hub: ((router: Status) => Record<string, unknown>) | null = null;
  const patch = ({ machines, ...status }: Status): Status => ({
    ...status,
    machine: machine ? { ...status.machine, ...machine } : status.machine,
    // The same server in the hub's list, while it is one of the owner's own.
    ...(machines && (!machine || (machine.provider ?? "own") === "own") && machine?.deviceId !== null && { machines: machines.map((m) => (m.deviceId === status.machine.deviceId ? { ...m, ...machine } : m)) }),
    warnings: typeof warnings === "function" ? warnings(status.warnings) : (warnings ?? status.warnings),
    ...hub?.(status),
  });
  await page.route("**/v1/status", async (route) => {
    try {
      const res = await route.fetch();
      await route.fulfill({ response: res, json: patch((await res.json()) as Status) });
    } catch {
      // The page was left while the answer was on its way (a picture of a hub that does not answer).
    }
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
  return { machine: (m) => void (machine = m), warnings: (w) => void (warnings = w), hub: (h) => void (hub = h) };
}

const IPHONE = "Mozilla/5.0 (iPhone; CPU iPhone OS 27_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/27.0 Mobile/15E148 Safari/604.1";
const MAC = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/27.0 Safari/605.1.15";

/**
 * For a picture: signed in on an iPhone at a phone's width and on a Mac at any other, so that the unlock has its name there
 * and the hub knows this browser. Chromium only.
 */
export async function signInOn(page: Page, size: Size): Promise<void> {
  const userAgent = size.width < 768 ? IPHONE : MAC;
  const cdp = await page.context().newCDPSession(page);
  await cdp.send("Emulation.setUserAgentOverride", { userAgent });
  const { name, value } = (await (await page.request.post("/__mock/login", { data: { stepUp: true }, headers: { "User-Agent": userAgent } })).json()) as { name: string; value: string };
  await page.context().addCookies([{ name, value, url: new URL(page.url()).origin, httpOnly: true, sameSite: "Strict" }]);
}

/** A picture with what goes on in it: the gold line stands still in the others. */
export async function liveShot(page: Page, name: string): Promise<void> {
  await page.mouse.move(1, 1);
  await page.waitForTimeout(1100);
  await page.screenshot({ path: join(SHOTS_DIR, `${name}.png`) });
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

/**
 * Machines at the window's width: one list, the computers first, each with what it does now, then the hub and the daily
 * limits, all under each other in one column in the middle of the screen. No machine has a word for its normal state. The
 * controls are named, the text is readable, and the keyboard reaches all of it.
 */
export async function machinesScreen(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await openSignedIn(page, mock, "/#/machines");
  const screen = list(page);
  await expect(lineOf(serverRow(page))).toHaveText(serverSays(mock));
  await newLook(page, screen, "Machines");
  await expect(screen.getByRole("heading", { level: 2 })).toHaveText(["Studio MacBook", "cloud", "Your hub", ...(mock.ourSessions ? ["Daily limits"] : [])]);
  await expect(screen.locator('[data-slot="machine-row"]')).toHaveCount(2);
  await expect(machineRow(page, "Your hub")).toContainText("MB of 9 GB");
  if (mock.ourSessions) {
    await expect(limitsLine(page)).toHaveText("$25 of API spend");
    // Whole, at a phone's width too: a limit is not cut.
    expect(await limitsLine(page).evaluate((el) => (el.firstElementChild ?? el).scrollWidth - (el.firstElementChild ?? el).clientWidth)).toBeLessThanOrEqual(0);
  }
  await expect(screen.getByText("Online")).toHaveCount(0);
  await expect(screen.locator('[data-slot="badge"]')).toHaveCount(0);
  // Today's hub takes on no machine after it was set up: the page offers nothing that it could not do.
  await expect(screen.getByText("Connect a machine")).toHaveCount(0);

  const rows = await screen.locator('[data-slot="machine-row"], [data-slot="hub-row"], [data-slot="limits-row"]').all();
  const boxes = await Promise.all(rows.map(async (r) => (await r.boundingBox())!));
  const room = (await screen.boundingBox())!;
  for (const [i, b] of boxes.entries()) {
    expect(Math.round(b.width)).toBe(Math.round(boxes[0]!.width));
    expect(Math.abs(b.x + b.width / 2 - (room.x + room.width / 2))).toBeLessThanOrEqual(1);
    if (i > 0) expect(b.y).toBeGreaterThanOrEqual(boxes[i - 1]!.y + boxes[i - 1]!.height - 1);
  }
  // All of a phone; at most 760 px of a wider screen, a width one reads at a glance.
  expect(boxes[0]!.width).toBeGreaterThan(Math.min(room.width, 760) - 70);
  expect(boxes[0]!.width).toBeLessThanOrEqual(760);
  if (page.viewportSize()!.width < 768) {
    const stop = (await serverRow(page).getByRole("button", { name: "Stop cloud" }).boundingBox())!;
    expect(Math.round(stop.height)).toBeGreaterThanOrEqual(44);
  }
  await named(screen);
  await readable(page, screen, "machines");
  await keyboardReachesAll(page, screen, browserName);
  await noSidewaysScroll(page);
}

/** The pages of the place: the hub with its numbers, a computer and the server. */
export const MACHINE_PAGES: ReadonlyArray<{ name: string; route: string; slot: string; title: string; ready: (screen: Locator) => Locator }> = [
  { name: "The hub's page", route: HUB, slot: "hub-page", title: "Your hub", ready: (s) => s.getByLabel("Keep file history") },
  { name: "A computer's page", route: `/#/machines/${COMPUTER}`, slot: "machine-page", title: "Studio MacBook", ready: (s) => s.getByRole("button", { name: "Remove this computer" }) },
  { name: "A server's page", route: `/#/machines/${SERVER}`, slot: "machine-page", title: "cloud", ready: (s) => s.getByRole("button", { name: "Remove this server" }) },
];

/**
 * A screen that is on its way: what it waits for, and how many marks and boxes of its skeleton are sure to come, from the
 * top. A list can be shorter than its skeleton, and nobody knows that before it is there.
 */
export interface OnItsWay {
  at: string;
  waitsFor: "the hub" | "its code";
  sure: number;
}

/** Four machines of the busy day; a computer's mark and what it is; the hub's mark, what it is, its folder, its two numbers. */
export const MACHINES_ON_THEIR_WAY: readonly OnItsWay[] = (["the hub", "its code"] as const).flatMap((waitsFor) => [
  { at: "/#/machines", waitsFor, sure: 4 },
  { at: `/#/machines/${SECOND_COMPUTER}`, waitsFor, sure: 2 },
  { at: HUB, waitsFor, sure: 5 },
]);

/** The round marks and the boxes of a screen under its title, real ones and a skeleton's alike, from the top. */
export const shapesOf = (page: Page) =>
  page.getByRole("main").evaluate((main) =>
    [...main.querySelectorAll<HTMLElement>("*")].flatMap((el) => {
      if (el.closest('[data-slot="screen-header"]')) return [];
      const { x, y, width, height } = el.getBoundingClientRect();
      const s = getComputedStyle(el);
      const corner = parseFloat(s.borderTopLeftRadius);
      const drawn = s.borderTopWidth !== "0px" || s.backgroundColor !== "rgba(0, 0, 0, 0)";
      const round = Math.abs(width - height) < 1 && width >= 40 && corner >= width / 2 - 1;
      const box = height >= 40 && width > 100 && corner >= 12;
      return drawn && (round || box) ? [{ x, y, width, height }] : [];
    }),
  );

/**
 * What stands in for a screen has its shape: each mark and each box of the skeleton is where a real one comes, of the
 * same size, so nothing jumps when it arrives. What takes the place of a skeleton that was seen fades in. Safari keeps the
 * code of a screen in its memory, where no test can hold it back: there it waits for the hub only.
 */
export async function waitsInItsShape(page: Page, mock: MockClient, screens: readonly OnItsWay[], browserName: string): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  const jumped: string[] = [];
  for (const { at, waitsFor, sure } of screens.filter((s) => s.waitsFor === "the hub" || browserName === "chromium")) {
    await leaveApp(page);
    // Nothing is known from last time.
    await page.evaluate(() => localStorage.clear());
    let release!: () => void;
    const gate = new Promise<void>((resolve) => (release = resolve));
    const held = waitsFor === "the hub" ? /\/v1\/(?!auth\/me)/ : /\/assets\/(machines|more)-/;
    await page.route(held, async (route) => {
      await gate;
      await route.continue().catch(() => undefined);
    });
    await page.routeWebSocket(/\/v1\/ws\/view/, async (ws) => {
      if (waitsFor === "the hub") await gate;
      ws.connectToServer();
    });
    await page.goto(at);
    const skeleton = page.locator('main [data-slot="skeleton-region"] > [aria-hidden]').first();
    // It shows itself a moment after it took its room.
    await expect(skeleton).toHaveCSS("opacity", "1");
    const waiting = await shapesOf(page);
    expect(waiting.length, `${at}, waiting for ${waitsFor}`).toBeGreaterThanOrEqual(sure);
    release();
    await expect(page.locator('main [aria-busy="true"]')).toHaveCount(0);
    if (waitsFor === "the hub") await expect(page.locator('main [data-slot="loaded"]').first()).toHaveCSS("animation-name", "lf-appear");
    const there = await shapesOf(page);
    for (const w of waiting.slice(0, sure)) {
      const near = there.some((t) => Math.abs(t.x - w.x) <= 1 && Math.abs(t.y - w.y) <= 1 && Math.abs(t.width - w.width) <= 6 && Math.abs(t.height - w.height) <= 1);
      if (!near) jumped.push(`${at}, waiting for ${waitsFor}: ${JSON.stringify(w)}`);
    }
    await page.unroute(held);
  }
  expect(jumped).toEqual([]);
}

/** Holds the answers of the hub to `path` back until the function that it gives is called. */
export async function holdBack(page: Page, path: RegExp): Promise<() => Promise<void>> {
  let release!: () => void;
  const gate = new Promise<void>((resolve) => (release = resolve));
  await page.route(path, async (route) => {
    await gate;
    await route.continue().catch(() => undefined);
  });
  return async () => {
    release();
    await page.unroute(path);
  };
}

/**
 * A sheet whose content comes later is as high from the start as it is in the end, also when it says after 2 seconds that
 * the hub is slow: nothing in it moves under a finger.
 */
export async function sheetsKeepTheirHeight(page: Page, mock: MockClient): Promise<void> {
  const SLOW = "Your hub is slow to answer.";
  const sizeOf = async (sheet: Locator) => {
    const { width, height } = (await sheet.boundingBox())!;
    return [Math.round(width), Math.round(height)];
  };
  await openSignedIn(page, mock, "/#/machines");
  await expect(limitsLine(page)).toHaveText("$25 of API spend");

  // The daily limits by their address, over the copy of last time, which has no numbers in it.
  await leaveApp(page);
  const release = await holdBack(page, /\/v1\/(?!auth\/me)/);
  await mock.delay(4000, { path: "/v1/ws/view" });
  await page.goto("/#/machines?limits=1");
  const limits = page.getByRole("dialog", { name: "Daily limits" });
  await settled(limits);
  await expect(limits.locator('[aria-busy="true"]')).toBeAttached();
  await expect(save(page)).toBeDisabled();
  const first = await sizeOf(limits);
  await expect(limits.locator("span", { hasText: SLOW }).filter({ visible: true }).last()).toBeVisible();
  expect(await sizeOf(limits)).toEqual(first);
  await release();
  await expect(limits.getByLabel("API spend")).toHaveValue("25");
  expect(Math.abs((await sizeOf(limits))[1]! - first[1]!), "the limits").toBeLessThanOrEqual(1);
  await mock.delay(0);
}

const advanced = (page: Page) => page.getByRole("button", { name: /^Advanced/ });

/** Opens what works by itself on the hub's page. */
export async function openAdvanced(page: Page): Promise<void> {
  await advanced(page).click();
  await expect(page.getByLabel("Paths on a server")).toBeVisible();
  // It opens with a motion: what is measured is measured after it.
  await expect.poll(() => page.locator('[data-slot="collapsible-content"]').evaluate((el) => el.getAnimations().length)).toBe(0);
}

/** A page of a machine at the window's width, with the way back to the list at every width; its sheet too. */
export async function machinePage(page: Page, mock: MockClient, which: (typeof MACHINE_PAGES)[number], browserName: string): Promise<void> {
  await openSignedIn(page, mock, which.route);
  const screen = page.locator(`[data-slot="${which.slot}"]`);
  await expect(which.ready(screen)).toBeVisible();
  await newLook(page, screen, which.title);
  const back = screen.locator('[data-slot="screen-header"]').getByRole("link", { name: "Back" });
  await expect(back).toBeVisible();
  await expect(back).toHaveAttribute("href", "#/machines");
  if (which.route === HUB) await openAdvanced(page);
  await named(screen);
  await readable(page, screen, which.name);
  await keyboardReachesAll(page, screen, browserName);
  if (which.title === "Studio MacBook") await sheetFromTheKeyboard(page, screen.getByRole("button", { name: "Rename" }), "Rename this computer", browserName);
  if (which.title === "cloud") await sheetFromTheKeyboard(page, screen.getByRole("button", { name: "Rename" }), "Rename this server", browserName);
}

/**
 * A machine is started, stopped, renamed and removed here, and nothing else (contracts/DECISIONS.md D-410). A hub that
 * still says what it rents (a size, a place, the hours of today and their limit) is not repeated anywhere.
 */
export async function nothingRented(page: Page, mock: MockClient): Promise<void> {
  const overlay = await statusOverlay(page);
  overlay.machine({
    provider: "fly",
    region: "iad",
    size: { id: "small", cpuKind: "shared", cpus: 2, memoryMb: 4096, usdPerMonth: 25.39 },
    usageToday: { day: "2026-12-21", runS: 5040, apiCostUsd: 0 },
  });
  await openSignedIn(page, mock, "/#/machines");
  const rented = /fly|iad|shared|4 GB|25\.39|\bh of\b|server time|\bsize\b/i;
  await expect(lineOf(serverRow(page))).toHaveText(serverSays(mock));
  expect(await list(page).innerText()).not.toMatch(rented);
  await expect(limitsLine(page)).toHaveText("$25 of API spend");
  await limitsRow(page).getByRole("button", { name: "Daily limits" }).click();
  const limits = page.getByRole("dialog", { name: "Daily limits" });
  await settled(limits);
  await expect(limits.getByRole("textbox")).toHaveCount(1);
  expect(await limits.innerText()).not.toMatch(rented);
  await page.keyboard.press("Escape");
  await expect(limits).toHaveCount(0);

  await serverRow(page).getByRole("link", { name: "cloud" }).click();
  const screen = page.locator('[data-slot="machine-page"]');
  await expect(screen.getByRole("button", { name: "Remove this server" })).toBeVisible();
  expect(await screen.innerText()).not.toMatch(rented);
  // Beside the top bar's own buttons, the page has these for a server that is on.
  await expect(screen.locator('[data-slot="page-column"]').getByRole("button", { name: /^(Start|Stop|Rename|Remove|Change|Resize)/ })).toHaveText(["Stop", "Rename", "Remove this server"]);
}

/**
 * The whole row is the way to a machine's page. There the title has the focus, and on the way back the row has it again:
 * the keyboard goes on where it was.
 */
export async function backToTheRow(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/machines");
  const row = machineRow(page, "Studio MacBook");
  // On its mark, on its words and on nothing at all.
  for (const at of [row.locator('[data-slot="disc"]'), row.locator('[data-slot="row-line"]'), row]) {
    const [box, all] = [(await at.boundingBox())!, (await row.boundingBox())!];
    await row.click({ position: { x: box.x - all.x + box.width / 2, y: box.y - all.y + box.height / 2 } });
    await expect(page.locator('[data-slot="machine-page"] h1')).toHaveText("Studio MacBook");
    await page.goBack();
    await expect(row).toBeVisible();
  }
  const link = row.getByRole("link", { name: "Studio MacBook" });
  await link.focus();
  await page.keyboard.press("Enter");
  await expect(page.locator('[data-slot="machine-page"] h1')).toBeFocused();
  await page.locator('[data-slot="machine-page"]').getByRole("link", { name: "Back" }).focus();
  await page.keyboard.press("Enter");
  await expect(link).toBeFocused();
}

/**
 * A cleanup that keeps failing shows on the hub's row in one quiet line, and one tap further on its page in full: how
 * often, since when and when it tries again, then the reason.
 */
export async function cleanupWarning(page: Page, mock: MockClient): Promise<void> {
  const overlay = await statusOverlay(page);
  overlay.warnings([cleanupFailing(Date.now())]);
  await openSignedIn(page, mock, "/#/machines");
  const row = machineRow(page, "Your hub");
  await expect(row.locator('[data-slot="warning"]')).toHaveText("Your hub's cleanup keeps failing.");
  await readable(page, row, "warning on the row");
  // The code itself is nowhere, and the owner has nothing to do: the count on Home does not grow.
  const noCode = async () => {
    await expect(page.getByText("cleanup_failing")).toHaveCount(0);
    await noSidewaysScroll(page);
  };
  await noCode();
  if (mock.ourSessions) await expect(page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Home, 7 need you" })).toBeVisible();

  await row.getByRole("link", { name: "Your hub" }).click();
  const item = page.locator('[data-slot="hub-page"] [data-slot="warning"]');
  await expect(item).toHaveCount(1);
  await expect(item).toContainText("Your hub's cleanup keeps failing. 4 failures in a row, the first 2 h ago · next try in 8 min");
  await expect(item).toContainText("R2 list objects: 503 Service Unavailable");
  await noCode();
  await readable(page, item, "warning");
}

/**
 * What the hub warns of and what does not need the owner now stands in full at its one place (contracts/DECISIONS.md
 * D-414): the lines of the machine it is about, its agents and tools, a page of Settings. The list has the first one of a
 * machine and how many more there are. A code is nowhere.
 */
export async function noticesAtTheirPlace(page: Page, mock: MockClient): Promise<void> {
  await mock.warnings();
  await openSignedIn(page, mock, "/#/machines");
  await expect(serverRow(page).locator('[data-slot="warning"]')).toHaveCount(1);
  await expect(serverRow(page)).toContainText("Git is busy in shop, so its changes wait. And 8 more.");
  // A file that is only there is no notice of the list: its line is among the files, on the machine's page and its project's.
  await expect(serverRow(page)).not.toContainText("a:b.txt");
  await expect(machineRow(page, "Studio MacBook")).toContainText("Another computer had the same key as Studio MacBook.");
  // Two of them, a script and a tool that failed, bring the reason in the hub's own words: in the mock these name the code.
  const noCode = async () => expect((await page.getByRole("main").innerText()).replace(/The hub's words for it \((machine_setup_failed|tool_install_failed)\)\./g, "")).not.toMatch(/\b[a-z]+_[a-z_]+\b/);
  await noCode();
  await noSidewaysScroll(page);

  await page.goto(`/#/machines/${SERVER}`);
  const machine = page.locator('[data-slot="machine-page"]');
  const tools = machine.locator('[data-slot="machine-agents"] [data-slot="warning"]');
  await expect(tools).toHaveCount(9);
  await expect(machine.locator('[data-slot="warning"]')).toHaveCount(9 + 9);
  await expect(machine.locator('[data-slot="lone-file"]')).toHaveCount(1);
  await noCode();
  await noSidewaysScroll(page);
  await readable(page, machine, "a machine's notices");

  await page.goto("/#/settings/file-apps");
  await expect(page.locator('[data-slot="app-passwords-screen"] [data-slot="warning"]')).toHaveCount(1);
  await noCode();
  await page.goto("/#/settings/browsers");
  await expect(page.locator('[data-slot="recent-changes"] li')).toHaveText(["A passkey was added: iPhone"]);
  await noCode();
}

/**
 * A field the keyboard reaches at the foot of a phone's screen scrolls fully into view, clear of the window's edge and of
 * the bar that saves, which stands there once something is changed.
 */
export async function fieldsClearOfTheEdge(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await openSignedIn(page, mock, HUB);
  await openAdvanced(page);
  // The hub's page is a full screen: no tabs lie over its foot.
  await expect(page.locator('[data-slot="bottom-tabs"]')).toHaveCount(0);
  await page.getByLabel("Keep file history").fill("31");
  const bar = page.locator('[data-slot="settings-actions"]');
  await expect(bar).toBeVisible();
  for (const label of ["Storage limit", "Advanced", ...(mock.ourSessions ? ["Wait for an answer", "Longest reply on a server"] : []), "Big deletes: files", "Big deletes: share", "File app lock", "Paths on a server"]) {
    await page.keyboard.press(tabKey(browserName));
    if (label === "Advanced") continue;
    const field = page.getByLabel(label, { exact: true });
    await expect(field, label).toBeFocused();
    // Safari scrolls to a field with an animation: asked until it stands.
    await expect
      .poll(async () => {
        const [f, b] = [(await field.boundingBox())!, (await bar.boundingBox())!];
        return f.y >= 0 && f.y + f.height <= Math.min(b.y, page.viewportSize()!.height) + 0.5;
      }, { message: label })
      .toBe(true);
  }
}

/** The history question keeps the keys that move the focus inside it, Option+Tab in Safari too, round both buttons. */
export async function historyQuestionKeys(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await openSignedIn(page, mock, HUB, { stepUp: true });
  const history = page.getByLabel("Keep file history");
  await history.fill("1");
  await save(page).click();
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

/**
 * A lower "Keep file history" (config.md §6, D-334). The router refuses it with what would go; the question names the
 * two values, the numbers and the day, starts on the answer that keeps, and Escape keeps. Only "Delete older history"
 * sends the same request again, with the confirmation.
 */
export async function historyQuestion(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await openSignedIn(page, mock, HUB);
  const history = page.getByLabel("Keep file history");
  await expect(history).toHaveValue("30");

  await history.fill("1");
  const refused = page.waitForResponse((r) => r.url().includes("/v1/settings") && r.request().method() === "PATCH");
  await unlock(page, () => save(page).click());
  const details = ((await (await refused).json()) as { error: { details: { cutoffAt: number; versions: number; deletedPaths: number } } }).error.details;
  expect(details.versions).toBeGreaterThan(0);
  const day = await page.evaluate((at) => new Date(at).toLocaleDateString(undefined, { year: "numeric", month: "long", day: "numeric" }), details.cutoffAt);
  const dialog = page.getByRole("alertdialog", { name: "Keep file history for 1 day instead of 30?" });
  // It opens with the motion of the app's other questions.
  expect(parseFloat(await dialog.evaluate((el) => getComputedStyle(el).animationDuration))).toBeGreaterThan(0.1);
  await settled(dialog);
  const plural = (n: number, one: string, many: string) => `${n.toLocaleString("en-US")} ${n === 1 ? one : many}`;
  const deleted = details.deletedPaths > 0 ? ` and ${plural(details.deletedPaths, "deleted file", "deleted files")}` : "";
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
  await expect(page.getByText("Your hub did not accept this value.")).toHaveCount(0);
  expect(await settingsPatches(mock)).toEqual([["", { historyRetentionDays: 1 }]]);

  // Asked again, the owner deletes: the same request once more, confirmed. This time the system asks for less motion,
  // and the question opens at once.
  await page.emulateMedia({ reducedMotion: "reduce" });
  await history.fill("1");
  await save(page).click();
  await expect(dialog).toBeVisible();
  expect(parseFloat(await dialog.evaluate((el) => getComputedStyle(el).animationDuration))).toBeLessThan(0.001);
  await page.emulateMedia({ reducedMotion: "no-preference" });
  await dialog.getByRole("button", { name: "Delete older history" }).click();
  await expect(page.getByRole("status").filter({ hasText: "Settings saved." })).toBeVisible();
  await expect(dialog).toHaveCount(0);
  expect(await settingsPatches(mock)).toEqual([
    ["", { historyRetentionDays: 1 }],
    ["", { historyRetentionDays: 1 }],
    ["?confirmHistoryRetentionDays=1", { historyRetentionDays: 1 }],
  ]);
  await page.reload();
  await expect(page.getByLabel("Keep file history")).toHaveValue("1");
}

/**
 * Each number of the hub's page shows its unit inside its box, at the right, clear of the number. A box stands beside its
 * name at every width and is as wide as a number needs. The units read at 4.5 to 1 on the box, light and dark.
 */
export async function settingsUnits(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, HUB);
  await openAdvanced(page);
  const history = page.getByLabel("Keep file history");
  await expect(history).toHaveValue("30");
  const units = page.locator('[data-slot="hub-page"] [data-slot="field-unit"]');
  await expect(units).toHaveText(["days", "GB", ...(mock.ourSessions ? ["minutes", "minutes"] : []), "files", "%", "seconds"]);
  // For the eye only: a screen reader hears the unit with the hint.
  await expect(units.first()).toHaveAttribute("aria-hidden", "true");
  await expect(history).toHaveAccessibleDescription(/ In days\.$/);
  await expect(page.getByLabel("Big deletes: share")).toHaveAccessibleDescription(/ In percent\.$/);
  const box = (await history.boundingBox())!;
  const unit = (await units.first().boundingBox())!;
  expect(unit.x).toBeGreaterThan(box.x + box.width / 2);
  expect(unit.x + unit.width).toBeLessThanOrEqual(box.x + box.width);
  expect(unit.y).toBeGreaterThanOrEqual(box.y);
  expect(unit.y + unit.height).toBeLessThanOrEqual(box.y + box.height);
  // The number is clear of the unit: the box keeps room for it at its right.
  expect(parseFloat(await css(history, "padding-right"))).toBeGreaterThan(unit.width);
  expect(box.width).toBeLessThanOrEqual(193);
  // They are as large as each other.
  expect(await css(history, "font-size")).toBe(await css(units.first(), "font-size"));
  // The name is on the box's line, at the left, and a finger hits the box.
  const name = (await page.locator("label", { hasText: "Keep file history" }).boundingBox())!;
  expect(name.x + name.width).toBeLessThanOrEqual(box.x);
  expect(Math.abs(name.y + name.height / 2 - (box.y + box.height / 2))).toBeLessThanOrEqual(2);
  if (page.viewportSize()!.width < 640) expect(Math.round(box.height)).toBeGreaterThanOrEqual(44);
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
  // A number and its unit stand on one line, wherever on the page their box is. Last: it changes what stands in them.
  for (const field of await page.locator('[data-slot="hub-page"] [data-slot="number-field"]').all()) expect(await numberUnderUnit(field)).toBe(0);
}

/**
 * How many pixels the number in a box stands under its unit: both are given the same letters, and the lowest dark pixel of
 * each half of the box counts.
 */
async function numberUnderUnit(field: Locator): Promise<number> {
  await field.evaluate((el) => {
    const [input, unit] = [el.querySelector("input")!, el.querySelector<HTMLElement>('[data-slot="field-unit"]')!];
    for (const x of [input, unit]) x.style.color = "#000";
    Object.assign(input.style, { background: "#fff", borderColor: "#fff", transition: "none" });
    input.value = unit.textContent = "HH";
  });
  const png = (await field.screenshot()).toString("base64");
  return field.evaluate(async (_, data) => {
    const img = new Image();
    img.src = `data:image/png;base64,${data}`;
    await img.decode();
    const g = Object.assign(document.createElement("canvas"), { width: img.width, height: img.height }).getContext("2d")!;
    g.drawImage(img, 0, 0);
    const half = Math.floor(img.width / 2);
    const lowest = (x: number) => {
      const pixels = g.getImageData(x, 0, half, img.height).data;
      for (let i = pixels.length - 4; i >= 0; i -= 4) if (pixels[i]! < 110) return Math.floor(i / 4 / half);
      return -1;
    };
    return lowest(0) - lowest(half);
  }, png);
}

/**
 * A computer that sleeps and a server that is not there are no trouble: they say so in the quiet colour of every second
 * line, and their names step back. One that is there says what it works on. A machine never seen is not "since never".
 */
export async function awayMachines(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, "/#/machines");
  const row = (name: string) => machineRow(page, name);
  const line = (name: string) => row(name).locator('[data-slot="row-line"]');
  const color = (l: Locator) => css(l, "color");
  await expect(line("Studio MacBook")).toHaveText(mock.ourSessions ? "Rename a column of the orders needs you" : on(mock));
  await expect(line("build-box")).toHaveText(mock.ourSessions ? "5 sessions, 4 need you" : on(mock));
  // A time of day, or a day when that was before midnight.
  await expect(line("MacBook Air")).toHaveText(/^Asleep since \w/);
  await expect(line("render-box")).toHaveText(/^Offline since \w/);
  const quiet = await color(line("Studio MacBook"));
  for (const name of ["MacBook Air", "render-box"]) {
    expect(await color(line(name)), name).toBe(quiet);
    expect(await color(row(name).getByRole("heading")), name).toBe(quiet);
    await expect(row(name).locator('[data-slot="disc"]')).not.toHaveAttribute("data-on");
  }
  expect(await color(row("Studio MacBook").getByRole("heading"))).not.toBe(quiet);
  // Gold is only where something is being made right now: a reply of a session.
  if (mock.ourSessions) await expect(row("build-box").locator('[data-slot="disc"]')).toHaveAttribute("data-on", "true");
  await expect(list(page).locator('[data-slot="making"]')).toHaveCount(mock.ourSessions ? 1 : 0);
  // A machine that has never been there: the page hears of it at once.
  await mock.patchDevice("laptop", { presence: "offline", lastSeenAt: null });
  await expect(line("Studio MacBook")).toHaveText("Not seen yet");
  // The name steps back with a short fade.
  await expect.poll(() => color(row("Studio MacBook").getByRole("heading"))).toBe(quiet);
  await expect(page.getByText("since never")).toHaveCount(0);
  await readable(page, list(page), "machines that are away");
}

/**
 * A machine's line counts what its page lists: the sessions that work there, and the ones that stopped there and wait for
 * the owner. "4 need you" are four rows that say "Needs you", and a stop asks only about the three that work.
 */
export async function lineAndListAgree(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, "/#/machines");
  const row = machineRow(page, "build-box");
  await expect(row.locator('[data-slot="row-line"]')).toHaveText("5 sessions, 4 need you");
  await row.getByRole("link", { name: "build-box" }).click();
  const there = page.locator('[data-slot="machine-page"]');
  await expect(there.locator('[data-slot="machine-now"]')).toHaveText("5 sessions, 4 need you");
  const rows = there.locator('[data-slot="machine-sessions"] [data-slot="session-row"]');
  await expect(rows.filter({ hasText: "Needs you" })).toHaveCount(4);
  await expect(rows.filter({ hasText: "Working" })).toHaveCount(1);
  // A session that failed and one that the daily limit stopped are among them: no reply of theirs would be cut.
  await there.getByRole("button", { name: "Stop", exact: true }).click();
  const question = page.getByRole("alertdialog", { name: "Stop build-box?" });
  await expect(question).toContainText("3 sessions still work there.");
  await question.getByRole("button", { name: "Cancel" }).click();
  await expect(question).toHaveCount(0);
  await expect(there.locator('[data-slot="machine-now"]')).toHaveText("5 sessions, 4 need you");

  // A machine's own page has the room for a long title: its head says all of it, on two lines where one is too short.
  await page.goBack();
  await machineRow(page, "Studio MacBook").getByRole("link", { name: "Studio MacBook" }).click();
  const head = there.locator('[data-slot="machine-now"]');
  await expect(head).toHaveText("Rename a column of the orders needs you");
  expect(await head.evaluate((el) => [...el.querySelectorAll("*")].filter((x) => x.scrollWidth > x.clientWidth && getComputedStyle(x).overflowX !== "visible").length)).toBe(0);
  await noSidewaysScroll(page);
}

/**
 * The pages open with last time's copy while the hub is on its way, and have the places of all that it will say: when its
 * answer comes, no title, no fact, no row and no box that was there has moved.
 */
export async function theCopyKeepsItsPlaces(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, "/#/machines");
  const main = page.getByRole("main");
  /** Each part by its own words, or by its session, and where it stands. */
  const places = () =>
    main.evaluate((root) =>
      Object.fromEntries(
        [...root.querySelectorAll<HTMLElement>('h2, dt, [data-slot="session-row"], [data-slot="row-name"], [data-slot="number-field"]')].map((el, i) => [
          el.dataset.session ?? (el.textContent || `box ${i}`),
          Math.round(el.getBoundingClientRect().top),
        ]),
      ),
    );
  for (const [route, atLeast] of [
    ["/#/machines", mock.ourSessions ? 6 : 5],
    [`/#/machines/${SERVER}`, mock.ourSessions ? 12 : 5],
    [`/#/machines/${COMPUTER}`, mock.ourSessions ? 6 : 3],
    [HUB, 6],
  ] as const) {
    await page.goto(route);
    await expect(main.locator("h2, dt").first()).toBeVisible();
    await expect(main.locator('[data-slot="skeleton"]')).toHaveCount(0);
    await expect.poll(() => page.evaluate(() => localStorage.getItem("lunafold.last"))).not.toBeNull();
    await leaveApp(page);
    await mock.delay(60_000, { path: "/v1/ws/view" });
    const release = await holdBack(page, /\/v1\/(status|sessions)(\?.*)?$/);
    await page.goto(route);
    await expect(main.locator("h2, dt").first()).toBeVisible();
    await expect(main.locator('[data-slot="skeleton"]').first()).toBeAttached();
    const before = await places();
    expect(Object.keys(before).length, route).toBeGreaterThanOrEqual(atLeast);
    // Of the hub's numbers all is known but the numbers: their names, their units and what they mean stand there.
    if (route === HUB) {
      await expect(main).toContainText("Keep file history");
      await expect(main).toContainText("When it is full, the rest waits on your machines.");
      await expect(main.locator('[data-slot="number-field"]')).toHaveText(["days", "GB"]);
    }
    await release();
    await expect(main.locator('[data-slot="skeleton"]')).toHaveCount(0);
    expect(await places(), route).toMatchObject(before);
    await mock.delay(0);
  }
}

/**
 * What is seen to go to a new place from the page's start on: a row by its name in its list (`data-part`), and what stands
 * under a list by its slot. Call it before the page opens; what it gives reads all of them.
 */
export async function watchMoves(page: Page): Promise<() => Promise<string[]>> {
  await page.addInitScript(() => {
    const moved: string[] = [];
    Object.defineProperty(window, "__moved", { value: moved });
    const { animate } = Element.prototype;
    Element.prototype.animate = function (this: Element, ...how) {
      if (this instanceof HTMLElement) moved.push(this.dataset.part ?? this.dataset.slot ?? this.tagName);
      return animate.apply(this, how);
    };
  });
  return () => page.evaluate(() => [...(window as unknown as { __moved: string[] }).__moved]);
}

/**
 * The sessions on a machine's page stand still while it is looked at: two that work take turns in being the newest, and
 * each keeps its place. One that asks the owner goes to the top; it and the rows that make room are seen to go there, and
 * when one goes, what stands under the list comes up with the rows.
 */
export async function sessionsKeepTheirPlaces(page: Page, mock: MockClient): Promise<void> {
  const moved = await watchMoves(page);
  await mock.home("busy");
  await openSignedIn(page, mock, `/#/machines/${SERVER}`);
  const rows = page.locator('[data-slot="machine-sessions"] [data-slot="session-row"]');
  await expect(rows).toHaveCount(6);
  // What needs the owner stands first, then what works, then what was done last: as on a project's page.
  await expect(rows).toContainText(["Needs you", "Needs you", "Needs you", "Needs you", "Working", "Done"]);
  const ids = () => rows.evaluateAll((els) => els.map((el) => (el as HTMLElement).dataset.session!));
  const before = await ids();
  const [, second, , fourth, , done] = before as [string, string, string, string, string, string];
  await mock.patchSession(fourth, { title: "Sort the photos", lastActivityAt: Date.now() + 1000 });
  await expect(rows.filter({ hasText: "Sort the photos" })).toBeVisible();
  expect(await ids()).toEqual(before);
  expect(await moved()).toEqual([]);

  await mock.patchSession(done, { state: "awaiting_permission", pendingInputs: 1, lastActivityAt: Date.now() + 2000 });
  await expect.poll(ids).toEqual([done, ...before.slice(0, 5)]);
  const turned = await moved();
  expect([...new Set(turned)].sort()).toEqual([...before].sort());

  await mock.patchSession(second, { archived: true });
  await expect(rows).toHaveCount(5);
  await expect.poll(async () => [...new Set((await moved()).slice(turned.length))].sort()).toEqual([...before.slice(2, 5), "under-rows"].sort());
  // With less motion each is at its place at once.
  const all = await moved();
  await page.emulateMedia({ reducedMotion: "reduce" });
  await mock.patchSession(fourth, { archived: true });
  await expect(rows).toHaveCount(4);
  expect(await moved()).toEqual(all);
}

/** What a machine reports of its hardware stands beside its name in short, and whole on its page. */
export async function hardware(page: Page, mock: MockClient): Promise<void> {
  const GIB = 1024 ** 3;
  await mock.patchDevice("machine", { hardware: { cpus: 32, memoryBytes: 125.6 * GIB, diskBytes: 1800 * GIB, gpus: [{ model: "NVIDIA GeForce RTX 4090", vramBytes: 24 * GIB }] }, diskFreeBytes: 900 * GIB, fileSync: { reportedAt: Date.now(), state: "moving", up: 30, down: 7 } });
  await openSignedIn(page, mock, "/#/machines");
  await expect(serverRow(page)).toContainText("RTX 4090");
  const name = serverRow(page).locator('[data-slot="row-name"]');
  const wide = () => name.evaluate((el) => el.getBoundingClientRect().width);
  const whole = await wide();
  await serverRow(page).getByRole("link", { name: "cloud" }).click();
  const facts = page.locator('[data-slot="machine-page"] [data-slot="facts"]');
  for (const [name, value] of [["Processor", "32 CPUs"], ["Memory", "128 GB"], ["Graphics", "RTX 4090, 24 GB"], ["Free disk", "900 GB of 1.8 TB"]] as const) {
    await expect(facts.locator("div", { has: page.locator("dt", { hasText: name }) }).locator("dd")).toHaveText(value);
  }
  await expect(page.locator('[data-slot="machine-card"]')).toContainText("Sending 30 files, getting 7.");
  await noSidewaysScroll(page);

  // The system's name for a card can stand for four. It stays in its place, and the machine's name is whole.
  const card = { model: "AMD Radeon RX 7900 XT/7900 XTX/7900 GRE/7900M", vramBytes: 24 * GIB };
  await mock.patchDevice("machine", { hardware: { gpus: [card, card] } });
  await page.goto("/#/machines");
  await expect(serverRow(page)).toContainText("2 × Radeon RX 7900 XT/7900 XTX/7900 GRE/7900M");
  expect(await wide()).toBeCloseTo(whole, 1);
  expect(await name.evaluate((el) => el.parentElement!.scrollWidth <= el.parentElement!.clientWidth)).toBe(true);

  // A PC with the name that Windows gave it, and a card that only its last letters tell from the next one: both are whole.
  await mock.patchDevice("laptop", { name: "DESKTOP-7K2QF9M", os: "windows", arch: "amd64", hardware: { gpus: [{ model: "AMD Radeon RX 7900 XTX", vramBytes: 24 * GIB }] } });
  const pc = machineRow(page, "DESKTOP-7K2QF9M");
  await expect(pc).toContainText("Radeon RX 7900 XTX");
  const cut = await pc.locator('[data-slot="row-name"]').evaluate((el) => [...el.parentElement!.querySelectorAll("*")].filter((x) => x.scrollWidth > x.clientWidth).map((x) => x.textContent));
  expect(cut).toEqual([]);
}

/** The daily limits: a row that says them, and a sheet that changes them, by its row and by its address. */
export async function limitsSheet(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await openSignedIn(page, mock, "/#/machines");
  await sheetFromTheKeyboard(page, limitsRow(page).getByRole("button", { name: "Daily limits" }), "Daily limits", browserName);

  // Another place can open it: what a session says when the limits stopped it links here. Closed, its address goes too.
  await page.goto("/#/machines?limits=1");
  const sheet = page.getByRole("dialog", { name: "Daily limits" });
  await settled(sheet);
  await expect(sheet.locator('[data-slot="field-unit"]')).toHaveText(["USD"]);
  const spend = sheet.getByLabel("API spend");
  await expect(spend).toHaveValue("25");
  await expect(save(page)).toBeDisabled();
  await spend.fill("10001");
  await expect(sheet.getByText("Allowed: 0 (no limit) or 1–10000 USD.")).toBeVisible();
  await expect(spend).toHaveAttribute("aria-invalid", "true");
  await expect(save(page)).toBeDisabled();
  await spend.fill("1200");
  await unlock(page, () => save(page).click());
  await expect(sheet).toHaveCount(0);
  await expect(page).toHaveURL(/#\/machines$/);
  await expect(limitsLine(page)).toHaveText("$1,200 of API spend");
  // 0 is no limit.
  await limitsRow(page).getByRole("button", { name: "Daily limits" }).click();
  await sheet.getByLabel("API spend").fill("0");
  await save(page).click();
  await expect(limitsLine(page)).toHaveText("None");
  expect(await settingsPatches(mock)).toEqual([
    ["", { apiSpendDailyMaxUsd: 1200 }],
    ["", { apiSpendDailyMaxUsd: 0 }],
  ]);
}

/**
 * What a tap on a Copy button puts on the clipboard, in every browser alike. The button says that it did, in its own place.
 * It goes by its slot: "Copy" is not its name for that moment.
 */
export async function copied(page: Page, box: Locator): Promise<string | undefined> {
  await page.evaluate(() => {
    const writeText = async (text: string) => void Object.assign(window, { copiedText: text });
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
  });
  const button = box.locator('[data-slot="copy-button"]');
  const width = (await button.boundingBox())!.width;
  await button.click();
  await expect(button.getByRole("status")).toHaveText("Copied");
  // As wide with either word: nothing beside it moves.
  expect((await button.boundingBox())!.width).toBeCloseTo(width, 0);
  return page.evaluate(() => (window as unknown as { copiedText?: string }).copiedText);
}

/** A hub that says it can take on a machine has a last row for it: the line to type over there, until the machine is there. */
export async function connectSheet(page: Page, mock: MockClient, browserName: string): Promise<void> {
  const overlay = await statusOverlay(page);
  overlay.hub(() => ({ connects: ["computer", "server"] }));
  await openSignedIn(page, mock, "/#/machines");
  const row = page.locator('[data-slot="connect-row"]');
  await expect(row.getByRole("link", { name: "Connect a machine" })).toBeVisible();
  // The last one of the machines, before the hub.
  expect((await row.boundingBox())!.y).toBeGreaterThan((await serverRow(page).boundingBox())!.y);
  expect((await row.boundingBox())!.y).toBeLessThan((await machineRow(page, "Your hub").boundingBox())!.y);
  await row.getByRole("link").click();
  const sheet = page.getByRole("dialog", { name: "Connect a machine" });
  await settled(sheet);
  const { spaces } = (await (await page.request.get("/v1/status")).json()) as { spaces: Array<{ name: string }> };
  const commands = { "Add a computer": `npx lunafold join ${spaces[0]!.name}`, "Add a server": "npx lunafold add user@server" };
  for (const [title, command] of Object.entries(commands)) {
    const line = sheet.getByRole("group", { name: `${title}: command` });
    await expect(line).toHaveText(command);
    // It is read here and typed there: it breaks between two words, and an address is never in two pieces.
    expect(await line.locator("bdi").evaluateAll((words) => words.map((w) => [w.textContent, w.getClientRects().length]))).toEqual(command.split(" ").map((word) => [word, 1]));
    expect(await copied(page, sheet.getByRole("region", { name: title }))).toBe(command);
  }
  await expect(sheet.locator('[data-slot="connect-state"]')).toContainText("It shows up here as soon as it is connected.");
  await named(sheet);
  await readable(page, sheet, "connect a machine");
  await keyboardReachesAll(page, sheet, browserName);
  await noSidewaysScroll(page);

  // It connects while the sheet is open.
  overlay.hub((router) => ({ connects: ["computer", "server"], devices: [...(router.devices as Array<Record<string, unknown>>), { ...(router.devices as Array<Record<string, unknown>>)[0], deviceId: "dev_new", name: "Mac mini", primary: false, presence: "online" }] }));
  await mock.patchDevice("laptop", { lastSeenAt: Date.now() });
  await expect(sheet.locator('[data-slot="connect-state"]')).toContainText("Mac mini is in. Your folder is on its way.");
  await sheet.getByRole("link", { name: "Open" }).click();
  await expect(sheet).toHaveCount(0);
  await expect(page.locator('[data-slot="machine-page"] h1')).toHaveText("Mac mini");
}

/**
 * A computer that joined gets everything back (contracts/state.md §13.8): one calm line in its row and on its page, never
 * cut and readable in both themes, then "Everything is here", then nothing. `pictures` is a word for the pictures' names.
 */
export async function comingBack(page: Page, mock: MockClient, pictures: string): Promise<void> {
  await mock.home("quiet");
  const count = (here: number, all: number) => ({ here, all, bytes: (all - here) * 1_000_000 });
  const says = (restore: Record<string, unknown> | null) => mock.patchDevice("laptop", { restore });
  await says({ state: "coming", projects: count(0, 6), sessions: count(0, 18) });
  await openSignedIn(page, mock, "/#/machines");
  const line = machineRow(page, "Studio MacBook").locator('[data-slot="row-line"]');
  const whole = async (at: Locator) => {
    expect(await at.evaluate((el) => [el, ...el.querySelectorAll("*")].filter((x) => x.scrollWidth > x.clientWidth + 1 && getComputedStyle(x).overflowX !== "visible").length)).toBe(0);
    await noSidewaysScroll(page);
  };
  const talks = mock.ourSessions ? "sessions" : "conversations";
  await expect(line).toHaveText(`0 of 6 projects · 0 of 18 ${talks}`);
  await says({ state: "coming", projects: count(124, 300), sessions: count(812, 1840), leftMs: 7_500_000 });
  await expect(line).toHaveText(`124 of 300 projects · 812 of 1,840 ${talks} · about 2 h`);
  await whole(line);
  await says({ state: "go_on", projects: count(4, 6), sessions: count(12, 18), leftMs: 540_000 });
  await expect(line).toHaveText(`4 of 6 projects · 12 of 18 ${talks} · about 9 min`);
  await whole(line);
  await readable(page, list(page), "machines while one comes back");
  if (SHOTS_DIR) await shot(page, `${pictures}-back-list`);

  await page.goto(`/#/machines/${COMPUTER}`);
  const now = page.locator('[data-slot="machine-now"]');
  await expect(now).toHaveText(`4 of 6 projects · 12 of 18 ${talks} · about 9 min`);
  await whole(page.locator('[data-slot="machine-card"]'));
  await readable(page, page.locator('[data-slot="machine-card"]'), "a computer while it comes back");
  if (SHOTS_DIR) await shot(page, `${pictures}-back-page`);
  await says({ state: "everything", projects: count(6, 6), sessions: count(18, 18) });
  await expect(page.locator('[data-slot="machine-card"]')).toContainText("Everything is here");
  await says(null);
  await expect(page.locator('[data-slot="machine-card"]')).not.toContainText("Everything is here");
}

/** The question before a lost computer is removed says which sessions go on from the one that is left, and where. */
export async function lostComputer(page: Page, mock: MockClient, pictures: string): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, `/#/machines/${COMPUTER}`);
  await page.getByRole("button", { name: "Remove this computer", exact: true }).click();
  const question = page.getByRole("alertdialog", { name: "Remove Studio MacBook?" });
  await expect(question.locator('[data-slot="its-sessions"]')).toHaveText(/^Studio MacBook's (session goes|\d+ sessions go) on from MacBook Air\. What it had not sent stays on it\.$/);
  await readable(page, question, "the question before a computer is removed");
  await noSidewaysScroll(page);
  if (SHOTS_DIR) await shot(page, `${pictures}-remove`);
  await unlock(page, () => question.getByRole("button", { name: /^Remove with / }).click());
  await expect(page).toHaveURL(/#\/machines$/);
  await expect(machineRow(page, "MacBook Air")).toBeVisible();
  await expect(machineRow(page, "Studio MacBook")).toHaveCount(0);
}

const connectOf = (page: Page) => page.getByRole("dialog", { name: "Connect a machine" });
const QUESTION = "Does your server's console end with the word K7QM?";
/** The answers of a question take no tap in the moment in which it comes. */
const answerable = (scope: Page | Locator, name: "Yes" | "No") => {
  const answer = scope.getByRole("button", { name, exact: true });
  return { tap: async () => (await expect(answer.locator("xpath=..")).not.toHaveCSS("pointer-events", "none"), answer.click()), answer };
};

/** Everything that the page keeps beyond itself: its storage, its caches, its address and its title. */
const keptBy = (page: Page) =>
  page.evaluate(async () => {
    const databases = (await indexedDB.databases?.()) ?? [];
    const cached = await Promise.all((await caches.keys()).map(async (name) => (await (await caches.open(name)).keys()).map((r) => r.url)));
    return JSON.stringify([{ ...localStorage }, { ...sessionStorage }, databases.map((d) => d.name), cached, location.href, document.title, history.state]);
  });

/**
 * A server without SSH: one unlock makes the line, which only this open sheet has. The server asks with its word, a yes
 * lets it in, and it goes from the question to the list and is there, with nothing between that comes and goes.
 */
export async function serverByLine(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await mock.home("first");
  await mock.server("none");
  await openSignedIn(page, mock, "/#/machines?connect=1");
  const sheet = connectOf(page);
  await settled(sheet);
  const way = sheet.getByRole("button", { name: "No SSH? One line for the server itself" });
  await way.click();
  await sheet.getByRole("button", { name: "What changes on the server" }).click();
  await expect(sheet.locator('[data-slot="agreed-changes"]')).toContainText("When Lunafold goes, Docker stays.");
  await named(sheet);
  await readable(page, sheet, "the line for a server");
  await keyboardReachesAll(page, sheet, browserName);
  await noSidewaysScroll(page);
  const make = sheet.getByRole("button", { name: /^Make the line with ./ });
  await unlock(page, () => make.click());
  const line = sheet.getByRole("group", { name: "The line for the server" });
  await expect(line).toContainText("LUNAFOLD_ENROLL_CODE=lfe_");
  await expect(sheet).toContainText(/Works until .+\. Paste it on the server\./);
  const box = sheet.locator('[data-slot="server-line"] [data-slot="copy-line"]');
  const command = await copied(page, box);
  expect(command).toBe(await line.textContent());
  await readable(page, sheet, "the line itself");
  await noSidewaysScroll(page);
  expect(await keptBy(page)).not.toContain("lfe_");

  // Loaded again, the sheet offers a new line and says that the old one still counts, which nothing has any more.
  await page.reload();
  await settled(sheet);
  await way.click();
  await expect(make).toBeVisible();
  await expect(sheet.locator('[data-slot="line-out"]')).toHaveText(/^A line from .+ still works, until .+\. A new one ends it\.$/);
  expect(await page.content()).not.toContain("lfe_");
  await make.click();
  await expect(line).toBeVisible();
  expect(await line.textContent()).not.toBe(command);

  // The server uses it. From here on every state of the sheet is written down.
  await page.evaluate(() => {
    const seen: string[] = [];
    Object.assign(window, { __sheet: seen });
    const look = () => {
      const text = document.querySelector('[data-slot="connect-sheet"]')?.textContent ?? "closed";
      const state = text === "closed" ? "closed" : text.includes("console end with") ? "asks" : text.includes("is getting ready") ? "ready" : text.includes("fsn1 is connected") ? "there" : "ways";
      if (seen.at(-1) !== state) seen.push(state);
    };
    look();
    new MutationObserver(look).observe(document.body, { childList: true, subtree: true, characterData: true });
  });
  await mock.server("asks");
  await expect(sheet.getByRole("heading", { name: QUESTION })).toBeFocused();
  await expect(sheet).toContainText("The server calls itself fsn1.");
  await expect(sheet).toContainText("No word there? Tap No.");
  expect(await page.content()).not.toContain("lfe_");
  await named(sheet);
  await readable(page, sheet, "the word");
  await keyboardReachesAll(page, sheet, browserName);
  await noSidewaysScroll(page);
  await mock.clearLog();
  await answerable(sheet, "Yes").tap();
  await expect(sheet.locator('[data-slot="connect-state"]')).toContainText("fsn1 is getting ready.");
  const row = page.locator('[data-slot="machine-row"]', { hasText: "fsn1" });
  await expect(row).toContainText("Getting ready");
  // The unlock for the line was a moment ago: the yes asked for no other.
  expect((await mock.log()).filter((r) => r.method !== "GET").map((r) => [r.path.replace(/add_\w+/, "add"), r.body])).toEqual([["/v1/adds/add/answer", { yes: true }]]);
  await expect.poll(async () => (await mock.log()).length).toBeGreaterThan(0);
  await expect.poll(() => idOf(page, "fsn1").catch(() => null)).not.toBeNull();
  await expect(row).toHaveCount(1);
  await expect(row).toContainText("Getting ready");
  await mock.server("hello");
  await expect(sheet.locator('[data-slot="connect-state"]')).toContainText("fsn1 is connected.");
  // A server has a sign-in only where an agent runs on it.
  await expect(sheet.locator('[data-slot="connect-state"]').getByText("Its console now opens the sign-in.")).toHaveCount(mock.ourSessions ? 1 : 0);
  await readable(page, sheet, "the server is there");
  await noSidewaysScroll(page);
  expect(await page.evaluate(() => (window as unknown as { __sheet: string[] }).__sheet)).toEqual(["ways", "asks", "ready", "there"]);
  await expect(row).toHaveCount(1);
  await expect(lineOf(row)).toHaveText(on(mock));
  await sheet.getByRole("link", { name: "Open" }).click();
  await expect(page.locator('[data-slot="machine-page"] h1')).toHaveText("fsn1");
}

/**
 * The question on Home, for a page that was away while the line was used: the unlock when the last one is old, a refusal of
 * the hub in one line, a second page that follows, and a No.
 */
export async function serverAsksOnHome(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await mock.home("first");
  await mock.server("none");
  await openSignedIn(page, mock);
  await mock.offline(true);
  await expect(page.getByText(/offline|not answer/i).first()).toBeVisible({ timeout: 15_000 });
  const name = '<img src=x onerror="document.title=1">\u202Egpj';
  await mock.server("asks", { name });
  await mock.offline(false);
  const card = page.locator('[data-slot="need-card"]', { hasText: "console end with" });
  await expect(card.getByRole("heading", { name: QUESTION })).toBeVisible({ timeout: 20_000 });
  // The server's own name is only text, and what is hidden in it shows.
  await expect(card).toContainText('<img src=x onerror="document.title=1">U+202Egpj');
  await expect(card.locator("img")).toHaveCount(0);
  await expect(card).toContainText(/Yes asks for ./);
  await named(card);
  await readable(page, card, "the word on Home");
  await noSidewaysScroll(page);

  const other = await page.context().newPage();
  await other.goto("/#/machines?connect=1");
  await expect(connectOf(other).getByRole("heading", { name: QUESTION })).toBeVisible();

  // The hub's last place is taken meanwhile: one line says so, and the question stands.
  await mock.fail({ method: "POST", path: "/v1/adds/*", status: 409, code: "invalid_state", details: { state: "too_many", limit: 16 } });
  const yes = answerable(card, "Yes");
  await unlock(page, yes.tap);
  await expect(page.getByText("Your hub has 16 servers. Remove one first.")).toHaveCount(1);
  await expect(yes.answer).toBeEnabled();
  await answerable(card, "No").tap();
  await expect(card).toHaveCount(0);
  await expect(page.getByText("It was not let in. Make a new line.")).toBeVisible();
  // The other page has nothing to answer any more, and offers the ways again.
  await expect(connectOf(other).getByRole("heading", { name: QUESTION })).toHaveCount(0);
  await expect(connectOf(other)).toContainText("npx lunafold add user@server");
  await other.close();
  await page.getByRole("button", { name: "New line" }).click();
  await settled(connectOf(page));
  if (browserName === "chromium") expect(await page.title()).not.toBe("1");
}

/** A page with a line that was away the whole time says what the hub says, not what it knew; signing out leaves nothing of a line. */
export async function serverWhileAway(page: Page, mock: MockClient): Promise<void> {
  await mock.server("none");
  await openSignedIn(page, mock, "/#/machines?connect=1", { stepUp: true });
  const sheet = connectOf(page);
  const line = sheet.getByRole("group", { name: "The line for the server" });
  const make = async () => {
    await sheet.getByRole("button", { name: "No SSH? One line for the server itself" }).click();
    await sheet.getByRole("button", { name: /^Make the line with ./ }).click();
    // A page that does not know of the unlock of this session asks for it.
    const confirm = page.getByRole("dialog", { name: "Confirm it is you" });
    await expect(line.or(confirm).first()).toBeVisible();
    if (await confirm.isVisible()) await confirmStepUp(page);
    await expect(line).toBeVisible();
  };
  await make();
  // Signed out in another tab, this one keeps nothing of it.
  const other = await page.context().newPage();
  await other.goto("/#/settings");
  await signOut(other);
  await expect(signInButton(other)).toBeVisible();
  await expect(signInButton(page)).toBeVisible();
  await other.close();
  expect(await page.content()).not.toContain("lfe_");
  expect(await keptBy(page)).not.toContain("lfe_");

  await openAgain(page, mock);
  await make();
  await mock.offline(true);
  await mock.server("asks");
  await mock.server("in");
  await mock.server("hello");
  await mock.offline(false);
  await expect(sheet.locator('[data-slot="connect-state"]')).toContainText("fsn1 is connected.", { timeout: 20_000 });
  await expect(line).toHaveCount(0);
  await expect(sheet.getByRole("heading", { name: QUESTION })).toHaveCount(0);
  // That one is in, and the hub takes the next.
  await expect(sheet).toContainText("npx lunafold add user@server");
}

async function openAgain(page: Page, mock: MockClient): Promise<void> {
  await leaveApp(page);
  await openSignedIn(page, mock, "/#/machines?connect=1", { stepUp: true });
}

/** An add that stopped: a computer's has its command and its computer, a line's makes a new one, and one tap takes the card away. */
export async function stoppedAdds(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await mock.home("first");
  await mock.server("none");
  await mock.server("ssh", { name: "gpu-box", address: "ubuntu@203.0.113.7" });
  await openSignedIn(page, mock, "/#/machines", { stepUp: true });
  const row = machineRow(page, "gpu-box");
  await expect(row).toContainText("Getting ready");
  await expect(row.getByRole("link")).toHaveCount(0);
  await mock.server("stopped");
  await expect(row).toContainText("Stopped before it was ready");
  await row.getByRole("link").click();
  const sheet = connectOf(page);
  await settled(sheet);
  const card = sheet.locator('[data-slot="add-card"]');
  await expect(card).toContainText("Adding gpu-box stopped.");
  await expect(card).toContainText("On Studio MacBook");
  expect(await copied(page, card)).toBe("npx lunafold add ubuntu@203.0.113.7");
  await named(sheet);
  await readable(page, sheet, "an add that stopped");
  await keyboardReachesAll(page, sheet, browserName);
  await noSidewaysScroll(page);

  // Home has the same card, and one tap takes it away in both places.
  await page.goto("/#/");
  const need = page.locator('[data-slot="need-card"]', { hasText: "Adding gpu-box stopped." });
  await expect(need).toContainText("npx lunafold add ubuntu@203.0.113.7");
  await readable(page, need, "an add that stopped, on Home");
  await need.getByRole("button", { name: "Close", exact: true }).click();
  await expect(need).toHaveCount(0);
  await expect.poll(async () => (await mock.log()).filter((r) => r.method === "DELETE" && r.path.startsWith("/v1/adds/")).length).toBe(1);

  // One that came by a line has a new line behind its Try again.
  await mock.server("asks");
  await mock.server("stopped");
  const stopped = page.locator('[data-slot="need-card"]', { hasText: "Adding fsn1 stopped." });
  await stopped.getByRole("link", { name: "Try again" }).click();
  await settled(sheet);
  const again = sheet.getByRole("button", { name: /^Try again with ./ });
  await expect(again.locator("xpath=..")).not.toHaveCSS("pointer-events", "none");
  await again.click();
  const confirm = page.getByRole("dialog", { name: "Confirm it is you" });
  const line = sheet.getByRole("group", { name: "The line for the server" });
  await expect(line.or(confirm).first()).toBeVisible();
  if (await confirm.isVisible()) await confirmStepUp(page);
  await expect(line).toBeVisible();
  await expect(card).toHaveCount(0);

  // The server that a computer added stays when that computer goes, and the question says so.
  await mock.server("ssh", { name: "gpu-box" });
  await mock.server("in");
  await mock.server("hello");
  await page.goto(`/#/machines/${COMPUTER}`);
  await page.getByRole("button", { name: "Remove this computer" }).click();
  await expect(page.getByText("gpu-box, the server that it added, stays connected.")).toBeVisible();
}

const HOSTILE = ['<img src=x onerror="a()">', "\u202Egnp.exob\u202C box", "a-name-of-32-characters-is-so-long"].map((name) => name.slice(0, 32));

/**
 * Several servers, each with its own name, state and button: gpu-box is on, build-box is off, web-1 is being added. What the
 * owner does with one changes that one alone, the new one keeps its row until it is there, and no two have one name.
 */
export async function severalServers(page: Page, mock: MockClient, browserName: string, pictures: string): Promise<void> {
  await mock.home("first");
  await mock.server("none");
  for (const name of ["gpu-box", "build-box"]) for (const does of ["ssh", "in", "hello"] as const) await mock.server(does, { name });
  await openSignedIn(page, mock, "/#/machines");
  const [gpu, build] = [await idOf(page, "gpu-box"), await idOf(page, "build-box")];
  await mock.power({ state: "on" }, gpu);
  await mock.power({ state: "off" }, build);
  await mock.server("ssh", { name: "web-1" });
  const row = (name: string) => machineRow(page, name);
  const button = (name: string, does: "Start" | "Stop") => row(name).getByRole("button", { name: `${does} ${name}`, exact: true });
  await expect(row("web-1")).toContainText("Getting ready");
  await expect(row("build-box")).toContainText("Off");
  await expect(button("gpu-box", "Stop")).toBeVisible();
  await expect(page.locator('[data-slot="connect-row"]')).toBeVisible();
  expect(await list(page).locator('[data-slot="machine-row"] h2, [data-slot="machine-row"] h3').allTextContents()).toEqual(["Studio MacBook", "MacBook Air", "gpu-box", "build-box", "web-1"]);
  await readable(page, list(page), "three servers");
  await named(list(page));
  await noSidewaysScroll(page);
  if (SHOTS_DIR && !mock.ourSessions) await shot(page, pictures);
  await keyboardReachesAll(page, list(page), browserName);

  // A start of the one that is off, while the hub says something new of the other.
  await mock.delay(1500, { method: "POST" });
  await mock.clearLog();
  await unlock(page, () => button("build-box", "Start").click());
  await expect(row("build-box")).toContainText("Starting");
  await mock.server("in", { name: "web-1" });
  await expect(button("gpu-box", "Stop")).toBeVisible();
  await expect(row("build-box")).toContainText("Starting");
  await expect.poll(async () => (await mock.log()).filter((r) => r.path.startsWith("/v1/machine")).map((r) => r.path)).toEqual([`/v1/machines/${build}/start`]);
  await mock.delay(0);
  await mock.power({ state: "on" }, build);
  await expect(button("build-box", "Stop")).toBeVisible();

  // The new one is there, in the row that it had all the time.
  await row("web-1").evaluate((el) => Object.assign(window, { __row: el }));
  await expect.poll(() => idOf(page, "web-1").catch(() => null)).not.toBeNull();
  await mock.server("hello", { name: "web-1" });
  await expect(row("web-1")).toContainText(on(mock));
  expect(await row("web-1").evaluate((el) => (window as unknown as { __row: Element }).__row === el)).toBe(true);

  // A stop that the hub refuses is taken back, there alone.
  await mock.fail({ method: "POST", path: `/v1/machines/${gpu}/stop`, status: 409, code: "machine_always_on" });
  await button("gpu-box", "Stop").click();
  await expect(page.getByText(/^Not stopped\. /)).toHaveCount(1);
  await expect(button("gpu-box", "Stop")).toBeVisible();
  await expect(button("build-box", "Stop")).toBeVisible();

  // No two machines have one name, however it is written.
  await page.goto(`/#/machines/${build}`);
  const title = page.locator('[data-slot="machine-page"] h1');
  await expect(title).toHaveText("build-box");
  await page.getByRole("button", { name: "Rename" }).click();
  const sheet = page.getByRole("dialog", { name: "Rename this server" });
  await sheet.getByRole("textbox").fill("GPU-box");
  await sheet.getByRole("button", { name: "Save" }).click();
  await expect(page.getByText("Not renamed. Another machine has this name.")).toHaveCount(1);
  await expect(title).toHaveText("build-box");

  // Removed, it is gone, also from a page that has it open, and the two others stay as they are.
  const other = await page.context().newPage();
  await other.goto(`/#/machines/${build}`);
  await expect(other.locator('[data-slot="machine-page"] h1')).toHaveText("build-box");
  await page.getByRole("button", { name: "Remove this server" }).click();
  const question = page.getByRole("alertdialog", { name: "Remove build-box?" });
  await expect(question).toContainText("Its files");
  if (!mock.ourSessions) await expect(question).toContainText("A job that runs there stops. Its files stay on it.");
  // The unlock for the start was a moment ago.
  await question.getByRole("button", { name: /^Remove with / }).click();
  await expect(page).toHaveURL(/#\/machines$/);
  await expect(row("build-box")).toHaveCount(0);
  await expect(button("gpu-box", "Stop")).toBeVisible();
  await expect(row("web-1")).toContainText(on(mock));
  await expect(other.getByText("This machine is gone.")).toBeVisible();
  await other.close();

  // As many as a hub takes, with names that try to be more than text.
  const names = [...HOSTILE, ...Array.from({ length: 11 }, (_, i) => `box-${i + 1}`)];
  for (const name of names) for (const does of ["ssh", "in", "hello"] as const) await mock.server(does, { name });
  await expect(list(page).locator('[data-slot="machine-row"]')).toHaveCount(18);
  await expect(list(page).locator("img")).toHaveCount(0);
  await expect(page.locator('[data-slot="connect-row"]')).toContainText("Add a computer");
  await page.mouse.move(1, 1);
  await readable(page, list(page), "sixteen servers");
  await noSidewaysScroll(page);
}

/** The pictures of adding a server: the sheet, the line, the word in the sheet and on Home, and an add that stopped. */
export async function addPictures(page: Page, mock: MockClient, size: Size, scheme: "dark" | "light"): Promise<void> {
  const name = (scene: string) => join(SHOTS_DIR, `add-${scene}-${size.width}-${scheme}.png`);
  const take = async (scene: string) => {
    await page.mouse.move(1, 1);
    await page.waitForTimeout(500);
    await page.screenshot({ path: name(scene), animations: "disabled" });
  };
  await leaveApp(page);
  await mock.reset();
  await page.context().clearCookies();
  await page.evaluate(() => localStorage.clear());
  await page.setViewportSize(size);
  await page.emulateMedia({ colorScheme: scheme });
  await mock.home("first");
  await mock.server("none");
  await signInOn(page, size);
  await page.goto("/#/machines?connect=1");
  const sheet = connectOf(page);
  await settled(sheet);
  await take("sheet");
  await sheet.getByRole("button", { name: "No SSH? One line for the server itself" }).click();
  await take("sheet-line");
  await sheet.getByRole("button", { name: /^Make the line with ./ }).click();
  await expect(sheet.getByRole("group", { name: "The line for the server" })).toBeVisible();
  await take("line");
  await mock.server("asks");
  await expect(sheet.getByRole("heading", { name: QUESTION })).toBeVisible();
  await take("word");
  await page.keyboard.press("Escape");
  await take("list-asks");
  await page.goto("/#/");
  await expect(page.getByRole("heading", { name: QUESTION })).toBeVisible();
  await take("word-home");
  await answerable(page, "Yes").tap();
  await page.goto("/#/machines");
  await expect(page.locator('[data-slot="machine-row"]', { hasText: "fsn1" })).toContainText("Getting ready");
  await take("list-ready");
  await mock.server("none");
  await mock.server("ssh", { name: "gpu-box", address: "ubuntu@203.0.113.7" });
  await mock.server("stopped");
  await page.goto("/#/machines?connect=1");
  await expect(sheet.locator('[data-slot="add-card"]')).toBeVisible();
  await settled(sheet);
  await take("stopped");
  await page.goto("/#/");
  await expect(page.getByRole("heading", { name: "Adding gpu-box stopped." })).toBeVisible();
  await take("stopped-home");
}
