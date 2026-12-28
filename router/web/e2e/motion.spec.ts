import type { Page } from "@playwright/test";
import { expect, openSignedIn, test } from "./fixtures.ts";
import { PHONE } from "./look.ts";
import { SCENE } from "./mock/home.ts";
import { NS } from "./mock/ids.ts";

// What moves between two screens, under a finger (contracts/DECISIONS.md D-411), and the phone's keyboard, in both phone
// browsers. motion.laptop.spec.ts has the mouse.

test.use({ ourSessions: true, viewport: PHONE });

const tabs = (page: Page) => page.getByRole("navigation", { name: "Main" });
const slot = (page: Page, name: string) => page.locator(`[data-slot="${name}"]`);

/** Writes down each view transition the page starts: which way it goes. Also every error that nothing caught. */
async function watchMotion(page: Page): Promise<{ motions: () => Promise<string[]>; settled: () => Promise<void>; errors: string[] }> {
  const errors: string[] = [];
  page.on("pageerror", (e) => errors.push(String(e)));
  await page.addInitScript(() => {
    const seen: string[] = [];
    let running = 0;
    Object.defineProperty(window, "__motions", { value: seen });
    Object.defineProperty(window, "__running", { get: () => running });
    const doc = document as unknown as { startViewTransition?: (update: () => void) => { finished: Promise<void> } };
    const start = doc.startViewTransition?.bind(document);
    if (!start) return;
    doc.startViewTransition = (update) => {
      seen.push(document.documentElement.dataset.motion ?? "");
      running++;
      const t = start(update);
      const done = () => void running--;
      t.finished.then(done, done);
      return t;
    };
  });
  return {
    motions: () => page.evaluate(() => (window as unknown as { __motions: string[] }).__motions.splice(0)),
    settled: () => expect.poll(() => page.evaluate(() => (window as unknown as { __running: number }).__running)).toBe(0),
    errors,
  };
}

test("phone: a deeper screen comes from the right, the way back from the left, and places fade", async ({ page, mock }) => {
  const watch = await watchMotion(page);
  await mock.home("busy");
  await openSignedIn(page, mock);
  await expect(slot(page, "home-recent")).toBeVisible();
  expect(await page.evaluate(() => matchMedia("(pointer: coarse)").matches), "a finger").toBe(true);
  // The first screen just stands there.
  expect(await watch.motions()).toEqual([]);

  await tabs(page).getByRole("link", { name: "Projects" }).click();
  await expect(slot(page, "projects-screen")).toBeVisible();
  await watch.settled();
  expect(await watch.motions()).toEqual(["fade"]);
  await slot(page, "project-row").filter({ hasText: "shop" }).getByRole("link").click();
  await expect(slot(page, "project-screen")).toBeVisible();
  await watch.settled();
  expect(await watch.motions()).toEqual(["forward"]);
  // The two tabs of a project stand beside each other.
  await slot(page, "project-tabs").getByRole("link", { name: "Files" }).click();
  await expect(slot(page, "files-screen")).toBeVisible();
  await watch.settled();
  expect(await watch.motions()).toEqual(["fade"]);
  await page.goto(`/#/p/${NS}?root=shop`);
  await watch.settled();
  await watch.motions();
  await page.getByRole("link", { name: "Back" }).click();
  await expect(slot(page, "projects-screen")).toBeVisible();
  await watch.settled();
  expect(await watch.motions()).toEqual(["back"]);
  // What an open sheet or the same screen with a file open does is not another screen.
  await page.goto(`/#/projects?doc=${NS}%3Ashop%2FREADME.md`);
  await expect(slot(page, "doc-view")).toBeVisible();
  expect(await watch.motions()).toEqual([]);
  // Nothing of a transition stays behind.
  expect(await page.evaluate(() => document.documentElement.dataset.motion ?? null)).toBeNull();
  expect(watch.errors).toEqual([]);
});

