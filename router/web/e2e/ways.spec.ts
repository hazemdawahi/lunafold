import type { Page } from "@playwright/test";
import { NS, S_MAIN } from "./mock/ids.ts";
import { expect, leaveApp, onBothSides, openSignedIn, test } from "./fixtures.ts";
import { LAPTOP, PHONE } from "./look.ts";

// Every address of the page opens its screen, from outside and after a reload, on both sides of the page (contracts/DECISIONS.md
// D-1060). Without sessions of our own the first screen is the one root: each other screen has the back arrow, and it leads to
// where the person came from.

const PLAN = "docs%2Fplan.md";
/** A project's address: the hub gives it its id. */
const PROJECT = "#/p/…";

interface Place {
  at: string;
  slot: string;
  title: string | RegExp;
  /** What of it shows words that are not the page's own. */
  file?: true;
}

const FIRST: Place = { at: "#/", slot: "workspace-screen", title: "My workspace" };
const HOME: Place = { at: "#/", slot: "home-screen", title: "My workspace" };

const SHARED: readonly Place[] = [
  { at: "#/projects", slot: "projects-screen", title: "Projects" },
  { at: `#/files/${NS}`, slot: "files-screen", title: /^All of / },
  { at: `#/files/${NS}?path=docs`, slot: "files-screen", title: "docs" },
  { at: `#/files/${NS}?path=docs&show=locks`, slot: "files-screen", title: "docs" },
  { at: `#/deleted/${NS}?prefix=docs`, slot: "files-screen", title: "docs" },
  { at: `#/file/${NS}?path=${PLAN}&full=1`, slot: "file-screen", title: "plan.md", file: true },
  { at: `#/file/${NS}?path=${PLAN}&full=1&show=versions`, slot: "file-screen", title: "plan.md", file: true },
  { at: "#/machines", slot: "machines-screen", title: "Machines" },
  { at: "#/machines/hub", slot: "hub-page", title: "Your hub" },
  { at: "#/needs?show=files", slot: "needs-screen", title: "Changed on two machines" },
  { at: "#/settings", slot: "settings-screen", title: "Settings" },
  { at: "#/settings/passkeys", slot: "passkeys-screen", title: "Passkeys" },
  { at: "#/settings/browsers", slot: "web-sessions-screen", title: "Signed-in browsers" },
  { at: "#/settings/file-apps", slot: "app-passwords-screen", title: "File apps" },
  { at: "#/share?error=too_large", slot: "share-screen", title: "Save shared files" },
];

const WORKSPACE: readonly Place[] = [
  FIRST,
  ...SHARED,
  { at: PROJECT, slot: "files-screen", title: /./ },
  { at: "#/p/prj_nobody", slot: "project-screen", title: "Project" },
  // What only the other side has shows the first screen.
  { ...FIRST, at: "#/needs" },
  { ...FIRST, at: `#/s/${S_MAIN}` },
  { ...FIRST, at: "#/somewhere" },
  { at: "#/settings/agents", slot: "settings-screen", title: "Settings" },
  { at: "#/settings/agents/claude", slot: "settings-screen", title: "Settings" },
];

const WITH_SESSIONS: readonly Place[] = [
  HOME,
  ...SHARED,
  { at: PROJECT, slot: "project-screen", title: /./ },
  { at: "#/needs", slot: "needs-screen", title: "Needs you" },
  { at: `#/s/${S_MAIN}`, slot: "session-screen", title: /./ },
  { ...HOME, at: "#/somewhere" },
  { at: "#/settings/agents", slot: "agents-screen", title: "Agents" },
];

const hash = (page: Page) => page.evaluate(() => location.hash);
const back = (page: Page) => page.locator('[data-slot="app-main"] [data-slot="back-link"]');
const firstScreen = (page: Page) => page.locator('[data-slot="workspace-screen"]').getByRole("heading", { name: "My workspace", level: 1, exact: true });

async function shows(page: Page, { slot, title }: Place): Promise<void> {
  const screen = page.locator(`[data-slot="app-main"] [data-slot="${slot}"]`);
  await expect(screen).toBeVisible();
  await expect(screen.getByRole("heading", { level: 1 })).toHaveText(title);
  await expect(page.locator('[data-slot="app-main"]').getByRole("heading", { level: 1 })).toHaveCount(1);
  await expect(page.getByText("This screen failed to show.")).toHaveCount(0);
}

/** The address of a project that the hub has, from its row in Projects. */
async function projectAddress(page: Page): Promise<string> {
  await page.goto("/#/projects");
  return (await page.locator('[data-slot="project-row"] a[href^="#/p/"]').first().getAttribute("href"))!;
}

