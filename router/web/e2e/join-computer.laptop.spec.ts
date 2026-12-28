import { devices } from "@playwright/test";
import { onBothSides, openSignedIn, scriptedAuthenticator, test } from "./fixtures.ts";
import { addAComputer, byItself, byKeyboard, pictures, strangeNames, twoComputers, twoPages, waitsOnHome, wrongNumbers } from "./join-computer-cases.ts";
import { shot, SHOTS_DIR } from "./kit-cases.ts";

// A new computer joins, at laptop size, 1440x900 (the project "chromium-laptop"). join-computer.spec.ts has the phone.

onBothSides(() => {
  test("laptop: the card comes by itself, and the number lets the computer in", async ({ page, mock, authenticator }) => {
    await byItself(page, mock, authenticator);
  });
});

test("laptop: a wrong number asks for the new one, three times at most", async ({ page, mock }) => {
  await wrongNumbers(page, mock);
});

test("laptop: closed it waits on Home, and Not mine ends it", async ({ page, mock }) => {
  await waitsOnHome(page, mock);
});

test("laptop: two pages open, one answer", async ({ page, mock }) => {
  await twoPages(page, mock);
});

test("laptop: the card with the keyboard and a screen reader", async ({ page, mock, browserName }) => {
  await byKeyboard(page, mock, browserName);
});

test("laptop: another computer asked first, and Not mine takes a yes back", async ({ page, mock }) => {
  await twoComputers(page, mock);
});

test("laptop: a name with markup is text, and two of one name are told apart", async ({ page, mock }) => {
  await strangeNames(page, mock);
});

test("laptop: Add a computer shows the line by name, and one with a code after the unlock", async ({ page, mock, browserName }) => {
  await addAComputer(page, mock, browserName);
});

// `LF_SHOTS_DIR=<dir> npx playwright test e2e/join-computer.laptop.spec.ts -g pictures` writes them, as a Mac shows them.
test("pictures at 1440 px", async ({ browser, mock, baseURL }) => {
  test.skip(SHOTS_DIR === "", "LF_SHOTS_DIR=<dir> writes them");
  test.setTimeout(120_000);
  for (const scheme of ["dark", "light"] as const) {
    await mock.reset();
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, colorScheme: scheme, baseURL: baseURL!, serviceWorkers: "block", userAgent: devices["Desktop Safari"].userAgent });
    const page = await context.newPage();
    await scriptedAuthenticator(page);
    await openSignedIn(page, mock);
    await pictures(page, mock, (scene) => shot(page, `${scene}-1440-${scheme}`));
    await context.close();
  }
});
