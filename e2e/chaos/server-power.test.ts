// Chaos: Stop and Start of a server of the owner's own (power.md §10 to §14). The hub, the laptop, the server or the
// network goes away between every two steps of a stop and of a start. However it goes, the card tells the truth within the
// limits, and the server is never off with something unsaved that nobody named. The server and AWS are stand-ins
// (src/provider-tools.ts); its start key is there, so a computer that is gone stops nothing for good.
import { existsSync, readdirSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { DEFAULTS, type MachinePower } from "../../contracts/ts/src/index.ts";
import { OFF_MS, ownServer } from "../src/own-server.ts";
import { harnessEnv } from "../src/paths.ts";
import { agentText, messageCopies, renderMap, step } from "../src/scenario.ts";
import { scenarioGate } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { expectContiguousSeqs, expectNoDuplicateInserts, expectPromptsRanOnce } from "./lib/network-checks.ts";
import { useNetworkRig } from "./lib/network-stack.ts";
import { killLaptop } from "./lib/power-faults.ts";
import { tickName, ticksPrompt } from "./lib/power-world.ts";
import { epochsWithTwoRunners } from "./lib/sessions-checks.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
/** The longest that a stop or a start may take to end in a state that stands (config.md §9), and some for the wait itself. */
const STOP_MS = DEFAULTS.powerOffWaitMs + DEFAULTS.powerSaveStallMs + 30_000;
const TICKS = 6;

if (gate.binaries === null) it.skip(`stop and start under chaos wait for: ${gate.missing.join("; ")}`, () => {});

describe.skipIf(gate.binaries === null)("chaos: a server is stopped and started", () => {
  const rig = useNetworkRig(env, gate.binaries!, { ownServer: { provider: "aws" } });
  const t = ownServer(() => rig().stack);

  const settled = (p: MachinePower) => p.state !== "stopping" && p.state !== "starting";
  /** Start, with the owner's unlock: the last one is some minutes old by then. */
  async function start(): Promise<void> {
    const { phone, machineId } = t.parts();
    await phone.stepUp();
    await phone.startServer(machineId);
  }
  /** Everything is there and works: what each case starts from. */
  async function calm(): Promise<void> {
    const { laptop, server, phone, machineId } = t.parts();
    rig().runnerProxy.heal();
    rig().laptopProxy.heal();
    if (laptop.daemon === null || !laptop.daemon.running) await laptop.start();
    await laptop.waitConnected();
    server.downMs = server.upMs = 2_000; // long enough to see each step
    const p = await t.power("no stop or start is going on", settled, STOP_MS);
    if (p.state !== "on" && p.can.start) await start();
    await t.ready();
    if ((await phone.machine()).power?.key === "none") {
      await phone.offerKey(machineId);
      await t.power("the key works", (x) => x.key === "ready");
    }
  }

  /** Waits until a stop or a start has ended, and holds the card against the server itself. */
  async function truth(what: string): Promise<MachinePower> {
    const { server } = t.parts();
    const p = await t.power(what, settled, STOP_MS);
    if (p.state === "off") {
      expect(server.on, "the card says off").toBe(false);
      if (p.left !== undefined) expect(p.left.names?.length ?? 0, `what is not saved has names: ${JSON.stringify(p.left)}`).toBeGreaterThan(0);
    } else {
      expect(server.on, `the card says ${p.state}`).toBe(true);
    }
    return p;
  }

  const faults = {
    "the hub": () => t.parts().s.router.restart(),
    "the laptop": async () => {
      const { laptop } = t.parts();
      await killLaptop(laptop);
      await sleep(3_000);
      await laptop.start();
    },
    "the server": async () => {
      t.parts().server.crashRunner();
      await sleep(1_000);
    },
    "the network": async () => {
      const { laptopProxy, runnerProxy } = rig();
      laptopProxy.partition();
      runnerProxy.partition();
      await sleep(8_000);
      laptopProxy.heal();
      runnerProxy.heal();
    },
  };
  // The points of a stop, and those of the start after it.
  const steps: { stop: MachinePower["step"]; start: "asked" | "booting" | "back" }[] = [
    { stop: "reply", start: "asked" },
    { stop: "saving", start: "booting" },
    { stop: "going_off", start: "back" },
  ];

  for (const [who, fault] of Object.entries(faults)) {
    for (const [i, at] of steps.entries()) {
      it(`${who} goes in the step ${at.stop} of a stop, and in a start once it is ${at.start}`, async () => {
        await calm();
        const { phone, server, machineId, root, laptop } = t.parts();
        const dir = `srv-${Object.keys(faults).indexOf(who)}${i}`;
        const sid = await t.sessionThere(`fake:write ${dir}/first.md first\nfake:echo first`);
        const { prompt } = await phone.prompt(sid, ticksPrompt(dir, TICKS, 1_000));
        await t.turn(sid, prompt.promptId, "turn.started");
        // On a busy computer the fault can be quicker than the agent: the file that a cut reply has to leave comes first.
        await waitFor("the reply's first file", () => (existsSync(join(root, dir, tickName(1))) ? true : undefined), { timeoutMs: 30_000 });
        const began = Date.now();
        await phone.stopServer(machineId);
        await t.power(`the step ${at.stop}`, (p) => settled(p) || p.step === at.stop || (at.stop === "saving" && p.step === "going_off"));
        await step(`chaos: ${who}`, "the case's own fault", fault);
        let p = await truth("the stop has ended");
        expect(Date.now() - began, "within the limits").toBeLessThan(STOP_MS + 30_000);
        if (p.state !== "off") {
          // It says why it is still on, and one more tap does it.
          expect(p.result, JSON.stringify(p)).toBeDefined();
          await t.power("Stop is there again", (x) => x.can.stop);
          await phone.stopServer(machineId);
          p = await truth("the second stop has ended");
        }
        expect(p, "the server is off").toMatchObject({ state: "off" });
        expect(server.events.filter((e) => e.at >= began && e.what === "off")).toHaveLength(1);

        // While it is off a message waits, and starts nothing.
        const waiting = await phone.prompt(sid, `fake:write ${dir}/after.md after\nfake:echo after`);
        await t.session(sid, "the message waits", (x) => x.queueLength === 1 && x.runnerDeviceId === null);
        expect(server.on).toBe(false);

        const ons = server.count("on");
        await start();
        if (at.start === "booting") await waitFor("the server starts", () => (server.count("on") > ons ? true : undefined), { timeoutMs: OFF_MS });
        if (at.start === "back") await t.power("the server is back", (x) => x.state === "on");
        await step(`chaos: ${who}`, "the case's own fault", fault);
        const back = await truth("the start has ended");
        expect(back, "the server is on").toMatchObject({ state: "on" });
        expect(server.count("on"), "one start").toBe(ons + 1);

        await t.session(sid, "both messages have their reply", (x) => x.state === "idle" && x.queueLength === 0 && x.lastHolderDeviceId === machineId, 120_000);
        await t.turn(sid, waiting.prompt.promptId, "turn.ended");
        // A runner that was killed took its agent along: its reply goes on as a continuation, in which the test agent does
        // not write the rest.
        const reply = await t.turn(sid, prompt.promptId, "turn.ended");
        const cut = reply.data.stopReason === "lease_lost";
        expect(cut, "only a killed server cuts a reply").toBe(who === "the server" && at.stop === "reply");
        if (cut) expect((await phone.allEvents(sid)).filter((e) => e.type === "turn.started" && e.data.source === "continuation")).toHaveLength(1);
        await waitFor("the files of both replies on the laptop", (seen) => {
          const want = ["first.md", "after.md", ...Array.from({ length: cut ? 1 : TICKS }, (_, n) => tickName(n + 1))];
          const missing = want.filter((f) => !existsSync(join(laptop.spacePath, dir, f)));
          seen.value = { missing, server: existsSync(join(root, dir)) ? readdirSync(join(root, dir)) : [] };
          return missing.length === 0 ? true : undefined;
        }, { timeoutMs: 90_000 });
        await t.allFilesTheSame();
        // The lines of a conversation come after the end of its reply, and later when the hub was away in between.
        const events = await waitFor("both messages in the conversation", async (seen) => {
          const all = await phone.allEvents(sid);
          const rendered = renderMap(all);
          const missing = [prompt.promptId, waiting.prompt.promptId].filter((id) => messageCopies(rendered, id).length === 0);
          seen.value = { missing, last: all.at(-1)?.type };
          return missing.length === 0 ? all : undefined;
        }, { timeoutMs: 20_000 });
        expectContiguousSeqs(events);
        expectNoDuplicateInserts(events);
        expectPromptsRanOnce(events, [prompt.promptId, waiting.prompt.promptId]);
        expect(epochsWithTwoRunners(events), "one machine at a time").toEqual([]);
      }, 2 * STOP_MS);
    }
  }

  it("the server dies in the moment after a reply: the phone still gets the end of the conversation (D-987)", async () => {
    await calm();
    const { phone, server } = t.parts();
    const sid = await t.sessionThere("fake:echo first");
    // It has stored the conversation by then, or sent its lines, or neither: each of them ends the same.
    for (const [i, after] of [0, 3, 6, 9, 12, 15, 20, 30].entries()) {
      const { prompt } = await phone.prompt(sid, `fake:echo the last words ${i}`);
      await waitFor("the phone sees the reply end", async () => {
        const events = await phone.allEvents(sid);
        const turn = events.find((e) => e.type === "turn.started" && e.data.promptId === prompt.promptId)?.data.turnId;
        return turn !== undefined && events.some((e) => e.type === "turn.ended" && e.data.turnId === turn) ? true : undefined;
      }, { timeoutMs: 60_000, intervalMs: 3 });
      await sleep(after);
      server.crashRunner();
      const events = await waitFor(`the conversation up to the reply ${i}, whose server died ${after} ms after it`, async (seen) => {
        const all = await phone.allEvents(sid);
        const there = messageCopies(renderMap(all), prompt.promptId).length > 0 && agentText(all).includes(`the last words ${i}`);
        seen.value = all.slice(-4).map((e) => e.type);
        return there ? all : undefined;
      }, { timeoutMs: 30_000 });
      expectPromptsRanOnce(events, [prompt.promptId]);
      await t.session(sid, "the session rests", (x) => x.state === "idle" && x.queueLength === 0);
      await t.ready();
    }
  });

  it("the laptop falls asleep with the order in its hand: nothing begins late there, and the key does it", async () => {
    await calm();
    const { phone, server, laptop, machineId } = t.parts();
    await server.toolFails("stop", { exit: 255, stderr: "Could not connect to the endpoint URL" });
    await phone.stopServer(machineId);
    await t.power("the laptop has the order", (p) => p.step === "going_off");
    await laptop.control.power("will_sleep");
    await laptop.control.network(false);
    await server.toolFails("stop", null);
    expect(await truth("the stop has ended")).toMatchObject({ state: "off" });
    expect(server.count("off"), "stops").toBeGreaterThan(0);
    const offs = server.count("off");
    // It wakes long after: the order that it had is over.
    await laptop.control.power("did_wake");
    await laptop.control.network(true);
    await laptop.waitConnected();
    await start();
    await t.power("the server is on", (p) => p.state === "on");
    await sleep(5_000);
    expect([server.on, server.count("off")], "nothing stops it again").toEqual([true, offs]);
  }, 2 * STOP_MS);

  /** A reply that leaves many files behind a slow line, whose Stop then has to wait for them. */
  async function behind(dir: string, files: number, bytes: number, bytesPerSecond: number): Promise<void> {
    const { phone, machineId } = t.parts();
    const sid = await t.sessionThere("fake:echo ready");
    rig().runnerProxy.slow(bytesPerSecond, "up");
    // All at once: one by one they would be up before the reply ends, on a machine that starts programs slowly.
    const { prompt } = await phone.prompt(sid, `fake:run mkdir -p ${dir} && head -c ${files * bytes} /dev/urandom | split -a 4 -b ${bytes} - ${dir}/file-`);
    await t.turn(sid, prompt.promptId, "turn.ended", 120_000);
    await phone.stopServer(machineId);
  }
  const arrived = (dir: string, files: number) =>
    waitFor(`${files} files on the laptop`, (seen) => {
      const at = join(t.parts().laptop.spacePath, dir);
      const n = existsSync(at) ? readdirSync(at).filter((f) => f.startsWith("file-")).length : 0;
      seen.value = n;
      return n === files ? true : undefined;
    }, { timeoutMs: 180_000 });

  it("1,500 files on a slow line: Stop shows what is left, and the server goes off with all of them saved", async () => {
    await calm();
    const { server } = t.parts();
    // A batch of 256 files has offlineAfterMs to get through, and on a busy disk the local storage needs half of that.
    await behind("srv-many", 1_500, 4_000, 120_000);
    const p = await t.power("it says what is left", (x) => x.step === "saving" && (x.left?.files ?? 0) > 0);
    expect(p.left?.files).toBeLessThanOrEqual(1_500);
    expect(server.on).toBe(true);
    const off = await truth("the stop has ended");
    expect([off.state, off.left]).toEqual(["off", undefined]);
    rig().runnerProxy.heal();
    await arrived("srv-many", 1_500);
  }, 2 * STOP_MS);

  it("the server loses its power while it saves: the card never says that it is off and saved, and the next start brings the rest", async () => {
    await calm();
    const { phone, server, machineId } = t.parts();
    await behind("srv-cut", 40, 200_000, 40_000);
    await t.power("it saves", (x) => x.step === "saving" && (x.left?.files ?? 0) > 0);
    await server.cutPower();
    // Nobody can tell the hub what the server had left, nor why it is silent.
    const p = await t.power("the stop has ended", settled, STOP_MS);
    expect(p).toMatchObject({ state: "not_stopped", result: { class: "unreachable" }, can: { start: true } });
    expect(server.on).toBe(false);
    rig().runnerProxy.heal();
    await start();
    await t.power("the server is on", (x) => x.state === "on" && x.left === undefined);
    await arrived("srv-cut", 40);
    await t.allFilesTheSame();
  }, 2 * STOP_MS);

  it("the line dies while the server saves: it stays on, and the card says so", async () => {
    await calm();
    const { phone, server, machineId } = t.parts();
    await behind("srv-stall", 40, 200_000, 40_000);
    await t.power("it saves", (x) => x.step === "saving" && (x.left?.files ?? 0) > 0);
    rig().runnerProxy.partition();
    const p = await t.power("the stop has ended", settled, STOP_MS);
    expect(p).toMatchObject({ state: "not_stopped", result: expect.anything() });
    expect(server.on).toBe(true);
    rig().runnerProxy.heal();
    await t.power("Stop is there again", (x) => x.can.stop);
    await phone.stopServer(machineId);
    expect(await truth("the second stop has ended")).toMatchObject({ state: "off" });
    await arrived("srv-stall", 40);
  }, 2 * STOP_MS);
});
