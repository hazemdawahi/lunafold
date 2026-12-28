import type { Page } from "@playwright/test";
import { expect, openSignedIn, test, unlockOf, type MockClient } from "./fixtures.ts";
import { noSidewaysScroll, readable } from "./look.ts";
import { S_LONG } from "./mock/ids.ts";
import { SESSION } from "./new-session-cases.ts";
import { chat, messages } from "./shell-cases.ts";
import { card, startInDocs, withValues } from "./values-cases.ts";

// A server gets a project ready before the first message goes to the agent (contracts/environment.md §10): one card asks for
// its packages and its values, and one line in the chat says what goes on, under the message that waits.

test.use({ ourSessions: true, viewport: { width: 390, height: 844 } });

const TURN = "trn_ready";
const PROMPT = "prm_ready";
const box = (page: Page) => page.locator('[data-slot="working-line"]');
const line = (page: Page) => messages(page).locator('[data-slot="chat-notice"]');

/** The owner's message on its way to the agent, on a server that gets `shop` ready first. */
async function waits(page: Page, mock: MockClient): Promise<void> {
  await openSignedIn(page, mock, chat(S_LONG));
  await expect(messages(page)).toBeVisible();
  await mock.patchSession(S_LONG, { state: "running", currentTurn: { turnId: TURN, startedAt: Date.now(), promptId: PROMPT } });
  await turn(mock, { promptId: null, waits: PROMPT });
  await says(mock, "begin", "Getting shop ready", "Node 22, packages (npm), Postgres");
}

/** The reply begins in the chat; the same once more when its agent gets the message (contracts/environment.md §10.1). */
const turn = (mock: MockClient, of: { promptId: string | null; waits?: string }) =>
  mock.emit(S_LONG, "turn.started", `turn:${TURN}:start`, { turnId: TURN, source: "viewer", prompt: [{ type: "text", text: "Show me the shop" }], ...of });

const says = (mock: MockClient, step: "begin" | "end", title: string, description: string) =>
  mock.emit(S_LONG, "acp.update", `notice:ready:${TURN}:${step}`, { update: { sessionUpdate: "notice", severity: "info", title, description }, source: "runner", promptId: null, recordUuid: null, truncated: null });

test("phone: one line says what a server gets ready, and then that it is", async ({ page, mock }) => {
  await waits(page, mock);
  await expect(line(page)).toHaveText("Getting shop ready: Node 22, packages (npm), Postgres");
  await expect(box(page)).toHaveText("Getting shop ready");
  await expect(box(page).locator(".making[data-open]")).toBeVisible();
  // It stands under the words that wait for it.
  const words = (await messages(page).getByText("Show me the shop", { exact: true }).boundingBox())!;
  expect((await line(page).boundingBox())!.y).toBeGreaterThan(words.y);
  for (const scheme of ["dark", "light"] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await readable(page, line(page), `${scheme} line of a project that gets ready`);
  }

  await says(mock, "end", "shop is ready", "It took 41 s.");
  await expect(line(page)).toHaveText("shop is ready Node 22, packages (npm), Postgres. It took 41 s.");
  await expect(line(page).locator(".lucide-circle-check")).toBeVisible();
  await turn(mock, { promptId: PROMPT });
  await expect(box(page)).toHaveText("Claude is thinking");
  await noSidewaysScroll(page);
  // The same from the records alone.
  await page.reload();
  await expect(line(page)).toHaveText("shop is ready Node 22, packages (npm), Postgres. It took 41 s.");
  await expect(messages(page).getByText("Show me the shop", { exact: true })).toHaveCount(1);
});

test("phone: what could not be made ready is one line too", async ({ page, mock }) => {
  await waits(page, mock);
  await expect(line(page)).toHaveCount(1);
  await says(mock, "end", "shop is ready, but for one thing", "Postgres: not enough room: the disk has 1.2 GB free, and 2.0 GB (10%) stay free. The agent knows.");
  await expect(line(page)).toHaveText("shop is ready, but for one thing Postgres: not enough room: the disk has 1.2 GB free, and 2.0 GB (10%) stay free. The agent knows.");
  await noSidewaysScroll(page);
});

test("phone: a stopped wait leaves no line", async ({ page, mock }) => {
  await waits(page, mock);
  await expect(line(page)).toHaveCount(1);
  await mock.emit(S_LONG, "turn.ended", `turn:${TURN}:end`, { turnId: TURN, stopReason: "cancelled", error: null });
  await mock.patchSession(S_LONG, { state: "idle", currentTurn: null });
  await expect(line(page)).toHaveCount(0);
});

test("phone: the packages stand in the card that asks for the values, and one prompt answers both", async ({ page, mock, authenticator }) => {
  await withValues(mock, [{ group: "setup", count: 1, names: ["npm, uv, setup.sh"] }]);
  await openSignedIn(page, mock);
  await startInDocs(page);
  await expect(card(page).getByRole("status")).toHaveText(["docs gets the 6 values from its .env files. Everything that runs on build-box can read them.", "docs installs its packages (npm, uv) and runs its setup.sh."]);
  await expect(card(page).getByRole("button")).toHaveText(["6 values", `Start with ${await unlockOf(page)}`, "Start without the values", "Not now"]);
  const before = (await authenticator.calls()).get;
  await card(page).getByRole("button", { name: `Start with ${await unlockOf(page)}`, exact: true }).click();
  await expect(page).toHaveURL(SESSION, { timeout: 15_000 });
  expect((await authenticator.calls()).get).toBe(before + 1);
});
