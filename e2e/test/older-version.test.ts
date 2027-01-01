// An older version of a file, a deleted file and a deleted repository come back with one command (files-api.md §8.11), through
// the real hub and two daemons: written on one computer, overwritten and deleted on the other, brought back on the first, and
// the same on both at the end.
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import type { Laptop } from "../src/instances.ts";
import { harnessEnv } from "../src/paths.ts";
import { step } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 90_000;

if (gate.binaries === null) it.skip(`an older version waits for: ${gate.missing.join("; ")}`, () => {});

interface Versions {
  versions: { version: number; device: string; size: number; deleted: boolean; current: boolean }[];
}

/** What a computer has at a path of the workspace; null: nothing. */
const read = (on: Laptop, path: string): string | null => (existsSync(join(on.spacePath, path)) ? readFileSync(join(on.spacePath, path), "utf8") : null);

const has = (what: string, on: Laptop, want: Record<string, string | null>) =>
  waitFor(what, (seen) => {
    const got = Object.fromEntries(Object.keys(want).map((p) => [p, read(on, p)]));
    seen.value = got;
    return JSON.stringify(got) === JSON.stringify(want) ? true : undefined;
  }, { timeoutMs: SYNC_MS });

/** Git in the project `site` of a computer. */
const git = (on: Laptop, ...args: string[]): string =>
  execFileSync("git", ["--no-optional-locks", "-c", "user.name=e2e", "-c", "user.email=e2e@example.invalid", "-c", "maintenance.auto=false", "-c", "gc.auto=0", ...args], {
    cwd: join(on.spacePath, "site"),
    encoding: "utf8",
    env: { PATH: process.env.PATH ?? "/usr/bin:/bin", HOME: on.home, GIT_CONFIG_NOSYSTEM: "1" },
  });

/** All that syncs of `site`: a hook of git never does. */
const tree = (on: Laptop): string[] => readdirSync(join(on.spacePath, "site"), { recursive: true }).map(String).filter((p) => !p.includes(join(".git", "hooks"))).sort();

describe.skipIf(gate.binaries === null)("an older version comes back on a computer", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, sessions: "off" }));

  it("with one command, and it is the same on both", async () => {
    const s = stack();
    const first = s.laptop;
    if (first === null) throw new Error("the stack has no computer");
    const second = await s.addLaptop("e2e-desktop");
    const one = "shop/plan.md";
    const versions = async (): Promise<Versions["versions"]> => (JSON.parse(await first.cliOk("history", join(first.spacePath, one), "--json")) as Versions).versions;

    await step("written on one computer, overwritten on the other", "state.md §4", async () => {
      mkdirSync(join(first.spacePath, "shop"));
      writeFileSync(join(first.spacePath, one), "the first plan\n");
      await has("the second computer has it", second, { [one]: "the first plan\n" });
      writeFileSync(join(second.spacePath, one), "another plan, a longer one\n");
      await has("the first computer has the new text", first, { [one]: "another plan, a longer one\n" });
    });

    await step("the older version comes back, and the newer one stays in the history", "D-1400, D-1401", async () => {
      const list = await versions();
      expect(list.map((v) => v.current)).toEqual([true, false]);
      expect(list[1]!.device).not.toBe(list[0]!.device);
      await first.cliOk("restore", join(first.spacePath, one), String(list[1]!.version));
      await has("both computers have the first text", second, { [one]: "the first plan\n" });
      expect(read(first, one)).toBe("the first plan\n");
      const now = await versions();
      expect(now.map((v) => v.size)).toEqual([15, 27, 15]);
      expect(now[0]!.device, "it is a change of the computer that asked").toBe(list[1]!.device);
      for (const on of [first, second]) expect(readdirSync(join(on.spacePath, "shop"))).toEqual(["plan.md"]);
    });

    await step("deleted on the other computer, it comes back without a version", "files-api.md §8.11", async () => {
      rmSync(join(second.spacePath, one));
      await has("it is gone on the first computer", first, { [one]: null });
      await first.cliOk("restore", join(first.spacePath, one));
      await has("it is back on the second", second, { [one]: "the first plan\n" });
    });

    await step("a deleted repository comes back whole", "D-1402", async () => {
      const site = join(first.spacePath, "site");
      mkdirSync(join(site, "css"), { recursive: true });
      writeFileSync(join(site, "index.html"), "<h1>hi</h1>\n");
      writeFileSync(join(site, "css", "page.css"), "h1 {}\n");
      git(first, "init", "-q", "-b", "main");
      git(first, "add", ".");
      git(first, "commit", "-q", "-m", "the first page");
      writeFileSync(join(site, "draft.txt"), "not committed\n");
      const head = git(first, "rev-parse", "HEAD");
      const whole = { "site/index.html": "<h1>hi</h1>\n", "site/css/page.css": "h1 {}\n", "site/draft.txt": "not committed\n", "site/.git/refs/heads/main": head };
      await has("the second computer has the repository", second, whole);
      const all = tree(first);
      const same = (what: string, on: Laptop) => waitFor(what, (seen) => {
        seen.value = existsSync(join(on.spacePath, "site")) ? tree(on) : null;
        return JSON.stringify(seen.value) === JSON.stringify(all) ? true : undefined;
      }, { timeoutMs: SYNC_MS });
      await same("and each file of git", second); // else it is deleted in the middle of its first copy
      await second.cliOk("sync", "flush");
      rmSync(join(second.spacePath, "site"), { recursive: true });
      const none = { "site/index.html": null, "site/css/page.css": null, "site/draft.txt": null, "site/.git/HEAD": null };
      await has("the repository is gone on the first computer, but for its hooks, which never sync", first, none);
      const asked = await first.cli("restore", site);
      expect(asked.code, asked.stderr).toBe(1);
      expect(asked.stderr).toContain("--yes");
      await has("nothing came without a yes", first, none);
      await first.cliOk("restore", site, "--yes");
      await has("the repository is back on the second computer", second, whole);
      for (const on of [first, second]) {
        await same("it has all files", on);
        expect(git(on, "status", "--porcelain")).toBe("?? draft.txt\n");
        expect(git(on, "log", "--format=%s")).toBe("the first page\n");
        git(on, "fsck", "--strict");
        expect(readdirSync(on.spacePath).filter((n) => n.startsWith(".lunafold-tmp-"))).toEqual([]);
      }
    });
  });
});
