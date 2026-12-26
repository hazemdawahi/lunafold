import { expect, test as base, type FrameLocator, type Page } from "@playwright/test";
import { CHECKED, firstFiles } from "../folder.mjs";

// The demo as a visitor has it: the built folder, with the headers of the website (serve.mjs).

/** Every page of a test: no error in it, and no answer but from files of the demo. */
const test = base.extend<{ clean: { errors: string[] } }>({
  clean: [
    async ({ context, baseURL }, use) => {
      const errors: string[] = [];
      const answers: string[] = [];
      context.on("page", (page) => page.on("pageerror", (e) => errors.push(String(e))));
      context.on("console", (m) => m.type() === "error" && errors.push(m.text()));
      context.on("response", (r) => answers.push(`${r.request().method()} ${r.status()} ${r.url()}`));
      await use({ errors });
      expect(errors).toEqual([]);
      expect(answers.filter((one) => !one.startsWith(`GET 200 ${baseURL}/demo/`) && !/^GET 200 (blob|data):/.test(one))).toEqual([]);
    },
    { auto: true },
  ],
});

const button = (at: Page | FrameLocator, name: string) => at.getByRole("button", { name, exact: true });
const step = (page: Page) => page.locator("[aria-current=step]");
/** One of the three things on the page, as a visitor of this window sees it. */
const tapContinue = (page: Page) => expect(step(page)).toContainText("Tap Continue on gpu-box");

async function open(page: Page): Promise<FrameLocator> {
  await page.goto("/demo/");
  const app = page.frameLocator("iframe");
  await expect(button(app, "Yes")).toBeVisible();
  await expect(step(page)).toContainText("Answer Claude");
  return app;
}
const openSession = async (app: FrameLocator) => {
  await app.getByText("Build the demo page", { exact: true }).filter({ visible: true }).first().click();
  await expect(app.getByRole("textbox", { name: /Message/ })).toBeVisible();
};
/** The page that Claude built, from its line in the open session. */
async function openItsPage(app: FrameLocator): Promise<void> {
  await app.getByText("Edited index.html").click();
  await app.getByRole("link", { name: "Open index.html" }).click();
  await expect(app.getByText('<input type="search" autofocus>')).toBeVisible();
}
/** Lines of the console that the browser itself wrote about a refusal, and no other. */
function onlySaid(clean: { errors: string[] }, words: RegExp): void {
  expect(clean.errors.filter((e) => !words.test(e))).toEqual([]);
  clean.errors.length = 0;
}
const goTo = (app: FrameLocator, hash: string) => app.locator("html").evaluate((_, to) => void (location.hash = to), hash);

for (const colorScheme of ["light", "dark"] as const) {
  test(`the three things, one after the other (${colorScheme})`, async ({ page }) => {
    await page.emulateMedia({ colorScheme });
    const app = await open(page);
    expect(await app.locator("html").evaluate(() => matchMedia("(prefers-color-scheme: dark)").matches)).toBe(colorScheme === "dark");
    await button(app, "Yes").click();
    await expect(step(page)).toContainText("Close your laptop");
    await button(page, "Close your laptop").click();
    await tapContinue(page);
    await expect(button(page, "Open your laptop")).toBeVisible();
    await expect(app.getByText("MacBook Air is asleep.")).toBeVisible();
    await button(app, "Continue on gpu-box").click();
    await expect(step(page)).toContainText("That's it.");
    await expect(page.getByRole("link", { name: "set it up" })).toHaveAttribute("href", "/docs/setup");
    await openSession(app);
    await expect(app.getByText("I'm on gpu-box now, with the same files and our whole conversation. The demo page is ready.")).toBeVisible();
  });
}

test("a visitor who closes the laptop first is asked again on the server", async ({ page }) => {
  const app = await open(page);
  await openSession(app);
  await button(page, "Close your laptop").click();
  await tapContinue(page);
  await button(app, "Continue on gpu-box").click();
  await expect(step(page)).toContainText("That's it.");
  await expect(app.getByText("I still need your yes for the commit.")).toBeVisible();
  await button(app, "Yes").click();
  await expect(app.getByText("Committed. The demo page is ready.")).toBeVisible();
});

