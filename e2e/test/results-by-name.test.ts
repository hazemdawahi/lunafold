// The results of a command come home by name (contracts/jobs.md §13.12, state.md §10.5), with the real hub, two computers and a
// server: an agent on the laptop names a folder and a file for a command on the desktop, a person types the same for the server.
// git ignores all that the command writes. What was named is in the laptop's folder when it is said to be there, the rest stays
// where it was made, a key goes nowhere, and no file of the laptop is lost to a result.
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { beforeAll, describe, expect, it } from "vitest";
import type { JobsResponse } from "../../contracts/ts/src/jobs.ts";
import type { Laptop } from "../src/instances.ts";
import { McpClient } from "../src/mcp-client.ts";
import { harnessEnv } from "../src/paths.ts";
import { CONFLICT_COPY } from "../src/scenario.ts";
import { serverIsUp } from "../src/server-holds.ts";
import { MACHINE_NAME, startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const DESKTOP = "My PC";
const SYNC_MS = 60_000;
const LONG_MS = 5 * 60_000;
const NOTHING = "Nothing was started: ";
const JOB_ID = /job_[0-9a-hjkmnp-tv-z]{26}/;

/**
 * What a training leaves behind, all of it ignored by git. It empties its folder first, as many do. Each start is a line in the home
 * folder of its machine, where nothing syncs. It goes on for longer than `run` looks (runFirstLookMs), so the answer has its id, and
 * `far` until the laptop is off.
 */
const MAKE = `set -eu
echo "$1" >> "$HOME/made.log"
rm -rf eval
mkdir -p eval/epochs scratch
echo "score of $1" > eval/score.txt
head -c 300000 /dev/urandom > "eval/epochs/$1.bin"
echo "KEY=of-$1" > eval/.env
echo "model of $1" > model.pt
echo "log of $1" > scratch/log.txt
if [ "$1" = far ]; then
  until [ -e "$HOME/laptop-is-off" ]; do sleep 1; done
else
  sleep 14
fi
`;

if (gate.binaries === null) it.skip(`results by name wait for: ${gate.missing.join("; ")}`, () => {});

/** A machine that runs commands, seen from outside: the home folder of a command there, and the linked folder. */
interface Place {
  name: string;
  home: string;
  root: string;
}

describe.skipIf(gate.binaries === null)("the results of a command come home by name", () => {
  const shell = { SHELL: "/bin/bash" };
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, laptopRoom: true, laptopEnv: shell, runnerEnv: shell }));
  let laptop: Laptop;
  let pc: Place;
  let box: Place;

  beforeAll(async () => {
    const s = stack();
    laptop = s.laptop!;
    const desktop = await s.addLaptop(DESKTOP, { env: shell });
    pc = { name: DESKTOP, home: desktop.home, root: desktop.spacePath };
    box = { name: MACHINE_NAME, home: s.runner!.home, root: s.runner!.spaceRoot(s.space.davName) };
    await serverIsUp(s);
    const ids = [desktop.o.boot.laptop.device.deviceId, s.machine.device.deviceId];
    await waitFor("both take commands", async (seen) => {
      const all = (await s.phone.devices()) as { deviceId: string; capabilities?: string[] }[];
      seen.value = all;
      return ids.every((id) => all.find((d) => d.deviceId === id)?.capabilities?.includes("job_start")) ? true : undefined;
    }, { timeoutMs: SYNC_MS });
    await waitFor("the server is ready", async (seen) => {
      seen.value = await s.phone.machine();
      return (seen.value as { state: string }).state === "ready" ? true : undefined;
    }, { timeoutMs: SYNC_MS });
  });

  const read = (...path: string[]): string | null => (existsSync(join(...path)) ? readFileSync(join(...path), "latin1") : null);
  const begins = (p: Place, tag: string): number => (read(p.home, "made.log") ?? "").split("\n").filter((l) => l === tag).length;
  /** The project's files at the hub, without those of git. */
  const atHub = async (name: string): Promise<string[]> =>
    [...(await stack().phone.tree(stack().spaceNs)).keys()].filter((p) => p.startsWith(`${name}/`) && !p.startsWith(`${name}/.git/`)).map((p) => p.slice(name.length + 1));

  /** A project of the laptop, in git, which ignores all that make.sh writes. */
  function project(name: string): string {
    const fresh = join(laptop.home, `fresh-${name}`);
    mkdirSync(fresh, { recursive: true });
    writeFileSync(join(fresh, ".gitignore"), "eval/\nscratch/\nnode_modules/\n*.pt\n.env\n");
    writeFileSync(join(fresh, "make.sh"), MAKE);
    renameSync(fresh, join(laptop.spacePath, name));
    const git = (...args: string[]) =>
      execFileSync("git", args, { cwd: join(laptop.spacePath, name), env: { PATH: process.env.PATH ?? "", HOME: laptop.home, GIT_CONFIG_NOSYSTEM: "1" } });
    git("init", "-q", "-b", "main");
    git("add", ".");
    git("-c", "user.name=e2e", "-c", "user.email=e2e@example.invalid", "commit", "-q", "-m", "one");
    return join(laptop.spacePath, name);
  }

  /** Asks until the results are said to be here, and holds these words against both disks at that moment. */
  async function home(ask: () => Promise<string>, on: Place, name: string, files: string[]): Promise<string> {
    return waitFor(`${files.join(", ")} from ${on.name}`, async (seen) => {
      const text = await ask();
      seen.value = text;
      if (!/ (is|are) here: /.test(text)) return undefined;
      for (const f of files) {
        const there = read(on.root, name, f);
        expect(there, `${on.name} has ${f}`).not.toBeNull();
        expect(read(laptop.spacePath, name, f) === there, `${f} was said to be here, and is not as ${on.name} has it:\n${text}`).toBe(true);
      }
      return text;
    }, { timeoutMs: 2 * SYNC_MS, intervalMs: 1_000 });
  }

  it("a computer: an agent names a folder and a file, and only they come", async () => {
    const name = "by-agent";
    const here = project(name);
    const mcp = await McpClient.start(laptop, here);
    const run = async (command: string, results: string[]) => (await mcp.call("run", { machine: DESKTOP, command, folder: here, results })).text;

    const first = await run("sh make.sh one", ["eval/", "model.pt"]);
    const id = JOB_ID.exec(first)?.[0];
    expect(id, first).toBeDefined();
    // It runs and has written all of it: nothing of that goes before the end.
    expect(read(pc.root, name, "scratch/log.txt"), first).toBe("log of one\n");
    expect((await atHub(name)).sort()).toEqual([".gitignore", "make.sh"]);

    const said = await home(async () => (await mcp.call("jobs", { id })).text, pc, name, ["eval/score.txt", "eval/epochs/one.bin", "model.pt"]);
    expect(first).toContain("eval/ and model.pt come to your folder when the command has ended.");
    expect(said).toMatch(/eval\/ and model\.pt are here: 3 files, /);
    expect(said).toContain(`eval/.env stays on ${DESKTOP}: it can hold a secret.`);
    expect(said).toContain(`Everything else that git ignores stays on ${DESKTOP}.`);
    expect([read(here, "eval/.env"), read(here, "scratch/log.txt")], "what nobody named, and a key").toEqual([null, null]);
    expect((await atHub(name)).sort()).toEqual([".gitignore", "eval/epochs/one.bin", "eval/score.txt", "make.sh", "model.pt"]);

    for (const [path, why] of [
      ["eval/.env", "eval/.env can hold a secret, so it does not travel as a result."],
      ["node_modules/", "node_modules/ is made anew on each machine, so it does not travel as a result."],
      [".git", ".git goes by itself with the project and is no result."],
      ["../", `name a file or a folder inside of ${name} for the results, such as outputs/.`],
    ] as const) {
      expect(await run("sh make.sh never", [path])).toContain(NOTHING + why);
    }
    expect(begins(pc, "never"), "a start that was refused").toBe(0);
    await mcp.close();
  }, 2 * LONG_MS);

  it("a server: a person types it, both versions stay, and a second command takes nothing away", async () => {
    const name = "by-hand";
    const here = project(name);
    const type = async (...args: string[]) => {
      const r = await laptop.cliIn(here, ...args);
      return { code: r.code, text: r.stdout + r.stderr };
    };
    /** Files of this name and its conflict copies in the laptop's eval/. */
    const scores = () => readdirSync(join(here, "eval")).filter((f) => f.startsWith("score")).map((f) => read(here, "eval", f)).sort();
    // git ignores it, so nobody but this computer has it, and the command writes the same name.
    mkdirSync(join(here, "eval"));
    writeFileSync(join(here, "eval", "score.txt"), "mine\n");

    async function bring(tag: string): Promise<void> {
      const said = await type("run", MACHINE_NAME, "--results", "eval/", "--results=model.pt", "--", "sh", "make.sh", tag);
      expect(said.code, said.text).toBe(0);
      expect(said.text).toContain("eval/ and model.pt come to your folder when the command has ended.");
      const id = JOB_ID.exec(said.text)![0];
      const end = await home(async () => (await type("jobs", "read", id)).text, box, name, ["eval/score.txt", `eval/epochs/${tag}.bin`, "model.pt"]);
      expect(end).toMatch(/eval\/ and model\.pt are here: 3 files, /);
      expect(end).toContain(`Everything else that git ignores stays on ${MACHINE_NAME}.`);
    }

    await bring("one");
    expect(scores(), "the laptop's own file and the result").toEqual(["mine\n", "score of one\n"]);
    expect(readdirSync(join(here, "eval")).filter((f) => CONFLICT_COPY.test(f))).toHaveLength(1);
    const kept = read(here, "eval/epochs/one.bin");

    // The person goes on with one result. The second command empties eval/ on the server before it writes.
    writeFileSync(join(here, "model.pt"), "my own model\n");
    await bring("two");
    expect(read(box.root, name, "eval/epochs/one.bin"), "the server has emptied it").toBeNull();
    expect(read(here, "eval/epochs/one.bin") === kept, "the first one's result is still here").toBe(true);
    expect(scores(), "nobody changed the first result, so the second one took its place").toEqual(["mine\n", "score of two\n"]);
    const models = readdirSync(here).filter((f) => f.startsWith("model")).map((f) => read(here, f));
    expect(models.sort(), "the result that was changed here, and the new one").toEqual(["model of two\n", "my own model\n"]);

    const no = await type("run", MACHINE_NAME, "--results", ".", "--", "sh", "make.sh", "never");
    expect([no.code, no.text]).toEqual([1, expect.stringContaining(`${NOTHING}name a file or a folder inside of ${name} for the results, such as outputs/.`)]);
    expect(begins(box, "never"), "a start that was refused").toBe(0);
  }, 3 * LONG_MS);

  it("the computer that asked is off when the commands end, and finds the results when it is back", async () => {
    const files = ["eval/score.txt", "eval/epochs/far.bin", "model.pt"];
    const starts: { on: Place; name: string; here: string; id: string }[] = [];
    for (const on of [pc, box]) {
      const name = on === pc ? "away-computer" : "away-server";
      const here = project(name);
      const said = await laptop.cliIn(here, "run", on.name, "--results", "eval/", "model.pt", "--", "sh", "make.sh", "far");
      expect(said.code, said.stdout + said.stderr).toBe(0);
      starts.push({ on, name, here, id: JOB_ID.exec(said.stdout)![0] });
    }
    await laptop.stop();
    for (const { on } of starts) writeFileSync(join(on.home, "laptop-is-off"), "");
    await waitFor("all that was named is at the hub", async (seen) => {
      const { jobs } = (await stack().phone.web<JobsResponse>("GET", "/v1/jobs")).body;
      seen.value = jobs;
      return starts.every(({ id }) => jobs.find((j) => j.jobId === id)?.endSeq !== undefined) ? true : undefined;
    }, { timeoutMs: 2 * SYNC_MS, intervalMs: 1_000 });
    for (const { here, on, name } of starts) {
      expect(files.map((f) => read(here, f)), `${name}, while the laptop is off`).toEqual([null, null, null]);
      expect(await atHub(name), name).toEqual(expect.arrayContaining(files));
      expect(begins(on, "far"), on.name).toBe(1);
    }
    await laptop.start();
    for (const { here, on, name, id } of starts) {
      const text = await home(async () => (await laptop.cliIn(here, "jobs", "read", id)).stdout, on, name, files);
      expect(text).toMatch(/eval\/ and model\.pt are here: 3 files, /);
      expect([read(here, "eval/.env"), read(here, "scratch/log.txt")]).toEqual([null, null]);
    }
  }, 3 * LONG_MS);
});
