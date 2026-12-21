import type { Locator, Page } from "@playwright/test";
import { formatBytes } from "../src/lib/format.ts";
import { expect, leaveApp, openSignedIn, type MockClient } from "./fixtures.ts";
import { contrast, edgeContrast, linesOf, settled } from "./kit-cases.ts";
import { MOCK_T0, NS, S_DEMO } from "./mock/ids.ts";
import { kept, mark, type Size } from "./shell-cases.ts";

// The Files place and the editor in the new look, in cases that hold on a phone and on a laptop: files.look.spec.ts
// runs them at 390x844 in both phone browsers, files.laptop.spec.ts at 1440x900 and 820x1180.

const q = (path: string) => `?path=${encodeURIComponent(path)}`;
export const folder = (path = "") => `/#/files/${NS}${q(path)}`;
export const file = (path: string, full = false) => `/#/file/${NS}${q(path)}${full ? "&full=1" : ""}`;
export const editor = (path: string) => `/#/edit/${NS}${q(path)}`;
const deleted = `/#/deleted/${NS}?prefix=`;

/** A row of the folder list, by the file's name. */
export const row = (page: Page, name: string) => page.locator('a[data-slot="file-row"]').filter({ has: page.locator('[data-slot="file-name"]', { hasText: name }) });
const listRows = (page: Page) => page.locator('[data-slot="list-row"]');
/** A row of a list screen whose title is exactly `title`. */
const listRow = (page: Page, title: string) => listRows(page).filter({ has: page.locator('[data-slot="list-row-title"]').getByText(title, { exact: true }) });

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
  const scroller = page.locator(size === "phone" ? '[data-slot="file-screen"] [data-slot="screen-body"]' : '[data-slot="doc-scroll"]');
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
  await expect(page.getByText("This file is not here anymore. It was deleted or moved.")).toBeVisible();
}

/**
 * Restore says what came back: a folder with the files its delete removed, the rows below it that stay listed
 * because they were deleted before it, a single file, and a version from the history.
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
  await openSignedIn(page, mock, deleted);
  // The folder is a row of its own, and so is each file its delete removed and the one deleted before it.
  await expect(listRow(page, "drafts")).toContainText("folder");
  for (const path of ["drafts/intro.md", "drafts/outline.md", "drafts/old.md", "notes/ideas.md"]) await expect(listRow(page, path)).toBeVisible();
  const listed = (await (await page.request.get(`/v1/ns/${NS}/deleted?prefix=`)).json()) as { items: Array<{ path: string; deletedSeq: number }> };
  const folderSeq = listed.items.find((it) => it.path === "drafts")!.deletedSeq;

  await listRow(page, "drafts").getByRole("button", { name: "Restore" }).click();
  const note = page.locator('[data-slot="restored"]');
  await expect(note).toHaveText("Restored drafts with 2 files. 1 item in drafts was deleted before the folder and is still listed: restore it by itself.");
  await expect(note).toHaveAttribute("role", "status");
  await expect(listRows(page)).toHaveCount(2);
  await expect(listRow(page, "drafts/old.md")).toBeVisible();
  const restores = (await mock.log()).filter((r) => r.method === "POST" && r.path === `/v1/ns/${NS}/restore`);
  expect(restores.map((r) => r.body)).toEqual([expect.objectContaining({ path: "drafts", seq: folderSeq - 1, recursive: true, base: { absent: true } })]);
  const back = (await (await page.request.get(`/v1/ns/${NS}/entries${q("drafts")}`)).json()) as { entries: Array<{ path: string }> };
  expect(back.entries.map((e) => e.path)).toEqual(["drafts/intro.md", "drafts/outline.md"]);

  await listRow(page, "notes/ideas.md").getByRole("button", { name: "Restore" }).click();
  await expect(note).toHaveText("Restored notes/ideas.md.");
  await expect(listRows(page)).toHaveCount(1);

  await page.goto(`/#/history/${NS}${q("docs/plan.md")}`);
  await listRows(page).nth(1).getByRole("button", { name: "Restore" }).click();
  await page.getByRole("alertdialog", { name: "Restore this version?" }).getByRole("button", { name: "Restore" }).click();
  await expect(page.locator('[data-slot="toast"]').filter({ hasText: /^Restored the version of .+\.$/ })).toBeVisible();
}

/**
 * The editor: its header is the new screens' header (no old look around it), and CodeMirror draws on the page's
 * tokens in both themes, following the theme while it is open, with readable text everywhere.
 */
