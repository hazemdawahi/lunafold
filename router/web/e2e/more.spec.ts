import { NS } from "./mock/ids.ts";
import { confirmStepUp, expect, openSignedIn, test, type MockClient } from "./fixtures.ts";

// App passwords (files-api.md §15, webdav.md §11) and the SHOULD screens: history, recently deleted, purge, locks,
// devices and web sessions.

const calls = async (mock: MockClient, method: string, path: string) => (await mock.log()).filter((r) => r.method === method && r.path === path);

test("creates an app password once, with the WebDAV address and suggested apps", async ({ page, mock, baseURL }) => {
  await openSignedIn(page, mock, "/#/more");
  await page.getByRole("link", { name: "Connect a file app" }).click();
  await expect(page.getByText(`${baseURL!}/dav/`).first()).toBeVisible();
  await expect(page.getByText("Owlfiles", { exact: false }).first()).toBeVisible();
  await page.getByRole("button", { name: "Create app password" }).click();
  const sheet = page.getByRole("dialog", { name: "New app password" });
  await sheet.getByPlaceholder("iPhone Owlfiles").fill("Test Owlfiles");
  await sheet.getByRole("button", { name: "Create" }).click();
  await confirmStepUp(page);
  const shown = page.getByRole("dialog", { name: "Connect a file app" });
  const secret = shown.getByLabel("App password");
  await expect(secret).toHaveText(/^lfp(-[0-9a-hjkmnp-tv-z]{4}){7}$/);
  const password = (await secret.textContent())!;
  const [post] = await calls(mock, "POST", "/v1/app-passwords");
  expect(post?.body).toEqual({ name: "Test Owlfiles", spaces: null });
  await shown.getByRole("button", { name: "Done" }).click();
  await expect(page.locator('[data-slot="list-row"]', { hasText: "Test Owlfiles" })).toContainText(`…${password.slice(-4)}`);
  // Shown once: the secret is nowhere on the page after the sheet closes, nor after a reload.
  expect(await page.content()).not.toContain(password);
  await page.reload();
  await expect(page.locator('[data-slot="list-row"]', { hasText: "Test Owlfiles" })).toBeVisible();
  expect(await page.content()).not.toContain(password);
});

test("revokes an app password after confirming", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/more/app-passwords");
  const row = page.locator('[data-slot="list-row"]', { hasText: "Files app" });
  await row.getByRole("button", { name: "Revoke" }).click();
  await page.getByRole("alertdialog", { name: "Revoke “Files app”?" }).getByRole("button", { name: "Revoke" }).click();
  await expect(row).toBeHidden();
  expect(await calls(mock, "DELETE", "/v1/app-passwords/apw_01m68df0e8wmmej243f9qjr5mt")).toHaveLength(1);
});

test("restores an older version from history", async ({ page, mock }) => {
  await openSignedIn(page, mock, `/#/history/${NS}?path=${encodeURIComponent("docs/plan.md")}`);
  const rows = page.locator('[data-slot="list-row"]');
  await expect(rows).toHaveCount(2);
  await rows.nth(1).getByRole("button", { name: "Restore" }).click();
  await page.getByRole("alertdialog", { name: "Restore this version?" }).getByRole("button", { name: "Restore" }).click();
  await expect(rows).toHaveCount(3);
  const [restore] = await calls(mock, "POST", `/v1/ns/${NS}/restore`);
  expect(restore?.body).toMatchObject({ path: "docs/plan.md", seq: 20 });
  const text = await (await page.request.get(`/v1/ns/${NS}/file?path=docs%2Fplan.md`)).text();
  expect(text).toBe("# Plan\n\n- Fix the sync debounce\n");
});

