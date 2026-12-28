import { createHash } from "node:crypto";
import type { Page } from "@playwright/test";
import { NS } from "./mock/ids.ts";
import { deleted, deletedItem, earlierVersions, editor, file, folder, inUse, menuOf, PLAN_COPY, protectedWords, row, toasts, versionRows, WHILE_LOCKED } from "./files-cases.ts";
import { confirmStepUp, expect, leaveApp, onBothSides, openSignedIn, test, toPlace, type MockClient } from "./fixtures.ts";
import { readable } from "./look.ts";

// The files of a project: browse, previews, downloads, uploads with WebCrypto hashing, conflicts, protected paths,
// versions, deleted files, files in use, the editor and other apps (files-api.md §7 to §9, §11; state.md §10.4).

const q = (path: string) => `?path=${encodeURIComponent(path)}`;
const sha256 = (s: string | Buffer) => createHash("sha256").update(s).digest("hex");

interface Change {
  op: string;
  path: string;
  base?: Record<string, unknown>;
  chunks?: Array<{ sha256: string; size: number }>;
}
async function commits(mock: MockClient): Promise<Array<{ changes: Change[]; options?: Record<string, unknown> }>> {
  return (await mock.log()).filter((r) => r.path === `/v1/ns/${NS}/commit`).map((r) => r.body as { changes: Change[] });
}

const calls = async (mock: MockClient, method: string, path: string) => (await mock.log()).filter((r) => r.method === method && r.path === path);

async function fileText(page: Page, path: string): Promise<string> {
  const res = await page.request.get(`/v1/ns/${NS}/file${q(path)}`);
  expect(res.status()).toBe(200);
  return (await res.body()).toString("utf8");
}

/** The files that a folder's upload takes. */
const pickFiles = (page: Page) => page.locator("input[type=file][multiple]");
const text = (name: string, body: string) => ({ name, mimeType: "text/plain", buffer: Buffer.from(body) });
const undo = (page: Page) => toasts(page).getByRole("button", { name: "Undo" }).last();

async function typeInEditor(page: Page, typed: string): Promise<void> {
  const first = page.locator(".cm-content .cm-line").first();
  await expect(first).toBeVisible();
  await first.click();
  await page.keyboard.press("End");
  await page.keyboard.type(typed);
}

onBothSides(() => {
  test("browses spaces and folders; hidden characters in names are spelled out", async ({ page, mock }) => {
    await openSignedIn(page, mock);
    await toPlace(page, mock, "Projects").click();
    await page.locator('[data-slot="space-row"]').getByRole("link", { name: "All of Projects" }).click();
    await expect(page).toHaveURL(new RegExp(`#/files/${NS}$`));
    await expect(row(page, "README.md")).toBeVisible();
    await expect(row(page, ".DS_Store")).toHaveCount(0);
    await row(page, "docs").click();
    const bidi = row(page, "fdp.exe");
    await expect(bidi).toContainText("invoiceU+202Efdp.exe");
    expect(await bidi.locator('[data-slot="file-name"]').textContent()).not.toContain("\u202e");
    await expect(page.getByRole("navigation", { name: "Folder path" })).toContainText("docs");
    // The system's own files are there for who asks for them.
    await page.goto(folder());
    await (await menuOf(page, "Folder", "All of Projects")).getByRole("button", { name: "Show system files" }).click();
    await expect(row(page, ".DS_Store")).toBeVisible();
  });
});

test("a folder read refused with a code the contract marks retryable is retried (files-api.md §3.2)", async ({ page, mock }) => {
  await mock.fail({ method: "GET", path: `/v1/ns/${NS}/entries`, status: 503, code: "provider_unavailable", times: 1 });
  await openSignedIn(page, mock, folder("docs"));
  await expect(row(page, "hello.txt")).toBeVisible();
  expect((await calls(mock, "GET", `/v1/ns/${NS}/entries`)).length).toBeGreaterThanOrEqual(2);
});

test("a folder that cannot be read says why and is asked for again with one tap; one that is gone leads back", async ({ page, mock }) => {
  // Every time it is read until the owner taps, also when the page reads it again by itself.
  await page.addInitScript(() => document.addEventListener("click", () => void Object.assign(window, { __tapped: true }), true));
  const tapped = () => page.evaluate(() => "__tapped" in window);
  await page.route("**/v1/ns/*/entries?*", async (route) =>
    (await tapped()) ? route.continue() : route.fulfill({ status: 422, contentType: "application/json", body: JSON.stringify({ error: { code: "invalid_request", message: "no", retryable: false } }) }),
  );
  await openSignedIn(page, mock, folder("docs"));
  const failed = page.getByRole("alert");
  await expect(failed).toBeVisible();
  await readable(page, failed, "a folder that cannot be read");
  // Nothing stands in for what is not on its way: no skeleton is left on the screen.
  await expect(page.locator('[data-slot="files-screen"] [data-slot="skeleton"]')).toHaveCount(0);
  await failed.getByRole("button", { name: "Try again" }).click();
  await expect(row(page, "hello.txt")).toBeVisible();
  await expect(failed).toHaveCount(0);
  await page.goto(folder("docs/nowhere"));
  await expect(page.getByText("This folder is gone.")).toBeVisible();
  await page.getByRole("link", { name: "Back to docs" }).click();
  await expect(row(page, "hello.txt")).toBeVisible();
});

