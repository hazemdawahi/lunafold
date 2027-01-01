import type { Page } from "@playwright/test";
import { expect, onBothSides, openSignedIn, signInButton, signOut, test, unlock, unlockOf, type MockClient } from "./fixtures.ts";
import { PHONE } from "./look.ts";
import { copied, waitsInItsShape } from "./machines-cases.ts";
import { aRowGoes, backToTheRow, datesKeepTheirTime, emptyListSaysSo, mainActions, rows, SETTINGS_ON_THEIR_WAY, SETTINGS_SCREENS, settingsScreen, settingsSheets, theSlowLineMovesNothing } from "./settings-cases.ts";

// Settings and its pages in both phone browsers: app passwords (files-api.md §15, webdav.md §11), passkeys and
// signed-in browsers (auth.md §2, §5). settings.laptop.spec.ts has the cases of its look on a tablet and a laptop.

const calls = async (mock: MockClient, method: string, path: string) => (await mock.log()).filter((r) => r.method === method && r.path === path);

test("creates an app password once, with the WebDAV address and suggested apps", async ({ page, mock, baseURL }) => {
  await openSignedIn(page, mock, "/#/settings");
  await page.locator('[data-slot="settings-page"]').getByRole("link", { name: "File apps" }).click();
  await expect(page.getByRole("group", { name: "Server" })).toHaveText(`${baseURL!}/dav/`);
  await expect(page.getByRole("group", { name: "User name" })).toHaveText("lunafold");
  await expect(page.getByText("Owlfiles", { exact: false }).first()).toBeVisible();
  await page.getByRole("button", { name: "Create app password" }).click();
  const sheet = page.getByRole("dialog", { name: "New app password" });
  await sheet.getByPlaceholder("iPhone Owlfiles").fill("Test Owlfiles");
  await unlock(page, () => sheet.getByRole("button", { name: "Create" }).click());
  const shown = page.getByRole("dialog", { name: "Connect a file app" });
  const secret = shown.getByLabel("App password");
  await expect(secret).toHaveText(/^lfp(-[0-9a-hjkmnp-tv-z]{4}){7}$/);
  // The app asks for all three: they stand together, each with its own Copy.
  await expect(shown.getByRole("group", { name: "Server" })).toHaveText(`${baseURL!}/dav/`);
  await expect(shown.getByRole("button", { name: "Copy" })).toHaveCount(3);
  const password = (await secret.textContent())!;
  expect(await copied(page, shown.locator('[data-slot="copy-line"]').first())).toBe(password);
  const [post] = await calls(mock, "POST", "/v1/app-passwords");
  expect(post?.body).toEqual({ name: "Test Owlfiles", spaces: null });
  await shown.getByRole("button", { name: "Done" }).click();
  await expect(rows(page).filter({ hasText: "Test Owlfiles" })).toContainText(`…${password.slice(-4)}`);
  // Shown once: the secret is nowhere on the page after the sheet closes, nor after a reload, nor in what the page keeps.
  expect(await page.content()).not.toContain(password);
  await page.reload();
  await expect(rows(page).filter({ hasText: "Test Owlfiles" })).toBeVisible();
  expect(await page.content()).not.toContain(password);
  expect(await page.evaluate(() => JSON.stringify({ ...localStorage, ...sessionStorage }))).not.toContain(password);
});

test("a browser that does not let the page copy says so, and one tap on the text selects all of it", async ({ page, mock, baseURL }) => {
  await openSignedIn(page, mock, "/#/settings/file-apps");
  const box = page.locator('[data-slot="copy-line"]').first();
  await expect(box).toBeVisible();
  await page.evaluate(() => Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText: () => Promise.reject(new DOMException("Not allowed.", "NotAllowedError")) } }));
  await box.getByRole("button", { name: "Copy" }).click();
  await expect(page.getByText("Server address not copied. Select the text and copy it.")).toHaveCount(1);
  // It does not claim that it did.
  await expect(box.getByRole("button", { name: "Copy" })).toBeVisible();
  await box.getByRole("group", { name: "Server" }).click();
  expect(await page.evaluate(() => getSelection()?.toString())).toBe(`${baseURL!}/dav/`);
});

