// Chaos C6: two machines commit on one branch at once, with real git on both and the real hub (state.md §12.3, D-400): the
// laptop, and beside it the server or, without sessions of our own, a second computer (`other`, lib/files-world.ts).
// Both commits stay on a branch that `git branch` lists on both; ordinary work leaves none behind. And a repository in which
// somebody commits while it is deleted or gets another name on the other side stays whole (D-1133).
import { execFileSync } from "node:child_process";
import { existsSync, renameSync, rmSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { conflictList, entryAt, laptopOffline, laptopOnline, sides, warnings, writeAt, type World } from "./lib/files-world.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
type Side = "laptop" | "other";
const SIDES = ["laptop", "other"] as const;

describe.skipIf(gate.binaries === null)("chaos-git: two machines on one branch", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));
  let w: World;
  let n = 0;
  const dir = (side: Side, repo: string) => join(side === "laptop" ? w.laptopRoot : w.other.root, repo);

  function git(side: Side, repo: string, ...args: string[]): string {
    return execFileSync("git", args, {
      cwd: dir(side, repo),
      encoding: "utf8",
      stdio: ["ignore", "pipe", "pipe"],
      env: {
        PATH: process.env.PATH!, HOME: "/var/empty", GIT_CONFIG_GLOBAL: "/dev/null", GIT_CONFIG_SYSTEM: "/dev/null", GIT_EDITOR: "true", GIT_OPTIONAL_LOCKS: "0",
        GIT_CEILING_DIRECTORIES: dir(side, ""), // never the repository around the state folder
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
      seen.value = { want: list, laptop: branches("laptop", repo), other: branches("other", repo) };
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
    await checkedOut("other", repo, commit("laptop", repo, "base"));
    return repo;
  }

  /** Both are cut off while `edit` runs; then `first` comes back, its `moved` arrives, and then the other one. */
  async function apart(first: Side, moved: string, edit: () => void): Promise<void> {
    await laptopOffline(w);
    const other = w.other.process();
    other.killGroup("SIGSTOP");
    const at = async () => (await entryAt(w, moved))?.contentId ?? null;
    const before = await at();
    const back: Record<Side, () => Promise<void>> = { laptop: () => laptopOnline(w), other: async () => void other.killGroup("SIGCONT") };
    try {
      edit();
      await back[first]();
      await waitFor(`${moved} moved on the hub`, async () => ((await at()) !== before ? true : undefined), { timeoutMs: 60_000, intervalMs: 250 });
    } finally {
      await back[first === "laptop" ? "other" : "laptop"]();
      other.killGroup("SIGCONT");
    }
  }

  async function told(repo: string, branch: string): Promise<void> {
    await waitFor(`the phone hears of ${branch}`, async (seen) => {
      seen.value = await ofRepo(repo);
      return (await ofRepo(repo)).some((x) => x.message.includes(branch)) ? true : undefined;
    }, { timeoutMs: 30_000, intervalMs: 500 });
    expect((await conflictList(w)).map((x) => x.path)).toContain(`${repo}/.git/refs/heads/${branch}`);
  }

  it("C6 setup: the other side runs", async () => {
    w = await sides(stack());
  });

  it.each([["laptop", false], ["other", true]] as const)("C6a: both commits stay, the %s comes back first (both ran git gc: %s)", async (first, pack) => {
    const repo = await newRepo();
    let mine = "", theirs = "";
    await apart(first, `${repo}/.git/refs/heads/main`, () => {
      mine = commit("laptop", repo, "mac");
      theirs = commit("other", repo, "other");
      if (pack) for (const side of SIDES) git(side, repo, "gc", "-q");
    });
    const kept = `main-from-${w.other.name}-${theirs.slice(0, 8)}`; // the laptop is the git authority: no session ran here
    await both(repo, { main: mine, [kept]: theirs });
    await told(repo, kept);
    // It merges like any branch, on the other side. Once it is deleted, it is gone everywhere, and the warning with it.
    git("other", repo, "add", "-A");
    git("other", repo, "commit", "-q", "--allow-empty", "-m", "files");
    git("other", repo, "merge", "-q", "-m", "both", kept);
    git("other", repo, "branch", "-D", kept);
    await both(repo, { main: git("other", repo, "rev-parse", "HEAD") });
    await waitFor("the warning goes with the branch", async () => ((await ofRepo(repo)).length === 0 ? true : undefined), { timeoutMs: 60_000, intervalMs: 500 });
  });

  it("C6b: a commit without a branch stays on a branch of its own", async () => {
    const repo = await newRepo();
    const base = git("laptop", repo, "rev-parse", "HEAD");
    let theirs = "";
    await apart("other", `${repo}/.git/HEAD`, () => {
      git("laptop", repo, "checkout", "-q", "-b", "fix");
      git("other", repo, "checkout", "-q", "--detach");
      theirs = commit("other", repo, "other");
    });
    const kept = `detached-from-${w.other.name}-${theirs.slice(0, 8)}`;
    await both(repo, { main: base, fix: base, [kept]: theirs });
    await told(repo, kept);
  });

  it("C6c: ordinary moves keep nothing", async () => {
    const repo = await newRepo();
    let id = "";
    for (const [i, side] of (["other", "laptop", "other"] as const).entries()) {
      id = commit(side, repo, `turn-${i}`);
      if (i === 1) git(side, repo, "gc", "-q");
      await checkedOut(side === "laptop" ? "other" : "laptop", repo, id);
    }
    await both(repo, { main: id });
    expect(await ofRepo(repo)).toEqual([]);
    expect((await conflictList(w)).filter((x) => x.path.startsWith(`${repo}/`))).toEqual([]);
  });

  /** Waits until both sides have a repository there that git reads to its end, with exactly these commits on main, newest first. */
  const whole = (repo: string, ids: string[]) =>
    waitFor(`${repo}: a whole repository on both sides`, async (seen) => {
      try {
        seen.value = SIDES.map((side) => (git(side, repo, "fsck", "--no-dangling"), git(side, repo, "rev-list", "main").split("\n")));
        return JSON.stringify(seen.value) === JSON.stringify([ids, ids]) ? true : undefined;
      } catch (e) {
        seen.value = String(e);
        return undefined;
      }
    }, { timeoutMs: 90_000, intervalMs: 500 });
  /** Waits until the hub calls both sides in sync: nothing is on its way, and nothing waits. */
  const atRest = (repo: string) =>
    waitFor(`${repo}: both sides are in sync`, async (seen) => {
      const devices = await w.phone.devices();
      const now = [w.laptopId, w.other.deviceId].map((id) => devices.find((d) => d.deviceId === id)?.fileSync);
      seen.value = now;
      return now.every((x) => x?.state === "in_sync") ? true : undefined;
    }, { timeoutMs: 90_000, intervalMs: 500 });

  it.each(["gets another name", "is deleted"] as const)("C6d: a project %s there while you commit in it here: the commit stays, in a whole repository", async (how) => {
    for (const ms of [500, 2000]) {
      const repo = await newRepo();
      const base = git("laptop", repo, "rev-parse", "HEAD");
      if (how === "is deleted") rmSync(dir("other", repo), { recursive: true });
      else renameSync(dir("other", repo), dir("other", `${repo}-new`));
      await sleep(ms);
      let mine = "";
      try {
        mine = commit("laptop", repo, "mine");
      } catch (e) {
        if (ms === 500 || existsSync(join(dir("laptop", repo), ".git", "HEAD"))) throw e; // else it was gone here before the commit
      }
      for (const look of ["once it is there", "once nothing moves"]) {
        if (mine !== "") await whole(repo, [mine, base]);
        if (how === "gets another name") await whole(`${repo}-new`, [base]);
        await atRest(repo);
        if (mine === "") for (const side of SIDES) expect(existsSync(join(dir(side, repo), ".git", "index")), `${side}, ${look}: a part of it`).toBe(false);
      }
    }
  });
});
