import type { Page } from "@playwright/test";
import { expect, leaveApp, openSignedIn, type MockClient } from "./fixtures.ts";
import { listensTo, replies, scroller, toBottom } from "./session-cases.ts";
import { chat, replyHasEnded } from "./shell-cases.ts";

// A session of 5,000 records (mock/long.ts): it opens at its end with one page of it, older pages come while you scroll
// up, and what you read stays under your eyes whatever comes. long.spec.ts runs these on a phone in Chromium and
// WebKit, long.laptop.spec.ts at laptop size.

const RECORDS = 5000;
const pages = async (mock: MockClient, id: string) => (await mock.log()).filter((r) => r.path === `/v1/sessions/${id}/events`).length;
const passages = (page: Page) => page.locator('[data-slot="passage"]');

async function openLong(page: Page, mock: MockClient): Promise<string> {
  const id = await mock.long(RECORDS);
  await openSignedIn(page, mock, chat(id));
  await expect(page.getByText(`Note ${RECORDS}: nothing else to change here.`)).toBeVisible();
  await expect.poll(() => toBottom(page)).toBeLessThanOrEqual(1);
  await listensTo(mock, id);
  return id;
}

/** A turn of the wheel, as both engines take it: WebKit on a phone has no wheel that a test could turn. */
async function turn(page: Page, by: number): Promise<void> {
  await scroller(page).evaluate(async (el, px) => {
    el.dispatchEvent(new WheelEvent("wheel", { deltaY: px, bubbles: true }));
    el.scrollTop += px;
    await new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)));
  }, by);
}

/** Up in small turns until the page asks the hub for more. */
async function upToTheNextPage(page: Page, mock: MockClient, id: string): Promise<void> {
  const before = await pages(mock, id);
  await expect
    .poll(
      async () => {
        await turn(page, -400);
        return pages(mock, id);
      },
      { intervals: [20], timeout: 30_000 },
    )
    .toBeGreaterThan(before);
}

/**
 * Watches one message or line in the middle of the window, frame by frame, until `done` says how far it has gone. It is
 * found by its own name each time: the passage around it is another element once its beginning has come.
 */
async function watchThePlace(page: Page): Promise<{ done(): Promise<{ frames: number; moved: number }> }> {
  await scroller(page).evaluate((el) => {
    const box = el.getBoundingClientRect();
    const seen = [...el.querySelectorAll("[data-block]")].filter((p) => {
      const at = p.getBoundingClientRect();
      return at.height > 0 && at.bottom > box.top + box.height * 0.3 && at.top < box.bottom - 40;
    });
    const el2 = seen.at(-1)!;
    const from = el2.getBoundingClientRect().top;
    const watch = { key: el2.getAttribute("data-block"), frames: 0, moved: 0, on: true };
    (window as unknown as { __watch: typeof watch }).__watch = watch;
    const look = () => {
      if (!watch.on) return;
      const now = el.querySelector(`[data-block="${CSS.escape(watch.key!)}"]`);
      watch.frames++;
      watch.moved = Math.max(watch.moved, now ? Math.abs(now.getBoundingClientRect().top - from) : Infinity);
      requestAnimationFrame(look);
    };
    requestAnimationFrame(look);
  });
  return {
    done: () =>
      page.evaluate(() => {
        const { __watch: watch } = window as unknown as { __watch: { frames: number; moved: number; on: boolean } };
        watch.on = false;
        return { frames: watch.frames, moved: Math.round(watch.moved * 10) / 10 };
      }),
  };
}

/** It opens at its end, with one page of its history and not one message more in the page than that. */
export async function opensAtTheEnd(page: Page, mock: MockClient): Promise<void> {
  const id = await openLong(page, mock);
  expect(await pages(mock, id)).toBe(1);
  // A page is 200 records, which are about 60 passages here: a second page would make them 120.
  expect(await passages(page).count()).toBeLessThan(100);
  // What is out of sight leaves its layout out, and the page is as long as before.
  const long = await scroller(page).evaluate((el) => el.scrollHeight);
  await expect.poll(() => page.locator('[data-slot="passage"][data-calm]').count()).toBeGreaterThan(5);
  expect(Math.abs((await scroller(page).evaluate((el) => el.scrollHeight)) - long)).toBeLessThanOrEqual(1);
  expect(await toBottom(page)).toBeLessThanOrEqual(1);
  // And as long with a browser that did not remember how high one was: it takes the height that the page gives.
  const off = await page.locator('[data-slot="passage"][data-calm]').evaluateAll((all) =>
    all.map((p) => {
      const { paddingTop, paddingBottom } = getComputedStyle(p);
      const given = parseFloat((p as HTMLElement).style.getPropertyValue("contain-intrinsic-block-size").replace("auto", ""));
      return Math.abs(given + parseFloat(paddingTop) + parseFloat(paddingBottom) - p.getBoundingClientRect().height);
    }),
  );
  expect(Math.max(...off)).toBeLessThan(0.1);
}