test("revokes an app password after confirming", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/settings/file-apps");
  const row = rows(page).filter({ hasText: "Files app" });
  await row.getByRole("button", { name: "Revoke Files app" }).click();
  await page.getByRole("alertdialog", { name: "Revoke “Files app”?" }).getByRole("button", { name: "Revoke" }).click();
  await expect(row).toBeHidden();
  expect(await calls(mock, "DELETE", "/v1/app-passwords/apw_01m68df0e8wmmej243f9qjr5mt")).toHaveLength(1);
});

test("passkeys: rename; deleting the last one needs force and signs this browser out", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/settings/passkeys");
  const rename = async (from: string, to: string) => {
    await rows(page).filter({ hasText: from }).getByRole("button", { name: `Rename ${from}` }).click();
    const sheet = page.getByRole("dialog", { name: "Rename passkey" });
    await sheet.getByRole("textbox").fill(to);
    await sheet.getByRole("button", { name: "Save" }).click();
    await expect(sheet).toHaveCount(0);
  };
  // The new name stands there at once, and is put back with one line when the hub does not take it.
  await mock.delay(1200, { method: "PATCH" });
  await mock.fail({ method: "PATCH", path: "/v1/passkeys/psk_01m7674jy84czdz9ccgj27e4q9", status: 422, code: "invalid_request", details: { field: "name" }, times: 1 });
  await rename("iPhone", "Kitchen iPhone");
  await expect(rows(page)).toContainText("Kitchen iPhone");
  await expect(page.getByText(/^Not renamed\. /)).toHaveCount(1);
  await expect(rows(page)).not.toContainText("Kitchen");
  await mock.delay(0);
  await rename("iPhone", "Work iPhone");
  const row = rows(page).filter({ hasText: "Work iPhone" });
  await expect(row).toContainText("This browser");
  await row.getByRole("button", { name: "Delete Work iPhone" }).click();
  const question = page.getByRole("alertdialog", { name: "Delete “Work iPhone”?" });
  await expect(question).toContainText("You signed in with this passkey: this browser is signed out.");
  await unlock(page, async () => question.getByRole("button", { name: `Delete with ${await unlockOf(page)}`, exact: true }).click());
  const last = page.getByRole("alertdialog", { name: "This is your last passkey" });
  await expect(last).toContainText("Without one you get back in only from a computer with Lunafold: type lunafold open there.");
  await last.getByRole("button", { name: "Delete my last passkey" }).click();
  await expect(signInButton(page)).toBeVisible();
  const deletes = (await mock.log()).filter((r) => r.method === "DELETE" && r.path.startsWith("/v1/passkeys/"));
  expect(deletes.map((r) => r.query)).toEqual(["?force=0", "?force=1"]);
});

test("signs out another browser with one unlock", async ({ page, mock }) => {
  await mock.signIn(page.context());
  await openSignedIn(page, mock, "/#/settings");
  await expect(page.locator('[data-slot="settings-page"]', { hasText: "Signed-in browsers" })).toContainText("This one and 1 more");
  await page.getByRole("link", { name: "Signed-in browsers" }).click();
  await expect(rows(page)).toHaveCount(2);
  await expect(rows(page).first()).toContainText("This browser");
  await rows(page).nth(1).getByRole("button", { name: /^Sign out / }).click();
  const question = page.getByRole("alertdialog", { name: /^Sign out .+\?$/ });
  await expect(question).toContainText("It gets back in only with a passkey.");
  // The browser's own words for itself, for whoever has two of a kind.
  await expect(question.locator('[data-slot="user-agent"]')).toContainText("Mozilla/5.0");
  await unlock(page, async () => question.getByRole("button", { name: `Sign it out with ${await unlockOf(page)}`, exact: true }).click());
  await expect(rows(page)).toHaveCount(1);
  expect((await mock.log()).filter((r) => r.method === "DELETE" && r.path.startsWith("/v1/web-sessions/"))).toHaveLength(1);
});

