import type { Page } from "@playwright/test";
import example from "../../../contracts/examples/push/AddPushAddressRequest.google.json" with { type: "json" };
import approval from "../../../contracts/examples/push/PushMessage.device.json" with { type: "json" };
import permission from "../../../contracts/examples/push/PushMessage.permission.json" with { type: "json" };
import { expect, openSignedIn, test, type MockClient } from "./fixtures.ts";
import { S_LAPTOP, S_LONG, S_MAIN } from "./mock/ids.ts";
import { chat, workingLine } from "./shell-cases.ts";
import { keyboardReachesAll, LAPTOP, noSidewaysScroll, PHONE, readable, shot, SHOTS_DIR, type Size } from "./status-cases.ts";

// Notifications (push.md §4, §8) in the two phone browsers. Chromium has the Push API: the tests give the permission and
// stand in for its push service, and hand a push to the service worker as that service would. WebKit here is a tab on an
// iPhone, as it is there: without the Push API, so with the Home Screen step.

test.use({
  viewport: PHONE,
  serviceWorkers: "allow",
  // The small Chromium of the other specs shows no notifications; the whole one does, also without a window.
  channel: async ({ browserName }, use) => use(browserName === "chromium" ? "chromium" : undefined),
});

/** Runs in the page: the browser's push service. It keeps one subscription, also over a reload, as a browser does. */
function pushService({ endpoint, keys }: typeof example): void {
  if (typeof PushManager === "undefined") return;
  const KEPT = "__e2e_subscription";
  const subscription = (key: string) => ({
    options: { applicationServerKey: Uint8Array.from(atob(key.replace(/-/g, "+").replace(/_/g, "/")), (c) => c.charCodeAt(0)).buffer },
    toJSON: () => ({ endpoint, expirationTime: null, keys }),
    unsubscribe: async () => (localStorage.removeItem(KEPT), true),
  });
  Object.assign(PushManager.prototype, {
    getSubscription: async () => (localStorage.getItem(KEPT) ? subscription(localStorage.getItem(KEPT)!) : null),
    subscribe: async (o: { applicationServerKey: string }) => (localStorage.setItem(KEPT, o.applicationServerKey), subscription(o.applicationServerKey)),
  });
}

test.beforeEach(async ({ page, context, browserName }) => {
  if (browserName === "chromium") await context.grantPermissions(["notifications"]);
  await page.addInitScript(pushService, example);
});

const card = (page: Page) => page.getByRole("region", { name: "Notifications", exact: true });
const calls = async (mock: MockClient) => (await mock.log()).filter((r) => r.path.startsWith("/v1/push") && r.method !== "GET").map((r) => [`${r.method} ${r.path}`, r.body]);

/** Opens Settings with notifications on in this browser. */
async function turnedOn(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/more/settings");
  // The worker is there once it runs; a tap before that says "Not ready yet".
  await page.evaluate(() => navigator.serviceWorker.ready.then(() => undefined));
  await card(page).getByRole("button", { name: "Turn on notifications" }).click();
  await expect(card(page).getByRole("button", { name: "Send a test" })).toBeVisible();
}

/** What the tests use of the service worker's own world. */
interface WorkerWorld {
  registration: ServiceWorkerRegistration;
  ServiceWorkerRegistration: { prototype: ServiceWorkerRegistration };
  WindowClient: { prototype: object };
  clients: object;
  PushEvent: new (type: string) => Event;
  NotificationEvent: new (type: string, init: object) => Event;
  dispatchEvent(e: Event): boolean;
  /** How many notifications it has put up. */
  __shown?: number;
}

/**
 * Hands a push to the service worker, as the browser does once its push service brought one, and waits until the
 * notification is up. Only then may a test read the list: Chromium forgets a notification that it is asked about while
 * it puts it up.
 */
