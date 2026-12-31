// Chaos: a command is started on another machine over a slow line (contracts/jobs.md §14.3). The laptop has 100 KB each second
// for everything that it sends and gets, and 20 MB of new files. The command begins once, when all of them are there.
//
// What this plays: a proxy on this computer holds the bytes back (src/slow-line.ts). It loses no packet and has no long way, so
// it is no hotel line and no phone's hotspot.
import { join } from "node:path";
import { afterAll, describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import { McpClient } from "../src/mcp-client.ts";
import { sha256 } from "../src/scenario.ts";
import { SlowLine } from "../src/slow-line.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep } from "../src/wait.ts";
import { readFileSync } from "node:fs";
import { begins, computer, Job, MIB, newData, NOT_KNOWN, NOTHING, project, secondComputer } from "./lib/jobs-line.ts";
import { PROXY_SLOTS } from "./lib/network-stack.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SLOW = 100_000;
const FILES = 5;
const FILE = 4 * MIB;

if (gate.binaries === null) it.skip(`jobs on a slow line wait for: ${gate.missing.join("; ")}`, () => {});

describe.skipIf(gate.binaries === null)("played: the laptop's line has 100 KB/s (a proxy holds the bytes back)", () => {
  // As quick as this computer until the test makes it slow.
  const speed = { port: env.portBase + PROXY_SLOTS.laptop, targetPort: env.portBase, bytesPerSecond: 50_000_000 };
  let line: SlowLine;
  afterAll(() => line?.close());
  const stack = useStack(async () => {
    line = new SlowLine(speed);
    await line.listen();
    return startStack({ env, binaries: gate.binaries, laptopRouterUrl: line.url });
  });

  it("a start with 20 MB of new files begins once all of them are there, says so while it waits, and runs once although it was asked for twice", async () => {
    const s = stack();
    const laptop = s.laptop!;
    const on = computer(await secondComputer(s));
    await project(laptop, "slow-up", on);
    const agent = await McpClient.start(laptop, join(laptop.spacePath, "slow-up"));

    const sent = line.bytes.up;
    speed.bytesPerSecond = SLOW;
    const data = newData(laptop, "slow-up", FILES, FILE);
    const job = new Job(agent, laptop, on, "slow-up", "slow-up", 5);
    const first = await job.answered;
    expect(job.answeredAt - job.askedAt, "the agent does not wait for the whole way").toBeLessThan(60_000);
    expect(first).toMatch(/(still on (its|their) way to your hub|Your files are on their way to My PC)\. Keep this computer and this agent open/);
    expect(begins(on, "slow-up")).toEqual([]);

    const again = await agent.call("run", { machine: on.name, command: job.command, folder: join(laptop.spacePath, "slow-up") });
    expect(again.text, "somebody who grew impatient hears of the same start").toContain(job.id);

    while (begins(on, "slow-up").length === 0 && Date.now() - job.askedAt < 330_000) {
      expect(await job.read(), `after ${Math.round((Date.now() - job.askedAt) / 1000)} s and ${Math.round((line.bytes.up - sent) / MIB)} MiB on the line: a slow line is no missing one`).not.toContain(NOTHING);
      await sleep(5_000);
    }
    const began = await job.began(1_000);
    const waited = job.said.filter((t) => !t.includes(" runs on ") && !t.includes("ended") && !t.includes("has your command") && !t.includes(NOT_KNOWN));
    expect(waited.length, "it was asked again and again").toBeGreaterThan(10);
    for (const t of waited) expect(t).toMatch(/on (its|their) way to .+\. Keep this computer and this agent open/);
    expect(began - job.askedAt, "20 MB need this long").toBeGreaterThan(((FILES * FILE) / SLOW) * 1000 * 0.8);
    const all = await job.until("it is over", (t) => t.includes("ended"));
    for (const [rel, hash] of data) {
      expect(all, "what the command saw at its first moment").toContain(`${rel} has ${FILE} bytes`);
      expect(sha256(readFileSync(join(on.root, "slow-up", rel)))).toBe(hash);
    }
    expect(line.bytes.up - sent, "nothing big went up twice").toBeLessThan(FILES * FILE * 1.2);
    await job.endsWell();
    await agent.close();
  }, 420_000);
});
