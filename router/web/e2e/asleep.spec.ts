import type { Page } from "@playwright/test";
import { expect, openSignedIn, test, unlock, type MockClient } from "./fixtures.ts";
import { file, folder, inUse, WHILE_LOCKED } from "./files-cases.ts";
import { LAPTOP, PHONE, stands } from "./look.ts";
import { COMPUTER, SERVER } from "./machines-cases.ts";
import { SECOND_COMPUTER } from "./mock/home.ts";
import { NS } from "./mock/ids.ts";
import { closedFor } from "./mock/list.ts";

// The page as people get Lunafold (contracts/launch.md): the hub says that nothing which can sleep is awake. Then no button,
// no link and no word of it is on any screen, its addresses show another screen, and the page asks the hub for none of it.
// Every other spec has a hub with all of it awake.

/** The request of the seed that an earlier version's `lunafold` printed a link for (contracts/examples). */
const ADMIN_REQUEST = "atr_01mb2k7q4r8s9t0v1w2x3y4z5c";
const SERVER_NAME = "build-box";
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
const NO_WORD = /\bsessions?\b|conversation|notification|app password|file apps?\b|\bspend|daily limit|\bports?\b|start key|start or stop|Claude Code|driver|--gpu|\bagents?\b|\bfork|own cop(y|ies)|Auto mode/i;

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
      for (const address of ["/#/needs", "/#/new"]) {
        await page.goto(address);
        await expect(page.locator('[data-slot="workspace-screen"]'), address).toBeVisible();
      }
      // Who comes with files hears that they go nowhere, and that he still has them.
      for (const address of ["/#/share?id=x", "/#/share?error=1"]) {
        await page.goto(address);
        await expect(page.getByText("This version of Lunafold takes no shared files. They are still in the app that they came from."), address).toBeVisible();
        await nothingOfIt(page, address);
        await page.getByRole("button", { name: "Close" }).click();
        await expect(page.locator('[data-slot="workspace-screen"]'), address).toBeVisible();
      }
      for (const address of ["/#/settings/file-apps", "/#/settings/notifications", "/#/settings/agents"]) {
        await page.goto(address);
        if (address.endsWith("file-apps")) await expect(page, address).toHaveURL(/#\/settings$/);
        await expect(page.locator('[data-slot="settings-screen"]'), address).toBeVisible();
        await nothingOfIt(page, address);
      }
    });

    test("older versions and deleted files say with which command one comes back", async ({ page, mock }) => {
      await asPeopleGetIt(mock);
      await openSignedIn(page, mock, `/#/deleted/${NS}`);
      await expect(page.locator('[data-slot="deleted-here"]')).toContainText("To bring one back, type in your synced folder on a computer: lunafold restore <path>");
      await page.goto(`${file("docs/plan.md", true)}&show=versions`);
      await expect(page.locator('[data-slot="versions"]')).toContainText("To bring one back, type in your synced folder on a computer: lunafold history docs/plan.md. It lists them and says how.");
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
      await expect(card).toContainText("Both versions are kept. Keep the one you want on your computer and delete the other.");
      await expect(card.getByRole("button", { name: /^Keep / })).toHaveCount(0);
      await card.getByRole("link", { name: "Open the file" }).click();
      await expect(page.getByRole("heading", { level: 1 })).toHaveText("plan.md");
    });
  });
}

/**
 * With a signed list of machines (contracts/auth.md §13) the page also changes no machine, no file, no value, no project and gives no
 * yes: nothing to press, to tick or to fill in is about one. Its own sign-ins and the hub's settings are not in here.
 */
const CHANGES =
  /^(Rename.*|Remove.*|Release.*|Give.*|Take .*back|Use my .*|Use this .*|Yes\b.*|Add(?! a (computer|machine|server)$).*|Let .*|Not now|Deny.*|Approve.*|Restore the files|Delete everywhere|Put the files back|Bring .*|Keep .*|Hold.*|Confirm.*|Stop.*|Reject.*|Get .*|New (line|code).*|Update.*)$/i;
const CONTROLS = 'main input:visible, main textarea:visible, main select:visible, [role="dialog"] input:visible, [role="switch"]:visible, [role="checkbox"]:visible, [role="menuitemcheckbox"]:visible';
const VALUES_KEY = `B${"C".repeat(86)}`;