export async function editorLook(page: Page, mock: MockClient): Promise<void> {
  await page.emulateMedia({ colorScheme: "light" });
  await mock.demo();
  await openSignedIn(page, mock, editor("shop/gateway/middleware/ratelimit.go"));
  const screen = page.locator('[data-slot="editor-screen"]');
  const header = screen.locator('[data-slot="screen-header"]');
  await expect(header.getByRole("heading", { name: "ratelimit.go" })).toBeVisible();
  await expect(header.locator('[data-slot="editor-state"]')).toHaveText("saved");
  expect(await screen.evaluate((el) => el.closest(".lf-legacy") === null)).toBe(true);
  await expect(header.getByRole("button", { name: "Close" })).toBeVisible();
  await expect(header.getByRole("button", { name: "Save" })).toHaveAttribute("aria-disabled", "true");

  const tokens = page.locator(".cm-content .cm-line span, .cm-gutterElement");
  const keyword = page.locator(".cm-content .cm-line span").getByText("package", { exact: true });
  const constant = page.locator(".cm-content .cm-line span").getByText("true", { exact: true });
  const css = (el: typeof keyword, p: string) => el.evaluate((n, prop) => getComputedStyle(n).getPropertyValue(prop), p);
  await expect.poll(() => css(keyword, "color")).toBe("rgb(107, 75, 216)");
  expect(await css(page.locator(".cm-editor"), "background-color")).toBe("rgb(255, 255, 255)");
  const lightConstant = await css(constant, "color");
  await expect.poll(async () => Math.min(...(await contrast(tokens)))).toBeGreaterThanOrEqual(4.5);

  // The system turns dark while the editor is open: the tokens and CodeMirror's own colors follow.
  await page.emulateMedia({ colorScheme: "dark" });
  await expect.poll(() => css(keyword, "color")).toBe("rgb(185, 166, 255)");
  expect(await css(page.locator(".cm-editor"), "background-color")).toBe("rgb(20, 18, 33)");
  await expect.poll(() => css(constant, "color")).toBe("rgb(242, 193, 78)");
  expect(lightConstant).not.toBe("rgb(242, 193, 78)");
  await expect.poll(async () => Math.min(...(await contrast(tokens)))).toBeGreaterThanOrEqual(4.5);
}

/** A sheet the folder menu opens gives the focus back to the menu's button, where the keyboard was, with its ring. */
export async function menuGivesTheFocusBack(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, folder("docs"));
  const more = page.getByRole("button", { name: "More file actions" });
  await more.focus();
  await page.keyboard.press("Enter");
  const menu = page.getByRole("dialog", { name: "Folder" });
  await menu.getByRole("button", { name: "New folder" }).focus();
  await page.keyboard.press("Enter");
  const sheet = page.getByRole("dialog", { name: "New folder" });
  await expect(sheet.getByLabel("Name")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(sheet).toBeHidden();
  await expect(more).toBeFocused();
  expect(await more.evaluate((el) => el.matches(":focus-visible") && getComputedStyle(el).boxShadow !== "none")).toBe(true);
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
  // The list is the narrow one now: each row says its size and age on its second line.
  await expect(head).toBeHidden();
  await expect(row(page, "hello.txt")).toContainText("12 B · 4 d ago");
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
  await page.getByRole("button", { name: "Rename or move" }).click();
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
  await page.getByRole("button", { name: "More file actions" }).click();
  await page.getByRole("dialog", { name: "Folder" }).getByRole("button", { name: "New folder" }).click();
  const create = page.getByRole("dialog", { name: "New folder" });
  await create.getByLabel("Name").fill("drafts/old");
  await expect(create.getByLabel("Name")).toHaveAccessibleDescription("Not a valid name: it cannot contain /.");
  await expect(create.getByRole("button", { name: "Create" })).toBeDisabled();
}

/**
 * The marked row of a folder beside its open file reads at 4.5 to 1 in both themes: its size and age on the accent,
 * and the chip of a protected file.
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

/** Save shared files starts at the left of its screen, as the other screens of the place do. */
export async function shareStartsAtTheLeft(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/share?error=too_large");
  const notice = page.locator('[data-slot="notice"][data-tone="error"]');
  await expect(notice).toBeVisible();
  const main = (await page.getByRole("main").boundingBox())!;
  // The screens' own margin from 768 px, not the half of what a narrow column leaves.
  expect((await notice.boundingBox())!.x - main.x).toBeLessThanOrEqual(24);
}

