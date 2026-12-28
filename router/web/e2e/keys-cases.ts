import type { Locator, Page } from "@playwright/test";
import { editor, file } from "./files-cases.ts";
import { expect, openSignedIn, type MockClient } from "./fixtures.ts";
import { tabKey } from "./kit-cases.ts";
import { SCENE, SECOND_COMPUTER } from "./mock/home.ts";
import { NS, S_LONG, S_MAIN } from "./mock/ids.ts";
import { box } from "./session-cases.ts";
import { chat, permission } from "./shell-cases.ts";

// The app from the keyboard, and what it says without colour and without a look at it, in cases that hold at more than
// one size: keys.spec.ts runs them in both phone browsers, keys.laptop.spec.ts at 1440x900.

/** What has the focus, by its name. "nothing" when it fell to the start of the page, where a keyboard begins anew. */
const focused = (page: Page) =>
  page.evaluate(() => {
    const el = document.activeElement;
    if (!el || el === document.body) return "nothing";
    return (el.getAttribute("aria-label") ?? el.textContent ?? "").replace(/\s+/g, " ").trim().slice(0, 60) || el.tagName.toLowerCase();
  });

/** Pressed with the keyboard. */
async function press(page: Page, button: Locator): Promise<void> {
  await button.focus();
  await page.keyboard.press("Enter");
}

/**
 * A button that is pressed goes away with what it answers, takes out or saves. The keyboard goes on from what stands there
 * now: the next question, the answer, the next row, the form, the file. `mouse`: this device has one, so the words of the
 * next message take the focus after a reply; on a phone they would raise its keyboard.
 */
export async function theKeyboardGoesOn(page: Page, mock: MockClient, mouse: boolean): Promise<void> {
  await mock.home("busy");
  const queued = (n: number, text: string) => ({ promptId: `prm_01m6keys0000000000000000${n}0`, content: [{ type: "text", text }], from: { kind: "web_session", id: "wss" }, queuedAt: Date.now(), state: "queued" });
  await mock.patchSession(SCENE.sync, { queue: [queued(1, "Now commit"), queued(2, "Then push")], queueLength: 2 });
  await openSignedIn(page, mock, chat(SCENE.sync));

  // A row that is taken out: the next one, and after the last the words.
  const queue = page.getByRole("group", { name: "Queued prompts" });
  await press(page, queue.getByRole("button", { name: "Remove from queue: Now commit" }));
  await expect(queue.locator('[data-slot="queue-item"]')).toHaveCount(1);
  expect(await queue.evaluate((el) => el.contains(document.activeElement))).toBe(true);
  await press(page, queue.getByRole("button", { name: "Remove from queue: Then push" }));
  await expect(queue).toHaveCount(0);
  if (mouse) await expect(box(page)).toBeFocused();
  else expect(await focused(page)).not.toBe("nothing");

  // A reply that is stopped.
  await press(page, page.getByRole("button", { name: "Stop the reply" }));
  await expect(page.getByRole("button", { name: "Stop the reply" })).toBeHidden();
  if (mouse) await expect(box(page)).toBeFocused();
  else expect(await focused(page)).not.toBe("nothing");

  // Two commands wait in one session: the first answer leads to the second question, the last one to its own words.
  const asks = [1, 2].map((n) => ({
    requestId: `per_keys_${n}`,
    requestedAt: Date.now() + n,
    seq: n,
    toolCall: { toolCallId: `toolu_keys_${n}`, title: `echo ${n}`, kind: "execute", status: "pending", rawInput: { command: `echo ${n}` } },
    options: [{ optionId: "allow", name: "Yes", kind: "allow_once" }, { optionId: "reject", name: "No", kind: "reject_once" }],
  }));
  for (const { requestId, toolCall, options } of asks) await mock.emit(SCENE.sync, "permission.requested", `perm:${requestId}`, { requestId, toolCall, options, source: "acp" });
  await mock.patchSession(SCENE.sync, { state: "awaiting_permission", pendingInputs: 2, permissions: asks });
  const cards = permission(page);
  await expect(cards).toHaveCount(2);
  await press(page, cards.first().getByRole("button", { name: "Yes", exact: true }));
  await expect(cards.nth(1).getByRole("heading")).toBeFocused();
  await press(page, cards.nth(1).getByRole("button", { name: "No", exact: true }));
  await expect(cards.nth(1)).toContainText("Answer: No");
  await expect(cards.nth(1)).toBeFocused();

  await page.goto(chat(SCENE.charts));
  const question = page.getByRole("region", { name: "Question from the agent" });
  await press(page, question.getByRole("button", { name: /^Recharts/ }));
  await expect(question.getByRole("button", { name: /^Recharts/ })).toHaveCount(0);
  await expect(question).toBeFocused();
}