test("a file opens from its folder without a wait for the hub's word about it", async ({ page, mock }) => {
  await openSignedIn(page, mock, folder("docs"));
  await expect(row(page, "hello.txt")).toBeVisible();
  // From here on the hub answers about single files and locks half a minute late; the text itself is quick.
  await mock.delay(30_000, { path: `/v1/ns/${NS}/entry` });
  await mock.delay(30_000, { path: `/v1/ns/${NS}/locks` });
  await row(page, "hello.txt").click();
  await expect(page.locator('[data-slot="text-view"]')).toHaveText("hello world", { timeout: 3000 });
  await expect(page.locator('[data-slot="screen-header"]')).toContainText("12 B");
  await expect(page.getByRole("link", { name: /^Versions: Changed .+ by Studio MacBook$/ })).toBeVisible();
  // What it can do is there too.
  await expect(page.getByRole("link", { name: "Edit" })).toBeVisible();
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("a project's files are read on the way to them: they show with the tap", async ({ page, mock }) => {
    await mock.home("busy");
    await openSignedIn(page, mock, `/#/p/${NS}?root=shop`);
    const files = page.getByRole("navigation", { name: "Project" }).getByRole("link", { name: "Files" });
    await expect(files).toBeVisible();
    const read = page.waitForResponse((r) => new URL(r.url()).pathname === `/v1/ns/${NS}/entries`);
    await files.focus();
    await read;
    await mock.delay(30_000, { path: `/v1/ns/${NS}/entries` });
    await files.click();
    await expect(row(page, "README.md")).toBeVisible({ timeout: 3000 });
  });
});

test("what the hub knows about a folder stands in it and beside it, and nowhere else", async ({ page, mock }) => {
  await mock.warnings(["delete_kept"]);
  await openSignedIn(page, mock, folder());
  const said = page.locator('[data-slot="files-screen"] [data-slot="warning"]');
  await expect(said).toHaveCount(1);
  await expect(said).toContainText(/^old is back/);
  await page.goto(folder("docs"));
  await expect(row(page, "hello.txt")).toBeVisible();
  await expect(said).toHaveCount(0);
});

test("previews text, images, spreadsheets and PDFs inline", async ({ page, mock }) => {
  await openSignedIn(page, mock, file("docs/hello.txt"));
  await expect(page.getByText("hello world")).toBeVisible();

  await page.goto(file("docs/photo.png"));
  const img = page.locator('img[data-slot="image-view"]');
  await expect(img).toHaveAttribute("src", /^blob:/);
  await expect.poll(() => img.evaluate((i: HTMLImageElement) => i.naturalWidth)).toBe(96);

  await page.goto(file("docs/budget.xlsx"));
  const table = page.locator('[data-slot="sheet-table"] table');
  await expect(table).toContainText("Machine");
  await expect(table).toContainText("50.78");
  // Cell text stays text: no markup from the workbook reaches the page.
  await expect(table).toContainText("<b>Storage</b>");
  await expect(table.locator("b")).toHaveCount(0);
  await page.getByRole("tab", { name: "Notes" }).click();
  await expect(table).toContainText("Prices from the machine sizes table");

  await page.goto(file("docs/report.pdf"));
  const frame = page.locator("iframe[title='PDF preview']");
  await expect(frame).toHaveAttribute("src", /disposition=inline/);
  await expect(page.getByRole("button", { name: "Open full PDF" })).toBeVisible();
  const res = await page.request.get(`/v1/ns/${NS}/file${q("docs/report.pdf")}&disposition=inline`);
  expect(res.headers()["content-security-policy"]).toBe("sandbox; frame-ancestors 'self'");
  expect(res.headers()["x-frame-options"]).toBeUndefined();
});

test("code has its line numbers and its colours, scrolls in its own frame, and is copied whole with one tap", async ({ page, mock, browserName, context }) => {
  if (browserName === "chromium") await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  const code = `// The prices\nexport const prices = ["${"9.99 ".repeat(40)}"];\n\nexport function sum(n: number) {\n  return n + 1;\n}\n`;
  await mock.remoteWrite(NS, "docs/prices.ts", code);
  await openSignedIn(page, mock, file("docs/prices.ts", true));
  const view = page.locator('[data-slot="text-view"]');
  await expect(page.locator('[data-slot="line-numbers"]')).toHaveText("1\n2\n3\n4\n5\n6");
  await expect(view).toContainText("export function sum");
  await expect(view.locator(".hl-k").filter({ hasText: "function" })).toBeVisible();
  // The long line is scrolled in its frame, not the page.
  expect(await view.evaluate((el) => el.scrollWidth > el.clientWidth)).toBe(true);
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
  const button = page.getByRole("button", { name: "Copy the file" });
  await button.click();
  await expect(page.getByRole("button", { name: "Copied" })).toBeVisible();
  if (browserName === "chromium") expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(code);
});

test("downloads a file and a folder as zip; a too-large zip gives a message", async ({ page, mock }) => {
  await openSignedIn(page, mock, file("docs/hello.txt"));
  const one = page.waitForEvent("download");
  await (await menuOf(page, "File", "hello.txt")).getByRole("button", { name: "Download" }).click();
  expect((await one).suggestedFilename()).toBe("hello.txt");

  await page.goto(folder("docs"));
  const zip = page.waitForEvent("download");
  await (await menuOf(page, "Folder", "docs")).getByRole("button", { name: "Download as zip" }).click();
  expect((await zip).suggestedFilename()).toBe("docs.zip");

  await page.goto(folder("archive"));
  await (await menuOf(page, "Folder", "archive")).getByRole("button", { name: "Download as zip" }).click();
  await expect(page.getByRole("alert").filter({ hasText: "too large to zip" })).toBeVisible();
});

