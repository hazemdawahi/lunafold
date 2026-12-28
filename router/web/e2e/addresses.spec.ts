import type { Page } from "@playwright/test";
import { NS, S_MAIN } from "./mock/ids.ts";
import { expect, leaveApp, onBothSides, openSignedIn, signInButton, test, type MockClient } from "./fixtures.ts";

// Every address of an earlier version opens its new place (contracts/DECISIONS.md D-410): a link in a chat, a bookmark,
// the icon on a home screen, a notification that is still there. test/addresses.test.ts has the table by itself.

const PLAN = `${NS}%3Adocs%2Fplan.md`;

/** The first screen: Home, or without sessions of our own the page of the whole workspace. */
const FIRST = "home-screen";

/** Old address, new address, the screen that shows, and what is open on it. */
const MOVED: ReadonlyArray<{ was: string; now: string; slot: string; title: string; open?: string }> = [
  { was: "#/sessions", now: "#/", slot: FIRST, title: "My workspace" },
  { was: "#/files", now: "#/projects", slot: "projects-screen", title: "Projects" },
  { was: `#/history/${NS}?path=docs%2Fplan.md`, now: `#/file/${NS}?path=docs%2Fplan.md&full=1&show=versions`, slot: "file-screen", title: "plan.md", open: '[data-slot="version"]' },
  { was: `#/conflicts/${NS}`, now: "#/needs?show=files", slot: "needs-screen", title: "Changed on two machines" },
  { was: `#/locks/${NS}?prefix=docs`, now: `#/files/${NS}?path=docs&show=locks`, slot: "files-screen", title: "docs", open: '[data-slot="in-use"]' },
  { was: "#/status", now: "#/machines", slot: "machines-screen", title: "Machines" },
  { was: "#/more/devices", now: "#/machines", slot: "machines-screen", title: "Machines" },
  { was: "#/more", now: "#/settings", slot: "settings-screen", title: "Settings" },
  { was: "#/more/settings", now: "#/settings", slot: "settings-screen", title: "Settings" },
  { was: "#/more/passkeys", now: "#/settings/passkeys", slot: "passkeys-screen", title: "Passkeys" },
  { was: "#/more/web-sessions", now: "#/settings/browsers", slot: "web-sessions-screen", title: "Signed-in browsers" },
  { was: "#/more/app-passwords", now: "#/settings/file-apps", slot: "app-passwords-screen", title: "File apps" },
  { was: "#/more/opened", now: "#/settings/file-apps", slot: "app-passwords-screen", title: "File apps" },
];

/** What stays: the addresses that notifications, the share sheet and links to a folder or a file have. */
const STAY: ReadonlyArray<{ at: string; slot: string; title: string; open?: string }> = [
  { at: "#/", slot: FIRST, title: "My workspace" },
  { at: `#/files/${NS}?path=docs`, slot: "files-screen", title: "docs" },
  { at: `#/deleted/${NS}?prefix=docs`, slot: "files-screen", title: "docs", open: '[data-slot="deleted-here"][data-state="open"]' },
  { at: "#/share?error=too_large", slot: "share-screen", title: "Save shared files" },
  { at: "#/an-address-nobody-knows", slot: FIRST, title: "My workspace" },
];

const hash = (page: Page) => page.evaluate(() => location.hash);

/** The screen with its title, and in it what the address asks for: a file's versions, what is in use or was deleted in a folder. */
async function shows(page: Page, mock: MockClient, slot: string, title: string, open?: string): Promise<void> {
  const screen = page.locator(`[data-slot="${slot === FIRST && !mock.ourSessions ? "workspace-screen" : slot}"]`);
  await expect(screen).toBeVisible();
  // The page of the whole workspace has its title under the bar.
  await expect(screen.locator(slot === FIRST && !mock.ourSessions ? "h1" : '[data-slot="screen-header"] h1')).toHaveText(title);
  if (open) await expect(screen.locator(open).first()).toBeVisible();
}

onBothSides(() => {
  test("every address of an earlier version opens its new place, from a link and when the app starts with it", async ({ page, mock }) => {
    test.setTimeout(120_000);
    await openSignedIn(page, mock, "/#/machines/hub");
    for (const { was, now, slot, title, open } of MOVED) {
      await test.step(was, async () => {
        // A link tapped in the app: the old address is never one that Back returns to.
        await page.evaluate((h) => void (location.hash = h), was);
        await shows(page, mock, slot, title, open);
        expect(await hash(page)).toBe(now);
        await page.goBack();
        await shows(page, mock, "hub-page", "Your hub");
        expect(await hash(page)).toBe("#/machines/hub");
        // A bookmark: the app starts with it.
        await leaveApp(page);
        await page.goto(`/${was}`);
        await shows(page, mock, slot, title, open);
        expect(await hash(page)).toBe(now);
        await page.goto("/#/machines/hub");
        await shows(page, mock, "hub-page", "Your hub");
      });
    }
  });

  test("the addresses that notifications, the share sheet and links to files have stay as they are", async ({ page, mock }) => {
    await openSignedIn(page, mock);
    for (const { at, slot, title, open } of STAY) {
      await leaveApp(page);
      await page.goto(`/${at}`);
      await shows(page, mock, slot, title, open);
      expect(await hash(page)).toBe(at);
    }
    await leaveApp(page);
    await page.goto(`/#/s/${S_MAIN}`);
    // A notification of before: without sessions of our own the page of the whole workspace opens.
    if (!mock.ourSessions) return shows(page, mock, FIRST, "My workspace");
    await expect(page.getByText("timer.Reset(wait)")).toBeVisible();
    expect(await hash(page)).toBe(`#/s/${S_MAIN}`);
  });

  test("an open file goes along to the new address of its screen", async ({ page, mock }) => {
    await openSignedIn(page, mock);
    await leaveApp(page);
    // On a phone the open file covers the screen behind it.
    await page.goto(`/#/status?doc=${PLAN}`);
    await expect(page.locator('[data-slot="doc-view"]')).toContainText("Ship the web page");
    expect(await hash(page)).toBe(`#/machines?doc=${PLAN}`);
  });
});

test("signed out, an old address waits behind the sign-in and opens its new place after it", async ({ page, mock }) => {
  await page.goto("/#/more/web-sessions");
  await signInButton(page).click();
  await shows(page, mock, "web-sessions-screen", "Signed-in browsers");
  expect(await hash(page)).toBe("#/settings/browsers");
});
