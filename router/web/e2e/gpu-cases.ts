import { readFileSync } from "node:fs";
import type { Locator, Page } from "@playwright/test";
import type { GpuReport, MachinePower } from "../src/contract.ts";
import { expect, openSignedIn, type MockClient } from "./fixtures.ts";
import { named, noSidewaysScroll, readable, shot, type Size } from "./look.ts";
import { signInOn } from "./machines-cases.ts";
import { SCENE } from "./mock/home.ts";
import { openServer, SERVER } from "./power-cases.ts";

// A server's graphics card on its page (contracts/files-api.md §12, contracts/machine.md §7.11): how far its setup is, the
// one restart, and what stands before a Stop. gpu.spec.ts runs these cases in both phone browsers, gpu.laptop.spec.ts at
// 1440x900. The lines are the contract's own, read from its tables.

const NAME32 = "build-box-in-the-cellar-number-2";
const CARD64 = `NVIDIA RTX PRO 6000 Blackwell Server Edition ${"X".repeat(19)}`;
const ON: Partial<MachinePower> = { state: "on", can: { start: false, stop: true, restart: true } };

/** Each row `| state or reason | line |` of the tables of machine.md §7.2 and §7.11. */
const LINES = new Map(
  [...readFileSync(new URL("../../../contracts/machine.md", import.meta.url), "utf8").split("### 7.2 ")[1]!.matchAll(/^\| (`[^|]+) \| ([^|]+) \|$/gm)].map((m) => [
    m[1]!.replaceAll("`", ""),
    m[2]!,
  ]),
);
function lineOf(row: string, name = "build-box", card = "NVIDIA L4"): string {
  const line = LINES.get(row);
  if (line === undefined) throw new Error(`machine.md has no line for ${row}`);
  return line.replaceAll("{name}", name).replaceAll("{card}", card).replaceAll("{detail}", "a word of apt").replaceAll("{kernel}", "6.8.0-60-generic").replaceAll("{seen}", "up 12 days").replace(/[[\]]/g, "");
}
const gpu = (over: Partial<GpuReport> = {}): GpuReport => ({ state: "ready", maker: "nvidia", card: "NVIDIA L4", count: 1, line: "ready", at: 1_797_431_400_000, ...over });
const FOUND = lineOf("found, needs driver");
const asksRestart = (over: Partial<GpuReport> = {}) => gpu({ state: "restart", restart: "owner", line: lineOf("restart, owner"), ...over });
const REASONS = "needs_root in_container system_unsupported passed_through shared_gpu needs_fabric_manager card_unsupported has_desktop low_disk packages_conflict no_network install_failed driver_broken driver_failed toolkit_unsupported docker_missing docker_unsupported docker_failed check_failed amd_driver_missing amd_no_compute start_failed".split(" ");

const row = (page: Page): Locator => page.locator('[data-slot="gpu"]');
const title = (page: Page): Locator => page.locator('[data-slot="gpu-title"]');
const says = (page: Page): Locator => page.locator('[data-slot="gpu-says"]');
const now = (page: Page): Locator => page.locator('[data-slot="machine-now"]');
const restartNow = (page: Page): Locator => row(page).getByRole("button", { name: "Restart now", exact: true });
const button = (within: Locator, name: string): Locator => within.getByRole("button", { name, exact: true });
const set = (mock: MockClient, g: GpuReport | null) => mock.patchDevice("machine", { gpu: g });
const posts = async (mock: MockClient, end: string) => (await mock.log()).filter((r) => r.method === "POST" && r.path === `/v1/machines/${SERVER}/${end}`).map((r) => r.body);

/** The card from the setup to the first session, without a tap. */
export async function fromSetupToReady(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, ON);
  await expect(row(page)).toHaveCount(0);
  await set(mock, gpu({ state: "setting_up", line: FOUND }));
  await expect(title(page)).toHaveText("Setting up the GPU, about 5 minutes");
  await expect(row(page)).toContainText(mock.ourSessions ? "Sessions can start meanwhile." : "The server works all the same.");
  await expect(says(page)).toHaveText(FOUND);
  await set(mock, gpu({ state: "setting_up", reason: "waits_for_quiet", line: lineOf("waits_for_quiet") }));
  await expect(title(page)).toHaveText("The GPU waits for a quiet moment");
  await expect(says(page)).toHaveText(lineOf("waits_for_quiet"));
  await set(mock, gpu());
  await expect(title(page)).toHaveText("NVIDIA L4, ready");
  await expect(says(page)).toHaveCount(0);
  await expect(row(page).getByRole("button")).toHaveCount(0);
  // The server starts again and has not said anything yet.
  await set(mock, null);
  await expect(row(page)).toHaveCount(0);
}

