import type { Page } from "@playwright/test";
import { expect, openSignedIn, test, type MockClient } from "./fixtures.ts";
import { tabKey } from "./kit-cases.ts";
import { DEMO_DOC, NS, S_DEMO } from "./mock/ids.ts";
import { brokenDownload, brokenScreen, chat, expectLayout, fileOverThePage, kept, LAPTOP, mark, messages, newsKeepWhatWasJustScrolled, permission, PHONE, PHONE_TURNED, scroller, sessionRequests, shell, TABLET, theFrameAtEveryWidth, theLineEndsBeforeTheMoon, toNewest, widthKeepsASheet, widthKeepsTheChat } from "./shell-cases.ts";

// The one layout (src/ui/shell/AppShell.tsx) at 390, 844 (the phone on its side), 820 and 1440 px, in Chromium and
// WebKit: nothing is lost when the width changes or a document opens. shell.laptop.spec.ts runs the same cases in a
// desktop browser.

test.use({ ourSessions: true, viewport: PHONE });

const doc = (page: Page) => page.locator('[data-slot="doc-view"]');
const panel = (page: Page) => page.locator('[data-slot="doc-panel"]');
const tabs = (page: Page) => page.getByRole("navigation", { name: "Main" });
/** How often the page asked for the open document: its entry and its bytes. */
async function docRequests(mock: MockClient): Promise<number> {
  return (await mock.log()).filter((r) => r.method === "GET" && r.path.startsWith(`/v1/ns/${NS}/`) && decodeURIComponent(r.query).includes(DEMO_DOC)).length;
}

test("the frame at every width from 360 to 1920 px: its parts, one column with its margins, nothing wider than the window, every word readable", async ({ page, mock }) => {
  test.setTimeout(60_000);
  await theFrameAtEveryWidth(page, mock);
});

test("the big line of a screen ends before its moon at every width, whatever it says", async ({ page, mock }) => {
  test.setTimeout(90_000);
  await theLineEndsBeforeTheMoon(page, mock);
});

test("crossing the width keeps the chat: its place, a half written prompt, and one request for the session", async ({ page, mock }) => {
  await widthKeepsTheChat(page, mock, [PHONE, PHONE_TURNED, PHONE, TABLET, LAPTOP, TABLET, PHONE]);
});

test("a place that was scrolled to in the moment in which news come is kept", async ({ page, mock }) => {
  await newsKeepWhatWasJustScrolled(page, mock);
});

test("crossing the width keeps an open sheet with what is typed in it", async ({ page, mock }) => {
  await widthKeepsASheet(page, mock, [PHONE, PHONE_TURNED, TABLET, LAPTOP, PHONE]);
});

test("turning the phone keeps settings that are not saved yet", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/machines/hub");
  const [history, storage] = [page.getByLabel("Keep file history"), page.getByLabel("Storage limit")];
  await expect(history).toHaveValue("30");
  await history.fill("14");
  await storage.fill("50");
  for (const size of [PHONE_TURNED, PHONE, LAPTOP]) {
    await page.setViewportSize(size);
    await expect(shell(page)).toHaveAttribute("data-layout", size.width < 768 ? "phone" : size.width < 1024 ? "tablet" : "laptop");
    await expect(history, `${size.width} wide`).toHaveValue("14");
    await expect(storage, `${size.width} wide`).toHaveValue("50");
    await expect(page.getByRole("button", { name: "Save" })).toBeEnabled();
  }
  expect((await mock.log()).filter((r) => r.path === "/v1/settings" && r.method === "PATCH")).toEqual([]);
});

test("turning the phone keeps the app password that is shown once", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/settings/file-apps", { stepUp: true });
  await page.getByRole("button", { name: "Create app password" }).click();
  const sheet = page.getByRole("dialog", { name: "New app password" });
  await sheet.getByPlaceholder("iPhone Owlfiles").fill("Test Owlfiles");
  await sheet.getByRole("button", { name: "Create" }).click();
  const secret = page.getByRole("dialog", { name: "Connect a file app" }).getByLabel("App password");
  await expect(secret).toHaveText(/^lfp(-[0-9a-hjkmnp-tv-z]{4}){7}$/);
  const password = (await secret.textContent())!;
  // The router gives the password once: a screen built again could not show it a second time.
  for (const size of [PHONE_TURNED, PHONE, TABLET]) {
    await page.setViewportSize(size);
    await expect(shell(page)).toHaveAttribute("data-layout", size.width < 768 ? "phone" : "tablet");
    await expect(secret, `${size.width} wide`).toHaveText(password);
  }
  expect((await mock.log()).filter((r) => r.method === "POST" && r.path === "/v1/app-passwords")).toHaveLength(1);
});

