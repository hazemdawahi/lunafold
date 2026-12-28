import type { Page } from "@playwright/test";
import { expect, firstScreen, onBothSides, openSignedIn, signInButton, test, toPlace } from "./fixtures.ts";

// COULD: the service worker keeps the app shell, so the installed app opens offline and says the hub is away.

test.use({ serviceWorkers: "allow" });

/** The service worker runs the page, and a load under it has filled its cache with what the page starts with. */
async function shellKept(page: Page, ready: () => Promise<void>): Promise<void> {
  await expect.poll(() => page.evaluate(() => navigator.serviceWorker.controller !== null), { timeout: 10_000 }).toBe(true);
  await page.reload();
  await ready();
}

/** The files that the service worker has kept. */
const kept = (page: Page) => page.evaluate(async () => (await Promise.all((await caches.keys()).map(async (name) => (await caches.open(name)).keys()))).flat().map((r) => new URL(r.url).pathname));

/** The files that this visit has loaded and the service worker does not have. */
async function notKept(page: Page): Promise<string[]> {
  const loaded = await page.evaluate(() => performance.getEntriesByType("resource").map((r) => new URL(r.name).pathname));
  const have = new Set(await kept(page));
  return loaded.filter((path) => path.startsWith("/assets/") && !have.has(path));
}

test("the app shell opens offline from the service worker cache", async ({ page, context, mock }) => {
  const signIn = () => expect(signInButton(page)).toBeVisible();
  const alert = page.getByRole("alert");
  await page.goto("/");
  await signIn();
  await shellKept(page, signIn);
  await context.setOffline(true);
  await page.reload();
  await expect(alert).toContainText("Your hub could not be reached.");
  // The network is back: the page finds that out by itself.
  await context.setOffline(false);
  await expect(alert).toBeHidden();
  await signIn();

  // Only the hub was away. The button asks at once; the alert stays until the hub has answered.
  await mock.offline(true);
  await page.reload();
  await expect(alert).toContainText("Your hub could not be reached.");
  const asked = page.waitForRequest((r) => new URL(r.url()).pathname === "/v1/auth/me");
  await page.getByRole("button", { name: "Try again" }).click();
  await asked;
  await expect(alert).toContainText("Your hub could not be reached.");
  await mock.offline(false);
  await expect(alert).toBeHidden();
  await signIn();
});

onBothSides(() => {
  test("one visit is enough: after it the app opens without a net, at once on a slow one, and never as another page", async ({ page, mock }) => {
    test.setTimeout(60_000);
    const list = firstScreen(page, mock);
    await mock.home("busy");
    // Files that the page asked for at its start are still on their way when the worker takes over: they come past it too.
    await mock.delay(3000, { path: "/assets/waiting-*" });
    await openSignedIn(page, mock);
    await expect(list).toBeVisible();
    // The worker came after the page had loaded, and has kept all that the page loaded: no second visit is needed.
    await expect.poll(() => page.evaluate(() => navigator.serviceWorker.controller !== null), { timeout: 10_000 }).toBe(true);
    await expect.poll(() => page.evaluate(() => localStorage.getItem("lunafold.last") !== null), { timeout: 10_000 }).toBe(true);
    for (const file of ["/assets/waiting-", "/assets/machines-"]) await expect.poll(async () => (await kept(page)).some((path) => path.startsWith(file)), { timeout: 15_000 }).toBe(true);
    await expect.poll(() => notKept(page), { timeout: 10_000 }).toEqual([]);
    await mock.offline(true);
    await page.reload();
    await expect(list).toBeVisible();
    // So does the next place.
    await toPlace(page, mock, "Machines").click();
    await expect(page.locator('[data-slot="machines-screen"]')).toBeVisible();
    await page.goto("/#/");
    await expect(list).toBeVisible();
    await mock.offline(false);

    // A hotel's network answers with a page of its own. It shows, as it has to be signed in to, and is not kept as ours.
    await mock.fail({ method: "GET", path: "/", status: 200, code: "Hotel network" });
    await page.reload();
    await expect(page.getByRole("heading", { name: "Hotel network" })).toBeVisible();
    await mock.offline(true);
    await page.reload();
    await expect(list).toBeVisible();
    await mock.offline(false);

    // The page itself takes 20 s to come: after a moment the kept one shows instead.
    await mock.delay(20_000, { path: "/" });
    const from = Date.now();
    await page.reload();
    await expect(list).toBeVisible();
    expect(Date.now() - from).toBeLessThan(8_000);
  });

  test("signed in, the app opens offline with what it showed last time and says so in one quiet line", async ({ page, mock }) => {
    const list = firstScreen(page, mock);
    const titles = () => (mock.ourSessions ? list.locator("[data-row-link]") : page.locator('[data-slot="workspace-screen"] [data-slot="project-row"]')).allTextContents();
    const line = page.locator('[data-slot="offline-line"]');
    await mock.home("busy");
    await openSignedIn(page, mock);
    await expect(list).toBeVisible();
    await shellKept(page, () => expect(list).toBeVisible());
    // Once it is idle the page downloads the places that the next tap may open, and the service worker keeps them.
    await expect.poll(async () => (await kept(page)).some((path) => path.startsWith("/assets/machines-")), { timeout: 15_000 }).toBe(true);
    const before = await titles();
    expect(before.length).toBeGreaterThan(1);

    await mock.offline(true);
    await page.reload();
    await expect(list).toBeVisible();
    expect(await titles()).toEqual(before);
    await expect(line).toHaveCount(1);
    await expect(line).toContainText("Offline. This is how it was at");
    await expect(page.getByRole("alert")).toHaveCount(0);
    // Another place opens too, with the same line.
    await toPlace(page, mock, "Machines").click();
    await expect(page.locator('[data-slot="machines-screen"]')).toBeVisible();
    await expect(line).toHaveCount(1);

    // The hub is back: the page finds that out by itself, and the line goes.
    await mock.offline(false);
    await expect(line).toHaveCount(0, { timeout: 15_000 });
    await expect(signInButton(page)).toHaveCount(0);
  });
});

