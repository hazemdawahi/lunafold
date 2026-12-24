import { approveAndStepUp, setup, signIn } from "./auth-cases.ts";
import { test } from "./fixtures.ts";
import { LAPTOP, TABLET } from "./look.ts";

// The screens before the app at laptop size, 1440x900, and on a tablet, 820x1180. The Playwright project
// "chromium-laptop" runs this file; auth.spec.ts has the phone.

test.describe("before sign-in", () => {
  test.use({ withCredential: false, viewport: LAPTOP });

  test("laptop: the sign-in screen is one column in the middle of the window, in both themes", async ({ page }) => {
    await signIn(page, "laptop");
  });

  test("laptop: the setup screen has a labelled field and the main button", async ({ page }) => {
    await setup(page, "laptop");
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
