import { expect, leaveApp, onBothSides, openSignedIn, test, toPlace, unlock, unlockOf, type MockClient } from "./fixtures.ts";
import { PHONE, shot, SHOTS_DIR } from "./look.ts";
import {
  awayMachines,
  backToTheRow,
  cleanupFailing,
  cleanupWarning,
  comingBack,
  COMPUTER,
  connectSheet,
  fieldsClearOfTheEdge,
  hardware,
  historyQuestion,
  historyQuestionKeys,
  HUB,
  limitsSheet,
  lineAndListAgree,
  lineOf,
  lostComputer,
  MACHINE_PAGES,
  MACHINES_ON_THEIR_WAY,
  machinePage,
  machineRow,
  machinesScreen,
  nothingRented,
  noticesAtTheirPlace,
  on,
  openAdvanced,
  save,
  SERVER,
  serverAsksOnHome,
  serverByLine,
  serverRow,
  serverSays,
  serverWhileAway,
  sessionsKeepTheirPlaces,
  settingsUnits,
  sheetsKeepTheirHeight,
  statusOverlay,
  severalServers,
  stoppedAdds,
  theCopyKeepsItsPlaces,
  waitsInItsShape,
} from "./machines-cases.ts";

// Machines in both phone browsers: a server's power, a machine's own page, the hub's numbers (files-api.md
// §12 to §14; modes.md §3, §8). machines.laptop.spec.ts has the cases of its look on a tablet and a laptop.

const calls = async (mock: MockClient, method: string, path: string) => (await mock.log()).filter((r) => r.method === method && r.path === path);
const posts = async (mock: MockClient, path: string) => (await mock.log()).filter((r) => r.method !== "GET" && r.path === path);

test("no screen offers a switch for where every session runs, and the page never sends one (modes.md §9)", async ({ page, mock }) => {
  // One switch for all sessions is not what a tap on one session means: the command line keeps it.
  await mock.signIn(page.context());
  for (const route of ["/#/", "/#/needs", "/#/projects", "/#/machines", HUB, `/#/machines/${SERVER}`, "/#/settings", "/#/settings/browsers"]) {
    await page.goto(route);
    await expect(page.locator('[data-slot="screen-header"]')).toBeVisible();
    await expect(page.locator('main [aria-busy="true"]')).toHaveCount(0);
    await expect(page.getByRole("group", { name: "Mode", exact: true })).toHaveCount(0);
    await expect(page.getByText("Where sessions run")).toHaveCount(0);
    for (const name of ["Auto", "Laptop", "Cloud"]) await expect(page.getByRole("button", { name, exact: true })).toHaveCount(0);
  }
  expect(await posts(mock, "/v1/mode")).toEqual([]);
});

onBothSides(() => {
  test("a server stops in two taps from Home; what works there is asked about first, and Start brings it back", async ({ page, mock }) => {
    await openSignedIn(page, mock);
    await toPlace(page, mock, "Machines").click();
    const row = serverRow(page);
    const stop = row.getByRole("button", { name: "Stop cloud" });
    await stop.click();
    const question = page.getByRole("alertdialog", { name: "Stop cloud?" });
    await expect(question).toContainText(
      mock.ourSessions ? "“Fix the sync debounce” still works there. What it runs there ends now. The session goes on when cloud is on again." : "Something still runs there. It ends now.",
    );
    // No leaves the server alone.
    await question.getByRole("button", { name: "Cancel" }).click();
    await expect(question).toHaveCount(0);
    await expect(lineOf(row)).toHaveText(serverSays(mock));
    // Without sessions of our own the page asks the hub first, which stops nothing that is at work without another word.
    const asked = mock.ourSessions ? [] : [{}];
    expect((await posts(mock, "/v1/machine/stop")).map((r) => r.body)).toEqual(asked);

    await stop.click();
    await question.getByRole("button", { name: "Stop now" }).click();
    // The tap answers at once, before the hub has.
    await expect(row).toContainText("Stopping");
    await expect(lineOf(row)).toHaveText("Off", { timeout: 10_000 });
    expect((await posts(mock, "/v1/machine/stop")).map((r) => r.body)).toEqual([...asked, ...asked, { force: true }]);
    await row.getByRole("button", { name: "Start cloud" }).click();
    await expect(row).toContainText("Starting");
    await expect(lineOf(row)).toHaveText(serverSays(mock), { timeout: 10_000 });
    await expect(stop).toBeVisible();
    expect(await posts(mock, "/v1/machine/start")).toHaveLength(1);
  });
});

