// Chaos: the machine that runs a command has a slow line (contracts/jobs.md §13.3). The laptop sends 20 MB of new files at once,
// and the server has 100 KB each second to get them. The start waits there, and begins with all of them.
//
// What this plays: a proxy on this computer holds the bytes back (src/slow-line.ts). It loses no packet and has no long way, so
// it is no server at the end of a bad line.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { afterAll, describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import { McpClient } from "../src/mcp-client.ts";
import { sha256 } from "../src/scenario.ts";
import { serverHolds, serverIsUp } from "../src/server-holds.ts";
import { SlowLine } from "../src/slow-line.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep } from "../src/wait.ts";
import { begins, Job, MIB, newData, project, server } from "./lib/jobs-line.ts";
import { PROXY_SLOTS } from "./lib/network-stack.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SLOW = 100_000;
const FILES = 5;
const FILE = 4 * MIB;

if (gate.binaries === null) it.skip(`jobs on a machine with a slow line wait for: ${gate.missing.join("; ")}`, () => {});

describe.skipIf(gate.binaries === null)("played: the server's line has 100 KB/s (a proxy holds the bytes back)", () => {
  const speed = { port: env.portBase + PROXY_SLOTS.runner, targetPort: env.portBase, bytesPerSecond: 50_000_000 };
  let line: SlowLine;
  afterAll(() => line?.close());
  const stack = useStack(async () => {
    line = new SlowLine(speed);
    await line.listen();
    return startStack({ env, binaries: gate.binaries, runnerRouterUrl: line.url });
  });

  it("a start with 20 MB of new files waits on the server until all of them are there, and then begins once", async () => {
    const s = stack();
    const laptop = s.laptop!;
    await serverIsUp(s);
    const on = server(s);
    await project(laptop, "slow-down");
    await serverHolds(s, "slow-down/train.sh");
    const agent = await McpClient.start(laptop, join(laptop.spacePath, "slow-down"));

    const got = line.bytes.down;
    speed.bytesPerSecond = SLOW;
    const data = newData(laptop, "slow-down", FILES, FILE);
    const job = new Job(agent, laptop, on, "slow-down", "slow-down", 5);
    await job.answered;
    expect(begins(on, "slow-down")).toEqual([]);
    while (begins(on, "slow-down").length === 0 && Date.now() - job.askedAt < 300_000) {
      await job.read();
      await sleep(5_000);
    }
    const down = `${Math.round((line.bytes.down - got) / MIB)} MiB came down in ${Math.round((Date.now() - job.askedAt) / 1000)} s for ${(FILES * FILE) / MIB} MiB of files`;
    expect(begins(on, "slow-down"), `it began: ${down}; last words: ${job.said.at(-1)}`).toHaveLength(1);
    expect(job.said.some((t) => t.includes(`${on.name} has your command. It is getting ready`)), "words while it waits").toBe(true);
    const all = await job.until("it is over", (t) => t.includes("ended"));
    for (const [rel, hash] of data) {
      expect(all, "what the command saw at its first moment").toContain(`${rel} has ${FILE} bytes`);
      expect(sha256(readFileSync(join(on.root, "slow-down", rel)))).toBe(hash);
    }
    expect(line.bytes.down - got, `nothing big came down twice: ${down}`).toBeLessThan(FILES * FILE * 1.2);
    await job.endsWell();
    await agent.close();
  }, 480_000);
});
