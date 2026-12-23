import { devices } from "@playwright/test";
import { expect, openSignedIn, test } from "./fixtures.ts";
import { settled, shot, SHOTS_DIR } from "./kit-cases.ts";
import { S_DEMO } from "./mock/ids.ts";
import { aNoChangesNothing, appliesWhenItCan, card, cardByKeyboard, chat, fiveModes, newSessionAsksOnce, oneYesThenOneTap, pick, picker, settingsRow } from "./owner-yes-cases.ts";

// The five permission modes and the owner's yes at laptop size, 1440x900. The Playwright project "chromium-laptop" runs
// this file; owner-yes.spec.ts has the phone and the cases that do not depend on the size.

test("laptop: the picker has five modes, by the names every screen uses", async ({ page, mock }) => {
  await fiveModes(page, mock);
});

test("laptop: Bypass permissions asks with one card, and a no changes nothing", async ({ page, mock }) => {
  await aNoChangesNothing(page, mock);
});

test("laptop: after the one yes both modes are one tap, and the chip of Bypass permissions is gold", async ({ page, mock, authenticator }) => {
  await oneYesThenOneTap(page, mock, authenticator);
});

test("laptop: the card works with the keyboard alone and gives the focus back to the picker", async ({ page, mock, browserName }) => {
  await cardByKeyboard(page, mock, browserName);
});

test("laptop: New session in Auto mode asks with the same card; a no gives the form back", async ({ page, mock }) => {
  await newSessionAsksOnce(page, mock);
});

test("laptop: the settings save the default at once, and take the yes back with one tap (D-373)", async ({ page, mock }) => {
  await settingsRow(page, mock);
});

test("laptop: a pick that the agent was not opened for says when it applies (D-375)", async ({ page, mock }) => {
  await appliesWhenItCan(page, mock);
});

test.describe("pictures of the modes and the one card", () => {
  // `LF_SHOTS_DIR=<dir> npx playwright test e2e/owner-yes.laptop.spec.ts -g pictures` writes them at 390 and 1440 px, dark and
  // light, as an iPhone and a Mac would show them: each names its own unlock.
  test("the menu, both cards, the gold chip, New session and the settings", async ({ browser, mock, baseURL }) => {
    test.skip(SHOTS_DIR === "", "LF_SHOTS_DIR=<dir> writes them");
    test.setTimeout(240_000);
    for (const size of [{ width: 390, height: 844 }, { width: 1440, height: 900 }]) {
      for (const scheme of ["dark", "light"] as const) {
        const name = (scene: string) => `${scene}-${size.width}-${scheme}`;
        await mock.reset();
        await mock.demo();
        const { userAgent } = devices[size.width === 390 ? "iPhone 15" : "Desktop Safari"]!;
        const context = await browser.newContext({ viewport: size, deviceScaleFactor: 2, colorScheme: scheme, baseURL: baseURL!, serviceWorkers: "block", userAgent });
        const page = await context.newPage();
        await openSignedIn(page, mock, chat(S_DEMO));
        await picker(page).click();
        await settled(page.getByRole("menu"));
        await shot(page, name("mode-menu"));
        await page.keyboard.press("Escape");
        await expect(page.getByRole("menu")).toHaveCount(0);
        for (const [scene, mode] of [["card-auto", "Auto mode"], ["card-bypass", "Bypass permissions"]] as const) {
          await pick(page, mode);
          await settled(card(page, mode));
          await shot(page, name(scene));
          await page.keyboard.press("Escape");
          await expect(card(page, mode)).toHaveCount(0);
        }
        // A session on a laptop with no yes: the menu says what Accept edits asks for there.
        await mock.patchSession(S_DEMO, { where: "laptop" });
        await picker(page).click();
        await settled(page.getByRole("menu"));
        await shot(page, name("mode-menu-laptop-session"));
        await page.keyboard.press("Escape");
        await expect(page.getByRole("menu")).toHaveCount(0);
        await mock.patchSession(S_DEMO, { where: "cloud" });
        // The yes stands: one tap, the open question is cut, and the chip is gold.
        await mock.ownerYes();
        await pick(page, "Bypass permissions");
        await expect(picker(page)).toHaveAccessibleName("Mode: Bypass permissions. Change mode");
        await expect(page.getByText("Picked up where I left off", { exact: false })).toBeVisible();
        await expect(page.locator('[data-slot="chat"]')).toContainText("the files are as I left them.");
        await shot(page, name("bypass-on"));
        await picker(page).click();
        await settled(page.getByRole("menu"));
        await shot(page, name("bypass-on-menu"));
        await page.keyboard.press("Escape");
        await page.goto("/#/sessions");
        await page.getByRole("button", { name: "New session" }).click();
        const form = page.getByRole("dialog", { name: "New session" });
        await form.getByLabel("Permission mode").selectOption("bypassPermissions");
        await settled(form);
        await shot(page, name("new-session"));
        await page.keyboard.press("Escape");
        await page.goto("/#/more/settings");
        await page.getByLabel("New sessions start in").selectOption("bypassPermissions");
        await expect(page.getByRole("button", { name: "Turn off" })).toBeVisible();
        await shot(page, name("settings"));
        await context.close();
      }
    }
    // Signed in with another passkey than the oldest: the card names the one it needs.
    await mock.reset();
    await mock.olderPasskey("Work phone");
    await mock.demo();
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, deviceScaleFactor: 2, colorScheme: "light", baseURL: baseURL!, serviceWorkers: "block", userAgent: devices["Desktop Safari"].userAgent });
    const page = await context.newPage();
    await openSignedIn(page, mock, chat(S_DEMO));
    await pick(page, "Bypass permissions");
    await expect(card(page)).toContainText("Work phone");
    await settled(card(page));
    await shot(page, "card-other-device-1440-light");
    await context.close();
  });
});