/** The same outside a session: older messages, the hub's numbers, the two versions of a file, an app's password. */
export async function theKeyboardGoesOnElsewhere(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, mock.ourSessions ? chat(S_MAIN) : "/", { stepUp: true });
  if (mock.ourSessions) {
    const earlier = page.getByRole("button", { name: "Load earlier messages" });
    // The messages have come: only then does it say whether there are earlier ones.
    await expect(earlier).toBeVisible();
    while ((await earlier.count()) > 0) {
      const all = await page.locator('[data-slot="chat"] > *').count();
      await press(page, earlier);
      await expect.poll(async () => (await earlier.count()) === 0 || (await page.locator('[data-slot="chat"] > *').count()) > all).toBe(true);
    }
    await expect(page.locator('[data-slot="chat-scroll"]')).toBeFocused();
  }

  await page.goto("/#/machines/hub");
  const form = page.getByRole("form", { name: "What it keeps" });
  const history = page.getByLabel("Keep file history");
  await history.fill("31");
  await press(page, page.getByRole("button", { name: "Discard changes" }));
  await expect(page.getByRole("button", { name: "Discard changes" })).toHaveCount(0);
  await expect(form).toBeFocused();
  await history.fill("31");
  await press(page, page.getByRole("button", { name: "Save", exact: true }));
  await expect(page.getByRole("button", { name: "Save", exact: true })).toHaveCount(0);
  await expect(form).toBeFocused();

  await page.goto(file("docs/plan.md", true));
  const asks = page.getByRole("region", { name: "Two versions of this file" });
  await press(page, asks.getByRole("button", { name: "Keep cloud’s" }));
  await expect(asks).toHaveCount(0);
  expect(await page.locator('[data-slot="file-body"]').evaluate((el) => el === document.activeElement || el.contains(document.activeElement))).toBe(true);

  // Each app's row goes with its password: the list has the focus then, and after the last one the words over it.
  await page.goto("/#/settings/file-apps");
  const part = page.getByRole("region", { name: "App passwords" });
  const rows = part.locator('[data-slot="list-row"]');
  await expect(rows.first()).toBeVisible();
  for (let left = await rows.count(); left > 0; left--) {
    await press(page, rows.first().getByRole("button", { name: /^Revoke / }));
    await press(page, page.getByRole("alertdialog").getByRole("button", { name: "Revoke" }));
    await expect(rows).toHaveCount(left - 1);
    await expect(left > 1 ? part.getByRole("list", { name: "App passwords" }) : part.getByRole("heading", { name: "App passwords" })).toBeFocused();
  }
}

/** The conversation is a stop of its own: the arrows and Page Up move it, also when it holds nothing that can be pressed. */
export async function theConversationFromTheKeyboard(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await openSignedIn(page, mock, chat(S_LONG));
  await expect(page.getByText("Step 450 of the long refactor.")).toBeVisible();
  const words = page.locator('[data-slot="chat-scroll"]');
  await page.locator('main [data-slot="screen-header"] h1').focus();
  for (let i = 0; i < 12 && !(await words.evaluate((el) => el === document.activeElement)); i++) await page.keyboard.press(tabKey(browserName));
  await expect(words).toBeFocused();
  const top = () => words.evaluate((el) => Math.round(el.scrollTop));
  const end = await top();
  await page.keyboard.press("PageUp");
  await expect.poll(top).toBeLessThan(end - 200);
  // It stands still before the next key counts from it.
  let up = -1;
  await expect.poll(async () => up === (up = await top()), { intervals: [150] }).toBe(true);
  await page.keyboard.press("ArrowDown");
  await expect.poll(top).toBeGreaterThan(up);
}

