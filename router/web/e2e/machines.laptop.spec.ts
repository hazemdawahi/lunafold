import type { Locator, Page } from "@playwright/test";
import { expect, leaveApp, onBothSides, openSignedIn, test, type MockClient } from "./fixtures.ts";
import { LAPTOP, PHONE, shot, SHOTS_DIR, TABLET, wants, wantsWidth, wholeShot, type Size } from "./look.ts";
import {
  addPictures,
  awayMachines,
  backToTheRow,
  cleanupFailing,
  cleanupWarning,
  comingBack,
  COMPUTER,
  connectSheet,
  hardware,
  historyQuestion,
  holdBack,
  HUB,
  limitsSheet,
  lineAndListAgree,
  lineOf,
  liveShot,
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
  serverByLine,
  sessionsKeepTheirPlaces,
  settingsUnits,
  sheetsKeepTheirHeight,
  signInOn,
  statusOverlay,
  severalServers,
  stoppedAdds,
  theCopyKeepsItsPlaces,
  waitsInItsShape,
  type StatusOverlay,
} from "./machines-cases.ts";

// Machines on a tablet, 820x1180 (the sidebar collapsed to icons), and at laptop size, 1440x900. The Playwright project
// "chromium-laptop" runs this file; machines.spec.ts has the phone.

for (const size of [TABLET, LAPTOP]) {
  test.describe(`${size.width} wide`, () => {
    test.use({ viewport: size });

    onBothSides(() => {
      test("the machines and the hub in one readable column beside the sidebar", async ({ page, mock, browserName }) => {
        await machinesScreen(page, mock, browserName);
      });
    });

    for (const which of MACHINE_PAGES) {
      test(`${which.name} beside the sidebar, readable and reachable by keyboard, with its sheet`, async ({ page, mock, browserName }) => {
        await machinePage(page, mock, which, browserName);
      });
    }

    test("what stands in for Machines, a machine and the hub has their shape, and they fade in", async ({ page, mock, browserName }) => {
      test.slow();
      await waitsInItsShape(page, mock, MACHINES_ON_THEIR_WAY, browserName);
    });

    onBothSides(() => {
      test("opened with last time's copy, nothing on Machines and its pages moves when the hub answers", async ({ page, mock }) => {
        await theCopyKeepsItsPlaces(page, mock);
      });
    });

    test.describe("with sessions of our own", () => {
      test.use({ ourSessions: true });

      test("a sheet is as high while its content comes as it is in the end", async ({ page, mock }) => {
        await sheetsKeepTheirHeight(page, mock);
      });
    });

    onBothSides(() => {
      test("a computer that joined says how much is back, in its row and on its page, then that everything is there", async ({ page, mock }) => {
        await comingBack(page, mock, `w${size.width}`);
      });
    });

    test.describe("with sessions of our own", () => {
      test.use({ ourSessions: true });

      test("the question before a lost computer is removed says which sessions go on, and where", async ({ page, mock }) => {
        await lostComputer(page, mock, `w${size.width}`);
      });
    });

    test("a row opens its page, and the way back gives it the focus again", async ({ page, mock }) => {
      await backToTheRow(page, mock);
    });

    onBothSides(() => {
      test("a failing cleanup shows on the hub's row in short, and on its page with its reason, its first failure and its next try", async ({ page, mock }) => {
        await cleanupWarning(page, mock);
      });
    });

    test.describe("with sessions of our own", () => {
      test.use({ ourSessions: true });

      test("every other warning stands in words at its one place, on a machine or in Settings", async ({ page, mock }) => {
        await noticesAtTheirPlace(page, mock);
      });
    });

    test("a lower Keep file history asks first; only Delete older history sends the confirmation", async ({ page, mock, browserName }) => {
      await historyQuestion(page, mock, browserName);
    });

    onBothSides(() => {
      test("each setting shows its unit inside its box, as wide as a number needs", async ({ page, mock }) => {
        await settingsUnits(page, mock);
      });
    });

    test("what a machine reports of its hardware stands beside its name, and whole on its page", async ({ page, mock }) => {
      await hardware(page, mock);
    });

    test.describe("with sessions of our own", () => {
      test.use({ ourSessions: true });

      test("a machine is started, stopped, renamed and removed, and nothing of what a hub rents is said or changed", async ({ page, mock }) => {
        await nothingRented(page, mock);
      });

      test("the daily limits open from their row and by their address, and are saved from their sheet", async ({ page, mock, browserName }) => {
        await limitsSheet(page, mock, browserName);
      });
    });

    test("a hub that can take on a machine says how, until the machine is there", async ({ page, mock, browserName }) => {
      await connectSheet(page, mock, browserName);
    });

    test("a server without SSH comes in by one line and its word", async ({ page, mock, browserName }) => {
      test.slow();
      await serverByLine(page, mock, browserName);
    });

    test("an add that stopped says how to go on, until the owner takes it away", async ({ page, mock, browserName }) => {
      test.slow();
      await stoppedAdds(page, mock, browserName);
    });

    onBothSides(() => {
      test("several servers have their own names, states and buttons, and a tap on one changes no other", async ({ page, mock, browserName }) => {
        test.slow();
        await severalServers(page, mock, browserName, `several-servers-${size.width}`);
      });
    });

    test.describe("with sessions of our own", () => {
      test.use({ ourSessions: true });

      test("a machine's line counts what its page lists, and a stop asks only about what works there", async ({ page, mock }) => {
        await lineAndListAgree(page, mock);
      });

      test("the sessions on a machine's page keep their places, and one that asks is seen to go to the top", async ({ page, mock }) => {
        await sessionsKeepTheirPlaces(page, mock);
      });
    });
  });
}

