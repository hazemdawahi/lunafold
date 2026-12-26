import { test } from "./fixtures.ts";
import { bringsOnThePage, comesByItself, everyLine, nothingForOneComputer, oneTapBrings, oneTouchForTheWholeJoin, switchedOff, theHour, tryPasskey, withoutPrf } from "./computer-values-cases.ts";

// The values on the owner's computers and his own key at phone size, 390x844, in both phone browsers.
// computer-values.laptop.spec.ts has the laptop.

test.use({ viewport: { width: 390, height: 844 } });

test("phone: a computer's page counts what is there and names what waits", async ({ page, mock }) => {
  test.slow();
  await everyLine(page, mock);
});

test("phone: what is on its way comes by itself", async ({ page, mock }) => {
  await comesByItself(page, mock);
});

test("phone: with one computer there is no new word", async ({ page, mock }) => {
  await nothingForOneComputer(page, mock);
});

test("phone: one tap brings the values of a computer without a yes", async ({ page, mock, authenticator }) => {
  await oneTapBrings(page, mock, authenticator);
});

test("phone: the hour of a new place, Stop and Remove", async ({ page, mock }) => {
  await theHour(page, mock);
});

test("phone: a passkey without prf changes nothing", async ({ page, mock, authenticator }) => {
  await withoutPrf(page, mock, authenticator);
});

test("phone: the trial page says that a passkey without prf cannot", async ({ page, mock, authenticator }) => {
  await tryPasskey(page, mock, authenticator, false);
});

test.describe("a passkey with prf", () => {
  test.use({ prf: true, withCredential: false });

  test("phone: one touch lets a computer in and brings every value", async ({ page, mock, authenticator }) => {
    await oneTouchForTheWholeJoin(page, mock, authenticator);
  });

  test("phone: the computer's page opens the owner's key, and says when it cannot", async ({ page, mock, authenticator }) => {
    await bringsOnThePage(page, mock, authenticator);
  });

  test("phone: switched off, nothing asks for prf", async ({ page, mock, authenticator }) => {
    await switchedOff(page, mock, authenticator);
  });

  test("phone: the trial page says that it can, with the same mark each time", async ({ page, mock, authenticator }) => {
    await tryPasskey(page, mock, authenticator, true);
  });
});