test("an opened laptop goes on by itself, and Start over begins again", async ({ page }) => {
  const app = await open(page);
  await openSession(app);
  await button(app, "No").click();
  await expect(app.getByText("All right, no commit.")).toBeVisible();
  await button(page, "Close your laptop").click();
  await tapContinue(page);
  await button(page, "Open your laptop").click();
  await expect(step(page)).toContainText("Close your laptop");
  await expect(app.getByText("I'm back on MacBook Air, with the same files and our whole conversation.")).toBeVisible();
  await button(page, "Close your laptop").click();
  await tapContinue(page);
  await button(page, "Start over").click();
  await expect(step(page)).toContainText("Answer Claude");
  await expect(button(page, "Close your laptop")).toBeEnabled();
  await expect(app.getByRole("heading", { name: "My workspace" })).toBeVisible();
  await expect(button(app, "Yes")).toBeVisible();
});

test("a message of the visitor gets the answer that no agent runs here", async ({ page }) => {
  const app = await open(page);
  await app.getByText("Train the search model", { exact: true }).filter({ visible: true }).first().click();
  const words = app.getByRole("textbox", { name: /Message/ });
  await words.fill("Make the button blue.");
  await words.press("ControlOrMeta+Enter");
  await expect(app.getByText("This is a simulation, so no agent runs here. With Lunafold, Codex would work on this in your project.")).toBeVisible({ timeout: 25_000 });
  await expect(app.getByText(/ran the tests|updated one file|42 tests/)).toHaveCount(0);
});

test("a visitor who turns the network off has all of it", async ({ page, context, clean }) => {
  const [came, missed, onTheWay] = [[] as string[], [] as string[], new Set<string>()];
  page.on("request", (r) => r.url().startsWith("http") && onTheWay.add(r.url()));
  page.on("requestfinished", (r) => {
    onTheWay.delete(r.url());
    came.push(r.url());
  });
  page.on("requestfailed", (r) => missed.push(r.url()));
  const app = await open(page);
  // What the page still loads by itself: the app's other screens, and a part for each first tap.
  const parts = ["chat", "openCards", "BigFilesLine", "newSession", "projects", "machines", "files", "more", "ModePicker", "QuestionDialog", "SessionActions", "StepDetails", "FirstReply", "Suggest", "doc"];
  await expect.poll(() => [...parts.filter((part) => !came.some((url) => url.includes(`/${part}-`))), ...onTheWay]).toEqual([]);
  await context.setOffline(true);
  await openSession(app);
  await openItsPage(app);
  for (const [hash, words] of [["#/machines", "My PC"], ["#/settings", "Notifications"], ["#/projects", "search-model"], ["#/", "May I run this command on MacBook Air?"]] as const) {
    await goTo(app, hash);
    await expect(app.getByText(words).filter({ visible: true }).first()).toBeVisible();
    await expect(app.getByText(/offline|failed to show/i)).toHaveCount(0);
  }
  await button(app, "Yes").click();
  await expect(step(page)).toContainText("Close your laptop");
  await button(page, "Close your laptop").click();
  await tapContinue(page);
  await button(app, "Continue on gpu-box").click();
  await expect(step(page)).toContainText("That's it.");
  await openSession(app);
  await expect(app.getByText("I'm on gpu-box now, with the same files and our whole conversation. The demo page is ready.")).toBeVisible();
  await expect(app.getByText(/offline|failed to show/i)).toHaveCount(0);
  // Only the colours of code are not there, and it shows without them.
  expect(missed.filter((url) => !/\/(highlight|dist)-[\w-]+\.js$/.test(url))).toEqual([]);
  onlySaid(clean, /^Failed to load resource/);
});

