import { approveAndStepUp, knownHub, lostAnswer, setsUp, setup, signIn } from "./auth-cases.ts";
import { onBothSides, test } from "./fixtures.ts";
import { LAPTOP, TABLET } from "./look.ts";

// The screens before the app at laptop size, 1440x900, and on a tablet, 820x1180. The Playwright project
// "chromium-laptop" runs this file; auth.spec.ts has the phone.

test.describe("before sign-in", () => {
  test.use({ withCredential: false, viewport: LAPTOP });

  test("laptop: the sign-in screen is one column in the middle of the window, in both themes", async ({ page }) => {
    await signIn(page, "laptop");
  });

  test("laptop: the setup screen has one button and nothing to fill in", async ({ page }) => {
    await setup(page, "laptop");
  });

  test("laptop: the hub has a passkey: the sign-in with it comes first", async ({ page, mock }) => {
    await knownHub(page, mock, "laptop");
  });

  test("laptop: the answer to the new passkey gets lost, and the passkey signs in", async ({ page, mock }) => {
    await lostAnswer(page, mock);
  });

  test.describe("on a Mac", () => {
    test.use({ userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.1 Safari/605.1.15" });

    onBothSides(() => {
      test("one tap makes the passkey on the computer itself and opens Home", async ({ page, mock, authenticator }) => {
        await mock.reset({ fresh: true });
        await setsUp(page, mock, authenticator, "Touch ID", "Mac");
      });
    });
  });
});

test.describe(() => {
  test.use({ viewport: LAPTOP });

  test("laptop: the approve screen; its passkey dialog is in the middle, keeps the focus and gives it back", async ({ page, mock, browserName }) => {
    await approveAndStepUp(page, mock, "laptop", browserName);
  });
});

test.describe("tablet", () => {
  test.use({ viewport: TABLET });

  test.describe("before sign-in", () => {
    test.use({ withCredential: false });

    test("the sign-in screen is one column in the middle", async ({ page }) => {
      await signIn(page, "laptop");
    });
  });

  test("the approve screen is one column and its passkey dialog is in the middle", async ({ page, mock, browserName }) => {
    await approveAndStepUp(page, mock, "laptop", browserName);
  });
});
