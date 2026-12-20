import { createHash } from "node:crypto";
import type { Page } from "@playwright/test";
import { NS } from "./mock/ids.ts";
import { confirmStepUp, expect, openSignedIn, test, type MockClient } from "./fixtures.ts";

// Files tab: browse, previews, downloads, uploads with WebCrypto hashing, conflicts, protected paths, the editor and
// open in app (files-api.md §7, §9, §11; state.md §10.4).

const q = (path: string) => `?path=${encodeURIComponent(path)}`;
const folder = (path: string) => `/#/files/${NS}${q(path)}`;
const viewer = (path: string) => `/#/file/${NS}${q(path)}`;
const editor = (path: string) => `/#/edit/${NS}${q(path)}`;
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

async function fileText(page: Page, path: string): Promise<string> {
  const res = await page.request.get(`/v1/ns/${NS}/file${q(path)}`);
  expect(res.status()).toBe(200);
  return (await res.body()).toString("utf8");
}

async function typeInEditor(page: Page, text: string): Promise<void> {
  const first = page.locator(".cm-content .cm-line").first();
  await expect(first).toBeVisible();
  await first.click();
  await page.keyboard.press("End");
  await page.keyboard.type(text);
}

test("browses spaces and folders; hidden characters in names are spelled out", async ({ page, mock }) => {
  await openSignedIn(page, mock);
  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Files" }).click();
  await page.locator('a[data-slot="space-row"][href^="#/files/"]', { hasText: "Projects" }).click();
  await expect(page.locator('a[data-slot="file-row"]',{ hasText: "README.md" })).toBeVisible();
  await expect(page.locator('a[data-slot="file-row"]',{ hasText: ".DS_Store" })).toHaveCount(0);
  await page.locator('a[data-slot="file-row"]',{ hasText: "docs" }).click();
  const bidi = page.locator('a[data-slot="file-row"]',{ hasText: "fdp.exe" });
  await expect(bidi).toContainText("invoiceU+202Efdp.exe");
  expect(await bidi.locator('[data-slot="file-name"]').textContent()).not.toContain("‮");
  await expect(page.getByRole("navigation", { name: "Folder path" })).toContainText("docs");
});

test("a folder read refused with a code the contract marks retryable is retried (files-api.md §3.2)", async ({ page, mock }) => {
  await mock.fail({ method: "GET", path: `/v1/ns/${NS}/entries`, status: 503, code: "provider_unavailable", times: 1 });
  await openSignedIn(page, mock, folder("docs"));
  await expect(page.locator('a[data-slot="file-row"]',{ hasText: "hello.txt" })).toBeVisible();
  expect((await mock.log()).filter((r) => r.method === "GET" && r.path === `/v1/ns/${NS}/entries`).length).toBeGreaterThanOrEqual(2);
});

test("previews text, images, spreadsheets and PDFs inline", async ({ page, mock }) => {
  await openSignedIn(page, mock, viewer("docs/hello.txt"));
  await expect(page.getByText("hello world")).toBeVisible();

  await page.goto(viewer("docs/photo.png"));
  const img = page.locator('img[data-slot="image-view"]');
  await expect(img).toHaveAttribute("src", /^blob:/);
  await expect.poll(() => img.evaluate((i: HTMLImageElement) => i.naturalWidth)).toBe(96);

  await page.goto(viewer("docs/budget.xlsx"));
  const table = page.locator('[data-slot="sheet-table"] table');
  await expect(table).toContainText("Machine");
  await expect(table).toContainText("50.78");
  // Cell text stays text: no markup from the workbook reaches the page.
  await expect(table).toContainText("<b>Storage</b>");
  await expect(table.locator("b")).toHaveCount(0);
  await page.getByRole("tab", { name: "Notes" }).click();
  await expect(table).toContainText("Prices from the machine sizes table");

  await page.goto(viewer("docs/report.pdf"));
  const frame = page.locator("iframe[title='PDF preview']");
  await expect(frame).toHaveAttribute("src", /disposition=inline/);
  await expect(page.getByRole("button", { name: "Open full PDF" })).toBeVisible();
  const res = await page.request.get(`/v1/ns/${NS}/file${q("docs/report.pdf")}&disposition=inline`);
  expect(res.headers()["content-security-policy"]).toBe("sandbox; frame-ancestors 'self'");
  expect(res.headers()["x-frame-options"]).toBeUndefined();
});

test("downloads a file and a folder as zip; a too-large zip gives a message", async ({ page, mock }) => {
  await openSignedIn(page, mock, viewer("docs/hello.txt"));
  const one = page.waitForEvent("download");
  await page.getByRole("button", { name: "Download" }).click();
  expect((await one).suggestedFilename()).toBe("hello.txt");

  await page.goto(folder("docs"));
  await page.getByRole("button", { name: "More file actions" }).click();
  const zip = page.waitForEvent("download");
  await page.getByRole("button", { name: "Download as zip" }).click();
  expect((await zip).suggestedFilename()).toBe("docs.zip");

  await page.goto(folder("archive"));
  await page.getByRole("button", { name: "More file actions" }).click();
  await page.getByRole("button", { name: "Download as zip" }).click();
  await expect(page.getByRole("alert").filter({ hasText: "too large to zip" })).toBeVisible();
});

