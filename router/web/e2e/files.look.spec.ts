import { oneShapeForTwoWaits, shapesStandWhereTheWordsCome } from "./arriving-cases.ts";
import { expect, openSignedIn, test } from "./fixtures.ts";
import {
  deleted,
  deleteIsRed,
  editorLook,
  emptyLists,
  file,
  fileActionsList,
  filesDoNotJump,
  folder,
  folderHead,
  followsTheFile,
  markdownAsInChat,
  menuFromTheKeyboard,
  menuGivesTheFocusBack,
  namesInWords,
  partsOfTheFolder,
  pathOfAFolder,
  readableEverywhere,
  restoreSaysWhatCameBack,
  shareErrorWayBack,
  targetsForAFinger,
  versionsInPlace,
} from "./files-cases.ts";
import { keyboardReachesAll, PHONE } from "./look.ts";

// The files of a project and the editor at phone size, 390x844, in both phone browsers.
// files.laptop.spec.ts has the cases that hold at laptop and tablet size.

test.use({ viewport: PHONE });

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("phone: a Markdown file opened from Files renders as it does from a link in the chat", async ({ page, mock }) => {
    await markdownAsInChat(page, mock);
  });
});

test("phone: an open file follows its file: the new text in place, at the place it was read; a delete says so", async ({ page, mock }) => {
  await followsTheFile(page, mock, "phone");
});

test("phone: restore says what came back, and the rows below a folder that stay listed", async ({ page, mock }) => {
  await restoreSaysWhatCameBack(page, mock);
});

test("phone: the editor has the top bar of every screen and the colours of the app's code in both themes", async ({ page, mock }) => {
  await editorLook(page, mock);
});

test("phone: a sheet opened from the folder's menu gives the focus back to the menu's button", async ({ page, mock }) => {
  await menuGivesTheFocusBack(page, mock);
});

test("phone: a name that breaks a rule says which in words, in the rename and New folder sheets", async ({ page, mock }) => {
  await namesInWords(page, mock);
});

test("phone: every screen of Files fits the width, reads at 4.5 to 1 and names its buttons, in both themes", async ({ page, mock }) => {
  test.setTimeout(150_000);
  await readableEverywhere(page, mock);
});

test("phone: everything to press in Files is 44 px for a finger", async ({ page, mock }) => {
  test.setTimeout(90_000);
  await targetsForAFinger(page, mock);
});

test("phone: what can be done with a file is one list of equal rows, Delete last and in red", async ({ page, mock }) => {
  await fileActionsList(page, mock);
});

test("phone: a file's versions open in the file, and an earlier one shows in its place", async ({ page, mock }) => {
  await versionsInPlace(page, mock);
});

test("phone: what was deleted, what is in use and a file changed twice are parts of the folder and the file", async ({ page, mock }) => {
  await partsOfTheFolder(page, mock);
});

test("phone: a folder's path shows its end however deep it is, and the rows start at the same place in every folder", async ({ page, mock }) => {
  await pathOfAFolder(page, mock);
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("phone: what stands in for Projects and Files stands where their words come, and these fade in", async ({ page, mock }) => {
    test.setTimeout(90_000);
    await shapesStandWhereTheWordsCome(page, mock, "the hub");
  });

  test("phone: while the code of Projects and Files is on its way their shapes stand at the same places", async ({ page, mock, browserName }) => {
    test.skip(browserName !== "chromium", "Safari keeps the code in its memory, where no test can hold it back");
    test.setTimeout(90_000);
    await shapesStandWhereTheWordsCome(page, mock, "its code");
  });
});

test("phone: an open file has one shape for both of its waits, without a blink between them", async ({ page, mock }) => {
  await oneShapeForTwoWaits(page, mock);
});

test("phone: Upload in a folder's top bar is an icon alone, as large as the arrow back", async ({ page, mock }) => {
  await folderHead(page, mock);
});

test("phone: an empty list says so in one line, and an empty folder has the one next step", async ({ page, mock }) => {
  await emptyLists(page, mock);
});

test("phone: the share's error has its icon and a way on to Projects", async ({ page, mock }) => {
  await shareErrorWayBack(page, mock);
});

test("phone: what cannot be taken back has red words in both themes", async ({ page, mock }) => {
  await deleteIsRed(page, mock);
});

test("phone: a menu answers the arrow keys, and Escape gives the focus back", async ({ page, mock }) => {
  await menuFromTheKeyboard(page, mock);
});

test("phone: the keyboard reaches everything of a folder and of a file, each with its ring", async ({ page, mock, browserName }) => {
  test.setTimeout(60_000);
  await openSignedIn(page, mock, deleted("notes"));
  await expect(page.locator('[data-slot="deleted-item"]')).toHaveCount(1);
  await keyboardReachesAll(page, page.locator("main"), browserName);
  await page.goto(folder("docs"));
  await expect(page.locator('a[data-slot="file-row"]')).toHaveCount(7);
  await keyboardReachesAll(page, page.locator("main"), browserName);
  await page.goto(file("docs/plan.md", true));
  await expect(page.locator('[data-slot="two-versions"]')).toBeVisible();
  await keyboardReachesAll(page, page.locator("main"), browserName);
});

test("phone: nothing jumps when a folder, a file or the editor arrives", async ({ page, mock, browserName }) => {
  test.skip(browserName !== "chromium", "only Chromium measures it");
  test.setTimeout(90_000);
  await filesDoNotJump(page, mock);
});
