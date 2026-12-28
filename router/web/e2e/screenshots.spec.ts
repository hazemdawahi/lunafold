import { join } from "node:path";
import type { Page } from "@playwright/test";
import { NS, S_ELICIT } from "./mock/ids.ts";
import { PICTURE } from "./mock/picture.ts";
import { expect, leaveApp, openSignedIn, signInButton, test } from "./fixtures.ts";
import { choose, openRoom } from "./new-session-cases.ts";

test.use({ ourSessions: true });

// Phone-size screenshots of the main screens, light and dark, saved to router/web/screenshots/ (iPhone 15 viewport,
// WebKit). They are documentation, not visual assertions. The first ones show the sample workspace of every public
// picture (mock/picture.ts), the others what only the seed has: a form, files of every kind, the hub's own page.

const DIR = join(import.meta.dirname, "..", "screenshots");

async function shot(page: Page, name: string): Promise<void> {
  // Let transitions and fonts settle.
  await page.waitForTimeout(250);
  await page.screenshot({ path: join(DIR, `${name}.png`), scale: "css", animations: "disabled" });
}

for (const scheme of ["light", "dark"] as const) {
  test(`main screens (${scheme})`, async ({ page, mock, browserName }) => {
    test.skip(browserName !== "webkit", "screenshots come from the iPhone (WebKit) project");
    test.setTimeout(60_000);
    await page.emulateMedia({ colorScheme: scheme });

    await page.goto("/");
    await expect(signInButton(page)).toBeVisible();
    await shot(page, `${scheme}-01-sign-in`);

    await mock.picture("ask");
    await openSignedIn(page, mock);
    await expect(page.locator('[data-slot="need-card"]').first()).toBeVisible();
    await shot(page, `${scheme}-02-home`);

    await page.goto(`/#/s/${PICTURE.page}`);
    await expect(page.getByRole("region", { name: "Permission request" })).toBeVisible();
    await page.getByRole("region", { name: "Permission request" }).scrollIntoViewIfNeeded();
    await shot(page, `${scheme}-03-chat-permission`);

    await page.goto("/#/machines");
    await expect(page.getByRole("region", { name: "gpu-box", exact: true })).toBeVisible();
    await shot(page, `${scheme}-06-machines`);

    await page.goto("/#/projects");
    await expect(page.locator('[data-slot="project-row"]').first()).toBeVisible();
    await shot(page, `${scheme}-12-projects`);

    await openRoom(page);
    await choose(page, "Project", "demo");
    await choose(page, "Model", "Opus 5.6");
    await shot(page, `${scheme}-13-new-session`);

    await leaveApp(page);
    await mock.reset();
    await openSignedIn(page, mock, `/#/s/${S_ELICIT}`);
    await expect(page.getByRole("region", { name: "Question from the agent" })).toBeVisible();
    await shot(page, `${scheme}-04-chat-question`);

    // A button whose only job is the unlock asks the device in its own tap. The sheet comes where the hub wants the
    // unlock in the middle of an action: here the page takes its last one for fresh, and the hub does not.
    await leaveApp(page);
    await openSignedIn(page, mock, "/#/machines/hub", { stepUp: true });
    await mock.staleStepUp();
    await page.getByLabel("Keep file history").fill("45");
    await page.getByRole("button", { name: "Save" }).click();
    await expect(page.getByRole("dialog", { name: "Confirm it is you" })).toBeVisible();
    await shot(page, `${scheme}-05-step-up`);
    await page.getByRole("dialog", { name: "Confirm it is you" }).getByRole("button", { name: "Cancel" }).click();

    await page.goto(`/#/files/${NS}?path=docs`);
    await expect(page.locator('a[data-slot="file-row"]', { hasText: "hello.txt" })).toBeVisible();
    await shot(page, `${scheme}-07-files`);

    await page.goto(`/#/file/${NS}?path=docs%2Fbudget.xlsx`);
    await expect(page.locator('[data-slot="sheet-table"]')).toContainText("Machine");
    await shot(page, `${scheme}-08-spreadsheet`);

    await page.goto(`/#/edit/${NS}?path=docs%2Fplan.md`);
    await expect(page.locator(".cm-content")).toContainText("Ship the web page");
    await shot(page, `${scheme}-09-editor`);

    await page.goto("/#/settings/file-apps");
    await expect(page.getByRole("heading", { name: "Connect a file app" })).toBeVisible();
    await shot(page, `${scheme}-10-file-apps`);

    await page.goto("/#/settings");
    await expect(page.getByRole("button", { name: "Sign out" })).toBeVisible();
    await shot(page, `${scheme}-11-settings`);
  });
}
