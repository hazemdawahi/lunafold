import { onBothSides, openSignedIn, test } from "./fixtures.ts";
import { settled, shot, SHOTS_DIR } from "./kit-cases.ts";
import {
  answeredElsewhere,
  asksAfterItWasLeft,
  asksInTheChat,
  card,
  HOOKS,
  namesTheOtherPasskey,
  noRowWithoutValues,
  onAllMyMachines,
  oneTapDoesBoth,
  startInDocs,
  startsWithout,
  theSecondRequestFails,
  theServerHasANewKey,
  thePromptIsClosed,
  theServersPage,
  withoutANetwork,
  withValues,
} from "./values-cases.ts";

// A project's values on a server at phone size, 390x844, in both phone browsers. values.laptop.spec.ts has the laptop.

test.use({ viewport: { width: 390, height: 844 } });

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("phone: one tap and one prompt give a project its values and start the session", async ({ page, mock, authenticator }) => {
    await oneTapDoesBoth(page, mock, authenticator);
  });

  test("phone: Start without them gives no yes", async ({ page, mock, authenticator }) => {
    await startsWithout(page, mock, authenticator);
  });

  test("when the start fails after the yes, the next tap asks for nothing", async ({ page, mock, authenticator }) => {
    await theSecondRequestFails(page, mock, authenticator);
  });

  test("On all my machines is another yes, for every machine", async ({ page, mock, authenticator }) => {
    await onAllMyMachines(page, mock, authenticator);
  });

  test("a prompt that was closed changes nothing", async ({ page, mock }) => {
    await thePromptIsClosed(page, mock);
  });

  test("the card names the phone or computer whose passkey it needs", async ({ page, mock }) => {
    await namesTheOtherPasskey(page, mock);
  });

  test("a server with a new key says so, and the yes is for that key", async ({ page, mock, authenticator }) => {
    await theServerHasANewKey(page, mock, authenticator);
  });

  test("a card that another device answered goes away", async ({ page, mock, authenticator }) => {
    await answeredElsewhere(page, mock, authenticator);
  });

  test("without a network the card stays and says why", async ({ page, mock }) => {
    await withoutANetwork(page, mock);
  });

  test("a start that was left asks in a sheet of its own", async ({ page, mock, authenticator }) => {
    await asksAfterItWasLeft(page, mock, authenticator);
  });

  test("phone: a prompt in a session waits for the same yes", async ({ page, mock, authenticator }) => {
    await asksInTheChat(page, mock, authenticator);
  });
});

onBothSides(() => {
  test("phone: a server's page gives the values, takes them back and shows their names", async ({ page, mock, authenticator }) => {
    await theServersPage(page, mock, authenticator);
  });
});

test("no row stands where no project has values", async ({ page, mock }) => {
  await noRowWithoutValues(page, mock);
});

// `LF_SHOTS_DIR=<dir> npx playwright test e2e/values.spec.ts -g pictures --project=webkit-iphone` writes it.
test("pictures: the card on an iPhone", async ({ page, mock, browserName }) => {
  test.skip(SHOTS_DIR === "" || browserName !== "webkit", "LF_SHOTS_DIR=<dir> writes it, in the iPhone (WebKit) project");
  await page.emulateMedia({ colorScheme: "dark" });
  await withValues(mock, [HOOKS]);
  await openSignedIn(page, mock);
  await startInDocs(page);
  await settled(card(page));
  await shot(page, "values-card-390-dark");
});
