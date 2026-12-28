// The git worktrees of other tools on a synced folder (state.md §12.1 and §12.3, D-1070 to D-1073), with the real git on
// two computers and a server: what git keeps about a worktree goes only where its files go, a worktree whose branch is
// taken elsewhere goes on with a branch of its own, and nobody's commit is lost, whatever git cleans up on another computer.
import { execFile } from "node:child_process";
import { chmodSync, existsSync, mkdirSync, readFileSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { promisify } from "node:util";
import { beforeAll, describe, expect, it } from "vitest";
import { Laptop } from "../src/instances.ts";
import { harnessEnv } from "../src/paths.ts";
import type { BootstrapResult } from "../src/phone.ts";
import { step } from "../src/scenario.ts";
import { brings, serverIsUp } from "../src/server-holds.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const run = promisify(execFile);
const WAIT = { timeoutMs: 120_000 };
const SCENE_MS = 600_000;
/** A round of the file sync: what git wrote has gone up, or is not going to. */
const QUIET_MS = 6_000;

interface Warning {
  code: string;
  deviceId: string | null;
  details: Record<string, unknown> | null;
}

if (gate.binaries === null) {
  it.skip(`the worktrees of other tools wait for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("git worktrees of other tools", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));
  /** The two computers. */
  let a: Laptop;
  let b: Laptop;

  /** git as a tool on computer l runs it. Never execFileSync: this process has to see the router close a connection. */
  const git = async (l: Laptop, cwd: string, ...args: string[]): Promise<string> => {
    const { stdout, stderr } = await run("git", args, {
      cwd,
      encoding: "utf8",
      env: { PATH: process.env.PATH ?? "", HOME: l.home, GIT_CONFIG_NOSYSTEM: "1", GIT_AUTHOR_NAME: "e2e", GIT_AUTHOR_EMAIL: "e2e@example.invalid", GIT_COMMITTER_NAME: "e2e", GIT_COMMITTER_EMAIL: "e2e@example.invalid" },
    });
    return `${stdout}${stderr}`.trim();
  };
  /** The commands of git that take away what they find no folder for, or no use. The other computer's worktrees are not on
   * this one's disk: git would find them here, since both are one disk, and spare them. */
  const cleans = async (l: Laptop, name: string, ...commands: string[][]): Promise<void> => {
    const others = outside(l === a ? b : a);
    chmodSync(others, 0);
    try {
      for (const args of commands) await git(l, project(l, name), ...args);
    } finally {
      chmodSync(others, 0o700);
    }
  };
  const refused = (l: Laptop, cwd: string, ...args: string[]) => git(l, cwd, ...args).then(() => false, () => true);
  const project = (l: Laptop, name: string) => join(l.spacePath, name);
  /** Where a tool keeps its worktrees: in the home folder of the computer, not in the linked folder. */
  const outside = (l: Laptop, ...p: string[]) => join(l.home, "tools", ...p);
  const text = (p: string) => (existsSync(p) ? readFileSync(p, "utf8") : null);
  const write = (p: string, content: string) => {
    mkdirSync(dirname(p), { recursive: true });
    writeFileSync(p, content);
  };
  const commit = async (l: Laptop, dir: string, file: string, content = `${file}\n`): Promise<string> => {
    write(join(dir, file), content);
    await git(l, dir, "add", file);
    await git(l, dir, "commit", "-q", "-m", file);
    return git(l, dir, "rev-parse", "HEAD");
  };
  const at = (l: Laptop, name: string, ref: string) => git(l, project(l, name), "rev-parse", "--verify", "-q", ref).catch(() => null);
  const arrives = (l: Laptop, name: string, ref: string, id: string) =>
    waitFor(`${ref} of ${name} is at ${id.slice(0, 8)} in ${l.spacePath}`, async (seen) => ((seen.value = await at(l, name, ref)) === id ? true : undefined), { ...WAIT, intervalMs: 1_000 });
  /** What the hub has at or below a path. */
  const hub = async (prefix: string): Promise<{ head: number; paths: string[] }> => {
    const s = stack();
    const page = (await s.phone.bearer<{ asOfSeq: number; entries: { path: string }[] }>(a.deviceToken(), "GET", `/v1/ns/${s.spaceNs}/index?limit=1000&prefix=${encodeURIComponent(prefix)}`)).body;
    return { head: page.asOfSeq, paths: page.entries.map((e) => e.path) };
  };
  /** Nothing moves any more, on either computer. */
  const quiet = async (): Promise<void> => {
    let [last, since] = [-1, Date.now()];
    await waitFor("both computers are level", async (seen) => {
      const { head } = await hub("nothing-has-this-name");
      const spaces = await Promise.all([a, b].map(async (l) => (await l.control.status()).spaces.find((x) => x.spaceId === stack().spaceNs)));
      seen.value = { head, spaces };
      if (head !== last || !spaces.every((x) => x?.state === "idle" && x.pendingUploads === 0 && x.pendingDownloads === 0)) [last, since] = [head, Date.now()];
      return Date.now() - since > QUIET_MS ? true : undefined;
    }, { ...WAIT, intervalMs: 500 });
  };
  /** A project with one commit, on both computers. */
  const made = async (name: string): Promise<string> => {
    const dir = project(a, name);
    mkdirSync(dir);
    await git(a, dir, "init", "-q", "-b", "main");
    const id = await commit(a, dir, "main.txt");
    await arrives(b, name, "main", id);
    await quiet();
    return id;
  };
  const whole = async (l: Laptop, dir: string) => expect(await git(l, dir, "fsck", "--full", "--no-dangling"), `git fsck in ${dir}`).toBe("");
  /** The entries of worktrees that the hub has for a project. */
  const entries = async (name: string) => (await hub(`${name}/.git/worktrees`)).paths.filter((p) => p !== `${name}/.git/worktrees`);
  const taken = async (l: Laptop, name: string) =>
    ((await stack().phone.status()) as { warnings: Warning[] }).warnings.find(
      (w) => w.code === "conflict_branch" && w.deviceId === l.o.boot.laptop.device.deviceId && w.details?.["worktree"] !== undefined && String(w.details["path"]).startsWith(`${name}/`),
    );

  beforeAll(async () => {
    const s = stack();
    if (s.laptop === null) throw new Error("the stack has no laptop");
    a = s.laptop;
    // It takes no session, so it needs no disk of its own (`addLaptop`).
    const name = "e2e-laptop-2";
    const made = (await s.phone.bearer<BootstrapResult["laptop"]>(s.boot.admin.token, "POST", "/v1/devices", { kind: "laptop", name })).body;
    b = new Laptop({ ...a.o, dir: join(s.runDir, "l2"), logFile: join(s.logsDir, "daemon-2.log"), boot: { ...s.boot, laptop: made }, deviceName: name });
    s.moreLaptops.push(b);
    b.writeConfig();
    await b.storeToken(made.token);
    await b.start();
    for (const l of [a, b]) mkdirSync(outside(l));
    await s.phone.web("POST", "/v1/machine/start", {});
  });

  it("one outside the folder goes on while another computer cleans up, and its commits come along", async () => {
    await made("shop");
    await serverIsUp(stack());
    await brings(a, "shop"); // from now on the server has the project
    const dir = outside(a, "worktrees", "1a2b3c4d", "tidy-fox");
    const one = await step("a tool makes a worktree and its agent works in it", "state.md §12.1", async () => {
      await git(a, project(a, "shop"), "worktree", "add", "-q", dir, "-b", "tidy-fox", "--no-track", "main");
      const id = await commit(a, dir, "one.txt");
      write(join(dir, "staged.txt"), "staged\n");
      await git(a, dir, "add", "staged.txt");
      write(join(dir, "main.txt"), "edited\n");
      await arrives(b, "shop", "tidy-fox", id);
      await quiet();
      return id;
    });
    const work = await git(a, dir, "status", "--short");
    expect(await entries("shop"), "what the hub has of the worktree").toEqual([]);

    await step("the other computer prunes, removes and collects", "D-1070", async () => {
      const there = project(b, "shop");
      expect(await git(b, there, "worktree", "list", "--porcelain"), "only its own folder").not.toContain("tidy-fox");
      await cleans(b, "shop", ["worktree", "prune", "--expire", "now"], ["gc", "-q", "--prune=now"]);
      expect(await refused(b, there, "worktree", "remove", "--force", dir), "it knows no such worktree").toBe(true);
      await quiet();
    });

    await step("the agent goes on, and its next commit arrives, on the server too", "D-1070", async () => {
      expect(await git(a, dir, "status", "--short"), "what it had not committed").toBe(work);
      const two = await commit(a, dir, "two.txt");
      expect(await git(a, dir, "rev-parse", "HEAD~1")).toBe(one);
      await arrives(b, "shop", "tidy-fox", two);
      const runner = stack().runner;
      if (runner === null) throw new Error("the stack has no server");
      const server = join(runner.spaceRoot(stack().space.davName), "shop");
      await waitFor("the commit is on the server", async (seen) => ((seen.value = existsSync(join(server, ".git", "HEAD")) && (await git(a, server, "rev-parse", "--verify", "-q", "tidy-fox").catch(() => null))) === two ? true : undefined), { ...WAIT, intervalMs: 1_000 });
      expect(await git(a, server, "worktree", "list", "--porcelain")).not.toContain("tidy-fox");
      for (const l of [a, b]) await whole(l, project(l, "shop"));
    });
  }, SCENE_MS);

  it("two with the same name on two computers stay two", async () => {
    await made("same");
    const made2 = await step("both make a worktree with one name before they hear of each other", "D-1070", () =>
      Promise.all([a, b].map(async (l, i) => {
        const [dir, branch] = [outside(l, "same", "fix"), `fix-${i + 1}`];
        await git(l, project(l, "same"), "worktree", "add", "-q", "-b", branch, dir, "main");
        return { l, dir, branch, id: await commit(l, dir, `${branch}.txt`) };
      })));
    for (const m of made2) await arrives(m.l === a ? b : a, "same", m.branch, m.id);
    await quiet();
    await step("each goes on in its own", "D-1070", async () => {
      expect(await entries("same")).toEqual([]);
      for (const m of made2) {
        expect(await git(m.l, m.dir, "status", "--short", "--branch")).toBe(`## ${m.branch}`);
        const next = await commit(m.l, m.dir, `${m.branch}-more.txt`);
        await arrives(m.l === a ? b : a, "same", m.branch, next);
      }
      await quiet();
      for (const l of [a, b]) await whole(l, project(l, "same"));
    });
  }, SCENE_MS);

  it("one whose branch another computer opens goes on with a branch of its own, and nobody's commit is lost", async () => {
    await made("branch");
    const dir = outside(a, "branch", "task1");
    await git(a, project(a, "branch"), "worktree", "add", "-q", "-b", "task1", dir, "main");
    const one = await commit(a, dir, "one.txt");
    write(join(dir, "main.txt"), "edited\n");
    await arrives(b, "branch", "task1", one);
    await quiet();

    const own = await step("the other computer only opens the branch", "D-1071", async () => {
      await git(b, project(b, "branch"), "switch", "-q", "task1");
      const w = await waitFor("the status names the worktree", () => taken(a, "branch"), WAIT);
      expect(w.details).toMatchObject({ path: "branch/.git/refs/heads/task1", worktree: "task1", conflictRef: `refs/heads/task1-from-${a.o.deviceName}-${one.slice(0, 8)}` });
      const branch = String(w.details?.["conflictRef"]).slice("refs/heads/".length);
      expect(await git(a, dir, "status", "--short", "--branch"), "its files are as they were").toBe(`## ${branch}\n M main.txt`);
      expect(await a.cliOk("status"), "the terminal says it too").toContain(`The worktree task1 goes on as ${branch}.`);
      return branch;
    });
    const theirs = await commit(b, project(b, "branch"), "theirs.txt");
    await arrives(a, "branch", "task1", theirs);

    await step("both have both commits, also after the worktree is gone and git collected", "D-1071", async () => {
      const mine = await commit(a, dir, "mine.txt");
      expect(await git(a, dir, "show", "--name-status", "--format=", "HEAD"), "it undoes nothing").toBe("A\tmine.txt");
      await arrives(b, "branch", own, mine);
      await git(a, dir, "checkout", "-q", "--", "main.txt");
      await git(a, project(a, "branch"), "worktree", "remove", dir);
      await waitFor("the line in the status is gone", async () => ((await taken(a, "branch")) === undefined ? true : undefined), WAIT);
      await quiet();
      for (const l of [a, b]) await cleans(l, "branch", ["reflog", "expire", "--expire=now", "--all"], ["gc", "-q", "--prune=now"]);
      await quiet();
      for (const l of [a, b]) {
        expect([await at(l, "branch", "task1"), await at(l, "branch", own)]).toEqual([theirs, mine]);
        expect(await git(l, project(l, "branch"), "status", "--short", "--branch"), "the main folder").toBe("## task1");
        await whole(l, project(l, "branch"));
      }
    });
  }, SCENE_MS);

  it("a project that was deleted and cloned again is clean, whatever worktrees another computer has of the old one", async () => {
    const base = await made("again");
    const origin = outside(a, "origin.git");
    await git(a, project(a, "again"), "clone", "-q", "--bare", project(a, "again"), origin);
    const trees = [outside(b, "again", "old"), outside(b, "again", "bare")] as const;
    await git(b, project(b, "again"), "worktree", "add", "-q", "-b", "old", trees[0], "main");
    await git(b, project(b, "again"), "worktree", "add", "-q", "--detach", trees[1], "main");
    const ids = [await commit(b, trees[0], "old.txt"), await commit(b, trees[1], "bare.txt")];
    await arrives(a, "again", "old", ids[0]!);
    await waitFor("the commit without a branch is here too", async () => ((await refused(a, project(a, "again"), "cat-file", "-e", ids[1]!)) ? undefined : true), { ...WAIT, intervalMs: 1_000 });
    await quiet();

    await step("one computer deletes the project and clones it again", "D-1073", async () => {
      const fresh = outside(a, "fresh");
      await git(a, a.home, "clone", "-q", origin, fresh);
      const old = outside(a, "thrown-away");
      renameSync(project(a, "again"), old);
      await waitFor("the hub has no such project", async (seen) => ((seen.value = (await hub("again/.git/HEAD")).paths), (seen.value as string[]).length === 0 ? true : undefined), WAIT);
      renameSync(fresh, project(a, "again"));
      rmSync(old, { recursive: true, force: true });
      await arrives(b, "again", "refs/remotes/origin/main", base);
      await quiet();
    });

    const here = project(a, "again");
    expect((await git(a, here, "for-each-ref", "--format=%(refname)")).split("\n"), "nothing of the old one is in it").toEqual(["refs/heads/main", "refs/remotes/origin/HEAD", "refs/remotes/origin/main"]);
    expect(await git(a, here, "status", "--short", "--branch")).toBe("## main...origin/main");
    await whole(a, here);
    await git(a, here, "fetch", "-q");
    await cleans(a, "again", ["gc", "-q", "--prune=now"]);
    expect([text(join(trees[0], "old.txt")), text(join(trees[1], "bare.txt"))], "the files of the worktrees are still there").toEqual(["old.txt\n", "bare.txt\n"]);
  }, SCENE_MS);

  it("one that Claude Code makes inside the project syncs with its files, and lives when another computer prunes", async () => {
    await made("inside");
    // What `claude --worktree fix` does. The stand-in on the PATH makes none.
    const dir = join(project(a, "inside"), ".claude", "worktrees", "fix");
    await git(a, project(a, "inside"), "worktree", "add", "-q", "-b", "worktree-fix", dir, "HEAD");
    const one = await commit(a, dir, "one.txt");
    write(join(dir, "draft.txt"), "not committed\n");
    const there = join(project(b, "inside"), ".claude", "worktrees", "fix");
    await arrives(b, "inside", "worktree-fix", one);
    await waitFor("its files are on the other computer, the ones that are not committed too", () => (text(join(there, "draft.txt")) === "not committed\n" && text(join(there, "one.txt")) === "one.txt\n" ? true : undefined), WAIT);
    await quiet();
    expect(await entries("inside"), "its entry goes with it").toContain("inside/.git/worktrees/fix/HEAD");
    await step("the other computer prunes and collects", "D-1070", async () => {
      await cleans(b, "inside", ["worktree", "prune", "--expire", "now"], ["gc", "-q", "--prune=now"]);
      await quiet();
    });
    expect(await git(a, dir, "status", "--short", "--branch")).toBe("## worktree-fix\n?? draft.txt");
    const two = await commit(a, dir, "two.txt");
    await arrives(b, "inside", "worktree-fix", two);
    await quiet();
    for (const l of [a, b]) await whole(l, project(l, "inside"));
  }, SCENE_MS);
});
