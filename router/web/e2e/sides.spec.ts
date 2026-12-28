import type { Page } from "@playwright/test";
import { expect, openSignedIn, test } from "./fixtures.ts";
import { PHONE } from "./look.ts";

// The page has two sides, and the hub's status says which one it is (`agentSessions`): the page with sessions of our own, and
// the workspace without them. Each is there from the first picture, and turns into the other in place.

const workspace = (page: Page) => page.locator('[data-slot="workspace-screen"]');
const home = (page: Page) => page.locator('[data-slot="home-screen"]');
const key = (page: Page) => page.evaluate(() => localStorage.getItem("lunafold.sessions"));

/** Notes each side that stands on the page from now on, also one that is there for a moment only. */
async function watchSides(page: Page): Promise<() => Promise<string[]>> {
  await page.addInitScript(() => {
    const seen: string[] = [];
    (window as unknown as { __sides: string[] }).__sides = seen;
    const look = () => {
      for (const slot of ["workspace-screen", "home-screen", "sign-in"]) if (!seen.includes(slot) && document.querySelector(`[data-slot="${slot}"]`)) seen.push(slot);
    };
    new MutationObserver(look).observe(document, { childList: true, subtree: true });
  });
  return () => page.evaluate(() => (window as unknown as { __sides: string[] }).__sides);
}

test.use({ viewport: PHONE });

test("without sessions of our own the page is the workspace: it asks for none, and loads nothing of them", async ({ page, mock }) => {
  const sides = await watchSides(page);
  const loaded: string[] = [];
  page.on("request", (r) => loaded.push(new URL(r.url()).pathname));
  await openSignedIn(page, mock);
  await expect(workspace(page).getByRole("heading", { name: "My workspace", level: 1, exact: true })).toBeVisible();
  // The downloads for later have come too.
  await expect.poll(() => loaded.some((p) => /^\/assets\/more-/.test(p)), { timeout: 10_000 }).toBe(true);
  expect(loaded.filter((p) => /^\/assets\/(ours|chat|sidebar|newSession)-/.test(p))).toEqual([]);
  expect((await mock.log()).filter((r) => r.path.startsWith("/v1/sessions"))).toEqual([]);
  expect(await sides()).toEqual(["workspace-screen"]);
  expect(await key(page)).toBeNull();
});

test("the other side comes in place when the hub says so, and is there from the first picture the next time", async ({ page, mock }) => {
  const sides = await watchSides(page);
  await openSignedIn(page, mock);
  await expect(workspace(page)).toBeVisible();
  await page.evaluate(() => ((window as unknown as { here: boolean }).here = true));

  await mock.status({ agentSessions: true });
  await expect(home(page)).toBeVisible();
  await expect(workspace(page)).toHaveCount(0);
  await expect(page.locator('[data-slot="session-row"], [data-slot="needs-panel"], [data-slot="home-needs"]').first()).toBeVisible();
  // It is the same page, not a new one.
  expect(await page.evaluate(() => (window as unknown as { here?: boolean }).here)).toBe(true);
  expect(await key(page)).toBe("on");

  await page.reload();
  await expect(home(page)).toBeVisible();
  expect(await sides()).toEqual(["home-screen"]);

  await mock.status({ agentSessions: null });
  await expect(workspace(page)).toBeVisible();
  await expect(home(page)).toHaveCount(0);
  await page.reload();
  await expect(workspace(page)).toBeVisible();
  expect(await sides()).toEqual(["workspace-screen"]);
});

test("a hub that does not answer changes nothing: the page shows the side of last time", async ({ page, mock }) => {
  await openSignedIn(page, mock);
  await expect(workspace(page)).toBeVisible();
  await expect.poll(() => page.evaluate(() => localStorage.getItem("lunafold.last") !== null), { timeout: 10_000 }).toBe(true);
  const sides = await watchSides(page);
  await page.route("**/v1/**", (r) => r.abort());
  await page.routeWebSocket(/\/v1\//, (ws) => ws.close());
  await page.reload();
  await expect(workspace(page)).toBeVisible();
  expect(await sides()).toEqual(["workspace-screen"]);
});

for (const address of ["#/s/ses_01m4cv8q8r8g8v8n8b8c8d8e8f", "#/needs", "#/somewhere"]) {
  test(`an address that this side does not have shows the first screen: ${address}`, async ({ page, mock }) => {
    await openSignedIn(page, mock, `/${address}`);
    await expect(workspace(page).getByRole("heading", { name: "My workspace", level: 1, exact: true })).toBeVisible();
  });
}
