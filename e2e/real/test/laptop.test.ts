// The scripts that a person runs on a real laptop (e2e/real/sleep.ts, training.ts), beside the harness's laptop, server and
// hub. A closed lid is a laptop's own goodbye and then a process that stands still, for the script and for Lunafold alike.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { delimiter, dirname, join } from "node:path";
import { afterEach, beforeAll, describe, expect, it } from "vitest";
import { harnessEnv } from "../../src/paths.ts";
import { startStack } from "../../src/stack.ts";
import { scenarioGate, useStack } from "../../src/use-stack.ts";
import { sleep, waitFor } from "../../src/wait.ts";
import { Script } from "./script.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const stack = useStack(() => startStack({ env, binaries: gate.binaries }));
let script: Script | null = null;

/**
 * Starts a script on the stack's laptop: with its home, its app password, and its programs, so that no `lunafold` of the
 * person at this computer ever runs. Programs in `bin` come first.
 */
function onLaptop(name: string, args: string[], ...bin: string[]): Script {
  const { laptop, appPassword, certs } = stack();
  const own = laptop!.env();
  return (script = new Script(name, args, { ...own, PATH: [...bin, own.PATH].join(delimiter), LUNAFOLD_E2E_STATE_DIR: join(laptop!.o.dir, "state"), LUNAFOLD_APP_PASSWORD: appPassword.password, NODE_EXTRA_CA_CERTS: certs.caCertPath }));
}

beforeAll(async () => {
  const { laptop, phone } = stack();
  const program = join(laptop!.home, ".lunafold", "bin", "lunafold");
  mkdirSync(dirname(program), { recursive: true });
  symlinkSync(gate.binaries!.lunafold, program);
  await phone.machineAction("start", {}, [200, 202, 409]);
});
afterEach(() => void script?.process.kill("SIGKILL"));

