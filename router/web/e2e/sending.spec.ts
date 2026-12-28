import { test } from "./fixtures.ts";
import { PHONE } from "./look.ts";
import { aMessageOverAClosedPage, answeredInTheConversation, aSlowAnswer, allowInATunnel, anOldMessage, fifteenMinutes, noUnlockWithoutTheHub, signedOutInBetween, stopMeetsTheNextReply, theAnswerGotLost, theUnlockGotLost, twoTabsSendOnce } from "./sending-cases.ts";

// A tap that arrives, once (src/state/sending.ts), at phone size, 390x844, in both phone browsers.

test.use({ ourSessions: true, viewport: PHONE });

test("an Allow in a tunnel stays on its card and goes by itself when the hub is back", async ({ page, mock }) => {
  test.setTimeout(90_000);
  await allowInATunnel(page, mock);
});

test("an answer whose word got lost is asked again, and nothing says so", async ({ page, mock }) => {
  test.setTimeout(90_000);
  await theAnswerGotLost(page, mock);
});

test("an answer that takes long is said in the row, and its card does not come back", async ({ page, mock }) => {
  test.setTimeout(90_000);
  await aSlowAnswer(page, mock);
});

test("a message outlives the page that was closed, and arrives once", async ({ page, mock }) => {
  test.setTimeout(90_000);
  await aMessageOverAClosedPage(page, mock);
});

test("two tabs send an answer once", async ({ page, mock }) => {
  test.setTimeout(90_000);
  await twoTabsSendOnce(page, mock);
});

test("what was not sent goes with the sign-out", async ({ page, mock }) => {
  test.setTimeout(90_000);
  await signedOutInBetween(page, mock);
});

test("an Allow of 14:59 minutes ago is sent", async ({ page, mock }) => {
  test.setTimeout(90_000);
  await fifteenMinutes(page, mock, 14 * 60 + 59, true);
});

test("an Allow of 15:01 minutes ago is asked again", async ({ page, mock }) => {
  test.setTimeout(90_000);
  await fifteenMinutes(page, mock, 15 * 60 + 1, false);
});

test("a message older than a day comes back to the box", async ({ page, mock }) => {
  test.setTimeout(90_000);
  await anOldMessage(page, mock);
});

test("a Stop that is sent again leaves the next reply alone", async ({ page, mock }) => {
  test.setTimeout(90_000);
  await stopMeetsTheNextReply(page, mock);
});

test("a conversation asks no more for an answer that is on its way", async ({ page, mock }) => {
  test.setTimeout(90_000);
  await answeredInTheConversation(page, mock);
});

test("without the hub there is no unlock, and none opens by itself", async ({ page, mock }) => {
  test.setTimeout(90_000);
  await noUnlockWithoutTheHub(page, mock);
});

test("an unlock whose word got lost counts, with one look at his face", async ({ page, mock }) => {
  test.setTimeout(90_000);
  await theUnlockGotLost(page, mock);
});