/**
 * What has the focus can be seen. The tabs of a phone and the head of a page stand over what scrolls: a stop of the
 * keyboard never ends wholly under them, on the way down or up.
 */
export async function theFocusIsSeen(page: Page, mock: MockClient, browserName: string): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  const under: string[] = [];
  const pages = [["/#/", "My workspace"], ["/#/projects", "Projects"], [`/#/p/${NS}?root=shop`, "shop"], ["/#/machines", "Machines"], ["/#/settings", "Settings"]] as const;
  for (const [at, name] of pages) {
    await page.goto(at);
    // By its heading: the page before has no skeleton either, and stands until the code of this one is there.
    await expect(page.getByRole("main").getByRole("heading", { level: 1 })).toHaveText(name);
    await expect(page.locator('main [data-slot="skeleton"]')).toHaveCount(0);
    const list = page.locator('main [data-slot="page-scroll"]').filter({ visible: true });
    await expect(list).toHaveCount(1);
    // What asks takes no tap in its first moment, and is not found under a finger until then.
    await expect.poll(() => list.getByRole("button", { disabled: false }).evaluateAll((all) => all.filter((b) => getComputedStyle(b).pointerEvents === "none").length)).toBe(0);
    for (const key of [tabKey(browserName), `Shift+${tabKey(browserName)}`]) {
      let stops = 0;
      for (let i = 0; i < 80; i++) {
        await page.keyboard.press(key);
        const seen = await page.evaluate(() => {
          const el = document.activeElement;
          if (!el || el === document.body) return null;
          const b = el.getBoundingClientRect();
          const points = [[0.1, 0.5], [0.5, 0.2], [0.5, 0.5], [0.5, 0.8], [0.9, 0.5]].map(([x, y]) => document.elementFromPoint(b.left + b.width * x!, b.top + b.height * y!));
          const name = (el.getAttribute("aria-label") ?? el.textContent ?? "").replace(/\s+/g, " ").trim().slice(0, 60);
          return { name, scrolls: el.closest('[data-slot="page-scroll"]') !== null, hidden: points.every((p) => !p || (!el.contains(p) && !p.contains(el))) };
        });
        // Round once: the browser's own controls come next.
        if (seen === null) {
          if (stops > 0) break;
          continue;
        }
        if (seen.scrolls) stops++;
        if (seen.hidden) under.push(`${at} ${key}: ${seen.name}`);
      }
      // Without sessions a project's page has its way back and its files.
      expect(stops, `${at} ${key}`).toBeGreaterThanOrEqual(name === "shop" && !mock.ourSessions ? 2 : 3);
    }
  }
  expect(under).toEqual([]);
}

/** Each page is called by its heading in the browser's tab and its history; what opens over a page changes no name. */
export async function everyPageHasItsName(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await openSignedIn(page, mock);
  for (const [at, name] of [
    ["/#/", "My workspace"],
    ["/#/projects", "Projects"],
    [`/#/p/${NS}?root=shop`, "shop"],
    [file("shop/README.md", true), "README.md"],
    ["/#/machines", "Machines"],
    [`/#/machines/${SECOND_COMPUTER}`, "MacBook Air"],
    ["/#/settings", "Settings"],
    ["/#/settings/file-apps", "File apps"],
    ...(mock.ourSessions ? [[chat(SCENE.search), "Speed up the product search"]] : []),
  ] as Array<[string, string]>) {
    await page.goto(at);
    await expect(page).toHaveTitle(`${name} · Lunafold`);
  }
  await page.goto("/#/");
  await expect(page).toHaveTitle("My workspace · Lunafold");
  // A question that opens over it.
  if (mock.ourSessions) await page.getByRole("button", { name: "New session" }).filter({ visible: true }).first().click();
  else await mock.join();
  await expect(page.getByRole("dialog", { name: mock.ourSessions ? "New session" : "Add MacBook-Air?" })).toBeVisible();
  await expect(page).toHaveTitle("My workspace · Lunafold");
}

