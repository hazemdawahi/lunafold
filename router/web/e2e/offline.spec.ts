import { expect, test } from "./fixtures.ts";

// COULD: the service worker keeps the app shell, so the installed app opens offline and says the router is away.

test.use({ serviceWorkers: "allow" });

test("the app shell opens offline from the service worker cache", async ({ page, context }) => {
  await page.goto("/");
  await expect(page.getByRole("button", { name: "Sign in with passkey" })).toBeVisible();
  await expect.poll(() => page.evaluate(() => navigator.serviceWorker.controller !== null), { timeout: 10_000 }).toBe(true);
  // A load under the controlling worker fills its asset cache.
  await page.reload();
  await expect(page.getByRole("button", { name: "Sign in with passkey" })).toBeVisible();
  await context.setOffline(true);
  await page.reload();
  await expect(page.getByRole("alert")).toContainText("The router could not be reached.");
  await context.setOffline(false);
  await page.getByRole("button", { name: "Try again" }).click();
  await expect(page.getByRole("alert")).toBeHidden();
});
