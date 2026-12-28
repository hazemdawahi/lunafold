import { expect, openSignedIn, test } from "./fixtures.ts";
import { cutNames, LAPTOP, PHONE, shot, SHOTS_DIR, TABLET, wantsWidth } from "./look.ts";
import { agentsWithModels, answeredBeforeItsCode, awayMovesNothing, choose, field, modelsByTheirNames, namesAFile, neverWithoutTheWords, newSessionPictures, newSessionRoom, noLineThroughAnother, openRoom, pickEverything, pickWhereItRuns, room, SESSION, start, starts, takenBack, theFirstWordComesLate, theWaitInTheSameRoom, whatAProjectStartsWith, words } from "./new-session-cases.ts";

test.use({ ourSessions: true });

// New session at laptop size, 1440x900, and on a tablet, 820x1180: it fills the main column, beside the sidebar. The
// Playwright project "chromium-laptop" runs this file; new-session.spec.ts has the phone. Its last test takes the
// pictures of every state.

test.describe(() => {
  test.use({ viewport: LAPTOP });

  test("laptop: New session fills the main column and says what it starts with", async ({ page, mock, browserName }) => {
    await newSessionRoom(page, mock, "laptop", browserName);
    await openRoom(page);
    const column = (await page.locator('[data-slot="app-column"]').boundingBox())!;
    expect(await room(page).boundingBox()).toEqual(column);
    expect(column.x).toBeGreaterThan(200);
  });

  test("laptop: the wait for the session is the same dialog, where the start can be taken back", async ({ page, mock }) => {
    await theWaitInTheSameRoom(page, mock);
  });

  test("a tap before its code is there is answered at once, and the room takes the place of its picture", async ({ page, mock }) => {
    await answeredBeforeItsCode(page, mock, "laptop");
  });

  test("machine and model are picked with one tap each, and the request has them", async ({ page, mock }) => {
    await pickEverything(page, mock);
  });

  test("laptop: every model has its whole name with its version, in the list, in the bar and at the project", async ({ page, mock }) => {
    await modelsByTheirNames(page, mock, [768, 1024, 1440]);
  });

  test("laptop: the choices at the top of a project are whole words, and what is picked there New session starts with", async ({ page, mock }) => {
    await whatAProjectStartsWith(page, mock);
  });

  test("when the machine used last sleeps, the ones that are on are one tap each", async ({ page, mock }) => {
    await pickWhereItRuns(page, mock);
  });

  test("no frame is without the owner's words, from the tap to the session", async ({ page, mock }) => {
    await neverWithoutTheWords(page, mock);
    // The next message can be typed at once.
    await expect(page.getByRole("textbox", { name: "Message", exact: true })).toBeFocused();
  });

  test("a machine that begins late: the session's page has the owner's words at their place and says what it waits for", async ({ page, mock }) => {
    await theFirstWordComesLate(page, mock);
  });

  test("it opens over Home and closes with the moon at its place, and no line is read through another", async ({ page, mock }) => {
    await noLineThroughAnother(page, mock);
  });

  test("a word with @ names a file of the folder, one with / says when the commands come, and Escape puts the list away", async ({ page, mock }) => {
    await namesAFile(page, mock);
  });

  test("the hub out of reach is one line in the row of the way out, and nothing moves for it", async ({ page, mock }) => {
    await awayMovesNothing(page, mock);
  });

  test("Escape closes the open list first, then New session; Enter starts, and never without a word", async ({ page, mock }) => {
    await agentsWithModels(mock);
    await openSignedIn(page, mock);
    await openRoom(page);
    await field(page, "Machine").press("Enter");
    const rows = page.locator('[data-slot="pick-rows"]');
    // The arrows start at the one in use and leave out what cannot be picked.
    await expect(rows.getByRole("button", { name: /^build-box/ })).toBeFocused();
    await page.keyboard.press("ArrowDown");
    await expect(rows.getByRole("button", { name: /^Studio MacBook/ })).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(rows).toHaveCount(0);
    await expect(field(page, "Machine")).toBeFocused();
    await expect(field(page, "Machine")).toHaveAccessibleName("Machine: build-box");
    await page.keyboard.press("Escape");
    await expect(room(page)).toHaveCount(0);
    await expect(page.getByRole("button", { name: "New session" })).toBeFocused();

    await openRoom(page);
    await page.keyboard.press("Enter");
    await page.waitForTimeout(300);
    expect(await starts(mock)).toEqual([]);
    await page.keyboard.type("Write the release notes");
    await page.keyboard.press("Shift+Enter");
    await page.keyboard.type("in plain words");
    await page.keyboard.press("Enter");
    await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
    expect(await starts(mock)).toMatchObject([{ prompt: [{ type: "text", text: "Write the release notes\nin plain words" }] }]);
  });

  test("while a session starts, New session is there for the next one, and both start", async ({ page, mock }) => {
    await mock.home("busy");
    await mock.holdStarts();
    await openSignedIn(page, mock);
    await openRoom(page);
    const again = page.locator('[data-slot="sidebar"]').getByRole("button", { name: "New session" });
    // An open form takes the tap as one on its words.
    await start(page).focus();
    await again.click();
    await expect(words(page)).toBeFocused();
    await words(page).fill("Write the release notes");
    await start(page).click();
    await expect(room(page)).toHaveAttribute("data-step", "waiting");
    await again.click();
    await expect(room(page)).toHaveAttribute("data-step", "form");
    await expect(words(page)).toHaveValue("");
    await expect(words(page)).toBeFocused();
    await mock.holdStarts(false);
    await words(page).fill("Upgrade the server");
    await start(page).click();
    await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
    await expect(page.locator('main [data-slot="msg-user"]')).toHaveText("Upgrade the server");
    // Nothing of the first was taken back.
    expect((await starts(mock)).map((r) => (r.prompt as Array<{ text: string }>)[0]!.text)).toEqual(["Write the release notes", "Upgrade the server"]);
    expect(await takenBack(mock)).toEqual([]);
    await expect(room(page)).toHaveCount(0);
    await again.click();
    await expect(words(page)).toHaveValue("");
  });

  test("the sidebar beside it leads away, also to the page that is under it, and the words stay", async ({ page, mock }) => {
    await mock.home("busy");
    await openSignedIn(page, mock);
    await openRoom(page);
    await words(page).fill("An idea for later");
    const nav = page.getByRole("navigation", { name: "Main" });
    await nav.getByRole("link", { name: /^Home/ }).click();
    await expect(room(page)).toHaveCount(0);
    await expect(page.locator('[data-slot="home-screen"]')).toBeVisible();
    await openRoom(page);
    await expect(words(page)).toHaveValue("An idea for later");
    await nav.getByRole("link", { name: /^Projects/ }).click();
    await expect(room(page)).toHaveCount(0);
    await expect(page).toHaveURL(/#\/projects$/);
    // What is under it cannot be used while it is there.
    await openRoom(page);
    expect(await page.locator('[data-slot="app-column"]').evaluate((el) => el.hasAttribute("inert"))).toBe(true);
    await start(page).focus();
    await page.keyboard.press("Escape");
    await expect(room(page)).toHaveCount(0);
    expect(await page.locator('[data-slot="app-column"]').evaluate((el) => el.hasAttribute("inert"))).toBe(false);
  });
});

test.describe("tablet", () => {
  test.use({ viewport: TABLET });

  test("New session opens from the strip of icons", async ({ page, mock, browserName }) => {
    await newSessionRoom(page, mock, "tablet", browserName);
  });

  test("the wait for the session is the same dialog there too", async ({ page, mock }) => {
    await theWaitInTheSameRoom(page, mock);
  });

  test("beside the open sidebar the bar stands two by two, no value is cut, and the big line ends before the moon", async ({ page, mock }) => {
    await agentsWithModels(mock);
    await openSignedIn(page, mock);
    await page.getByRole("button", { name: "Collapse or expand the sidebar" }).click();
    await openRoom(page);
    const fields = await room(page).locator('[data-slot="bar"] > *').evaluateAll((els) => els.map((el) => Math.round(el.getBoundingClientRect().top)));
    expect(new Set(fields).size).toBe(2);
    await choose(page, "Machine", "Studio MacBook");
    expect(await cutNames(room(page).locator('[data-slot="bar"]'))).toEqual([]);
    const [words, moon] = await room(page).evaluate((el) => {
      const line = document.createRange();
      line.selectNodeContents(el.querySelector("h1")!);
      return [Math.max(...[...line.getClientRects()].map((r) => r.right)), el.querySelector('[data-slot="moon"]')!.getBoundingClientRect().left];
    });
    expect(words!).toBeLessThan(moon!);
  });
});

test.describe("pictures of New session", () => {
  test.use({ deviceScaleFactor: 2 });

  // `LF_SHOTS_DIR=<dir> npx playwright test new-session.laptop -g pictures` writes them at 390, 820 and 1440 px, dark and
  // light. `LF_SHOTS_WIDTHS=1440` takes one width, `LF_SHOTS_ONLY=new-session-list` only the scenes that begin so.
  test("the form and its lists, the start, the first day, and what it says when something fails", async ({ page, mock }) => {
    test.skip(SHOTS_DIR === "", "LF_SHOTS_DIR=<dir> writes them");
    test.setTimeout(1_200_000);
    for (const size of [PHONE, TABLET, LAPTOP].filter((s) => wantsWidth(s.width))) {
      for (const scheme of ["dark", "light"] as const) {
        await page.setViewportSize(size);
        await page.emulateMedia({ colorScheme: scheme });
        await newSessionPictures(page, mock, (scene) => shot(page, `${scene}-${size.width}-${scheme}`));
      }
    }
  });
});
