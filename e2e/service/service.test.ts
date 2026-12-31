// A command that runs on a Mac or a Linux computer while the SYSTEM stops, starts, ends and updates Lunafold's background program
// there. Setup's own `join` installs the real service: a launchd agent on a Mac, a unit of the systemd user manager on Linux. The
// command is started from another computer of the workspace. Whatever happens to the service, the command goes on, there is never a
// second one, no line of its output is lost or there twice, and its end and its result come to the computer that asked.
//
// What is real: launchd or systemd, setup's service files, the programs, the hub's code. What is played: the other computer and
// the hub are on the same machine, the two of Cloudflare's calls that `join` makes are answered by the test, and the update puts the
// same program there as a new file. What it does not show: a restart of the machine and a log out (both end a command, jobs.md
// §4), a lid that closes, and a person's own computer. It runs on GitHub's machines (.github/workflows/proof.yml), never on one
// that somebody keeps.
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import type { Laptop } from "../src/instances.ts";
import { ended, starts } from "../src/job.ts";
import { harnessEnv, WINDOWS } from "../src/paths.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";
import { MAC, ServiceComputer, THROWAWAY } from "./computer.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const NAME = "Office-PC";
const LONG_MS = 5 * 60_000;
const SYNC_MS = 60_000;
const SYSTEM = MAC ? "launchd" : "systemd";

/** Counts until the test says that it is enough, notes each number at once, and leaves a result that git does not ignore. */
const COUNT = `echo "begin $$" >> "$HOME/count-$1"
n=0
while [ ! -e "$HOME/finish-$1" ]; do
  n=$((n+1))
  echo "line $n"
  echo "$n" >> "$HOME/count-$1"
  sleep 1
done
echo "$n lines" > "result-$1.txt"
exit $2
`;

const here = THROWAWAY && !WINDOWS;
if (!here) it.skip("the real service is only installed on a machine that is thrown away", () => {});

describe.skipIf(gate.binaries === null || !here)(`a command, and ${SYSTEM} runs the background program`, () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, laptopFolder: "dev" }));
  let there: ServiceComputer;
  const first = (): Laptop => stack().laptop!;

  const noted = (name: string): string[] => {
    const at = join(there.home, `count-${name}`);
    return existsSync(at) ? readFileSync(at, "utf8").split("\n").slice(0, -1) : [];
  };
  /** The command counts on by `more` from now. */
  async function goesOn(name: string, more = 2): Promise<void> {
    const from = noted(name).length;
    await waitFor(`"${name}" goes on`, (seen) => ((seen.value = noted(name).length) as number) >= from + more ? true : undefined, { timeoutMs: SYNC_MS });
  }
  const finish = (name: string): void => writeFileSync(join(there.home, `finish-${name}`), "");

  /** It began once, counted without a gap, and its whole output is there once. */
  function once(name: string, id: string): number {
    const [begin, ...numbers] = noted(name);
    expect(begin).toMatch(/^begin \d+$/);
    const all = numbers.map((_, i) => String(i + 1));
    expect(numbers, "one command, without a gap").toEqual(all);
    const output = readFileSync(join(there.home, ".lunafold", "jobs", id, "out.log"), "utf8").replaceAll("\r", "");
    expect(output.split("\n").filter((l) => l.startsWith("line ")), "its whole output, once").toEqual(all.map((n) => `line ${n}`));
    return all.length;
  }
  const comesHome = (name: string, text: string): Promise<true> =>
    waitFor(`the result of "${name}" is on the first computer`, (seen) => {
      const at = join(first().spacePath, "work", `result-${name}.txt`);
      seen.value = existsSync(at) ? readFileSync(at, "utf8") : null;
      return seen.value === text ? true : undefined;
    }, { timeoutMs: SYNC_MS });

  it(`joins, and ${SYSTEM} runs its background program`, async () => {
    mkdirSync(join(first().spacePath, "work"));
    writeFileSync(join(first().spacePath, "work", "count.sh"), COUNT);
    there = await ServiceComputer.add(stack(), NAME);
    await there.joins(stack(), "dev");
    await waitFor("its files are there", () => (existsSync(join(there.spacePath, "work", "count.sh")) ? true : undefined), { timeoutMs: SYNC_MS });
  }, LONG_MS);

  it("goes on while the system restarts, stops, starts, ends and updates the program, and tells its end and its result", async () => {
    const { id } = await starts(first(), "work", "sh count.sh long 0", NAME);
    await goesOn("long");
    const ways: [string, () => Promise<unknown>][] = [
      [MAC ? "launchctl kickstart -k" : "systemctl --user restart", () => there.systemRestarts()],
      [MAC ? "launchctl bootout, then bootstrap" : "systemctl --user stop, then start", async () => {
        await there.systemStops();
        await goesOn("long", 5); // nothing of Lunafold runs but the keeper of the command
        await there.systemStarts();
      }],
      // Nobody starts it again but the system itself.
      ["kill -9", async () => process.kill(there.running()[0]!, "SIGKILL")],
      ["another program in its place, and a restart", async () => {
        there.newPrograms();
        await there.systemRestarts();
      }],
    ];
    for (const [what, how] of ways) {
      const [before] = there.running();
      const from = Date.now();
      await how();
      const pid = await there.again(before);
      console.info(`[service] ${what}: ${before} went, ${pid} is connected after ${Date.now() - from} ms`);
      await goesOn("long");
      await waitFor(`after ${what} the first computer reads that it runs`, async (seen) => {
        const said = (seen.value = await first().cliOk("jobs", "read", id)) as string;
        expect(said).not.toMatch(/ended (on|after)/);
        return said.includes(` runs on ${NAME}`) ? true : undefined;
      }, { timeoutMs: SYNC_MS });
    }
    finish("long");
    const said = await ended(first(), id);
    const lines = once("long", id);
    expect(said).toMatch(/ended (?:on .+ )?after .+[,:] done\./);
    expect(said).toMatch(new RegExp(`^line ${lines}$`, "m"));
    await comesHome("long", `${lines} lines\n`);
  }, 2 * LONG_MS);

  it("a command that fails while the service is stopped: its end is told when the service is back", async () => {
    const { id } = await starts(first(), "work", "sh count.sh short 3", NAME);
    await goesOn("short");
    await there.systemStops();
    finish("short");
    await waitFor("it has ended", () => (existsSync(join(there.spacePath, "work", "result-short.txt")) ? true : undefined), { timeoutMs: SYNC_MS });
    expect((await first().cli("jobs", "read", id)).stdout, "nobody says how it went before the computer is back").not.toMatch(/ended .*(done|exit)/);
    await there.start();
    const said = await ended(first(), id);
    const lines = once("short", id);
    expect(said).toMatch(/ended (?:on .+ )?after .+[,:] failed\./);
    expect(await there.cliOk("jobs", "read", id), "the computer itself says it with its number").toContain("exit code 3");
    await comesHome("short", `${lines} lines\n`);
  }, LONG_MS);
});
