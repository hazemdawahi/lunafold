import type { Locator, Page } from "@playwright/test";
import { expect, leaveApp, openSignedIn, shiftOf, type MockClient } from "./fixtures.ts";
import { keyboardReachesAll, named, noSidewaysScroll, readable } from "./look.ts";
import { NS, NS2, S_LONG } from "./mock/ids.ts";

// Projects (src/ui/projects), in cases that hold on a phone and beside the sidebar: projects.spec.ts runs them at
// 390x844 in both phone browsers, projects.laptop.spec.ts at 1440x900 and 820x1180.

const rows = (page: Page) => page.getByRole("main").locator('[data-slot="session-row"]');
const screenOf = (page: Page) => page.locator('[data-slot="projects-screen"]');
export const search = (page: Page) => page.getByRole("searchbox", { name: "Search projects and sessions" });

/**
 * One tree for each linked folder: its projects, each with what goes on in it, and the folder itself as the last row. A
 * folder without a session has that row alone. The archived sessions are under them, closed until someone looks.
 */
export async function projectsAndArchived(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, "/#/projects");
  const screen = screenOf(page);
  const folders = screen.locator('[data-slot="project-folder"]');
  // With more than one linked folder each says its name.
  await expect(folders.locator('[data-slot="project-folder-name"]')).toHaveText(["Projects", "Notes"]);
  await expect(folders.nth(0).getByRole("heading")).toHaveText(["shop", "lunafold", "ideas", "lunafold-docs", "All of Projects"]);
  await expect(folders.nth(1).getByRole("heading")).toHaveText(["All of Notes"]);
  await expect(folders.nth(0).locator('[data-slot="space-row"]')).toContainText(/\d+\sfiles/);
  await expect(folders.nth(1).getByRole("link", { name: "All of Notes" })).toHaveAttribute("href", `#/files/${NS2}`);
  // Under a project what needs the owner stands first.
  const shop = page.getByRole("group", { name: "shop" });
  await expect(shop.locator('[data-slot="session-row"]')).toHaveText([/^Add rate limiting to the APINeeds you/]);
  const lunafold = page.getByRole("group", { name: "lunafold" }).locator('[data-slot="session-row"]');
  await expect(lunafold.first().locator('[data-slot="row-now"]')).toHaveText("Needs you");
  await named(screen);
  await noSidewaysScroll(page);
  await readable(page, screen, "projects");
  // Archived: out of every list, and here again on demand, with where it ran.
  await mock.patchSession(S_LONG, { archived: true });
  const archived = screen.locator('[data-slot="archived-sessions"]');
  await expect(archived.locator('[data-slot="session-row"]')).toHaveCount(0);
  await archived.getByRole("button", { name: "Archived sessions" }).click();
  await expect(archived.locator('[data-slot="session-row"]')).toHaveText([/^Long refactorlunafold\s·\sDone .+cloud$/]);
  await archived.getByRole("link", { name: "Long refactor" }).click();
  await expect(page.getByRole("main").getByRole("heading", { level: 1 })).toHaveText("Long refactor");
  await page.goto("/#/");
  await expect(page.locator('[data-slot="home-needs"]')).toBeVisible();
  await expect(rows(page).filter({ hasText: "Long refactor" })).toHaveCount(0);
}

/**
 * A project: its sessions with the ones that go on first, its files, and what its next session starts with: at its top
 * beside the button that starts it, and on a phone in New session alone.
 */
