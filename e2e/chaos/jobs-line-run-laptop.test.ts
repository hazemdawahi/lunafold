// Chaos: the laptop's line is cut for 90 s while a command runs on another machine (contracts/jobs.md §13.6, §14.5), and at the same
// time that of a server which runs another command of it. Both go on, their output is whole afterwards, and their results come home
// once. The line of the machine alone: jobs-line-run.test.ts.
//
// What this plays: a proxy on this computer lets nothing through and says so to nobody (lib/proxy.ts). All programs run on, so no
// computer sleeps here, and none changes its network.
import { join } from "node:path";
import { beforeAll, describe, expect, it } from "vitest";
import type { Binaries } from "../src/binaries.ts";
import type { Laptop } from "../src/instances.ts";
import { McpClient } from "../src/mcp-client.ts";
import { harnessEnv } from "../src/paths.ts";
import { serverHolds, serverIsUp } from "../src/server-holds.ts";
import { scenarioGate } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { computer, ends, HOME_NOW, Job, project, secondComputer, server, versions, type Place } from "./lib/jobs-line.ts";
import { useNetworkRig } from "./lib/network-stack.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const CUT_MS = 90_000;

if (gate.binaries === null) it.skip(`jobs and a cut line wait for: ${gate.missing.join("; ")}`, () => {});

describe.skipIf(gate.binaries === null)("played: a line is cut for 90 s while a command runs (a proxy lets nothing through)", () => {
  const rig = useNetworkRig(env, gate.binaries as Binaries);
  let laptop: Laptop;
  let agent: McpClient;
  let pc: Place;
  let box: Place;
  beforeAll(async () => {
    const { stack } = rig();
    laptop = stack.laptop!;
    pc = computer(await secondComputer(stack));
    await serverIsUp(stack);
    box = server(stack);
    await project(laptop, "cut-laptop", pc);
    await project(laptop, "cut-both");
    await serverHolds(stack, "cut-both/train.sh");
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
    await job.endsWell();
    home.stop();
    expect([...home.seen], `the results of ${job.tag} came into the folder once`).toHaveLength(1);
  }

  it("at the laptop, and at the laptop and the server at once: both commands go on, and the laptop finds both", async () => {
    const { laptopProxy, runnerProxy } = rig();
    const one = await runs(pc, "cut-laptop", 60);
    const both = await runs(box, "cut-both", 140);
    for (const p of [laptopProxy, runnerProxy]) expect(p.partition().length).toBeGreaterThan(0);
    const healAt = Date.now() + CUT_MS;
    await waitFor("the first one ends meanwhile", () => (ends(pc, "cut-laptop").length > 0 ? true : undefined), { timeoutMs: CUT_MS });
    for (const { job } of [one, both]) expect(await job.read(), "the laptop has no line").not.toMatch(new RegExp(`ended|${HOME_NOW}`));
    await sleep(Math.max(0, healAt - Date.now()));
    expect(ends(box, "cut-both"), "this one is still at work").toEqual([]);
    for (const p of [laptopProxy, runnerProxy]) p.heal();
    await wentWell(one);
    await wentWell(both);
    await agent.close();
  }, 300_000);
});
