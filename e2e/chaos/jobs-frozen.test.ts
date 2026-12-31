// Chaos: the laptop stands still or loses its power while its files go up for a command, and while another command of it runs on
// a second computer (contracts/jobs.md §14.3).
//
// What this plays. Frozen: SIGSTOP to Lunafold's background program and to the agent's tools, and SIGCONT after 130 s, which is
// longer than offlineAfterMs, runSendMaxMs and the two minutes of a request. It is no closed lid: the system does not sleep, its
// clocks and its network card run on, and nothing tells the programs that they slept. Without power: SIGKILL to the same programs.
// The disk is not cut off, so what the system had not written yet is not lost here.
import { join } from "node:path";
import { beforeAll, describe, expect, it } from "vitest";
import type { Binaries } from "../src/binaries.ts";
import type { Laptop } from "../src/instances.ts";
import { McpClient } from "../src/mcp-client.ts";
import { harnessEnv } from "../src/paths.ts";
import { scenarioGate } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { begins, computer, ends, Job, MIB, newData, NOTHING, project, secondComputer, versions, type Place } from "./lib/jobs-line.ts";
import { useNetworkRig } from "./lib/network-stack.ts";
import { freezeLaptop, killLaptop, thawLaptop } from "./lib/power-faults.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const FROZEN_MS = 130_000;
const FILES = 3;
const FILE = 4 * MIB;

if (gate.binaries === null) it.skip(`jobs and a frozen laptop wait for: ${gate.missing.join("; ")}`, () => {});

describe.skipIf(gate.binaries === null)("played: a laptop that stands still (SIGSTOP) or loses its power (SIGKILL), with one command that runs and one whose files go up", () => {
  const rig = useNetworkRig(env, gate.binaries as Binaries);
  let laptop: Laptop;
  let on: Place;
  beforeAll(async () => {
    const s = rig().stack;
    laptop = s.laptop!;
    on = computer(await secondComputer(s));
  });

  /** One command runs, and another one waits for files of which a part is on its way. */
  async function both(name: string, steps: number): Promise<{ agent: McpClient; running: Job; waiting: Job; home: ReturnType<typeof versions> }> {
    const { laptopProxy } = rig();
    for (const p of [`${name}-runs`, `${name}-up`]) await project(laptop, p, on);
    const agent = await McpClient.start(laptop, laptop.spacePath);
    const home = versions(join(laptop.spacePath, `${name}-runs`, "checkpoints", "last.bin"));
    const running = new Job(agent, laptop, on, `${name}-runs`, `${name}-runs`, steps);
    await running.until("it runs", (t) => t.includes(` runs on ${on.name}`));
    const up = () => laptopProxy.links().reduce((n, l) => n + l.bytes.up, 0);
    const before = up();
    laptopProxy.slow(500_000, "up");
    newData(laptop, `${name}-up`, FILES, FILE);
    const waiting = new Job(agent, laptop, on, `${name}-up`, `${name}-up`, 5);
    await waitFor("a part of the files is on its way", () => (up() - before > 2 * MIB ? true : undefined), { timeoutMs: 60_000, intervalMs: 20 });
    expect(begins(on, waiting.tag)).toEqual([]);
    expect(ends(on, running.tag)).toEqual([]);
    return { agent, running, waiting, home };
  }

  async function wentWell(job: Job, home: ReturnType<typeof versions>): Promise<void> {
    await job.endsWell();
    home.stop();
    expect([...home.seen], "the results came into the folder once").toHaveLength(1);
  }

  it("frozen for 130 s: the command that runs goes on, and the other one begins once with all of its files, or says that nothing was started", async () => {
    const { agent, running, waiting, home } = await both("frozen", 60);
    const frozen = freezeLaptop(laptop);
    process.kill(agent.pid, "SIGSTOP");
    try {
      await waitFor("the running command ends without the laptop", () => ends(on, running.tag)[0], { timeoutMs: 90_000 });
      await sleep(Math.max(0, frozen.at + FROZEN_MS - Date.now()));
      expect(begins(on, waiting.tag), "nothing begins without its files").toEqual([]);
    } finally {
      process.kill(agent.pid, "SIGCONT");
      thawLaptop(laptop, frozen);
    }
    rig().laptopProxy.heal();
    // The same agent goes on: nobody starts it again.
    await wentWell(running, home);
    const last = await waiting.until("it is over, or was not started", (t) => t.includes("ended") || t.includes(NOTHING), 180_000);
    console.info(`[e2e] after the freeze: ${last.split("\n")[0]}`);
    if (last.includes(NOTHING)) {
      await sleep(5_000);
      expect(begins(on, waiting.tag), "and it does not begin later").toEqual([]);
      const again = new Job(agent, laptop, on, waiting.project, "frozen-again", 3);
      expect(await again.until("it is over", (t) => t.includes("ended"))).toContain(`data/part-${FILES - 1}.bin has ${FILE} bytes`);
      await again.endsWell();
    } else {
      expect(last).toContain(`data/part-${FILES - 1}.bin has ${FILE} bytes`);
      await waiting.endsWell();
    }
    await agent.close();
  }, 420_000);

  it("without power: the command that runs goes on and its results come home, the one that was not sent never begins, and its files arrive all the same", async () => {
    const { agent, running, waiting, home } = await both("power", 25);
    await Promise.all([killLaptop(laptop), agent.kill()]);
    await waitFor("the running command ends without the laptop", () => ends(on, running.tag)[0], { timeoutMs: 60_000 });
    expect(begins(on, waiting.tag)).toEqual([]);
    rig().laptopProxy.heal();
    await laptop.start();

    const next = await McpClient.start(laptop, laptop.spacePath);
    running.agent = next;
    await wentWell(running, home);
    const again = new Job(next, laptop, on, waiting.project, "power-again", 3);
    const all = await again.until("it is over", (t) => t.includes("ended"));
    for (let i = 0; i < FILES; i++) expect(all).toContain(`data/part-${i}.bin has ${FILE} bytes`);
    await again.endsWell();
    expect(begins(on, waiting.tag), "the start that went with the laptop never came").toEqual([]);
    await next.close();
  }, 300_000);
});