/** Everything that can wait for the owner, at a hub with a list: a computer that asks, a server that asks, a big delete, values. */
async function withAList(mock: MockClient): Promise<void> {
  await asPeopleGetIt(mock);
  await mock.patchDevice("machine", { sealKey: VALUES_KEY, name: SERVER_NAME });
  const env = { spaceId: NS, by: COMPUTER, at: Date.now() - 60_000, names: ["DATABASE_URL", "STRIPE_KEY"] };
  await mock.values({
    files: [
      { ...env, root: "docs", name: ".env", copies: [{ to: SERVER, version: 3, sealKey: VALUES_KEY, by: COMPUTER, at: Date.now() - 60_000 }] },
      { ...env, root: "lunafold", name: ".env", copies: [] },
    ],
    computers: [{ deviceId: COMPUTER, sealKey: VALUES_KEY, projects: 3, here: 2, waits: [{ why: "off", projects: 1, by: COMPUTER }] }],
  });
  await mock.jobs({ jobs: [{ deviceId: SERVER, name: "npm test", cwd: "lunafold", waits: "env", startedAt: Date.now() - 60_000 }], presence: { [SERVER]: "online" } });
  await mock.projects([{ root: "docs", name: "docs" }, { root: "lunafold", name: "lunafold" }]);
  await mock.join({ name: "Anna's $(PC)" });
  await mock.status({
    list: 4,
    adds: [{ addId: "add_01m6b1qk4t7zc2n8r5vw3xhj9b", via: "line", state: "asks", name: "fsn1", word: "K7QM", createdAt: Date.now(), expiresAt: Date.now() + 3_600_000 }],
  });
}

async function nothingToChange(page: Page, where: string): Promise<void> {
  await nothingOfIt(page, where);
  await expect(page.getByText(/failed to show/), where).toHaveCount(0);
  const names = await page.locator('button:visible, a:visible, [role^="menuitem"]:visible').evaluateAll((els) => els.map((el) => (el.getAttribute("aria-label") ?? (el as HTMLElement).innerText).trim().replace(/\s+/g, " ")));
  expect(names.filter((name) => CHANGES.test(name)), `what changes something on ${where}`).toEqual([]);
  expect(await page.locator(CONTROLS).evaluateAll((els) => els.filter((el) => el.getAttribute("type") !== "search").map((el) => el.outerHTML.slice(0, 160))), `fields on ${where}`).toEqual([]);
}

/** The text of each command on the screen, as it is in the page: WebKit's innerText leaves out a space where a line breaks. */
const commands = (page: Page) => page.locator('[data-slot="secret"]:visible').allTextContents();

const LISTED: typeof PLACES = [
  ...PLACES.filter(([, address]) => !address.includes("/settings/") && !address.endsWith("/hub")),
  ["what two machines changed", "/#/needs?show=files", "needs-screen"],
];