test("this browser signs out after the same question from its own row and from Settings", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/settings/browsers");
  const question = page.getByRole("alertdialog", { name: "Sign out?" });
  await rows(page).first().getByRole("button", { name: /^Sign out / }).click();
  await question.getByRole("button", { name: "Cancel" }).click();
  await expect(rows(page)).toHaveCount(1);
  await page.goto("/#/settings");
  await page.getByRole("button", { name: "Sign out" }).click();
  await expect(question).toContainText("You sign in again with your passkey.");
  await question.getByRole("button", { name: "Cancel" }).click();
  expect(await calls(mock, "POST", "/v1/auth/logout")).toHaveLength(0);
  await signOut(page);
  await expect(signInButton(page)).toBeVisible();
  await expect.poll(async () => (await calls(mock, "POST", "/v1/auth/logout")).length).toBe(1);
});

test("a row of a passkey and of a browser says when each came, at every width, and is not cut", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/settings/passkeys");
  for (const [where, list, says] of [["passkeys", "Passkeys", /^Added /], ["browsers", "Signed-in browsers", /^Signed in /]] as const) {
    await page.goto(`/#/settings/${where}`);
    for (const width of [390, 1280]) {
      await page.setViewportSize({ width, height: 844 });
      // The list of this page: right after the address changes, the page before it can still be there.
      const more = page.getByRole("list", { name: list }).locator('[data-slot="list-row"] [data-slot="row-more"]').first();
      await expect(more).toBeVisible();
      // The first letter of a line of its own is drawn as a capital.
      expect(`${where} ${width}: ${await more.innerText()}`).toMatch(new RegExp(says.source.replace("^", `${where} ${width}: `), "i"));
      expect(await more.evaluate((el) => el.scrollWidth <= el.clientWidth + 1 || getComputedStyle(el).display === "inline")).toBe(true);
    }
  }
});

/** The device's prompt from now on: the owner says no after a moment, or the browser does not show it at all. */
async function prompt(page: Page, answer: "no" | "not shown"): Promise<void> {
  await page.evaluate((wait) => {
    const get = async () => {
      await new Promise((resolve) => setTimeout(resolve, wait));
      throw new DOMException("The operation either timed out or was not allowed.", "NotAllowedError");
    };
    Object.defineProperty(navigator.credentials, "get", { value: get, configurable: true });
  }, answer === "no" ? 400 : 0);
}

test("a cancelled unlock does not run the action", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/settings/file-apps");
  await page.getByRole("button", { name: "Create app password" }).click();
  const sheet = page.getByRole("dialog", { name: "New app password" });
  await sheet.getByPlaceholder("iPhone Owlfiles").fill("Never");
  const create = sheet.getByRole("button", { name: "Create" });
  await prompt(page, "no");
  await create.click();
  await expect(create).toHaveAttribute("aria-busy", "true");
  await expect(create).not.toHaveAttribute("aria-busy", "true");
  // His own no is no failure: the sheet is there with what he typed, and nothing is said.
  await expect(sheet.getByPlaceholder("iPhone Owlfiles")).toHaveValue("Never");
  await expect(page.locator('[data-slot="toast"]')).toHaveCount(0);

  // A browser that shows no prompt from here gets a sheet with a button of its own, and a no there counts as well.
  await prompt(page, "not shown");
  await create.click();
  await page.getByRole("dialog", { name: "Confirm it is you" }).getByRole("button", { name: "Cancel" }).click();
  await expect(sheet).toBeVisible();
  expect(await calls(mock, "POST", "/v1/app-passwords")).toHaveLength(0);
  expect((await mock.log()).some((r) => r.path === "/v1/auth/login/verify")).toBe(false);
});

