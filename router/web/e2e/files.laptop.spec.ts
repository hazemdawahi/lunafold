import { oneShapeForTwoWaits, shapesStandWhereTheWordsCome } from "./arriving-cases.ts";
import { onBothSides, test } from "./fixtures.ts";
import {
  deleteIsRed,
  editorLook,
  emptyLists,
  fileActionsList,
  filesDoNotJump,
  folderBesideTheFile,
  folderColumns,
  folderHead,
  followsTheFile,
  markedRowReadable,
  menuFromTheKeyboard,
  partsOfTheFolder,
  pathOfAFolder,
  readableEverywhere,
  restoreSaysWhatCameBack,
  rowsFromTheKeyboard,
  shareErrorWayBack,
  shareInTheColumn,
  versionsInPlace,
} from "./files-cases.ts";
import { LAPTOP, TABLET } from "./look.ts";

// The files of a project and the editor at laptop size, 1440x900, and on a tablet, 820x1180. The Playwright
// project "chromium-laptop" runs this file; files.look.spec.ts has the phone, and the focus that comes back from a
// sheet the folder menu opened (desktop Chrome gives it back by itself there, so the case proves nothing here).

onBothSides(() => {
  test("laptop: the folder stays beside the open file, its row marked and its list as wide as the room it has", async ({ page, mock }) => {
    await folderBesideTheFile(page, mock, LAPTOP, TABLET);
  });
});

test("laptop: the marked row of the folder beside its file reads at 4.5 to 1, a protected file's word too, light and dark", async ({ page, mock }) => {
  await markedRowReadable(page, mock);
});

test("laptop: Save shared files stands in the one column of the screens", async ({ page, mock }) => {
  await shareInTheColumn(page, mock);
});

test("laptop: an open document beside its folder follows its file", async ({ page, mock }) => {
  await followsTheFile(page, mock, "laptop");
});

test("laptop: restore says what came back, and the rows below a folder that stay listed", async ({ page, mock }) => {
  await restoreSaysWhatCameBack(page, mock);
});

test("laptop: the editor has the top bar of every screen and the colours of the app's code in both themes", async ({ page, mock }) => {
  await editorLook(page, mock);
});

for (const size of [LAPTOP, TABLET]) {
  test(`${size.width} px: every screen of Files fits the width, reads at 4.5 to 1 and names its buttons, in both themes`, async ({ page, mock }) => {
    test.setTimeout(150_000);
    await page.setViewportSize(size);
    await readableEverywhere(page, mock);
  });

  test.describe("with sessions of our own", () => {
    test.use({ ourSessions: true });

    for (const waitsFor of ["the hub", "its code"] as const) {
      test(`${size.width} px: waiting for ${waitsFor}, what stands in for Projects and Files stands where their words come`, async ({ page, mock }) => {
        test.setTimeout(90_000);
        await page.setViewportSize(size);
        await shapesStandWhereTheWordsCome(page, mock, waitsFor);
      });
    }
  });
}

test("laptop: a folder's path stands beside the tabs and shows its end, and the rows start at the same place in every folder", async ({ page, mock }) => {
  await pathOfAFolder(page, mock);
});

test("laptop: an open file has one shape for both of its waits, without a blink between them", async ({ page, mock }) => {
  await oneShapeForTwoWaits(page, mock);
});

test("laptop: what can be done with a file is one list of equal rows, Delete last and in red", async ({ page, mock }) => {
  await fileActionsList(page, mock);
});

test("laptop: a folder with room has columns, and its rows stand under their names without a line between them", async ({ page, mock }) => {
  await folderColumns(page, mock);
});

test("laptop: a file's versions open in the file, and an earlier one shows in its place", async ({ page, mock }) => {
  await versionsInPlace(page, mock);
});

test("laptop: what was deleted, what is in use and a file changed twice are parts of the folder and the file", async ({ page, mock }) => {
  await partsOfTheFolder(page, mock);
});

for (const size of [LAPTOP, TABLET]) {
  test(`${size.width} px: Upload in a folder's top bar says its word`, async ({ page, mock }) => {
    await page.setViewportSize(size);
    await folderHead(page, mock);
  });
}

test("laptop: an empty list says so in one line, and an empty folder has the one next step", async ({ page, mock }) => {
  await emptyLists(page, mock);
});

test("laptop: the share's error has its icon and a way on to Projects", async ({ page, mock }) => {
  await shareErrorWayBack(page, mock);
});

test("laptop: what cannot be taken back has red words in both themes", async ({ page, mock }) => {
  await deleteIsRed(page, mock);
});

test("laptop: a menu and the rows of a folder answer the arrow keys", async ({ page, mock, browserName }) => {
  await menuFromTheKeyboard(page, mock);
  await rowsFromTheKeyboard(page, mock, browserName);
});

test("laptop: nothing jumps when a folder, a file or the editor arrives", async ({ page, mock }) => {
  test.setTimeout(90_000);
  await filesDoNotJump(page, mock);
});
