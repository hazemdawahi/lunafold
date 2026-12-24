// Chaos: one machine at a time for a session (modes.md §2, §5.6; handoff.md §2.1; D-401 to D-405), with the real daemon,
// the real runner and the real hub. The agent takes 4 s to start, as the real one can.
import { execFile } from "node:child_process";
import { chmodSync, cpSync, existsSync, mkdirSync, readdirSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { join, relative } from "node:path";
import { promisify } from "node:util";
import { describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import { ManagedProcess } from "../src/proc.ts";
import { continueOnMachine } from "../src/scenario.ts";
import { MACHINE_NAME } from "../src/stack.ts";
import { SERVER_BIN_ENV, SERVER_DATA_ENV } from "../src/stubs.ts";
import { scenarioGate } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { machineOnline, world } from "./lib/files-world.ts";
import { createSessionOn, useNetworkRig, waitSession } from "./lib/network-stack.ts";
import { agentsOf } from "./lib/sessions-faults.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);

/** The test agent behind a script that waits 4 s first. */
function slowAgent(fakeAgent: string): string {
  const script = join(env.stateDir, "bin", "slow-acp-agent");
  mkdirSync(join(env.stateDir, "bin"), { recursive: true });
  writeFileSync(script, `#!/bin/sh\nsleep 4\nexec "${fakeAgent}" "$@"\n`);
  chmodSync(script, 0o755);
  return script;
}

/** A reply that writes one file a second: its last write tells how long the agent worked. */
const beating = (folder: string, seconds: number) => Array.from({ length: seconds }, (_, i) => `fake:write ${folder}/${i}.txt ${i}\nfake:sleep 1000`).join("\n");
function beats(dir: string): number[] {
  try {
    return readdirSync(dir).map((f) => statSync(join(dir, f)).mtimeMs).sort((a, b) => a - b);
  } catch {
    return [];
  }
}
const works = (dir: string) => waitFor("the reply works", () => (beats(dir).length > 2 ? true : undefined), { timeoutMs: 90_000 });

describe.skipIf(gate.binaries === null)("chaos: one machine at a time", () => {
  const rig = useNetworkRig(env, { ...gate.binaries!, fakeAgent: gate.binaries === null ? "" : slowAgent(gate.binaries.fakeAgent) });
  const parts = () => {
    const r = rig();
    const s = r.stack;
    return { s, laptopProxy: r.laptopProxy, runnerProxy: r.runnerProxy, laptop: s.laptop!, runner: s.runner!, laptopId: s.boot.laptop.device.deviceId, machineId: s.machine.device.deviceId, machineRoot: s.runner!.spaceRoot(s.space.davName) };
  };

  /** Waits until the session of a request ran on the device. */
  async function endsOn(deviceId: string, requestId: string): Promise<string> {
    const { s } = parts();
    const r = await waitFor("the request's end", async (seen) => {
      const x = await s.phone.sessionRequest(requestId);
      seen.value = x;
      return x.state === "created" || x.state === "failed" ? x : undefined;
    }, { timeoutMs: 150_000, intervalMs: 500 });
    expect(r.state, JSON.stringify(r.error)).toBe("created");
    await waitSession(s.phone, r.sessionId!, "it ran there", (x) => x.lastHolderDeviceId === deviceId && x.state === "idle", 90_000);
    return r.sessionId!;
  }
  async function closeLaptop(): Promise<void> {
    const { laptop } = parts();
    await laptop.control.power("will_sleep");
    await laptop.control.network(false);
  }
  /** Opens the laptop; with a session of the server, until the page offers to switch it. */
  async function openLaptop(stays?: string): Promise<void> {
    const { s, laptop } = parts();
    await laptop.control.power("did_wake");
    await laptop.control.network(true);
    await laptop.waitConnected();
    if (stays !== undefined) await waitSession(s.phone, stays, "Switch is offered", (x) => x.canSwitchToLaptop === true, 30_000);
  }
  /** A new session that the owner starts on the server (modes.md §4.1, D-452). */
  const startOnServer = async (prompt: string) => (await parts().s.phone.createSession(parts().s.space.spaceId, prompt, "", undefined, parts().machineId)).requestId;
  async function onServer(): Promise<string> {
    await closeLaptop();
    await sleep(1000);
    return endsOn(parts().machineId, await startOnServer("fake:echo on the server"));
  }
  async function onLaptop(): Promise<string> {
    const { s, laptopId } = parts();
    await openLaptop();
    return createSessionOn(s.phone, s.space.spaceId, "fake:echo on the laptop", laptopId);
  }
  const switchNow = async (sid: string): Promise<void> => expect((await parts().s.phone.switchToLaptop(sid, "now")).status).toBe(202);
  /** When the session's last holder was granted it. */
  const grantedAt = async (sid: string) => Number((await parts().s.phone.allEvents(sid)).filter((e) => e.type === "handoff").at(-1)!.ts);

  it("S4: a new session whose laptop closes while its agent starts waits for it, and the owner can start it on the server", async () => {
    const { s, laptop, laptopId, machineId } = parts();
    const prompt = "fake:sleep 15000\nfake:echo hello from the new session";
    const { requestId } = await s.phone.createSession(s.space.spaceId, prompt);
    await waitFor("the laptop starts the agent", () => (agentsOf(laptop.daemon).length > 0 ? true : undefined), { timeoutMs: 20_000, intervalMs: 50 });
    await closeLaptop();
    // A busy computer can see the agent some seconds late: then the session registered first and waits for the laptop
    // with the cut reply. The new one runs on the server either way, and the old one goes on once the laptop is open.
    await waitFor("it waits for the laptop", async (seen) => {
      const r = await s.phone.sessionRequest(requestId);
      const ss = r.sessionId === null ? null : await s.phone.session(r.sessionId);
      seen.value = { request: r, session: ss };
      return r.state === "pending" || (r.state === "created" && ss?.pausedReason === "laptop_away") ? true : undefined;
    }, { timeoutMs: 60_000 });
    await waitFor("the laptop's agent is gone", () => (agentsOf(laptop.daemon).length === 0 ? true : undefined), { timeoutMs: 20_000, intervalMs: 50 });
    await endsOn(machineId, await startOnServer(prompt));
    await openLaptop();
    await endsOn(laptopId, requestId);
  });

  it("S1d: the server is cut off and works on; Switch now: the laptop starts once the server's agent is gone", async () => {
    const { s, laptopId, machineRoot, runnerProxy } = parts();
    const sid = await onServer();
    await s.phone.prompt(sid, beating("s1d", 90));
    await works(join(machineRoot, "s1d"));
    await openLaptop(sid);
    runnerProxy.partition();
    await switchNow(sid);
    await waitSession(s.phone, sid, "the laptop went on and ended", (x) => x.state === "idle" && x.lastHolderDeviceId === laptopId, 180_000);
    const last = beats(join(machineRoot, "s1d")).at(-1)!;
    runnerProxy.heal();
    expect(last, "the server's last write, before the laptop was granted the session").toBeLessThan(await grantedAt(sid));
  });

  it("S1e: a copy of the server starts while the first one runs a reply: the first keeps it, the copy joins as a server of its own", async () => {
    const { s, laptop, runner, machineId, machineRoot } = parts();
    // The first server has a project's .env after the owner's yes, and a value of its own in it (values.md §5, §6.2).
    await openLaptop();
    await machineOnline(world(s));
    const project = join(laptop.spacePath, "s1e-env");
    mkdirSync(project);
    for (const [name, text] of [["README.md", "s1e-env\n"], [".env", "API_KEY=chaos-canary\n"]] as const) writeFileSync(join(project, name), text, { mode: 0o600 });
    const lunafold = gate.binaries!.lunafold;
    for (const args of [["trust", "--ssh", "owner@box"], ["send"]]) {
      await promisify(execFile)(lunafold, ["values", ...args], { cwd: project, env: { ...laptop.env(), [SERVER_BIN_ENV]: lunafold, [SERVER_DATA_ENV]: runner.data }, timeout: 60_000 });
    }
    await s.phone.allowValues({ spaceId: s.space.spaceId, root: "s1e-env" }, machineId);
    const envFile = join(machineRoot, "s1e-env", ".env");
    await waitFor("the values on the first server", () => (existsSync(envFile) ? true : undefined), { timeoutMs: 60_000 });
    writeFileSync(envFile, "API_KEY=chaos-canary\nOWN=1\n");
    const sid = await onServer();
    await s.phone.prompt(sid, beating("s1e", 45));
    await works(join(machineRoot, "s1e"));
    const { epoch } = await s.phone.session(sid);
    const dir = join(s.runDir, "m2");
    for (const sub of ["h", "t"]) mkdirSync(join(dir, sub), { recursive: true });
    const data = join(dir, "d");
    cpSync(runner.data, data, { recursive: true, verbatimSymlinks: true });
    // Two real servers have their folders at the same path, each on its own disk. Here the copy must not reach the first one's.
    const kept = join(data, "state", "values");
    for (const f of readdirSync(kept, { recursive: true, encoding: "utf8" }).filter((f) => f.endsWith(".json"))) {
      writeFileSync(join(kept, f), readFileSync(join(kept, f), "utf8").replaceAll(runner.data, data));
    }
    const spec = runner.spec(99);
    const logFile = join(s.logsDir, "runner-copy.log");
    const copy = new ManagedProcess("runner-copy", {
      ...spec,
      env: { ...spec.env, HOME: join(dir, "h"), TMPDIR: join(dir, "t"), CLAUDE_CODE_TMPDIR: join(dir, "t"), LUNAFOLD_DATA: data, LUNAFOLD_TEST_BOOT_ID: "the-copied-computer" },
      cwd: join(dir, "h"),
      logFile,
    });
    // By name: `claude auth status`, which every start asks, runs outside the server's process group too.
    const agents = () => agentsOf(copy).filter((p) => p.command.includes("acp-agent")).length;
    let mostAgents = 0;
    try {
      await waitFor("the copy joins", async (seen) => {
        mostAgents = Math.max(mostAgents, agents());
        const ds = await s.phone.devices();
        seen.value = ds.map((d) => `${d.name}:${d.presence}`);
        return ds.find((d) => d.name === `${MACHINE_NAME} 2` && d.presence === "online");
      }, { timeoutMs: 90_000, intervalMs: 250 });
      const end = await waitSession(s.phone, sid, "the first server's reply ends", (x) => x.state === "idle" && x.queueLength === 0, 90_000);
      mostAgents = Math.max(mostAgents, agents());
      expect([end.lastHolderDeviceId, end.epoch, beats(join(machineRoot, "s1e")).length, mostAgents]).toEqual([machineId, epoch, 45, 0]);
      expect(readFileSync(logFile, "utf8")).toContain("joins as a server of its own");
      // What the owner allowed was for the first server: the copy has a key of its own, and only what was made there.
      const keys = (await s.phone.devices()).filter((d) => d.kind === "machine").map((d) => d.sealKey);
      expect([keys.length, new Set(keys).size, keys.includes(undefined)]).toEqual([2, 2, false]);
      expect([readFileSync(join(data, relative(runner.data, envFile)), "utf8"), readFileSync(envFile, "utf8")]).toEqual(["OWN=1\n", "API_KEY=chaos-canary\nOWN=1\n"]);
    } finally {
      await copy.stop({ graceMs: 20_000 });
    }
  });

  it("S5: the network fails for a second as the session moves, to the server and back: the reply goes on there at once", async () => {
    const { s, laptop, runner, laptopId, machineId, machineRoot, laptopProxy, runnerProxy } = parts();
    await machineOnline(world(s));
    const sid = await onLaptop();
    const away = async (): Promise<void> => {
      await closeLaptop();
      await continueOnMachine(s.phone, sid, machineId);
    };
    const server = { id: machineId, proxy: runnerProxy, state: join(runner.data, "state"), from: laptop.spacePath, move: away };
    const back = { id: laptopId, proxy: laptopProxy, state: join(laptop.home, ".lunafold", "state"), from: machineRoot, move: () => switchNow(sid) };
    for (const [name, to] of [["to-server", server], ["back", back]] as const) {
      await s.phone.prompt(sid, beating(`s5-${name}`, 90));
      await works(join(to.from, `s5-${name}`));
      if (to === back) await openLaptop(sid);
      // The grant arrives, and nothing that its receiver says after it.
      to.proxy.setFlow("up", { mode: "drop" }, { future: false });
      const at = Date.now();
      await to.move();
      const leases = join(to.state, "leases.json");
      await waitFor(`${name}: the grant is there`, () => (existsSync(leases) && sid in (JSON.parse(readFileSync(leases, "utf8")).held ?? {}) ? true : undefined), { timeoutMs: 40_000, intervalMs: 20 });
      await sleep(1000);
      to.proxy.reset();
      to.proxy.heal();
      await waitSession(s.phone, sid, `${name}: the reply went on and ended`, (x) => x.state === "idle" && x.lastHolderDeviceId === to.id, 150_000);
      const took = Date.now() - at;
      console.info(`[chaos] S5 ${name}: ${took} ms`);
      expect(took, `${name}: well below the time of a lease that nobody has`).toBeLessThan(45_000);
    }
  });

  it("S1f: the laptop is cut off and works on when it is removed and the owner picks the server: that one starts once the laptop's agent is gone", async () => {
    const { s, laptop, laptopId, machineId, laptopProxy } = parts(); // the last test: the laptop does not come back
    const sid = await onLaptop();
    await s.phone.prompt(sid, beating("s1f", 90));
    await works(join(laptop.spacePath, "s1f"));
    laptopProxy.partition();
    await s.phone.stepUp();
    await s.phone.web("DELETE", `/v1/devices/${laptopId}`);
    expect((await s.phone.runOn(sid, machineId, "now")).status).toBe(202);
    await waitSession(s.phone, sid, "the server went on and ended", (x) => x.state === "idle" && x.lastHolderDeviceId === machineId, 180_000);
    expect(beats(join(laptop.spacePath, "s1f")).at(-1), "the removed laptop's last write, before the server was granted the session").toBeLessThan(await grantedAt(sid));
  });
});
