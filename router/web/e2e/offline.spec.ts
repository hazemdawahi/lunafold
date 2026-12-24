import type { Page } from "@playwright/test";
import { expect, openSignedIn, signInButton, test } from "./fixtures.ts";

// COULD: the service worker keeps the app shell, so the installed app opens offline and says the hub is away.

test.use({ serviceWorkers: "allow" });

/** The service worker runs the page, and a load under it has filled its cache with what the page starts with. */
async function shellKept(page: Page, ready: () => Promise<void>): Promise<void> {
  await expect.poll(() => page.evaluate(() => navigator.serviceWorker.controller !== null), { timeout: 10_000 }).toBe(true);
  await page.reload();
  await ready();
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

test("one visit is enough: after it the app opens without a net, at once on a slow one, and never as another page", async ({ page, mock }) => {
  const list = page.locator('[data-slot="home-recent"]');
  await mock.home("busy");
  await openSignedIn(page, mock);
  await expect(list).toBeVisible();
  // The worker came after the page had loaded, and has kept all that the page starts with: no second visit is needed.
  await expect.poll(() => page.evaluate(() => navigator.serviceWorker.controller !== null), { timeout: 10_000 }).toBe(true);
  await expect.poll(() => page.evaluate(() => localStorage.getItem("lunafold.last") !== null), { timeout: 10_000 }).toBe(true);
  await mock.offline(true);
  await page.reload();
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
  const list = page.locator('[data-slot="home-recent"]');
  const titles = () => list.locator("[data-row-link]").allTextContents();
  const line = page.locator('[data-slot="offline-line"]');
  await mock.home("busy");
  await openSignedIn(page, mock);
  await expect(list).toBeVisible();
  await shellKept(page, () => expect(list).toBeVisible());
  // Once it is idle the page downloads the places that the next tap may open, and the service worker keeps them.
  const kept = () => page.evaluate(async () => (await Promise.all((await caches.keys()).map(async (name) => (await caches.open(name)).keys()))).flat().map((r) => new URL(r.url).pathname));
  await expect.poll(async () => (await kept()).some((path) => path.startsWith("/assets/machines-")), { timeout: 15_000 }).toBe(true);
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
  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Machines" }).click();
  await expect(page.locator('[data-slot="machines-screen"]')).toBeVisible();
  await expect(line).toHaveCount(1);

  // The hub is back: the page finds that out by itself, and the line goes.
  await mock.offline(false);
  await expect(line).toHaveCount(0, { timeout: 15_000 });
  await expect(signInButton(page)).toHaveCount(0);
});
