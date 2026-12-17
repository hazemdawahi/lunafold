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
  expect((await mock.log()).filter((r) => r.method !== "GET")).toEqual([]);
  await page.getByLabel("Folder").fill("docs");
  await expect(page.getByText("Target:")).toContainText("docs/shared note.txt");
  await page.getByRole("button", { name: "Save file" }).click();
  await expect(page).toHaveURL(/#\/files/);
  const commit = (await mock.log()).find((r) => r.path === `/v1/ns/${NS}/commit`);
  expect(commit?.body).toMatchObject({ changes: [{ op: "put", path: "docs/shared note.txt", base: { absent: true } }] });
});

test("a discarded share is gone", async ({ page, mock }) => {
  await openSignedIn(page, mock);
  await share(page, [{ name: "a.txt", text: "a\n" }]);
  const url = page.url();
  await page.getByRole("button", { name: "Discard" }).click();
  await expect(page.getByRole("navigation", { name: "Main" })).toBeVisible();
  await page.goto(url);
  await expect(page.getByText("This share has expired. Share the files again.")).toBeVisible();
});
