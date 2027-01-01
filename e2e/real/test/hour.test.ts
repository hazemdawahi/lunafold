// The hour with a running command (e2e/real/hour.ts), from its first step to its last, with everything played on one computer.
//
// Played, and no proof for a real machine: a closed lid is a goodbye and then programs that stand still; a lost network is a
// proxy that lets nothing through; the phone's hotspot is that proxy at 2 MB a second; the second computer and the PC are more
// daemons of this computer; the restart of the PC is a kill of everything of the command and of Lunafold there. A minute lasts
// six seconds. What this shows is that the script asks for the right things, sees them, and says it when a promise is broken.
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readdirSync, readFileSync, symlinkSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { afterEach, beforeAll, describe, expect, it } from "vitest";
import { useNetworkRig } from "../../chaos/lib/network-stack.ts";
import type { Laptop } from "../../src/instances.ts";
import { harnessEnv } from "../../src/paths.ts";
import { serverIsUp } from "../../src/server-holds.ts";
import { MACHINE_NAME } from "../../src/stack.ts";
import { scenarioGate } from "../../src/use-stack.ts";
import { sleep, waitFor } from "../../src/wait.ts";
import { Script } from "./script.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const PC = "My PC";
const SECOND = "Old Mac";
const FOLDER = "lunafold-hour-test";
const JOB = /job_[0-9a-hjkmnp-tv-z]{26}/;
/** Seconds of a minute. */
const PACE = 6;

/**
 * Ends a command and all that started it, up to what the system itself started: nothing of it can note an end. Lunafold on the
 * server (`below`) is the parent of a command's keeper, and stays: with it a real server's whole container would end.
 */
function cut(pid: number, below?: number): void {
  const parents = new Map(execFileSync("ps", ["-axo", "pid=,ppid="], { encoding: "utf8" }).trim().split("\n").map((l) => l.trim().split(/\s+/).map(Number) as [number, number]));
  const chain: number[] = [];
  for (let p: number | undefined = pid; p !== undefined && p > 1 && p !== process.pid && p !== below; p = parents.get(p)) chain.push(p);
  for (const p of chain.reverse()) {
    try {
      process.kill(p, "SIGKILL");
    } catch {
      // It went with the one above it.
    }
  }
}