/** The line that the first words of `l` stand on. */
const baseline = (l: Locator) =>
  l.evaluate((el) => {
    const words = document.createTreeWalker(el, NodeFilter.SHOW_TEXT).nextNode()!.parentElement!;
    // An empty box in a line of text stands on that line.
    const mark = document.createElement("span");
    mark.style.cssText = "display: inline-block; width: 0; height: 0";
    words.prepend(mark);
    const { bottom } = mark.getBoundingClientRect();
    mark.remove();
    return bottom;
  });

test.describe("1440 wide, in English", () => {
  test.use({ viewport: LAPTOP, locale: "en-US" });

  onBothSides(() => {
    test("a sleeping laptop and an offline machine are said quietly; a device never seen is not seen yet", async ({ page, mock }) => {
      await awayMachines(page, mock);
    });

    test("what each machine does now stands in a column of its own, on the line of the name", async ({ page, mock }) => {
      await mock.home("busy");
      await openSignedIn(page, mock, "/#/machines");
      await expect(lineOf(machineRow(page, "build-box"))).toHaveText(mock.ourSessions ? "5 sessions, 4 need you" : on(mock));
      const lines = page.locator('[data-slot="machines-screen"] [data-slot="row-line"]');
      await expect(lines).toHaveCount(mock.ourSessions ? 6 : 5);
      const [names, says] = await Promise.all([page.locator('[data-slot="machines-screen"] [data-slot="row-name"]').all(), lines.all()]);
      const starts = await Promise.all(says.map(async (l) => Math.round((await l.boundingBox())!.x)));
      expect(new Set(starts).size).toBe(1);
      const apart: string[] = [];
      const sameLine = async (name: Locator, words: Locator) => {
        const by = (await baseline(words)) - (await baseline(name));
        if (Math.abs(by) > 0.6) apart.push(`${await name.textContent()}: ${by}`);
      };
      // One of them is asleep: its words stand on the line, whatever the moon before them does.
      await expect(lines.filter({ hasText: "Asleep" })).toHaveCount(1);
      for (const [i, line] of says.entries()) await sameLine(names[i]!, line);

      // The sessions on a machine's page: the title, what goes on there, the project.
      await machineRow(page, "build-box").getByRole("link", { name: "build-box" }).click();
      const sessions = page.locator('[data-slot="machine-sessions"] [data-slot="session-row"]');
      await expect(sessions).toHaveCount(mock.ourSessions ? 6 : 0);
      for (const row of await sessions.all()) for (const words of await row.locator(":scope > span").all()) await sameLine(row.getByRole("link"), words);

      // What the hub does by itself, beside its name.
      await page.goto(HUB);
      const advanced = page.getByRole("button", { name: /^Advanced/ });
      await sameLine(advanced.getByText("Advanced", { exact: true }), advanced.getByText("Works by itself", { exact: true }));
      expect(apart).toEqual([]);
    });
  });
});

