import { expect, openSignedIn, test } from "./fixtures.ts";

test.use({ ourSessions: true });

// Between two screens with a mouse (contracts/DECISIONS.md D-411): no picture of a screen that would take no clicks.
// The new screen fades in under the pointer, and the keyboard goes on from its title.

test("laptop: a new screen fades in without a transition, takes a click at once, and its title has the focus that went", async ({ page, mock }) => {
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(String(e)));
  await page.addInitScript(() => {
    const doc = document as unknown as { startViewTransition?: unknown };
    Object.defineProperty(window, "__transitions", { value: { count: 0 } });
    doc.startViewTransition = () => {
      (window as unknown as { __transitions: { count: number } }).__transitions.count++;
      throw new Error("no view transition with a mouse");
    };
  });
  await mock.home("busy");
  await openSignedIn(page, mock);
  const main = page.getByRole("main");
  const row = main.locator('[data-slot="home-recent"] [data-row-link]').filter({ hasText: "Explain the checkout" });
  await expect(row).toBeVisible();
  // The keyboard opens a row: its focus goes with the old screen, and the title of the new one takes it.
  await row.focus();
  await page.keyboard.press("Enter");
  const title = main.locator('[data-slot="screen-header"] h1');
  await expect(title).toHaveText("Explain the checkout");
  await expect(title).toBeFocused();
  expect(await page.locator('[data-slot="screen"]').evaluate((el) => getComputedStyle(el).animationName)).toBe("lf-appear");
  // A link of the sidebar keeps the focus: the next place is one key away.
  const machines = page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Machines" });
  await machines.focus();
  await page.keyboard.press("Enter");
  await expect(main.locator('[data-slot="machines-screen"]')).toBeVisible();
  await expect(machines).toBeFocused();
  // Two clicks right after each other both land.
  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Projects" }).click();
  await main.locator('[data-slot="project-row"]').first().getByRole("link").click();
  await expect(main.locator('[data-slot="project-screen"]')).toBeVisible();
  expect(await page.evaluate(() => (window as unknown as { __transitions: { count: number } }).__transitions.count)).toBe(0);
  expect(errors).toEqual([]);
});
