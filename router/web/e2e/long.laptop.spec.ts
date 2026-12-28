import { expect, test } from "./fixtures.ts";
import { anotherWidthKeepsTheLine, aReplyLeavesTheReaderAlone, aSlowProcessorKeepsUp, olderPagesKeepThePlace, onlyTheReplyIsDrawn, opensAtTheEnd } from "./long-cases.ts";

test.use({ ourSessions: true });

// A very long session at laptop size, 1440x900 (long-cases.ts).

test("laptop: 5,000 records open at the end, with one page of them", async ({ page, mock }) => {
  await opensAtTheEnd(page, mock);
});

test("laptop: older messages come while you scroll up, and what you read does not move", async ({ page, mock }) => {
  test.setTimeout(60_000);
  await olderPagesKeepThePlace(page, mock);
});

test("laptop: a narrower window keeps the line you read", async ({ page, mock }) => {
  await anotherWidthKeepsTheLine(page, mock, { width: 820, height: 900 });
});

test("laptop: a reply does not move who reads further up, and the way down says that it came", async ({ page, mock }) => {
  await aReplyLeavesTheReaderAlone(page, mock);
});

test("laptop: while a reply is written, only its own passage is drawn", async ({ page, mock }) => {
  await onlyTheReplyIsDrawn(page, mock);
});

test("laptop: with the processor four times slower a reply is still written frame by frame", async ({ page, mock, browserName }) => {
  test.skip(browserName !== "chromium", "only Chromium can slow its processor down");
  test.setTimeout(90_000);
  const took = await aSlowProcessorKeepsUp(page, mock);
  // A frame of an unhurried page is 17 ms, and here it measures 17 too. With other work on the same computer a reply
  // that is written still gets thirty frames a second, with no pause that the eye would take for a stop.
  expect(took.written).toBeLessThan(34);
  expect(took.longest).toBeLessThan(250);
  expect(took.turned).toBeLessThan(120);
});
