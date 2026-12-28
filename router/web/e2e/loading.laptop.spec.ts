import { onBothSides, test } from "./fixtures.ts";
import { anActionAnswersAtOnce, nothingJumps, opensWithTheLastLook, theHubGoesAway } from "./loading-cases.ts";

// How the page loads beside the sidebar, at 1440x900.

onBothSides(() => {
  test("laptop: nothing jumps when it arrives, on any screen", async ({ page, mock }) => {
    test.setTimeout(240_000);
    await nothingJumps(page, mock);
  });

  test("laptop: the app opens with what it showed last time, and the hub's answer takes its place", async ({ page, mock }) => {
    await opensWithTheLastLook(page, mock);
  });

  test("laptop: while the hub is away the page keeps what it shows, with one quiet line on every screen", async ({ page, mock }) => {
    test.setTimeout(60_000);
    await theHubGoesAway(page, mock);
  });
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("laptop: an action shows at once; when the hub refuses it is put back with one line", async ({ page, mock }) => {
    test.setTimeout(60_000);
    await anActionAnswersAtOnce(page, mock);
  });
});
