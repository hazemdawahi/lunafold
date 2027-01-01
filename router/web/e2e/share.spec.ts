import type { Page } from "@playwright/test";
import { NS } from "./mock/ids.ts";
import { expect, openSignedIn, test } from "./fixtures.ts";

// Web Share Target (files-api.md §11.4) through the real service worker: the share is held, nothing is saved until the
// owner taps Save.

test.use({ serviceWorkers: "allow" });
// Safari has no Web Share Target (the manifest's share_target is a Chromium feature), so this runs in Chromium only.
test.skip(({ browserName }) => browserName !== "chromium", "Web Share Target is Chromium-only");

/** Posts files to /share-target the way the OS share sheet does: a multipart form navigation. */
async function share(page: Page, files: Array<{ name: string; text: string }>): Promise<void> {
  await expect.poll(() => page.evaluate(() => navigator.serviceWorker.controller !== null), { timeout: 10_000 }).toBe(true);
  await page.evaluate((list) => {
    const form = document.createElement("form");
    form.method = "post";
    form.enctype = "multipart/form-data";
    form.action = "/share-target";
    const input = document.createElement("input");
    input.type = "file";
    input.name = "file";
    input.multiple = true;
    const dt = new DataTransfer();
    for (const f of list) dt.items.add(new File([f.text], f.name, { type: "text/plain" }));
    input.files = dt.files;
    form.append(input);
    document.body.append(form);
    form.submit();
  }, files);
  await expect(page.getByRole("heading", { name: "Save shared files" })).toBeVisible();
}

test("a shared file is held until the owner saves it", async ({ page, mock }) => {
  await openSignedIn(page, mock);
  await share(page, [{ name: "shared note.txt", text: "from the share sheet\n" }]);
  await expect(page).toHaveURL(/#\/share\?/);
  await expect(page.getByText("Nothing is saved until you tap Save.")).toBeVisible();
  // The page may make itself ready for the unlock; nothing else has been sent.
  expect((await mock.log()).filter((r) => r.method !== "GET" && !r.path.startsWith("/v1/auth/"))).toEqual([]);
  await page.getByRole("textbox", { name: "Folder" }).fill("docs");
  await expect(page.getByText("Goes to")).toHaveText("Goes to docs/shared note.txt (new file)");
  await page.getByRole("button", { name: "Save file" }).click();
  // The folder it went to, with the file in it.
  await expect(page).toHaveURL(new RegExp(`#/files/${NS}\\?path=docs$`));
  await expect(page.locator('a[data-slot="file-row"]', { hasText: "shared note.txt" })).toBeVisible();
  const commit = (await mock.log()).find((r) => r.path === `/v1/ns/${NS}/commit`);
  expect(commit?.body).toMatchObject({ changes: [{ op: "put", path: "docs/shared note.txt", base: { absent: true } }] });
});

test("a file that comes back from another app is offered as the new version of the one that was opened", async ({ page, mock }) => {
  await page.addInitScript(() => Object.defineProperty(navigator, "share", { value: undefined, configurable: true }));
  await openSignedIn(page, mock, `/#/file/${NS}?path=docs%2Fhello.txt`);
  await page.getByRole("button", { name: "File actions" }).click();
  await page.getByRole("button", { name: "Open in another app" }).click();
  const download = page.waitForEvent("download");
  await page.getByRole("button", { name: "Download it" }).click();
  await download;
  await share(page, [
    { name: "hello.txt", text: "edited elsewhere\n" },
    { name: "extra.txt", text: "extra\n" },
  ]);
  const [back, extra] = [page.getByRole("region", { name: "hello.txt" }), page.getByRole("region", { name: "extra.txt" })];
  await expect(back.getByRole("radio", { name: /^Replace hello\.txt/ })).toBeChecked();
  await expect(back.getByText("Goes to")).toHaveText("Goes to docs/hello.txt (its new version)");
  await expect(extra.getByRole("radio", { name: "Save as a new file" })).toBeChecked();
  await extra.getByRole("button", { name: "archive" }).click();
  await expect(extra.getByText("Goes to")).toHaveText("Goes to archive/extra.txt (new file)");
  await page.getByRole("button", { name: "Save 2 files" }).click();
  await expect(page).toHaveURL(new RegExp(`#/files/${NS}\\?path=docs$`));
  const changes = (await mock.log()).filter((r) => r.path === `/v1/ns/${NS}/commit`).map((r) => (r.body as { changes: Array<Record<string, unknown>> }).changes[0]);
  expect(changes).toEqual([expect.objectContaining({ op: "put", path: "docs/hello.txt", base: { version: 43 } }), expect.objectContaining({ op: "put", path: "archive/extra.txt", base: { absent: true } })]);
});

test("a share whose file is refused stays, with why, and is saved with the next tap", async ({ page, mock }) => {
  await openSignedIn(page, mock);
  await share(page, [{ name: "a.txt", text: "a\n" }]);
  await mock.fail({ method: "POST", path: `/v1/ns/${NS}/commit`, status: 507, code: "storage_full", times: 1 });
  await page.getByRole("button", { name: "Save file" }).click();
  await expect(page.locator('[data-slot="upload-failed"]')).toContainText("a.txt");
  await expect(page.getByRole("heading", { name: "Save shared files" })).toBeVisible();
  await page.getByRole("button", { name: "Save file" }).click();
  await expect(page).toHaveURL(new RegExp(`#/files/${NS}$`));
  await expect(page.locator('a[data-slot="file-row"]', { hasText: "a.txt" })).toBeVisible();
});

test("a discarded share is gone", async ({ page, mock }) => {
  await openSignedIn(page, mock);
  await share(page, [{ name: "a.txt", text: "a\n" }]);
  const url = page.url();
  await page.getByRole("button", { name: "Discard" }).click();
  await expect(page.locator('[data-slot="workspace-screen"]')).toBeVisible();
  await page.goto(url);
  await expect(page.getByText("This share has expired. Share the files again.")).toBeVisible();
});

// A phone keeps the old manifest of an installed app for a while, so files can still come while this sleeps (contracts/launch.md).
test("a share to an app from before is told that nothing is taken, and its files stay until that is closed", async ({ page, mock }) => {
  const held = () =>
    page.evaluate(
      () =>
        new Promise<number>((resolve, reject) => {
          const open = indexedDB.open("lunafold");
          open.onerror = () => reject(open.error);
          open.onsuccess = () => {
            const all = open.result.transaction("shares").objectStore("shares").count();
            all.onsuccess = () => {
              open.result.close();
              resolve(all.result);
            };
          };
        }),
    );
  await mock.status({ awake: null });
  await openSignedIn(page, mock);
  await share(page, [{ name: "shared note.txt", text: "from the share sheet\n" }]);
  await expect(page.getByText("They are still in the app that they came from.")).toBeVisible();
  expect(await held()).toBe(1);
  await page.reload();
  await expect(page.getByText("They are still in the app that they came from.")).toBeVisible();
  expect(await held()).toBe(1);
  await page.getByRole("button", { name: "Close" }).click();
  await expect(page.locator('[data-slot="workspace-screen"]')).toBeVisible();
  expect(await held()).toBe(0);
});
