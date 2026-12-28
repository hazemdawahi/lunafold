import { expect, onBothSides, openSignedIn, test } from "./fixtures.ts";
import { everyPageHasItsName, forcedColours, outOfTheEditor, theConversationFromTheKeyboard, theFocusIsSeen, theKeyboardGoesOn, theKeyboardGoesOnElsewhere, wideThingsAreStops } from "./keys-cases.ts";

// The app from the keyboard and for a screen reader (keys-cases.ts) at 1440x900, and what only a laptop has: the sidebar.

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("laptop: the keyboard goes on from what comes next when what was pressed in a session goes away", async ({ page, mock }) => {
    await theKeyboardGoesOn(page, mock, true);
  });

  test("laptop: a long conversation is read with the keyboard", async ({ page, mock, browserName }) => {
    await theConversationFromTheKeyboard(page, mock, browserName);
  });
});

onBothSides(() => {
  test("laptop: each page has its name in the browser's tab", async ({ page, mock }) => {
    await everyPageHasItsName(page, mock);
  });
});

test("laptop: the editor says how a keyboard gets out of its text, and lets it", async ({ page, mock }) => {
  await outOfTheEditor(page, mock);
});

test("laptop: code and a table that are too wide are stops of the keyboard, with a name", async ({ page, mock, browserName }) => {
  await wideThingsAreStops(page, mock, browserName);
});

onBothSides(() => {
  test("laptop: with forced colours the buttons, what is chosen and the focus are lines", async ({ page, mock }) => {
    await forcedColours(page, mock);
  });
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("laptop: the sessions beside the page are a landmark, and the button that folds them says if they show", async ({ page, mock }) => {
    await mock.home("busy");
    // Home has the sessions itself: beside every other page they stand in the sidebar.
    await openSignedIn(page, mock, "/#/machines");
    const tree = page.getByRole("navigation", { name: "My workspace" });
    await expect(tree.getByRole("link", { name: /^Find the flaky sync test/ })).toBeVisible();
    const fold = page.getByRole("button", { name: "Collapse or expand the sidebar" });
    await expect(fold).toHaveAttribute("aria-expanded", "true");
    await fold.click();
    await expect(fold).toHaveAttribute("aria-expanded", "false");
    // The keyboard has a way of its own to it.
    await page.keyboard.press("ControlOrMeta+b");
    await expect(fold).toHaveAttribute("aria-expanded", "true");
    // The line between the two is for the mouse only: it does the same, and is no second button to a screen reader.
    await expect(page.getByRole("button", { name: "Toggle Sidebar" })).toHaveCount(0);
  });
});

test.describe("at 200 percent", () => {
  // A window of 1440x900 with the page made twice as large has the room of half of it, and the tabs of a phone.
  test.use({ viewport: { width: 720, height: 450 } });

  onBothSides(() => {
    test("nothing that has the focus is hidden under the tabs or the head of the page", async ({ page, mock, browserName }) => {
      test.setTimeout(90_000);
      await theFocusIsSeen(page, mock, browserName);
    });
  });
});

onBothSides(() => {
  test("laptop: and so it does in the older messages, the hub's numbers, a file with two versions and the app passwords", async ({ page, mock }) => {
    await theKeyboardGoesOnElsewhere(page, mock);
  });
});