test("uploads hash with WebCrypto, and a name clash offers keep both", async ({ page, mock }) => {
  const mine = "my local hello\n";
  await openSignedIn(page, mock, folder("docs"));
  await pickFiles(page).setInputFiles(text("hello.txt", mine));
  const dialog = page.getByRole("alertdialog", { name: "hello.txt is already there" });
  await dialog.getByRole("button", { name: "Keep both, choose later" }).click();
  // Both are one row, which says that there is something to choose.
  await expect(row(page, "hello.txt").locator('[data-slot="file-mark"]')).toHaveText("Changed on 2 machines");
  await expect(row(page, "hello (conflict from")).toHaveCount(0);
  const log = await mock.log();
  expect(log.some((r) => r.method === "PUT" && r.path === `/v1/blobs/${sha256(mine)}`)).toBe(true);
  const [first, second] = await commits(mock);
  expect(first!.changes[0]).toMatchObject({ op: "put", path: "docs/hello.txt", base: { absent: true }, chunks: [{ sha256: sha256(mine), size: mine.length }] });
  expect(second!.changes[0]!.path).toMatch(/^docs\/hello \(conflict from .+ \d{4}-\d{2}-\d{2} \d{6}\)\.txt$/);
  expect(await fileText(page, "docs/hello.txt")).toBe("hello world\n");
});

test("several files that are there already are asked about once for all, and Cancel leaves what is there", async ({ page, mock }) => {
  await openSignedIn(page, mock, folder("docs"));
  const same = page.getByRole("checkbox", { name: "Do the same with the others" });
  await pickFiles(page).setInputFiles([text("hello.txt", "mine\n"), text("notes.txt", "mine\n")]);
  await same.check();
  await page.getByRole("alertdialog", { name: "hello.txt is already there" }).getByRole("button", { name: "Cancel" }).click();
  await expect(page.locator('[data-slot="uploads"]')).toHaveCount(0);
  expect(await fileText(page, "docs/hello.txt")).toBe("hello world\n");
  await pickFiles(page).setInputFiles([text("hello.txt", "mine\n"), text("notes.txt", "mine\n")]);
  await same.check();
  await page.getByRole("alertdialog", { name: "hello.txt is already there" }).getByRole("button", { name: "Replace it with mine" }).click();
  await expect(page.locator('[data-slot="uploads"]')).toHaveCount(0);
  await expect.poll(() => fileText(page, "docs/notes.txt")).toBe("mine\n");
  expect(await fileText(page, "docs/hello.txt")).toBe("mine\n");
  await expect(page.getByRole("alertdialog")).toHaveCount(0);
});

test("an upload shows how far it is in its folder, goes on while one looks elsewhere, and can be stopped", async ({ page, mock }) => {
  await openSignedIn(page, mock, folder("docs"));
  await mock.delay(60_000, { method: "PUT", path: "/v1/blobs/*" });
  await pickFiles(page).setInputFiles([text("one.txt", "one\n"), text("two.txt", "two\n")]);
  const going = page.getByRole("list", { name: "Uploads" }).getByRole("listitem");
  await expect(going).toContainText("2 files");
  await expect(going).toContainText("0 of 2 sent · 8 B");
  await expect(going.getByRole("progressbar", { name: "Uploading 2 files" })).toBeAttached();
  await readable(page, going, "an upload");
  // Another folder has nothing of it; back in this one it is still there.
  await page.goto(folder("archive"));
  await expect(row(page, "old.txt")).toBeVisible();
  await expect(going).toHaveCount(0);
  await page.goto(folder("docs"));
  await going.getByRole("button", { name: "Stop the upload" }).click();
  await expect(going).toHaveCount(0);
  await expect(row(page, "one.txt")).toHaveCount(0);
  expect(await commits(mock)).toEqual([]);
});

test("an upload that ends out of sight says so in a toast", async ({ page, mock }) => {
  await openSignedIn(page, mock, folder("docs"));
  await mock.delay(1200, { method: "POST", path: `/v1/ns/${NS}/commit` });
  await pickFiles(page).setInputFiles(text("one.txt", "one\n"));
  await expect(page.getByRole("list", { name: "Uploads" })).toContainText("one.txt");
  await page.goto(folder("archive"));
  await expect(toasts(page).filter({ hasText: "Uploaded 1 file to docs." })).toBeVisible();
  await page.goto(folder("docs"));
  await expect(row(page, "one.txt")).toBeVisible();
});

test("a file that did not get there stays with why, and one tap sends it again", async ({ page, mock }) => {
  await openSignedIn(page, mock, folder("docs"));
  await mock.fail({ method: "POST", path: `/v1/ns/${NS}/commit`, status: 507, code: "storage_full", times: 1 });
  await pickFiles(page).setInputFiles([text("good.txt", "good\n"), text(".env", "KEY=1\n")]);
  const failed = page.locator('[data-slot="upload-failed"]');
  await expect(failed).toHaveCount(2);
  const secret = failed.filter({ hasText: ".env" });
  await expect(secret).toContainText("It never syncs: secrets stay on their own machine.");
  const list = page.getByRole("list", { name: "Uploads" });
  await expect(list).toContainText("2 files not uploaded");
  await readable(page, list, "files that were not uploaded");
  await page.getByRole("button", { name: "Upload again" }).click();
  await expect(row(page, "good.txt")).toBeVisible();
  // What can never go there is still said, until one lets go of it. Another try would end the same way: none is offered.
  await expect(failed).toHaveCount(1);
  await expect(page.getByRole("button", { name: "Upload again" })).toHaveCount(0);
  await page.getByRole("button", { name: "Dismiss" }).click();
  await expect(list).toHaveCount(0);
});

