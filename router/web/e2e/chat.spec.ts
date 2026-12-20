import { expect, openSignedIn, test } from "./fixtures.ts";
import { S_DEMO, S_ELICIT } from "./mock/ids.ts";
import {
  chipUnderTheTitle,
  liveTextOverASubscribe,
  modeAsksByTheRunner,
  modeAsksFirst,
  modeMenuMarksTheChoice,
  modeOnItsMachine,
  modeWithTheNextMessage,
  newSessionDialog,
  oneGlowInTheChat,
  openedInTheMiddleOfAReply,
  questionCard,
  sessionMenu,
  sessionsOnAPhone,
} from "./chat-cases.ts";
import { settled, shot, SHOTS_DIR } from "./kit-cases.ts";

// The rest of the chat at phone size, 390x844, in both phone browsers: the question card, the session menu, the
// new-session sheet, the Sessions screen, and live text over a subscribe in the middle of a reply.
// chat.laptop.spec.ts has the same parts at laptop and tablet size.

test.use({ viewport: { width: 390, height: 844 } });

test("phone: the question card is the permission card's sibling, with the app's fields and buttons under each other", async ({ page, mock, browserName }) => {
  await questionCard(page, mock, "phone", browserName);
});

test("phone: the session menu says what each action does; Rename is a step of the same sheet", async ({ page, mock, browserName }) => {
  await sessionMenu(page, mock, "phone", browserName);
});

test("phone: the new-session sheet has the app's fields, and the wait for the session is the same sheet", async ({ page, mock }) => {
  await newSessionDialog(page, mock, "phone");
});

test("phone: the Sessions screen is the list of cards with its own New session button", async ({ page, mock }) => {
  await sessionsOnAPhone(page, mock);
});

test("phone: a session's state is a chip under its title, which shows whole", async ({ page, mock }) => {
  await chipUnderTheTitle(page, mock);
});

test("a chat opened in the middle of a reply shows what was written so far, also after the socket came back", async ({ page, mock }) => {
  await openedInTheMiddleOfAReply(page, mock);
});

test("a subscribe sent in the middle of a reply keeps the live text in order", async ({ page, mock }) => {
  await liveTextOverASubscribe(page, mock);
});

test("phone: the mode picker changes the mode on the session's machine; a refusal keeps the mode and says why", async ({ page, mock, browserName }) => {
  await modeOnItsMachine(page, mock, "phone", browserName);
});

test("the mode picker asks for the passkey first where a mode approves by itself on the laptop, and says what the router refused", async ({ page, mock }) => {
  await modeAsksFirst(page, mock);
});

test("a mode picked while no device holds the session shows as chosen and applies with the next message", async ({ page, mock }) => {
  await modeWithTheNextMessage(page, mock);
});

test("the passkey is asked by the device that would run the session: an idle cloud session that runs next on the laptop", async ({ page, mock }) => {
  await modeAsksByTheRunner(page, mock);
});

test("phone: the mode menu marks the chosen mode with a violet check and a fill of its own, in both themes", async ({ page, mock }) => {
  await modeMenuMarksTheChoice(page, mock);
});

test("phone: one glow in the chat: none under the owner's words; the permission's input is a box of its own", async ({ page, mock }) => {
  await oneGlowInTheChat(page, mock);
});

// `LF_SHOTS_DIR=<dir> npx playwright test e2e/chat.spec.ts -g pictures` writes them, next to the ones of chat.laptop.spec.ts.
test("pictures in Safari's engine: the question card, the session menu and the new-session sheet", async ({ page, mock, browserName }) => {
  test.skip(SHOTS_DIR === "" || browserName !== "webkit", "LF_SHOTS_DIR=<dir> writes them, in the iPhone (WebKit) project");
  test.setTimeout(120_000);
  for (const scheme of ["dark", "light"] as const) {
    const name = (scene: string) => `webkit-${scene}-390-${scheme}`;
    await mock.reset();
    await page.context().clearCookies();
    await page.emulateMedia({ colorScheme: scheme });
    await mock.demo();

    await openSignedIn(page, mock, `/#/s/${S_ELICIT}`);
    const question = page.getByRole("region", { name: "Question from the agent" });
    await question.getByLabel("Tag").fill("v");
    await question.getByRole("button", { name: "Submit" }).click();
    await expect(question.getByRole("alert").first()).toBeVisible();
    await shot(page, name("question-error"));

    await page.goto(`/#/s/${S_DEMO}`);
    await expect(page.getByRole("region", { name: "Permission request" })).toBeVisible();
    await page.getByRole("button", { name: "Session actions" }).click();
    const menu = page.getByRole("dialog", { name: "Session" });
    await settled(menu);
    await shot(page, name("menu"));
    await page.keyboard.press("Escape");

    await page.goto("/#/sessions");
    await expect(page.locator('[data-slot="session-row"]').first()).toBeVisible();
    await shot(page, name("sessions"));
    await page.getByRole("button", { name: "New session" }).click();
    const form = page.getByRole("dialog", { name: "New session" });
    await form.getByLabel("Folder").fill("shop/gateway");
    await settled(form);
    await shot(page, name("new-session"));
    await page.keyboard.press("Escape");
  }
});
