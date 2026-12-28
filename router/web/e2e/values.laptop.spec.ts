import { expect, onBothSides, openSignedIn, test } from "./fixtures.ts";
import { shot, SHOTS_DIR } from "./kit-cases.ts";
import { COMPUTER, SERVER } from "./machines-cases.ts";
import { NS } from "./mock/ids.ts";
import { asksInTheChat, KEY, oneTapDoesBoth, startsWithout, theServersPage } from "./values-cases.ts";

// A project's values on a server at laptop size, 1440x900. The Playwright project "chromium-laptop" runs this file;
// values.spec.ts has the phone and the cases that do not depend on the size.

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("laptop: one tap and one prompt give a project its values and start the session", async ({ page, mock, authenticator }) => {
    await oneTapDoesBoth(page, mock, authenticator);
  });

  test("laptop: Start without them gives no yes", async ({ page, mock, authenticator }) => {
    await startsWithout(page, mock, authenticator);
  });

  test("laptop: a prompt in a session waits for the same yes", async ({ page, mock, authenticator }) => {
    await asksInTheChat(page, mock, authenticator);
  });
});

onBothSides(() => {
  test("laptop: a server's page gives the values, takes them back and shows their names", async ({ page, mock, authenticator }) => {
    await theServersPage(page, mock, authenticator);
  });
});

// `LF_SHOTS_DIR=<dir> npx playwright test e2e/values.laptop.spec.ts -g pictures` writes it.
test("pictures: the row on a server's page", async ({ page, mock }) => {
  test.skip(SHOTS_DIR === "", "LF_SHOTS_DIR=<dir> writes it");
  await page.emulateMedia({ colorScheme: "light" });
  await mock.projects([{ root: "shop", name: "shop" }, { root: "lunafold", name: "lunafold" }]);
  await mock.patchDevice("machine", { sealKey: KEY, name: "build-box" });
  const file = (root: string) => ({ spaceId: NS, root, name: ".env", names: ["DATABASE_URL", "STRIPE_KEY"], by: COMPUTER, at: 1, copies: [{ to: SERVER, version: 1, sealKey: KEY, by: COMPUTER, at: 1 }] });
  await mock.values({ files: [file("shop"), file("lunafold")], yeses: [{ project: { spaceId: NS, root: "shop" }, deviceId: SERVER }] });
  await openSignedIn(page, mock, `/#/machines/${SERVER}`);
  const values = page.getByRole("region", { name: "Values", exact: true });
  await expect(values.getByRole("listitem")).toHaveCount(2);
  await values.scrollIntoViewIfNeeded();
  await shot(page, "values-row-1440-light");
});