/** Opens each address from outside, looks, loads the page anew, and looks again. */
async function walk(page: Page, places: readonly Place[], look: (p: Place) => Promise<void> = async () => undefined): Promise<void> {
  const project = await projectAddress(page);
  for (const p of places) {
    const at = p.at === PROJECT ? project : p.at;
    await test.step(at, async () => {
      await leaveApp(page);
      await page.goto(`/${at}`);
      await shows(page, p);
      await page.reload();
      await shows(page, p);
      expect(await hash(page)).toBe(at);
      await look(p);
    });
  }
}

for (const [name, viewport] of [["phone", PHONE], ["laptop", LAPTOP]] as const) {
  test.describe(`at ${name} size`, () => {
    test.use({ viewport });

    test("every address of the page without sessions of our own shows its screen, with a way back to the first one", async ({ page, mock }) => {
      test.setTimeout(180_000);
      await openSignedIn(page, mock);
      await walk(page, WORKSPACE, async ({ slot, file }) => {
        const main = page.locator('[data-slot="app-main"]');
        await expect(page.getByRole("navigation", { name: "Main" })).toHaveCount(0);
        await expect(page.locator('[data-slot="session-row"], [data-slot="project-tabs"], [data-slot="limits-row"]')).toHaveCount(0);
        if (!file) await expect(main).not.toHaveText(/\bsessions?\b|\bHome\b/i);
        if (slot === FIRST.slot) return void (await expect(back(page)).toHaveCount(0));
        await expect(back(page)).toBeVisible();
        await back(page).click();
        await expect(firstScreen(page)).toBeVisible();
      });
    });

    test.describe("with sessions of our own", () => {
      test.use({ ourSessions: true });
      test("every address shows its screen", async ({ page, mock }) => {
        test.setTimeout(180_000);
        await openSignedIn(page, mock);
        await walk(page, WITH_SESSIONS);
      });
    });

    test("the back arrow leads to where the person came from, and the list is where it was", async ({ page, mock }) => {
      await openSignedIn(page, mock, "/#/projects");
      const title = (name: string) => page.locator('[data-slot="app-main"]').getByRole("heading", { level: 1, name, exact: true });
      const row = page.locator('[data-slot="project-row"] a').first();
      const name = (await row.textContent())!;
      await row.click();
      await expect(title(name)).toBeFocused();
      await back(page).click();
      await shows(page, SHARED[0]!);
      expect(await hash(page)).toBe("#/projects");
      // Folder by folder, and each arrow is one step back.
      await page.locator('[data-slot="space-row"] a').first().click();
      await page.locator('[data-slot="files-screen"]').getByRole("link", { name: "docs", exact: true }).click();
      await expect(title("docs")).toBeFocused();
      await back(page).click();
      await expect(page.getByRole("heading", { level: 1, name: /^All of / })).toBeVisible();
      await back(page).click();
      await shows(page, SHARED[0]!);
      // Settings leads to the hub, and the hub back to Settings, not to the machines above it.
      await page.goto("/#/settings");
      await page.locator('[data-slot="settings-screen"] a[href="#/machines/hub"]').click();
      await expect(page.locator('[data-slot="hub-page"]')).toBeVisible();
      await back(page).click();
      await expect(page.locator('[data-slot="settings-screen"]')).toBeVisible();
    });
  });
}

// A screen is a download of several files. One that gets lost on the way is asked for again, in every browser: Safari does so
// only because the page's build brings all files before it imports the first (scripts/files-first.ts).
test.describe("a screen whose file gets lost on the way", () => {
  test.use({ viewport: PHONE });

  /** Loses this file, which the screen's own file imports, for so long from the first time that the browser asks for it. */
  async function lose(page: Page, file: string, ms: number) {
    const net = { ms, asked: 0 };
    let from = 0;
    await page.route(`**/assets/${file}-*.js`, (route) => {
      net.asked++;
      from ||= Date.now();
      return Date.now() - from < net.ms ? route.abort() : route.continue();
    });
    return net;
  }
  const failed = (page: Page) => page.getByText("This screen failed to show.");

  onBothSides(() => {
    test("comes all the same when the net was gone for a moment", async ({ page, mock }) => {
      const net = await lose(page, "MachinesScreen", 1000);
      await mock.signIn(page.context());
      await page.goto("/#/machines");
      await expect(page.locator('[data-slot="machines-screen"]').or(failed(page))).toBeVisible();
      await expect(failed(page)).toHaveCount(0);
      expect(net.asked).toBeGreaterThan(1);
    });

    test("comes when it is opened anew after it had failed", async ({ page, mock }) => {
      const net = await lose(page, "SettingsScreen", Number.POSITIVE_INFINITY);
      await mock.signIn(page.context());
      await page.goto("/#/settings");
      await expect(failed(page)).toBeVisible();
      net.ms = 0;
      await page.goto("/#/machines");
      await expect(page.locator('[data-slot="machines-screen"]')).toBeVisible();
      await page.goto("/#/settings");
      await expect(page.locator('[data-slot="settings-screen"]').or(failed(page))).toBeVisible();
      await expect(failed(page)).toHaveCount(0);
    });
  });
});