test("uploads hash with WebCrypto, and a name clash offers keep both", async ({ page, mock }) => {
  const text = "my local hello\n";
  await openSignedIn(page, mock, folder("docs"));
  await page.locator("input[type=file][multiple]").setInputFiles({ name: "hello.txt", mimeType: "text/plain", buffer: Buffer.from(text) });
  const dialog = page.getByRole("alertdialog", { name: "This file changed" });
  await dialog.getByRole("button", { name: "Keep both (save mine as a copy)" }).click();
  await expect(page.locator('a[data-slot="file-row"]',{ hasText: "hello (conflict from" })).toBeVisible();
  const log = await mock.log();
  expect(log.some((r) => r.method === "PUT" && r.path === `/v1/blobs/${sha256(text)}`)).toBe(true);
  const [first, second] = await commits(mock);
  expect(first!.changes[0]).toMatchObject({ op: "put", path: "docs/hello.txt", base: { absent: true }, chunks: [{ sha256: sha256(text), size: text.length }] });
  expect(second!.changes[0]!.path).toMatch(/^docs\/hello \(conflict from .+ \d{4}-\d{2}-\d{2} \d{6}\)\.txt$/);
  expect(await fileText(page, "docs/hello.txt")).toBe("hello world\n");
});

test("writing a protected path asks, steps up and sends allowProtected", async ({ page, mock }) => {
  await openSignedIn(page, mock, folder(".claude"));
  await page.locator("input[type=file][multiple]").setInputFiles({ name: "hooks.json", mimeType: "application/json", buffer: Buffer.from("{}\n") });
  await page.getByRole("alertdialog", { name: "Write to protected files?" }).getByRole("button", { name: "Continue" }).click();
  await confirmStepUp(page);
  await expect(page.locator('a[data-slot="file-row"]',{ hasText: "hooks.json" })).toBeVisible();
  const all = await commits(mock);
  expect(all.at(-1)).toMatchObject({ changes: [{ op: "put", path: ".claude/hooks.json" }], options: { allowProtected: true } });
});

test("in a case-insensitive space a move to .VSCODE is protected: asks, steps up, then one commit with allowProtected", async ({ page, mock }) => {
  await openSignedIn(page, mock, viewer("docs/hello.txt"));
  await page.getByRole("button", { name: "Rename or move" }).click();
  const sheet = page.getByRole("dialog", { name: "Rename or move" });
  await sheet.getByLabel("Folder").fill(".VSCODE");
  await sheet.getByRole("button", { name: "Save" }).click();
  await page.getByRole("alertdialog", { name: "Change a protected file?" }).getByRole("button", { name: "Continue" }).click();
  await confirmStepUp(page);
  await expect(page.getByText("Changing this file asks for your passkey.")).toBeVisible();
  const all = await commits(mock);
  expect(all).toHaveLength(1);
  expect(all[0]).toMatchObject({ changes: [{ op: "move", from: "docs/hello.txt", to: ".VSCODE/hello.txt" }], options: { allowProtected: true } });
});

test("a protected folder that a move would create: the router refuses, the page steps up and sends it again", async ({ page, mock }) => {
  await openSignedIn(page, mock, viewer("docs/hello.txt"));
  await page.getByRole("button", { name: "Rename or move" }).click();
  const sheet = page.getByRole("dialog", { name: "Rename or move" });
  // `.git/logs/**` is an exception to `.git/**`; the `.git` folder the move adds is not (state.md §10.4).
  await sheet.getByLabel("Folder").fill(".git/logs");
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
  await page.getByRole("button", { name: "More file actions" }).click();
  await page.getByRole("button", { name: "New folder" }).click();
  const sheet = page.getByRole("dialog", { name: "New folder" });
  await sheet.getByLabel("Name").fill("hooks");
  await sheet.getByRole("button", { name: "Create" }).click();
  await expect(page.getByRole("dialog", { name: "Confirm it is you" })).toContainText("Change a protected file");
  await confirmStepUp(page);
  await expect(page.locator('a[data-slot="file-row"]',{ hasText: "hooks" })).toBeVisible();
  const all = await commits(mock);
  expect(all).toHaveLength(1);
  expect(all[0]).toMatchObject({ changes: [{ op: "mkdir", path: ".claude/hooks" }], options: { autoParents: true, allowProtected: true } });
});