/** One tap, the reply ends first, and the server is Starting until it is back: never Offline. */
export async function aRestartIsOneTap(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, ON, "busy");
  await set(mock, asksRestart());
  await expect(title(page)).toHaveText("Restart build-box to use its GPU");
  await expect(says(page)).toHaveText(lineOf("restart, owner"));
  await expect(restartNow(page)).not.toHaveCSS("pointer-events", "none");
  await restartNow(page).click();
  await expect(now(page)).toHaveText(/ needs you first$/);
  await expect(page.getByRole("alertdialog")).toHaveCount(0);
  expect(await posts(mock, "restart")).toEqual([{}]);
  await expect(restartNow(page)).toHaveCount(0);
  await expect(title(page)).toHaveText("build-box restarts to use its GPU");
  // A reply is not cut for a restart, and it can be taken back.
  const card = page.locator('[data-slot="machine-card"]');
  await expect(button(card, "Stop now")).toHaveCount(0);
  await expect(button(card, "Keep it on")).toBeVisible();

  await mock.power({ state: "starting", restarting: true });
  await expect(now(page)).toHaveText("Restarting");
  await page.goto("/#/machines");
  const inList = page.getByRole("region", { name: "build-box", exact: true });
  await expect(inList).toContainText(/Restarting|Starting/);
  await expect(inList).not.toContainText("Offline");
  await page.goto(`/#/machines/${SERVER}`);
  await mock.power(ON);
  await set(mock, gpu());
  await expect(title(page)).toHaveText("NVIDIA L4, ready");
  expect(await posts(mock, "restart")).toEqual([{}]);
}

/** Programs that a restart would end are named first, also those that only the hub knows of. */
export async function programsAreAskedAbout(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, { ...ON, programs: [{ name: "train.py", since: 1 }] });
  await set(mock, asksRestart());
  const question = page.getByRole("alertdialog", { name: "Restart build-box?", exact: true });
  await expect(restartNow(page)).not.toHaveCSS("pointer-events", "none");
  await restartNow(page).click();
  await expect(question).toContainText("This program ends:");
  await expect(question).toContainText("train.py");
  await button(question, "Cancel").click();
  expect(await posts(mock, "restart")).toEqual([]);
  await mock.power({ programs: [] });
  await mock.fail({ method: "POST", path: `/v1/machines/${SERVER}/restart`, status: 409, code: "machine_busy", details: { programs: [{ name: "serve.py", since: 1 }] } });
  await restartNow(page).click();
  await expect(question).toContainText("serve.py");
  await button(question, "Restart").click();
  await expect(question).toHaveCount(0);
  await expect.poll(() => posts(mock, "restart")).toEqual([{}, { endPrograms: true }]);
}

/** Without a restart that the hub can do, the server's own line has the command. An older hub has no line at all. */
export async function noRestartHere(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, { state: "on" });
  await set(mock, asksRestart());
  await expect(says(page)).toContainText("on build-box: sudo reboot");
  await expect(restartNow(page)).toHaveCount(0);
  await mock.power(null);
  await expect(title(page)).toHaveText("Restart build-box to use its GPU");
  await expect(restartNow(page)).toHaveCount(0);
  await set(mock, null);
  await expect(row(page)).toHaveCount(0);
}

/** The next kernel is not whole: no restart is offered, and a Stop says so before its yes. */
export async function doNotRestart(page: Page, mock: MockClient): Promise<void> {
  const line = lineOf("next_kernel_incomplete");
  await openServer(page, mock, { state: "on" });
  await set(mock, gpu({ state: "unavailable", reason: "next_kernel_incomplete", line }));
  await expect(title(page)).toHaveText("Do not restart build-box yet");
  await expect(says(page)).toHaveText(line);
  await expect(row(page).getByRole("button")).toHaveCount(0);
  await button(page.locator('[data-slot="machine-card"]'), "Stop").click();
  const question = page.getByRole("alertdialog", { name: "Stop build-box?", exact: true });
  await expect(question).toContainText(line);
  expect(await posts(mock, "stop")).toEqual([]);
  await button(question, "Stop").click();
  await expect.poll(() => posts(mock, "stop")).toEqual([{}]);
}

