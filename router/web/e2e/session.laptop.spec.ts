import { expect, leaveApp, openSignedIn, test } from "./fixtures.ts";
import { claudeAsksOnce, claudeAsksSeveral, claudeShowsItsPlan, quickQuestion, theRestOpensInPlace, whatARealAgentDid, whatOpensIsSeen } from "./agent-cases.ts";
import { settled, shot, SHOTS_DIR } from "./kit-cases.ts";
import { SCENE } from "./mock/home.ts";
import { S_DEMO, S_ELICIT, S_LONG } from "./mock/ids.ts";
import {
  aPromptAfterAPause,
  aPromptShowsAtOnce,
  box,
  chatContent,
  commandsAndFiles,
  copiesCode,
  modeList,
  modeListMarksTheChoice,
  modeOnItsMachine,
  modePicker,
  movesWithOneTap,
  namesStandWhole,
  onePanelAsks,
  photosAndFiles,
  picker,
  pickMode,
  pngOf,
  questionCard,
  queuedPrompts,
  send,
  sessionMenu,
  streamedReply,
  theReplyNeverJumps,
  theReplyStaysAboveWhatWaited,
  twoTapsOnSend,
  workingStates,
} from "./session-cases.ts";
import { chat, messages, permission } from "./shell-cases.ts";

test.use({ ourSessions: true });

// A session at laptop size, 1440x900, and on a tablet: its messages, the question card, the session menu, the mode
// picker, the prompt box with a keyboard and a mouse, and the questions a session asks before it is deleted. The
// Playwright project "chromium-laptop" runs this file; session.spec.ts has the phone.

test("laptop: the chat shows Markdown messages, steps, the permission card and the working line", async ({ page, mock }) => {
  await chatContent(page, mock);
  // One column of at most 760 px: the title stands at its left edge, the prompt box is as wide as it.
  const column = (await messages(page).boundingBox())!;
  expect(Math.round(column.width)).toBe(760);
  expect(Math.round((await page.locator('[data-slot="screen-header"] h1').boundingBox())!.x)).toBe(Math.round(column.x));
  const foot = (await page.locator('[data-slot="composer"]').boundingBox())!;
  expect([Math.round(foot.x), Math.round(foot.width)]).toEqual([Math.round(column.x), 760]);
  await expect(page.locator('[data-slot="session-bar"]')).toHaveText(/Agent\s*Claude\s*Machine\s*cloud\s*Model\s*Opus\s5\.6$/);
});

test("laptop: agent, machine and model stand whole in the bar, the longest names too", async ({ page, mock }) => {
  await namesStandWhole(page, mock, [768, 820, 1024, 1440]);
});

test("laptop: what a real agent did reads as steps: a change, what it read, a command and its plan", async ({ page, mock }) => {
  await whatARealAgentDid(page, mock);
});

test("laptop: a question of Claude's has its choices with what they mean, and a field for one's own words", async ({ page, mock, browserName }) => {
  await claudeAsksOnce(page, mock, browserName);
});

test("laptop: several questions are answered together", async ({ page, mock }) => {
  await claudeAsksSeveral(page, mock);
});

test("laptop: the end of Plan mode shows the plan, and keeps it", async ({ page, mock }) => {
  await claudeShowsItsPlan(page, mock);
});

test("laptop: what comes out of an opened line comes into sight", async ({ page, mock }) => {
  await whatOpensIsSeen(page, mock);
});

test("laptop: the rest of a long answer opens in place", async ({ page, mock }) => {
  await theRestOpensInPlace(page, mock);
});

test("laptop: a reply shows while it is written", async ({ page, mock }) => {
  await streamedReply(page, mock);
});

test("laptop: a reply never jumps, from its first piece to the end of its turn", async ({ page, mock }) => {
  await theReplyNeverJumps(page, mock);
});

test("laptop: the working line says what Claude is doing now", async ({ page, mock }) => {
  await workingStates(page, mock);
});

test("laptop: a prompt after a pause stays where it was sent while its machine starts the agent, and nothing is said to move", async ({ page, mock }) => {
  await aPromptAfterAPause(page, mock);
});