test.describe("pictures of Machines", () => {
  test.use({ deviceScaleFactor: 2, locale: "en-US" });

  test("a new server: the sheet, its line, its word, and an add that stopped", async ({ page, mock }) => {
    test.skip(SHOTS_DIR === "" || !wants("add"), "LF_SHOTS_DIR=<dir> writes them");
    test.setTimeout(300_000);
    for (const size of [PHONE, LAPTOP].filter((s) => wantsWidth(s.width))) {
      for (const scheme of ["dark", "light"] as const) await addPictures(page, mock, size, scheme);
    }
  });

  // `LF_SHOTS_DIR=<dir> npx playwright test machines.laptop -g pictures` writes them: every screen of the place and its
  // sheets at 390, 820 and 1440 px, dark and light, on its way, loaded, empty and failing.
  test("the machines, their pages and sheets, the hub and the history question", async ({ page, mock }) => {
    test.skip(SHOTS_DIR === "", "LF_SHOTS_DIR=<dir> writes them");
    test.setTimeout(900_000);
    const overlay = await statusOverlay(page);
    for (const size of [PHONE, TABLET, LAPTOP].filter((s) => wantsWidth(s.width))) {
      for (const scheme of ["dark", "light"] as const) await pictures(page, mock, overlay, size, scheme);
    }
  });
});

const GIB = 1024 ** 3;

