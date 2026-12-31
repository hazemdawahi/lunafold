import type { Page } from "@playwright/test";
import { expect, openSignedIn, test, type MockClient } from "./fixtures.ts";
import { file, folder } from "./files-cases.ts";
import { LAPTOP, PHONE, stands } from "./look.ts";
import { NS } from "./mock/ids.ts";

// The page as people get Lunafold (contracts/launch.md): the hub says that nothing which can sleep is awake. Then no button,
// no link and no word of it is on any screen, its addresses show another screen, and the page asks the hub for none of it.
// Every other spec has a hub with all of it awake.

const COPY = "docs/plan (conflict from Studio MacBook 2026-12-16 143005).md";
const screen = (page: Page) => page.locator('[data-slot="app-shell"]');

async function asPeopleGetIt(mock: MockClient): Promise<void> {
  // Its server is on for good, as this hub says of each one, and has a graphics card without a driver.
  await mock.patchMachine({ alwaysOn: true });
  await mock.patchDevice("machine", { gpu: { card: "NVIDIA GeForce RTX 4090", count: 1, state: "off", line: "Run lunafold add with --gpu.", at: 1 } });
  await mock.remoteWrite(NS, "empty/gone.txt", "gone");
  await mock.remoteWrite(NS, "empty/gone.txt", null);
  await mock.status({ awake: null, connects: ["computer", "server", "line"] });
}

/**
 * What changes a file, gives an access or belongs to a feature that sleeps. "Restore the files" is the answer to a big delete
 * that the hub holds, which is in this version.
 */
const NO_BUTTON =
  /^(Upload.*|Add files|New folder|Edit|Open in another app|Replace.*|Rename or move|Delete|Restore(?! the files$).*|Erase.*|Keep (?!on).*|Make it .*|Go on|File apps.*|Start.*|Stop.*|Restart.*|Notifications.*|New session|Keep it on my machines.*)$/;
const NO_WORD = /\bsessions?\b|conversation|notification|app password|file apps?\b|\bspend|daily limit|\bports?\b|start key|start or stop|driver|--gpu|\bagents?\b|\bfork|own cop(y|ies)|Auto mode/i;

/** Every name that can be pressed, and every word that shows. */
async function nothingOfIt(page: Page, where: string): Promise<void> {
  const names = await page.locator('button:visible, a:visible, [role="menuitem"]:visible').evaluateAll((els) => els.map((el) => (el.getAttribute("aria-label") ?? (el as HTMLElement).innerText).trim().replace(/\s+/g, " ")));
  expect(names.filter((name) => NO_BUTTON.test(name)), `buttons on ${where}`).toEqual([]);
  const words = await page.locator("body").innerText();
  expect(words.split("\n").filter((line) => NO_WORD.test(line)), `words on ${where}`).toEqual([]);
}

const PLACES: ReadonlyArray<[name: string, address: string, slot: string]> = [
  ["the first screen", "/", "workspace-screen"],
  ["all projects", "/#/projects", "screen-header"],
  ["a folder", folder("docs"), "file-row"],
  ["an empty folder", folder("empty"), "files-screen"],
  ["what was deleted", `/#/deleted/${NS}`, "deleted-item"],
  ["a file", file("docs/plan.md", true), "file-preview"],
  ["its versions", `${file("docs/plan.md", true)}&show=versions`, "version"],
  ["machines", "/#/machines", "machine-row"],
  ["add a machine", "/#/machines?connect=1", "connect-sheet"],
  ["the hub", "/#/machines/hub", "hub-card"],
  ["Settings", "/#/settings", "settings-page"],
  ["passkeys", "/#/settings/passkeys", "screen-header"],
  ["browsers", "/#/settings/browsers", "screen-header"],
];

