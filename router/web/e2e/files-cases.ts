import type { Locator, Page } from "@playwright/test";
import { formatBytes } from "../src/lib/format.ts";
import { expect, leaveApp, openSignedIn, shiftOf, unlockOf, type MockClient } from "./fixtures.ts";
import { contrast, linesOf, settled, tabKey } from "./kit-cases.ts";
import { css, named, noSidewaysScroll, readable, stands, type Size } from "./look.ts";
import { MOCK_T0, NS, S_DEMO } from "./mock/ids.ts";
import { kept, mark } from "./shell-cases.ts";

// The files of a project and the editor, in cases that hold on a phone and on a laptop: files.look.spec.ts runs them
// at 390x844 in both phone browsers, files.laptop.spec.ts at 1440x900 and 820x1180.

const q = (path: string) => `?path=${encodeURIComponent(path)}`;
export const folder = (path = "") => `/#/files/${NS}${q(path)}`;
export const file = (path: string, full = false) => `/#/file/${NS}${q(path)}${full ? "&full=1" : ""}`;
export const editor = (path: string) => `/#/edit/${NS}${q(path)}`;
export const versions = (path: string) => `${file(path, true)}&show=versions`;
/** The folder with the list of what was deleted in it open, by the address it had before it was a part of the folder. */
export const deleted = (prefix = "") => `/#/deleted/${NS}?prefix=${encodeURIComponent(prefix)}`;
/** The folder with the list of what is in use in it open. */
export const inUse = (path = "") => `${folder(path)}&show=locks`;

/** The version of docs/plan.md that a second machine wrote at the same moment (mock/state.ts). */
export const PLAN_COPY = "docs/plan (conflict from Studio MacBook 2026-12-16 143005).md";
/** While the seeded lock on docs/budget.xlsx holds: a lock that has ended is no news. */
export const WHILE_LOCKED = 1_797_431_405_000 + 2 * 60_000;

/** A row of the folder list, by the file's name. */
export const row = (page: Page, name: string) => page.locator('a[data-slot="file-row"]').filter({ has: page.locator('[data-slot="file-name"]', { hasText: name }) });
/** What was deleted here, a row by its path in the folder. */
export const deletedItem = (page: Page, path: string) => page.locator('[data-slot="deleted-item"]').filter({ has: page.locator('[data-slot="item-name"]').getByText(path, { exact: true }) });
export const versionRows = (page: Page) => page.locator('[data-slot="version"]');
export const toasts = (page: Page) => page.locator('[data-slot="toast"]');

/** What can be done with the folder, or the file, behind the dots of its top bar. The menu has its name. */
export async function menuOf(page: Page, what: "Folder" | "File", name: string): Promise<Locator> {
  await page.getByRole("button", { name: `${what} actions` }).click();
  const menu = page.getByRole("dialog", { name, exact: true });
  await expect(menu).toBeVisible();
  return menu;
}

/** What a colour of the theme is now, as the browser says a colour. */
const token = (page: Page, name: string) =>
  page.evaluate((n) => {
    const probe = document.createElement("i");
    probe.style.color = `var(${n})`;
    document.body.append(probe);
    const colour = getComputedStyle(probe).color;
    probe.remove();
    return colour;
  }, name);

/**
 * What a file was at a commit (`atSeq`, files-api.md §9.1). The mock hub gives every file as it is now, so the texts of
 * the earlier versions come from here.
 */
export async function earlierVersions(page: Page, texts: Record<number, string>): Promise<void> {
  await page.route(/\/v1\/ns\/[^/]+\/file\?.*\batSeq=\d/, async (route) => {
    const seq = Number(new URL(route.request().url()).searchParams.get("atSeq"));
    const text = texts[seq];
    if (text === undefined) return route.continue();
    await route.fulfill({ status: 200, contentType: "text/plain; charset=utf-8", headers: { ETag: `"at-${seq}"` }, body: text });
  });
}

/** How an open Markdown document is laid out and drawn: its box, its type and what it holds. */
async function docLook(page: Page): Promise<Record<string, unknown>> {
  const body = page.locator('[data-slot="doc-body"]');
  await expect(body.getByRole("heading", { name: "Rate limits" })).toBeVisible();
  return body.evaluate((el) => {
    const box = el.getBoundingClientRect();
    const type = (selector: string) => {
      const s = getComputedStyle(el.querySelector(selector)!);
      return [s.fontFamily, s.fontSize, s.lineHeight, s.fontWeight, s.color].join(" / ");
    };
    return {
      x: Math.round(box.x),
      width: Math.round(box.width),
      height: Math.round(box.height),
      classes: el.className,
      heading: type("h3"),
      text: type("p"),
      code: type("pre"),
      table: type("table"),
      tags: [...el.querySelectorAll("*")].map((n) => n.tagName).join(" "),
      words: el.textContent,
    };
  });
}

/** A Markdown file opened from Files on a phone renders as it does when a link in the chat opens it. */
export async function markdownAsInChat(page: Page, mock: MockClient): Promise<void> {
  await mock.demo();
  await openSignedIn(page, mock, `/#/s/${S_DEMO}`);
  await page.locator('[data-slot="chat"]').getByRole("link", { name: "docs/rate-limits.md" }).click();
  await expect(page.locator('[data-slot="doc-panel"]')).toHaveAttribute("data-mode", "cover");
  const fromChat = await docLook(page);
  await page.goto(folder("shop/docs"));
  await row(page, "rate-limits.md").click();
  await expect(page.locator('[data-slot="file-screen"]')).toBeVisible();
  await expect(page.locator('[data-slot="doc-panel"]')).toHaveCount(0);
  expect(await docLook(page)).toEqual(fromChat);
}

const LONG = (word: string, more = 0) =>
  `# Notes\n\n${Array.from({ length: 60 }, (_, i) => `Paragraph ${i + 1}, ${word} draft: ${"words to read ".repeat(8)}`).join("\n\n")}\n${"\nOne more line at the end.".repeat(more)}\n`;