test("the browser refuses every connection", async ({ page, clean, request, baseURL }) => {
  await open(page);
  const before = (await (await request.get("/seen")).json()).length;
  // The same server under its other name: another address for the browser.
  const elsewhere = `${baseURL!.replace("localhost", "127.0.0.1")}/elsewhere`;
  const tryAll = async (elsewhere: string) => {
    const said = (go: () => Promise<unknown>) => go().then(() => "open", () => "refused");
    const worker = new Worker("/demo/worker.js");
    const socket = () =>
      new Promise((yes, no) => {
        const s = new WebSocket(`ws://${location.host}/v1/viewer`);
        s.onopen = yes;
        s.onerror = no;
        s.onclose = no;
      });
    navigator.sendBeacon("/v1/x", "words");
    return {
      fetch: await said(() => fetch("/v1/x")),
      elsewhere: await said(() => fetch(elsewhere, { mode: "no-cors" })),
      // In the app its socket is the hub's in the page: the browser's own is tried in the page around it.
      socket: window.top === window ? await said(socket) : "refused",
      worker: await new Promise((yes) => (worker.onmessage = (e) => yes(e.data))),
      picture: await said(() => new Promise((yes, no) => {
        addEventListener("securitypolicyviolation", (e) => e.effectiveDirective === "img-src" && no());
        const img = new Image();
        img.onload = yes;
        img.src = elsewhere;
      })),
    };
  };
  const refused = { fetch: "refused", elsewhere: "refused", socket: "refused", worker: "refused", picture: "refused" };
  expect(await page.evaluate(tryAll, elsewhere)).toEqual(refused);
  expect(await page.frame({ url: /\/demo\/app\/$/ })!.evaluate(tryAll, elsewhere)).toEqual(refused);
  const asked: string[] = (await (await request.get("/seen")).json()).slice(before);
  expect(asked.filter((one) => !one.startsWith("GET /demo/"))).toEqual([]);
  onlySaid(clean, /Content.Security.Policy|Content-Security-Policy|access control checks|Refused to|NetworkError|Beacon API/i);
});

test("nothing stays: no cookie, no store, no service worker, and a reload starts clean", async ({ page, context }) => {
  await page.goto("/demo/");
  await page.evaluate(() => localStorage.setItem("lunafold.theme", "the website's own"));
  const app = await open(page);
  await button(app, "Yes").click();
  await expect(step(page)).toContainText("Close your laptop");
  const inApp = await app.locator("html").evaluate(async () => ({
    worker: "serviceWorker" in navigator,
    // The visitor's own passkeys are never asked for: this answers without a window.
    passkey: (await navigator.credentials.get({ publicKey: { challenge: new Uint8Array(32) } }))?.type,
  }));
  expect(inApp).toEqual({ worker: false, passkey: "public-key" });

  // Words that were typed and not saved are there as long as the page is, and never on the visitor's disk.
  await openSession(app);
  await openItsPage(app);
  await app.getByRole("link", { name: "Edit", exact: true }).click();
  await app.getByRole("textbox", { name: "File content" }).click();
  await page.keyboard.type("words of the visitor ");
  await expect(button(app, "Save")).toBeEnabled();
  await app.getByRole("link", { name: "Back", exact: true }).last().click();
  await expect(app.getByText("You have changes here that are not saved")).toBeVisible();
  expect(await page.evaluate(() => indexedDB.databases())).toEqual([]);

  // A second tab has a world of its own.
  const other = await context.newPage();
  await open(other);
  await expect(step(page)).toContainText("Close your laptop");
  await other.close();

  expect(await context.cookies()).toEqual([]);
  expect(await page.evaluate(() => ({ ...localStorage }))).toEqual({ "lunafold.theme": "the website's own" });
  expect(await page.evaluate(() => navigator.serviceWorker?.getRegistrations().then((all) => all.length))).toBe(0);
  await page.reload();
  await expect(button(app, "Yes")).toBeVisible();
  await expect(step(page)).toContainText("Answer Claude");
});

test("the app alone leads to the page that says what it is", async ({ page }) => {
  for (const address of ["/demo/app/", "/demo/app"]) {
    await page.goto(address);
    await expect(page).toHaveURL(/\/demo\/$/);
    await expect(page).toHaveTitle("Lunafold simulation");
    await expect(page.locator("iframe")).toHaveAttribute("title", "Lunafold web app (simulated)");
    await expect(button(page.frameLocator("iframe"), "Yes")).toBeVisible();
  }
});

test("the app in the frame of another website leads there too, on a host without the headers", async ({ page, clean, baseURL }) => {
  await page.route("**/demo/**", async (route) => {
    const response = await route.fetch();
    const { "x-frame-options": _frame, "content-security-policy": _policy, ...headers } = response.headers();
    await route.fulfill({ response, headers });
  });
  await page.setContent(`<iframe src="${baseURL}/demo/app/" width="390" height="800"></iframe>`);
  await expect(page.frameLocator("iframe").getByText("This is a simulation.", { exact: true })).toBeVisible();
  // WebKit says that the frame may not look at the page around it.
  onlySaid(clean, /^Blocked a frame with origin/);
});

