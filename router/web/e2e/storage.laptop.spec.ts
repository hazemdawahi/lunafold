import { onBothSides, test } from "./fixtures.ts";
import { LAPTOP, SHOTS_DIR } from "./look.ts";
import { addsStorage, almostFullAndRaise, comesBack, fullToTheEnd, keepsItWithOneTap, keepsTheFocus, neverForLess, pictures, refuses, theCard, theLimit, twoTabs } from "./storage-cases.ts";

// A hub without room for all his work, beside the sidebar. The Playwright project "chromium-laptop" runs this file;
// storage.spec.ts has the phone.

test.use({ viewport: LAPTOP });

onBothSides(() => {
  test("Home asks where the rest goes, with two buttons that say what they mean", ({ page, mock, browserName }) => theCard(page, mock, browserName));
});
test("Add storage has the line for his computer, and goes when the storage is there", ({ page, mock }) => addsStorage(page, mock));
onBothSides(() => {
  test("Keep it on my machines takes one click, also with a slow hub, and holds after a reload", ({ page, mock }) => keepsItWithOneTap(page, mock));
});
test("the card comes back when the hub did not take it", ({ page, mock }) => comesBack(page, mock));
test("an answer in one tab is an answer in the other", ({ page, mock }) => twoTabs(page, mock));
onBothSides(() => {
  test("the focus goes on at the title when the card goes", ({ page, mock }) => keepsTheFocus(page, mock));
});
test("an older or a small hub, a used-up day and a move show no card", ({ page, mock }) => neverForLess(page, mock));
test("a hub that is almost full asks too, and a full bucket asks for a higher limit", ({ page, mock }) => almostFullAndRaise(page, mock));
onBothSides(() => {
  test("a hub that takes nothing more asks again, with what helps alone", ({ page, mock }) => fullToTheEnd(page, mock));
});
test("a bucket that refuses needs the owner, with the way to Cloudflare's billing page", ({ page, mock }) => refuses(page, mock));
test("the storage limit ends where the storage does, and says what more of R2 costs", ({ page, mock }) => theLimit(page, mock));

test("pictures", async ({ page, mock }) => {
  test.skip(!SHOTS_DIR, "LF_SHOTS_DIR is not set");
  await pictures(page, mock, LAPTOP);
});
