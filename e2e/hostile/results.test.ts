// What a hub in the wrong hands could do to the results of a command (contracts/state.md §10.5, jobs.md §13.12). A named result takes
// the place of the one before it, and one that can be half of a file leaves the whole one beside it. The server signs both words with
// the file. For the second computer the hub takes one of them off, or makes one up: that computer keeps what it has, says so in one
// line, and has the file as the server made it once the hub is honest.
import { execFileSync } from "node:child_process";
import { readdirSync } from "node:fs";
import { join } from "node:path";
import { beforeAll, describe, expect } from "vitest";
import { lookNow } from "../src/big-files.ts";
import type { HubEntry } from "../src/hostile-hub.ts";
import { MACHINE_NAME } from "../src/stack.ts";
import { waitFor } from "../src/wait.ts";
import { attack } from "./red.ts";
import { gate, has, hostileWorld, put, quiet, refused, SYNC_MS, treeOf } from "./world.ts";

describe.skipIf(gate.binaries === null)("a hub that lies about the results of a command", () => {
  const world = hostileWorld({ server: true });
  const PROJECT = "lab";

  beforeAll(() => {
    const { one } = world();
    put(one, `${PROJECT}/.gitignore`, "out/\n");
    const git = (...args: string[]) =>
      execFileSync("git", args, { cwd: join(one.spacePath, PROJECT), env: { PATH: process.env.PATH ?? "", HOME: one.home, GIT_CONFIG_NOSYSTEM: "1" } });
    git("init", "-q", "-b", "main");
    git("add", ".");
    git("-c", "user.name=e2e", "-c", "user.email=e2e@example.invalid", "commit", "-q", "-m", "one");
  });

  /** A command on the server writes this file, and names it as its result. `fails`: right after it, so it can be half of a file. */
  const makes = async (name: string, text: string, fails = false): Promise<void> => {
    const { one } = world();
    const command = `mkdir -p out && printf '%s' '${text}' > 'out/${name}'${fails ? "; exit 3" : ""}`;
    const { stdout, stderr } = await one.cliIn(join(one.spacePath, PROJECT), "run", MACHINE_NAME, "--results", `out/${name}`, "--", command);
    expect(stdout + stderr).toMatch(fails ? /ended on .+: (failed|exit code 3)\./ : /ended on .+: done\./);
  };

  /** What lies in the folder of the results on the second computer under this name, conflict copies with it. */
  const under = (name: string): string[] => readdirSync(join(world().two.spacePath, PROJECT, "out")).filter((f) => f.startsWith(name.replace(/\.\w+$/, "")));

  /**
   * The second computer has a result. The next one comes, and the hub says something else of it there. `files`: how many there are of
   * that name in the end, when the hub is honest.
   */
  const lies = async (o: { name: string; fails?: boolean; honest: Partial<HubEntry>; change: (e: HubEntry) => void; files: number }): Promise<void> => {
    const { hub, s, one, two, twoId, ns } = world();
    const path = `${PROJECT}/out/${o.name}`;
    await makes(o.name, "the first one, whole");
    await has(two, path, "the first one, whole");
    const before = treeOf(two.spacePath).get(path);
    const at = await fetch(`${s.router.url}/v1/ns/${ns}/entry?path=${encodeURIComponent(path)}`, { headers: { authorization: `Bearer ${one.deviceToken()}` } });
    const first = ((await at.json()) as HubEntry).version;
    expect(first, "the hub has the first one").toBeGreaterThan(0);
    let signed: HubEntry | null = null;
    hub.entry(twoId, ns, path, (e) => {
      if (e.version === first) return;
      signed ??= structuredClone(e);
      o.change(e);
    });
    await makes(o.name, "the next one", o.fails);
    await waitFor("the lie is told", () => (signed === null ? undefined : true), { timeoutMs: SYNC_MS });
    expect(signed, "what the server signed").toMatchObject(o.honest);
    await refused({
      on: two,
      about: path,
      harm: () => {
        const now = treeOf(two.spacePath).get(path);
        const all = under(o.name);
        return now !== before ? `${path} was ${before} and is ${now ?? "gone"}` : all.length !== 1 ? `beside it there is ${all.join(", ")}` : null;
      },
    });
    hub.honest();
    await lookNow(two);
    await has(two, path, "the next one");
    await quiet(two, path);
    expect(under(o.name)).toHaveLength(o.files);
  };

  attack("a result is called an ordinary file", async () => {
    await lies({ name: "score.txt", honest: { result: true }, change: (e) => void delete e.result, files: 1 });
  });

  attack("half of a result is called a whole one", async () => {
    await lies({ name: "last.bin", fails: true, honest: { result: true, cut: true }, change: (e) => void delete e.cut, files: 2 });
  });

  attack("a whole result is called half of one", async () => {
    await lies({ name: "best.bin", honest: { result: true }, change: (e) => void (e.cut = true), files: 1 });
  });

  attack("an ordinary file is called a result", async () => {
    const { hub, one, two, twoId, ns } = world();
    const path = `${PROJECT}/notes.md`;
    put(one, path, "the notes\n");
    await has(two, path, "the notes\n");
    const before = treeOf(two.spacePath).get(path);
    const lie = hub.entry(twoId, ns, path, (e) => void (e.result = true));
    put(one, path, "the notes, with a day of work\n");
    await waitFor("the lie is told", () => (lie.told > 0 ? true : undefined), { timeoutMs: SYNC_MS });
    await refused({ on: two, about: path, harm: () => (treeOf(two.spacePath).get(path) === before ? null : `${path} is another one`) });
    hub.honest();
    await lookNow(two);
    await has(two, path, "the notes, with a day of work\n");
    await quiet(two, path);
  });
});