test("files dropped on a folder go into it, and the page says where while they are held over it", async ({ page, mock }) => {
  await openSignedIn(page, mock, folder("docs"));
  await expect(row(page, "hello.txt")).toBeVisible();
  const files = await page.evaluateHandle(() => {
    const data = new DataTransfer();
    data.items.add(new File(["dropped\n"], "dropped.txt", { type: "text/plain" }));
    return data;
  });
  await page.dispatchEvent("body", "dragover", { dataTransfer: files });
  await expect(page.locator('[data-slot="drop-here"]')).toContainText("Drop to add to docs");
  await page.dispatchEvent("body", "drop", { dataTransfer: files });
  await expect(page.locator('[data-slot="drop-here"]')).toHaveCount(0);
  await expect(row(page, "dropped.txt")).toBeVisible();
  expect((await commits(mock)).at(-1)!.changes[0]).toMatchObject({ op: "put", path: "docs/dropped.txt", base: { absent: true } });
});

test("writing a protected path asks, steps up and sends allowProtected", async ({ page, mock }) => {
  await openSignedIn(page, mock, folder(".claude"));
  await pickFiles(page).setInputFiles({ name: "hooks.json", mimeType: "application/json", buffer: Buffer.from("{}\n") });
  await page.getByRole("alertdialog", { name: "Write to protected files?" }).getByRole("button", { name: "Continue" }).click();
  await confirmStepUp(page);
  await expect(row(page, "hooks.json")).toBeVisible();
  const all = await commits(mock);
  expect(all.at(-1)).toMatchObject({ changes: [{ op: "put", path: ".claude/hooks.json" }], options: { allowProtected: true } });
});

test("a file moves to a folder that is picked, not typed", async ({ page, mock }) => {
  await openSignedIn(page, mock, file("docs/hello.txt", true));
  await (await menuOf(page, "File", "hello.txt")).getByRole("button", { name: "Rename or move" }).click();
  const sheet = page.getByRole("dialog", { name: "Rename or move" });
  const where = sheet.getByRole("textbox", { name: "Folder" });
  await expect(where).toHaveValue("docs");
  await where.fill("");
  await sheet.getByRole("list", { name: "Folders that are there" }).getByRole("button", { name: "archive" }).click();
  await expect(where).toHaveValue("archive/");
  await sheet.getByRole("button", { name: "Save" }).click();
  await expect(page).toHaveURL(/path=archive%2Fhello\.txt/);
  await expect(page.locator('[data-slot="screen-header"]')).toContainText("archive");
  expect((await commits(mock)).map((c) => c.changes)).toEqual([[expect.objectContaining({ op: "move", from: "docs/hello.txt", to: "archive/hello.txt" })]]);
});

test("in a case-insensitive space a move to .VSCODE is protected: asks, steps up, then one commit with allowProtected", async ({ page, mock }) => {
  await openSignedIn(page, mock, file("docs/hello.txt"));
  await (await menuOf(page, "File", "hello.txt")).getByRole("button", { name: "Rename or move" }).click();
  const sheet = page.getByRole("dialog", { name: "Rename or move" });
  await sheet.getByRole("textbox", { name: "Folder" }).fill(".VSCODE");
  await sheet.getByRole("button", { name: "Save" }).click();
  await page.getByRole("alertdialog", { name: "Change a protected file?" }).getByRole("button", { name: "Continue" }).click();
  await confirmStepUp(page);
  await expect(page.locator('[data-slot="protected-line"]')).toHaveText(await protectedWords(page));
  const all = await commits(mock);
  expect(all).toHaveLength(1);
  expect(all[0]).toMatchObject({ changes: [{ op: "move", from: "docs/hello.txt", to: ".VSCODE/hello.txt" }], options: { allowProtected: true } });
});

test("a protected folder that a move would create: the router refuses, the page steps up and sends it again", async ({ page, mock }) => {
  await openSignedIn(page, mock, file("docs/hello.txt"));
  await (await menuOf(page, "File", "hello.txt")).getByRole("button", { name: "Rename or move" }).click();
  const sheet = page.getByRole("dialog", { name: "Rename or move" });
  // `.git/logs/**` is an exception to `.git/**`; the `.git` folder the move adds is not (state.md §10.4).
  await sheet.getByRole("textbox", { name: "Folder" }).fill(".git/logs");
  await sheet.getByRole("button", { name: "Save" }).click();
  await expect(page.getByRole("dialog", { name: "Confirm it is you" })).toContainText("Change protected files inside this folder (.git)");
  await confirmStepUp(page);
  await expect.poll(async () => (await commits(mock)).length).toBe(2);
  const [first, second] = await commits(mock);
  expect(first!.options).toEqual({ autoParents: true });
  expect(second).toMatchObject({ changes: first!.changes, options: { autoParents: true, allowProtected: true } });
  const moved = await page.request.get(`/v1/ns/${NS}/entry${q(".git/logs/hello.txt")}`);
  expect(moved.status()).toBe(200);
});

