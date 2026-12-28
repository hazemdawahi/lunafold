import { devices } from "@playwright/test";
import { onBothSides, openSignedIn, scriptedAuthenticator, test } from "./fixtures.ts";
import { addAComputer, byItself, byKeyboard, pictures, strangeNames, twoComputers, twoPages, waitsOnHome, wrongNumbers } from "./join-computer-cases.ts";
import { shot, SHOTS_DIR } from "./kit-cases.ts";

// A new computer joins, at phone size in both phone browsers. join-computer.laptop.spec.ts has the laptop.

test.use({ viewport: { width: 390, height: 844 } });

onBothSides(() => {
  test("phone: the card comes by itself, and the number lets the computer in", async ({ page, mock, authenticator }) => {
    await byItself(page, mock, authenticator);
  });
});

test("phone: a wrong number asks for the new one, three times at most", async ({ page, mock }) => {
  await wrongNumbers(page, mock);
});

test("phone: closed it waits on Home, and Not mine ends it", async ({ page, mock }) => {
  await waitsOnHome(page, mock);
});

test("phone: two pages open, one answer", async ({ page, mock }) => {
  await twoPages(page, mock);
});

test("phone: the card with the keyboard and a screen reader", async ({ page, mock, browserName }) => {
  await byKeyboard(page, mock, browserName);
});

test("phone: another computer asked first, and Not mine takes a yes back", async ({ page, mock }) => {
  await twoComputers(page, mock);
});

test("phone: a name with markup is text, and two of one name are told apart", async ({ page, mock }) => {
  await strangeNames(page, mock);
});

test("phone: Add a computer shows the line by name, and one with a code after the unlock", async ({ page, mock, browserName }) => {
  await addAComputer(page, mock, browserName);
});

// `LF_SHOTS_DIR=<dir> npx playwright test e2e/join-computer.spec.ts -g pictures` writes them, as an iPhone shows them.
test("pictures at 390 px", async ({ browser, mock, baseURL, browserName }) => {
  test.skip(SHOTS_DIR === "" || browserName !== "webkit", "LF_SHOTS_DIR=<dir> writes them, in the iPhone (WebKit) project");
  test.setTimeout(120_000);
  for (const scheme of ["dark", "light"] as const) {
    await mock.reset();
    const context = await browser.newContext({ viewport: { width: 390, height: 844 }, deviceScaleFactor: 2, hasTouch: true, colorScheme: scheme, baseURL: baseURL!, serviceWorkers: "block", userAgent: devices["iPhone 15"].userAgent });
    const page = await context.newPage();
    await scriptedAuthenticator(page);
    await openSignedIn(page, mock);
    await pictures(page, mock, (scene) => shot(page, `${scene}-390-${scheme}`));
    await context.close();
  }
});