export async function projectPage(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, "/#/projects");
  await page.locator('[data-slot="project-row"]').getByRole("link", { name: "shop" }).click();
  await expect(page).toHaveURL(/#\/p\/prj_[0-9a-z]+$/);
  const screen = page.locator('[data-slot="project-screen"]');
  await expect(screen.getByRole("heading", { level: 1 })).toHaveText("shop");
  await expect(screen.locator('[data-slot="screen-header"]')).toContainText(/3\sneed\syou/);
  // Agent, Machine, Model, in this order: the machine is a choice, the others are labels while there is nothing to choose.
  const startsWith = async (bar: Locator) => {
    const fields = bar.locator('[data-slot="label-chip"], [data-slot="field-button"]').filter({ hasNotText: /^Project/ });
    await expect(fields).toHaveText([/^AgentClaude$/, /^Machinebuild-box$/, /^ModelOpus\s5\.6$/]);
    await expect(bar.locator('[data-slot="label-chip"]')).toHaveText([/^Agent/, /^Model/]);
    await expect(bar.getByRole("button", { name: /^(Agent|Machine|Model)/ })).toHaveText([/^Machine/]);
  };
  const phone = page.viewportSize()!.width < 768;
  const choices = screen.locator('[data-slot="choices"]');
  if (phone) await expect(choices).toHaveCount(0);
  else await startsWith(choices);
  await expect(rows(page).locator("[data-row-link]")).toHaveText(["Add a sales chart", "Rename a column of the orders", "Speed up the product search", "Explain the checkout"]);
  await named(screen);
  await noSidewaysScroll(page);
  await readable(page, screen, "a project");
  // Its files are the other side of the page.
  const tabs = screen.getByRole("navigation", { name: "Project" });
  await expect(tabs.getByRole("link", { name: "Sessions" })).toHaveAttribute("aria-current", "page");
  await tabs.getByRole("link", { name: "Files" }).click();
  await expect(page).toHaveURL(new RegExp(`#/files/${NS}\\?path=shop$`));
  await expect(page.locator('a[data-slot="file-row"]').filter({ hasText: "README.md" })).toBeVisible();
  await expect(page.locator('[data-slot="files-screen"] [data-slot="project-tabs"]').getByRole("link", { name: "Files" })).toHaveAttribute("aria-current", "page");
  await page.goBack();
  // A new session here starts in this project.
  await page.getByRole("main").getByRole("button", { name: /^New session/ }).filter({ visible: true }).first().click();
  const room = page.getByRole("dialog", { name: "New session" });
  await expect(room.getByRole("button", { name: "Project: shop" })).toBeVisible();
  await startsWith(room.locator('[data-slot="bar"]'));
}

/**
 * A project in which no session ran yet: one line and the one next step. Beside the bar the button stands where it does
 * in every other project, and a phone, whose bar has none, gets it under the line. Nothing moves when the page turns out
 * to be empty (only Chromium can measure that).
 */
export async function projectWithoutSessions(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await mock.projects([{ root: "shop" }, { root: "attic" }]);
  await openSignedIn(page, mock, `/#/p/${NS}?root=shop`);
  const screen = page.locator('[data-slot="project-screen"]');
  const button = screen.getByRole("button", { name: "New session here" });
  await expect(rows(page)).toHaveCount(4);
  const wide = page.viewportSize()!.width >= 768;
  const place = async () => {
    const box = (await button.boundingBox())!;
    return { x: Math.round(box.x), y: Math.round(box.y) };
  };
  await expect(button).toHaveCount(wide ? 1 : 0);
  const withSessions = wide ? await place() : null;
  const shift = await shiftOf(page, async () => {
    await leaveApp(page);
    await page.evaluate(() => localStorage.clear());
    await mock.delay(600);
    await page.goto(`/#/p/${NS}?root=attic`);
    await expect(screen).toContainText("No sessions in this project yet.");
    await page.waitForTimeout(1200);
    await mock.delay(0);
  });
  if (shift) expect(shift.sum < 0.02 ? [] : [`${shift.sum.toFixed(3)}`, ...shift.what], "what moved while the empty project arrived").toEqual([]);
  await expect(screen.getByRole("heading", { level: 1 })).toHaveText("attic");
  await expect(screen.locator('[data-slot="screen-header"]')).toContainText("No session yet");
  // One button with its words at every width.
  await expect(button).toHaveCount(1);
  if (wide) expect(await place()).toEqual(withSessions);
  await named(screen);
  await noSidewaysScroll(page);
  await readable(page, screen, "a project without sessions");
  await button.click();
  await expect(page.getByRole("dialog", { name: "New session" }).getByRole("button", { name: "Project: attic" })).toBeVisible();
}

