import { test } from "./fixtures.ts";
import { everyLine, oneTouchForTheWholeJoin, theHour, tryPasskey } from "./computer-values-cases.ts";

// The values on the owner's computers and his own key at laptop size, 1440x900. The Playwright project "chromium-laptop" runs
// this file; computer-values.spec.ts has the phone and the cases that do not depend on the size.

test("laptop: a computer's page counts what is there and names what waits", async ({ page, mock }) => {
  test.slow();
  await everyLine(page, mock);
});

test("laptop: the hour of a new place, Stop and Remove", async ({ page, mock }) => {
  await theHour(page, mock);
});

test.describe("a passkey with prf", () => {
  test.use({ prf: true, withCredential: false });

  test("laptop: one touch lets a computer in and brings every value", async ({ page, mock, authenticator }) => {
    await oneTouchForTheWholeJoin(page, mock, authenticator);
  });

  test("laptop: the trial page says that it can", async ({ page, mock, authenticator }) => {
    await tryPasskey(page, mock, authenticator, true);
  });
});
