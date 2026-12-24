import { ADMIN_REQUEST_ID, ADMIN_USER_CODE, SETUP_CODE } from "./mock/ids.ts";
import { approveAndStepUp, setup, signIn } from "./auth-cases.ts";
import { confirmStepUp, expect, openSignedIn, signInButton, signOut, test, unlockOf } from "./fixtures.ts";
import { PHONE } from "./look.ts";

// Passkey registration from the setup link, sign-in, sign-out, step-up and admin-token approval (auth.md §2–§5, §8).
// auth.laptop.spec.ts has the look of these screens on a laptop and a tablet.

test.describe("setup link", () => {
  test.use({ withCredential: false });

  test("registers a passkey, removes the code from the address and signs in", async ({ page, mock, authenticator }) => {
    await mock.reset({ fresh: true });
    await page.goto(`/setup#code=${SETUP_CODE}`);
    await expect(page.getByRole("heading", { name: "Set up Lunafold" })).toBeVisible();
    expect(new URL(page.url()).hash).toBe("");
    await page.getByLabel("Passkey name").fill("Test iPhone");
    await page.getByRole("button", { name: "Create passkey" }).click();
    // The page leaves /setup with location.replace("/#/") once signed in.
    await expect(page).toHaveURL(/\/#\/$/);
    await page.waitForLoadState();
    await expect(page.getByRole("navigation", { name: "Main" })).toBeVisible();
    expect((await authenticator.calls()).create).toBe(1);
    const state = await mock.state();
    expect(state.passkeys).toBe(1);
    expect(state.setupCode.startsWith("used-")).toBe(true);
    const log = await mock.log();
    const options = log.find((r) => r.path === "/v1/auth/register/options");
    expect(options?.body).toEqual({ setupCode: SETUP_CODE });
    expect(log.some((r) => r.path === "/v1/auth/register/verify" && (r.body as { name?: string }).name === "Test iPhone")).toBe(true);
  });

  test("a used setup code tells the owner to make a new link", async ({ page, mock }) => {
    await mock.reset({ fresh: true });
    await page.goto(`/setup#code=lfs_${"A".repeat(43)}`);
    await page.getByLabel("Passkey name").fill("Test iPhone");
    await page.getByRole("button", { name: "Create passkey" }).click();
    await expect(page.getByRole("status")).toContainText("expired or was already used");
    // The command that mints a first setup code (setup's USAGE), and the page's own route for further devices.
    await expect(page.getByRole("status")).toContainText("run npx lunafold init on your computer, or use Get a setup link under Passkeys");
    await expect(page.getByRole("status").locator("code")).toHaveText("npx lunafold init");
    expect((await mock.state()).passkeys).toBe(0);
  });

  test("a damaged setup link is refused before any request", async ({ page, mock }) => {
    await page.goto("/setup#code=not-a-code");
    await expect(page.getByRole("alert")).toContainText("This setup link is damaged.");
    await expect(page.getByRole("alert")).toContainText("Run npx lunafold init on your computer");
    expect((await mock.log()).filter((r) => r.path.startsWith("/v1/auth/register"))).toEqual([]);
  });
});

test("signs in with the passkey and signs out", async ({ page, mock, authenticator }) => {
  await page.goto("/");
  await expect(signInButton(page)).toHaveText(`Sign in with ${await unlockOf(page)}`);
  await signInButton(page).click();
  await expect(page.getByRole("navigation", { name: "Main" })).toBeVisible();
  expect((await authenticator.calls()).get).toBe(1);
  await expect.poll(async () => (await mock.state()).viewers).toBe(1);
  await page.getByRole("link", { name: "Settings" }).click();
  await signOut(page);
  await expect(signInButton(page)).toBeVisible();
  await expect.poll(async () => (await mock.log()).some((r) => r.path === "/v1/auth/logout")).toBe(true);
  const log = await mock.log();
  expect(log.map((r) => `${r.method} ${r.path}`)).toEqual(expect.arrayContaining(["POST /v1/auth/login/options", "POST /v1/auth/login/verify", "POST /v1/auth/logout"]));
  // auth.md §8: every non-GET carries the CSRF header.
  expect(log.filter((r) => r.method !== "GET").every((r) => r.csrf === "1")).toBe(true);
  await expect.poll(async () => (await mock.state()).viewers).toBe(0);
});

test("an expired web session returns to the sign-in screen", async ({ page, mock }) => {
  await openSignedIn(page, mock);
  await mock.reset();
  // The reset also closed the viewer socket. Its reconnect, after up to reconnectBaseMs of jitter, finds no web session
  // and may bring the sign-in screen first, taking the tab bar away: a folder opens by its address, not by the tab.
  await page.goto("/#/files/spc_01m4ct3ve8hmpcbsmmqz5y9jyz");
  await expect(signInButton(page)).toBeVisible();
});

test.describe(() => {
  test.use({ viewport: PHONE });

  test.describe("before sign-in", () => {
    test.use({ withCredential: false });

    test("phone: the sign-in screen is one column in the new look, in both themes", async ({ page }) => {
      await signIn(page, "phone");
    });

    test("phone: the setup screen has a labelled field and the main button", async ({ page }) => {
      await setup(page, "phone");
    });
  });

  test("phone: the approve screen; its passkey sheet comes from the bottom, keeps the focus and gives it back", async ({ page, mock, browserName }) => {
    await approveAndStepUp(page, mock, "phone", browserName);
  });
});

test.describe("admin-token approval", () => {
  test("approves with the user code after a step-up", async ({ page, mock }) => {
    await mock.signIn(page.context());
    await page.goto(`/approve#${ADMIN_REQUEST_ID}`);
    // What is asked and by which laptop (files-api.md §15); the code is never part of what the page reads.
    const details = page.locator('dl[aria-label="Request details"]');
    await expect(details).toContainText("lunafold machine rotate-token");
    await expect(details).toContainText("Studio MacBook");
    await expect(details).toContainText(/in (9|10) min/);
    await expect(details).not.toContainText(ADMIN_USER_CODE);
    await page.getByPlaceholder("ABCD-EFGH").fill(ADMIN_USER_CODE.toLowerCase().replace("-", ""));
    await page.getByRole("button", { name: "Approve" }).click();
    await confirmStepUp(page);
    await expect(page.getByRole("status")).toContainText("Approved.");
    const approve = (await mock.log()).find((r) => r.path === `/v1/admin-token-requests/${ADMIN_REQUEST_ID}/approve`);
    expect(approve?.body).toEqual({ userCode: ADMIN_USER_CODE });
  });

  test("a wrong user code is refused and nothing is approved", async ({ page, mock }) => {
    await mock.signIn(page.context(), { stepUp: true });
    await page.goto(`/approve#${ADMIN_REQUEST_ID}`);
    await page.getByPlaceholder("ABCD-EFGH").fill("AAAA-BBBB");
    await page.getByRole("button", { name: "Approve" }).click();
    await expect(page.getByRole("alert")).toBeVisible();
    await expect(page.getByRole("button", { name: "Approve" })).toBeVisible();
  });

  test("deny needs no step-up", async ({ page, mock }) => {
    await mock.signIn(page.context());
    await page.goto(`/approve#${ADMIN_REQUEST_ID}`);
    await page.getByRole("button", { name: "Deny" }).click();
    await expect(page.getByRole("status")).toContainText("Denied.");
    expect((await mock.log()).some((r) => r.path.startsWith("/v1/auth/login"))).toBe(false);
  });
});