async function pictures(page: Page, mock: MockClient, overlay: StatusOverlay, size: Size, scheme: "dark" | "light"): Promise<void> {
  const name = (scene: string) => `${scene}-${size.width}-${scheme}`;
  /** Signed in and off the app, with nothing kept from last time: the same address again would not load the page anew. */
  const ready = async (before?: () => Promise<void> | void) => {
    overlay.machine(null);
    overlay.warnings(null);
    overlay.hub(null);
    await leaveApp(page);
    await mock.reset();
    await page.context().clearCookies();
    await page.evaluate(() => localStorage.clear());
    await page.setViewportSize(size);
    await page.emulateMedia({ colorScheme: scheme });
    await before?.();
    await signInOn(page, size);
  };
  const fresh = async (route: string, before?: () => Promise<void> | void) => {
    await ready(before);
    await page.goto(route);
    await expect(page.locator('[data-slot="screen-header"]').first()).toBeVisible();
  };
  /** The screen while the hub does not answer: skeletons in the shape of what comes. */
  const loading = async (route: string, scene: string) => {
    await ready();
    // It knows who is there, and nothing else yet.
    for (const path of ["/v1/status", "/v1/sessions", "/v1/ws/view"]) await mock.delay(60_000, { path });
    await page.goto(route);
    await expect(page.locator('main [aria-busy="true"]').first()).toBeAttached();
    await page.waitForTimeout(700);
    await shot(page, name(scene));
    await mock.delay(0);
  };
  /** The screen that is open now as it opens the next time: with its copy of now, while the hub is on its way. */
  const opening = async (scene: string) => {
    const route = new URL(page.url()).hash;
    await expect(page.locator('main [data-slot="skeleton"]')).toHaveCount(0);
    await expect.poll(() => page.evaluate(() => localStorage.getItem("lunafold.last"))).not.toBeNull();
    await leaveApp(page);
    await mock.delay(60_000, { path: "/v1/ws/view" });
    const release = await holdBack(page, /\/v1\/(status|sessions)(\?.*)?$/);
    await page.goto(`/${route}`);
    await expect(page.locator('main [data-slot="skeleton"]').first()).toBeAttached();
    await page.waitForTimeout(700);
    await shot(page, name(scene));
    await release();
    await mock.delay(0);
  };
  const busy = async () => {
    await mock.home("busy");
    overlay.hub(() => ({ connects: ["computer", "server"] }));
    await mock.patchDevice("machine", { hardware: { cpus: 32, memoryBytes: 125.6 * GIB, diskBytes: 1800 * GIB, gpus: [] }, diskFreeBytes: 900 * GIB, fileSync: { reportedAt: Date.now(), state: "moving", up: 30, down: 7 } });
  };
  const box = machineRow(page, "build-box");
  const page1 = page.locator('[data-slot="machine-page"]');

  if (wants("machines")) {
    await fresh("/#/machines", busy);
    await expect(box).toContainText("4 need you");
    await liveShot(page, name("machines"));
    await box.getByRole("button", { name: "Stop build-box" }).click();
    await expect(page.getByRole("alertdialog")).toBeVisible();
    await liveShot(page, name("machines-stop"));
    await page.keyboard.press("Escape");
    await page.goto("/#/machines?connect=1");
    await expect(page.getByRole("dialog", { name: "Connect a machine" })).toBeVisible();
    await liveShot(page, name("machines-connect"));
    await page.goto("/#/machines?limits=1");
    await expect(page.getByRole("dialog", { name: "Daily limits" })).toBeVisible();
    await shot(page, name("machines-limits"));
    await page.keyboard.press("Escape");
    await loading("/#/machines", "machines-loading");
    // Set up without a server, and no computer there yet.
    await fresh("/#/machines", async () => {
      await mock.home("first");
      overlay.machine({ provider: "none", state: "not_configured", deviceId: null, size: null });
      overlay.hub(() => ({ devices: [] }));
    });
    await shot(page, name("machines-empty"));
  }

  if (wants("failing")) {
    // A server that did not start and is tried again, and a tap that the hub refuses.
    await fresh("/#/machines", async () => {
      await mock.home("first");
      overlay.machine({ state: "failed", startedAt: null, retry: null, lastError: { code: "machine_start_timeout", message: "the server did not connect in time", retryable: true, details: {} } });
    });
    await expect(box).toContainText("Did not start");
    await mock.fail({ method: "POST", path: "/v1/machine/start", status: 503, code: "unavailable", times: 3 });
    await box.getByRole("button", { name: "Start build-box" }).click();
    await expect(page.getByText(/^Not started\. /)).toBeVisible();
    await shot(page, name("failing-start"));
    await box.getByRole("link").click();
    await expect(page1).toContainText("Did not start");
    await shot(page, name("failing-server"));
  }

  if (wants("warnings")) {
    // The hub's own warning, and one of each kind a machine has.
    await fresh("/#/machines", async () => {
      await mock.warnings();
      overlay.warnings((router) => [...router.filter((w) => (w as { code: string }).code !== "cleanup_failing"), cleanupFailing(Date.now())]);
    });
    await expect(page.locator('[data-slot="warning"]').first()).toBeVisible();
    await shot(page, name("warnings"));
    await wholeShot(page, name("warnings-whole"), size);
  }

  if (wants("machine-")) {
    await fresh("/#/machines", busy);
    await box.getByRole("link").click();
    await expect(page1).toContainText("Sessions here");
    await liveShot(page, name("machine-server"));
    await wholeShot(page, name("machine-server-whole"), size);
    await page.goto(`/#/machines/${COMPUTER}`);
    await expect(page1).toContainText("macOS");
    await shot(page, name("machine-computer"));
    await page.getByRole("button", { name: "Remove this computer" }).click();
    await expect(page.getByRole("alertdialog")).toBeVisible();
    await shot(page, name("machine-remove"));
    await page.keyboard.press("Escape");
    await fresh(`/#/machines/${SERVER}`, busy);
    await expect(page1).toContainText("Sessions here");
    await opening("machine-server-opening");
    await fresh("/#/machines/server", async () => overlay.machine({ provider: "own", state: "not_configured", deviceId: null, size: null, region: null, startedAt: null, alwaysOn: true, claudeCodeVersion: null }));
    await expect(page1).toContainText("Not set up");
    await shot(page, name("machine-not-set-up"));
    await page.goto("/#/machines/dev_gone");
    await expect(page.getByRole("link", { name: "All machines" })).toBeVisible();
    await shot(page, name("machine-gone"));
  }

  if (wants("hub")) {
    await fresh(HUB, () => mock.home("busy"));
    await expect(page.getByLabel("Keep file history")).toHaveValue("30");
    await shot(page, name("hub"));
    await openAdvanced(page);
    await wholeShot(page, name("hub-whole"), size);
    await page.getByLabel("Big deletes: share").fill("0");
    await page.getByLabel("Wait for an answer").fill("90");
    await expect(page.getByText("Allowed: 1–100%.")).toBeVisible();
    await shot(page, name("hub-changed"));
    await page.getByRole("button", { name: "Discard changes" }).click();
    await opening("hub-opening");
    // A lower Keep file history: the question before older history is deleted.
    await fresh(HUB);
    await page.getByLabel("Keep file history").fill("1");
    await save(page).click();
    await expect(page.getByRole("alertdialog", { name: "Keep file history for 1 day instead of 30?" })).toBeVisible();
    await shot(page, name("hub-history-question"));
    await page.keyboard.press("Escape");
    await loading(HUB, "hub-loading");
  }
}