onBothSides(() => {
  test("work that only the hub knows of is asked about as well, before it is cut", async ({ page, mock }) => {
    // The page sees nothing on it, so the first request goes out without force.
    await mock.home("first");
    await openSignedIn(page, mock, "/#/machines");
    const row = machineRow(page, "build-box");
    await expect(lineOf(row)).toHaveText(on(mock));
    await mock.fail({ method: "POST", path: "/v1/machine/stop", status: 409, code: "machine_busy", details: { sessions: ["a", "b"] }, times: 1 });
    await row.getByRole("button", { name: "Stop build-box" }).click();
    // Behind the question, out of a screen reader's reach, the row says already what was tapped.
    await expect(page.locator('[data-slot="machine-row"]', { hasText: "build-box" })).toContainText("Stopping");
    const question = page.getByRole("alertdialog", { name: "Stop build-box?" });
    await expect(question).toContainText(mock.ourSessions ? "2 sessions still work there." : "Something still runs there. It ends now.");
    await question.getByRole("button", { name: "Stop now" }).click();
    await expect(lineOf(row)).toHaveText("Off", { timeout: 10_000 });
    expect((await posts(mock, "/v1/machine/stop")).map((r) => r.body)).toEqual([{}, { force: true }]);
  });
});

test("a server that does not stop is as it was, and one line says why; the keyboard stays in its row", async ({ page, mock }) => {
  await mock.home("first");
  await openSignedIn(page, mock, "/#/machines");
  const row = machineRow(page, "build-box");
  const stop = row.getByRole("button", { name: "Stop build-box" });
  await mock.fail({ method: "POST", path: "/v1/machine/stop", status: 503, code: "unavailable", times: 3 });
  // A page that has just opened takes no answer for a moment.
  await expect(stop).not.toHaveCSS("pointer-events", "none");
  await stop.focus();
  await page.keyboard.press("Enter");
  await expect(page.getByText(/^Not stopped\. /)).toHaveCount(1);
  await expect(lineOf(row)).toHaveText(on(mock));
  await expect(stop).toBeVisible();
  // "Stop" went with the tap, and came back: the keyboard goes on from the row's link.
  await expect(row.getByRole("link", { name: "build-box" })).toBeFocused();
});

test.describe("with sessions of our own", () => {
  test.use({ ourSessions: true });

  test("a machine is started, stopped, renamed and removed, and nothing of what a hub rents is said or changed", async ({ page, mock }) => {
    await nothingRented(page, mock);
  });

  test("status follows status.changed pushes", async ({ page, mock, baseURL }) => {
    await openSignedIn(page, mock, "/#/machines");
    await expect(lineOf(serverRow(page))).toHaveText(serverSays(mock));
    // Another client stops the machine: the page hears it over the viewer socket.
    await page.request.post("/v1/machine/stop", { data: { force: true }, headers: { "Lunafold-Request": "1", Origin: baseURL! } });
    await expect(lineOf(serverRow(page))).toHaveText("Off", { timeout: 10_000 });
  });
});

