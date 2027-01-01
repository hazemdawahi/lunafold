// A project with a committed .npmrc (contracts/state.md §12, 4.): its name is one of a file with a key, so the file itself never goes to the
// hub. Git has its text, so a command on a server reads it, git there says that nothing was deleted, and a commit there takes nothing out.
import { execFile } from "node:child_process";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { promisify } from "node:util";
import { describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import { step } from "../src/scenario.ts";
import { MACHINE_NAME, startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const run = promisify(execFile);
const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 90_000;
const OFF = { LUNAFOLD_SESSIONS: "off" };
const PERSON = ["-c", "user.name=e2e", "-c", "user.email=e2e@example.invalid"];
const registry = (name: string) => `registry=https://${name}.example.invalid/\n`;

if (gate.binaries === null) it.skip(`a committed .npmrc on a server waits for: ${gate.missing.join("; ")}`, () => {});

describe.skipIf(gate.binaries === null)("a committed file with a key's name", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, routerVars: OFF, laptopEnv: OFF, runnerEnv: OFF }));

  it("is there on a server as git has it", async () => {
    const { phone, space, laptop, provider, machine } = stack();
    if (laptop === null || provider === null) throw new Error("the stack has no laptop or no server");
    const here = join(laptop.spacePath, "shop");
    const git = async (...args: string[]) =>
      (await run("git", [...PERSON, ...args], { cwd: here, encoding: "utf8", env: { PATH: process.env.PATH ?? "", HOME: laptop.home, GIT_CONFIG_NOSYSTEM: "1" } })).stdout;
    /** What a command prints that the owner types for the server, once it is over. */
    const there = async (command: string): Promise<string> => {
      const said = await laptop.cliIn(here, "run", MACHINE_NAME, "--without-env", "--", command);
      const id = /job_[0-9a-hjkmnp-tv-z]{26}/.exec(said.stdout)?.[0];
      if (id === undefined) throw new Error(`no command began: ${said.stdout}${said.stderr}`);
      return waitFor(`the end of ${command}`, async (now) => {
        const { stdout } = await laptop.cliIn(here, "jobs", "read", id);
        now.value = stdout;
        return /\bended .*\bafter\b/.test(stdout) ? stdout : undefined;
      }, { timeoutMs: SYNC_MS });
    };
    const LOOK = 'cat .npmrc; echo "changes: [$(git status --porcelain)]"';

    mkdirSync(here, { recursive: true });
    writeFileSync(join(here, ".npmrc"), registry("first"));
    writeFileSync(join(here, "README.md"), "first\n");
    await git("init", "-q", "-b", "main");
    await git("add", ".");
    await git("commit", "-q", "-m", "one");
    await fetch(`${provider.url}/start`, { method: "POST" }); // as Docker starts it
    await waitFor("the server is on", async (now) => {
      const device = (await phone.devices()).find((d) => d.deviceId === machine.device.deviceId);
      now.value = device;
      return device?.presence === "online" ? true : undefined;
    }, { timeoutMs: SYNC_MS });

    await step("a command there reads it, and git there says nothing", "state.md §12, 4.", async () => {
      const out = await there(LOOK);
      expect(out).toContain(registry("first"));
      expect(out).toContain("changes: []");
    });

    await step("a commit there takes nothing out", "state.md §12, 4.", async () => {
      await there(`echo second > README.md && git ${PERSON.join(" ")} commit -q -a -m 'from the server'`);
      await waitFor("the commit is here", async (now) => ((now.value = (await git("log", "-1", "--format=%s")).trim()) === "from the server" ? true : undefined), { timeoutMs: SYNC_MS });
      expect((await git("ls-tree", "--name-only", "HEAD")).trim().split("\n")).toEqual([".npmrc", "README.md"]);
      await waitFor("git here has nothing to say", async (now) => ((now.value = await git("status", "--porcelain")) === "" ? true : undefined), { timeoutMs: SYNC_MS });
      expect(readFileSync(join(here, ".npmrc"), "utf8")).toBe(registry("first"));
    });

    await step("a new text goes there with its commit, and the file never to the hub", "state.md §10.3", async () => {
      writeFileSync(join(here, ".npmrc"), registry("second"));
      await git("commit", "-q", "-a", "-m", "another registry");
      const out = await there(LOOK);
      expect(out).toContain(registry("second"));
      expect(out).toContain("changes: []");
      const { entries } = (await phone.bearer<{ entries: { path: string }[] }>(laptop.deviceToken(), "GET", `/v1/ns/${space.spaceId}/index`)).body;
      expect(entries.map((e) => e.path)).toContain("shop/README.md");
      expect(entries.filter((e) => e.path.endsWith(".npmrc"))).toEqual([]);
    });
  }, 300_000);
});