test("laptop: Enter sends, Shift+Enter is a new line, and the message is there at once", async ({ page, mock }) => {
  await aPromptShowsAtOnce(page, mock);
  await box(page).click();
  await page.keyboard.type("one");
  await page.keyboard.press("Shift+Enter");
  await page.keyboard.type("two");
  await expect(box(page)).toHaveValue("one\ntwo");
  await page.keyboard.press("Enter");
  await expect(box(page)).toHaveValue("");
  await expect(messages(page).locator('[data-slot="msg-user"]').last()).toHaveText("one\ntwo");
  // The words that go on keep the focus, so the next message can be typed.
  await expect(box(page)).toBeFocused();
});

test("laptop: a reply stays above the message that waited behind it, also before its record is there", async ({ page, mock }) => {
  await theReplyStaysAboveWhatWaited(page, mock);
});

test("laptop: queued prompts go now, come back into the box, or go away", async ({ page, mock }) => {
  await queuedPrompts(page, mock);
});

test("laptop: a double click on Send is one prompt, and does not stop the reply", async ({ page, mock }) => {
  await twoTapsOnSend(page, mock);
});

test("laptop: / lists the agent's commands and @ the session's files", async ({ page, mock }) => {
  await commandsAndFiles(page, mock);
});

test("laptop: photos and files go with a prompt, and the message shows them", async ({ page, mock }) => {
  test.slow(); // the page makes a large photo smaller: seconds of work for a busy processor
  await photosAndFiles(page, mock);
});

test("laptop: files that are dropped on the session go with the next message; text that is dropped does not", async ({ page, mock }) => {
  await mock.home("busy");
  await openSignedIn(page, mock, chat(SCENE.checkout));
  await expect(page.getByText("The checkout has three steps")).toBeVisible();
  const png = [...(await pngOf(page, 40, 30))];
  const drag = (type: string, files: boolean) =>
    page.locator('[data-slot="chat-scroll"]').evaluate(
      (el, [kind, bytes]) => {
        const data = new DataTransfer();
        if (bytes) data.items.add(new File([new Uint8Array(bytes as number[])], "plan.png", { type: "image/png" }));
        else data.setData("text/plain", "words");
        el.dispatchEvent(new DragEvent(kind as string, { dataTransfer: data, bubbles: true, cancelable: true }));
      },
      [type, files ? png : null] as const,
    );
  await drag("dragenter", false);
  await expect(page.getByText("Drop it to send it along")).toHaveCount(0);
  await drag("dragenter", true);
  await expect(page.getByText("Drop it to send it along")).toBeVisible();
  await drag("drop", true);
  await expect(page.getByText("Drop it to send it along")).toHaveCount(0);
  await expect(page.locator('[data-slot="attached"][data-state="ready"]')).toHaveCount(1);
  await expect(send(page)).toBeEnabled();
});

test("laptop: code is copied as it is", async ({ page, mock }) => {
  await copiesCode(page, mock);
});

test("laptop: a busy session moves with one tap on another machine, when its reply ends", async ({ page, mock }) => {
  await movesWithOneTap(page, mock);
});

test("laptop: how full the context is stands beside the mode, and says more on a click", async ({ page, mock }) => {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(permission(page)).toBeVisible();
  const ring = page.getByRole("button", { name: "Context: 48% used" });
  // With its number: a ring alone looks like something that loads.
  await expect(ring).toHaveText("48%");
  await ring.click();
  const facts = page.locator('[data-slot="context-facts"]');
  await expect(facts).toContainText("48% of the context window is used");
  await expect(facts).toContainText("96,400 of 200,000 tokens");
  await page.keyboard.press("Escape");
  await expect(facts).toHaveCount(0);
});

test("laptop: the mode picker changes the mode of an open session, only where the router offers it", async ({ page, mock }) => {
  await modePicker(page, mock);
});

test("laptop: the question card is the permission card's sibling, with the app's fields and a row of buttons", async ({ page, mock, browserName }) => {
  await questionCard(page, mock, "laptop", browserName);
});

test("laptop: a question that a few buttons answer whole has them as buttons", async ({ page, mock }) => {
  await quickQuestion(page, mock);
});

test("laptop: the session menu is a panel at its dots and says what each action does; Rename opens in its place", async ({ page, mock, browserName }) => {
  await sessionMenu(page, mock, "laptop", browserName);
});

