// Chaos: the line of the machine that runs a command is cut for 90 s (contracts/jobs.md §13.6, §14.5). The command goes on, its
// output is whole afterwards, and its results come home once. The laptop's line: jobs-line-run-laptop.test.ts.
//
// What this plays: a proxy on this computer lets nothing through and says so to nobody (lib/proxy.ts). All programs run on, so no
// computer sleeps here, and none changes its network.
import { join } from "node:path";
import { beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import type { Binaries } from "../src/binaries.ts";
import type { Laptop } from "../src/instances.ts";
import { McpClient } from "../src/mcp-client.ts";
import { harnessEnv } from "../src/paths.ts";
import { scenarioGate } from "../src/use-stack.ts";
import { sleep } from "../src/wait.ts";
import { computer, ends, HOME_NOW, Job, project, secondComputer, versions, type Place } from "./lib/jobs-line.ts";
import { useNetworkRig } from "./lib/network-stack.ts";
import type { FaultProxy } from "./lib/proxy.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const CUT_MS = 90_000;

if (gate.binaries === null) it.skip(`jobs and a cut line wait for: ${gate.missing.join("; ")}`, () => {});

describe.skipIf(gate.binaries === null)("played: a line is cut for 90 s while a command runs (a proxy lets nothing through)", () => {
  const rig = useNetworkRig(env, gate.binaries as Binaries);
  let laptop: Laptop;
  let agent: McpClient;
  let pc: Place;
  let pcProxy: FaultProxy;
  beforeAll(async () => {
    const { stack, phoneProxy } = rig();
    laptop = stack.laptop!;
    pcProxy = phoneProxy; // no phone here: the second computer has its line
    pc = computer(await secondComputer(stack, pcProxy.httpsUrl()));
    await project(laptop, "cut-target", pc);
    agent = await McpClient.start(laptop, laptop.spacePath);
  });

  /** A command that runs, and what comes home of it. */
  async function runs(on: Place, name: string, steps: number): Promise<{ job: Job; home: ReturnType<typeof versions> }> {
    const home = versions(join(laptop.spacePath, name, "checkpoints", "last.bin"));
    const job = new Job(agent, laptop, on, name, name, steps);
    await job.until("it runs", (t) => t.includes(` runs on ${on.name}`));
    return { job, home };
  }

  async function wentWell({ job, home }: Awaited<ReturnType<typeof runs>>): Promise<void> {
    // The machine tries to send the end again after dataSettleMs, also when its line is back sooner.
    await job.endsWell(DEFAULTS.dataSettleMs + 60_000);
    home.stop();
    expect([...home.seen], `the results of ${job.tag} came into the folder once`).toHaveLength(1);
  }

  it("at the machine that runs it: the laptop never says that it is over or that its results are here, and finds all of it afterwards", async () => {
    const run = await runs(pc, "cut-target", 60);
    expect(pcProxy.partition().length).toBeGreaterThan(0);
    const healAt = Date.now() + CUT_MS;
    const during = run.job.said.length;
    while (Date.now() < healAt) {
      await run.job.read();
      await sleep(5_000);
    }
    expect(ends(pc, "cut-target").map((e) => e.code), "it went on to its end without a line").toEqual([0]);
    const said = run.job.said.slice(during);
    expect(said.filter((t) => t.includes("ended") || t.includes(HOME_NOW)), "nobody could know that").toEqual([]);
    expect(said.at(-1), "a machine without a line is not said to run anything").not.toContain(` runs on ${pc.name}`);
    pcProxy.heal();
    console.info(`[e2e] cut-target: the line was away for ${Math.round((Date.now() - healAt + CUT_MS) / 1000)} s`);
    await wentWell(run);
    await agent.close();
  }, 300_000);
});