/** The screens of the place, with what each must show before it is checked. */
export const SCREENS: Array<{ name: string; route: string; ready: (page: Page) => Promise<void> }> = [
  { name: "spaces", route: "/#/files", ready: (p) => expect(p.locator('[data-slot="space-row"]').first()).toBeVisible() },
  { name: "folder", route: folder("docs"), ready: (p) => expect(row(p, "hello.txt")).toBeVisible() },
  { name: "text file", route: file("docs/hello.txt", true), ready: (p) => expect(p.locator('[data-slot="text-view"]')).toBeVisible() },
  { name: "document", route: file("docs/plan.md", true), ready: (p) => expect(p.locator('[data-slot="doc-body"]')).toBeVisible() },
  { name: "conflict copy", route: file("docs/plan (conflict from Studio MacBook 2026-12-16 143005).md", true), ready: (p) => expect(p.getByRole("button", { name: "Use this version" })).toBeVisible() },
  { name: "protected file", route: file(".claude/settings.json", true), ready: (p) => expect(p.getByText("Changing this file asks for your passkey.")).toBeVisible() },
  { name: "history", route: `/#/history/${NS}${q("docs/plan.md")}`, ready: (p) => expect(listRows(p)).toHaveCount(2) },
  { name: "deleted", route: deleted, ready: (p) => expect(listRows(p).first()).toBeVisible() },
  { name: "conflicts", route: `/#/conflicts/${NS}`, ready: (p) => expect(listRows(p).first()).toBeVisible() },
  { name: "locks", route: `/#/locks/${NS}?prefix=`, ready: (p) => expect(listRows(p).first()).toBeVisible() },
  { name: "share", route: "/#/share?error=too_large", ready: (p) => expect(p.getByRole("alert")).toBeVisible() },
  { name: "editor", route: editor("docs/plan.md"), ready: (p) => expect(p.locator(".cm-content")).toContainText("Ship the web page") },
];

/**
 * Every screen of the place in the light and the dark theme: nothing wider than the window, every text readable
 * (4.5 to 1), every button and link named.
 */
export async function readableEverywhere(page: Page, mock: MockClient): Promise<void> {
  await mock.signIn(page.context());
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    for (const s of SCREENS) {
      const what = `${s.name}, ${scheme}`;
      await leaveApp(page);
      await page.goto(s.route);
      await s.ready(page);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth), what).toBeLessThanOrEqual(0);
      // The elements that hold text of their own, where it shows; a dimmed button with nothing to do is left out.
      const texts = await page.locator("main").evaluate((main) => {
        let n = 0;
        for (const el of main.querySelectorAll("*")) {
          el.removeAttribute("data-own-text");
          const own = [...el.childNodes].some((c) => c.nodeType === Node.TEXT_NODE && c.textContent!.trim() !== "");
          if (!own || el.getClientRects().length === 0 || el.closest("[aria-disabled=true], .sr-only")) continue;
          el.setAttribute("data-own-text", "");
          n++;
        }
        return n;
      });
      expect(texts, what).toBeGreaterThan(0);
      const ratios = await contrast(page.locator("[data-own-text]"));
      const worst = ratios.indexOf(Math.min(...ratios));
      const said = await page.locator("[data-own-text]").nth(worst).evaluate((el) => `"${el.textContent?.trim().slice(0, 40)}" (${el.tagName.toLowerCase()}.${el.className})`);
      expect(ratios[worst], `${what}: ${said}`).toBeGreaterThanOrEqual(4.5);
      const unnamed = await page.locator("main").evaluate((main) =>
        [...main.querySelectorAll("button, a[href]")]
          .filter((el) => el.getClientRects().length > 0)
          .filter((el) => !(el.getAttribute("aria-label") || el.textContent?.trim() || el.getAttribute("title")))
          .map((el) => el.outerHTML.slice(0, 120)),
      );
      expect(unnamed, what).toEqual([]);
    }
  }
}

// Round 4 of the new look: the file screen's actions, the history, the folder's table, the sparse screens, the empty
// lists and the share error.

const css = (target: Locator, property: string) => target.evaluate((el, p) => getComputedStyle(el).getPropertyValue(p), property);