/** Every reason has the server's own line, which cannot become anything else on the page. */
export async function everyReasonIsSaid(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, ON);
  for (const reason of [...REASONS, "of_a_newer_server"]) {
    const line = reason === "of_a_newer_server" ? "Not as <b>before</b>: https://example.com." : lineOf(reason);
    await set(mock, gpu({ state: "unavailable", reason, line }));
    await expect(says(page)).toHaveText(line);
    await expect(title(page)).toHaveText("NVIDIA L4, not ready");
  }
  await expect(says(page).locator("b, a")).toHaveCount(0);
  await set(mock, asksRestart({ reason: "lost", line: lineOf("lost") }));
  await expect(says(page)).toHaveText(lineOf("lost"));
  await expect(restartNow(page)).toBeVisible();
  for (const [reason, line] of [["not_agreed", FOUND], ["turned_off", lineOf("turned_off")]] as const) {
    await set(mock, gpu({ state: "off", reason, line }));
    await expect(title(page)).toHaveText("NVIDIA L4, not set up");
    await expect(says(page)).toHaveText(line);
    await expect(row(page).getByRole("group", { name: "The command that sets up the GPU" })).toHaveText("npx lunafold add user@server --gpu");
    await expect(row(page).getByRole("button", { name: /^Cop/ })).toBeVisible();
  }
}

/** The list and the picker of a new session have the card's name, and say when it is not ready. */
export async function theNameInLists(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, ON);
  await set(mock, gpu({ state: "setting_up", card: "NVIDIA GeForce RTX 4090", line: FOUND }));
  await page.goto("/#/machines");
  const inList = page.getByRole("region", { name: "build-box", exact: true });
  await expect(inList).toContainText("RTX 4090, not ready");
  // The picker of a new session, which is open when the card gets ready.
  await page.goto("/#/new");
  await page.getByRole("button", { name: "Machine: build-box", exact: true }).first().click();
  const option = page.locator('[data-slot="machine-option"]').filter({ hasText: "build-box" });
  await expect(option).toContainText("RTX 4090, not ready");
  await set(mock, gpu({ card: "NVIDIA GeForce RTX 4090", count: 2 }));
  await expect(option).toContainText("2 × RTX 4090");
  await expect(option).not.toContainText("not ready");
  await page.goto("/#/machines");
  await expect(inList).toContainText("2 × RTX 4090");
  await expect(inList).not.toContainText("not ready");
}

/** Long names, two and eight cards have their room. */
export async function longNamesHaveRoom(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, ON);
  await mock.patchDevice("machine", { name: NAME32 });
  await set(mock, asksRestart({ card: CARD64, line: lineOf("restart, owner", NAME32) }));
  await expect(title(page)).toHaveText(`Restart ${NAME32} to use its GPU`);
  await expect(restartNow(page)).toBeInViewport({ ratio: 1 });
  await noSidewaysScroll(page);
  await set(mock, gpu({ state: "off", card: CARD64, count: 8, line: lineOf("turned_off", NAME32, `8 x ${CARD64}`) }));
  await expect(title(page)).toHaveText(`8 × ${CARD64}, not set up`);
  await noSidewaysScroll(page);
  await set(mock, gpu({ card: CARD64, count: 2 }));
  await expect(title(page)).toHaveText(`2 × ${CARD64}, ready`);
  await noSidewaysScroll(page);
  await page.goto("/#/machines");
  await expect(page.getByRole("region", { name: NAME32, exact: true })).toBeVisible();
  await noSidewaysScroll(page);
}

const PICTURES: Record<string, GpuReport> = {
  setting_up: gpu({ state: "setting_up", line: FOUND }),
  ready: gpu({ card: "NVIDIA GeForce RTX 4090" }),
  restart: asksRestart(),
  do_not_restart: gpu({ state: "unavailable", reason: "next_kernel_incomplete", line: lineOf("next_kernel_incomplete") }),
  off: gpu({ state: "off", reason: "not_agreed", line: FOUND }),
};

export async function everyStateReads(page: Page, mock: MockClient): Promise<void> {
  await openServer(page, mock, ON);
  for (const [name, g] of Object.entries(PICTURES)) {
    await set(mock, g);
    await expect(row(page)).toBeVisible();
    await named(row(page));
    await readable(page, row(page), name);
  }
}

export async function pictures(page: Page, mock: MockClient, size: Size): Promise<void> {
  await openServer(page, mock, ON);
  await signInOn(page, size);
  await page.reload();
  for (const [name, g] of Object.entries(PICTURES)) {
    await set(mock, g);
    await expect(row(page)).toBeVisible();
    await shot(page, `${size.width}-gpu-${name}`);
  }
}

/** A session can begin while the card is set up: nothing on the page holds it back. */
export async function aSessionStartsMeanwhile(page: Page, mock: MockClient): Promise<void> {
  await mock.home("quiet");
  await mock.power(ON);
  await set(mock, gpu({ state: "setting_up", line: FOUND }));
  await openSignedIn(page, mock, `/#/s/${SCENE.checkout}`);
  await expect(page.locator('[data-slot="composer"]').getByRole("textbox", { name: "Message" })).toBeEditable();
}