async function deliver(page: Page, message: unknown): Promise<void> {
  const [worker] = page.context().serviceWorkers();
  const count = () => worker!.evaluate(() => (globalThis as unknown as WorkerWorld).__shown ?? 0);
  await worker!.evaluate(() => {
    const sw = globalThis as unknown as WorkerWorld;
    if (sw.__shown !== undefined) return;
    sw.__shown = 0;
    const { showNotification } = sw.ServiceWorkerRegistration.prototype;
    sw.ServiceWorkerRegistration.prototype.showNotification = async function (...args) {
      await showNotification.apply(this, args);
      sw.__shown!++;
    };
  });
  const before = await count();
  const cdp = await page.context().newCDPSession(page);
  const registrations: string[] = [];
  cdp.on("ServiceWorker.workerRegistrationUpdated", (e) => registrations.push(...e.registrations.map((r) => r.registrationId)));
  await cdp.send("ServiceWorker.enable");
  await expect.poll(() => registrations.length).toBeGreaterThan(0);
  await cdp.send("ServiceWorker.deliverPushMessage", { origin: new URL(page.url()).origin, registrationId: registrations[0]!, data: typeof message === "string" ? message : JSON.stringify(message) });
  await expect.poll(count).toBe(before + 1);
}

const shown = (page: Page) => page.evaluate(async () => (await (await navigator.serviceWorker.ready).getNotifications()).map((n) => `${n.title}: ${n.body}`).sort());

/** Taps the shown notification, and says what the worker did. Only a real tap may focus or open a window: both are noted. */
async function tap(page: Page): Promise<string[]> {
  const [worker] = page.context().serviceWorkers();
  return worker!.evaluate(async () => {
    const sw = globalThis as unknown as WorkerWorld;
    const did: string[] = [];
    Object.assign(sw.WindowClient.prototype, { focus: async () => void did.push("focus") });
    Object.assign(sw.clients, { openWindow: async (path: string) => void did.push(`open ${path}`) });
    const [notification] = await sw.registration.getNotifications();
    const event = new sw.NotificationEvent("notificationclick", { notification });
    // An event made by a script takes no waitUntil.
    let work: Promise<unknown> | undefined;
    Object.defineProperty(event, "waitUntil", { value: (p: Promise<unknown>) => (work = p) });
    sw.dispatchEvent(event);
    await work;
    return [...did, `${(await sw.registration.getNotifications()).length} left`];
  });
}

/** The page goes to the back or comes to the front, as an app on a phone does. */
const front = (page: Page, visible: boolean) =>
  page.evaluate((v) => {
    Object.defineProperty(document, "visibilityState", { configurable: true, get: () => (v ? "visible" : "hidden") });
    document.dispatchEvent(new Event("visibilitychange"));
  }, visible);

