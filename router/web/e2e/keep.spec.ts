import { test } from "./fixtures.ts";
import { closedPage, eachAnswer, fromItsPage, onItsWay, oneTap, pictures, rememberedToo, slowAnswer, whereEachIs, whichComputer, withKeys } from "./keep-cases.ts";
import { PHONE, SHOTS_DIR, wantsWidth } from "./look.ts";

// Where each project is, and keeping one on one computer, at phone size (keep-cases.ts says what each case holds).

test.use({ viewport: PHONE });

test("phone: each project says where it is, and private ones are a number", async ({ page, mock }) => {
  test.setTimeout(60_000);
  await whereEachIs(page, mock);
});

test("phone: a closed project can be read and not changed", async ({ page, mock }) => {
  await closedPage(page, mock);
});

test("phone: one tap keeps a project on the one computer", async ({ page, mock }) => {
  await oneTap(page, mock);
});

test("phone: with several computers one more tap says which", async ({ page, mock }) => {
  await whichComputer(page, mock);
});

test("phone: each answer of the computer in its words", async ({ page, mock }) => {
  test.setTimeout(60_000);
  await eachAnswer(page, mock);
});

test("phone: a click that is not finished says so where the project is", async ({ page, mock }) => {
  test.setTimeout(60_000);
  await onItsWay(page, mock);
});

test("phone: the answer comes also when the menu was closed", async ({ page, mock }) => {
  await slowAnswer(page, mock);
});

test("phone: the menu with the keyboard alone", async ({ page, mock }) => {
  await withKeys(page, mock);
});

test("phone: the project's own page stays", async ({ page, mock }) => {
  await fromItsPage(page, mock);
});

test("phone: the copy of last time has them too", async ({ page, mock }) => {
  test.setTimeout(60_000);
  await rememberedToo(page, mock);
});

test("phone: pictures of the list, the menu and an answer", async ({ page, mock, browserName }) => {
  test.skip(!SHOTS_DIR || !wantsWidth(PHONE.width), "set LF_SHOTS_DIR to write them");
  test.setTimeout(120_000);
  await pictures(page, mock, browserName);
});