test("while the app loads, the page says what comes first", async ({ page }) => {
  // The app never comes.
  await page.route("**/demo/app/", () => {});
  await page.goto("/demo/", { waitUntil: "commit" });
  await expect(step(page)).toContainText("Answer Claude");
  await expect(button(page, "Close your laptop")).toBeDisabled();
});

test("the line is in view at every size, beside the app and never on it", async ({ page }) => {
  await open(page);
  for (const [width, height] of [[195, 422], [320, 568], [390, 844], [844, 390], [768, 1024], [1366, 650], [1440, 900]] as const) {
    await page.setViewportSize({ width, height });
    const line = page.getByText("Nothing leaves this page.");
    await expect(line).toBeInViewport({ ratio: 1 });
    await expect(page.getByText("This is a simulation.", { exact: true })).toBeInViewport({ ratio: 1 });
    await expect(button(page, "Close your laptop")).toBeInViewport({ ratio: 1 });
    const app = (await page.locator("iframe").boundingBox())!;
    const side = (await page.locator("main").boundingBox())!;
    expect(side.y + side.height <= app.y + 1 || side.x + side.width <= app.x, `${width}: the page and the app stand beside each other`).toBe(true);
    expect(app.width).toBeLessThanOrEqual(width);
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    // A low window scrolls to the end of the app: the line stays.
    await page.evaluate(() => scrollTo(0, document.documentElement.scrollHeight));
    await expect(line).toBeInViewport({ ratio: 1 });
    await page.evaluate(() => scrollTo(0, 0));
  }
});

test("no screen shows test data or a word that is not for visitors, not even for a moment", async ({ page }) => {
  await page.addInitScript(() => {
    if (window.top === window) return;
    const lines = new Set<string>();
    Object.assign(window, { lines });
    setInterval(() => document.body?.innerText.split("\n").forEach((line) => lines.add(line)), 10);
  });
  const app = await open(page);
  const text = () => app.locator("body").innerText();
  for (const hash of ["#/", "#/projects", "#/machines", "#/settings", "#/more", "#/more/passkeys", "#/more/sessions", "#/more/app-passwords", "#/files", "#/new"]) {
    await goTo(app, hash);
    // The screen is there when its words stand still.
    let last = "";
    const still = async () => {
      const [before, now] = [last, await text()];
      last = now;
      return now === before && now.length > 40;
    };
    await expect.poll(still, { intervals: [500] }).toBe(true);
    if (hash === "#/machines") expect(["MacBook Air", "My PC", "gpu-box"].filter((name) => !last.includes(name))).toEqual([]);
  }
  const lines = await page.frame({ url: /\/demo\/app\// })!.evaluate(() => [...(window as unknown as { lines: Set<string> }).lines]);
  expect(lines.length).toBeGreaterThan(40);
  expect(lines.filter((line) => /build-box|Studio MacBook|\bfly\b|\w\.io\b|localhost|workers\.dev|\bbeta\b|\bchat\b|\u2014|undefined|\bNaN\b/i.test(line))).toEqual([]);
});

test("the first screen needs only the scripts that the check counts", async ({ page }) => {
  const counted = new Set(firstFiles(CHECKED).map((file) => `/demo/${file}`));
  await page.route(/\.js$/, (route) => {
    const path = new URL(route.request().url()).pathname;
    // The others never come.
    if (counted.has(path)) void route.continue();
  });
  await page.goto("/demo/", { waitUntil: "commit" });
  await expect(button(page.frameLocator("iframe"), "Yes")).toBeVisible();
});

test("without a script the page says so in one line", async ({ browser, baseURL }) => {
  const page = await browser.newPage({ javaScriptEnabled: false, viewport: { width: 1366, height: 768 } });
  await page.goto(`${baseURL}/demo/`);
  await expect(page.locator("body noscript p")).toBeVisible();
  await expect(page.locator("body noscript p")).toHaveText("The simulation needs JavaScript. Read about Lunafold instead.");
  await expect(page.getByRole("link", { name: "Read about Lunafold" })).toHaveAttribute("href", "/");
  await expect(page.locator("iframe")).toBeHidden();
  await expect(page.getByText("This is the app on your phone.")).toBeHidden();
  await expect(page.getByRole("button")).toHaveCount(0);
  await page.close();
});
