import { confirmStepUp, expect, openSignedIn, test } from "./fixtures.ts";
import { addAServer, agent, answeredOneByOne, dailyTasks, firstDay, firstSessionOpens, firstSessionStays, hello, justSetUp, homeOnAPhone, homeParts, namesGiveWay, nothingMovesUnderAFinger, posts, putBackAndRetry, readsOnTheGround, realRequests, rowsKeepTheirPlaces, sleepCard, theLineStandsStill, titlesShowWhole, wakesTheComputer } from "./home-cases.ts";
import { PHONE } from "./look.ts";
import { FIRST, SCENE } from "./mock/home.ts";
import { S_LONG } from "./mock/ids.ts";

// Home at phone size, 390x844, in both phone browsers: what needs the owner, answered on its card (held deletes too,
// files-api.md §8.8), the projects with the sessions that go on and the last ones, over the viewer WebSocket (stream.md
// §6), and the first day. One case runs at 320 px, the narrowest phone.

test.use({ ourSessions: true, viewport: PHONE });

test("the list shows sessions that need an answer first", async ({ page, mock }) => {
  await openSignedIn(page, mock);
  const { main, needs, cards, open, tree, done } = homeParts(page);
  await expect(needs.getByRole("heading", { level: 2 })).toHaveText("Needs you · 8");
  await expect(open).toContainText("May I run this command on Studio MacBook?");
  await expect(cards).toHaveCount(3);
  await expect(done).toHaveText([/^Long refactor/]);
  expect((await tree.boundingBox())!.y).toBeGreaterThan((await needs.boundingBox())!.y);
  // The rest is one tap away, all on one page: five sessions, the held delete, the file changed twice, the two sign-ins.
  await needs.getByRole("link", { name: "5 more: see all" }).click();
  const all = main.locator('[data-slot="needs-screen"]');
  await expect(all.locator("section")).toHaveCount(8);
  await expect(all.locator('[data-slot="need-card"]')).toHaveCount(5);
  await expect(all.locator('[data-slot="guard-card"], [data-slot="two-versions"], [data-slot="need-warning"]')).toHaveCount(3);
});

test("after a reconnect, sessions the new snapshot does not list leave the list (stream.md §6)", async ({ page, mock }) => {
  await openSignedIn(page, mock);
  const { needs, tree, rowOf } = homeParts(page);
  await expect(rowOf(S_LONG)).toBeVisible();
  await expect(needs.getByRole("heading", { level: 2 })).toHaveText("Needs you · 8");
  const others = (await tree.locator("[data-session]").evaluateAll((rows) => rows.map((row) => row.getAttribute("data-session")!))).filter((id) => id !== S_LONG);
  expect(others.length).toBeGreaterThan(0);
  await mock.forgetSession(S_LONG);
  await mock.closeViewers(1001);
  await expect(rowOf(S_LONG)).toHaveCount(0, { timeout: 10_000 });
  // The others stay.
  await expect(needs.getByRole("heading", { level: 2 })).toHaveText("Needs you · 8");
  for (const id of others) await expect(rowOf(id)).toBeVisible();
});

test("a held mass delete is applied only after a step-up", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/needs");
  const held = page.locator('[data-slot="guard-card"]');
  await held.getByRole("button", { name: /^412 files were deleted on Studio MacBook/ }).click();
  await expect(held.getByRole("heading")).toHaveText("412 files were deleted on Studio MacBook.");
  await held.getByRole("button", { name: "Delete everywhere" }).click();
  await page.getByRole("alertdialog", { name: "Delete them everywhere?" }).getByRole("button", { name: "Delete everywhere" }).click();
  await confirmStepUp(page);
  await expect(held).toHaveCount(0);
  expect(await posts(mock, "/v1/guards/cnf_01m9zm3fv8q9wxf149zqpz9r1a/confirm")).toHaveLength(1);
});

test("rejecting a held delete needs no step-up", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/needs");
  const held = page.locator('[data-slot="guard-card"]');
  await held.getByRole("button", { name: /^412 files were deleted on Studio MacBook/ }).click();
  // Another card may have asked for a challenge ahead of its button; this answer asks for nothing of the kind.
  const logins = async () => (await mock.log()).filter((r) => r.path.startsWith("/v1/auth/login")).length;
  const before = await logins();
  await held.getByRole("button", { name: "Restore the files" }).click();
  await expect(held).toHaveCount(0);
  await expect.poll(async () => (await posts(mock, "/v1/guards/cnf_01m9zm3fv8q9wxf149zqpz9r1a/reject")).length).toBe(1);
  expect(await logins()).toBe(before);
  await expect(page.getByRole("dialog", { name: "Confirm it is you" })).toHaveCount(0);
});

test("phone: Home is one column of cards and rows with its own New session button", async ({ page, mock }) => {
  await homeOnAPhone(page, mock);
});

test("phone: a session's title shows whole on its row, with what it does now and where", async ({ page, mock }) => {
  await titlesShowWhole(page, mock);
});

test.describe("the narrowest phone, 320 wide", () => {
  test.use({ viewport: { width: 320, height: 640 } });

  test("what a session does keeps its words and a machine's row its name: the other of the two gives way", async ({ page, mock }) => {
    await namesGiveWay(page, mock);
  });
});

test("phone: the gold line of a session that works stands still while the hub cannot be reached", async ({ page, mock }) => {
  test.setTimeout(60_000);
  await theLineStandsStill(page, mock);
});

test("phone: allowing, answering, opening and moving take two taps at most from Home, and each shows at once", async ({ page, mock }) => {
  test.setTimeout(60_000);
  await dailyTasks(page, mock);
});

