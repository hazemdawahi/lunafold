// SHOULD (integration phase 3): the demo loop with the phone side on the real web page (router/web/dist, served by the
// harness router) in Chromium with a phone profile and a virtual WebAuthn authenticator. The video is saved to
// docs/integration/demo/. Opt-in with LUNAFOLD_E2E_PAGE=1: it needs the page built and Playwright's Chromium cached.
import { createHash, X509Certificate } from "node:crypto";
import { existsSync, mkdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { chromium, devices, type Locator, type Page } from "playwright-core";
import { describe, expect, it } from "vitest";
import { harnessEnv, REPO_ROOT } from "../src/paths.ts";
import { localTree, step, waitForSameFiles } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const enabled = process.env.LUNAFOLD_E2E_PAGE === "1";
const gate = await scenarioGate(env);
const HANDOFF_MS = 90_000;
const VIDEO = join(REPO_ROOT, "docs", "integration", "demo", "demo-loop-phone.webm");

const PROMPTS = {
  start: "fake:write notes/a.md first file from the laptop\nfake:echo hello from the laptop",
  long: "fake:write notes/before-sleep.md written on the laptop before sleep\nfake:sleep 120000\nfake:write notes/never.md this turn was cut",
  cloud: "fake:write notes/cloud.md written on the cloud machine\nfake:echo hello from the cloud",
  back: "fake:write notes/back.md back on the laptop\nfake:echo hello again from the laptop",
};
/** The machine's continuation prompt (handoff.md §11.4) starts with this. */
const CONTINUATION = "Lunafold stopped your last turn before it ended, and now continues this session on the cloud machine.";

/** The browser trusts exactly the run's server key (the per-run CA is in no trust store), not every certificate. */
function spkiHash(certPath: string): string {
  const spki = new X509Certificate(readFileSync(certPath)).publicKey.export({ type: "spki", format: "der" });
  return createHash("sha256").update(spki).digest("base64");
}

async function send(page: Page, text: string): Promise<void> {
  const box = page.getByLabel("Message");
  await box.fill(text);
  await page.getByRole("button", { name: "Send" }).click();
  await waitFor("the message box is cleared", async () => ((await box.inputValue()) === "" ? true : undefined), { timeoutMs: 15_000 });
}

/** The agent's answer, as its own text on the page (the prompt that asked for it contains it too, after `fake:echo`). */
async function seeAnswer(page: Page, text: string, timeoutMs: number): Promise<void> {
  await page.getByText(text, { exact: true }).first().waitFor({ state: "visible", timeout: timeoutMs });
}

if (!enabled || gate.binaries === null) {
  it.skip(`demo loop on the page waits for: ${enabled ? gate.missing.join("; ") : "LUNAFOLD_E2E_PAGE=1"}`, () => {});
}

describe.skipIf(!enabled || gate.binaries === null)("demo loop with the phone on the web page", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));

  it("drives the demo loop from the page and records it", async () => {
    expect(existsSync(join(REPO_ROOT, "router", "web", "dist", "index.html")), "router/web/dist is built (make web-build)").toBe(true);
    const s = stack();
    const { laptop, runner } = s;
    if (laptop === null || runner === null) throw new Error("the stack has no devices");
    const phone = s.phone;
    const laptopId = s.boot.laptop.device.deviceId;
    const machineId = s.machine.device.deviceId;
    const machineRoot = runner.spaceRoot(s.space.davName);
    const where = async (id: string) => {
      const ss = await phone.session(id);
      return `${ss.state}@${ss.where}/${ss.lastHolderDeviceId === laptopId ? "laptop" : ss.lastHolderDeviceId === machineId ? "machine" : ss.lastHolderDeviceId}`;
    };
    // The page calls a machine by its own name.
    const known = await phone.devices();
    const [laptopName, machineName] = [laptopId, machineId].map((id) => known.find((d) => d.deviceId === id)?.name ?? "") as [string, string];
    expect([laptopName, machineName], "both machines have a name").not.toContain("");

    mkdirSync(join(REPO_ROOT, "docs", "integration", "demo"), { recursive: true });
    const browser = await chromium.launch({ headless: true, args: [`--ignore-certificate-errors-spki-list=${spkiHash(s.certs.certPath)}`] });
    try {
      const context = await browser.newContext({ ...devices["Pixel 7"], recordVideo: { dir: join(s.runDir, "video") } });
      const page = await context.newPage();
      const cdp = await context.newCDPSession(page);
      await cdp.send("WebAuthn.enable", { enableUI: false });
      await cdp.send("WebAuthn.addVirtualAuthenticator", {
        options: { protocol: "ctap2", transport: "internal", hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true },
      });

      await step("the laptop is online and present", "router presence (modes.md §2)", async () => {
        await waitFor("laptop presence online", async () => ((await phone.devices()).find((d) => d.deviceId === laptopId)?.presence === "online" ? true : undefined), { timeoutMs: 30_000 });
      });

      await step("the phone sets up a passkey from a setup link", "router setup codes and passkey registration (auth.md §2-3); page /setup", async () => {
        // The owner's signed-in client mints it with a step-up: admin tokens may only while no passkey exists (auth.md §4.2).
        await phone.stepUp();
        const { code } = (await phone.web<{ code: string }>("POST", "/v1/setup-codes", {})).body;
        await page.goto(`${s.router.url}/setup#code=${code}`);
        await page.getByLabel("Passkey name").fill("E2E Pixel");
        await page.getByRole("button", { name: "Create passkey" }).click();
        await page.waitForURL(/\/#\/$/, { timeout: 30_000 });
      });

      const sessionId = await step("the phone starts a session on the page; it runs on the laptop", "page New session; router session.create; daemon", async () => {
        // The list of sessions of an earlier version: it opens Home.
        await page.goto(`${s.router.url}/#/sessions`);
        await page.getByRole("button", { name: "New session" }).click();
        await page.getByRole("textbox", { name: "What would you like to build?" }).fill(PROMPTS.start);
        await page.getByRole("button", { name: "Start", exact: true }).click();
        await page.waitForURL(/#\/s\/[0-9a-f-]{36}$/, { timeout: 60_000 });
        const id = new URL(page.url()).hash.slice("#/s/".length);
        await waitFor("the first turn ran on the laptop", async (seen) => ((seen.value = await where(id)) === "idle@laptop/laptop" ? true : undefined), { timeoutMs: 60_000 });
        await seeAnswer(page, "hello from the laptop", 30_000);
        return id;
      });

      await step("the phone prompts a long task from the page; it runs on the laptop", "page composer; router prompt queue (modes.md §7)", async () => {
        await send(page, PROMPTS.long);
        await waitFor("the turn runs on the laptop", async (seen) => ((seen.value = await where(sessionId)) === "running@laptop/laptop" && localTree(laptop.spacePath).has("notes/before-sleep.md") ? true : undefined), {
          timeoutMs: 30_000,
        });
      });

      const banner = (text: string) => page.locator('[data-slot="session-banner"]', { hasText: text });
      await step("the laptop sleeps mid-task and the page says that the session waits; one Continue moves it to the cloud", "test hooks; modes.md §3.2, §4.1 (D-450, D-452); handoff (handoff.md §2-3)", async () => {
        await laptop.control.power("will_sleep");
        await laptop.control.network(false);
        const asleep = banner(`${laptopName} is asleep. This session waits.`);
        await asleep.getByRole("button", { name: `Continue on ${machineName}` }).click({ timeout: 30_000 });
        await waitFor("the session ran its continuation on the machine", async (seen) => ((seen.value = await where(sessionId)) === "idle@cloud/machine" ? true : undefined), { timeoutMs: HANDOFF_MS });
      });

      await step("the phone prompts the session on the cloud from the page and sees the answer", "page live events; runner", async () => {
        await send(page, PROMPTS.cloud);
        await seeAnswer(page, "hello from the cloud", 60_000);
        await waitFor("the cloud turn ended", async (seen) => ((seen.value = await where(sessionId)) === "idle@cloud/machine" && localTree(machineRoot).has("notes/cloud.md") ? true : undefined), {
          timeoutMs: 60_000,
        });
      });

      await step("the laptop wakes; the session stays on the cloud machine; a tap on the laptop in the page's machine list moves it, then the next prompt runs there", "D-450 (modes.md §1); page machine list (handoff.md §6)", async () => {
        await laptop.control.power("did_wake");
        await laptop.control.network(true);
        await laptop.waitConnected();
        await waitFor("the cloud's file reached the laptop", () => (localTree(laptop.spacePath).has("notes/cloud.md") ? true : undefined), { timeoutMs: 60_000 });
        // The bar at the top of the session names the machine it runs on, and opens the list of all of them.
        const on = (name: string) => page.getByRole("button", { name: `Machine: ${name}`, exact: true });
        await on(machineName).waitFor({ state: "visible", timeout: 30_000 });
        expect(await where(sessionId), "the session stays on the cloud machine").toBe("idle@cloud/machine");
        // The laptop's row is a button once the hub says that it is there again.
        await on(machineName).click();
        await page.getByRole("dialog", { name: "Machine" }).getByRole("button", { name: laptopName }).click({ timeout: 30_000 });
        await on(laptopName).waitFor({ state: "visible", timeout: 30_000 });
        await send(page, PROMPTS.back);
        await waitFor("the session ran on the laptop again", async (seen) => ((seen.value = await where(sessionId)) === "idle@laptop/laptop" ? true : undefined), { timeoutMs: HANDOFF_MS });
        await seeAnswer(page, "hello again from the laptop", 30_000);
      });

      await step("the page shows each prompt and each answer once", "page chat view (IM-20, stream.md §8.5)", async () => {
        // Matches below the top bar (its <header> titles the session with the first prompt); each described by where it
        // sits, so a failure shows what the page repeats.
        const shown = (loc: Locator) =>
          loc.evaluateAll((els) =>
            els.filter((e) => e.closest("header") === null).map((e) => [e.tagName, e.getAttribute("class") ?? "", e.parentElement?.closest("[class]")?.getAttribute("class") ?? ""].join(" | ")),
          );
        for (const p of Object.values(PROMPTS)) expect(await shown(page.getByText(p.split("\n")[0] as string)), p).toHaveLength(1);
        // The machine's continuation prompt (handoff.md §11) has a transcript copy without a promptId too.
        expect(await shown(page.getByText(CONTINUATION)), "continuation").toHaveLength(1);
        for (const a of ["hello from the laptop", "hello from the cloud", "hello again from the laptop"]) {
          expect(await shown(page.getByText(a, { exact: true })), a).toHaveLength(1);
        }
      });

      await step("each move reads as one move; Lunafold's continuation prompt is a note", "page chat view (handoff.md §2.1, §11)", async () => {
        const chat = page.locator('[data-slot="chat"]');
        // Everything between the messages, in its order: the small lines, and the notes with the words inside them.
        const texts = await chat.locator('[data-slot="chat-note"], [data-slot="chat-notice"], [data-slot="chat-alert"], [data-slot="sys-note"]').allTextContents();
        const once = (t: string) => expect(texts.filter((x) => x === t), t).toHaveLength(1);
        const [toMachine, toLaptop] = [`Now on ${machineName}`, `Now on ${laptopName}`];
        // The cut turn ends once, after its last record; one marker says where the session went.
        once("Stopped");
        once(toMachine);
        once(toLaptop);
        expect(texts.indexOf(toMachine)).toBe(texts.indexOf("Stopped") + 1);
        // One marker for each move, and nowhere in the conversation the words of the cut itself.
        expect(texts.filter((x) => /^(Now on|Resumed on) /.test(x)), "a second marker").toEqual([toMachine, toLaptop]);
        expect((await chat.locator("> *").allTextContents()).filter((x) => x.includes("Request interrupted by user")), "the cut's interrupt marker").toEqual([]);
        // The continuation prompt follows the marker as a closed note holding the full text, not as the owner's message.
        const notes = texts.flatMap((x, i) => (x.startsWith("Lunafold asked the agent to continue") ? [i] : []));
        expect(notes, "one continuation note").toHaveLength(1);
        expect(notes[0]).toBeGreaterThan(texts.indexOf(toMachine));
        expect(texts[notes[0] as number]).toContain(CONTINUATION);
        expect(await chat.locator('details[data-slot="sys-note"]').evaluateAll((els) => els.map((e) => (e as HTMLDetailsElement).open)), "closed").toEqual([false]);
        expect(await chat.locator('[data-slot="msg-user"]', { hasText: CONTINUATION }).count()).toBe(0);
      });

      await step("files match on the laptop, the machine and the router", "A1 sync", async () => {
        const files = await waitForSameFiles({ laptop: laptop.spacePath, machine: machineRoot }, phone, s.spaceNs, 60_000);
        expect([...files.keys()].sort()).toEqual(["notes/a.md", "notes/back.md", "notes/before-sleep.md", "notes/cloud.md"]);
      });

      await page.waitForTimeout(1_500); // the last frames show the final state
      await context.close();
      await page.video()?.saveAs(VIDEO);
      expect(existsSync(VIDEO)).toBe(true);
    } finally {
      await browser.close();
    }
  }, 300_000);
});