test.describe("a browser with the Push API", () => {
  test.skip(({ browserName }) => browserName !== "chromium", "WebKit here is a tab on an iPhone");

  test("one tap turns it on; then a test, the two switches and Turn off", async ({ page, mock }) => {
    await turnedOn(page, mock);
    const [mine] = (await mock.push()).addresses;
    expect(await calls(mock)).toEqual([["POST /v1/push/addresses", example]]);
    expect(mine?.endpoint).toBe(example.endpoint);
    await expect(page.getByRole("status").filter({ hasText: "This phone rings now." })).toBeVisible();

    await card(page).getByRole("button", { name: "Send a test" }).click();
    await expect(card(page).getByText("Sent. Nothing there?")).toBeVisible();
    const long = card(page).getByRole("checkbox", { name: /When a long job ends/ });
    await long.uncheck();
    await expect.poll(async () => (await mock.push()).finished).toBe(false);
    expect((await calls(mock)).slice(1)).toEqual([
      ["POST /v1/push/test", { pushId: mine!.pushId }],
      ["PATCH /v1/push", { finished: false }],
    ]);

    // The next opening sends the same address again and asks for nothing.
    await mock.clearLog();
    await page.reload();
    await expect(card(page).getByRole("button", { name: "Turn off" })).toBeVisible();
    await expect(long).not.toBeChecked();
    await expect(card(page).getByRole("checkbox", { name: /When a session needs me/ })).toBeChecked();
    expect((await calls(mock))[0]).toEqual(["POST /v1/push/addresses", example]);
    expect((await mock.push()).addresses.map((a) => a.pushId)).toEqual([mine!.pushId]);

    await card(page).getByRole("button", { name: "Turn off" }).click();
    await expect(card(page).getByRole("button", { name: "Turn on notifications" })).toBeVisible();
    expect((await mock.push()).addresses).toEqual([]);
  });

  test("the service worker shows a push, one for a session, and something for a push it cannot read; opening the app clears them", async ({ page, mock }) => {
    await turnedOn(page, mock);
    await deliver(page, permission);
    expect(await shown(page)).toEqual(["shop on build-box: Claude asks before it runs a command."]);
    // A newer one of the same session takes its place.
    await deliver(page, { ...permission, notification: { ...permission.notification, body: "Claude asks you a question." } });
    expect(await shown(page)).toEqual(["shop on build-box: Claude asks you a question."]);
    await deliver(page, "not a message");
    expect(await shown(page)).toEqual(["Lunafold: Open the app to see what is new.", "shop on build-box: Claude asks you a question."]);
    // Safari can hand the worker the notification it is about to show: that one stays as it is.
    const [worker] = page.context().serviceWorkers();
    const asked = await worker!.evaluate(() => {
      const sw = globalThis as unknown as WorkerWorld;
      let asked = 0;
      Object.defineProperty(sw.registration, "showNotification", { configurable: true, value: async () => void asked++ });
      sw.dispatchEvent(Object.defineProperty(new sw.PushEvent("push"), "notification", { value: { title: "shop on build-box" } }));
      Reflect.deleteProperty(sw.registration, "showNotification");
      return asked;
    });
    expect(asked).toBe(0);
    await front(page, false);
    await front(page, true);
    await expect.poll(() => shown(page)).toEqual([]);
  });

  test("a tap brings the open app to the session with what is typed kept; an approval gets its own page", async ({ page, mock, baseURL }) => {
    await turnedOn(page, mock);
    await page.goto(chat(S_LONG));
    await page.getByLabel("Message").fill("half a prompt");
    const at = (message: typeof permission) => ({ ...message, notification: { ...message.notification, navigate: message.notification.navigate.replace(/^https:\/\/[^/]+/, baseURL!) } });
    await deliver(page, at(permission));
    expect(await tap(page)).toEqual(["focus", "0 left"]);
    await expect(page).toHaveURL(new RegExp(`/#/s/${S_MAIN}$`));
    await expect(page.getByRole("region", { name: "Permission request" })).toBeVisible();
    await page.goBack();
    await expect(page.getByLabel("Message")).toHaveValue("half a prompt");

    await deliver(page, at(approval));
    expect(await tap(page)).toEqual(["open /approve#atr_01mb2k7q4r8s9t0v1w2x3y4z5c", "0 left"]);
    await expect(page).toHaveURL(new RegExp(`/#/s/${S_LONG}$`));
    // A push that names another site leads to the app's first screen.
    await deliver(page, permission);
    expect(await tap(page)).toEqual(["focus", "0 left"]);
    await expect(page).toHaveURL(/\/#\/$/);
  });

  for (const size of [PHONE, LAPTOP]) {
    test(`the card in Settings reads well and answers to the keyboard, ${size.width} wide`, async ({ page, mock, browserName }) => {
      await page.setViewportSize(size);
      await otherBrowsers(mock);
      await turnedOn(page, mock);
      await expect(card(page).getByRole("listitem")).toHaveCount(2);
      await noSidewaysScroll(page);
      await readable(page, card(page), "notifications");
      await keyboardReachesAll(page, card(page), browserName);
      // Both switches, which hold on every device, stand under their heading.
      await expect(card(page).getByRole("group", { name: "On every device" }).getByRole("checkbox")).toHaveCount(2);
      const phone = card(page).getByRole("listitem").filter({ hasText: "Safari on iPhone" });
      await phone.getByRole("button", { name: "Remove" }).click();
      await expect(card(page).getByRole("listitem")).toHaveCount(1);
      // Removed for good: the router keeps its id, so that the phone turns itself off and does not come back.
      const { addresses, removed } = await mock.push();
      expect([addresses.length, removed]).toEqual([2, ["psh_01mbtz5h9m0c4t8q2w6x1y3e7r"]]);
      expect((await mock.log()).filter((r) => r.method === "DELETE").map((r) => r.query)).toEqual(["?off=1"]);
      await expect(card(page)).not.toContainText("rings again");
    });
  }

  test("removed in another browser, it turns itself off at its next opening and stays off; with both switches off nothing says On", async ({ page, mock }) => {
    await turnedOn(page, mock);
    const on = card(page).getByText("On", { exact: true });
    await expect(on).toBeVisible();
    for (const name of [/When a session needs me/, /When a long job ends/]) await card(page).getByRole("checkbox", { name }).uncheck();
    await expect(card(page)).toContainText("Nothing rings while both switches are off.");
    await expect(on).toHaveCount(0);
    await card(page).getByRole("checkbox", { name: /When a session needs me/ }).check();
    await expect(on).toBeVisible();

    const [mine] = (await mock.push()).addresses;
    await mock.push({ addresses: [], removed: [mine!.pushId] });
    await mock.clearLog();
    await page.reload();
    await expect(card(page).getByRole("button", { name: "Turn on notifications" })).toBeVisible();
    await expect.poll(async () => (await mock.push()).removed).toEqual([]);
    expect(await calls(mock)).toEqual([[`DELETE /v1/push/addresses/${mine!.pushId}`, null]]);
    // The next opening leaves it off: no new address.
    await page.reload();
    await expect(card(page).getByRole("button", { name: "Turn on notifications" })).toBeVisible();
    expect([(await mock.push()).addresses, (await calls(mock)).length]).toEqual([[], 1]);
  });

  test("signing out ends this browser's subscription, also when the router does not hear of it", async ({ page, mock }) => {
    await turnedOn(page, mock);
    const subscribed = () => page.evaluate(async () => (await (await navigator.serviceWorker.ready).pushManager.getSubscription()) !== null);
    expect(await subscribed()).toBe(true);
    await mock.fail({ method: "POST", path: "/v1/auth/logout", status: 503, code: "unavailable", times: 5 });
    await page.goto("/#/more");
    await page.getByRole("button", { name: "Sign out" }).click();
    await expect(page.getByRole("button", { name: "Sign in with passkey" })).toBeVisible();
    expect(await subscribed()).toBe(false);
    expect(await page.evaluate(() => localStorage.getItem("lunafold.push"))).toBeNull();
  });
});

/** The page goes to the back, something rings for a session, and the page comes to the front. */
async function ringsInTheBack(page: Page, mock: MockClient, id: string, open: string[] = []): Promise<void> {
  await front(page, false);
  await page.waitForTimeout(20);
  await mock.push({ last: { at: Date.now(), path: chat(id) }, open: [chat(id), ...open] });
  await page.waitForTimeout(20);
  await mock.clearLog();
  await front(page, true);
  await expect.poll(async () => (await mock.log()).some((r) => r.path === "/v1/push")).toBe(true);
}

test.describe("the app on an iPhone's Home Screen, which rings", () => {
  // Chromium has the Push API here and WebKit has not: it stands in with the iPhone's name and its Home Screen mark.
  test.skip(({ browserName }) => browserName !== "chromium", "needs the Push API");
  test.use({ userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 27_3 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148" });

  test("coming to the front it goes to what rang meanwhile, but not from a half written prompt or a session that waits too", async ({ page, mock }) => {
    await page.addInitScript(() => Object.defineProperty(navigator, "standalone", { configurable: true, value: true }));
    await turnedOn(page, mock);
    await page.goto("/#/");
    await ringsInTheBack(page, mock, S_MAIN);
    await expect(page).toHaveURL(new RegExp(`/#/s/${S_MAIN}$`));
    await page.getByLabel("Message").fill("half a prompt");
    await ringsInTheBack(page, mock, S_LONG);
    await page.waitForTimeout(200);
    await expect(page).toHaveURL(new RegExp(`/#/s/${S_MAIN}$`));
    // Sent, but this session waits for its owner too: the tap can have meant it.
    await page.getByLabel("Message").fill("");
    await ringsInTheBack(page, mock, S_LONG, [chat(S_MAIN)]);
    await page.waitForTimeout(200);
    await expect(page).toHaveURL(new RegExp(`/#/s/${S_MAIN}$`));
    // Answered: the next one is shown. An app that iOS ended starts at its first page, and still knows.
    await front(page, false);
    await page.waitForTimeout(20);
    await mock.push({ last: { at: Date.now(), path: chat(S_LONG) }, open: [chat(S_LONG)] });
    await page.goto("/__mock/blank");
    await page.goto("/");
    await expect(page).toHaveURL(new RegExp(`/#/s/${S_LONG}$`));
  });
});

test("everywhere else a tap finds its page, and the page never moves by itself", async ({ page, mock, browserName }) => {
  // Chromium is an Android phone that rings; WebKit is a tab on an iPhone, which cannot.
  if (browserName === "chromium") await turnedOn(page, mock);
  else await openSignedIn(page, mock);
  await page.goto(chat(S_MAIN));
  await expect(page.getByLabel("Message")).toBeVisible();
  await ringsInTheBack(page, mock, S_LONG);
  await page.waitForTimeout(200);
  await expect(page).toHaveURL(new RegExp(`/#/s/${S_MAIN}$`));
  // Nor after a new start at the first page.
  await front(page, false);
  await page.waitForTimeout(20);
  await mock.push({ last: { at: Date.now(), path: chat(S_LONG) } });
  await page.goto("/__mock/blank");
  await page.goto("/");
  await expect(page.locator('[data-slot="session-row"]').first()).toBeVisible();
  await page.waitForTimeout(200);
  await expect(page).toHaveURL(/\/(#\/)?$/);
});

test("a phone that does not ring says so once, with the step that is missing", async ({ page, mock, browserName }) => {
  const iphone = browserName === "webkit";
  const says = page.getByRole("region", { name: `This ${iphone ? "iPhone" : "phone"} does not ring yet` });
  await openSignedIn(page, mock);
  await expect(page.locator('[data-slot="session-row"]').first()).toBeVisible();
  // Nothing rang so far.
  await expect(says).toHaveCount(0);
  await mock.push({ last: { at: Date.now(), path: null } });
  await page.reload();
  await expect(says).toBeVisible();
  if (iphone) await expect(says.getByRole("listitem")).toHaveText([/^Tap Share , then Add to Home Screen/, /^Open Lunafold from your Home Screen, sign in/]);
  // Why the steps, before them.
  if (iphone) await expect(says.locator("p")).toHaveText("An iPhone rings only from the Home Screen.");
  await expect(says.getByRole("button")).toHaveText(iphone ? [""] : ["", "Turn on notifications"]);
  await noSidewaysScroll(page);
  await readable(page, says, "phone card");
  await says.getByRole("button", { name: "Close" }).click();
  await expect(says).toHaveCount(0);
  await page.reload();
  await expect(page.locator('[data-slot="session-row"]').first()).toBeVisible();
  await expect(says).toHaveCount(0);
  // Settings has the step for good.
  await page.goto("/#/more/settings");
  if (iphone) await expect(card(page)).toContainText("Add to Home Screen");
  await expect(card(page).getByRole("button", { name: "Turn on notifications" })).toHaveCount(iphone ? 0 : 1);
});

test("the page tells the router what it shows, when it is touched and when it goes to the back", async ({ page, mock }) => {
  const told = async () => (await mock.frames()).filter((f) => f.type === "viewer.screen").map((f) => [f.sessionId, f.visible]);
  await openSignedIn(page, mock);
  await expect.poll(told).toEqual([[null, true]]);
  await page.locator('[data-slot="session-row"]', { hasText: "Long refactor" }).click();
  await expect.poll(told).toEqual([[null, true], [S_LONG, true]]);
  await front(page, false);
  await expect.poll(told).toEqual([[null, true], [S_LONG, true], [S_LONG, false]]);
  // A new connection hears it again, with the age of the last touch.
  await page.waitForTimeout(50);
  await mock.closeViewers(1001);
  await expect.poll(async () => (await told()).length).toBe(4);
  const last = (await mock.frames()).filter((f) => f.type === "viewer.screen").at(-1)!;
  expect(last).toMatchObject({ sessionId: S_LONG, visible: false });
  expect(last.touchedAgoMs).toBeGreaterThanOrEqual(50);
  expect(last).not.toHaveProperty("id");
});

test("a question that only the terminal takes says where to answer it, and counts as waiting", async ({ page, mock }) => {
  await openSignedIn(page, mock);
  const count = page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: /Sessions/ }).locator('[data-slot="nav-count"]');
  await expect(count).toHaveText("3");
  await mock.patchSession(S_LONG, { state: "awaiting_permission", terminalAsk: "question", kind: "tui", where: "laptop", runnerDeviceId: "dev_01m2h6rpe8nq3q1hhw4qwhkr9d" });
  await expect(count).toHaveText("4");
  await page.goto(chat(S_LONG));
  await expect(workingLine(page)).toHaveText("Claude is waiting for you. Answer in the terminal on Studio MacBook.");
  await mock.patchSession(S_LONG, { state: "running", terminalAsk: undefined });
  await expect(workingLine(page)).not.toContainText("terminal on");
  await page.goto(chat(S_LAPTOP));
  await expect(workingLine(page)).toHaveText("Claude is waiting for you");
});

/** Two other browsers of the owner, one with an address that its push service refused. */
async function otherBrowsers(mock: MockClient): Promise<void> {
  const DAY = 86_400_000;
  const other = { webSessionId: null, endpoint: "https://web.push.apple.com/other" };
  await mock.push({
    addresses: [
      { ...other, pushId: "psh_01mbtz5h9m0c4t8q2w6x1y3e7r", userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 27_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/27.2 Mobile/15E148 Safari/604.1", seenAt: Date.now() - 3 * 3_600_000 },
      { ...other, pushId: "psh_01mbtzk2v7n5d9s3a8b4f6g0hj", userAgent: "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/145.0.0.0 Safari/537.36", seenAt: Date.now() - 6 * DAY, refused: true },
    ],
  });
}

// `LF_SHOTS_DIR=<dir> npx playwright test push -g pictures` writes them.
test.describe("pictures", () => {
  test.skip(SHOTS_DIR === "", "LF_SHOTS_DIR=<dir> writes them");
  const COMPUTER = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/160.0.0.0 Safari/537.36";

  for (const [size, computer] of [[PHONE, false], [LAPTOP, true]] as Array<[Size, boolean]>) {
    test.describe(`${size.width}`, () => {
      test.use({ viewport: size, deviceScaleFactor: 2, ...(computer ? { userAgent: COMPUTER, isMobile: false, hasTouch: false } : {}) });

      test(`notifications at ${size.width}`, async ({ page, mock, browserName }) => {
        test.skip(computer && browserName === "webkit", "a phone only");
        test.setTimeout(120_000);
        const system = browserName === "webkit" ? "iphone" : computer ? "computer" : "android";
        for (const scheme of ["light", "dark"] as const) {
          const name = (scene: string) => `${scene}-${system}-${size.width}-${scheme}`;
          await page.emulateMedia({ colorScheme: scheme });
          await page.goto("/__mock/blank");
          await page.evaluate(() => localStorage.clear());
          await page.context().clearCookies();
          await mock.reset();
          await mock.demo();
          await mock.push({ last: { at: Date.now(), path: null } });
          await openSignedIn(page, mock);
          await expect(page.locator('[data-slot="session-row"]').first()).toBeVisible();
          if (!computer) await expect(page.locator('[data-slot="phone-card"]')).toBeVisible();
          await shot(page, name("home"));
          await page.goto("/#/more/settings");
          await expect(card(page).locator("ol, button").first()).toBeVisible();
          await shot(page, name("settings-off"));
          if (browserName === "webkit") continue;
          await otherBrowsers(mock);
          await page.reload();
          await page.evaluate(() => navigator.serviceWorker.ready.then(() => undefined));
          await card(page).getByRole("button", { name: "Turn on notifications" }).click();
          await card(page).getByRole("button", { name: "Send a test" }).click();
          await expect(card(page).getByText("Sent. Nothing there?")).toBeVisible();
          await expect(page.locator('[data-slot="toast"]')).toHaveCount(0, { timeout: 10_000 });
          await shot(page, name("settings-on"));
          await mock.patchSession(S_LONG, { state: "awaiting_permission", terminalAsk: "question", kind: "tui", where: "laptop", runnerDeviceId: "dev_01m2h6rpe8nq3q1hhw4qwhkr9d" });
          await page.goto(chat(S_LONG));
          await expect(workingLine(page)).toContainText("Answer in the terminal on");
          await shot(page, name("chat-terminal"));
        }
      });
    });
  }
});