test("recently deleted: restore one, erase one for good with a step-up", async ({ page, mock }) => {
  await mock.remoteWrite(NS, "docs/old-secret.txt", "token=not-a-real-secret\n");
  await mock.remoteWrite(NS, "docs/old-secret.txt", null);
  await openSignedIn(page, mock, `/#/deleted/${NS}?prefix=`);
  const ideas = page.locator('[data-slot="list-row"]', { hasText: "ideas.md" });
  await ideas.getByRole("button", { name: "Restore" }).click();
  await expect(ideas).toBeHidden();
  const secret = page.locator('[data-slot="list-row"]', { hasText: "old-secret.txt" });
  await secret.getByRole("button", { name: "Erase" }).click();
  await page.getByRole("alertdialog", { name: "Erase for good?" }).getByRole("button", { name: "Erase forever" }).click();
  await confirmStepUp(page);
  await expect(secret).toBeHidden();
  const [purge] = await calls(mock, "POST", `/v1/ns/${NS}/purge`);
  expect(purge?.body).toMatchObject({ paths: ["docs/old-secret.txt"], idempotencyKey: expect.stringMatching(/^[0-9a-z]{26}$/) });
});

test("a stuck lock can be released by force", async ({ page, mock }) => {
  await openSignedIn(page, mock, `/#/locks/${NS}?prefix=`);
  const row = page.locator('[data-slot="list-row"]', { hasText: "budget.xlsx" });
  await expect(row).toContainText("Files app");
  await row.getByRole("button", { name: "Release" }).click();
  await page.getByRole("alertdialog", { name: "Release this lock?" }).getByRole("button", { name: "Release" }).click();
  await expect(row).toBeHidden();
  const del = (await mock.log()).find((r) => r.method === "DELETE" && r.path.startsWith(`/v1/ns/${NS}/locks/`));
  expect(del?.query).toContain("force=1");
});

test("devices: rename, and revoke with a step-up", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/more/devices");
  const laptop = page.locator('[data-slot="list-row"]', { hasText: "Studio MacBook" });
  await laptop.getByRole("button", { name: "Rename" }).click();
  const sheet = page.getByRole("dialog", { name: "Rename device" });
  await sheet.getByRole("textbox").fill("Work MacBook");
  await sheet.getByRole("button", { name: "Save" }).click();
  await expect(page.locator('[data-slot="list-row"]', { hasText: "Work MacBook" })).toBeVisible();
  const machine = page.locator('[data-slot="list-row"]', { hasText: "cloud" }).first();
  await machine.getByRole("button", { name: "Revoke" }).click();
  await page.getByRole("alertdialog", { name: "Revoke “cloud”?" }).getByRole("button", { name: "Revoke" }).click();
  await confirmStepUp(page);
  await expect(page.locator('[data-slot="list-row"]', { hasText: "Revoke" })).toHaveCount(1);
  expect(await calls(mock, "DELETE", "/v1/devices/dev_01m3f0e8y8fyaaajtar921sh8d")).toHaveLength(1);
});

test("passkeys: rename; deleting the last one needs force and signs this browser out", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/more/passkeys");
  await page.locator('[data-slot="list-row"]', { hasText: "iPhone" }).getByRole("button", { name: "Rename" }).click();
  const sheet = page.getByRole("dialog", { name: "Rename passkey" });
  await sheet.getByRole("textbox").fill("Work iPhone");
  await sheet.getByRole("button", { name: "Save" }).click();
  const row = page.locator('[data-slot="list-row"]', { hasText: "Work iPhone" });
  await expect(row).toContainText("this browser");
  await row.getByRole("button", { name: "Delete" }).click();
  await page.getByRole("alertdialog", { name: "Delete “Work iPhone”?" }).getByRole("button", { name: "Delete" }).click();
  await confirmStepUp(page);
  await page.getByRole("alertdialog", { name: "This is your last passkey" }).getByRole("button", { name: "Delete my last passkey" }).click();
  await expect(page.getByRole("button", { name: "Sign in with passkey" })).toBeVisible();
  const deletes = (await mock.log()).filter((r) => r.method === "DELETE" && r.path.startsWith("/v1/passkeys/"));
  expect(deletes.map((r) => r.query)).toEqual(["?force=0", "?force=1"]);
});

