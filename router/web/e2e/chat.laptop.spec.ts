import { expect, openSignedIn, test } from "./fixtures.ts";
import { S_DEMO, S_ELICIT, S_LAPTOP, S_LONG, S_MAIN } from "./mock/ids.ts";
import { modeMenuMarksTheChoice, modeOnItsMachine, newSessionDialog, oneGlowInTheChat, questionCard, sessionMenu, sessionsOverview } from "./chat-cases.ts";
import { settled, shot, SHOTS_DIR } from "./kit-cases.ts";

// The rest of the chat at laptop and tablet size: the Sessions screen beside the sidebar, the question card, the
// session menu, the new-session dialog and the questions a session asks before it moves or is deleted. The Playwright
// project "chromium-laptop" runs this file; chat.spec.ts has the phone.

test("laptop: the Sessions screen is the overview beside the sidebar: what needs an answer, and where each session runs", async ({ page, mock, browserName }) => {
  await sessionsOverview(page, mock, "column", browserName);
});

test("laptop: the question card is the permission card's sibling, with the app's fields and a row of buttons", async ({ page, mock, browserName }) => {
  await questionCard(page, mock, "laptop", browserName);
});

test("laptop: the session menu says what each action does; Rename is a step of the same dialog", async ({ page, mock, browserName }) => {
  await sessionMenu(page, mock, "laptop", browserName);
});

test("laptop: the new-session dialog has the app's fields, and the wait for the session is the same dialog", async ({ page, mock }) => {
  await newSessionDialog(page, mock, "laptop");
});

test("laptop: the mode picker names the mode, changes it on the session's machine, and keeps it when the device refuses", async ({ page, mock, browserName }) => {
  await modeOnItsMachine(page, mock, "laptop", browserName);
});

test("laptop: the mode menu marks the chosen mode with a violet check and a fill of its own, in both themes", async ({ page, mock }) => {
  await modeMenuMarksTheChoice(page, mock);
});

test("laptop: one glow in the chat: none under the owner's words; the permission's input is a box of its own", async ({ page, mock }) => {
  await oneGlowInTheChat(page, mock);
});

test.describe("tablet", () => {
  test.use({ viewport: { width: 820, height: 1180 } });

  test("the Sessions screen is the table beside the strip of icons, with the last activity under each title", async ({ page, mock, browserName }) => {
    await sessionsOverview(page, mock, "under the title", browserName);
  });

  test("the question card keeps its fields to a readable width", async ({ page, mock, browserName }) => {
    await questionCard(page, mock, "tablet", browserName);
  });

  test("the session menu is a dialog in the middle", async ({ page, mock, browserName }) => {
    await sessionMenu(page, mock, "tablet", browserName);
  });

  test("the new-session dialog opens from the strip of icons", async ({ page, mock }) => {
    await newSessionDialog(page, mock, "tablet");
  });

  test("the mode picker's menu fits beside the header", async ({ page, mock, browserName }) => {
    await modeOnItsMachine(page, mock, "tablet", browserName);
  });
});

test.describe("a narrow laptop window", () => {
  test.use({ viewport: { width: 1100, height: 800 } });

  // With the sidebar open the list is narrower than a tablet's: what it shows follows its own width, not the window's.
  test("the Sessions screen beside the open sidebar is the table without the column of the last activity", async ({ page, mock, browserName }) => {
    await sessionsOverview(page, mock, "under the title", browserName);
  });
});