test("passkeys: a setup link for another device needs a step-up and is shown once", async ({ page, mock, baseURL }) => {
  await openSignedIn(page, mock, "/#/settings/passkeys");
  await expect(page.getByRole("main")).toContainText(`Asks for ${await unlockOf(page)}.`);
  await unlock(page, () => page.getByRole("button", { name: "Get a setup link" }).click());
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

test("passkeys: a new one takes the unlock first, then its own prompt", async ({ page, mock, authenticator }) => {
  await openSignedIn(page, mock, "/#/settings/passkeys");
  await page.getByRole("button", { name: "Add a passkey" }).click();
  const sheet = page.getByRole("dialog", { name: "Add a passkey" });
  await unlock(page, async () => sheet.getByRole("button", { name: `Confirm with ${await unlockOf(page)}`, exact: true }).click());
  await sheet.getByLabel("Name").fill("Desk key");
  // The device that signs in here has a passkey already, and a device makes no second one: its own words say so.
  await sheet.getByRole("button", { name: "Create passkey" }).click();
  await expect.poll(async () => (await calls(mock, "POST", "/v1/auth/register/options")).length).toBeGreaterThanOrEqual(1);
  expect((await authenticator.calls()).get).toBe(1);
});

test("what changed on the account of late stands under Signed-in browsers, in words", async ({ page, mock }) => {
  await mock.warnings(["security_event"]);
  await openSignedIn(page, mock, "/#/settings/browsers");
  await expect(page.locator('[data-slot="recent-changes"]')).toContainText("A passkey was added: iPhone");
  await expect(page.getByText("security_event")).toHaveCount(0);
});

test("a list that does not come says so with a way to ask again, and Settings opens all the same", async ({ page, mock }) => {
  let down = true;
  await page.route("**/v1/passkeys", (route) => (down ? route.fulfill({ status: 503, json: { error: { code: "unavailable", message: "down", retryable: false, details: {} } } }) : route.continue()));
  await openSignedIn(page, mock, "/#/settings");
  const row = page.locator('[data-slot="settings-page"]', { hasText: "Passkeys" });
  // The row says what its page is for, in the place of what is in it.
  await expect(row).toContainText("Your face, your fingerprint or your screen lock");
  await row.getByRole("link").click();
  const failed = page.getByRole("alert").filter({ has: page.getByRole("button", { name: "Try again" }) });
  await expect(failed).toBeVisible();
  await expect(page.getByRole("button", { name: "Add a passkey" })).toBeVisible();
  down = false;
  await failed.getByRole("button", { name: "Try again" }).click();
  await expect(rows(page)).toHaveCount(1);
  await expect(failed).toHaveCount(0);
});

test.describe(() => {
  test.use({ viewport: PHONE });

  onBothSides(() => {
    for (const screen of SETTINGS_SCREENS) {
      test(`phone: ${screen.title} in the new look, readable and reachable by keyboard`, async ({ page, mock, browserName }) => {
        await settingsScreen(page, mock, screen, browserName);
      });
    }

    test("phone: what stands in for Settings and its pages has their shape, and they fade in", async ({ page, mock, browserName }) => {
      test.slow();
      await waitsInItsShape(page, mock, SETTINGS_ON_THEIR_WAY(mock.ourSessions), browserName);
    });
  });

  test("phone: a list that the hub is slow with says so where it moves nothing", async ({ page, mock }) => {
    await theSlowLineMovesNothing(page, mock);
  });

  test("phone: a browser that is signed out leaves the list at once, and what stands under it is seen to come up", async ({ page, mock }) => {
    await aRowGoes(page, mock);
  });

  test("phone: the sheets under Settings are readable, reachable by keyboard and give the focus back", async ({ page, mock, browserName }) => {
    await settingsSheets(page, mock, browserName);
  });

  test("phone: the main actions of Passkeys and File apps say their words, as wide as the column", async ({ page, mock }) => {
    await mainActions(page, mock);
  });

  test("phone: the keyboard goes into a page of Settings and back to the row it used", async ({ page, mock }) => {
    await backToTheRow(page, mock);
  });

  test("phone: an empty list under Settings says what will come there, and then has it", async ({ page, mock }) => {
    await emptyListSaysSo(page, mock);
  });
});

test.describe("in English", () => {
  test.use({ viewport: PHONE, locale: "en-US" });

  test("phone: a date under Settings has no seconds, and its time stays on one line with its AM or PM", async ({ page, mock }) => {
    await datesKeepTheirTime(page, mock);
  });
});