test("a document opened on a phone keeps the chat under it: its place, its prompt, and no second request", async ({ page, mock }) => {
  await mock.demo();
  await openSignedIn(page, mock, chat(S_DEMO));
  await expect(permission(page)).toBeVisible();
  await expect.poll(() => toNewest(page)).toBe(0);
  const link = messages(page).getByRole("link", { name: "docs/rate-limits.md" });
  // A place from which the link shows, neither the chat's top nor its newest message.
  await scroller(page).evaluate((el) => el.scrollTo(0, 120));
  await page.getByLabel("Message").fill("typed before the document opened");
  await mark(page, '[data-slot="chat-scroll"]');
  const asked = { detail: 1, events: 1, subscribed: 1 };
  await expect.poll(() => sessionRequests(mock, S_DEMO)).toEqual(asked);
  await link.click();
  await expect(doc(page).getByRole("heading", { name: "Rate limits" })).toBeVisible();
  // The document is the whole page. The chat is still there under it, out of sight and out of reach.
  expect(await panel(page).evaluate((el) => [el.getBoundingClientRect().width, el.getBoundingClientRect().height])).toEqual([PHONE.width, PHONE.height]);
  await expect(messages(page)).toBeAttached();
  await expect(messages(page)).toBeHidden();
  await expect(page.locator('[data-slot="app-main"]')).toHaveAttribute("inert", "");
  await expect(tabs(page)).toHaveCount(0);
  // Another file in its place, then back to the first and back to the chat.
  await doc(page).getByRole("link", { name: "ratelimit.go" }).click();
  await expect(doc(page).locator('[data-slot="text-view"]')).toContainText("package middleware");
  await page.goBack();
  await expect(doc(page).getByRole("heading", { name: "Rate limits" })).toBeVisible();
  await doc(page).getByRole("link", { name: "Back" }).click();
  await expect(panel(page)).toHaveCount(0);
  await expect(permission(page)).toBeAttached();
  await expect(messages(page)).toBeVisible();
  // The same chat at the same place, with what was typed, and the router was not asked again.
  expect(await kept(page, '[data-slot="chat-scroll"]')).toBe(true);
  expect(await scroller(page).evaluate((el) => Math.round(el.scrollTop))).toBe(120);
  await expect(page.getByLabel("Message")).toHaveValue("typed before the document opened");
  expect(await sessionRequests(mock, S_DEMO)).toEqual(asked);
});

test("a document opened at a tablet's width lies over the dimmed page and closes on Escape or a tap outside", async ({ page, mock }) => {
  await page.setViewportSize(TABLET);
  await fileOverThePage(page, mock);
});

test("an open document stays the same one when the width changes: over the page, beside it, as the whole page", async ({ page, mock }) => {
  await mock.demo();
  await page.setViewportSize(TABLET);
  await openSignedIn(page, mock, chat(S_DEMO));
  await messages(page).getByRole("link", { name: "docs/rate-limits.md" }).click();
  await expect(doc(page).getByRole("heading", { name: "Rate limits" })).toBeVisible();
  await mark(page, '[data-slot="doc-view"]');
  await mark(page, '[data-slot="chat-scroll"]');
  const asked = await docRequests(mock);
  expect(asked).toBeGreaterThan(0);
  const places = [
    [LAPTOP, "beside", "complementary"],
    [PHONE_TURNED, "over", "dialog"],
    [PHONE, "cover", "dialog"],
    [TABLET, "over", "dialog"],
  ] as const;
  for (const [size, mode, role] of places) {
    await page.setViewportSize(size);
    await expect(shell(page)).toHaveAttribute("data-layout", size.width < 768 ? "phone" : size.width < 1024 ? "tablet" : "laptop");
    await expect(panel(page)).toHaveAttribute("data-mode", mode);
    await expect(panel(page)).toHaveAttribute("role", role);
    await expect(doc(page).getByRole("heading", { name: "Rate limits" })).toBeVisible();
    expect(await kept(page, '[data-slot="doc-view"]'), `${size.width} wide: the document`).toBe(true);
    expect(await kept(page, '[data-slot="chat-scroll"]'), `${size.width} wide: the chat`).toBe(true);
    // Beside the chat both can be used; over it or in its place only the document can.
    await expect(page.locator('[data-slot="doc-backdrop"]')).toHaveCount(mode === "over" ? 1 : 0);
    expect(await page.locator('[data-slot="app-main"]').evaluate((el) => el.hasAttribute("inert"))).toBe(mode !== "beside");
    // A phone has a back arrow where wider windows have a close button.
    await expect(doc(page).getByRole("link", { name: mode === "cover" ? "Back" : "Close" })).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
  }
  expect(await docRequests(mock)).toBe(asked);
  expect((await sessionRequests(mock, S_DEMO)).detail).toBe(1);
});