/**
 * The hub's own list of projects comes over the live connection, and the sessions and the linked folders can be there
 * before it, over HTTP. Until it has come Projects draws no tree that the hub's list would take the place of, and a
 * project without a session, which that list alone knows, is not said to be gone. Here the list is held back, and what
 * the connection sends after it waits behind it (stream.md §6), until the page was seen with everything else.
 */
export async function projectsComeLater(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await mock.projects([{ root: "shop" }, { root: "lunafold" }, { root: "notes" }, { root: "attic" }]);
  let held: Array<() => void> | null = [];
  await page.routeWebSocket(/\/v1\/ws\/view/, (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((m) => server.send(m));
    server.onMessage((m) => {
      const list = typeof m === "string" && (JSON.parse(m) as { type?: string }).type === "projects.changed";
      if (held && (list || held.length > 0)) held.push(() => ws.send(m));
      else ws.send(m);
    });
  });
  const release = () => {
    const waiting = held ?? [];
    held = null;
    for (const send of waiting) send();
  };
  // Every line of these that the page shows at any moment, also one that is gone again at once.
  const early = ["This project is gone.", "No projects yet."];
  await page.addInitScript((lines) => {
    const said = new Set<string>();
    Object.defineProperty(window, "__said", { value: said });
    new MutationObserver(() => {
      const text = document.querySelector("main")?.textContent ?? "";
      for (const line of lines) if (text.includes(line)) said.add(line);
    }).observe(document, { childList: true, subtree: true, characterData: true });
  }, early);
  const said = () => page.evaluate(() => [...((window as unknown as { __said?: Set<string> }).__said ?? [])]);
  /** The page has the sessions and the linked folders, as only then it counts what needs the owner, and the list waits. */
  const restIsHere = async () => {
    await expect(page.locator('[data-slot="nav-count"]')).not.toHaveCount(0);
    await expect.poll(() => held?.length, { message: "the hub's list of projects is held back" }).toBeGreaterThan(0);
  };
  const top = async (...parts: Locator[]) => Promise.all(parts.map(async (l) => Math.round((await l.boundingBox())!.y)));

  // Projects: its waiting shape under the field, no row, and then the hub's tree at once.
  await openSignedIn(page, mock, "/#/projects");
  const tree = screenOf(page);
  await restIsHere();
  await expect(tree.locator('[data-slot="skeleton-region"]')).toBeVisible();
  await expect(tree.locator('[data-slot="project-row"]')).toHaveCount(0);
  await expect(tree.locator('[data-slot="what-is-a-project"]')).toHaveCount(0);
  const field = await top(search(page));
  release();
  await expect(tree.getByRole("heading", { level: 2 })).toHaveText(["lunafold", "shop", "notes", "All of dev"]);
  // The one in which no session ran is there too, behind the row that counts the ones without a use.
  await expect(tree.getByRole("button", { name: "1 more project" })).toBeVisible();
  await expect(tree.locator('[data-slot="skeleton-region"]')).toHaveCount(0);
  expect(await top(search(page))).toEqual(field);
  expect(await said()).toEqual([]);

  // That project's page, opened anew with nothing kept: it waits in its own shape, and its head stays where it is.
  await leaveApp(page);
  await page.evaluate(() => localStorage.clear());
  held = [];
  await page.goto(`/#/p/${NS}?root=attic`);
  const screen = page.locator('[data-slot="project-screen"]');
  const wide = page.viewportSize()!.width >= 768;
  const head = [screen.getByRole("heading", { level: 1 }), screen.locator('[data-slot="project-tabs"]'), ...(wide ? [screen.locator('[data-slot="choices"]')] : [])];
  await restIsHere();
  await expect(head[0]!).toHaveText("attic");
  await expect(screen.locator('[data-slot="skeleton-region"]')).toBeVisible();
  await expect(screen.locator('[data-slot="empty-state"]')).toHaveCount(0);
  const before = await top(...head);
  release();
  await expect(screen).toContainText("No sessions in this project yet.");
  await expect(page).toHaveURL(/#\/p\/prj_[0-9a-z]+$/);
  await expect(screen.locator('[data-slot="skeleton-region"]')).toHaveCount(0);
  expect(await top(...head)).toEqual(before);
  expect(await said()).toEqual([]);
}

/**
 * The field over the tree finds a project or a session as one types, from what the page holds: a project whose name fits
 * shows as it is, else the sessions of it that fit. It is all done from the keyboard.
 */
export async function findsAsOneTypes(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock, "/#/projects");
  const names = screenOf(page).getByRole("heading", { level: 2 });
  await expect(names).toHaveText(["lunafold", "shop", "notes", "All of dev"]);
  await mock.clearLog();
  await search(page).fill("search");
  await expect(names).toHaveText(["shop"]);
  await expect(rows(page).locator("[data-row-link]")).toHaveText(["Speed up the product search"]);
  await search(page).fill("notes");
  await expect(names).toHaveText(["notes"]);
  await expect(rows(page)).toHaveCount(3);
  // Nothing was asked of the hub for it.
  expect((await mock.log()).filter((r) => r.path.includes("search") || r.query.includes("search"))).toEqual([]);
  await search(page).fill("no such thing");
  await expect(screenOf(page).getByText("Nothing here has that name.")).toBeVisible();
  await readable(page, screenOf(page), "nothing found");
  await page.getByRole("button", { name: "Clear the search" }).click();
  await expect(search(page)).toBeFocused();
  await expect(names).toHaveCount(4);
  // Down from the field to what was found, and Enter opens it.
  await page.keyboard.type("checkout");
  await expect(names).toHaveText(["shop"]);
  await page.keyboard.press("ArrowDown");
  await expect(names.getByRole("link", { name: "shop" })).toBeFocused();
  await page.keyboard.press("ArrowDown");
  await expect(rows(page).getByRole("link", { name: "Explain the checkout" })).toBeFocused();
  await page.keyboard.press("ArrowUp");
  await expect(names.getByRole("link", { name: "shop" })).toBeFocused();
  await search(page).focus();
  await page.keyboard.press("Escape");
  await expect(search(page)).toHaveValue("");
  await keyboardReachesAll(page, screenOf(page), browserName);
}