test("phone: from one place to another the tabs stand still; they fade only where they go or come", async ({ page, mock }) => {
  const watch = await watchMotion(page);
  await mock.home("busy");
  await openSignedIn(page, mock, "/#/machines");
  await expect(slot(page, "machines-screen")).toBeVisible();
  await page.addStyleTag({ content: ":root { --motion-enter: 1s; --motion-back: 1s; --motion-fast: 1s; }" });
  /** What moves right now: the pictures of the old and the new screen, and the tabs' where they do. */
  const moving = () => page.evaluate(() => document.getAnimations().flatMap((a) => (a.effect as KeyframeEffect).pseudoElement ?? []).filter((name) => name.startsWith("::view-transition")).sort());
  await tabs(page).getByRole("link", { name: "Projects" }).click();
  await expect.poll(moving).toEqual(["::view-transition-new(screen)", "::view-transition-old(screen)"]);
  await watch.settled();
  // A full screen has no tabs: theirs fade out. On the way back they fade in.
  await page.evaluate(() => (location.hash = "#/settings"));
  await expect.poll(moving).toEqual(["::view-transition-new(screen)", "::view-transition-old(screen)", "::view-transition-old(tabs)"]);
  await watch.settled();
  await page.evaluate(() => (location.hash = "#/projects"));
  await expect.poll(moving).toEqual(["::view-transition-new(screen)", "::view-transition-new(tabs)", "::view-transition-old(screen)"]);
  await watch.settled();
  expect(watch.errors).toEqual([]);
});

test("phone: a tap in the middle of a transition lands on the new screen", async ({ page, mock }) => {
  const watch = await watchMotion(page);
  await mock.home("busy");
  await openSignedIn(page, mock, "/#/projects");
  const row = slot(page, "project-row").filter({ hasText: "shop" }).getByRole("link");
  await expect(row).toBeVisible();
  // The gear of Projects and the arrow of a project stand in the same corner. A transition that takes a second leaves
  // no doubt that the tap comes in the middle of it.
  await page.addStyleTag({ content: ":root { --motion-enter: 1s; --motion-back: 1s; --motion-fast: 1s; }" });
  const gear = (await slot(page, "gear").boundingBox())!;
  for (let i = 0; i < 3; i++) {
    await row.click();
    await expect(slot(page, "project-screen")).toBeAttached();
    await page.waitForTimeout(100);
    expect(await page.evaluate(() => document.documentElement.dataset.motion)).toBe("forward");
    await page.touchscreen.tap(gear.x + gear.width / 2, gear.y + gear.height / 2);
    // Back to Projects, not to Settings.
    await expect(slot(page, "projects-screen")).toBeAttached();
    expect(await page.evaluate(() => location.hash)).toBe("#/projects");
    await watch.settled();
  }
  expect(watch.errors).toEqual([]);
});

test("phone: Back shows the list where it was left", async ({ page, mock }) => {
  const watch = await watchMotion(page);
  await mock.home("busy");
  await openSignedIn(page, mock);
  const scroller = page.locator('[data-slot="home-screen"] [data-slot="page-scroll"]');
  const top = () => scroller.evaluate((el) => Math.round(el.scrollTop));
  const row = slot(page, "home-recent").locator("[data-row-link]").first();
  await expect(row).toBeVisible();
  await scroller.evaluate((el) => void (el.scrollTop = 420));
  const left = await top();
  expect(left).toBeGreaterThan(200);
  const there = async () => {
    await expect(slot(page, "home-recent")).toBeVisible();
    await watch.settled();
    expect(await top()).toBe(left);
  };

  await row.click();
  await expect(slot(page, "session-screen")).toBeVisible();
  await page.goBack();
  await there();
  // The arrow in the app's own bar does the same. Where the browser says what came before, it goes back to that entry:
  // the history does not grow with every session that is looked at.
  const entries = await page.evaluate(() => history.length);
  for (let i = 0; i < 3; i++) {
    await row.click();
    await expect(slot(page, "session-screen")).toBeVisible();
    await watch.settled();
    await page.getByRole("link", { name: "Back" }).click();
    await there();
  }
  if (await page.evaluate(() => "navigation" in window)) expect(await page.evaluate(() => history.length)).toBe(entries);
});

test("phone: with reduced motion screens change at once, without a transition", async ({ page, mock }) => {
  const watch = await watchMotion(page);
  await page.emulateMedia({ reducedMotion: "reduce" });
  await mock.home("busy");
  await openSignedIn(page, mock);
  await tabs(page).getByRole("link", { name: "Projects" }).click();
  await expect(slot(page, "projects-screen")).toBeVisible();
  await slot(page, "project-row").first().getByRole("link").click();
  await expect(slot(page, "project-screen")).toBeVisible();
  expect(await watch.motions()).toEqual([]);
  expect(watch.errors).toEqual([]);
});