for (const [size, viewport] of [["phone", PHONE], ["laptop", LAPTOP]] as const) {
  test.describe(size, () => {
    test.use({ viewport });

    test("no screen has a button or a word of what sleeps, and the hub is asked for none of it", async ({ page, mock }) => {
      test.setTimeout(120_000);
      const { HERE } = (await import(new URL("../../src/control/launch.ts", import.meta.url).href)) as { HERE: string[] };
      await asPeopleGetIt(mock);
      await openSignedIn(page, mock);
      await mock.clearLog();
      const machines = (await page.request.get("/v1/devices").then((r) => r.json())) as { devices: Array<{ deviceId: string; kind: string }> };
      const each = machines.devices.map((d): (typeof PLACES)[number] => [`the ${d.kind}`, `/#/machines/${d.deviceId}`, "machine-card"]);
      for (const [name, address, slot] of [...PLACES, ...each]) {
        await page.goto(address);
        await expect(page.locator(`[data-slot="${slot}"]:visible`).first(), name).toBeVisible();
        await stands(page);
        await nothingOfIt(page, name);
        const dots = page.getByRole("button", { name: /^(Folder|File|Machine) actions$/ }).first();
        if (!(await dots.isVisible())) continue;
        await dots.click();
        await expect(page.getByRole("menuitem").or(page.locator('[data-slot="menu-row"]')).first()).toBeVisible();
        await nothingOfIt(page, `the menu of ${name}`);
        await page.keyboard.press("Escape");
      }
      const here = HERE.map((route) => new RegExp(`^${route.replace(/\{\w+\}/g, "[^/]+")}$`));
      const asked = [...new Set((await mock.log()).map((r) => `${r.method} ${r.path}`))].filter((r) => r.includes(" /v1/"));
      expect(asked.length).toBeGreaterThan(5);
      expect(asked.filter((r) => !here.some((route) => route.test(r)))).toEqual([]);
    });

    test("an address of what sleeps, typed or of a saved tab, shows another screen", async ({ page, mock }) => {
      await asPeopleGetIt(mock);
      await openSignedIn(page, mock, `/#/edit/${NS}?path=docs%2Fhello.txt`);
      await expect(page.locator('[data-slot="file-preview"]').first()).toContainText("hello world");
      await expect(page.locator('.cm-editor, [data-slot="editor-screen"], textarea')).toHaveCount(0);
      await expect(page).toHaveURL(/#\/file\//);
      await nothingOfIt(page, "the address of the editor");
      for (const address of ["/#/share?id=x", "/#/share?error=1", "/#/needs", "/#/new"]) {
        await page.goto(address);
        if (address.includes("share")) await expect(page, address).toHaveURL(/#\/$/);
        await expect(page.locator('[data-slot="workspace-screen"]'), address).toBeVisible();
      }
      for (const address of ["/#/settings/file-apps", "/#/settings/notifications", "/#/settings/agents"]) {
        await page.goto(address);
        if (address.endsWith("file-apps")) await expect(page, address).toHaveURL(/#\/settings$/);
        await expect(page.locator('[data-slot="settings-screen"]'), address).toBeVisible();
        await nothingOfIt(page, address);
      }
    });

    test("two versions of a file are two files with two names, and none is asked about", async ({ page, mock }) => {
      await asPeopleGetIt(mock);
      await openSignedIn(page, mock, folder("docs"));
      const row = (name: string) => page.locator('[data-slot="file-row"]').filter({ has: page.locator('[data-slot="file-name"]').getByText(name, { exact: true }) });
      const name = COPY.slice("docs/".length);
      await expect(row("plan.md")).toHaveCount(1);
      await expect(row(name)).toHaveCount(1);
      await expect(page.locator('[data-slot="file-list"]')).not.toContainText("versions");
      for (const [path, says] of [["docs/plan.md", "Write the report"], [COPY, "debounce (lapt"]] as const) {
        await page.goto(file(path, true));
        await expect(page.getByRole("heading", { level: 1 })).toHaveText(path.slice("docs/".length));
        await expect(page.locator('[data-slot="file-preview"]')).toContainText(says);
        await expect(page.locator('[data-slot="two-versions"]')).toHaveCount(0);
      }
      await page.goto("/");
      const card = page.locator('[data-slot="two-versions"]').first();
      await expect(card).toBeVisible();
      if (!(await card.getByRole("link", { name: "Open the file" }).isVisible())) await card.getByRole("button").first().click();
      await expect(card).toContainText("Both versions are kept.");
      await expect(card.getByRole("button", { name: /^Keep / })).toHaveCount(0);
      await card.getByRole("link", { name: "Open the file" }).click();
      await expect(page.getByRole("heading", { level: 1 })).toHaveText("plan.md");
    });
  });
}

test("changes that this browser's editor kept from an earlier version can be taken out of it", async ({ page, mock, browserName }) => {
  test.skip(browserName !== "chromium", "only Chromium gives a test the clipboard");
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
  await openSignedIn(page, mock, file("docs/hello.txt", true));
  await page.getByRole("link", { name: "Edit" }).click();
  await page.locator(".cm-content .cm-line").first().click();
  await page.keyboard.press("End");
  await page.keyboard.type(" and more");
  await page.locator('[data-slot="screen-header"]').getByRole("link", { name: "Back" }).click();
  const line = page.locator('[data-slot="draft-line"]');
  await expect(line.getByRole("link", { name: "Go on" })).toBeVisible();
  await mock.status({ awake: null });
  await expect(line.getByRole("link", { name: "Go on" })).toHaveCount(0);
  await line.getByRole("button", { name: "Copy them" }).click();
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toContain("hello world and more");
  await expect(screen(page)).toContainText("not saved");
});