test("a new folder inside a protected folder steps up and sends allowProtected", async ({ page, mock }) => {
  await openSignedIn(page, mock, folder(".claude"));
  await (await menuOf(page, "Folder", ".claude")).getByRole("button", { name: "New folder" }).click();
  const sheet = page.getByRole("dialog", { name: "New folder" });
  await sheet.getByLabel("Name").fill("hooks");
  await sheet.getByRole("button", { name: "Create" }).click();
  await expect(page.getByRole("dialog", { name: "Confirm it is you" })).toContainText("Change a protected file");
  await confirmStepUp(page);
  await expect(row(page, "hooks")).toBeVisible();
  const all = await commits(mock);
  expect(all).toHaveLength(1);
  expect(all[0]).toMatchObject({ changes: [{ op: "mkdir", path: ".claude/hooks" }], options: { autoParents: true, allowProtected: true } });
});

test("an SVG previews from its bytes while the router serves it only as a text/plain attachment (files-api.md §9.1)", async ({ page, mock }) => {
  await mock.remoteWrite(NS, "docs/logo.svg", '<svg xmlns="http://www.w3.org/2000/svg" width="1600" height="800"><rect width="1600" height="800" fill="#6b4bd8"/></svg>\n');
  await openSignedIn(page, mock, file("docs/logo.svg"));
  const served = await page.request.get(`/v1/ns/${NS}/file${q("docs/logo.svg")}&disposition=inline`);
  expect(served.headers()["content-type"]).toBe("text/plain; charset=utf-8");
  expect(served.headers()["content-disposition"]).toMatch(/^attachment/);
  const img = page.locator('img[data-slot="image-view"]');
  await expect(img).toBeVisible();
  await expect.poll(() => img.evaluate((el: HTMLImageElement) => el.naturalWidth)).toBe(1600);
  // It is whole in the window; a tap shows it at its own size, in its own frame, and another one brings it back.
  const width = async () => Math.round((await img.boundingBox())!.width);
  expect(await width()).toBeLessThan(page.viewportSize()!.width);
  await page.getByRole("button", { name: "Show the picture at its own size" }).click();
  expect(await width()).toBe(1600);
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
  await page.getByRole("button", { name: "Show the whole picture" }).click();
  expect(await width()).toBeLessThan(page.viewportSize()!.width);
});

test("the editor saves against the ETag it loaded", async ({ page, mock }) => {
  await openSignedIn(page, mock, file("docs/hello.txt", true));
  await expect(page.locator('[data-slot="text-view"]')).toHaveText("hello world");
  await page.goto(editor("docs/hello.txt"));
  await typeInEditor(page, " again");
  const header = page.locator('[data-slot="screen-header"]');
  await expect(header).toContainText("Unsaved changes");
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.locator('[data-slot="editor-state"]')).toHaveText("Saved");
  await expect(header).not.toContainText("Unsaved");
  const [c] = await commits(mock);
  const etag = (await page.request.get(`/v1/ns/${NS}/entry${q("docs/hello.txt")}`).then((r) => r.json())) as { etag: string };
  expect(c!.changes[0]!.base).toMatchObject({ etag: expect.stringMatching(/^"[0-9a-f]{64}"$/) });
  expect(await fileText(page, "docs/hello.txt")).toBe("hello world again\n");
  expect(etag.etag).not.toBe(c!.changes[0]!.base!.etag);
  // The editing lock (files-api.md §11.2) is taken while the editor is open and released on close.
  const lock = (await calls(mock, "POST", `/v1/ns/${NS}/locks`))[0];
  expect(lock?.body).toMatchObject({ path: "docs/hello.txt", reason: "editing", informational: true });
  await header.getByRole("link", { name: "Back" }).click();
  await expect(page.locator('[data-slot="text-view"]')).toHaveText("hello world again");
  await expect.poll(async () => (await mock.log()).some((r) => r.method === "DELETE" && r.path.startsWith(`/v1/ns/${NS}/locks/`))).toBe(true);
});

test("the editor is left without a question: what was typed waits, and the editor opens with it", async ({ page, mock }) => {
  await openSignedIn(page, mock, file("docs/hello.txt", true));
  await page.getByRole("link", { name: "Edit" }).click();
  await typeInEditor(page, " and more");
  // At once, with the last letter: nothing of it may be lost.
  await page.locator('[data-slot="screen-header"]').getByRole("link", { name: "Back" }).click();
  await expect(page.locator('[data-slot="text-view"]')).toHaveText("hello world");
  const waits = page.locator('[data-slot="draft-line"]');
  await expect(waits).toContainText(/^You have changes here that are not saved, from /);
  await waits.getByRole("link", { name: "Go on" }).click();
  await expect(page.locator(".cm-content")).toContainText("hello world and more");
  await expect(page.locator('[data-slot="draft-line"]')).toContainText("These are your changes from");
  // Let go of, and back again with one tap; then for good.
  await page.locator('[data-slot="draft-line"]').getByRole("button", { name: "Drop them" }).click();
  await expect(page.locator(".cm-content")).not.toContainText("and more");
  await undo(page).click();
  await expect(page.locator(".cm-content")).toContainText("hello world and more");
  await page.keyboard.press("ControlOrMeta+s");
  await expect.poll(() => fileText(page, "docs/hello.txt")).toBe("hello world and more\n");
  await page.locator('[data-slot="screen-header"]').getByRole("link", { name: "Back" }).click();
  await expect(page.locator('[data-slot="text-view"]')).toHaveText("hello world and more");
  await expect(waits).toHaveCount(0);
});