describe.skipIf(gate.binaries === null)("a laptop that sleeps", () => {
  /** Closes the lid at the script's word, opens it after 12 seconds, and presses Enter. */
  const lid = async (s: Script, round: number, meanwhile: () => Promise<unknown> = async () => undefined): Promise<void> => {
    const { laptop } = stack();
    await s.says("Close the lid now", round, 240_000);
    await laptop!.control.power("will_sleep");
    laptop!.daemon!.signal("SIGSTOP");
    s.process.kill("SIGSTOP");
    await meanwhile();
    await sleep(12_000);
    s.process.kill("SIGCONT");
    laptop!.daemon!.signal("SIGCONT");
    await laptop!.control.power("did_wake");
    s.answer("");
  };
  // As patient as the script is by itself: a busy Mac can tell a program about a changed file more than a minute late.
  const args = ["--yes", "--short", "2", "--long", "0", "--wait", "180"];
  const folder = (): string => join(stack().laptop!.spacePath, "lunafold-sleep-test");
  /** The removed folder is gone in the hub too, and did not come back. */
  const gone = async (): Promise<void> => {
    await waitFor("the folder is gone in the hub", async () => ((await stack().dav.get("lunafold-sleep-test/last.txt")).status === 404 ? true : undefined), { timeoutMs: 180_000 });
    expect(existsSync(folder())).toBe(false);
  };

  const holds = async (s: Script): Promise<void> => {
    await s.says("Type yes to go on", 1, 480_000);
    expect(s.out.match(/It slept \d+ s\. Both sides had the same files/g)).toHaveLength(2);
    s.answer("yes");
    expect(await s.end()).toBe(0);
    expect(s.out).toContain("HOLDS");
    await gone();
  };

  it("holds when both sides have the last versions after each wake", async () => {
    const s = onLaptop("sleep.ts", args);
    // One Enter too many ends nothing: the script waits until the computer slept.
    await s.says("Close the lid now", 1, 240_000);
    s.answer("");
    await s.says("This computer did not sleep.");
    await lid(s, 1);
    await lid(s, 2);
    await holds(s);
  });

  it("puts the laptop to sleep and wakes it by itself", async () => {
    const { laptop } = stack();
    const bin = join(laptop!.o.dir, "bin");
    const program = (name: string, text: string): void => writeFileSync(join(bin, name), `#!/bin/sh\n${text}\n`, { mode: 0o755 });
    mkdirSync(bin);
    program("caffeinate", "# leaves the real screen dark");

    // Without the password nothing was made yet, so the next try can start.
    program("sudo", "exit 1");
    const refused = onLaptop("sleep.ts", ["--auto", ...args], bin);
    expect(await refused.end()).toBe(2);
    expect(refused.out).toContain("STOPPED: without your password");
    expect(existsSync(folder())).toBe(false);

    // This one never sleeps. Nothing was measured, so its folder goes too.
    program("sudo", '[ "$1" = true ] || sleep 10');
    const woke = onLaptop("sleep.ts", ["--auto", ...args], bin);
    expect(await woke.end(240_000)).toBe(2);
    expect(woke.out).toContain("STOPPED: the laptop did not go to sleep");
    await gone();

    // This one checks the helper's text, and then lets the script and Lunafold stand still for each line, with no goodbye,
    // as when the battery is at its end.
    const both = `$PPID ${laptop!.daemon!.pid}`;
    const nap = `[ "$1" = true ] && exit\nsh -n -c "$3" || exit\nwhile read s; do kill -STOP ${both}; sleep 12; kill -CONT ${both}`;
    program("sudo", `${nap}; done`);
    await holds(onLaptop("sleep.ts", ["--auto", ...args], bin));

    // This one ends after the first sleep: the script stops at once, and what was measured until then is in the file.
    program("sudo", `${nap}; exit; done`);
    const ended = onLaptop("sleep.ts", ["--auto", ...args], bin);
    await ended.says("Round 2 of 2", 1, 480_000);
    expect(await ended.end()).toBe(2);
    expect(ended.out).toContain("STOPPED: the laptop did not go to sleep");
    const file = /The numbers: (.*)/.exec(ended.out)![1]!;
    expect(readFileSync(file, "utf8")).toMatch(/- Result: STOPPED: the laptop did not go to sleep[^]*\n\| 1 \| \d+ s \| \d/);
    rmSync(folder(), { recursive: true });
    await gone();
  });

  it("is broken when a file is gone after a wake", async () => {
    const s = onLaptop("sleep.ts", [...args.slice(0, -1), "60"]);
    const { dav } = stack();
    await s.says("Close the lid now", 1, 240_000);
    // The laptop's last change is in the hub before another machine deletes the file: else the change would win.
    await waitFor("the last change is in the hub", async () => ((await dav.get("lunafold-sleep-test/changed.txt")).body.toString() === "changed in round 1\n" ? true : undefined), { timeoutMs: 180_000 });
    await lid(s, 1, () => dav.delete("lunafold-sleep-test/changed.txt"));
    expect(await s.end(240_000)).toBe(1);
    expect(s.out).toMatch(/BROKEN: round 1: changed\.txt is missing (on this computer|in the hub)/);
  });

  it("stops beside another run's folder", async () => {
    mkdirSync(folder(), { recursive: true });
    const s = onLaptop("sleep.ts", args);
    expect(await s.end()).toBe(2);
    expect(s.out).toContain("STOPPED: the folder lunafold-sleep-test is still there from another run");
    rmSync(folder(), { recursive: true });
    await gone();
  });
});

it.skipIf(gate.binaries === null)("a training on the server comes home whole", async () => {
  const { laptop, runner, space } = stack();
  // A person's own file with a likely name stays as it is.
  const own = join(laptop!.spacePath, "training.sh");
  writeFileSync(own, "their own training\n");
  const s = onLaptop("training.ts", ["--yes", "--minutes", "11"]);
  const onServer = join(runner!.spaceRoot(space.davName), "lunafold-training-test", "training.sh");
  await waitFor("training.sh is on the server", () => (existsSync(onServer) ? true : undefined), { timeoutMs: 240_000 });
  // The agent's part: it starts the training in the background.
  const training = spawn("sh", [onServer, "11"], { env: { PATH: process.env.PATH ?? "", LUNAFOLD_TRAINING_EVERY: "0.02" }, stdio: "ignore" });
  await new Promise((resolve) => training.on("close", resolve));
  await s.says("Type yes to go on", 1, 480_000);
  s.answer("yes");
  expect(await s.end()).toBe(0);
  expect(s.out).toContain("HOLDS");
  expect(existsSync(join(laptop!.spacePath, "lunafold-training-test"))).toBe(false);
  expect(readFileSync(own, "utf8")).toBe("their own training\n");
});