test("signs out another browser with a step-up", async ({ page, mock }) => {
  await mock.signIn(page.context());
  await openSignedIn(page, mock, "/#/more/web-sessions");
  const rows = page.locator('[data-slot="list-row"]');
  await expect(rows).toHaveCount(2);
  const other = rows.nth(1);
  await other.getByRole("button", { name: "Sign out" }).click();
  await page.getByRole("alertdialog", { name: "Sign out that browser?" }).getByRole("button", { name: "Sign out" }).click();
  await confirmStepUp(page);
  await expect(rows).toHaveCount(1);
  expect((await mock.log()).filter((r) => r.method === "DELETE" && r.path.startsWith("/v1/web-sessions/"))).toHaveLength(1);
});

test("a cancelled step-up does not run the action", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/more/app-passwords");
  await page.getByRole("button", { name: "Create app password" }).click();
  await page.getByRole("dialog", { name: "New app password" }).getByPlaceholder("iPhone Owlfiles").fill("Never");
  await page.getByRole("dialog", { name: "New app password" }).getByRole("button", { name: "Create" }).click();
  await page.getByRole("dialog", { name: "Confirm it is you" }).getByRole("button", { name: "Cancel" }).click();
  expect(await calls(mock, "POST", "/v1/app-passwords")).toHaveLength(0);
  expect((await mock.log()).some((r) => r.path === "/v1/auth/login/verify")).toBe(false);
});

test("passkeys: a setup link for another device needs a step-up and is shown once", async ({ page, mock, baseURL }) => {
  await openSignedIn(page, mock, "/#/more/passkeys");
  await page.getByRole("button", { name: "Get a setup link" }).click();
  await confirmStepUp(page);
  const sheet = page.getByRole("dialog", { name: "Setup link" });
  const link = sheet.getByLabel("Setup link");
  const origin = baseURL!.replace(/[.*+?^${}()|[\]\\/]/g, "\\$&");
  await expect(link).toHaveText(new RegExp(`^${origin}/setup#code=lfs_[A-Za-z0-9_-]{43}$`));
  const url = (await link.textContent())!;
  expect(url).toBe(`${baseURL!}/setup#code=${(await mock.state()).setupCode}`);
  const posts = await calls(mock, "POST", "/v1/setup-codes");
  expect(posts.map((r) => [r.csrf, r.body])).toEqual([["1", {}]]);
  await sheet.getByRole("button", { name: "Done" }).click();
  await expect(sheet).toBeHidden();
  expect(await page.content()).not.toContain(url.split("#code=")[1]!);
});

test("settings: range checks, a step-up save of only the changed fields, and the router's 422 on its field", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/more");
  await page.getByRole("link", { name: "Settings" }).click();
  const recent = page.getByLabel("Recent sessions");
  await expect(recent).toHaveValue("14");
  const save = page.getByRole("button", { name: "Save" });
  await expect(save).toBeDisabled();
  await recent.fill("0");
  await expect(page.getByText("Allowed: 1–365 days.")).toBeVisible();
  await expect(recent).toHaveAttribute("aria-invalid", "true");
  await expect(save).toBeDisabled();
  await recent.fill("30");
  await page.getByLabel("Machine run time").fill("0");
  await save.click();
  await confirmStepUp(page);
  await expect(page.getByRole("status")).toContainText("Settings saved.");
  const patches = await calls(mock, "PATCH", "/v1/settings");
  expect(patches.map((r) => [r.csrf, r.body])).toEqual([["1", { sessionRecentDays: 30, machineDailyRunMaxS: 0 }]]);
  await expect(save).toBeDisabled();

  await mock.fail({ method: "PATCH", path: "/v1/settings", status: 422, code: "invalid_request", details: { field: "turnMaxDurationS" } });
  const turn = page.getByLabel("Longest cloud turn");
  await turn.fill("600");
  await save.click();
  await expect(page.getByText("Your router did not accept this value.")).toBeVisible();
  await expect(turn).toHaveAttribute("aria-invalid", "true");
  await turn.fill("601");
  await expect(page.getByText("Your router did not accept this value.")).toHaveCount(0);

  await page.reload();
  await expect(page.getByLabel("Recent sessions")).toHaveValue("30");
  await expect(page.getByLabel("Machine run time")).toHaveValue("0");
  await expect(page.getByLabel("Longest cloud turn")).toHaveValue("240");
});