/**
 * An open document follows its file: another device writes it, and the new text takes the old one's place in the same
 * document, at the same place in it; a delete says the file is gone. On a phone the file screen shows it, from 768 px
 * the panel beside or over the folder.
 */
export async function followsTheFile(page: Page, mock: MockClient, size: "phone" | "laptop"): Promise<void> {
  await mock.remoteWrite(NS, "docs/long.md", LONG("first"));
  await openSignedIn(page, mock, folder("docs"));
  await row(page, "long.md").click();
  const doc = page.locator('[data-slot="doc-body"]');
  await expect(doc).toContainText("Paragraph 60, first draft");
  const scroller = page.locator(size === "phone" ? '[data-slot="file-screen"] [data-slot="page-scroll"]' : '[data-slot="doc-scroll"]');
  await scroller.evaluate((el) => el.scrollTo(0, 600));
  await mark(page, '[data-slot="doc-body"]');
  const header = page.locator(size === "phone" ? '[data-slot="file-screen"] [data-slot="screen-header"]' : '[data-slot="doc-view"] header');
  await expect(header).toContainText(formatBytes(Buffer.byteLength(LONG("first"))));

  const second = LONG("second", 40);
  await mock.remoteWrite(NS, "docs/long.md", second);
  await expect(doc).toContainText("Paragraph 60, second draft");
  await expect(doc).not.toContainText("first draft");
  // The same document, at the place it was read; the size in its header is the new one's.
  expect(await kept(page, '[data-slot="doc-body"]')).toBe(true);
  expect(Math.round(await scroller.evaluate((el) => el.scrollTop))).toBe(600);
  await expect(header).toContainText(formatBytes(Buffer.byteLength(second)));

  await mock.remoteWrite(NS, "docs/long.md", null);
  await expect(page.getByText("This file is gone. It was deleted or moved.")).toBeVisible();
}

/**
 * Restore says what came back: a folder with the files its delete removed, the rows below it that stay listed
 * because they were deleted before it, a single file, and a version of a file.
 */
export async function restoreSaysWhatCameBack(page: Page, mock: MockClient): Promise<void> {
  for (const [path, text] of [
    ["drafts/intro.md", "# Intro\n"],
    ["drafts/outline.md", "- one\n- two\n"],
    ["drafts/old.md", "old\n"],
  ] as const) {
    await mock.remoteWrite(NS, path, text);
  }
  await mock.remoteWrite(NS, "drafts/old.md", null);
  await mock.remoteWrite(NS, "drafts", null);
  await openSignedIn(page, mock, deleted());
  const items = page.locator('[data-slot="deleted-item"]');
  // The folder is a row of its own, and so is each file its delete removed and the one deleted before it.
  await expect(deletedItem(page, "drafts")).toContainText("Folder");
  for (const path of ["drafts/intro.md", "drafts/outline.md", "drafts/old.md", "notes/ideas.md"]) await expect(deletedItem(page, path)).toBeVisible();
  const listed = (await (await page.request.get(`/v1/ns/${NS}/deleted?prefix=`)).json()) as { items: Array<{ path: string; deletedSeq: number }> };
  const folderSeq = listed.items.find((it) => it.path === "drafts")!.deletedSeq;

  await deletedItem(page, "drafts").getByRole("button", { name: "Restore" }).click();
  const note = page.locator('[data-slot="restored"]');
  await expect(note).toHaveText("Restored drafts with 2 files. 1 item in drafts was deleted before the folder and is still listed: restore it by itself.");
  await expect(note).toHaveAttribute("role", "status");
  await expect(items).toHaveCount(2);
  await expect(deletedItem(page, "drafts/old.md")).toBeVisible();
  const restores = (await mock.log()).filter((r) => r.method === "POST" && r.path === `/v1/ns/${NS}/restore`);
  expect(restores.map((r) => r.body)).toEqual([expect.objectContaining({ path: "drafts", seq: folderSeq - 1, recursive: true, base: { absent: true } })]);
  const back = (await (await page.request.get(`/v1/ns/${NS}/entries${q("drafts")}`)).json()) as { entries: Array<{ path: string }> };
  expect(back.entries.map((e) => e.path)).toEqual(["drafts/intro.md", "drafts/outline.md"]);
  // It is in the folder over the list again, without a reload.
  await expect(row(page, "drafts")).toBeVisible();

  await deletedItem(page, "notes/ideas.md").getByRole("button", { name: "Restore" }).click();
  await expect(note).toHaveText("Restored notes/ideas.md.");
  await expect(items).toHaveCount(1);

  await page.goto(versions("docs/plan.md"));
  await versionRows(page).nth(1).getByRole("button", { name: /^Restore the version of / }).click();
  await expect(toasts(page).filter({ hasText: /^Restored the version of .+\./ })).toBeVisible();
}

/**
 * The editor: its header is the top bar of every screen, and CodeMirror draws on the page itself, in the colours of the
 * app's other code, in both themes. It follows the theme while it is open, with readable text everywhere.
 */
