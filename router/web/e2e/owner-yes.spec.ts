import { openSignedIn, test } from "./fixtures.ts";
import { settled, shot, SHOTS_DIR } from "./kit-cases.ts";
import { S_DEMO } from "./mock/ids.ts";
import {
  aNoChangesNothing,
  alsoForNewSessions,
  appliesToTheFirstMessage,
  appliesWhenItCan,
  card,
  cardByKeyboard,
  deletingTheOldestPasskey,
  fiveModes,
  namesTheOtherDevice,
  newSessionAsksOnce,
  newSessionOnTheLaptop,
  olderHub,
  oneYesThenOneTap,
  refusedBringsTheCard,
  settingsRow,
  silentWhileTheNextAgentStarts,
  yesCoversTheLaptop,
} from "./owner-yes-cases.ts";
import { modeList, picker, pickMode } from "./session-cases.ts";
import { chat } from "./shell-cases.ts";

// The five permission modes and the owner's yes at phone size, 390x844, in both phone browsers. owner-yes.laptop.spec.ts
// has the laptop.

test.use({ ourSessions: true, viewport: { width: 390, height: 844 } });

test("phone: the picker has five modes, by the names every screen uses", async ({ page, mock }) => {
  await fiveModes(page, mock);
});

test("phone: Bypass permissions asks with one card, and a no changes nothing", async ({ page, mock }) => {
  await aNoChangesNothing(page, mock);
});

test("phone: after the one yes Auto mode and Bypass permissions are one tap, on any machine", async ({ page, mock, authenticator }) => {
  await oneYesThenOneTap(page, mock, authenticator);
});

test("phone: the card works with the keyboard alone and gives the focus back to the picker", async ({ page, mock, browserName }) => {
  await cardByKeyboard(page, mock, browserName);
});

test("with the yes, Accept edits and an Allow on a laptop ask for no passkey (D-378)", async ({ page, mock }) => {
  await yesCoversTheLaptop(page, mock);
});

test("Also for new sessions: New session starts on the mode in every browser (D-377)", async ({ page, mock }) => {
  await alsoForNewSessions(page, mock);
});

test("New session in Auto mode asks with the same card; a no gives the form back", async ({ page, mock }) => {
  await newSessionAsksOnce(page, mock);
});

test("New session in Accept edits asks for the passkey where a laptop would run it, not with the yes (D-378)", async ({ page, mock }) => {
  await newSessionOnTheLaptop(page, mock);
});

test("phone: the settings save the default at once, and take the yes back with one tap (D-373)", async ({ page, mock }) => {
  await settingsRow(page, mock);
});

test("a pick that the agent was not opened for says when it applies, at rest and in a reply (D-375)", async ({ page, mock }) => {
  await appliesWhenItCan(page, mock);
});

test("nothing is said while the next agent starts in the picked mode (D-375)", async ({ page, mock }) => {
  await silentWhileTheNextAgentStarts(page, mock);
});

test("a pick before the first message is there with it (D-375)", async ({ page, mock }) => {
  await appliesToTheFirstMessage(page, mock);
});

test("an answer without the text to sign is an error, never a yes", async ({ page, mock, authenticator }) => {
  await olderHub(page, mock, authenticator);
});

test("a refused pick brings the card when the yes was just taken back elsewhere", async ({ page, mock }) => {
  await refusedBringsTheCard(page, mock);
});

test("the card names the phone or computer it needs when this browser signed in with another passkey", async ({ page, mock }) => {
  await namesTheOtherDevice(page, mock);
});

test("before the yes, deleting the oldest passkey warns that some machines may know only that one", async ({ page, mock }) => {
  await deletingTheOldestPasskey(page, mock);
});

// `LF_SHOTS_DIR=<dir> npx playwright test e2e/owner-yes.spec.ts -g pictures` writes them, next to the ones of
// owner-yes.laptop.spec.ts.
test("pictures in Safari's engine: the list of the modes and the card", async ({ page, mock, browserName }) => {
  test.skip(SHOTS_DIR === "" || browserName !== "webkit", "LF_SHOTS_DIR=<dir> writes them, in the iPhone (WebKit) project");
  for (const scheme of ["dark", "light"] as const) {
    await mock.reset();
    await page.context().clearCookies();
    await page.emulateMedia({ colorScheme: scheme });
    await mock.demo();
    await openSignedIn(page, mock, chat(S_DEMO));
    await picker(page).click();
    await settled(modeList(page));
    await shot(page, `webkit-mode-menu-390-${scheme}`);
    await page.keyboard.press("Escape");
    await pickMode(page, "Bypass permissions");
    await settled(card(page));
    await shot(page, `webkit-card-bypass-390-${scheme}`);
    await page.keyboard.press("Escape");
  }
});
