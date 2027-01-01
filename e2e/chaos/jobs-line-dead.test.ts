// Chaos: a line that is open but dead. Every connection of a computer stays as it is, and nothing goes through it any more: no
// answer, no end, no error. New connections work. Once with plain files on their way, once with a command that runs, and once with
// a command that is started over it.
//
// What this plays: a proxy on this computer throws away what comes through the open connections (lib/proxy.ts, halfOpen), as a
// router that forgot them does. It is no real router and no real change of network.
import { join } from "node:path";
import { beforeAll, describe, expect, it } from "vitest";
import type { Binaries } from "../src/binaries.ts";
import { McpClient } from "../src/mcp-client.ts";
import { harnessEnv } from "../src/paths.ts";
import { scenarioGate } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";
import { bytesOf, conflictList, converged, hashesEverywhere, sides, writeAt, type World } from "./lib/files-world.ts";
import { agentWithLinks, begins, computer, Job, MIB, NOTHING, project, secondComputer, versions, type Place } from "./lib/jobs-line.ts";
import { OFFLINE_AFTER_MS, useNetworkRig } from "./lib/network-stack.ts";
import type { FaultProxy } from "./lib/proxy.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);

if (gate.binaries === null) it.skip(`a dead line waits for: ${gate.missing.join("; ")}`, () => {});

describe.skipIf(gate.binaries === null)("played: connections that are open but dead (a proxy throws their bytes away)", () => {
  const rig = useNetworkRig(env, gate.binaries as Binaries);
  let w: World;
  let on: Place;
  let pcProxy: FaultProxy;
  beforeAll(async () => {
    const { stack, phoneProxy } = rig();
    pcProxy = phoneProxy; // no phone here: the second computer has its line
    on = computer(await secondComputer(stack, pcProxy.httpsUrl()));
    w = await sides(stack);
  });

  /** All connections of these computers die, and nobody tells them. That they give them up shows only in what comes after: the test does not look when each one ends. */
  function die(...proxies: FaultProxy[]): () => Promise<void> {
    const at = Date.now();
    const dead = proxies.map((p) => ({ p, ids: p.halfOpen() }));
    for (const { ids } of dead) expect(ids.length, "connections that died").toBeGreaterThan(0);
    return async () => {
      const ends = dead.flatMap(({ p, ids }) => p.links().filter((l) => ids.includes(l.id)));
      for (const l of ends) expect(l.flow).toEqual({ up: "drop", down: "drop" });
      expect(ends.reduce((n, l) => n + l.dropped.up + l.dropped.down, 0), "bytes that got lost").toBeGreaterThan(0);
      console.info(`[e2e] a dead line: over after ${Math.round((Date.now() - at) / 1000)} s`);
    };
  }

  it("plain files: what was on its way both ways arrives whole, once, and nobody starts anything again", async () => {
    const { laptopProxy } = rig();
    const wrote = new Map<string, Buffer>();
    const write = (root: string, rel: string, size: number) => {
      const data = bytesOf(rel, size);
      wrote.set(rel, data);
      writeAt(root, rel, data);
    };
    const up = () => laptopProxy.links().reduce((n, l) => n + l.bytes.up, 0);
    const before = up();
    laptopProxy.slow(1_000_000, "up");
    for (let i = 0; i < 3; i++) write(w.laptopRoot, `dead/up-${i}.bin`, 4 * MIB);
    for (let i = 0; i < 50; i++) write(w.laptopRoot, `dead/small/${i}.txt`, 2_000);
    await waitFor("files go up", () => (up() - before > 2 * MIB ? true : undefined), { timeoutMs: 60_000, intervalMs: 20 });
    const over = die(laptopProxy);
    laptopProxy.setFlow("both", { mode: "pass" }, { existing: false });
    write(w.other.root, "dead/from-the-other.bin", MIB);
    write(w.laptopRoot, "dead/while-it-was-dead.txt", 3_000);

    await converged(w, "all files are on both computers and in the hub", (t) => [...wrote.keys()].every((p) => t.has(p)), 180_000, "dead");
    await over();
    const { laptop, other, router } = await hashesEverywhere(w, "dead");
    expect(laptop.size).toBe(wrote.size);
    expect(laptop).toEqual(router);
    expect(other).toEqual(router);
    expect((await conflictList(w)).filter((c) => c.path.startsWith("dead/"))).toEqual([]);
  }, 300_000);

  it("a command that runs: both computers notice by their own clock, the command goes on, its output is whole, and its results come once", async () => {
    const { laptopProxy } = rig();
    const laptop = w.laptop;
    await project(laptop, "dead-run", on);
    const agent = await McpClient.start(laptop, join(laptop.spacePath, "dead-run"));
    const home = versions(join(laptop.spacePath, "dead-run", "checkpoints", "last.bin"));
    const job = new Job(agent, laptop, on, "dead-run", "dead-run", 45);
    await job.until("it runs", (t) => t.includes(` runs on ${on.name}`));
    const over = die(laptopProxy, pcProxy);
    await job.until("there is news of it again", (t) => /^(3\d|4\d) of 45$/m.test(t), OFFLINE_AFTER_MS * 3);
    await job.endsWell();
    await over();
    home.stop();
    expect([...home.seen], "the results came into the folder once").toHaveLength(1);
    await agent.close();
  }, 240_000);

  it("a command that is started over a dead line: the first try says that nothing was started, and that is so; the second one begins once", async () => {
    const { laptopProxy } = rig();
    await project(w.laptop, "dead-start", on);
    const { agent, mine } = await agentWithLinks(w.laptop, "dead-start", laptopProxy);
    expect(laptopProxy.halfOpen(mine).length).toBeGreaterThan(0);
    // Its first question is which machines there are. No answer comes, so nothing goes out to one of them.
    const first = new Job(agent, w.laptop, on, "dead-start", "dead-start-first", 5);
    expect(await first.answered).toContain(`${NOTHING}: your hub did not answer in time. Ask again in a minute.`);
    expect(laptopProxy.links().filter(mine).reduce((n, l) => n + l.dropped.up, 0), "what was asked got lost").toBeGreaterThan(0);
    const second = new Job(agent, w.laptop, on, "dead-start", "dead-start", 5);
    await second.answered;
    await second.endsWell();
    expect(begins(on, "dead-start-first"), "and it does not begin later").toEqual([]);
    await agent.close();
  }, 180_000);
});