test("with nothing typed the editor follows its file; after a change it says that another machine wrote it", async ({ page, mock }) => {
  await openSignedIn(page, mock, editor("docs/plan.md"));
  const content = page.locator(".cm-content");
  await expect(content).toContainText("Write the report");
  await mock.remoteWrite(NS, "docs/plan.md", "# Plan\n\n- Ship the web page\n- From the laptop\n");
  await expect(content).toContainText("From the laptop");
  await expect(page.locator('[data-slot="editor-state"]')).toHaveText("");
  await typeInEditor(page, " today");
  await mock.remoteWrite(NS, "docs/plan.md", "# Plan\n\n- Ship the web page\n- From the laptop, twice\n");
  await expect(page.locator('[data-slot="newer-line"]')).toContainText(/^Studio MacBook changed this file .+\. When you save, you choose what stays\.$/);
  await expect(content).not.toContainText("twice");
  await expect(content).toContainText("Plan today");
});

test("a save after someone else's change merges, then saves on their version", async ({ page, mock }) => {
  await openSignedIn(page, mock, editor("docs/plan.md"));
  await typeInEditor(page, " today");
  await mock.remoteWrite(NS, "docs/plan.md", "# Plan\n\n- Fix the sync debounce\n- Ship the web page\n- Write the report\n- Laptop line\n");
  await page.getByRole("button", { name: "Save" }).click();
  const banner = page.getByRole("alert").filter({ hasText: "changed this file" });
  await expect(banner).toContainText("Studio MacBook");
  await banner.getByRole("button", { name: "Save merged" }).click();
  await expect(banner).toBeHidden();
  const all = await commits(mock);
  const theirs = (await page.request.get(`/v1/ns/${NS}/history${q("docs/plan.md")}`).then((r) => r.json())) as { versions: Array<{ entry: { etag: string } }> };
  expect(all).toHaveLength(2);
  // Newest first: [merged, theirs, the version the editor loaded, …].
  expect(all[1]!.changes[0]!.base).toEqual({ etag: theirs.versions[1]!.entry.etag });
  expect(await fileText(page, "docs/plan.md")).toContain("today");
});

test("in a merge each change is kept or taken, with the keyboard too, and both files can be kept", async ({ page, mock }) => {
  await openSignedIn(page, mock, editor("docs/plan.md"));
  await typeInEditor(page, " today");
  await mock.remoteWrite(NS, "docs/plan.md", "# Their plan\n\n- Fix the sync debounce\n- Ship the web page\n- Write the report\n");
  await page.getByRole("button", { name: "Save" }).click();
  const banner = page.getByRole("alert").filter({ hasText: "changed this file" });
  await expect(page.locator(".cm-deletedChunk")).toContainText("Their plan");
  await page.locator(".cm-deletedChunk").getByRole("button", { name: "Use theirs" }).focus();
  await page.keyboard.press("Enter");
  await expect(page.locator(".cm-deletedChunk")).toHaveCount(0);
  await expect(page.locator(".cm-content")).toContainText("Their plan");
  await expect(page.locator(".cm-content")).not.toContainText("today");
  await page.keyboard.press("ControlOrMeta+z");
  await expect(page.locator(".cm-content")).toContainText("today");
  await banner.getByRole("button", { name: "Keep both files" }).click();
  // Beside the file, where it asks which one stays.
  await expect(page.locator('[data-slot="two-versions"]').first()).toBeVisible();
  expect((await commits(mock)).at(-1)!.changes[0]!.path).toMatch(/^docs\/plan \(conflict from .+\)\.md$/);
  expect(await fileText(page, "docs/plan.md")).toContain("Their plan");
});

test("a file deleted while editing is saved as a new file with its line endings", async ({ page, mock }) => {
  await openSignedIn(page, mock, editor("docs/notes.txt"));
  await typeInEditor(page, " edited");
  await mock.remoteWrite(NS, "docs/notes.txt", null);
  await page.getByRole("button", { name: "Save" }).click();
  const banner = page.getByRole("alert").filter({ hasText: "deleted or moved while you edited it" });
  await banner.getByRole("button", { name: "Save as a new file" }).click();
  await expect(banner).toBeHidden();
  const all = await commits(mock);
  expect(all.at(-1)!.changes[0]).toMatchObject({ op: "put", path: "docs/notes.txt", base: { absent: true } });
  expect(await fileText(page, "docs/notes.txt")).toBe("Line one edited\r\nLine two\r\n");
});

test("a conflict copy is listed and can replace the original", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/needs?show=files");
  // Listed under the original's path, with who made the copy.
  const copy = page.locator('[data-slot="two-versions"]');
  await expect(copy).toContainText("docs/plan.md");
  await expect(copy.getByRole("button", { name: "Keep Studio MacBook’s" })).toBeVisible();
  await copy.locator("a").first().click();
  // The link is to the file's own page, where what the other machine wrote is a tap away.
  await expect(page.locator('[data-slot="screen-header"] h1')).toHaveText("plan.md");
  const text = page.locator('[data-slot="doc-body"]');
  await expect(text).toContainText("Write the report");
  await page.getByRole("button", { name: "Look at Studio MacBook’s" }).click();
  await expect(text).toContainText("laptop copy");
  await page.getByRole("button", { name: "Look at cloud’s" }).click();
  await expect(text).toContainText("Write the report");
  // Done at once: the original stays in its versions, and the toast has the way back.
  await page.getByRole("button", { name: "Keep Studio MacBook’s" }).click();
  await expect(page).toHaveURL(/#\/file\/.+path=docs%2Fplan\.md&full=1$/);
  await expect(undo(page)).toBeVisible();
  await expect(page.locator('[data-slot="two-versions"]')).toHaveCount(0);
  await expect(text).toContainText("laptop copy");
  // files-api.md §8.7: a move over the original, with bases on both ends.
  const [c] = await commits(mock);
  expect(c!.changes[0]).toMatchObject({ op: "move", from: PLAN_COPY, to: "docs/plan.md", base: { version: 44 }, toBase: { version: 41 } });
  expect(await fileText(page, "docs/plan.md")).toBe("# Plan\n\n- Fix the sync debounce (laptop copy)\n");
});