/** Every text of `texts` reads at 4.5 to 1 or more, in the light and in the dark theme. */
async function readsInBothThemes(page: Page, texts: Locator, what: string): Promise<void> {
  expect(await texts.count(), what).toBeGreaterThan(0);
  for (const scheme of ["light", "dark"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await expect.poll(async () => Math.min(...(await contrast(texts))), { message: `${what}, ${scheme}` }).toBeGreaterThanOrEqual(4.5);
  }
}

/**
 * The file screen: History, Replace with new version, Rename or move and Delete are one list of rows of one height,
 * each as wide as the list, Delete last, at every width. The Details card holds its title, so that beside the preview
 * its top is the preview's; "Changed by" names the device and "Changed" the date.
 */
export async function fileActionsList(page: Page, mock: MockClient, size: "phone" | "laptop"): Promise<void> {
  await openSignedIn(page, mock, file("docs/hello.txt", true));
  const manage = page.locator('[data-slot="file-manage"]');
  const rows = manage.locator(":scope > a, :scope > button");
  await expect(rows).toHaveText(["History", "Replace with new version", "Rename or move", "Delete"]);
  await expect(manage.getByRole("link", { name: "History" })).toBeVisible();
  for (const name of ["Replace with new version", "Rename or move", "Delete"]) await expect(manage.getByRole("button", { name, exact: true })).toBeVisible();
  const list = (await manage.boundingBox())!;
  const boxes = await rows.evaluateAll((els) => els.map((el) => ({ x: el.getBoundingClientRect().x, width: el.getBoundingClientRect().width, height: el.getBoundingClientRect().height })));
  expect(boxes[0]!.height).toBeGreaterThanOrEqual(48);
  for (const b of boxes) {
    // Inside the card's border, from edge to edge.
    expect(Math.round(b.width)).toBe(Math.round(list.width - 2));
    expect(Math.round(b.x)).toBe(Math.round(list.x + 1));
    expect(Math.round(b.height)).toBe(Math.round(boxes[0]!.height));
  }
  const details = page.locator('[data-slot="file-details"]');
  await expect(details.getByRole("heading", { name: "Details" })).toBeVisible();
  await expect(details.locator("dt")).toHaveText(["Changed by", "Changed", "Version"]);
  await expect(details.locator("dd").first()).toHaveText("Studio MacBook");
  const preview = (await page.locator('[data-slot="file-preview"]').boundingBox())!;
  const card = (await details.boundingBox())!;
  if (size === "laptop") {
    expect(Math.abs(card.y - preview.y)).toBeLessThanOrEqual(1);
    expect(card.x).toBeGreaterThan(preview.x + preview.width);
  } else {
    expect(card.y).toBeGreaterThan(preview.y + preview.height);
  }
  expect(Math.round(list.width)).toBe(Math.round(card.width));
  // Delete is red; every row reads at 4.5 to 1.
  expect(await css(rows.last(), "color")).not.toBe(await css(rows.first(), "color"));
  await readsInBothThemes(page, rows, "the file's actions");
}

/**
 * The history reads as a timeline: each row's title is when the version was made, and its file downloads by that word.
 * Download is the last button of every row, so it stands in one place down the list.
 */
export async function historyTimeline(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, `/#/history/${NS}${q("docs/plan.md")}`);
  await expect(listRows(page)).toHaveCount(2);
  const versions = (await (await page.request.get(`/v1/ns/${NS}/history${q("docs/plan.md")}`)).json()) as { versions: Array<{ committedAt: number }> };
  const at = versions.versions[0]!.committedAt;
  // The month as the page's language says it in short, the minutes, and no seconds.
  const said = await page.evaluate((at) => {
    const d = new Date(at);
    const two = (n: number) => String(n).padStart(2, "0");
    return { month: d.toLocaleString(undefined, { month: "short" }), minutes: `:${two(d.getMinutes())}`, seconds: `:${two(d.getMinutes())}:${two(d.getSeconds())}` };
  }, at);
  const first = listRows(page).first();
  const title = first.locator('[data-slot="list-row-title"]');
  await expect(title).toContainText(said.month);
  await expect(title).toContainText(said.minutes);
  await expect(title).not.toContainText(said.seconds);
  await expect(first).toContainText("changed by Studio MacBook · 71 B");
  await expect(first.getByRole("button", { name: "Download" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Get", exact: true })).toHaveCount(0);
  const actions = listRows(page).locator('[data-slot="list-row-actions"]');
  await expect(actions.nth(0).getByRole("button")).toHaveText(["Download"]);
  await expect(actions.nth(1).getByRole("button")).toHaveText(["Restore", "Download"]);
  const rights = await listRows(page)
    .getByRole("button", { name: "Download" })
    .evaluateAll((els) => els.map((el) => Math.round(el.getBoundingClientRect().right)));
  expect(new Set(rights).size, rights.join(" ")).toBe(1);
}

/**
 * A folder with room for its columns is one table, as the Sessions screen: one card, its rows lines in it that touch
 * each other and span its inside, a ring drawn inside the line the keyboard is on. Under the columns' names.
 */
export async function folderTable(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, folder("docs"));
  const table = page.locator('[data-slot="file-rows"]');
  const rows = table.locator('a[data-slot="file-row"]');
  await expect(rows).toHaveCount(8);
  await expect(page.locator('[data-slot="list-head"]')).toBeVisible();
  expect(await css(table, "border-top-left-radius")).toBe("16px");
  expect(await css(table, "border-top-width")).toBe("1px");
  expect(await css(rows.first(), "border-top-left-radius")).toBe("0px");
  // No shadow of its own: each of its colors is see-through.
  const shadow = await css(rows.first(), "box-shadow");
  expect([...shadow.matchAll(/rgba?\([^)]*\)/g)].every((m) => /,\s*0\)$/.test(m[0])), shadow).toBe(true);
  const card = (await table.boundingBox())!;
  const lines = await rows.evaluateAll((els) => els.map((el) => ({ top: el.getBoundingClientRect().top, bottom: el.getBoundingClientRect().bottom, width: el.getBoundingClientRect().width })));
  lines.forEach((l, i) => {
    expect(Math.round(l.width)).toBe(Math.round(card.width - 2));
    if (i > 0) expect(Math.abs(l.top - lines[i - 1]!.bottom)).toBeLessThanOrEqual(0.5);
  });
  expect(Math.round(lines[0]!.top)).toBe(Math.round(card.y + 1));
  expect(Math.round(lines.at(-1)!.bottom)).toBe(Math.round(card.y + card.height - 1));
  // The head's first column starts where the rows' icons do.
  const name = (await page.locator('[data-slot="list-head"] span').nth(1).boundingBox())!;
  const firstName = (await rows.first().locator('[data-slot="file-name"]').boundingBox())!;
  expect(Math.abs(name.x - firstName.x)).toBeLessThanOrEqual(1);
  // A conflict copy's chip stands right after its name, not out among the columns.
  const copy = rows.filter({ has: page.locator('[data-slot="badge"]', { hasText: "conflict" }) });
  await expect(copy).toHaveCount(1);
  const copyName = (await copy.locator('[data-slot="file-name"]').boundingBox())!;
  const chip = (await copy.locator('[data-slot="badge"]').boundingBox())!;
  expect(chip.x - (copyName.x + copyName.width)).toBeGreaterThanOrEqual(0);
  expect(chip.x - (copyName.x + copyName.width)).toBeLessThanOrEqual(12);
  await rows.nth(1).focus();
  await page.keyboard.press("Shift+Tab");
  await expect(rows.first()).toBeFocused();
  expect(await css(rows.first(), "box-shadow")).toContain("inset");
}