test("a machine is renamed at once, put back when the hub does not take the name, and removed with the unlock", async ({ page, mock }) => {
  await openSignedIn(page, mock, "/#/machines");
  await machineRow(page, "Studio MacBook").getByRole("link", { name: "Studio MacBook" }).click();
  await expect(page).toHaveURL(new RegExp(`#/machines/${COMPUTER}$`));
  const title = page.getByRole("heading", { level: 1 });
  const rename = async (to: string) => {
    await page.getByRole("button", { name: "Rename" }).click();
    const sheet = page.getByRole("dialog", { name: "Rename this computer" });
    await sheet.getByRole("textbox").fill(to);
    await sheet.getByRole("button", { name: "Save" }).click();
    await expect(sheet).toHaveCount(0);
  };
  await mock.delay(1500, { method: "PATCH" });
  await mock.fail({ method: "PATCH", path: `/v1/devices/${COMPUTER}`, status: 422, code: "invalid_request", details: { field: "name" }, times: 1 });
  await rename("Kitchen MacBook");
  // The new name stands there while the hub thinks about it.
  await expect(title).toHaveText("Kitchen MacBook");
  await expect(page.getByText(/^Not renamed\. /)).toHaveCount(1);
  await expect(title).toHaveText("Studio MacBook");
  await mock.delay(0);
  await rename("Work MacBook");
  await expect(title).toHaveText("Work MacBook");

  await page.goto(`/#/machines/${SERVER}`);
  await page.getByRole("button", { name: "Remove this server" }).click();
  const question = page.getByRole("alertdialog", { name: "Remove cloud?" });
  await expect(question).toContainText("It is signed out at once.");
  // The yes is the device's own unlock, by its name.
  await unlock(page, async () => question.getByRole("button", { name: `Remove with ${await unlockOf(page)}`, exact: true }).click());
  // Its page is gone with it: the list of machines, without its name.
  await expect(page).toHaveURL(/#\/machines$/);
  await expect(page.locator('[data-slot="machines-screen"]')).toContainText("Work MacBook");
  await expect(page.getByText("cloud", { exact: true })).toHaveCount(0);
  expect(await calls(mock, "DELETE", `/v1/devices/${SERVER}`)).toHaveLength(1);
});

test("a machine that is not removed after all stays where it is", async ({ page, mock }) => {
  await openSignedIn(page, mock, `/#/machines/${COMPUTER}`);
  // With the keyboard: Safari gives a button that is clicked no focus to come back to.
  const remove = page.getByRole("button", { name: "Remove this computer" });
  await remove.focus();
  await page.keyboard.press("Enter");
  const question = page.getByRole("alertdialog", { name: "Remove Studio MacBook?" });
  await expect(question.getByRole("button", { name: "Cancel" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(question).toHaveCount(0);
  await expect(remove).toBeFocused();
  expect((await mock.log()).filter((r) => r.method === "DELETE" || r.path === "/v1/auth/login/verify")).toEqual([]);
});

onBothSides(() => {
  test("settings: range checks, a save of only the changed fields with one unlock, and the router's 422 on its field", async ({ page, mock }) => {
    await openSignedIn(page, mock, "/#/machines");
    await machineRow(page, "Your hub").getByRole("link", { name: "Your hub" }).click();
    await openAdvanced(page);
    await expect(page.getByLabel("Sessions that sync")).toHaveCount(0);
    const share = page.getByLabel("Big deletes: share");
    await expect(share).toHaveValue("30");
    // Nothing is changed, so there is nothing to save.
    await expect(save(page)).toHaveCount(0);
    await share.fill("0");
    await expect(page.getByText("Allowed: 1–100%.")).toBeVisible();
    await expect(share).toHaveAttribute("aria-invalid", "true");
    await expect(save(page)).toBeDisabled();
    await share.fill("40");
    if (mock.ourSessions) await page.getByLabel("Wait for an answer").fill("90");
    else await page.getByLabel("File app lock").fill("90");
    await expect(page.locator('[data-slot="settings-actions"]')).toContainText(`Asks for ${await unlockOf(page)}.`);
    await unlock(page, () => save(page).click());
    await expect(page.getByRole("status").filter({ hasText: "Settings saved." })).toBeVisible();
    const patches = await calls(mock, "PATCH", "/v1/settings");
    expect(patches.map((r) => [r.csrf, r.body])).toEqual([["1", { massDeletePercent: 40, ...(mock.ourSessions ? { awaitingInputMaxS: 5400 } : { webdavLockTimeoutDefaultS: 90 }) }]]);
    await expect(save(page)).toHaveCount(0);

    await mock.fail({ method: "PATCH", path: "/v1/settings", status: 422, code: "invalid_request", details: { field: mock.ourSessions ? "turnMaxDurationS" : "massDeleteMinFiles" } });
    const turn = page.getByLabel(mock.ourSessions ? "Longest reply on a server" : "Big deletes: files");
    await turn.fill("600");
    await save(page).click();
    await expect(page.getByText("Your hub did not accept this value.")).toBeVisible();
    await expect(turn).toHaveAttribute("aria-invalid", "true");
    await turn.fill("601");
    await expect(page.getByText("Your hub did not accept this value.")).toHaveCount(0);
    // What is not saved is gone with one tap.
    await page.getByRole("button", { name: "Discard changes" }).click();
    await expect(turn).toHaveValue(mock.ourSessions ? "240" : "50");
    await expect(save(page)).toHaveCount(0);

    await page.reload();
    await openAdvanced(page);
    await expect(page.getByLabel("Big deletes: share")).toHaveValue("40");
    await expect(page.getByLabel(mock.ourSessions ? "Wait for an answer" : "File app lock")).toHaveValue("90");
    await expect(turn).toHaveValue(mock.ourSessions ? "240" : "50");
  });
});

test.describe(() => {
  test.use({ viewport: PHONE });

  onBothSides(() => {
    test("phone: the machines in one column, readable and reachable by keyboard", async ({ page, mock, browserName }) => {
      await machinesScreen(page, mock, browserName);
    });
  });

  for (const which of MACHINE_PAGES) {
    test(`phone: ${which.name} in the new look, readable and reachable by keyboard, with its sheet`, async ({ page, mock, browserName }) => {
      await machinePage(page, mock, which, browserName);
    });
  }

  test("phone: what stands in for Machines, a machine and the hub has their shape, and they fade in", async ({ page, mock, browserName }) => {
    test.slow();
    await waitsInItsShape(page, mock, MACHINES_ON_THEIR_WAY, browserName);
  });

  onBothSides(() => {
    test("phone: opened with last time's copy, nothing on Machines and its pages moves when the hub answers", async ({ page, mock }) => {
      await theCopyKeepsItsPlaces(page, mock);
    });
  });

  test.describe("with sessions of our own", () => {
    test.use({ ourSessions: true });

    test("phone: a sheet is as high while its content comes as it is in the end", async ({ page, mock }) => {
      await sheetsKeepTheirHeight(page, mock);
    });
  });

  onBothSides(() => {
    test("phone: a computer that joined says how much is back, in its row and on its page, then that everything is there", async ({ page, mock }) => {
      await comingBack(page, mock, "phone");
    });
  });

  test.describe("with sessions of our own", () => {
    test.use({ ourSessions: true });

    test("phone: the question before a lost computer is removed says which sessions go on, and where", async ({ page, mock }) => {
      await lostComputer(page, mock, "phone");
    });
  });

  test("phone: a row opens its page, and the way back gives it the focus again", async ({ page, mock }) => {
    await backToTheRow(page, mock);
  });

  onBothSides(() => {
    test("phone: a failing cleanup shows on the hub's row in short, and on its page with its reason, its first failure and its next try", async ({ page, mock }) => {
      await cleanupWarning(page, mock);
    });
  });

  test.describe("with sessions of our own", () => {
    test.use({ ourSessions: true });

    test("phone: every other warning stands in words at its one place, on a machine or in Settings", async ({ page, mock }) => {
      await noticesAtTheirPlace(page, mock);
    });
  });

  test("phone: a lower Keep file history asks first; only Delete older history sends the confirmation", async ({ page, mock, browserName }) => {
    await historyQuestion(page, mock, browserName);
  });

  test("phone: the keys that move the focus go round the history question's two buttons, Option+Tab in Safari too", async ({ page, mock, browserName }) => {
    await historyQuestionKeys(page, mock, browserName);
  });

  onBothSides(() => {
    test("phone: a field the keyboard reaches at the foot of the screen shows whole, clear of its edge", async ({ page, mock, browserName }) => {
      await fieldsClearOfTheEdge(page, mock, browserName);
    });

    test("phone: each setting shows its unit inside its box, beside its name", async ({ page, mock }) => {
      await settingsUnits(page, mock);
    });

    test("phone: a sleeping laptop and an offline machine are said quietly; a device never seen is not seen yet", async ({ page, mock }) => {
      await awayMachines(page, mock);
    });
  });

  test("phone: what a machine reports of its hardware stands beside its name, and whole on its page", async ({ page, mock }) => {
    await hardware(page, mock);
  });

  test.describe("with sessions of our own", () => {
    test.use({ ourSessions: true });

    test("phone: the daily limits open from their row and by their address, and are saved from their sheet", async ({ page, mock, browserName }) => {
      await limitsSheet(page, mock, browserName);
    });
  });

  test("phone: a hub that can take on a machine says how, until the machine is there", async ({ page, mock, browserName }) => {
    await connectSheet(page, mock, browserName);
  });

  test("phone: a server without SSH comes in by one line and its word", async ({ page, mock, browserName }) => {
    test.slow();
    await serverByLine(page, mock, browserName);
  });

  test("phone: a new server asks on Home too, and every open page follows the one answer", async ({ page, mock, browserName }) => {
    test.slow();
    await serverAsksOnHome(page, mock, browserName);
  });

  test("phone: a line leaves nothing behind when the page was away or signed out", async ({ page, mock }) => {
    test.slow();
    await serverWhileAway(page, mock);
  });

  test("phone: an add that stopped says how to go on, until the owner takes it away", async ({ page, mock, browserName }) => {
    test.slow();
    await stoppedAdds(page, mock, browserName);
  });

  onBothSides(() => {
    test("phone: several servers have their own names, states and buttons, and a tap on one changes no other", async ({ page, mock, browserName }) => {
      test.slow();
      await severalServers(page, mock, browserName, `several-servers-390-${browserName}`);
    });
  });

  test.describe("with sessions of our own", () => {
    test.use({ ourSessions: true });

    test("phone: a machine's line counts what its page lists, and a stop asks only about what works there", async ({ page, mock }) => {
      await lineAndListAgree(page, mock);
    });

    test("phone: the sessions on a machine's page keep their places, and one that asks is seen to go to the top", async ({ page, mock }) => {
      await sessionsKeepTheirPlaces(page, mock);
    });
  });
});

test.describe("pictures in Safari", () => {
  test.use({ deviceScaleFactor: 2 });

  // `LF_SHOTS_DIR=<dir> npx playwright test e2e/machines.spec.ts -g pictures --project webkit-iphone`;
  // machines.laptop.spec.ts and settings.laptop.spec.ts take every screen in Chromium.
  test("the machines, their warnings, a server, the history question and Settings", async ({ page, mock, browserName }) => {
    test.skip(SHOTS_DIR === "" || browserName !== "webkit", "LF_SHOTS_DIR=<dir> writes them, in WebKit");
    test.setTimeout(300_000);
    const overlay = await statusOverlay(page);
    overlay.warnings((router) => [...router, cleanupFailing(Date.now())]);
    for (const scheme of ["dark", "light"] as const) {
      const name = (scene: string) => `webkit-${scene}-390-${scheme}`;
      await page.emulateMedia({ colorScheme: scheme });
      await leaveApp(page);
      await mock.reset();
      await page.context().clearCookies();
      await page.evaluate(() => localStorage.clear());
      await openSignedIn(page, mock, "/#/machines", { stepUp: true });
      await expect(lineOf(serverRow(page))).toHaveText(serverSays(mock));
      await shot(page, name("machines"));
      await page.goto(`/#/machines/${SERVER}`);
      await expect(page.getByRole("button", { name: "Remove this server" })).toBeVisible();
      await shot(page, name("machine-server"));
      await page.goto("/#/settings");
      await expect(page.getByRole("button", { name: "Sign out" })).toBeVisible();
      await shot(page, name("settings"));
      await page.goto(HUB);
      await page.getByLabel("Keep file history").fill("1");
      await save(page).click();
      await expect(page.getByRole("alertdialog", { name: "Keep file history for 1 day instead of 30?" })).toBeVisible();
      await shot(page, name("hub-history-question"));
      await page.keyboard.press("Escape");
      await page.goto("/#/settings/file-apps");
      await expect(page.locator('[data-slot="list-row"]')).toHaveCount(1);
      await shot(page, name("file-apps"));
    }
  });
});