test("laptop: the mode picker names the mode, changes it on the session's machine, and keeps it when the device refuses", async ({ page, mock, browserName }) => {
  await modeOnItsMachine(page, mock, browserName);
});

test("laptop: the list of the modes marks the chosen one with the gold disc, in both themes", async ({ page, mock }) => {
  await modeListMarksTheChoice(page, mock);
});

test("laptop: one panel asks in the chat, the command on it is a box of its own, and everything reads in both themes", async ({ page, mock }) => {
  await onePanelAsks(page, mock);
});

test.describe("tablet", () => {
  test.use({ viewport: { width: 820, height: 1180 } });

  test("the question card keeps its fields to a readable width", async ({ page, mock, browserName }) => {
    await questionCard(page, mock, "tablet", browserName);
  });

  test("the session menu is a panel at its dots", async ({ page, mock, browserName }) => {
    await sessionMenu(page, mock, "tablet", browserName);
  });

  test("the mode picker's menu fits in the window", async ({ page, mock, browserName }) => {
    await modeOnItsMachine(page, mock, browserName);
  });
});

test.describe("pictures of a session's parts", () => {
  test.use({ deviceScaleFactor: 2 });

  // `LF_SHOTS_DIR=<dir> npx playwright test session.laptop -g pictures` writes them: every part at 390, 820 and
  // 1440 px, dark and light. home.laptop.spec.ts has Home and the new-session dialog.
  test("the question card, the session menu, the mode picker and the confirm dialogs", async ({ page, mock }) => {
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
        // Each round is a first start: nothing is kept from the one before it.
        await leaveApp(page);
        await mock.reset();
        await page.context().clearCookies();
        await page.evaluate(() => localStorage.clear());
        await page.setViewportSize(size);
        await page.emulateMedia({ colorScheme: scheme });
        await mock.demo();

        await openSignedIn(page, mock, `/#/s/${S_ELICIT}`);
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
        // Under the question a phone still has its sheet; a laptop's menu went with the click.
        await page.keyboard.press("Escape");
        await page.keyboard.press("Escape");
        await expect(menu).toHaveCount(0);
        await page.getByRole("button", { name: "Session actions" }).click();
        await menu.getByRole("button", { name: "Rename" }).click();
        await menu.getByLabel("Title").fill("Rate limits for the public API");
        await shot(page, name("menu-rename"));
        await page.keyboard.press("Escape");
        await expect(menu).toHaveCount(0);
        await page.locator('[data-slot="session-bar"]').getByRole("button", { name: /^Machine/ }).click();
        await expect(page.locator('[data-slot="machine-option"]').first()).toBeVisible();
        await shot(page, name("machines-of-a-session"));
        await page.keyboard.press("Escape");

        // The mode picker: its list, and a pick the session's device refuses.
        await picker(page).click();
        await settled(modeList(page));
        await shot(page, name("mode-menu"));
        await page.keyboard.press("Escape");
        await mock.patchSession(S_DEMO, { mockRefuseAgentMode: 'The agent went to the mode "acceptEdits", not "plan".' });
        await pickMode(page, "Plan");
        await expect(page.locator('[data-slot="chat-notice"]').filter({ hasText: "Mode not changed" })).toBeVisible();
        await expect(page.locator('[data-slot="toast"]').filter({ hasText: "Mode not changed." })).toBeVisible();
        await shot(page, name("mode-refused"));
        await expect(page.locator('[data-slot="toast"]')).toHaveCount(0, { timeout: 10_000 });
        // A pick no device holds the session for: chosen now, applied with the next message.
        await mock.patchSession(S_LONG, { canSetAgentMode: true });
        await page.goto(`/#/s/${S_LONG}`);
        await pickMode(page, "Plan");
        await expect(picker(page)).toHaveAccessibleName("Mode: Plan, applies with the next message. Change mode");
        await picker(page).click();
        await settled(modeList(page));
        await shot(page, name("mode-next-message"));
        await page.keyboard.press("Escape");
        await expect(page.locator('[data-slot="toast"]')).toHaveCount(0, { timeout: 10_000 });
      }
    }
  });
});