/** Older pages come by themselves before you are at the top, and the line you read stays where it is. */
export async function olderPagesKeepThePlace(page: Page, mock: MockClient): Promise<void> {
  const id = await openLong(page, mock);
  await mock.delay(350, { method: "GET", path: `/v1/sessions/${id}/events` });
  for (let n = 0; n < 5; n++) {
    const count = await passages(page).count();
    await upToTheNextPage(page, mock, id);
    // It has been asked for ahead: there is something to read still.
    expect(await scroller(page).evaluate((el) => el.scrollTop), `page ${n + 2}`).toBeGreaterThan(0);
    const place = await watchThePlace(page);
    await expect.poll(() => passages(page).count()).toBeGreaterThan(count);
    await page.waitForTimeout(250);
    const { frames, moved } = await place.done();
    expect(frames).toBeGreaterThan(3);
    expect(moved, `page ${n + 2}: the place`).toBeLessThanOrEqual(1);
  }
  expect(await pages(mock, id)).toBe(6);
  // Far up, one tap goes to the end.
  await page.getByRole("button", { name: "Go to the end" }).click();
  await expect(page.getByText(`Note ${RECORDS}: nothing else to change here.`)).toBeInViewport();
  await expect.poll(() => toBottom(page)).toBeLessThanOrEqual(1);
  await expect(page.locator('[data-slot="to-newest"]')).toHaveCount(0);
}

/** A window of another shape: the paragraph at the top edge is there still, though every line over it is as long as another. */
export async function anotherWidthKeepsTheLine(page: Page, mock: MockClient, to: { width: number; height: number }): Promise<void> {
  const id = await openLong(page, mock);
  await upToTheNextPage(page, mock, id);
  await page.waitForTimeout(500);
  await turn(page, 700);
  await page.waitForTimeout(300);
  const edge = () =>
    scroller(page).evaluate((el) => {
      const top = el.getBoundingClientRect().top + 24;
      const all = [...el.querySelectorAll('[data-slot="msg-assistant"] p, [data-slot="msg-assistant"] pre, [data-slot="msg-assistant"] tr, [data-slot="tool-row"], [data-slot="msg-user"]')];
      // Read before anything is measured: a passage that was out of sight has its layout from then on.
      const first = all.find((x) => x.getBoundingClientRect().bottom > top)!;
      return all.indexOf(first);
    });
  const was = await edge();
  await page.setViewportSize(to);
  await page.waitForTimeout(500);
  expect(Math.abs((await edge()) - was)).toBeLessThanOrEqual(1);
}

/** Who reads further up is not moved by a reply; the button to the end says that there is something new. */
export async function aReplyLeavesTheReaderAlone(page: Page, mock: MockClient): Promise<void> {
  const id = await openLong(page, mock);
  await turn(page, -2500);
  const button = page.locator('[data-slot="to-newest"]');
  await expect(button).toHaveAccessibleName("Go to the end");
  const place = await watchThePlace(page);
  await mock.stream(id, "All parts are simpler now.\n\nThe tests pass, and nothing else has changed.", 40);
  await expect(button).toHaveAccessibleName("Something new below. Go to the end");
  await expect(replies(page).last()).toContainText("nothing else has changed.");
  await replyHasEnded(page);
  await page.waitForTimeout(300);
  expect((await place.done()).moved).toBeLessThanOrEqual(1);
  await button.click();
  await expect(replies(page).last()).toBeInViewport();
  await expect(button).toHaveCount(0);
}