for (const [size, viewport] of [["phone", PHONE], ["laptop", LAPTOP]] as const) {
  test.describe(`with a list of machines, ${size}`, () => {
    test.use({ viewport });

    test("no screen, menu, sheet or card changes anything, and the hub is asked for no closed door", async ({ page, mock }) => {
      test.setTimeout(150_000);
      await withAList(mock);
      await openSignedIn(page, mock);
      await mock.clearLog();
      const { devices } = (await page.request.get("/v1/devices").then((r) => r.json())) as { devices: Array<{ deviceId: string; kind: string }> };
      const each = devices.map((d): (typeof PLACES)[number] => [`the ${d.kind}`, `/#/machines/${d.deviceId}`, "machine-card"]);
      for (const [name, address, slot] of [...LISTED, ...each]) {
        await page.goto(address);
        await expect(page.locator(`[data-slot="${slot}"]:visible`).first(), name).toBeVisible();
        await stands(page);
        await nothingToChange(page, name);
        const dots = page.getByRole("button", { name: /^((Folder|File|Machine) actions$|Actions for )/ });
        for (let i = 0; i < Math.min(await dots.count(), 3); i++) {
          await dots.nth(i).click();
          await expect(page.getByRole("menuitem").or(page.locator('[data-slot="menu-row"]')).first()).toBeVisible();
          await nothingToChange(page, `menu ${i + 1} of ${name}`);
          await page.keyboard.press("Escape");
          await expect(page.getByRole("menuitem").or(page.locator('[data-slot="menu-row"]'))).toHaveCount(0);
        }
      }
      // A file that is in use, as long as it is.
      await page.clock.setFixedTime(WHILE_LOCKED);
      await page.goto(inUse("docs"));
      await expect(page.locator('[data-slot="lock-item"]')).toHaveCount(1);
      await nothingToChange(page, "what is in use");
      await page.goto(file("docs/budget.xlsx", true));
      await expect(page.locator('[data-slot="lock-line"]')).toBeVisible();
      await nothingToChange(page, "a file that is in use");
      const asked = [...new Set((await mock.log()).map((r) => `${r.method} ${r.path}`))].filter((r) => r.includes(" /v1/"));
      expect(asked.length).toBeGreaterThan(5);
      expect(closedFor(asked)).toEqual([]);
      expect(asked.filter((r) => !r.startsWith("GET "))).toEqual([]);
    });

    test("what waits for the owner is on the first screen with the command that answers it", async ({ page, mock }) => {
      await withAList(mock);
      await openSignedIn(page, mock);
      const main = page.locator('[data-slot="app-main"]');
      await expect(page.locator('[data-slot="join-form"]')).toHaveCount(0);
      await expect(main).not.toContainText("fsn1");
      // One card is open at a time: each of the others opens with a tap.
      const said = new Set<string>();
      await expect(main.locator('[data-slot="values-ask"]')).toContainText("lunafold needs your yes for its 2 values");
      await expect(main.locator('[data-slot="values-ask"] [data-slot="secret"]')).toBeVisible();
      const panel = main.locator('[data-slot="needs-panel"]');
      await expect(panel).toBeVisible();
      await stands(page);
      const parts = await panel.locator("section[data-part]").evaluateAll((els) => els.map((el) => (el as HTMLElement).dataset.part!));
      expect(parts.length).toBeGreaterThan(1);
      for (const part of parts) {
        const closed = panel.locator(`section[data-part="${part}"] button[aria-expanded="false"]`);
        if ((await closed.count()) > 0) await closed.first().click();
        // Its command is a download of its own.
        if (/^(join|guard):/.test(part)) await expect(panel.locator(`section[data-part="${part}"] [data-slot="secret"]`).first()).toBeVisible();
        await stands(page);
        if (part.startsWith("guard:")) await expect(panel.locator(`section[data-part="${part}"]`)).toContainText("undone by itself in");
        await nothingToChange(page, `the card ${part}`);
        for (const c of await commands(page)) said.add(c);
      }
      const guard = (await (await page.request.get("/v1/guards")).json()) as { guards: Array<{ confirmationId: string }> };
      const id = guard.guards[0]!.confirmationId;
      expect([...said].sort()).toEqual([`lunafold sync confirm ${id}`, `lunafold sync reject ${id}`, `lunafold values allow ${SERVER_NAME} lunafold`, "lunafold yes"].sort());
      await expect(main).toContainText("Anna's $(PC) wants to join");
    });

    test("a machine says how it is removed, and Connect a machine has two commands", async ({ page, mock }) => {
      await withAList(mock);
      await mock.patchDevice("machine", { name: "Büro PC" });
      await mock.patchDevice("laptop", { name: 'x"; rm -rf ~' });
      await openSignedIn(page, mock, `/#/machines/${SERVER}`);
      const how = page.locator('[data-slot="machine-remove"]');
      await expect(how.locator('[data-slot="secret"]')).toHaveText('lunafold remove "Büro PC"');
      const values = page.locator('[data-slot="machine-values"]');
      await expect(values.locator('[data-slot="values-row"]')).toHaveText(/^docs\s*2 values, sent /);
      await expect(values.locator('[data-slot="secret"]')).toHaveText('lunafold values allow "Büro PC" lunafold');
      await values.getByRole("button", { name: "2 values" }).click();
      await expect(page.locator('[data-slot="value-names"]')).toContainText(/\.env: DATABASE_URL, STRIPE_KEY\s*Version 3 from x"; rm -rf ~, /);
      await page.keyboard.press("Escape");
      await page.goto(`/#/machines/${COMPUTER}`);
      // The only computer: it goes by an uninstall, and its name is in no command.
      await expect(how.locator('[data-slot="secret"]')).toHaveText("npx lunafold uninstall");
      await page.goto("/#/machines?connect=1");
      const sheet = page.locator('[data-slot="connect-sheet"]');
      await expect(sheet.locator('[data-slot="join-asks"]')).toContainText("Anna's $(PC) wants to join");
      await expect(sheet).toContainText("A Mac, a Windows PC or a Linux computer, with Node.js 22.19 or later");
      await expect(sheet).toContainText("A Linux server with Docker");
      const said = await sheet.locator('[data-slot="secret"]').allTextContents();
      expect(said).toEqual(["lunafold yes", "npx lunafold", "npx lunafold add user@server"]);
      // Each button says what it copies, to somebody who hears the page.
      for (const command of said) await expect(sheet.getByRole("button", { name: `Copy ${command}`, exact: true })).toBeVisible();
      await expect(sheet).not.toContainText(/without SSH|Docker comes along|Use this line/);
    });

    test("a computer's page counts the projects that have their values, and asks for nothing", async ({ page, mock }) => {
      await mock.home("quiet");
      await mock.status({ awake: null, list: 4 });
      await mock.values({ computers: [{ deviceId: SECOND_COMPUTER, sealKey: VALUES_KEY, projects: 12, here: 9, waits: [{ why: "off", projects: 3, by: COMPUTER }] }] });
      await openSignedIn(page, mock, `/#/machines/${SECOND_COMPUTER}`);
      await expect(page.locator('[data-slot="machine-values"]')).toContainText(/9 of 12 projects have their values\s*3 wait for .+ to be on/);
      await stands(page);
      await nothingToChange(page, "a computer with values");
      await expect(page.locator('[data-slot="machine-remove"] [data-slot="secret"]')).toHaveText('lunafold remove "MacBook Air"');
    });

    test("an old link or a saved tab leads to a screen with a way on", async ({ page, mock }) => {
      test.setTimeout(90_000);
      await withAList(mock);
      await openSignedIn(page, mock);
      for (const address of ["/#/needs", "/#/machines?limits=1", "/#/machines?connect=server", "/#/machines?connect=line", "/#/machines/dev_gone", "/#/p/prj_nobody", "/#/files/nowhere", `/#/file/${NS}?path=gone.txt&full=1`, "/#/settings/file-apps", "/#/somewhere", "/#/new"]) {
        await page.goto("about:blank");
        await page.goto(address);
        await expect(page.locator('[data-slot="app-main"] h1').first(), address).toBeVisible();
        await stands(page);
        await expect(page.getByText(/failed to show/), address).toHaveCount(0);
        const screen = page.locator('[data-slot="app-main"]');
        const first = await screen.locator('[data-slot="workspace-screen"]').isVisible();
        if (!first && !address.includes("connect=")) await expect(screen.locator('[data-slot="back-link"]').first(), address).toBeVisible();
      }
      await page.goto(`/approve#${ADMIN_REQUEST}`);
      await expect(page.getByRole("heading", { level: 1 })).toHaveText("Nothing to approve here");
      await expect(page.locator("input")).toHaveCount(0);
      expect(await commands(page)).toEqual(["lunafold yes"]);
      await page.getByRole("link", { name: "Open Lunafold" }).click();
      await expect(page.locator('[data-slot="workspace-screen"]')).toBeVisible();
    });

    test("the hub's own settings are saved as before", async ({ page, mock }) => {
      await withAList(mock);
      await openSignedIn(page, mock, "/#/machines/hub");
      // The numbers of a big delete are each device's own: a field for them would promise what does not happen.
      await page.getByRole("button", { name: /^Advanced/ }).click();
      await expect(page.locator('[data-slot="settings-advanced"]')).toContainText("Paths on a server");
      await expect(page.locator('[data-slot="settings-advanced"]')).not.toContainText("Big deletes");
      const history = page.getByLabel("Keep file history");
      await history.fill("45");
      await unlock(page, () => page.getByRole("button", { name: /^Save/ }).click());
      await expect(page.getByRole("status").filter({ hasText: "Settings saved." })).toBeVisible();
      expect((await mock.log()).filter((r) => r.method === "PATCH").map((r) => [r.path, r.body])).toEqual([["/v1/settings", { historyRetentionDays: 45 }]]);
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