test("an SVG previews from its bytes while the router serves it only as a text/plain attachment (files-api.md §9.1)", async ({ page, mock }) => {
  await mock.remoteWrite(NS, "docs/logo.svg", '<svg xmlns="http://www.w3.org/2000/svg" width="40" height="20"><rect width="40" height="20" fill="#6b4bd8"/></svg>\n');
  await openSignedIn(page, mock, viewer("docs/logo.svg"));
  const served = await page.request.get(`/v1/ns/${NS}/file${q("docs/logo.svg")}&disposition=inline`);
  expect(served.headers()["content-type"]).toBe("text/plain; charset=utf-8");
  expect(served.headers()["content-disposition"]).toMatch(/^attachment/);
  const img = page.locator('img[data-slot="image-view"]');
  await expect(img).toBeVisible();
  await expect.poll(() => img.evaluate((el: HTMLImageElement) => el.naturalWidth)).toBe(40);
});

test("the editor saves against the ETag it loaded", async ({ page, mock }) => {
  await openSignedIn(page, mock, editor("docs/hello.txt"));
  await typeInEditor(page, " again");
  await expect(page.locator('[data-slot="screen-header"]')).toContainText("unsaved changes");
  await page.getByRole("button", { name: "Save" }).click();
  await expect(page.locator('[data-slot="screen-header"]')).not.toContainText("unsaved");
  const [c] = await commits(mock);
  const etag = (await page.request.get(`/v1/ns/${NS}/entry${q("docs/hello.txt")}`).then((r) => r.json())) as { etag: string };
  expect(c!.changes[0]!.base).toMatchObject({ etag: expect.stringMatching(/^"[0-9a-f]{64}"$/) });
  expect(await fileText(page, "docs/hello.txt")).toBe("hello world again\n");
  expect(etag.etag).not.toBe(c!.changes[0]!.base!.etag);
  // The editing lock (files-api.md §11.2) is taken while the editor is open and released on close.
  const lock = (await mock.log()).find((r) => r.method === "POST" && r.path === `/v1/ns/${NS}/locks`);
  expect(lock?.body).toMatchObject({ path: "docs/hello.txt", reason: "editing", informational: true });
  await page.getByRole("button", { name: "Close" }).click();
  await expect.poll(async () => (await mock.log()).some((r) => r.method === "DELETE" && r.path.startsWith(`/v1/ns/${NS}/locks/`))).toBe(true);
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
  await openSignedIn(page, mock, `/#/conflicts/${NS}`);
  // Listed under the original's path, with who made the copy.
  const copy = page.locator('[data-slot="list-row"]', { hasText: "copy from Studio MacBook" });
  await expect(copy).toContainText("docs/plan.md");
  await copy.locator("a").first().click();
  await page.getByRole("button", { name: "Use this version" }).click();
  await page.getByRole("alertdialog", { name: "Use this version?" }).getByRole("button", { name: "Use this version" }).click();
  await expect(page).toHaveURL(/#\/file\/.+path=docs%2Fplan\.md$/);
  // files-api.md §8.7: a move over the original, with bases on both ends.
  const [c] = await commits(mock);
  expect(c!.changes[0]).toMatchObject({ op: "move", from: "docs/plan (conflict from Studio MacBook 2026-12-16 143005).md", to: "docs/plan.md", base: { version: 44 }, toBase: { version: 41 } });
  expect(await fileText(page, "docs/plan.md")).toBe("# Plan\n\n- Fix the sync debounce (laptop copy)\n");
});

test("open in app, then replace with the new version against the recorded version", async ({ page, mock }) => {
  // No Web Share in the test browsers: the page falls back to a download.
  await page.addInitScript(() => Object.defineProperty(navigator, "share", { value: undefined, configurable: true }));
  await openSignedIn(page, mock, viewer("docs/hello.txt"));
  await page.getByRole("button", { name: "Open in app" }).click();
  const sheet = page.getByRole("dialog", { name: "Open in app" });
  const download = page.waitForEvent("download");
  await sheet.getByRole("button", { name: "Choose an app" }).click();
  expect((await download).suggestedFilename()).toBe("hello.txt");
  const lock = (await mock.log()).find((r) => r.method === "POST" && r.path === `/v1/ns/${NS}/locks`);
  expect(lock?.body).toMatchObject({ path: "docs/hello.txt", reason: "open_in_app", informational: true });

  await mock.remoteWrite(NS, "docs/hello.txt", "changed on the laptop\n");
  await page.reload();
  await page.getByRole("button", { name: "Replace with new version" }).click();
  const chooser = page.waitForEvent("filechooser");
  await page.getByRole("button", { name: "Choose the edited file" }).click();
  await (await chooser).setFiles({ name: "hello edited.txt", mimeType: "text/plain", buffer: Buffer.from("edited in another app\n") });
  // The recorded version (43) is no longer current: the owner chooses.
  await page.getByRole("alertdialog", { name: "This file changed" }).getByRole("button", { name: "Keep both (save mine as a copy)" }).click();
  await expect.poll(async () => (await commits(mock)).length).toBe(2);
  const [put] = await commits(mock);
  expect(put!.changes[0]).toMatchObject({ op: "put", path: "docs/hello.txt", base: { version: 43 } });
  expect(await fileText(page, "docs/hello.txt")).toBe("changed on the laptop\n");
});