test("a file changed on two machines is settled from its card with one tap, and Undo puts both back", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/needs?show=files");
  const card = page.locator('[data-slot="two-versions"]');
  const before = await fileText(page, "docs/plan.md");
  const other = await fileText(page, PLAN_COPY);
  // The file's own version stays: the copy goes, the file is as it was.
  await card.getByRole("button", { name: "Keep cloud’s" }).click();
  await expect(card).toHaveCount(0);
  expect((await commits(mock)).map((c) => c.changes)).toEqual([[expect.objectContaining({ op: "delete", path: PLAN_COPY })]]);
  await undo(page).click();
  await expect(card).toBeVisible();
  expect(await fileText(page, PLAN_COPY)).toBe(other);
  // The other one takes its place, and Undo brings back the file and the copy.
  await card.getByRole("button", { name: "Keep Studio MacBook’s" }).click();
  await expect(card).toHaveCount(0);
  await expect(toasts(page).last()).toContainText("plan.md is now the version from Studio MacBook.");
  expect(await fileText(page, "docs/plan.md")).toBe(other);
  await undo(page).click();
  await expect(card).toBeVisible();
  expect(await fileText(page, "docs/plan.md")).toBe(before);
  expect(await fileText(page, PLAN_COPY)).toBe(other);
});

test("restores an older version from the file's versions without a question, and Undo puts it back", async ({ page, mock }) => {
  await earlierVersions(page, { 20: "# Plan\n\n- Fix the sync debounce\n" });
  await openSignedIn(page, mock, file("docs/plan.md", true));
  const before = await fileText(page, "docs/plan.md");
  await page.getByRole("link", { name: /^Versions: / }).click();
  const rows = versionRows(page);
  await expect(rows).toHaveCount(2);
  await rows.nth(1).getByRole("button", { name: /^Restore/ }).click();
  await expect(rows).toHaveCount(3);
  await expect(page.getByRole("alertdialog")).toHaveCount(0);
  const [restore] = await calls(mock, "POST", `/v1/ns/${NS}/restore`);
  expect(restore?.body).toMatchObject({ path: "docs/plan.md", seq: 20 });
  expect(await fileText(page, "docs/plan.md")).toBe("# Plan\n\n- Fix the sync debounce\n");
  await expect(page.locator('[data-slot="doc-body"]')).not.toContainText("Write the report");
  await undo(page).click();
  await expect.poll(() => fileText(page, "docs/plan.md")).toBe(before);
  await expect(page.locator('[data-slot="doc-body"]')).toContainText("Write the report");
});

test("a file that is gone shows what it was, and Restore brings it back", async ({ page, mock }) => {
  await mock.remoteWrite(NS, "docs/list.txt", "milk\n");
  await mock.remoteWrite(NS, "docs/list.txt", null);
  await openSignedIn(page, mock, file("docs/list.txt", true));
  await expect(page.getByText("This file is gone. It was deleted or moved.")).toBeVisible();
  const gone = page.locator('[data-slot="file-gone"]');
  await gone.getByRole("button", { name: /^Restore the version of / }).click();
  await expect(gone).toHaveCount(0);
  await expect(page.locator('[data-slot="text-view"]')).toHaveText("milk");
});

test("a file that was deleted is back with two taps from its folder", async ({ page, mock }) => {
  await mock.remoteWrite(NS, "docs/list.txt", "milk\n");
  await mock.remoteWrite(NS, "docs/list.txt", null);
  await openSignedIn(page, mock, folder("docs"));
  await expect(row(page, "hello.txt")).toBeVisible();
  await page.evaluate(() => {
    (window as unknown as { __taps: number }).__taps = 0;
    window.addEventListener("click", () => void (window as unknown as { __taps: number }).__taps++, true);
  });
  await page.getByRole("button", { name: /^Deleted here/ }).click();
  await deletedItem(page, "list.txt").getByRole("button", { name: "Restore" }).click();
  await expect(row(page, "list.txt")).toBeVisible();
  expect(await page.evaluate(() => (window as unknown as { __taps: number }).__taps)).toBe(2);
  expect(await fileText(page, "docs/list.txt")).toBe("milk\n");
});