// While an update of the hub goes round, a place that has the version before still answers a new script with its page.
test("a page in the place of a script is not kept: after a reload the screen is there", async ({ page, mock }) => {
  await mock.home("busy");
  await openSignedIn(page, mock);
  await shellKept(page, () => expect(firstScreen(page, mock)).toBeVisible());
  // The page tries a download once more by itself, and the service worker asks past its own copy each time.
  await mock.fail({ method: "GET", path: "/assets/passkeyCheck-*", status: 200, code: "The version before", times: 4 });
  await page.goto("/#/passkey-check");
  await expect(page.getByText("This screen failed to show.")).toBeVisible();
  await page.getByRole("button", { name: "Reload" }).click();
  await expect(page.locator('[data-slot="passkey-check"]')).toBeVisible();
});

// The same moment for the script that the page starts with. The hub has a 404 for it, and a place with the version before has
// its page. The phone keeps neither, so one reload opens the app, and after that it opens without a net too.
for (const [what, status] of [
  ["the page", 200],
  ["a 404", 404],
] as const) {
  test(`after an update the start script answers once with ${what}: one reload opens the app, and then it opens without a net`, async ({ page, mock }) => {
    const list = firstScreen(page, mock);
    await mock.home("busy");
    await openSignedIn(page, mock);
    await shellKept(page, () => expect(list).toBeVisible());
    const name = (await page.locator('script[src^="/assets/"]').getAttribute("src"))!.split("/").at(-1)!;
    // Every file has another name from now on.
    expect((await page.request.post("/__mock/update")).ok()).toBe(true);
    await mock.fail({ method: "GET", path: `/assets/updated/${name}`, status, code: "Not the script" });
    await page.reload();
    const kept = (path: string) =>
      page.evaluate(async (path) => {
        const res = await (await caches.open("lunafold-shell-v1")).match(path);
        return res ? { type: res.headers.get("Content-Type") ?? "", text: await res.text() } : { type: "", text: "" };
      }, path);
    await expect.poll(async () => (await kept(`/assets/updated/${name}`)).type, { timeout: 15_000 }).toContain("javascript");
    await page.reload();
    await expect(list).toBeVisible();
    await expect(page.locator('script[src^="/assets/updated/"]')).toHaveCount(1);
    await expect.poll(async () => (await kept("/")).text, { timeout: 15_000 }).toContain(`/assets/updated/${name}`);
    await expect.poll(() => page.evaluate(() => localStorage.getItem("lunafold.last") !== null), { timeout: 10_000 }).toBe(true);
    await mock.offline(true);
    await page.reload();
    await expect(list).toBeVisible();
  });
}

// At Cloudflare's own stop the hub answers everything with that, reading too, until the next free day.
test.describe("a hub whose free day is used up", () => {
  test.use({ serviceWorkers: "block" });

  /** From now on every call gets the body that the real hub sent, for a day that ends in an hour: what the page says of it. */
  async function restsNow(page: Page): Promise<RegExp> {
    const resetAt = Date.now() + 3_600_000;
    const error = { code: "platform_quota_exceeded", message: "a Cloudflare daily quota is used up", retryable: true, details: { quota: "doRowsWrittenPerDay", resetAt } };
    await page.routeWebSocket(/\/v1\//, (ws) => ws.close());
    await page.route(/\/v1\//, (route) => route.fulfill({ status: 503, json: { error } }));
    const time = new Date(resetAt).toLocaleTimeString("en-US", { hour: "numeric", minute: "2-digit" }).replace(/\s/g, "\\s");
    return new RegExp(`Cloudflare's limit for today is reached\\. It goes on (tomorrow )?at ${time}\\.`);
  }

  test("with the copy of last time the quiet line says the limit and until when, and not that the phone is offline", async ({ page, mock }) => {
    const line = page.locator('[data-slot="offline-line"]');
    const list = firstScreen(page, mock);
    await mock.home("busy");
    await openSignedIn(page, mock);
    await expect(list).toBeVisible();
    const rests = await restsNow(page);
    await page.reload();
    await expect(list).toBeVisible();
    await expect(line).toContainText(rests);
    await expect(line).not.toContainText("Offline");

    // Now the phone's own network goes: the next ask that fails says so.
    await page.unrouteAll();
    await page.route(/\/v1\//, (route) => route.abort("internetdisconnected"));
    await line.getByRole("button", { name: "Try again", exact: true }).click();
    await expect(line).toContainText("Offline");
    await expect(line).not.toContainText("Cloudflare");

    await page.unrouteAll();
    await page.reload();
    await expect(list).toBeVisible();
    await expect(line).toHaveCount(0);
  });

  test("without a copy the sign-in page says it, and the page goes on by itself when the hub is back", async ({ page }) => {
    const alert = page.getByRole("alert");
    const rests = await restsNow(page);
    await page.goto("/");
    await expect(alert).toContainText(rests);
    await expect(alert).not.toContainText("could not be reached");
    await page.unrouteAll();
    await expect(alert).toBeHidden({ timeout: 15_000 });
    await expect(signInButton(page)).toBeVisible();
  });
});