/** Projects without a use for a month stand behind a row that counts them, and open in their place. */
export async function olderProjects(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  const old = Date.now() - 45 * 86_400_000;
  await mock.projects([{ root: "shop" }, { root: "lunafold" }, { root: "notes" }, { root: "attic", lastActivityAt: old }, { root: "cellar", lastActivityAt: old - 1000 }]);
  await openSignedIn(page, mock, "/#/projects");
  const names = screenOf(page).getByRole("heading", { level: 2 });
  await expect(names).toHaveText(["lunafold", "shop", "notes", "All of dev"]);
  const more = page.getByRole("button", { name: "2 more projects" });
  await more.click();
  await expect(names).toHaveText(["lunafold", "shop", "notes", "attic", "cellar", "All of dev"]);
  await more.click();
  await expect(names).toHaveCount(4);
  // The search knows them all the same.
  await search(page).fill("cell");
  await expect(names).toHaveText(["cellar"]);
}

/** Before the first session: the big line with its moon, one step, and on a panel what is there already. */
export async function noProjectsYet(page: Page, mock: MockClient): Promise<void> {
  await mock.home("first");
  await openSignedIn(page, mock, "/#/projects");
  const empty = page.locator('[data-slot="empty-state"]');
  await expect(empty).toContainText("No projects yet.");
  await expect(empty).toContainText("Each folder where a session runs shows up here.");
  await expect(search(page)).toHaveCount(0);
  await expect(empty.locator('[data-slot="moon"]')).toBeVisible();
  await noSidewaysScroll(page);
  await page.getByRole("link", { name: "All of dev" }).click();
  await expect(page.locator('a[data-slot="file-row"]').filter({ hasText: "README.md" })).toBeVisible();
  await page.goBack();
  await empty.getByRole("button", { name: "New session" }).click();
  await expect(page.getByRole("dialog", { name: "New session" })).toBeVisible();
}

/**
 * A list stands still while it is looked at: a session that says something keeps its place, however new its words are. One
 * that asks the owner goes to the top, and it and the rows that make room are seen to go there.
 */