/**
 * Recently deleted, Conflict copies and Locks say what they are for, in one line under the path, readable, whose words
 * start where the path's and the rows' do. A row's date follows a middle dot, and a chip follows the row's title,
 * over the lines under it.
 */
export async function pagesSayWhatTheyAreFor(page: Page, mock: MockClient): Promise<void> {
  await mock.signIn(page.context());
  for (const [route, said, meta] of [
    [deleted, "Deleted files stay here for as long as Settings keeps file history. Restore one to bring it back.", /deleted by \S.*?\s·\s[A-Z][a-z]{2}\s\d/],
    [`/#/conflicts/${NS}`, "When two devices change a file at once, the change that arrives second is saved as a copy. Open a copy to use it, or delete it.", /copy from Studio MacBook\s·\s[A-Z][a-z]{2}\s\d/],
    [`/#/locks/${NS}?prefix=`, "An app or a device locks a file while it writes it. A lock ends by itself: release one only if it is stuck.", /since [A-Z][a-z]{2}\s\d.*\s·\sended/],
  ] as const) {
    await page.emulateMedia({ colorScheme: "light" });
    await leaveApp(page);
    await page.goto(route);
    await expect(listRows(page).first()).toBeVisible();
    const line = page.locator('[data-slot="purpose"]');
    await expect(line).toHaveText(said);
    const crumbs = (await page.locator('[data-slot="crumbs"]').boundingBox())!;
    const box = (await line.boundingBox())!;
    expect(box.y).toBeGreaterThanOrEqual(crumbs.y + crumbs.height - 4);
    const first = listRows(page).first();
    const row = (await first.boundingBox())!;
    expect(box.y).toBeLessThan(row.y);
    const textLeft = (target: Locator) =>
      target.evaluate((el) => {
        const range = document.createRange();
        range.selectNodeContents(el);
        return range.getClientRects()[0]!.left;
      });
    const left = await textLeft(line);
    expect(Math.abs(left - (await textLeft(page.locator('[data-slot="crumbs"] a').first()))), `${route}: the path's first word`).toBeLessThanOrEqual(1);
    expect(Math.abs(left - row.x), `${route}: the rows`).toBeLessThanOrEqual(1);
    await expect(first.locator('[data-slot="list-row-meta"]')).toContainText(meta);
    const chip = first.locator('[data-slot="badge"]');
    if ((await chip.count()) > 0) {
      const [title, c, under] = [
        (await first.locator('[data-slot="list-row-title"]').boundingBox())!,
        (await chip.boundingBox())!,
        (await first.locator('[data-slot="list-row-meta"]').boundingBox())!,
      ];
      expect(c.x).toBeGreaterThanOrEqual(title.x + title.width);
      expect(c.y + c.height).toBeLessThanOrEqual(under.y + 1);
    }
    await readsInBothThemes(page, line, route);
  }
}

