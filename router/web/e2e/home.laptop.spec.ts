import { expect, leaveApp, openSignedIn, test } from "./fixtures.ts";
import { answeredOneByOne, dailyTasks, firstDay, firstSessionOpens, firstSessionStays, homeOverview, homeParts, nothingMovesUnderAFinger, readsOnTheGround, realRequests, rowsKeepTheirPlaces, sleepCard, titlesShowWhole, wakesTheComputer } from "./home-cases.ts";
import { LAPTOP, PHONE, shot, SHOTS_DIR, TABLET, wantsWidth, wholeShot } from "./look.ts";

test.use({ ourSessions: true });

// Home beside the sidebar: one column in the middle of the room there is, at laptop size, 1440x900, on a tablet and in a
// small window. The Playwright project "chromium-laptop" runs this file; home.spec.ts has the phone.

test.describe("1440 wide", () => {
  test.use({ viewport: LAPTOP });

  test("Home is the overview beside the sidebar: what needs an answer, and where each session runs", async ({ page, mock, browserName }) => {
    await homeOverview(page, mock, browserName);
  });

  test("a session's title shows whole on its row, with what it does now and where", async ({ page, mock }) => {
    await titlesShowWhole(page, mock);
  });

  test("allowing, answering, opening and moving take two clicks at most from Home, and each shows at once", async ({ page, mock }) => {
    test.setTimeout(60_000);
    await dailyTasks(page, mock);
  });

  test("a session whose computer sleeps goes on somewhere else with one click, and never by itself", async ({ page, mock }) => {
    await sleepCard(page, mock);
  });

  test("a computer that sleeps where no other machine can go on is one card, with what helps", async ({ page, mock }) => {
    await wakesTheComputer(page, mock);
  });

  test("nothing moves away under the pointer, and the second of two quick clicks allows nothing", async ({ page, mock }) => {
    await nothingMovesUnderAFinger(page, mock);
  });

  test("a question with its choices, a change to a file and a plan are read and answered on their card", async ({ page, mock }) => {
    test.setTimeout(90_000);
    await realRequests(page, mock);
  });

  test("projects and rows keep their places while sessions take turns in being the newest", async ({ page, mock }) => {
    await rowsKeepTheirPlaces(page, mock);
  });

  test("everything that needs the owner is on one page, opens one at a time and is answered with the keyboard too", async ({ page, mock, browserName }) => {
    test.setTimeout(90_000);
    await answeredOneByOne(page, mock, browserName);
  });

  test("the words of Home read on the ground and on its panels, light and dark", async ({ page, mock }) => {
    await mock.home("busy");
    await openSignedIn(page, mock);
    const { main, open } = homeParts(page);
    await expect(open).toContainText("npm run bench -- search");
    await readsOnTheGround(page, main, "a busy day");
    await main.locator('[data-slot="page-scroll"]').evaluate((el) => el.scrollTo(0, 99_999));
    await readsOnTheGround(page, main, "at the end");
    await mock.home("first");
    await page.reload();
    await expect(main.getByRole("heading", { level: 1 })).toHaveText("No sessions yet.");
    await readsOnTheGround(page, main, "the first day");
  });
});

test.describe("tablet", () => {
  test.use({ viewport: TABLET });

  test("Home is one column beside the strip of icons, with when and where beside each title", async ({ page, mock, browserName }) => {
    await homeOverview(page, mock, browserName);
  });
});

test.describe("a narrow laptop window", () => {
  test.use({ viewport: { width: 1100, height: 800 } });

  test("Home beside the open sidebar is one column", async ({ page, mock, browserName }) => {
    await homeOverview(page, mock, browserName);
  });
});

test.describe("pictures of Home", () => {
  test.use({ deviceScaleFactor: 2 });

  // `LF_SHOTS_DIR=<dir> npx playwright test home.laptop -g pictures` writes them at 390, 820 and 1440 px, dark and light.
  test("a busy day, a quiet one and the first one, and the page of what needs the owner", async ({ page, mock }) => {
    test.skip(SHOTS_DIR === "", "LF_SHOTS_DIR=<dir> writes them");
    test.setTimeout(420_000);
    for (const size of [PHONE, TABLET, LAPTOP].filter((s) => wantsWidth(s.width))) {
      for (const scheme of ["dark", "light"] as const) {
        const name = (scene: string) => `${scene}-${size.width}-${scheme}`;
        for (const scene of ["busy", "quiet", "first"] as const) {
          await leaveApp(page);
          await mock.reset();
          await page.context().clearCookies();
          await page.setViewportSize(size);
          await page.emulateMedia({ colorScheme: scheme });
          await mock.home(scene);
          await openSignedIn(page, mock);
          await expect(page.locator('[data-slot="home-machines"]')).toBeVisible();
          await shot(page, name(`home-${scene}`));
          await wholeShot(page, name(`home-${scene}-whole`), size);
          if (scene === "first") continue;
          await page.goto("/#/needs");
          await expect(page.locator('[data-slot="needs-screen"]')).toBeVisible();
          await shot(page, name(`needs-${scene}`));
        }
      }
    }
  });
});

test.describe("the first minutes", () => {
  test.use({ withCredential: false });

  test("laptop: says the one next step, from the seconds before the computer is there on", async ({ page, mock }) => {
    await firstDay(page, mock);
  });

  test("laptop: the first session opens by itself, once, and its reply appears as it is written", async ({ page, mock }) => {
    await firstSessionOpens(page, mock);
  });

  test("laptop: the first session stays closed when something else is open, and an old one always", async ({ page, mock }) => {
    await firstSessionStays(page, mock);
  });
});