test.describe("pictures of the chat's redone parts", () => {
  test.use({ deviceScaleFactor: 2 });

  // `LF_SHOTS_DIR=<dir> npx playwright test chat.laptop -g pictures` writes them: every part at 390, 820 and 1440 px,
  // dark and light.
  test("the Sessions screen, the question card, the session menu, the new-session dialog and the confirm dialogs", async ({ page, mock }) => {
    test.skip(SHOTS_DIR === "", "LF_SHOTS_DIR=<dir> writes them");
    test.setTimeout(420_000);
    const sizes = [
      { width: 390, height: 844 },
      { width: 820, height: 1180 },
      { width: 1440, height: 900 },
    ];
    for (const size of sizes) {
      for (const scheme of ["dark", "light"] as const) {
        const name = (scene: string) => `${scene}-${size.width}-${scheme}`;
        await mock.reset();
        await page.context().clearCookies();
        await page.setViewportSize(size);
        await page.emulateMedia({ colorScheme: scheme });
        await mock.demo();

        await openSignedIn(page, mock);
        await expect(page.locator('[data-slot="session-row"]').first()).toBeVisible();
        await shot(page, name("sessions"));

        await page.goto(`/#/s/${S_ELICIT}`);
        const question = page.getByRole("region", { name: "Question from the agent" });
        await expect(question).toBeVisible();
        await shot(page, name("question"));
        await question.getByLabel("Tag").fill("v");
        await question.getByRole("button", { name: "Submit" }).click();
        await expect(question.getByRole("alert").first()).toBeVisible();
        await shot(page, name("question-error"));
        await question.getByLabel("Branch").selectOption("release/0.1");
        await question.getByLabel("Tag").fill("v0.1.0");
        await question.getByRole("button", { name: "Submit" }).click();
        await expect(question.getByRole("button")).toHaveCount(0);
        await shot(page, name("question-answered"));

        await page.goto(`/#/s/${S_DEMO}`);
        await expect(page.getByRole("region", { name: "Permission request" })).toBeVisible();
        await page.getByRole("button", { name: "Session actions" }).click();
        const menu = page.getByRole("dialog", { name: "Session" });
        await settled(menu);
        await shot(page, name("menu"));
        await menu.getByRole("button", { name: "Delete forever" }).click();
        await settled(page.getByRole("alertdialog", { name: "Delete this session for good?" }));
        await shot(page, name("confirm-delete"));
        await page.keyboard.press("Escape");
        await menu.getByRole("button", { name: "Rename" }).click();
        await menu.getByLabel("Title").fill("Rate limits for the public API");
        await shot(page, name("menu-rename"));
        await page.keyboard.press("Escape");
        await expect(menu).toHaveCount(0);
        await page.locator('[data-slot="session-banner"]').getByRole("button", { name: "Switch to laptop" }).click();
        await settled(page.getByRole("alertdialog", { name: "Switch to your laptop?" }));
        await shot(page, name("choose-switch"));
        await page.keyboard.press("Escape");

        // The mode picker: its menu, and a pick the session's device refuses.
        const picker = page.locator('[data-slot="mode-picker"]');
        await picker.click();
        await settled(page.getByRole("menu"));
        await shot(page, name("mode-menu"));
        await page.keyboard.press("Escape");
        // A tap while the closing menu still fades out is the menu's own outside tap: wait until it is gone.
        await expect(page.getByRole("menu")).toHaveCount(0);
        await mock.patchSession(S_DEMO, { mockRefuseAgentMode: 'The agent went to the mode "acceptEdits", not "plan".' });
        await picker.click();
        await settled(page.getByRole("menu"));
        await page.getByRole("menu").getByRole("menuitemradio", { name: /^Plan only/ }).click();
        await expect(page.locator('[data-slot="chat-notice"]').filter({ hasText: "Mode not changed" })).toBeVisible();
        await expect(page.locator('[data-slot="toast"]').filter({ hasText: "Mode not changed." })).toBeVisible();
        await shot(page, name("mode-refused"));
        await expect(page.locator('[data-slot="toast"]')).toHaveCount(0, { timeout: 10_000 });
        // A pick no device holds the session for: chosen now, applied with the next message.
        await mock.patchSession(S_LONG, { canSetAgentMode: true });
        await page.goto(`/#/s/${S_LONG}`);
        await picker.click();
        await settled(page.getByRole("menu"));
        await page.getByRole("menu").getByRole("menuitemradio", { name: /^Plan only/ }).click();
        await expect(page.getByRole("menu")).toHaveCount(0);
        await expect(picker).toHaveAccessibleName("Mode: Plan only, applies with the next message. Change mode");
        await picker.click();
        await settled(page.getByRole("menu"));
        await shot(page, name("mode-next-message"));
        await page.keyboard.press("Escape");
        await expect(page.locator('[data-slot="toast"]')).toHaveCount(0, { timeout: 10_000 });

        await page.goto("/#/sessions");
        await page.getByRole("button", { name: "New session" }).click();
        const form = page.getByRole("dialog", { name: "New session" });
        await form.getByLabel("Folder").fill("shop/gateway");
        await form.getByLabel("Agent permissions").selectOption("acceptEdits");
        await form.getByLabel("First prompt").fill("Add rate limiting to the public API: 60 requests a minute for each key.");
        await settled(form);
        await shot(page, name("new-session"));
        // The request is answered here and never reaches the mock router, so no session comes of it; its polls wait.
        await page.route("**/v1/sessions", async (route) => {
          if (route.request().method() !== "POST") return route.continue();
          await route.fulfill({ status: 202, json: { requestId: "req_01mdem0000000000000000001a", state: "pending", pausedReason: null, sessionId: null, error: null, createdAt: Date.now(), updatedAt: Date.now() } });
        });
        await page.route("**/v1/session-requests/*", () => undefined);
        await form.getByRole("button", { name: "Start session" }).click();
        await expect(page.getByRole("dialog", { name: "Starting a session" })).toBeVisible();
        await shot(page, name("new-session-starting"));
        await page.unroute("**/v1/session-requests/*");
        await page.unroute("**/v1/sessions");
        await page.keyboard.press("Escape");

        // The quiet overview, and the archived sessions.
        for (const id of [S_DEMO, S_ELICIT, S_MAIN, S_LAPTOP]) await mock.patchSession(id, { state: "idle", currentTurn: null, permissions: [], elicitations: [] });
        await mock.patchSession(S_LONG, { archived: true });
        await expect(page.locator('[data-slot="session-row"]')).toHaveCount(6);
        await shot(page, name("sessions-quiet"));
        await page.getByRole("group", { name: "Which sessions" }).getByRole("button", { name: "Archived" }).click();
        await expect(page.locator('[data-slot="session-row"]')).toHaveCount(1);
        await shot(page, name("sessions-archived"));
      }
    }
  });
});
