import type { Page } from "@playwright/test";
import { expect, openSignedIn, test, unlockOf, type MockClient } from "./fixtures.ts";
import { deletedItem, folder, row } from "./files-cases.ts";
import { homeParts, posts, Taps } from "./home-cases.ts";
import { PHONE } from "./look.ts";
import { SCENE } from "./mock/home.ts";
import { NS } from "./mock/ids.ts";
import { SESSION, start, starts } from "./new-session-cases.ts";
import { modeRow, picker } from "./session-cases.ts";
import { chat } from "./shell-cases.ts";

// The ten things that an owner does every day, on a phone of 390 px, each from Home and with its taps counted: two at
// most, and the unlock of the device is one of them. What else there is to know about each is in the tests of its place.

test.use({ ourSessions: true, viewport: PHONE });

interface Task {
  name: string;
  taps: number;
  run: (page: Page, mock: MockClient, taps: Taps) => Promise<void>;
}

const answer = (page: Page, name: string | RegExp) => homeParts(page).open.getByRole("button", { name, exact: typeof name === "string" });
const now = (page: Page, id: string) => homeParts(page).rowOf(id).locator('[data-slot="row-now"]');
const answered = { state: "idle", permissions: [], elicitations: [], currentTurn: null };
const machines = (page: Page) => page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Machines" });
/** One server with nothing to do on it. */
async function quietServer(mock: MockClient): Promise<void> {
  await mock.home("quiet");
  await mock.patchSession(SCENE.sync, answered);
}

const TASKS: Task[] = [
  {
    name: "seeing what needs him",
    taps: 0,
    run: async (page, mock) => {
      await mock.home("busy");
      await openSignedIn(page, mock);
      await expect(homeParts(page).open).toContainText("May I run this command on build-box?npm run bench -- search");
      await expect(page.locator('[data-slot="nav-count"]')).toHaveText("8");
    },
  },
  {
    name: "allowing a command on a server",
    taps: 1,
    run: async (page, mock, taps) => {
      await mock.home("busy");
      await openSignedIn(page, mock);
      await taps.on(answer(page, "Yes"));
      await expect(now(page, SCENE.search)).toHaveText("Working");
    },
  },
  {
    name: "allowing one on his computer, with the device's own unlock",
    taps: 2,
    run: async (page, mock, taps) => {
      await mock.home("busy");
      await mock.patchSession(SCENE.search, answered);
      await openSignedIn(page, mock);
      await expect(homeParts(page).open).toContainText(`Allowing asks for ${await unlockOf(page)}.`);
      await taps.withUnlock(answer(page, "Yes"));
      await expect(now(page, SCENE.orders)).not.toHaveText("Needs you");
    },
  },
  {
    name: "answering a question with choices",
    taps: 1,
    run: async (page, mock, taps) => {
      await mock.home("busy");
      for (const id of [SCENE.search, SCENE.orders]) await mock.patchSession(id, answered);
      await openSignedIn(page, mock);
      await taps.on(answer(page, /^Chart\.js/));
      await expect(now(page, SCENE.charts)).not.toHaveText("Needs you");
    },
  },
  {
    name: "opening yesterday's session",
    taps: 1,
    run: async (page, mock, taps) => {
      await mock.home("busy");
      await openSignedIn(page, mock);
      await taps.on(homeParts(page).rowOf(SCENE.checkout).locator("a[data-row-link]"));
      await expect(page.getByText("The checkout has three steps")).toBeVisible();
    },
  },
  {
    name: "starting a session in the project used last",
    taps: 2,
    run: async (page, mock, taps) => {
      await mock.home("busy");
      await openSignedIn(page, mock);
      await taps.on(page.getByRole("button", { name: "New session" }));
      await taps.on(start(page));
      await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
      expect(await starts(mock)).toMatchObject([{ spaceId: NS, cwd: "lunafold" }]);
    },
  },
  {
    name: "moving a session to another machine",
    taps: 2,
    run: async (page, mock, taps) => {
      await mock.home("busy");
      await openSignedIn(page, mock);
      await taps.on(homeParts(page).rowOf(SCENE.sync).getByRole("button", { name: "Machine: build-box" }));
      await taps.on(page.locator('[data-slot="machine-option"]').filter({ hasText: "Studio MacBook" }));
      await expect(now(page, SCENE.sync)).toHaveText("Moves to Studio MacBook after this reply");
      await expect.poll(async () => posts(mock, `/v1/sessions/${SCENE.sync}/run-on`)).toHaveLength(1);
    },
  },
  {
    name: "changing the mode of the session that is open",
    taps: 2,
    run: async (page, mock, taps) => {
      await mock.home("busy");
      await openSignedIn(page, mock, chat(SCENE.checkout));
      await taps.on(picker(page));
      await taps.on(modeRow(page, "Plan"));
      await expect.poll(async () => (await posts(mock, `/v1/sessions/${SCENE.checkout}/agent-mode`)).map((r) => r.body)).toEqual([{ agentModeId: "plan" }]);
    },
  },
  {
    name: "stopping a server",
    taps: 2,
    run: async (page, mock, taps) => {
      await quietServer(mock);
      await openSignedIn(page, mock);
      await taps.on(machines(page));
      await taps.on(page.getByRole("button", { name: "Stop build-box" }));
      await expect(page.getByRole("region", { name: "build-box" })).toContainText("Off", { timeout: 10_000 });
    },
  },
  {
    name: "bringing back a file that was deleted, in its folder",
    taps: 2,
    run: async (page, mock, taps) => {
      await mock.home("busy");
      await mock.remoteWrite(NS, "shop/list.txt", "milk\n");
      await mock.remoteWrite(NS, "shop/list.txt", null);
      await openSignedIn(page, mock, folder("shop"));
      await taps.on(page.getByRole("button", { name: /^Deleted here/ }));
      await taps.on(deletedItem(page, "list.txt").getByRole("button", { name: "Restore" }));
      await expect(row(page, "list.txt")).toBeVisible();
    },
  },
];

for (const { name, taps: count, run } of TASKS) {
  test(`${name}: ${["none", "one tap", "two taps"][count]!}`, async ({ page, mock }) => {
    const taps = new Taps(page);
    await run(page, mock, taps);
    expect(taps.n).toBe(count);
  });
}
