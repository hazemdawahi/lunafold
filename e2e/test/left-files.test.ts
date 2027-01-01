// What git ignores in a project stays on its machine when another computer renames that project (contracts/state.md §8.1), with the real
// programs: files that a command made on the server, a result that was named and one beside it. And what a terminal says of a command
// once its server was removed.
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { beforeAll, describe, expect, it } from "vitest";
import { runOnce, type Laptop } from "../src/instances.ts";
import { ownServer } from "../src/own-server.ts";
import { harnessEnv } from "../src/paths.ts";
import { serverHolds, serverIsUp } from "../src/server-holds.ts";
import { MACHINE_NAME, startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const WAIT_MS = 90_000;
const SCENE_MS = 6 * 60_000;
const JOB_ID = /job_[0-9a-hjkmnp-tv-z]{26}/;
const ENDED = /ended (?:on .+ )?after .+[,:] /;

describe.skipIf(gate.binaries === null)("a project that is renamed while a server has files in it that git ignores", () => {
  const t = ownServer(useStack(() => startStack({ env, binaries: gate.binaries, laptopRoom: true })));
  let a: Laptop;
  const there = () => t.parts().root;
  const text = (root: string, path: string): string | null => (existsSync(join(root, path)) ? readFileSync(join(root, path), "utf8") : null);
  const all = (root: string): string[] => readdirSync(root, { recursive: true }).map(String).filter((p) => !/(^|\/)\.git(\/|$)/.test(p)).sort();
  const atHub = async (name: string): Promise<string[]> => [...(await t.parts().s.phone.tree(t.parts().s.spaceNs)).keys()].filter((p) => p === name || p.startsWith(`${name}/`));
  const type = async (project: string, ...args: string[]): Promise<string> => {
    const { stdout, stderr } = await runOnce(a.o.binaries.lunafold, args, a.env(), "", join(a.spacePath, project), WAIT_MS);
    return `${stdout}${stderr}`;
  };

  async function project(name: string, files: Record<string, string>): Promise<string> {
    const fresh = join(a.home, `fresh-${name}`);
    mkdirSync(fresh);
    for (const [p, words] of Object.entries(files)) writeFileSync(join(fresh, p), words);
    const git = (...args: string[]) => execFileSync("git", args, { cwd: fresh, env: { PATH: process.env.PATH ?? "", HOME: a.home, GIT_CONFIG_NOSYSTEM: "1" } });
    git("init", "-q", "-b", "main");
    git("add", ".");
    git("-c", "user.name=E2E", "-c", "user.email=e2e@example.invalid", "commit", "-q", "-m", "one");
    renameSync(fresh, join(a.spacePath, name));
    await serverHolds(t.parts().s, `${name}/${Object.keys(files).at(-1)!}`);
    return join(a.spacePath, name);
  }
  const itsEnd = (project: string, id: string): Promise<string> =>
    waitFor(`${id} is over`, async (seen) => {
      const now = await type(project, "jobs", "read", id);
      seen.value = now;
      return ENDED.test(now) ? now : undefined;
    }, { timeoutMs: WAIT_MS });

  beforeAll(async () => {
    a = t.parts().laptop;
    await serverIsUp(t.parts().s);
  }, SCENE_MS);

  it("they stay on the server, and nothing of them goes up", async () => {
    const here = await project("shop", { ".gitignore": "private/\n*.pt\n", "main.sh": "echo hi\n" });
    const said = await type("shop", "run", MACHINE_NAME, "--", "mkdir private && echo of-the-server > private/notes.txt && echo weights > big.pt && echo made");
    await itsEnd("shop", JOB_ID.exec(said)?.[0] ?? expect.fail(said));
    renameSync(here, join(a.spacePath, "store"));
    await serverHolds(t.parts().s, "store/main.sh");
    await waitFor("the old project went from the server", () => (existsSync(join(there(), "shop/main.sh")) ? undefined : true), { timeoutMs: WAIT_MS });
    await sleep(15_000); // the next looks of the server at its folder
    expect([text(there(), "shop/private/notes.txt"), text(there(), "shop/big.pt")]).toEqual(["of-the-server\n", "weights\n"]);
    expect(await atHub("shop")).toEqual([]);
    expect(all(a.spacePath).filter((p) => p.startsWith("shop"))).toEqual([]);
  }, SCENE_MS);

  it("under a command, the result that was named comes home, and what nobody named does not", async () => {
    const here = await project("model", { ".gitignore": "outputs/\n", "train.sh": "mkdir -p outputs scratch; echo begun; sleep 20; echo model > outputs/m.pt; echo other > outputs/other.pt\n" });
    const going = type("model", "run", MACHINE_NAME, "--results", "outputs/m.pt", "--", "sh train.sh");
    await waitFor("it runs there", () => (existsSync(join(there(), "model/scratch")) ? true : undefined), { timeoutMs: WAIT_MS });
    renameSync(here, join(a.spacePath, "model2"));
    const said = await going;
    await itsEnd("model2", JOB_ID.exec(said)?.[0] ?? expect.fail(said));
    const named = () => all(a.spacePath).filter((p) => p.endsWith("m.pt")).map((p) => text(a.spacePath, p));
    await waitFor("the named result", () => (named().length > 0 ? true : undefined), { timeoutMs: WAIT_MS });
    await sleep(15_000);
    expect(named()).toEqual(["model\n"]);
    expect([all(a.spacePath), await atHub("model")].flat().filter((p) => p.endsWith("other.pt"))).toEqual([]);
    expect(all(there()).filter((p) => p.endsWith("outputs/other.pt")).map((p) => text(there(), p))).toEqual(["other\n"]);
  }, SCENE_MS);

  it("and once the server was removed, a terminal says that its commands are not on the list", async () => {
    await project("gone", { "main.sh": "echo hi\n" });
    const id = JOB_ID.exec(await type("gone", "run", MACHINE_NAME, "--", "sh main.sh"))?.[0] ?? expect.fail("it did not start");
    await itsEnd("gone", id);
    await a.yesTo(/It gets nothing new, and nothing that it sends counts any more\./, "remove", MACHINE_NAME);
    expect(await type("gone", "jobs")).toContain("The commands of a machine that was removed since are not in this list.");
    expect(await type("gone", "jobs", "read", id)).toContain("If it went to a machine that was removed since, nobody knows what became of it.");
  }, SCENE_MS);
});
