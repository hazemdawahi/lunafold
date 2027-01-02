// The storm's question whether all sides are equal (stress/lib/files.ts), with real git and a hub that only lists. A branch
// that git packed on a computer has no file there any more (state.md §12.3): it is there as long as git names the commit
// that the hub has, and a branch that is gone or at another commit still makes the sides differ.
import { execFileSync } from "node:child_process";
import { cpSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, expect, it } from "vitest";
import type { Entry, Phone } from "../../src/phone.ts";
import { localTree } from "../../src/scenario.ts";
import { equalSides, idOf } from "../../stress/lib/files.ts";

const KEPT = Array.from({ length: 16 }, (_, i) => `main-from-desktop-${i + 10}`);
let dir = "";
const side = (name: string) => join(dir, name);
const git = (name: string, ...args: string[]): string =>
  execFileSync("git", args, {
    cwd: join(side(name), "proj"),
    encoding: "utf8",
    env: {
      PATH: process.env.PATH!, HOME: "/var/empty", GIT_CONFIG_GLOBAL: "/dev/null", GIT_CONFIG_SYSTEM: "/dev/null",
      GIT_AUTHOR_NAME: "e2e", GIT_AUTHOR_EMAIL: "t@example.com", GIT_COMMITTER_NAME: "e2e", GIT_COMMITTER_EMAIL: "t@example.com",
    },
  }).trim();
/** What a sync does with a packed-refs: it travels as it is, and no branch's file goes away for it. */
const travels = (from: string) => ["laptop", "desktop", "hub"].filter((to) => to !== from).forEach((to) => cpSync(join(side(from), "proj/.git/packed-refs"), join(side(to), "proj/.git/packed-refs")));

async function differs(): Promise<string> {
  const hub = new Map<string, Entry>();
  for (const path of localTree(side("hub")).keys()) hub.set(path, { path, kind: "file", contentId: await idOf(readFileSync(join(side("hub"), path))) } as Entry);
  const phone = { tree: () => Promise.resolve(hub) } as unknown as Phone;
  return (await equalSides(phone, "ns", { name: "laptop", root: side("laptop") }, { name: "desktop", root: side("desktop") }, -1)).differs;
}

beforeEach(async () => {
  dir = mkdtempSync(join(tmpdir(), "lunafold-e2e-equal-"));
  // Without the sample hooks: the hub has none.
  execFileSync("git", ["init", "-q", "--template=", "-b", "main", join(side("laptop"), "proj")]);
  git("laptop", "config", "maintenance.auto", "false"); // git packs when this test says so
  git("laptop", "config", "core.logAllRefUpdates", "false"); // a deleted branch takes its log along, and this is about its ref
  git("laptop", "commit", "-q", "--allow-empty", "-m", "one");
  for (const branch of KEPT) git("laptop", "branch", branch);
  for (const to of ["desktop", "hub"]) cpSync(side("laptop"), side(to), { recursive: true });
  expect(await differs()).toBe("");
});
afterEach(() => rmSync(dir, { recursive: true, force: true }));

it("takes a branch that git packed on one computer or on both for one that is there", async () => {
  git("laptop", "pack-refs", "--all");
  travels("laptop");
  expect(localTree(side("laptop")).has(`proj/.git/refs/heads/${KEPT[0]}`)).toBe(false);
  expect(await differs()).toBe("");
  git("desktop", "pack-refs", "--all");
  travels("desktop");
  expect(await differs()).toBe("");
});

it("misses a branch that is gone, packed or not, and says how many there are", async () => {
  git("laptop", "pack-refs", "--all");
  git("laptop", "branch", "-D", KEPT[0]!);
  travels("laptop");
  const heads = "proj/.git/refs/heads";
  expect(JSON.parse(await differs())).toMatchObject({ hubNotlaptop: [`${heads}/${KEPT[0]}`], hubNotdesktop: [] });
  rmSync(join(side("laptop"), "proj/.git/packed-refs"));
  const first = ["proj/.git/packed-refs", `${heads}/main`, `${heads}/${KEPT[0]}`, `${heads}/${KEPT[1]}`];
  expect(JSON.parse(await differs())).toMatchObject({ hubNotlaptop: [...first, "and 14 more"], hubNotdesktop: [] });
});

it("misses a branch that git packed at another commit than the hub's", async () => {
  git("laptop", "branch", "-f", KEPT[0]!, git("laptop", "commit-tree", "-m", "two", "main^{tree}"));
  git("laptop", "pack-refs", "--all");
  travels("laptop");
  expect(JSON.parse(await differs())).toMatchObject({ hubNotlaptop: [`proj/.git/refs/heads/${KEPT[0]}`], hubNotdesktop: [] });
});