const LONG_REPLY = `${"The same change fits every part: one pass over the lines, and no copy of them.\n\n".repeat(6)}1. The parts are one function each now
2. Their tests pass, all of them

\`\`\`ts
export function total(lines: Line[]): number {
  return lines.reduce((sum, l) => sum + l.price * l.count, 0);
}
\`\`\`

${"Nothing else has changed, and nothing else needs to. ".repeat(14)}

Done.`;

/**
 * A slow phone, in Chromium, which can slow its processor down: four times slower, the session of 5,000 records still
 * opens at its end, a reply is written frame by frame, and a turn of the wheel is followed at once.
 */
export async function aSlowProcessorKeepsUp(page: Page, mock: MockClient): Promise<{ written: number; longest: number; turned: number }> {
  const cdp = await page.context().newCDPSession(page);
  // The same sum before and after: the processor is slower indeed, and stays so in the app.
  const sum = () =>
    page.evaluate(() => {
      const from = performance.now();
      let n = 0;
      for (let i = 0; i < 2e7; i++) n += i % 7;
      return performance.now() - from + (n > 0 ? 0 : 1);
    });
  await leaveApp(page);
  const fast = await sum();
  await cdp.send("Emulation.setCPUThrottlingRate", { rate: 4 });
  expect(await sum()).toBeGreaterThan(fast * 2);
  const id = await openLong(page, mock);
  expect(await sum()).toBeGreaterThan(fast * 2);
  await page.evaluate(() => {
    const gaps: number[] = [];
    (window as unknown as { __gaps: number[] }).__gaps = gaps;
    let last = performance.now();
    const look = (now: number) => {
      gaps.push(now - last);
      last = now;
      requestAnimationFrame(look);
    };
    requestAnimationFrame(look);
  });
  const frames = () => page.evaluate(() => (window as unknown as { __gaps: number[] }).__gaps.splice(0));
  await frames();
  await mock.stream(id, LONG_REPLY, 40);
  await expect(replies(page).last()).toContainText("Done.", { timeout: 25_000 });
  await replyHasEnded(page);
  const written = await frames();
  // Up through what is loaded, in turns of the wheel: each one is on the screen with the next frame or the one after.
  const turns: number[] = [];
  for (let n = 0; n < 12; n++) {
    turns.push(
      await scroller(page).evaluate(async (el) => {
        const from = performance.now();
        el.dispatchEvent(new WheelEvent("wheel", { deltaY: -300, bubbles: true }));
        el.scrollTop -= 300;
        await new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)));
        return performance.now() - from;
      }),
    );
  }
  await cdp.send("Emulation.setCPUThrottlingRate", { rate: 1 });
  const mean = (list: number[]) => list.reduce((a, b) => a + b, 0) / Math.max(1, list.length);
  return { written: Math.round(mean(written)), longest: Math.round(Math.max(...written)), turned: Math.round(mean(turns)) };
}

/** While a reply is written, the page changes in its own passage alone: a long session costs no more than a short one. */
export async function onlyTheReplyIsDrawn(page: Page, mock: MockClient): Promise<void> {
  const id = await openLong(page, mock);
  await page.evaluate(() => {
    const changed = new Map<string, number>();
    (window as unknown as { __changed: typeof changed }).__changed = changed;
    new MutationObserver((all) => {
      for (const m of all) {
        const at = (m.target instanceof Element ? m.target : m.target.parentElement)?.closest("[data-key]")?.getAttribute("data-key") ?? "the list";
        changed.set(at, (changed.get(at) ?? 0) + 1);
      }
    }).observe(document.querySelector('[data-slot="chat"]')!, { childList: true, characterData: true, subtree: true });
  });
  await mock.stream(id, `${"It is one function in each part now, and the tests pass. ".repeat(12)}\n\nDone.`, 40);
  await expect(replies(page).last()).toContainText("Done.", { timeout: 15_000 });
  await replyHasEnded(page);
  const { all, last } = await page.evaluate(() => ({
    all: [...(window as unknown as { __changed: Map<string, number> }).__changed.keys()],
    last: [...document.querySelectorAll('[data-slot="passage"]')].slice(-2).map((p) => p.getAttribute("data-key")),
  }));
  // The two that came: the prompt with its reply, and the list that got them.
  expect(all.filter((k) => k !== "the list" && !last.includes(k))).toEqual([]);
}