export async function editorLook(page: Page, mock: MockClient): Promise<void> {
  await page.emulateMedia({ colorScheme: "light" });
  await mock.demo();
  // As one gets there: from the open file, which Back returns to.
  await openSignedIn(page, mock, file("shop/gateway/middleware/ratelimit.go", true));
  await expect(page.locator('[data-slot="text-view"]')).toContainText("package middleware");
  await page.goto(editor("shop/gateway/middleware/ratelimit.go"));
  const screen = page.locator('[data-slot="editor-screen"]');
  const header = screen.locator('[data-slot="screen-header"]');
  await expect(header.getByRole("heading", { name: "ratelimit.go" })).toBeVisible();
  // Saved is the ordinary state: the bar says where the file is and nothing more.
  await expect(header.locator('[data-slot="editor-state"]')).toHaveAttribute("data-state", "saved");
  await expect(header.locator('[data-slot="editor-state"]')).toHaveText("");
  await expect(header).toContainText("shop / gateway / middleware");
  expect(await screen.evaluate((el) => el.closest(".lf-legacy") === null)).toBe(true);
  await expect(header.getByRole("link", { name: "Back" })).toBeVisible();
  await expect(header.getByRole("button", { name: "Save" })).toHaveAttribute("aria-disabled", "true");
  await noSidewaysScroll(page);

  const tokens = page.locator(".cm-content .cm-line span, .cm-gutterElement");
  const keyword = page.locator(".cm-content .cm-line span").getByText("package", { exact: true });
  const number = page.locator(".cm-content .cm-line span").getByText("1", { exact: true });
  const seen: string[] = [];
  // The system turns dark while the editor is open: the colours follow.
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await expect.poll(async () => (await css(keyword, "color")) === (await token(page, "--code-keyword")), { message: `${scheme}: a keyword` }).toBe(true);
    await expect.poll(async () => (await css(number, "color")) === (await token(page, "--code-number")), { message: `${scheme}: a number` }).toBe(true);
    expect(await css(page.locator(".cm-editor"), "background-color")).toBe("rgba(0, 0, 0, 0)");
    seen.push(await css(keyword, "color"), await css(number, "color"));
    await expect.poll(async () => Math.min(...(await contrast(tokens))), { message: scheme }).toBeGreaterThanOrEqual(4.5);
  }
  expect(new Set(seen).size).toBe(4);

  // The file's own page has the same words in the same colours: the way to the editor and back changes none.
  const inTheEditor = await wordColours(page.locator(".cm-content .cm-line"));
  await header.getByRole("link", { name: "Back" }).click();
  const text = page.locator('[data-slot="text-view"]');
  await expect(text).toContainText("package middleware");
  await expect.poll(() => wordColours(text)).toEqual(inTheEditor);
}