export async function rowsKeepTheirPlaces(page: Page, mock: MockClient): Promise<void> {
  await page.addInitScript(() => {
    const moved: string[] = [];
    Object.defineProperty(window, "__moved", { value: moved });
    const { animate } = Element.prototype;
    Element.prototype.animate = function (this: Element, ...how) {
      if (this instanceof HTMLElement && this.dataset.session) moved.push(this.dataset.session);
      return animate.apply(this, how);
    };
  });
  const moved = () => page.evaluate(() => [...(window as unknown as { __moved: string[] }).__moved]);
  await mock.home("busy");
  await openSignedIn(page, mock, `/#/p/${NS}?root=shop`);
  await expect(rows(page)).toHaveCount(4);
  const ids = () => rows(page).evaluateAll((els) => els.map((el) => (el as HTMLElement).dataset.session!));
  const before = await ids();
  const [first, , third, done] = before as [string, string, string, string];
  await mock.patchSession(third, { title: "Speed up the search", lastActivityAt: Date.now() + 1000 });
  await expect(rows(page).filter({ hasText: "Speed up the search" })).toBeVisible();
  expect(await ids()).toEqual(before);
  expect(await moved()).toEqual([]);

  await mock.patchSession(done, { state: "awaiting_permission", pendingInputs: 1, lastActivityAt: Date.now() + 2000 });
  await expect.poll(ids).toEqual([done, ...before.slice(0, 3)]);
  const seen = await moved();
  expect([...new Set(seen)].sort()).toEqual([...before].sort());
  // Answered, it works again and goes down. With less motion it is there at once.
  await page.emulateMedia({ reducedMotion: "reduce" });
  await mock.patchSession(first, { state: "running", permissions: [], elicitations: [], lastActivityAt: Date.now() + 3000 });
  await expect.poll(ids).toEqual([done, before[1], third, first]);
  expect(await moved()).toEqual(seen);
}

/** The project's new name shows at once; when the hub refuses it, the old one is back and one line says so. */
export async function renamesAProject(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await mock.projects([{ root: "shop" }, { root: "lunafold" }, { root: "notes" }]);
  await openSignedIn(page, mock, "/#/projects");
  await page.locator('[data-slot="project-row"]').getByRole("link", { name: "shop" }).click();
  const title = page.locator('[data-slot="project-screen"] h1');
  await expect(title).toHaveText("shop");
  const rename = async (name: string) => {
    await page.getByRole("button", { name: "Project actions" }).click();
    await page.getByRole("dialog", { name: "shop", exact: true }).or(page.getByRole("dialog", { name: "The shop", exact: true })).getByRole("button", { name: "Rename" }).click();
    const sheet = page.getByRole("dialog", { name: "Rename this project" });
    await sheet.getByLabel("Name").fill(name);
    await sheet.getByRole("button", { name: "Save" }).click();
    await expect(sheet).toHaveCount(0);
  };
  await rename("The shop");
  await expect(title).toHaveText("The shop");
  // Slow to refuse: the page does not wait for it.
  await mock.delay(1500, { method: "PATCH", path: "/v1/projects/*" });
  await mock.fail({ method: "PATCH", path: (await mock.log()).find((r) => r.method === "PATCH")!.path, status: 422, code: "invalid_request" });
  await rename("Nobody's shop");
  await expect(title).toHaveText("Nobody's shop");
  await expect(title).toHaveText("The shop");
  await expect(page.locator('[data-slot="toast"]').last()).toContainText(/^Not renamed\./);
}

/** What the hub knows about a project stands on its page, a line that both themes can read, and not on another one's. */
export async function warningsOnTheProject(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await mock.warnings(["conflict_branch"]);
  await openSignedIn(page, mock, `/#/p/${NS}?root=shop`);
  const said = page.locator('[data-slot="project-screen"] [data-slot="warning"]');
  await expect(said).toHaveText([/^Two machines moved a git branch at once\. Both are kept\. refs\/lunafold\/conflicts\/x$/]);
  await readable(page, said, "a warning of a project");
  await page.goto(`/#/p/${NS}?root=notes`);
  await expect(rows(page)).toHaveCount(3);
  await expect(said).toHaveCount(0);
}
