// Chaos C6: two machines commit on one branch at once, with real git on both and the real hub (state.md §12.3, D-400).
// Both commits stay on a branch that `git branch` lists on both; ordinary work leaves none behind.
import { execFileSync } from "node:child_process";
import { existsSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import { MACHINE_NAME, startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { conflictList, entryAt, laptopOffline, laptopOnline, machineOnline, runnerProcess, warnings, world, writeAt, type World } from "./lib/files-world.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
type Side = "laptop" | "machine";
const SIDES = ["laptop", "machine"] as const;

describe.skipIf(gate.binaries === null)("chaos-git: two machines on one branch", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));
  let w: World;
  let n = 0;
  const dir = (side: Side, repo: string) => join(side === "laptop" ? w.laptopRoot : w.machineRoot, repo);

  function git(side: Side, repo: string, ...args: string[]): string {
    return execFileSync("git", args, {
      cwd: dir(side, repo),
      encoding: "utf8",
      stdio: ["ignore", "pipe", "pipe"],
      env: {
        PATH: process.env.PATH!, HOME: "/var/empty", GIT_CONFIG_GLOBAL: "/dev/null", GIT_CONFIG_SYSTEM: "/dev/null", GIT_EDITOR: "true", GIT_OPTIONAL_LOCKS: "0",
        GIT_AUTHOR_NAME: side, GIT_AUTHOR_EMAIL: "t@example.com", GIT_COMMITTER_NAME: side, GIT_COMMITTER_EMAIL: "t@example.com",
      },
    }).trim();
  }
  function commit(side: Side, repo: string, what: string): string {
    writeAt(dir(side, repo), `${what}.txt`, `${what}\n`);
    git(side, repo, "add", `${what}.txt`);
    git(side, repo, "commit", "-q", "-m", what);
    return git(side, repo, "rev-parse", "HEAD");
  }
  const branches = (side: Side, repo: string) => git(side, repo, "for-each-ref", "--format=%(refname:short) %(objectname)", "refs/heads").split("\n").sort();

  /** Waits until `side` has the commit `id` checked out and nothing changed. */
  const checkedOut = (side: Side, repo: string, id: string) =>
    waitFor(`${repo}: ${id.slice(0, 8)} on the ${side}`, async (seen) => {
      try {
        seen.value = existsSync(join(dir(side, repo), ".git", "index")) && [git(side, repo, "rev-parse", "HEAD"), git(side, repo, "status", "--porcelain")];
        return JSON.stringify(seen.value) === JSON.stringify([id, ""]) ? true : undefined;
      } catch (e) {
        seen.value = String(e);
        return undefined;
      }
    }, { timeoutMs: 90_000, intervalMs: 500 });

  /** Waits until both sides list exactly `want`; then nothing moves any more, and both repositories are whole. */
  async function both(repo: string, want: Record<string, string>): Promise<void> {
    const list = Object.entries(want).map(([b, id]) => `${b} ${id}`).sort();
    await waitFor(`${repo}: the same branches on both sides`, async (seen) => {
      seen.value = { want: list, laptop: branches("laptop", repo), machine: branches("machine", repo) };
      return SIDES.every((s) => JSON.stringify(branches(s, repo)) === JSON.stringify(list)) ? true : undefined;
    }, { timeoutMs: 90_000, intervalMs: 500 });
    await sleep(4000);
    for (const side of SIDES) {
      expect(branches(side, repo), side).toEqual(list);
      git(side, repo, "fsck", "--connectivity-only");
    }
  }
  const ofRepo = async (repo: string) => (await warnings(w)).filter((x) => x.code === "conflict_branch" && JSON.stringify(x.details).includes(`${repo}/`));

  async function newRepo(): Promise<string> {
    const repo = `git-${++n}`;
    writeAt(w.laptopRoot, `${repo}/readme.txt`, "hello\n");
    git("laptop", repo, "init", "-q", "-b", "main");
    git("laptop", repo, "add", "-A");
    await checkedOut("machine", repo, commit("laptop", repo, "base"));
    return repo;
  }

  /** Both are cut off while `edit` runs; then `first` comes back, its `moved` arrives, and then the other one. */
  async function apart(first: Side, moved: string, edit: () => void): Promise<void> {
    await laptopOffline(w);
    const runner = runnerProcess(w);
    runner.killGroup("SIGSTOP");
    const at = async () => (await entryAt(w, moved))?.contentId ?? null;
    const before = await at();
    const back: Record<Side, () => Promise<void>> = { laptop: () => laptopOnline(w), machine: async () => void runner.killGroup("SIGCONT") };
    try {
      edit();
      await back[first]();
      await waitFor(`${moved} moved on the hub`, async () => ((await at()) !== before ? true : undefined), { timeoutMs: 60_000, intervalMs: 250 });
    } finally {
      await back[first === "laptop" ? "machine" : "laptop"]();
      runner.killGroup("SIGCONT");
    }
  }

  async function told(repo: string, branch: string): Promise<void> {
    await waitFor(`the phone hears of ${branch}`, async (seen) => {
      seen.value = await ofRepo(repo);
      return (await ofRepo(repo)).some((x) => x.message.includes(branch)) ? true : undefined;
    }, { timeoutMs: 30_000, intervalMs: 500 });
    expect((await conflictList(w)).map((x) => x.path)).toContain(`${repo}/.git/refs/heads/${branch}`);
  }

  it("C6 setup: the machine runs", async () => {
    w = world(stack());
    await machineOnline(w);
  });

  it.each([["laptop", false], ["machine", true]] as const)("C6a: both commits stay, the %s comes back first (both ran git gc: %s)", async (first, pack) => {
    const repo = await newRepo();
    let mine = "", theirs = "";
    await apart(first, `${repo}/.git/refs/heads/main`, () => {
      mine = commit("laptop", repo, "mac");
      theirs = commit("machine", repo, "server");
      if (pack) for (const side of SIDES) git(side, repo, "gc", "-q");
    });
    const kept = `main-from-${MACHINE_NAME}-${theirs.slice(0, 8)}`; // the laptop is the git authority: no session ran here
    await both(repo, { main: mine, [kept]: theirs });
    await told(repo, kept);
    // It merges like any branch, on the machine. Once it is deleted, it is gone everywhere, and the warning with it.
    git("machine", repo, "add", "-A");
    git("machine", repo, "commit", "-q", "--allow-empty", "-m", "files");
    git("machine", repo, "merge", "-q", "-m", "both", kept);
    git("machine", repo, "branch", "-D", kept);
    await both(repo, { main: git("machine", repo, "rev-parse", "HEAD") });
    await waitFor("the warning goes with the branch", async () => ((await ofRepo(repo)).length === 0 ? true : undefined), { timeoutMs: 60_000, intervalMs: 500 });
  });

  it("C6b: a commit without a branch stays on a branch of its own", async () => {
    const repo = await newRepo();
    const base = git("laptop", repo, "rev-parse", "HEAD");
    let theirs = "";
    await apart("machine", `${repo}/.git/HEAD`, () => {
      git("laptop", repo, "checkout", "-q", "-b", "fix");
      git("machine", repo, "checkout", "-q", "--detach");
      theirs = commit("machine", repo, "server");
    });
    const kept = `detached-from-${MACHINE_NAME}-${theirs.slice(0, 8)}`;
    await both(repo, { main: base, fix: base, [kept]: theirs });
    await told(repo, kept);
  });

  it("C6c: ordinary moves keep nothing", async () => {
    const repo = await newRepo();
    let id = "";
    for (const [i, side] of (["machine", "laptop", "machine"] as const).entries()) {
      id = commit(side, repo, `turn-${i}`);
      if (i === 1) git(side, repo, "gc", "-q");
      await checkedOut(side === "laptop" ? "machine" : "laptop", repo, id);
    }
    await both(repo, { main: id });
    expect(await ofRepo(repo)).toEqual([]);
    expect((await conflictList(w)).filter((x) => x.path.startsWith(`${repo}/`))).toEqual([]);
  });
});