describe.skipIf(gate.binaries === null)("one hour with a running command, played", () => {
  const rig = useNetworkRig(env, gate.binaries!, { ownServer: { provider: "aws" } });
  let pc: Laptop;
  let second: Laptop;
  let script: Script | null = null;

  beforeAll(async () => {
    const { stack } = rig();
    const program = join(stack.laptop!.home, ".lunafold", "bin", "lunafold");
    mkdirSync(dirname(program), { recursive: true });
    symlinkSync(gate.binaries!.lunafold, program);
    pc = await stack.addLaptop(PC);
    second = await stack.addLaptop(SECOND);
    await serverIsUp(stack);
  });
  afterEach(() => void script?.process.kill("SIGKILL"));

  const begin = (...args: string[]): Script => {
    const { stack } = rig();
    const laptop = stack.laptop!;
    return (script = new Script("hour.ts", ["--server", MACHINE_NAME, "--pc-shell", "sh", "--pace", String(PACE), "--yes", ...args], {
      ...laptop.env(), LUNAFOLD_E2E_STATE_DIR: join(laptop.o.dir, "state"), NODE_EXTRA_CA_CERTS: stack.certs.caCertPath,
    }));
  };
  /** Closes the lid at the script's word for so many of its minutes, and presses Enter. */
  const lid = async (s: Script, nth: number, minutes: number, meanwhile: () => Promise<unknown> = async () => undefined): Promise<void> => {
    const laptop = rig().stack.laptop!;
    await s.says("Close the lid now. Open it again", nth, 180_000);
    await laptop.control.power("will_sleep");
    laptop.daemon!.signal("SIGSTOP");
    s.process.kill("SIGSTOP");
    await Promise.all([meanwhile(), sleep(minutes * PACE * 1_000)]);
    s.process.kill("SIGCONT");
    laptop.daemon!.signal("SIGCONT");
    await laptop.control.power("did_wake");
    await sleep(1_000);
    s.answer("");
  };
  /** Says yes to the step of this name. */
  const yes = async (s: Script, title: string, nth: number): Promise<void> => {
    await s.says(`\n${title}\n`, 1, 300_000);
    await s.says("Ready? Type yes", nth);
    s.answer("yes");
  };
  const result = (s: Script): string => readFileSync(/The numbers: (.*)/.exec(s.out)![1]!, "utf8");
  const pidIn = (l: { spacePath: string }, name: string): number => Number(readFileSync(join(l.spacePath, `${FOLDER}-${name}`, "log.txt"), "utf8").split("\n")[0]!.split(" ")[2]);

  it("holds from the first step to the last, and removes what it made", async () => {
    const { stack, laptopProxy, runnerProxy } = rig();
    // Here the machines need longer than a person's minutes of six seconds, and the first command has to outlive every step.
    const s = begin("--minutes", "120", "--pc", PC, "--second", SECOND);

    await yes(s, "The lid closes right after the start", 1);
    // Too short is not enough: the script asks for the rest.
    await s.says("Close the lid now. Open it again", 1, 180_000);
    s.answer("");
    await s.says("This computer did not sleep at all");
    await lid(s, 1, 2.5);
    await s.says("Good: The lid closes right after the start", 1, 240_000);

    await yes(s, "The lid is closed for a quarter of an hour", 2);
    const id = JOB.exec(/lunafold jobs read (job_\w+) > second\.txt/.exec(s.out)![1]!)![0];
    await lid(s, 2, 14, async () => {
      await sleep(5_000);
      const said = await second.cliOk("jobs", "read", id);
      await waitFor("the folder is on the second computer", () => (existsSync(join(second.spacePath, `${FOLDER}-long`)) ? true : undefined), { timeoutMs: 60_000 });
      writeFileSync(join(second.spacePath, `${FOLDER}-long`, "second.txt"), said);
    });
    await s.says("Good: Meanwhile another computer reads the first command", 1, 400_000);

    await yes(s, "This computer has no network", 3);
    await s.says("Turn the network off now.");
    laptopProxy.partition();
    await sleep(9 * PACE * 1_000);
    laptopProxy.heal();
    await sleep(1_000);
    s.answer("");
    await s.says("Good: This computer has no network", 1, 240_000);

    await yes(s, "The server has no network", 4);
    await s.says("Do it now. This waits");
    runnerProxy.partition();
    await s.says(`${MACHINE_NAME} is gone.`, 1, 180_000);
    await sleep(5_000);
    runnerProxy.heal();
    await s.says("Good: The server has no network", 1, 240_000);

    await yes(s, "Another computer stops a command that it did not start", 5);
    await s.says(`Type this on ${SECOND} now`, 1, 180_000);
    await second.cliOk("jobs", "stop", /lunafold jobs stop (job_\w+)/.exec(s.out)![1]!);
    await s.says("Good: Another computer stops", 1, 240_000);

    laptopProxy.slow(2_000_000);
    await yes(s, "A command starts over a phone's hotspot", 6);
    await s.says("Good: A command starts over", 1, 400_000);
    laptopProxy.heal();

    await yes(s, "The PC restarts while it runs a command", 7);
    await s.says(`Restart ${PC} now`, 1, 240_000);
    pc.daemon!.signal("SIGKILL");
    await pc.daemon!.wait();
    cut(pidIn(pc, "restart"));
    await s.says(`${PC} is gone.`, 1, 180_000);
    await pc.start();
    await s.says("Good: The PC restarts", 1, 400_000);

    await s.says("Remove the folders", 1, 480_000);
    expect(s.out).toContain("Shown 11 of 11.");
    s.answer("yes");
    expect(await s.end()).toBe(0);
    expect(s.out).toContain("HOLDS");
    for (const l of [stack.laptop!, second]) await waitFor("the folders are gone", () => (readdirSync(l.spacePath).some((f) => f.startsWith(FOLDER)) ? undefined : true), { timeoutMs: 120_000 });

    const text = result(s);
    console.info(text);
    expect(text).toContain("- Shown: 11 of 11\n- Only a try: a minute lasted 6.0 s");
    expect(text).toContain("The first command goes on.");
    // The names of the machines are the person's own.
    for (const name of [MACHINE_NAME, PC, SECOND, stack.laptop!.spacePath]) expect(text).not.toContain(name);
  }, 1_500_000);

  it("is broken when the command did not live through the closed lid, and counts what was left out as not shown", async () => {
    const { stack } = rig();
    const s = begin("--minutes", "5", "--second", SECOND);
    await yes(s, "The lid closes right after the start", 1);
    const there = { spacePath: stack.runner!.spaceRoot(stack.space.davName) };
    await lid(s, 1, 2.5, async () => cut(pidIn(there, "long"), stack.server!.current!.pid));
    await s.says("BROKEN: ", 1, 400_000);
    // The person read it before the lid closed: that shows nothing, and breaks nothing.
    await yes(s, "The lid is closed for a quarter of an hour", 2);
    writeFileSync(join(stack.laptop!.spacePath, `${FOLDER}-long`, "second.txt"), "1000000000 1 7\n");
    await lid(s, 2, 14);
    await s.says("Not shown: Meanwhile another computer reads the first command.", 1, 240_000);
    for (let n = 3; n <= 6; n++) {
      await s.says("Ready? Type yes", n, 60_000);
      s.answer("");
    }
    await s.says("Remove the folders", 1, 480_000);
    s.answer("yes");
    expect(await s.end()).toBe(1);
    expect(s.out).toMatch(/BROKEN: The lid closes right after the start: /);
    const text = result(s);
    expect(text).toMatch(/\| Meanwhile another computer reads the first command \| not shown \| what the other computer read is not from the time/);
    expect(text).toMatch(/\| The server has no network \| not shown \| left out \|/);
    expect(text).toMatch(/\| The PC restarts while it runs a command \| not shown \| no machine was named for it \|/);
    expect(text).toMatch(/- Result: BROKEN/);
  }, 900_000);

  it("counts a step as not shown when the command was over before it, and the file says how many were shown", async () => {
    const s = begin("--minutes", "3");
    await yes(s, "The lid closes right after the start", 1);
    await lid(s, 1, 2.5);
    await s.says("Not shown: The lid closes right after the start. The command was over before that ended", 1, 240_000);
    for (let n = 2; n <= 5; n++) {
      await s.says("Ready? Type yes", n, 60_000);
      s.answer("");
    }
    await s.says("Remove the folders", 1, 480_000);
    s.answer("yes");
    expect(await s.end()).toBe(0);
    const text = result(s);
    expect(text).toMatch(/- Shown: 2 of 11\n/);
    expect(text).toMatch(/\| The lid closes right after the start \| not shown \| The command was over before/);
  }, 900_000);
});