test("phone: a session whose computer sleeps goes on somewhere else with one tap, and never by itself", async ({ page, mock }) => {
  await sleepCard(page, mock);
});

test("phone: a computer that sleeps where no other machine can go on is one card, with what helps", async ({ page, mock }) => {
  await wakesTheComputer(page, mock);
});

test("phone: an answer the hub refuses is put back with one line, and a stopped session starts again", async ({ page, mock }) => {
  await putBackAndRetry(page, mock);
});

test("phone: nothing moves away under a finger, and the second of two quick taps allows nothing", async ({ page, mock }) => {
  await nothingMovesUnderAFinger(page, mock);
});

test("phone: a question with its choices, a change to a file and a plan are read and answered on their card", async ({ page, mock }) => {
  test.setTimeout(90_000);
  await realRequests(page, mock);
});

test("phone: projects and rows keep their places while sessions take turns in being the newest", async ({ page, mock }) => {
  await rowsKeepTheirPlaces(page, mock);
});

test("phone: everything that needs the owner is on one page, opens one at a time and is answered with the keyboard too", async ({ page, mock, browserName }) => {
  test.setTimeout(90_000);
  await answeredOneByOne(page, mock, browserName);
});

test("phone: a long command shows whole before anything can allow it", async ({ page, mock }) => {
  await mock.home("busy");
  const command = Array.from({ length: 31 }, (_, i) => `rm -rf build/part-${i + 1}`).join("\n");
  const session = async () => (await (await page.request.get(`/v1/sessions/${SCENE.search}`)).json()) as { permissions: Array<{ toolCall: Record<string, unknown> }> };
  await mock.signIn(page.context());
  const [request] = (await session()).permissions;
  await mock.patchSession(SCENE.search, { permissions: [{ ...request, toolCall: { ...request!.toolCall, title: "Clean up", rawInput: { command } } }] });
  await openSignedIn(page, mock);
  const { open } = homeParts(page);
  await expect(open).toContainText("Clean up");
  await expect(open.getByRole("button")).toHaveText(["Show all 31 lines", "No"]);
  await open.getByRole("button", { name: "Show all 31 lines" }).click();
  await expect(open.getByRole("button")).toHaveText(["Yes", "No", "Yes, and don't ask again for npm run bench commands"]);
  await expect(open).toContainText("rm -rf build/part-31");
  expect(await open.locator('[data-slot="request-words"]').evaluate((el) => el.scrollHeight <= el.clientHeight)).toBe(true);
});

test("phone: the words of Home read on the ground and on its panels, light and dark", async ({ page, mock }) => {
  await mock.home("busy");
  await openSignedIn(page, mock);
  const { main, open } = homeParts(page);
  await expect(open).toContainText("npm run bench -- search");
  await readsOnTheGround(page, main, "a busy day");
  await main.locator('[data-slot="page-scroll"]').evaluate((el) => el.scrollTo(0, 500));
  await readsOnTheGround(page, main, "scrolled");
  await main.locator('[data-slot="page-scroll"]').evaluate((el) => el.scrollTo(0, 99_999));
  await readsOnTheGround(page, main, "at the end");
  await mock.home("first");
  await page.reload();
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("No sessions yet.");
  await readsOnTheGround(page, main, "the first day");
});

test("a workspace without a session says so, with the one next step", async ({ page, mock }) => {
  await mock.home("first");
  await openSignedIn(page, mock);
  const { main, needs, machines } = homeParts(page);
  await expect(main.getByRole("heading", { level: 1 })).toHaveText("No sessions yet.");
  await expect(main).toContainText("Start one here, or type claude in a folder on your computer.");
  await expect(needs).toHaveCount(0);
  await expect(machines.locator('[data-slot="machine-row"]')).toHaveCount(4);
  // One button, not two: the round one comes with the first session.
  await expect(page.getByRole("button", { name: "New session" })).toHaveCount(1);
  await page.getByRole("button", { name: "New session" }).click();
  await expect(page.getByRole("dialog", { name: "New session" })).toBeVisible();
});

test.describe("the first minutes", () => {
  test.use({ withCredential: false });

  test("phone: says the one next step, from the seconds before the computer is there on", async ({ page, mock }) => {
    await firstDay(page, mock);
  });

  test("phone: the first session opens by itself, once, and its reply appears as it is written", async ({ page, mock }) => {
    await firstSessionOpens(page, mock);
  });

  test("phone: the first session stays closed when something else is open, and an old one always", async ({ page, mock }) => {
    await firstSessionStays(page, mock);
  });

  test("phone: only the tab that made the passkey opens it, and no second device", async ({ page, mock, browser, baseURL }) => {
    await justSetUp(page, mock);
    const other = await browser.newContext({ baseURL, viewport: PHONE });
    try {
      const second = await other.newPage();
      await openSignedIn(second, mock);
      await hello(mock, agent("claude"));
      const first = '[data-slot="home-first"]';
      await expect(second.locator(first)).toContainText("On MacBook Pro");
      await expect(page.locator(first)).toContainText("On MacBook Pro");
      await mock.terminal();
      await expect(page).toHaveURL(new RegExp(`#/s/${FIRST}$`));
      await expect(second.getByRole("heading", { level: 1 })).toHaveText("My workspace");
      await second.waitForTimeout(400);
      expect(new URL(second.url()).hash.replace("#/", "")).toBe("");
    } finally {
      await other.close();
    }
  });

  test("phone: one link under the first reply, while the hub takes a server and has none", async ({ page, mock }) => {
    await addAServer(page, mock);
  });
});