/** An empty list says so in a dashed frame with an icon over the words, and the words read at 4.5 to 1. */
export async function emptyListsFramed(page: Page, mock: MockClient): Promise<void> {
  await mock.signIn(page.context());
  for (const [route, said] of [
    [`/#/locks/${NS}?prefix=notes`, "No locks."],
    [`/#/deleted/${NS}?prefix=docs`, "Nothing was deleted recently."],
  ] as const) {
    await page.emulateMedia({ colorScheme: "light" });
    await leaveApp(page);
    await page.goto(route);
    const hint = page.locator('[data-slot="hint"]');
    await expect(hint).toHaveText(said);
    expect(await css(hint, "border-top-style")).toBe("dashed");
    await expect(hint.locator('[aria-hidden="true"] svg')).toHaveCount(1);
    await readsInBothThemes(page, hint.locator("p"), route);
    // The frame shows on the night background too, not only on the light one.
    for (const scheme of ["light", "dark"] as const) {
      await page.emulateMedia({ colorScheme: scheme });
      await expect.poll(async () => Math.min(...(await edgeContrast(hint))), { message: `${route}: the frame's edge, ${scheme}` }).toBeGreaterThanOrEqual(1.4);
    }
  }
}

/** The share's error is not a dead end: it has its alert icon, and a way back to Files. */
export async function shareErrorWayBack(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, "/#/share?error=too_large");
  const notice = page.getByRole("alert");
  await expect(notice).toHaveText("The files are too large to share (at most 100 MB together).");
  await expect(notice.locator('svg[aria-hidden="true"]')).toHaveCount(1);
  // The number stays with its unit, on a phone too.
  expect(await linesOf(notice, /100\sMB/)).toEqual([1]);
  const back = page.getByRole("link", { name: "Back to Files" });
  await expect(back).toBeVisible();
  await expect(back).toHaveAttribute("href", "#/files");
  await readsInBothThemes(page, back, "Back to Files");
  await back.click();
  await expect(page).toHaveURL(/#\/files/);
  await expect(page.locator('[data-slot="spaces-screen"], [data-slot="files-screen"]').first()).toBeVisible();
}

/** A danger button is solid red in both themes, the red of the count badges, with its white words at 4.5 to 1. */
export async function dangerButtonSolid(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, file("docs/hello.txt", true));
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await page.locator('[data-slot="file-manage"]').getByRole("button", { name: "Delete" }).click();
    const dialog = page.getByRole("alertdialog", { name: "Delete this file?" });
    await settled(dialog);
    const button = dialog.getByRole("button", { name: "Delete", exact: true });
    await expect.poll(() => css(button, "background-color"), { message: scheme }).toBe("rgb(196, 49, 75)");
    await expect.poll(async () => Math.min(...(await contrast(button))), { message: scheme }).toBeGreaterThanOrEqual(4.5);
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
  }
}