test("phone: addresses that change faster than the screens can move raise no error, and the last one shows", async ({ page, mock }) => {
  const watch = await watchMotion(page);
  await mock.home("busy");
  await openSignedIn(page, mock);
  await expect(slot(page, "home-recent")).toBeVisible();
  await page.evaluate(async (ns) => {
    for (const to of ["#/projects", `#/p/${ns}?root=shop`, `#/files/${ns}?path=shop`, "#/machines", "#/settings", "#/", "#/machines/hub"]) {
      location.hash = to;
      await new Promise((r) => setTimeout(r, 40));
    }
  }, NS);
  await expect(slot(page, "hub-page")).toBeVisible();
  await expect(slot(page, "screen")).toHaveCount(1);
  await watch.settled();
  expect(await page.evaluate(() => document.documentElement.dataset.motion ?? null)).toBeNull();
  expect(watch.errors).toEqual([]);
});

/** Safari and Chrome tell the page of the keyboard through `visualViewport` alone: a stand-in for it, and its height. */
async function withKeyboard(page: Page): Promise<(px: number) => Promise<void>> {
  await page.addInitScript(() => {
    const view = Object.assign(new EventTarget(), { width: innerWidth, height: innerHeight, offsetTop: 0, offsetLeft: 0, pageTop: 0, pageLeft: 0, scale: 1 });
    Object.defineProperty(window, "visualViewport", { value: view, configurable: true });
    Object.defineProperty(window, "__keyboard", {
      value: (px: number) => {
        view.height = innerHeight - px;
        view.dispatchEvent(new Event("resize"));
      },
    });
  });
  return async (px) => {
    await page.evaluate((h) => (window as unknown as { __keyboard: (px: number) => void }).__keyboard(h), px);
    // One frame, in which the page takes the new height.
    await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))));
  };
}

test("phone: with the keyboard up the prompt box stands on it, the newest message stays in sight, and a sheet ends there", async ({ page, mock }) => {
  const KEYBOARD = 336;
  const keyboard = await withKeyboard(page);
  await mock.home("busy");
  await openSignedIn(page, mock, `/#/s/${SCENE.checkout}`);
  const box = page.getByRole("textbox", { name: "Message" });
  const newest = page.getByText("a slow mail server never holds up a customer", { exact: false });
  await expect(newest).toBeVisible();
  const root = () => page.evaluate(() => ({ keyboard: document.documentElement.dataset.keyboard ?? null, height: document.documentElement.style.getPropertyValue("--app-height") }));
  const foot = async (what = box) => {
    const b = (await what.boundingBox())!;
    return b.y + b.height;
  };
  expect(await root()).toEqual({ keyboard: null, height: "" });
  await box.click();
  await keyboard(KEYBOARD);
  const edge = PHONE.height - KEYBOARD;
  expect(await root()).toEqual({ keyboard: "open", height: `${edge}px` });
  const shell = (await slot(page, "app-shell").boundingBox())!;
  expect([Math.round(shell.y), Math.round(shell.y + shell.height)]).toEqual([0, edge]);
  expect(await foot()).toBeLessThanOrEqual(edge);
  await expect(newest).toBeInViewport();
  expect(await foot(newest)).toBeLessThanOrEqual(edge);
  // It goes: the page has its height again.
  await box.blur();
  await keyboard(0);
  expect(await root()).toEqual({ keyboard: null, height: "" });

  // On a place the tabs make room, and a sheet with a field ends on the keyboard.
  await page.goto("/#/");
  await expect(tabs(page)).toBeVisible();
  await page.getByRole("button", { name: "New session" }).click();
  const sheet = page.getByRole("dialog", { name: "New session" });
  await expect(sheet).toBeVisible();
  await sheet.getByRole("textbox").last().click();
  await keyboard(KEYBOARD);
  await expect.poll(async () => Math.round(await foot(sheet))).toBeLessThanOrEqual(edge);
  expect(Math.round((await sheet.boundingBox())!.y)).toBeGreaterThanOrEqual(0);
});
