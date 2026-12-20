import { confirmStepUp, expect, openSignedIn, test, type MockClient } from "./fixtures.ts";

// Status, mode switch, machine controls and sizes, guard confirmations (files-api.md §8.8, §13–§14; modes.md §3).

const posts = async (mock: MockClient, path: string) => (await mock.log()).filter((r) => r.method !== "GET" && r.path === path);

test("switching the mode asks first while sessions are busy", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/status");
  const mode = page.getByRole("group", { name: "Mode" });
  await expect(mode.getByRole("button", { name: "Auto" })).toHaveAttribute("aria-pressed", "true");
  await mode.getByRole("button", { name: "Cloud" }).click();
  await page.getByRole("alertdialog", { name: "Switch to cloud?" }).getByRole("button", { name: "Switch" }).click();
  await expect(mode.getByRole("button", { name: "Cloud" })).toHaveAttribute("aria-pressed", "true");
  const [put] = await posts(mock, "/v1/mode");
  expect(put).toMatchObject({ method: "PUT", body: { mode: "cloud" }, csrf: "1" });
});

test("switching to auto does not ask: no session moves then (modes.md §9)", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/status");
  const mode = page.getByRole("group", { name: "Mode" });
  await mode.getByRole("button", { name: "Cloud" }).click();
  await page.getByRole("alertdialog", { name: "Switch to cloud?" }).getByRole("button", { name: "Switch" }).click();
  await expect(mode.getByRole("button", { name: "Cloud" })).toHaveAttribute("aria-pressed", "true");
  await mode.getByRole("button", { name: "Auto" }).click();
  await expect(mode.getByRole("button", { name: "Auto" })).toHaveAttribute("aria-pressed", "true");
  await expect(page.getByRole("dialog").or(page.getByRole("alertdialog"))).toHaveCount(0);
  await expect(page.getByText("A session on the cloud machine stays there until you switch it to your laptop.")).toBeVisible();
  expect((await posts(mock, "/v1/mode")).map((r) => r.body)).toEqual([{ mode: "cloud" }, { mode: "auto" }]);
});

test("stopping a busy machine asks before forcing; start brings it back", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/status");
  const card = page.getByRole("region", { name: "Cloud machine" });
  await expect(card).toContainText("Running");
  await card.getByRole("button", { name: "Stop" }).click();
  await page.getByRole("alertdialog", { name: "Stop anyway?" }).getByRole("button", { name: "Stop now" }).click();
  await expect(card).toContainText("Stopped", { timeout: 10_000 });
  const stops = await posts(mock, "/v1/machine/stop");
  expect(stops.map((r) => r.body)).toEqual([{}, { force: true }]);
  await card.getByRole("button", { name: "Start" }).click();
  await expect(card).toContainText("Starting");
  await expect(card).toContainText("Running", { timeout: 10_000 });
});

test("resizing picks a size and forces only after asking", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/status");
  await page.getByRole("button", { name: "Change size" }).click();
  const sheet = page.getByRole("dialog", { name: "Machine size" });
  await expect(sheet.getByRole("radio")).toHaveCount(3);
  await expect(sheet.getByRole("button", { name: "Resize" })).toBeDisabled();
  await sheet.getByText("Medium: 2 performance CPUs, 4 GB").click();
  await sheet.getByRole("button", { name: "Resize" }).click();
  await page.getByRole("alertdialog", { name: "Resize anyway?" }).getByRole("button", { name: "Resize now" }).click();
  await expect(sheet).toBeHidden();
  const resizes = await posts(mock, "/v1/machine/resize");
  expect(resizes.map((r) => r.body)).toEqual([{ size: "medium" }, { size: "medium", force: true }]);
});

test("a held mass delete is applied only after a step-up", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/status");
  const held = page.getByRole("region", { name: "Held changes" });
  await expect(held).toContainText("412");
  await held.getByRole("button", { name: "Apply changes" }).click();
  await page.getByRole("alertdialog", { name: "Apply these changes?" }).getByRole("button", { name: "Apply changes" }).click();
  await confirmStepUp(page);
  await expect(held).toBeHidden();
  expect(await posts(mock, "/v1/guards/cnf_01m9zm3fv8q9wxf149zqpz9r1a/confirm")).toHaveLength(1);
});

test("rejecting a held delete needs no step-up", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/status");
  await page.getByRole("region", { name: "Held changes" }).getByRole("button", { name: "Reject and restore" }).click();
  await expect(page.getByRole("region", { name: "Held changes" })).toBeHidden();
  expect((await mock.log()).some((r) => r.path.startsWith("/v1/auth/login"))).toBe(false);
});

test("status follows status.changed pushes", async ({ page, mock, baseURL }) => {
  await openSignedIn(page, mock, "/#/status");
  const card = page.getByRole("region", { name: "Cloud machine" });
  await expect(card).toContainText("Running");
  // Another client stops the machine: the page hears it over the viewer socket.
  await page.request.post("/v1/machine/stop", { data: { force: true }, headers: { "Lunafold-Request": "1", Origin: baseURL! } });
  await expect(card).toContainText("Stopped", { timeout: 10_000 });
});
