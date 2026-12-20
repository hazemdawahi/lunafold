import { test } from "./fixtures.ts";
import {
  dangerButtonSolid,
  editorLook,
  emptyListsFramed,
  fileActionsList,
  followsTheFile,
  historyTimeline,
  markdownAsInChat,
  menuGivesTheFocusBack,
  namesInWords,
  pagesSayWhatTheyAreFor,
  readableEverywhere,
  restoreSaysWhatCameBack,
  shareErrorWayBack,
} from "./files-cases.ts";

// The Files place and the editor in the new look at phone size, 390x844, in both phone browsers.
// files.laptop.spec.ts has the cases that hold at laptop and tablet size.

test.use({ viewport: { width: 390, height: 844 } });

test("phone: a Markdown file opened from Files renders as it does from a link in the chat", async ({ page, mock }) => {
  await markdownAsInChat(page, mock);
});

test("phone: an open file follows its file: the new text in place, at the place it was read; a delete says so", async ({ page, mock }) => {
  await followsTheFile(page, mock, "phone");
});

test("phone: restore says what came back, and the rows below a folder that stay listed", async ({ page, mock }) => {
  await restoreSaysWhatCameBack(page, mock);
});

test("phone: the editor has the new header and draws on the page's tokens in both themes", async ({ page, mock }) => {
  await editorLook(page, mock);
});

test("phone: a sheet opened from the folder menu gives the focus back to the menu's button", async ({ page, mock }) => {
  await menuGivesTheFocusBack(page, mock);
});

test("phone: a name that breaks a rule says which in words, in the rename and New folder sheets", async ({ page, mock }) => {
  await namesInWords(page, mock);
});

test("phone: every screen of Files fits the width, reads at 4.5 to 1 and names its buttons, in both themes", async ({ page, mock }) => {
  test.setTimeout(120_000);
  await readableEverywhere(page, mock);
});

test("phone: the file's actions are one list of equal rows under its details, Delete last and in red", async ({ page, mock }) => {
  await fileActionsList(page, mock, "phone");
});

test("phone: the history reads as a timeline, the date first, and its files download by that word", async ({ page, mock }) => {
  await historyTimeline(page, mock);
});

test("phone: Recently deleted, Conflict copies and Locks say what they are for under the path", async ({ page, mock }) => {
  await pagesSayWhatTheyAreFor(page, mock);
});

test("phone: an empty list says so in a dashed frame with an icon, readable in both themes", async ({ page, mock }) => {
  await emptyListsFramed(page, mock);
});

test("phone: the share's error has its icon and a way back to Files", async ({ page, mock }) => {
  await shareErrorWayBack(page, mock);
});

test("phone: a danger button is solid red in both themes", async ({ page, mock }) => {
  await dangerButtonSolid(page, mock);
});
