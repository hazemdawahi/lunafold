import { onBothSides, test } from "./fixtures.ts";
import { everyPageHasItsName, forcedColours, outOfTheEditor, theConversationFromTheKeyboard, theFocusIsSeen, theKeyboardGoesOn, theKeyboardGoesOnElsewhere, wideThingsAreStops } from "./keys-cases.ts";

// The app from the keyboard and for a screen reader (keys-cases.ts), at phone size in Chromium and WebKit.
// keys.laptop.spec.ts has the same at 1440x900.

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("the keyboard goes on from what comes next when what was pressed in a session goes away", async ({ page, mock }) => {
    await theKeyboardGoesOn(page, mock, false);
  });

  test("a long conversation is read with the keyboard", async ({ page, mock, browserName }) => {
    await theConversationFromTheKeyboard(page, mock, browserName);
  });
});

onBothSides(() => {
  test("nothing that has the focus is hidden under the tabs or the head of the page", async ({ page, mock, browserName }) => {
    test.setTimeout(90_000);
    await theFocusIsSeen(page, mock, browserName);
  });

  test("each page has its name in the browser's tab", async ({ page, mock }) => {
    await everyPageHasItsName(page, mock);
  });
});

test("the editor says how a keyboard gets out of its text, and lets it", async ({ page, mock }) => {
  await outOfTheEditor(page, mock);
});

test("code and a table that are too wide are stops of the keyboard, with a name", async ({ page, mock, browserName }) => {
  await wideThingsAreStops(page, mock, browserName);
});

onBothSides(() => {
  test("with forced colours the buttons, what is chosen and the focus are lines", async ({ page, mock, browserName }) => {
    test.skip(browserName === "webkit", "Safari has no forced colours, and Playwright cannot set them there.");
    await forcedColours(page, mock);
  });

  test("and so it does in the older messages, the hub's numbers, a file with two versions and the app passwords", async ({ page, mock }) => {
    await theKeyboardGoesOnElsewhere(page, mock);
  });
});