/** The editor keeps Tab for its text, and says how a keyboard gets out of it. */
export async function outOfTheEditor(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, editor("docs/plan.md"));
  const text = page.getByRole("textbox", { name: "File content" });
  await expect(text).toContainText("Write the report");
  await expect(text).toHaveAccessibleDescription("Tab indents. To leave the text, press Escape, then Tab.");
  await text.focus();
  await page.keyboard.press("Tab");
  await expect(text).toBeFocused();
  await page.keyboard.press("Escape");
  await page.keyboard.press("Shift+Tab");
  await expect(text).not.toBeFocused();
}

/** Code and a table that are wider than their place are stops with a name, and the arrows show the rest; short ones are none. */
export async function wideThingsAreStops(page: Page, mock: MockClient, browserName: string): Promise<void> {
  const long = "lunafold ".repeat(40).trim();
  const columns = Array.from({ length: 24 }, (_, i) => `Column ${i}`);
  await mock.remoteWrite(NS, "docs/wide.md", `# Wide\n\n\`\`\`sh\necho short\n\`\`\`\n\n\`\`\`sh\necho ${long}\n\`\`\`\n\n| ${columns.join(" | ")} |\n|${"---|".repeat(24)}\n| ${columns.map((_, i) => i).join(" | ")} |\n`);
  await openSignedIn(page, mock, file("docs/wide.md", true));
  await expect(page.getByRole("heading", { name: "Wide", exact: true })).toBeVisible();
  for (const name of ["Code", "Table"]) {
    const part = page.getByRole("group", { name, exact: true });
    await expect(part, name).toHaveCount(1);
    await expect(part).toHaveAttribute("tabindex", "0");
    await part.focus();
    await expect(part).toBeFocused();
    // The WebKit of these tests moves no box with an arrow, that of a plain page neither.
    if (browserName === "webkit") continue;
    await page.keyboard.press("ArrowRight");
    await expect.poll(() => part.evaluate((el) => el.scrollLeft), name).toBeGreaterThan(0);
  }
}

/**
 * With forced colours a browser draws no ground and no shadow. The edges of the buttons, the choice that is made and what
 * has the focus are lines then.
 */
export async function forcedColours(page: Page, mock: MockClient): Promise<void> {
  await mock.home("busy");
  await page.emulateMedia({ forcedColors: "active", reducedMotion: "reduce" });
  await openSignedIn(page, mock, "/#/settings");
  const line = (of: Locator) =>
    of.evaluate((el) => {
      const s = getComputedStyle(el);
      return s.outlineStyle === "none" ? 0 : parseFloat(s.outlineWidth);
    });
  const theme = page.getByRole("group", { name: "Theme" });
  const [system, dark] = [theme.getByRole("button", { name: "System" }), theme.getByRole("button", { name: "Dark" })];
  expect([await line(system), await line(dark)]).toEqual([3, 1]);
  await dark.click();
  await expect.poll(async () => [await line(system), await line(dark)]).toEqual([1, 3]);
  const out = page.getByRole("button", { name: "Sign out" });
  expect(await line(out)).toBe(1);
  // From a keyboard: a focus that comes with a mouse draws nothing.
  await page.keyboard.press("Tab");
  await out.focus();
  expect(await line(out)).toBe(3);
  if (!mock.ourSessions) return;
  // The place that is open, in the tabs or the sidebar.
  await page.goto("/#/projects");
  const places = page.getByRole("navigation", { name: "Main" });
  await expect(places.getByRole("link", { name: "Projects" })).toHaveAttribute("aria-current", "page");
  expect(await line(places.getByRole("link", { name: "Projects" }))).toBe(3);
  expect(await line(places.getByRole("link", { name: "Machines" }))).toBeLessThan(3);
}
