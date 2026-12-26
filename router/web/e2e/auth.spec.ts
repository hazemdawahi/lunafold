import { ADMIN_REQUEST_ID, ADMIN_USER_CODE, SETUP_CODE } from "./mock/ids.ts";
import { approveAndStepUp, setsUp, setup, setupButton, signIn } from "./auth-cases.ts";
import { confirmStepUp, expect, openSignedIn, signInButton, signOut, test, unlockOf } from "./fixtures.ts";
import { readsOnTheGround } from "./home-cases.ts";
import { PHONE } from "./look.ts";

// Passkey registration from the setup link, sign-in, sign-out, step-up and admin-token approval (auth.md §2–§5, §8).
// auth.laptop.spec.ts has the look of these screens on a laptop and a tablet.

test.describe("setup link", () => {
  test.use({ withCredential: false });

  test("one tap makes the passkey, removes the code from the address and opens Home", async ({ page, mock, authenticator, browserName }) => {
    await mock.reset({ fresh: true });
    const [unlock, name] = browserName === "webkit" ? ["Face ID", "iPhone"] : ["your fingerprint or face", "Android phone"];
    await setsUp(page, mock, authenticator, unlock!, name!);
  });

  // The hub gives one answer for both (auth.md §3), so the page says what holds for each.
  for (const [what, code] of [
    ["a used", SETUP_CODE],
    ["an expired", `lfs_${"A".repeat(43)}`],
  ] as const) {
    test(`${what} setup code says so, where the new one is, and what to do when it was somebody else`, async ({ page, mock }) => {
      await mock.reset({ fresh: true });
      // Somebody who was faster.
      if (code === SETUP_CODE) await mock.useCode();
      await page.goto(`/setup#code=${code}`);
      await setupButton(page).click();
      const said = page.getByRole("alert");
      await expect(said).toContainText("This code was used already, or it ran out.");
      await expect(said).toContainText("Look at the terminal on your computer. It shows a new code, or the device that used this one.");
      await expect(said.locator("code")).toHaveText("npx lunafold --recover");
      // Another tap would change nothing.
      await expect(setupButton(page)).toHaveCount(0);
      await readsOnTheGround(page, page.locator('[data-slot="auth-screen"]'), "what a used code says");
      expect((await mock.state()).passkeys).toBe(0);
    });
  }

  test("a cancelled unlock can be tried again", async ({ page, mock }) => {
    await mock.reset({ fresh: true });
    await mock.home("setup");
    await page.addInitScript(() => {
      const create = navigator.credentials.create.bind(navigator.credentials);
      let first = true;
      navigator.credentials.create = (o) => {
        if (!first) return create(o);
        first = false;
        return Promise.reject(new DOMException("no", "NotAllowedError"));
      };
    });
    await page.goto(`/setup#code=${SETUP_CODE}`);
    await setupButton(page).click();
    await expect(page.getByRole("status")).toHaveText("Cancelled. Tap the button to try again.");
    await setupButton(page).click();
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("No sessions yet.");
  });

  test("a new link in the tab of a used one works", async ({ page, mock }) => {
    await mock.reset({ fresh: true });
    await mock.home("setup");
    await page.goto(`/setup#code=lfs_${"A".repeat(43)}`);
    await setupButton(page).click();
    await expect(page.getByRole("alert")).toContainText("This code was used already, or it ran out.");
    // The same page with another fragment: the browser loads nothing by itself.
    await page.evaluate((code) => void (location.href = `/setup#code=${code}`), SETUP_CODE);
    await setupButton(page).click();
    await expect(page.getByRole("heading", { level: 1 })).toHaveText("No sessions yet.");
    expect((await mock.state()).passkeys).toBe(1);
  });

  test("a damaged setup link is refused before any request", async ({ page, mock }) => {
    await page.goto("/setup#code=not-a-code");
    await expect(page.getByRole("alert")).toContainText("This setup link is damaged.");
    await expect(page.getByRole("alert")).toContainText("Scan the code again, or open the whole link.");
    await expect(page.getByRole("alert").locator("code")).toHaveText("npx lunafold init");
    await expect(setupButton(page)).toHaveCount(0);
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

    test("phone: the setup screen has one button and nothing to fill in", async ({ page }) => {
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
