import { onBothSides, test } from "./fixtures.ts";
import { aLongWaitSaysSo, anActionAnswersAtOnce, nothingJumps, opensWithTheLastLook, theHubGoesAway, theLastLookEnds, theLastLookHoldsNoWords } from "./loading-cases.ts";
import { PHONE } from "./look.ts";

// How the page loads, in both phone browsers. offline.spec.ts has the installed app without a network.

test.describe(() => {
  test.use({ viewport: PHONE });

  onBothSides(() => {
    test("phone: nothing jumps when it arrives, on any screen", async ({ page, mock, browserName }) => {
      test.skip(browserName !== "chromium", "only Chromium measures what moved");
      test.setTimeout(240_000);
      await nothingJumps(page, mock);
    });

    test("phone: the app opens with what it showed last time, and the hub's answer takes its place", async ({ page, mock }) => {
      await opensWithTheLastLook(page, mock);
    });

    test("the copy of the last look ends with the web session, in every tab", async ({ page, mock }) => {
      await theLastLookEnds(page, mock);
    });

    test("the copy of the last look holds no message, command, file, path, detail, passkey or browser", async ({ page, mock }) => {
      test.setTimeout(90_000);
      await theLastLookHoldsNoWords(page, mock);
    });

    test("phone: a wait of more than two seconds says what the page waits for", async ({ page, mock }) => {
      test.setTimeout(60_000);
      await aLongWaitSaysSo(page, mock);
    });

    test("phone: while the hub is away the page keeps what it shows, with one quiet line on every screen", async ({ page, mock }) => {
      test.setTimeout(60_000);
      await theHubGoesAway(page, mock);
    });
  });

  test.describe("with sessions of our own", () => {
    test.use({ ourSessions: true });

    test("phone: an action shows at once; when the hub refuses it is put back with one line", async ({ page, mock }) => {
      test.setTimeout(60_000);
      await anActionAnswersAtOnce(page, mock);
    });
  });
});