test("a file is deleted after one question, and Undo has it back", async ({ page, mock }) => {
  await openSignedIn(page, mock, file("docs/hello.txt", true));
  await (await menuOf(page, "File", "hello.txt")).getByRole("button", { name: "Delete" }).click();
  await page.getByRole("alertdialog", { name: "Delete this file?" }).getByRole("button", { name: "Delete" }).click();
  // Back in its folder, without the row, and with what was deleted here.
  await expect(page.locator('[data-slot="files-screen"]')).toBeVisible();
  await expect(row(page, "hello.txt")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Deleted here · 1" })).toBeVisible();
  await expect(toasts(page).last()).toContainText("Deleted hello.txt.");
  await undo(page).click();
  await expect(row(page, "hello.txt")).toBeVisible();
  expect(await fileText(page, "docs/hello.txt")).toBe("hello world\n");
});

test("recently deleted: restore one, erase one for good with a step-up", async ({ page, mock }) => {
  await mock.remoteWrite(NS, "docs/old-secret.txt", "token=not-a-real-secret\n");
  await mock.remoteWrite(NS, "docs/old-secret.txt", null);
  await openSignedIn(page, mock, deleted());
  const ideas = deletedItem(page, "notes/ideas.md");
  await ideas.getByRole("button", { name: "Restore" }).click();
  await expect(ideas).toBeHidden();
  const secret = deletedItem(page, "docs/old-secret.txt");
  await secret.getByRole("button", { name: "More about docs/old-secret.txt" }).click();
  await page.getByRole("dialog", { name: "Deleted file" }).getByRole("button", { name: "Erase for good" }).click();
  await page.getByRole("alertdialog", { name: "Erase for good?" }).getByRole("button", { name: "Erase forever" }).click();
  await confirmStepUp(page);
  await expect(secret).toBeHidden();
  const [purge] = await calls(mock, "POST", `/v1/ns/${NS}/purge`);
  expect(purge?.body).toMatchObject({ paths: ["docs/old-secret.txt"], idempotencyKey: expect.stringMatching(/^[0-9a-z]{26}$/) });
});

test("a stuck lock can be released by force", async ({ page, mock }) => {
  await page.clock.setFixedTime(WHILE_LOCKED);
  await openSignedIn(page, mock, inUse("docs"));
  const item = page.locator('[data-slot="lock-item"]').filter({ hasText: "budget.xlsx" });
  await expect(item).toContainText("Files app");
  await item.getByRole("button", { name: "Release" }).click();
  await page.getByRole("alertdialog", { name: "Release this file?" }).getByRole("button", { name: "Release" }).click();
  await expect(item).toBeHidden();
  await expect(row(page, "budget.xlsx")).not.toContainText("in use by");
  const del = (await mock.log()).find((r) => r.method === "DELETE" && r.path.startsWith(`/v1/ns/${NS}/locks/`));
  expect(del?.query).toContain("force=1");
});

test("a lock that has ended is no news", async ({ page, mock }) => {
  await page.clock.setFixedTime(WHILE_LOCKED + 60 * 60_000);
  await openSignedIn(page, mock, folder("docs"));
  await expect(row(page, "budget.xlsx")).toContainText("Studio MacBook");
  await expect(row(page, "budget.xlsx")).not.toContainText("in use by");
  await leaveApp(page);
  await page.goto(file("docs/budget.xlsx", true));
  await expect(page.locator('[data-slot="sheet-table"]')).toBeVisible();
  await expect(page.locator('[data-slot="lock-line"]')).toHaveCount(0);
});

test("open in app, then replace with the new version against the recorded version", async ({ page, mock }) => {
  // No Web Share in the test browsers: the page falls back to a download.
  await page.addInitScript(() => Object.defineProperty(navigator, "share", { value: undefined, configurable: true }));
  await openSignedIn(page, mock, file("docs/hello.txt"));
  await (await menuOf(page, "File", "hello.txt")).getByRole("button", { name: "Open in another app" }).click();
  const sheet = page.getByRole("dialog", { name: "Open in another app" });
  const download = page.waitForEvent("download");
  await sheet.getByRole("button", { name: "Download it" }).click();
  expect((await download).suggestedFilename()).toBe("hello.txt");
  const lock = (await calls(mock, "POST", `/v1/ns/${NS}/locks`))[0];
  expect(lock?.body).toMatchObject({ path: "docs/hello.txt", reason: "open_in_app", informational: true });

  await mock.remoteWrite(NS, "docs/hello.txt", "changed on the laptop\n");
  await page.reload();
  // The page remembers that it is open elsewhere, and has the way back in one tap.
  const opened = page.locator('[data-slot="opened-line"]');
  await expect(opened).toContainText(/^You opened it in another app /);
  const chooser = page.waitForEvent("filechooser");
  await opened.getByRole("button", { name: "Replace it" }).click();
  await (await chooser).setFiles(text("hello edited.txt", "edited in another app\n"));
  // The recorded version (43) is no longer current: the owner chooses.
  await page.getByRole("alertdialog", { name: "hello.txt has changed" }).getByRole("button", { name: "Keep both, choose later" }).click();
  await expect.poll(async () => (await commits(mock)).length).toBe(2);
  const [put] = await commits(mock);
  expect(put!.changes[0]).toMatchObject({ op: "put", path: "docs/hello.txt", base: { version: 43 } });
  expect(await fileText(page, "docs/hello.txt")).toBe("changed on the laptop\n");
  // It came back: nothing waits for it any more, and both versions are there to choose from.
  await expect(opened).toHaveCount(0);
  await expect(page.locator('[data-slot="two-versions"]')).toBeVisible();
});

test("replacing a file with a new version has it there at once", async ({ page, mock }) => {
  await openSignedIn(page, mock, file("docs/hello.txt", true));
  const chooser = page.waitForEvent("filechooser");
  await (await menuOf(page, "File", "hello.txt")).getByRole("button", { name: "Replace with a new version" }).click();
  await (await chooser).setFiles(text("anything.txt", "a new hello\n"));
  await expect(page.locator('[data-slot="text-view"]')).toHaveText("a new hello");
  await expect(toasts(page).last()).toContainText("Replaced. The version before stays in its versions.");
  expect((await commits(mock)).map((c) => c.changes[0])).toEqual([expect.objectContaining({ op: "put", path: "docs/hello.txt", base: { version: 43 } })]);
});
