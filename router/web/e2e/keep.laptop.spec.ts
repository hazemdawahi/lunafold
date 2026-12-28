import { test } from "./fixtures.ts";
import { closedPage, eachAnswer, fromItsPage, onItsWay, oneTap, pictures, rememberedToo, slowAnswer, whereEachIs, whichComputer, withKeys } from "./keep-cases.ts";
import { LAPTOP, SHOTS_DIR, wantsWidth } from "./look.ts";

// Where each project is, and keeping one on one computer, at laptop size (keep-cases.ts says what each case holds).

test.use({ viewport: LAPTOP });

test("laptop: each project says where it is, and private ones are a number", async ({ page, mock }) => {
  test.setTimeout(60_000);
  await whereEachIs(page, mock);
});

test("laptop: a closed project can be read and not changed", async ({ page, mock }) => {
  await closedPage(page, mock);
});

test("laptop: one tap keeps a project on the one computer", async ({ page, mock }) => {
  await oneTap(page, mock);
});

test("laptop: with several computers one more tap says which", async ({ page, mock }) => {
  await whichComputer(page, mock);
});

test("laptop: each answer of the computer in its words", async ({ page, mock }) => {
  test.setTimeout(60_000);
  await eachAnswer(page, mock);
});

test("laptop: a click that is not finished says so where the project is", async ({ page, mock }) => {
  test.setTimeout(60_000);
  await onItsWay(page, mock);
});

test("laptop: the answer comes also when the menu was closed", async ({ page, mock }) => {
  await slowAnswer(page, mock);
});

test("laptop: the menu with the keyboard alone", async ({ page, mock }) => {
  await withKeys(page, mock);
});

test("laptop: the project's own page stays", async ({ page, mock }) => {
  await fromItsPage(page, mock);
});

test("laptop: the copy of last time has them too", async ({ page, mock }) => {
  test.setTimeout(60_000);
  await rememberedToo(page, mock);
});

test("laptop: pictures of the list, the menu and an answer", async ({ page, mock, browserName }) => {
  test.skip(!SHOTS_DIR || !wantsWidth(LAPTOP.width), "set LF_SHOTS_DIR to write them");
  test.setTimeout(120_000);
  await pictures(page, mock, browserName);
});