test("an error thrown by a screen leaves the rest of the page working", async ({ page, mock }) => {
  await brokenScreen(page, mock);
  // A full screen on a phone has no tabs around it: the notice itself leads out.
  await page.locator('[data-slot="screen-error"]').getByRole("link", { name: "Home" }).click();
  await expect(page.locator('[data-slot="session-row"]').first()).toBeVisible();
  await expect(page.locator('[data-slot="screen-error"]')).toHaveCount(0);
  await page.getByRole("main").getByRole("link", { name: "Settings" }).click();
  await expect(page.getByRole("button", { name: "Sign out" })).toBeVisible();
  await page.getByRole("link", { name: "Back" }).click();
  await page.locator('[data-slot="session-row"]').filter({ hasText: "Long refactor" }).click();
  await expect(page.getByText("Step 450 of the long refactor.")).toBeVisible();
  // The failed screen is tried afresh when it is opened again.
  await page.getByRole("link", { name: "Back" }).click();
  await mock.patchSession(S_DEMO, { queue: [], title: "Limit the API again" });
  await page.locator('[data-slot="home-recent"]').getByRole("link", { name: "Limit the API again" }).click();
  await expect(permission(page)).toBeVisible();
  await expect(tabs(page)).toHaveCount(0);
});

test("a screen whose code broke off on its way comes by itself", async ({ page, mock }) => {
  await brokenDownload(page, mock);
});

test("an open document keeps the reader's place when the width changes: the paragraph at the top stays at the top", async ({ page, mock }) => {
  await mock.demo();
  const lines = Array.from({ length: 120 }, (_, i) => `Line ${i + 1} of the long document, long enough to wrap on a phone.`);
  await mock.remoteWrite(NS, "shop/docs/long.md", `# Long\n\n${lines.join("\n\n")}\n`);
  await openSignedIn(page, mock, chat(S_DEMO));
  await page.goto(`${chat(S_DEMO)}?doc=${encodeURIComponent(`${NS}:shop/docs/long.md`)}`);
  const scroll = doc(page).locator('[data-slot="doc-scroll"]');
  await expect(doc(page).getByText("Line 120 of", { exact: false })).toBeAttached();
  // The first paragraph whose last line shows under the top of the document.
  const top = () =>
    scroll.evaluate((s) => {
      const edge = s.getBoundingClientRect().top;
      return [...s.querySelectorAll("p")].find((p) => p.getBoundingClientRect().bottom > edge + 1)?.textContent?.slice(0, 8) ?? "";
    });
  // Read down to line 40, as a reader's scrolling leaves it: the line at the very top.
  await scroll.evaluate((s) => {
    const line = [...s.querySelectorAll("p")].find((p) => p.textContent!.startsWith("Line 40 "))!;
    s.scrollTop += line.getBoundingClientRect().top - s.getBoundingClientRect().top;
  });
  expect(await top()).toBe("Line 40 ");
  // The page notes the place on its next frame.
  await page.waitForTimeout(200);
  const longRequests = async () => (await mock.log()).filter((r) => r.method === "GET" && decodeURIComponent(r.query).includes("shop/docs/long.md")).length;
  const asked = await longRequests();
  for (const [size, mode] of [
    [TABLET, "over"],
    [PHONE, "cover"],
    [PHONE_TURNED, "over"],
    [PHONE, "cover"],
    [LAPTOP, "beside"],
    [PHONE, "cover"],
  ] as const) {
    await page.setViewportSize(size);
    await expect(panel(page)).toHaveAttribute("data-mode", mode);
    await expect.poll(top, { message: `${size.width}x${size.height}` }).toBe("Line 40 ");
  }
  // Nothing was fetched again for it.
  expect(await longRequests()).toBe(asked);
});

test("over the page at 820 px, the keys that move the focus stay in the open document, Option+Tab in Safari too", async ({ page, mock, browserName }) => {
  await mock.demo();
  await page.setViewportSize(TABLET);
  await openSignedIn(page, mock, chat(S_DEMO));
  const link = messages(page).getByRole("link", { name: "docs/rate-limits.md" });
  await link.focus();
  await page.keyboard.press("Enter");
  await expect(panel(page)).toHaveAttribute("data-mode", "over");
  await expect(doc(page).getByRole("heading", { name: "Rate limits" })).toBeVisible();
  const inside = () => panel(page).evaluate((el) => el.contains(document.activeElement));
  await expect.poll(inside).toBe(true);
  for (const key of [tabKey(browserName), `Shift+${tabKey(browserName)}`]) {
    for (let i = 0; i < 8; i++) {
      await page.keyboard.press(key);
      expect(await inside(), `${key} ${i + 1}`).toBe(true);
    }
  }
  await page.keyboard.press("Escape");
  await expect(panel(page)).toHaveCount(0);
  await expect(link).toBeFocused();
});

test("on a phone a file covers the chat, and closing it gives the focus back to its link, with movement and without", async ({ page, mock }) => {
  await mock.demo();
  await page.setViewportSize(PHONE);
  await openSignedIn(page, mock, chat(S_DEMO));
  const link = messages(page).getByRole("link", { name: "docs/rate-limits.md" });
  for (const motion of ["no-preference", "reduce"] as const) {
    await page.emulateMedia({ reducedMotion: motion });
    await link.focus();
    await page.keyboard.press("Enter");
    await expect(panel(page)).toHaveAttribute("data-mode", "cover");
    await expect(doc(page).getByRole("heading", { name: "Rate limits" })).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(panel(page), motion).toHaveCount(0);
    await expect(link, motion).toBeFocused();
  }
});
