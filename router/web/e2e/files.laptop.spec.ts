import { test } from "./fixtures.ts";
import {
  dangerButtonSolid,
  editorLook,
  emptyListsFramed,
  fileActionsList,
  folderBesideTheFile,
  folderTable,
  followsTheFile,
  historyTimeline,
  markedRowReadable,
  pagesSayWhatTheyAreFor,
  readableEverywhere,
  restoreSaysWhatCameBack,
  shareErrorWayBack,
  shareStartsAtTheLeft,
} from "./files-cases.ts";
import { LAPTOP, TABLET } from "./shell-cases.ts";

// The Files place and the editor in the new look at laptop size, 1440x900, and on a tablet, 820x1180. The Playwright
// project "chromium-laptop" runs this file; files.look.spec.ts has the phone, and the focus that comes back from a
// sheet the folder menu opened (desktop Chrome gives it back by itself there, so the case proves nothing here).

test("laptop: the folder stays beside the open file, its row marked and its list as wide as the room it has", async ({ page, mock }) => {
  await folderBesideTheFile(page, mock, LAPTOP, TABLET);
});

test("laptop: the marked row of the folder beside its file reads at 4.5 to 1, a protected file's chip too, light and dark", async ({ page, mock }) => {
  await markedRowReadable(page, mock);
});

test("laptop: Save shared files starts at the left, as the other screens do", async ({ page, mock }) => {
  await shareStartsAtTheLeft(page, mock);
});

test("laptop: an open document beside its folder follows its file", async ({ page, mock }) => {
  await followsTheFile(page, mock, "laptop");
});

test("laptop: restore says what came back, and the rows below a folder that stay listed", async ({ page, mock }) => {
  await restoreSaysWhatCameBack(page, mock);
});

test("laptop: the editor has the new header and draws on the page's tokens in both themes", async ({ page, mock }) => {
  await editorLook(page, mock);
});

for (const size of [LAPTOP, TABLET]) {
  test(`${size.width} px: every screen of Files fits the width, reads at 4.5 to 1 and names its buttons, in both themes`, async ({ page, mock }) => {
    test.setTimeout(120_000);
    await page.setViewportSize(size);
    await readableEverywhere(page, mock);
  });
}

test("laptop: the file's actions are one list of equal rows, and the details card's top is the preview's", async ({ page, mock }) => {
  await fileActionsList(page, mock, "laptop");
});

test("laptop: a folder with room for its columns is one table: one card, its rows lines that touch", async ({ page, mock }) => {
  await folderTable(page, mock);
});

test("laptop: the history reads as a timeline, the date first, and its files download by that word", async ({ page, mock }) => {
  await historyTimeline(page, mock);
});

test("laptop: Recently deleted, Conflict copies and Locks say what they are for under the path", async ({ page, mock }) => {
  await pagesSayWhatTheyAreFor(page, mock);
});

test("laptop: an empty list says so in a dashed frame with an icon, readable in both themes", async ({ page, mock }) => {
  await emptyListsFramed(page, mock);
});

test("laptop: the share's error has its icon and a way back to Files", async ({ page, mock }) => {
  await shareErrorWayBack(page, mock);
});

test("laptop: a danger button is solid red in both themes", async ({ page, mock }) => {
  await dangerButtonSolid(page, mock);
});