/** The words of a piece of code, each with its colour, in their order. */
const wordColours = (of: Locator) =>
  of.evaluateAll((lines) =>
    lines.flatMap((line) => {
      const out: string[] = [];
      const walk = document.createTreeWalker(line, NodeFilter.SHOW_TEXT);
      for (let node = walk.nextNode(); node; node = walk.nextNode()) {
        const colour = getComputedStyle(node.parentElement!).color;
        for (const word of node.nodeValue!.match(/[\w"]+/g) ?? []) out.push(`${word} ${colour}`);
      }
      return out;
    }),
  );

/** A sheet the folder menu opens gives the focus back to the menu's button, where the keyboard was, with its ring. */
export async function menuGivesTheFocusBack(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, folder("docs"));
  const more = page.getByRole("button", { name: "Folder actions" });
  await more.focus();
  await page.keyboard.press("Enter");
  const menu = page.getByRole("dialog", { name: "docs", exact: true });
  await menu.getByRole("button", { name: "New folder" }).focus();
  await page.keyboard.press("Enter");
  const sheet = page.getByRole("dialog", { name: "New folder" });
  await expect(sheet.getByLabel("Name")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(sheet).toBeHidden();
  await expect(more).toBeFocused();
  expect(await more.evaluate((el) => el.matches(":focus-visible") && getComputedStyle(el).boxShadow !== "none")).toBe(true);
}

/** A menu answers the arrow keys, and Escape closes it with the focus back on its dots. */
export async function menuFromTheKeyboard(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, file("docs/hello.txt", true));
  const dots = page.getByRole("button", { name: "File actions" });
  await dots.focus();
  await page.keyboard.press("Enter");
  const menu = page.getByRole("dialog", { name: "hello.txt", exact: true });
  await expect(menu).toBeVisible();
  // A popover opens with the focus on its first row, a sheet with the focus on the sheet.
  const first = menu.getByRole("button", { name: "Download" });
  if (page.viewportSize()!.width < 768) await page.keyboard.press("ArrowDown");
  await expect(first).toBeFocused();
  const said: string[] = [];
  for (let i = 0; i < 4; i++) {
    await page.keyboard.press("ArrowDown");
    said.push(await page.evaluate(() => document.activeElement?.textContent ?? ""));
  }
  expect(said).toEqual(["Open in another app", "Replace with a new version", "Rename or move", "Delete"]);
  await page.keyboard.press("ArrowUp");
  await expect(menu.getByRole("button", { name: "Rename or move" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(menu).toHaveCount(0);
  await expect(dots).toBeFocused();
}

/** On a laptop the folder stays beside the open file, its row marked, its list narrowed to the room it has. */
export async function folderBesideTheFile(page: Page, mock: MockClient, laptop: Size, tablet: Size): Promise<void> {
  // The rows below say how old a file is: hold the page's clock 4 days after the mock's files, whatever today is.
  await page.clock.setFixedTime(MOCK_T0 + 4 * 86_400_000);
  await page.setViewportSize(laptop);
  await openSignedIn(page, mock, folder("docs"));
  const head = page.locator('[data-slot="list-head"]');
  await expect(head).toBeVisible();
  await row(page, "hello.txt").click();
  const panel = page.locator('[data-slot="doc-panel"]');
  await expect(panel).toHaveAttribute("data-mode", "beside");
  await expect(panel.locator('[data-slot="text-view"]')).toHaveText("hello world");
  await expect(row(page, "hello.txt")).toHaveAttribute("aria-current", "true");
  if (mock.ourSessions) {
    // The list is the narrow one now: each row says its size and age on its second line.
    await expect(head).toBeHidden();
    await expect(row(page, "hello.txt")).toContainText("12 B · 4 d ago");
  } else {
    // Without the sessions at its left it has the room for its columns.
    await expect(head).toBeVisible();
    await expect(row(page, "hello.txt")).toContainText("4 d ago");
  }
  // Both glide to their places.
  await stands(page);
  const list = (await page.locator('[data-slot="file-list"]').boundingBox())!;
  const beside = (await panel.boundingBox())!;
  expect(list.x + list.width).toBeLessThanOrEqual(beside.x);
  // Narrower, the file lies over the folder, which stays as it was under it.
  await page.setViewportSize(tablet);
  await expect(panel).toHaveAttribute("data-mode", "over");
  await expect(row(page, "hello.txt")).toHaveAttribute("aria-current", "true");
}

/** A name that breaks a rule says which in words, in the rename sheet and in the New folder sheet. */
export async function namesInWords(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, file("docs/hello.txt", true));
  await (await menuOf(page, "File", "hello.txt")).getByRole("button", { name: "Rename or move" }).click();
  const rename = page.getByRole("dialog", { name: "Rename or move" });
  const name = rename.getByLabel("Name");
  for (const [typed, said] of [
    ["hello/world.txt", "Not a valid name: it cannot contain /."],
    ["..", "Not a valid name: . and .. cannot be names."],
    ["a\\b.txt", "Not a valid name: it cannot contain a backslash (\\)."],
  ] as const) {
    await name.fill(typed);
    await expect(name).toHaveAccessibleDescription(said);
    await expect(rename.getByRole("button", { name: "Save" })).toBeDisabled();
  }
  await page.keyboard.press("Escape");
  await page.goto(folder("docs"));
  await (await menuOf(page, "Folder", "docs")).getByRole("button", { name: "New folder" }).click();
  const create = page.getByRole("dialog", { name: "New folder" });
  await create.getByLabel("Name").fill("drafts/old");
  await expect(create.getByLabel("Name")).toHaveAccessibleDescription("Not a valid name: it cannot contain /.");
  await expect(create.getByRole("button", { name: "Create" })).toBeDisabled();
}

/**
 * The marked row of a folder beside its open file reads at 4.5 to 1 in both themes: its size and age on the accent,
 * and the word of a protected file.
 */
export async function markedRowReadable(page: Page, mock: MockClient): Promise<void> {
  await mock.signIn(page.context());
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    for (const path of ["docs/hello.txt", ".claude/settings.json"]) {
      await leaveApp(page);
      await page.goto(file(path));
      await expect(page.locator('[data-slot="doc-panel"]')).toHaveAttribute("data-mode", "beside");
      const marked = page.locator('a[data-slot="file-row"][aria-current="true"]');
      await expect(marked).toHaveCount(1);
      const texts = await marked.evaluate((row) => {
        let n = 0;
        for (const el of row.querySelectorAll("*")) {
          el.removeAttribute("data-own-text");
          if (el.getClientRects().length === 0 || ![...el.childNodes].some((c) => c.nodeType === Node.TEXT_NODE && c.textContent!.trim() !== "")) continue;
          el.setAttribute("data-own-text", "");
          n++;
        }
        return n;
      });
      expect(texts, `${path} ${scheme}`).toBeGreaterThanOrEqual(2);
      await expect.poll(async () => Math.min(...(await contrast(marked.locator("[data-own-text]")))), { message: `${path}, ${scheme}` }).toBeGreaterThanOrEqual(4.5);
    }
  }
}

/** Save shared files stands in the one column of the screens: it starts and ends where a folder does. */
export async function shareInTheColumn(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/share?error=too_large");
  const column = (target: Locator) => target.evaluate((el) => [el.getBoundingClientRect().left, el.getBoundingClientRect().right].map(Math.round));
  const notice = page.locator('[data-slot="notice"][data-tone="error"]');
  await expect(notice).toBeVisible();
  const share = await column(notice);
  await page.goto(folder("docs"));
  await expect(row(page, "hello.txt")).toBeVisible();
  // The rows reach a little out of the column, their names begin at it.
  expect(await column(page.locator('[data-slot="folder-nav"]'))).toEqual(share);
}

/**
 * The path of a folder: however deep it is, its end is in view with the folders right above, and it fades out where it is
 * cut. The rows start at the same place in every folder of a project, its top and what is below.
 */
export async function pathOfAFolder(page: Page, mock: MockClient): Promise<void> {
  const deep = "shop/src/components/checkout/forms/addresses/international/one-more-folder";
  await mock.home("busy");
  await mock.projects();
  await mock.remoteWrite(NS, `${deep}/form.ts`, "export {};\n");
  await openSignedIn(page, mock, folder("shop"));
  const top = () => page.locator('a[data-slot="file-row"]').first().evaluate((el) => Math.round(el.getBoundingClientRect().top));
  await expect(row(page, "README.md")).toBeVisible();
  const atTheTop = await top();
  await row(page, "src").click();
  await expect(row(page, "search.ts")).toBeVisible();
  await expect.poll(top).toBe(atTheTop);

  await page.goto(folder(deep));
  await expect(row(page, "form.ts")).toBeVisible();
  const path = page.getByRole("navigation", { name: "Folder path" });
  const cut = () => path.evaluate((el) => [el.style.getPropertyValue("--cut"), el.style.getPropertyValue("--more")]);
  await expect(path.getByText("one-more-folder")).toBeInViewport({ ratio: 0.99 });
  await expect(path.getByRole("link", { name: "international" })).toBeInViewport({ ratio: 0.99 });
  expect(await cut()).toEqual(["24px", "0px"]);
  // The way to its beginning, for a finger and for the keyboard.
  await path.getByRole("link").first().focus();
  await expect(path.getByRole("link").first()).toBeInViewport({ ratio: 0.99 });
  await expect.poll(cut).toEqual(["0px", "24px"]);
  await noSidewaysScroll(page);
}

/** The screens of the place, with what each must show before it is checked. */
export const SCREENS: Array<{ name: string; route: string; ready: (page: Page) => Promise<void> }> = [
  { name: "projects", route: "/#/projects", ready: (p) => expect(p.locator('[data-slot="space-row"]').first()).toBeVisible() },
  { name: "folder", route: folder("docs"), ready: (p) => expect(row(p, "hello.txt")).toBeVisible() },
  { name: "empty folder", route: folder("empty"), ready: (p) => expect(p.getByText("This folder is empty.")).toBeVisible() },
  { name: "a folder that is gone", route: folder("nowhere"), ready: (p) => expect(p.getByText("This folder is gone.")).toBeVisible() },
  { name: "text file", route: file("docs/hello.txt", true), ready: (p) => expect(p.locator('[data-slot="text-view"]')).toBeVisible() },
  { name: "document", route: file("docs/notes.md", true), ready: (p) => expect(p.locator('[data-slot="doc-body"]')).toBeVisible() },
  { name: "spreadsheet", route: file("docs/budget.xlsx", true), ready: (p) => expect(p.locator('[data-slot="sheet-table"]')).toBeVisible() },
  { name: "a file changed twice", route: file("docs/plan.md", true), ready: (p) => expect(p.locator('[data-slot="two-versions"]')).toBeVisible() },
  { name: "another machine's version", route: file(PLAN_COPY, true), ready: (p) => expect(p.getByRole("button", { name: "Look at cloud’s" })).toBeVisible() },
  { name: "protected file", route: file(".claude/settings.json", true), ready: (p) => expect(p.locator('[data-slot="protected-line"]')).toBeVisible() },
  { name: "versions", route: versions("docs/plan.md"), ready: (p) => expect(versionRows(p)).toHaveCount(2) },
  { name: "a file that is gone", route: file("notes/ideas.md", true), ready: (p) => expect(p.locator('[data-slot="file-gone"]')).toBeVisible() },
  { name: "deleted", route: deleted(), ready: (p) => expect(p.locator('[data-slot="deleted-item"]').first()).toBeVisible() },
  { name: "in use", route: inUse("docs"), ready: (p) => expect(p.locator('[data-slot="lock-item"]').first()).toBeVisible() },
  { name: "share", route: "/#/share?error=too_large", ready: (p) => expect(p.getByRole("alert")).toBeVisible() },
  { name: "editor", route: editor("docs/plan.md"), ready: (p) => expect(p.locator(".cm-content")).toContainText("Ship the web page") },
];

/**
 * Every screen of the place in the light and the dark theme: nothing wider than the window, every text readable
 * (4.5 to 1), every button and link named.
 */
export async function readableEverywhere(page: Page, mock: MockClient): Promise<void> {
  await page.clock.setFixedTime(WHILE_LOCKED);
  await mock.remoteWrite(NS, "docs/notes.md", "# Notes\n\nA line with a [link](plan.md), `code` and **more**.\n\n- one\n- two\n\n```ts\nconst a = 1; // one\n```\n");
  await mock.remoteWrite(NS, "empty/old.txt", "old\n");
  await mock.remoteWrite(NS, "empty/old.txt", null);
  await mock.signIn(page.context());
  for (const s of SCREENS) {
    await leaveApp(page);
    await page.goto(s.route);
    await s.ready(page);
    await noSidewaysScroll(page);
    await named(page.locator("main"));
    await readable(page, page.locator("main"), s.name);
  }
}

/** A finger's target is 44 px on a phone, in both directions, with what a control reaches beyond its box. */
export async function targetsForAFinger(page: Page, mock: MockClient): Promise<void> {
  await page.clock.setFixedTime(WHILE_LOCKED);
  await mock.signIn(page.context());
  for (const s of SCREENS.filter((x) => !["share", "editor"].includes(x.name) && !x.route.includes("empty") && !x.route.includes("notes.md"))) {
    await leaveApp(page);
    await page.goto(s.route);
    await s.ready(page);
    const small = await page.locator("main").evaluate((main) =>
      [...main.querySelectorAll<HTMLElement>("a[href], button:not(:disabled), summary")].flatMap((el) => {
        const box = el.getBoundingClientRect();
        // A link in running text is as high as its line (WCAG 2.5.8), and what is under the head's fade is not there to tap.
        if (box.width === 0 || el.closest('[data-slot="doc-body"], .sr-only') || getComputedStyle(el).visibility !== "visible") return [];
        // What covers a row, or reaches out of a small button, is an ::after of it.
        const after = getComputedStyle(el, "::after");
        const over = after.content !== "none" && after.position === "absolute" ? [parseFloat(after.width), parseFloat(after.height)] : [0, 0];
        const [w, h] = [Math.max(box.width, over[0]!), Math.max(box.height, over[1]!)];
        return w >= 43.5 && h >= 43.5 ? [] : [`${el.getAttribute("aria-label") ?? el.textContent?.trim().slice(0, 30)}: ${Math.round(w)}x${Math.round(h)}`];
      }),
    );
    expect(small, s.name).toEqual([]);
  }
}

/**
 * What can be done with a file is one list behind its dots, of rows of one height, Delete last and in red. Over them
 * stands what there is to know about it, a small word over each value.
 */
export async function fileActionsList(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, file("docs/hello.txt", true));
  const menu = await menuOf(page, "File", "hello.txt");
  const rows = menu.locator('[data-slot="menu-row"]');
  await expect(rows).toHaveText(["Download", "Open in another app", "Replace with a new version", "Rename or move", "Delete"]);
  await settled(menu);
  const boxes = await rows.evaluateAll((els) => els.map((el) => ({ x: el.getBoundingClientRect().x, width: el.getBoundingClientRect().width, height: el.getBoundingClientRect().height })));
  expect(boxes[0]!.height).toBeGreaterThanOrEqual(48);
  for (const b of boxes) {
    expect(Math.round(b.width)).toBe(Math.round(boxes[0]!.width));
    expect(Math.round(b.x)).toBe(Math.round(boxes[0]!.x));
    expect(Math.round(b.height)).toBe(Math.round(boxes[0]!.height));
  }
  const facts = menu.locator('[data-slot="values"]');
  await expect(facts.locator("dt")).toHaveText(["Changed by", "Changed", "Size", "Version"]);
  await expect(facts.locator("dd")).toHaveText(["Studio MacBook", /\d/, "12 B", "43"]);
  const first = (await facts.locator("dt").first().boundingBox())!;
  const value = (await facts.locator("dd").first().boundingBox())!;
  expect(value.y).toBeGreaterThanOrEqual(first.y + first.height - 1);
  expect(await css(rows.last(), "color")).not.toBe(await css(rows.first(), "color"));
  await readable(page, menu, "the file's menu");
}

/**
 * The versions are a part of the file: one line over its contents opens them in its place. A row says when, then by
 * which machine; a tap shows that version where the file was, with what can be done with it.
 */
export async function versionsInPlace(page: Page, mock: MockClient): Promise<void> {
  await earlierVersions(page, { 20: "# Plan\n\n- Fix the sync debounce\n" });
  await openSignedIn(page, mock, file("docs/plan.md", true));
  const line = page.getByRole("link", { name: /^Versions: Changed .+ by / });
  await expect(line).toHaveAttribute("aria-expanded", "false");
  await expect(versionRows(page)).toHaveCount(0);
  await line.click();
  await expect(line).toHaveAttribute("aria-expanded", "true");
  await expect(versionRows(page)).toHaveCount(2);
  // The address stays the file's own; the line's is the one to copy.
  expect(new URL(page.url()).hash).toBe(file("docs/plan.md", true).slice(1));
  await expect(line).toHaveAttribute("href", `#/file/${NS}?path=docs%2Fplan.md&full=1&show=versions`);

  const history = (await (await page.request.get(`/v1/ns/${NS}/history${q("docs/plan.md")}`)).json()) as { versions: Array<{ committedAt: number }> };
  // The month as the page's language says it in short, the minutes, and no seconds.
  const said = await page.evaluate((at) => {
    const d = new Date(at);
    const two = (n: number) => String(n).padStart(2, "0");
    return { month: d.toLocaleString(undefined, { month: "short" }), minutes: `:${two(d.getMinutes())}`, seconds: `:${two(d.getMinutes())}:${two(d.getSeconds())}` };
  }, history.versions[1]!.committedAt);
  const [now, before] = [versionRows(page).nth(0), versionRows(page).nth(1)];
  await expect(now.locator('[data-slot="item-name"]')).toHaveText("Now");
  // The machine that wrote each: the server the newest one, the computer the one before.
  await expect(now.locator('[data-slot="item-meta"]')).toContainText("cloud · 71 B");
  await expect(before.locator('[data-slot="item-meta"]')).toContainText("Studio MacBook · ");
  const title = before.locator('[data-slot="item-name"]');
  await expect(title).toContainText(said.month);
  await expect(title).toContainText(said.minutes);
  await expect(title).not.toContainText(said.seconds);
  // The one that shows is marked, and only an earlier one can be restored.
  await expect(now.getByRole("button", { name: "Now" })).toHaveAttribute("aria-pressed", "true");
  await expect(now.getByRole("button", { name: /^Restore/ })).toHaveCount(0);
  await expect(before.getByRole("button", { name: /^Restore the version of / })).toHaveText("Restore");
  // Each row's second part stands under the one above, with a button at the row's end or without one.
  const left = (of: Locator) => of.locator('[data-slot="item-meta"]').evaluate((el) => Math.round(el.getBoundingClientRect().left));
  expect(await left(now)).toBe(await left(before));

  const text = page.locator('[data-slot="doc-body"]');
  await expect(text).toContainText("Write the report");
  await title.getByRole("button").click();
  await expect(text).toContainText("Fix the sync debounce");
  await expect(text).not.toContainText("Write the report");
  const bar = page.locator('[data-slot="version-bar"]');
  await expect(bar).toContainText(/^The version of .+, by Studio MacBook/);
  await expect(bar.getByRole("button")).toHaveText(["Restore", "Download", "Back to now"]);
  // In one row, and on a phone each of them for a finger.
  const boxes = await bar.getByRole("button").evaluateAll((els) => els.map((el) => ({ top: Math.round(el.getBoundingClientRect().top), height: el.getBoundingClientRect().height })));
  expect(new Set(boxes.map((b) => b.top)).size).toBe(1);
  if (page.viewportSize()!.width < 768) for (const b of boxes) expect(b.height).toBeGreaterThanOrEqual(43.5);
  await readable(page, bar, "the bar over an earlier version");
  await bar.getByRole("button", { name: "Back to now" }).click();
  await expect(bar).toHaveCount(0);
  await expect(text).toContainText("Write the report");
}

/**
 * A folder with room for its columns: their names over them, the rows under each other without a line between them, a
 * ring drawn inside the row the keyboard is on.
 */
export async function folderColumns(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, folder("docs"));
  const list = page.locator('[data-slot="file-rows"]');
  const rows = list.locator('a[data-slot="file-row"]');
  // Eight files, and one of them is the other version of docs/plan.md: that is no file of its own.
  await expect(rows).toHaveCount(7);
  const head = page.locator('[data-slot="list-head"]');
  await expect(head.locator("span")).toHaveText(["", "Name", "Size", "Changed", "Changed by"]);
  const lines = await rows.evaluateAll((els) => els.map((el) => ({ top: el.getBoundingClientRect().top, bottom: el.getBoundingClientRect().bottom, line: getComputedStyle(el).borderBottomWidth, width: el.getBoundingClientRect().width })));
  lines.forEach((l, i) => {
    expect(l.line).toBe("0px");
    expect(Math.round(l.width)).toBe(Math.round(lines[0]!.width));
    if (i > 0) expect(Math.abs(l.top - lines[i - 1]!.bottom)).toBeLessThanOrEqual(0.5);
  });
  // Each column starts, or ends, where its name does.
  const [name, size, changed, by] = await Promise.all([1, 2, 3, 4].map(async (i) => (await head.locator("span").nth(i).boundingBox())!));
  const cells = rows.first().locator(":scope > span");
  const cell = async (i: number) => (await cells.nth(i).boundingBox())!;
  expect(Math.abs(name!.x - (await rows.first().locator('[data-slot="file-name"]').boundingBox())!.x)).toBeLessThanOrEqual(1);
  expect(Math.abs(size!.x + size!.width - ((await cell(1)).x + (await cell(1)).width))).toBeLessThanOrEqual(1);
  expect(Math.abs(changed!.x - (await cell(2)).x)).toBeLessThanOrEqual(1);
  expect(Math.abs(by!.x - (await cell(3)).x)).toBeLessThanOrEqual(1);
  // What is to say about a file stands right after its name, not out among the columns.
  const twice = row(page, "plan.md");
  const mark = twice.locator('[data-slot="file-mark"]');
  await expect(mark).toHaveText("Changed on 2 machines");
  const [title, word] = [(await twice.locator('[data-slot="file-name"]').boundingBox())!, (await mark.boundingBox())!];
  expect(word.x - (title.x + title.width)).toBeGreaterThanOrEqual(0);
  expect(word.x - (title.x + title.width)).toBeLessThanOrEqual(12);
  await rows.nth(1).focus();
  await page.keyboard.press("Shift+Tab");
  await expect(rows.first()).toBeFocused();
  await expect.poll(() => css(rows.first(), "box-shadow")).toContain("inset");
}

/**
 * What was deleted here, what is in use here, and a file that two machines changed at once are parts of the folder and of
 * the file, and say so in a few words.
 */
export async function partsOfTheFolder(page: Page, mock: MockClient): Promise<void> {
  await page.clock.setFixedTime(WHILE_LOCKED);
  await openSignedIn(page, mock, folder("notes"));
  // The folder went with its last file: what was deleted in it is one tap away, with how many there are.
  await expect(page.getByText("This folder is gone.")).toBeVisible();
  const fold = page.getByRole("button", { name: /^Deleted here · 1$/ });
  await fold.click();
  await expect(fold).toHaveAttribute("aria-expanded", "true");
  await expect(deletedItem(page, "ideas.md").locator('[data-slot="item-meta"]')).toContainText(/\d.*\s·\s\S/);
  await readable(page, page.locator('[data-slot="deleted-here"]'), "what was deleted here");

  await leaveApp(page);
  await page.goto(folder("docs"));
  // The file in use says so on its row, and the folder has the list of them behind its dots.
  await expect(row(page, "budget.xlsx")).toContainText("in use by Files app");
  await (await menuOf(page, "Folder", "docs")).getByRole("button", { name: "Files in use" }).click();
  const locks = page.getByRole("region", { name: "In use" });
  await expect(locks.locator('[data-slot="lock-item"]')).toHaveText(/^budget\.xlsx\s*In use by Files app\s·\sends\sin\s8\smin\s*Release$/);
  await readable(page, locks, "what is in use here");
  await locks.getByRole("button", { name: "Close the list of files in use" }).click();
  await expect(locks).toHaveCount(0);

  // The file itself says it too, with the way to end it.
  await leaveApp(page);
  await page.goto(file("docs/budget.xlsx", true));
  await expect(page.locator('[data-slot="lock-line"]')).toHaveText(/^In use by Files app\. It ends\sin\s8\smin\.\s*Release$/);

  await leaveApp(page);
  await page.goto(file("docs/plan.md", true));
  const asks = page.getByRole("region", { name: "Two versions of this file" });
  await expect(asks.getByRole("heading")).toHaveText("Two machines changed this file at once");
  await expect(asks).toContainText(/You see the one from cloud, .+\. The one from Studio MacBook, .+, is kept too\./);
  // Each answer says whose version stays, whichever of the two shows.
  const answers = ["Keep cloud’s", "Keep Studio MacBook’s"];
  await expect(asks.locator('[data-slot="answers"] button')).toHaveText(answers);
  // Two equal answers look equal.
  const looks = await asks.locator('[data-slot="answers"] button').evaluateAll((els) => els.map((el) => [getComputedStyle(el).backgroundColor, getComputedStyle(el).color].join(" ")));
  expect(looks[0]).toBe(looks[1]);
  await readable(page, asks, "two versions of a file");

  // What differs, line by line, each line by whose it is; the keyboard stays with what else there is to look at.
  await asks.getByRole("button", { name: "Compare the two" }).focus();
  await page.keyboard.press("Enter");
  await expect(asks).toContainText(/You see what differs between the one from cloud, .+, and the one from Studio MacBook, /);
  const differs = page.getByRole("group", { name: "What differs" });
  await expect(differs.locator('[data-kind="removed"]')).toHaveText([/- Fix the sync debounce$/, /- Ship the web page$/, /- Write the report$/]);
  await expect(differs.locator('[data-kind="added"]')).toHaveText([/- Fix the sync debounce \(laptop copy\)$/]);
  await expect(page.getByText("Only in cloud’s")).toBeVisible();
  await expect(page.getByText("Only in Studio MacBook’s")).toBeVisible();
  await expect(asks.getByRole("button", { name: "Look at cloud’s" })).toBeFocused();
  await expect(asks.locator('[data-slot="answers"] button')).toHaveText(answers);
  await readable(page, page.locator('[data-slot="compared"]'), "what differs");
  await noSidewaysScroll(page);
}

/** An empty list says so in one line, readable in both themes; an empty folder has the one next step. */
export async function emptyLists(page: Page, mock: MockClient): Promise<void> {
  await mock.remoteWrite(NS, "empty/old.txt", "old\n");
  await mock.remoteWrite(NS, "empty/old.txt", null);
  await mock.signIn(page.context());
  for (const [route, said] of [
    [inUse("archive"), "No file here is in use."],
    [deleted("docs"), "No deleted files here."],
    [folder("empty"), "This folder is empty."],
  ] as const) {
    await leaveApp(page);
    await page.goto(route);
    const words = page.getByText(said, { exact: true });
    await expect(words).toBeVisible();
    await readable(page, words.locator(".."), said);
  }
  const chooser = page.waitForEvent("filechooser");
  await page.getByRole("button", { name: "Add files" }).click();
  await (await chooser).setFiles({ name: "first.txt", mimeType: "text/plain", buffer: Buffer.from("first\n") });
  await expect(row(page, "first.txt")).toBeVisible();
}

/** The share's error is not a dead end: it has its alert icon, and a way on to Projects, where the files are. */
export async function shareErrorWayBack(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/share?error=too_large");
  const notice = page.getByRole("alert");
  await expect(notice).toHaveText("The files are too large to share (at most 100\u00a0MB together).");
  await expect(notice.locator('svg[aria-hidden="true"]')).toHaveCount(1);
  // The number stays with its unit, on a phone too.
  expect(await linesOf(notice, /100\sMB/)).toEqual([1]);
  const back = page.locator('[data-slot="page-scroll"]').getByRole("link", { name: "Projects" });
  await expect(back).toBeVisible();
  await expect(back).toHaveAttribute("href", "#/projects");
  await readable(page, page.locator('[data-slot="page-scroll"]'), "the share's error");
  await back.click();
  await expect(page).toHaveURL(/#\/projects$/);
  await expect(page.locator('[data-slot="projects-screen"]')).toBeVisible();
}

/**
 * The top bar of a folder: Upload, and what else can be done with it behind the dots, which end where the column does.
 * From 768 px Upload is an icon and its word, on a phone the icon alone, as large as the arrow back. Its name stays.
 */
export async function folderHead(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, folder("docs"));
  const wide = page.viewportSize()!.width >= 768;
  const head = page.locator('[data-slot="screen-header"]');
  await expect(row(page, "hello.txt")).toBeVisible();
  const [upload, dots] = [head.getByRole("button", { name: "Upload files", exact: true }), head.getByRole("button", { name: "Folder actions" })];
  const [u, d] = [(await upload.boundingBox())!, (await dots.boundingBox())!];
  expect(d.x).toBeGreaterThanOrEqual(u.x + u.width);
  expect(Math.round(u.height)).toBe(44);
  if (wide) {
    await expect(upload).toHaveText("Upload");
    expect(u.width).toBeGreaterThan(u.height * 2);
    const path = (await page.locator('[data-slot="folder-path"]').boundingBox())!;
    expect(Math.abs(d.x + d.width - (path.x + path.width))).toBeLessThanOrEqual(1);
  } else {
    await expect(upload).toHaveText("");
    expect(Math.round(u.width)).toBe(44);
    expect(Math.round(d.width)).toBe(44);
    expect(Math.round((await head.getByRole("link", { name: "Back" }).boundingBox())!.height)).toBe(44);
  }
  await readable(page, head, "the head of a folder");
}

/** What cannot be taken back is said in red words, 4.5 to 1 in both themes, and never on a red ground. */
export async function deleteIsRed(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, file("docs/hello.txt", true));
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await (await menuOf(page, "File", "hello.txt")).getByRole("button", { name: "Delete" }).click();
    const dialog = page.getByRole("alertdialog", { name: "Delete this file?" });
    await settled(dialog);
    const button = dialog.getByRole("button", { name: "Delete", exact: true });
    await expect.poll(async () => (await css(button, "color")) === (await token(page, "--destructive")), { message: scheme }).toBe(true);
    await expect.poll(async () => Math.min(...(await contrast(button))), { message: scheme }).toBeGreaterThanOrEqual(4.5);
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
  }
}

