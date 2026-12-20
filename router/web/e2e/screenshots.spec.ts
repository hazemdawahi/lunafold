import { join } from "node:path";
import type { Page } from "@playwright/test";
import { NS, S_ELICIT, S_LAPTOP, S_MAIN } from "./mock/ids.ts";
import { expect, openSignedIn, test } from "./fixtures.ts";

// Phone-size screenshots of the main screens, light and dark, saved to router/web/screenshots/ (iPhone 15 viewport,
// WebKit). They are documentation, not visual assertions.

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
    await expect(page.getByRole("button", { name: "Sign in with passkey" })).toBeVisible();
    await shot(page, `${scheme}-01-sign-in`);

    await openSignedIn(page, mock);
    await expect(page.locator('[data-slot="session-row"]').first()).toBeVisible();
    await shot(page, `${scheme}-02-sessions`);

    await page.goto(`/#/s/${S_MAIN}`);
    await expect(page.getByRole("region", { name: "Permission request" })).toBeVisible();
    await page.getByRole("region", { name: "Permission request" }).scrollIntoViewIfNeeded();
    await shot(page, `${scheme}-03-chat-permission`);

    await page.goto(`/#/s/${S_ELICIT}`);
    await expect(page.getByRole("region", { name: "Question from the agent" })).toBeVisible();
    await shot(page, `${scheme}-04-chat-question`);

    await page.goto(`/#/s/${S_LAPTOP}`);
    await page.getByRole("region", { name: "Permission request" }).getByRole("button", { name: "Allow", exact: true }).click();
    await expect(page.getByRole("dialog", { name: "Confirm it is you" })).toBeVisible();
    await shot(page, `${scheme}-05-step-up`);
    await page.getByRole("dialog", { name: "Confirm it is you" }).getByRole("button", { name: "Cancel" }).click();

    await page.goto("/#/status");
    await expect(page.getByRole("region", { name: "Cloud machine" })).toContainText("Running");
    await shot(page, `${scheme}-06-status`);

    await page.goto(`/#/files/${NS}?path=docs`);
    await expect(page.locator('a[data-slot="file-row"]', { hasText: "hello.txt" })).toBeVisible();
    await shot(page, `${scheme}-07-files`);

    await page.goto(`/#/file/${NS}?path=docs%2Fbudget.xlsx`);
    await expect(page.locator('[data-slot="sheet-table"]')).toContainText("Machine");
    await shot(page, `${scheme}-08-spreadsheet`);

    await page.goto(`/#/edit/${NS}?path=docs%2Fplan.md`);
    await expect(page.locator(".cm-content")).toContainText("Ship the web page");
    await shot(page, `${scheme}-09-editor`);

    await page.goto("/#/more/app-passwords");
    await expect(page.getByRole("heading", { name: "Connect a file app" })).toBeVisible();
    await shot(page, `${scheme}-10-app-passwords`);

    await page.goto("/#/more");
    await expect(page.getByRole("button", { name: "Sign out" })).toBeVisible();
    await shot(page, `${scheme}-11-more`);
  });
}