/** The keyboard goes through the rows of a folder with the arrows, and Tab goes on as always. */
export async function rowsFromTheKeyboard(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await openSignedIn(page, mock, folder("docs"));
  const rows = page.locator('a[data-slot="file-row"]');
  await expect(rows).toHaveCount(7);
  await rows.first().focus();
  await page.keyboard.press("ArrowDown");
  await page.keyboard.press("ArrowDown");
  await expect(rows.nth(2)).toBeFocused();
  await page.keyboard.press("ArrowUp");
  await expect(rows.nth(1)).toBeFocused();
  await page.keyboard.press(tabKey(browserName));
  await expect(rows.nth(2)).toBeFocused();
}

/**
 * Nothing jumps when it arrives: with every answer of the hub 600 ms late, what stands in for a folder, a file and the
 * editor has its shape (D-412). Only Chromium can measure it.
 */
export async function filesDoNotJump(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await mock.remoteWrite(NS, "shop/src/list.ts", Array.from({ length: 40 }, (_, i) => `export const n${i} = ${i};`).join("\n"));
  await openSignedIn(page, mock);
  const jumped: Record<string, string[]> = {};
  for (const [at, ready] of [
    [folder("shop"), 'a[data-slot="file-row"]'],
    [folder("shop/src"), 'a[data-slot="file-row"]'],
    [file("shop/src/list.ts", true), '[data-slot="text-view"]'],
    [file("notes/trip.md", true), '[data-slot="doc-body"]'],
    [file("notes/ideas.md", true), '[data-slot="two-versions"]'],
    [versions("notes/trip.md"), '[data-slot="version"]'],
    [editor("shop/src/list.ts"), ".cm-content"],
  ] as const) {
    const shift = await shiftOf(page, async () => {
      await leaveApp(page);
      await page.evaluate(() => localStorage.clear());
      await mock.delay(600);
      await page.goto(at);
      await expect(page.locator(ready).first()).toBeVisible();
      await page.waitForTimeout(1500);
      await mock.delay(0);
    });
    if (shift && shift.sum >= 0.02) jumped[`${at}: ${shift.sum.toFixed(3)}`] = shift.what;
  }
  expect(jumped).toEqual({});
}

/** What the page says of a protected file: that it can make tools run code, and what a change of it asks for. */
export const protectedWords = async (page: Page) => `Protected: it can make tools run code. Changing it asks for ${await unlockOf(page)}.`;
