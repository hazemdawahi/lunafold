// A project with a git submodule, from end to end (contracts/state.md §12): two computers and a server, the real hub under wrangler
// dev, the real programs and the real git. Work that no commit has is the same on all three, also inside a linked worktree. Two
// people who commit in the submodule at the same moment both keep their commit, and what the project around it points at is there. A
// command on the server reads the edit that was saved a moment before.
//
// What is played: the three machines are three folders of this one, each with a home and a program of its own, and the server is its
// program without Docker. The submodule comes from a bare repository on this disk, where a person has one at GitHub: so nothing here
// says that a fetch or a push works on another machine. Its rules in every order are in app/internal/sync/git_submodule_sync_test.go.
import { execFile } from "node:child_process";
import { existsSync, mkdirSync, readdirSync, readFileSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join, sep } from "node:path";
import { promisify } from "node:util";
import { beforeAll, describe, expect, it } from "vitest";
import { type Laptop, runOnce } from "../src/instances.ts";
import { harnessEnv } from "../src/paths.ts";
import { CONFLICT_COPY, sha256 } from "../src/scenario.ts";
import { serverIsUp } from "../src/server-holds.ts";
import { MACHINE_NAME, startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const run = promisify(execFile);
const SYNC_MS = 90_000;
/** So long nothing may change any more before three machines count as the same. */
const QUIET_MS = 4_000;
const LONG_MS = 10 * 60_000;
const SUB = "vendor/lib";
/** git can write a path into a worktree that is right on each computer: from 2.48 on. An older one leaves that test out, by name. */
const RELATIVE = await run("git", ["--version"]).then(({ stdout }) => {
  const [major = 0, minor = 0] = (/(\d+)\.(\d+)/.exec(stdout) ?? []).slice(1).map(Number);
  return major > 2 || (major === 2 && minor >= 48);
});

if (gate.binaries === null) it.skip(`a submodule waits for: ${gate.missing.join("; ")}`, () => {});

/** One machine of the three: its linked folder. */
interface Place {
  name: string;
  root: string;
}

describe.skipIf(gate.binaries === null)("a submodule on two computers and a server", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, laptopRoom: true }));
  let laptop: Laptop;
  let mac: Place;
  let pc: Place;
  let all: Place[];
  /** The bare repository that the submodule comes from. */
  let origin: string;

  /** git as a person types it in `dir`. Never execFileSync: this process has to see the hub close a connection. */
  const git = async (p: Place, dir: string, ...args: string[]): Promise<string> => {
    const { stdout } = await run("git", args, {
      cwd: join(p.root, dir),
      encoding: "utf8",
      maxBuffer: 1 << 26,
      env: {
        PATH: process.env.PATH ?? "", HOME: "/var/empty", GIT_CONFIG_GLOBAL: "/dev/null", GIT_CONFIG_SYSTEM: "/dev/null", GIT_EDITOR: "true",
        GIT_OPTIONAL_LOCKS: "0", // a look writes nothing
        GIT_CEILING_DIRECTORIES: p.root, // never the repository around the state folder
        GIT_ALLOW_PROTOCOL: "file",
        GIT_AUTHOR_NAME: p.name, GIT_AUTHOR_EMAIL: "t@example.com", GIT_COMMITTER_NAME: p.name, GIT_COMMITTER_EMAIL: "t@example.com",
      },
    });
    return stdout.trimEnd();
  };
  const write = (p: Place, path: string, text: string): void => {
    mkdirSync(dirname(join(p.root, path)), { recursive: true });
    writeFileSync(join(p.root, path), text);
  };
  const commit = async (p: Place, dir: string, file: string): Promise<string> => {
    write(p, `${dir}/${file}`, `${file} of ${p.name}\n`);
    await git(p, dir, "add", file);
    await git(p, dir, "commit", "-q", "-m", `${file} of ${p.name}`);
    return git(p, dir, "rev-parse", "HEAD");
  };

  /** What each computer makes at the same moment, with a commit in the submodule. Where one had the other's commit already, nothing had to be kept beside a branch: then once more, with other files. */
  async function atOnce<T extends { file: string; inside: string }>(dir: string, make: (p: Place, file: string) => Promise<T>): Promise<T[]> {
    for (let round = 1; ; round++) {
      const made = await Promise.all([mac, pc].map((p) => make(p, `by-${p.name}-${round}.txt`)));
      const [one, other] = await Promise.all([mac, pc].map((p, i) => git(p, `${dir}/${SUB}`, "rev-parse", `${made[i]!.inside}^`)));
      if (one === other) return made;
      expect(round, "rounds in which one computer already had the commit of the other").toBeLessThan(5);
      await same(dir);
    }
  }

  /** Every file of a folder with its bytes, without what git keeps for itself. */
  const files = (p: Place, dir: string): Record<string, string> =>
    Object.fromEntries(
      readdirSync(join(p.root, dir), { recursive: true, withFileTypes: true })
        .filter((e) => e.isFile() && !e.name.startsWith(".lunafold-tmp"))
        .map((e) => join(e.parentPath, e.name))
        .filter((at) => !at.includes(`${sep}.git${sep}`))
        .map((at): [string, string] => [at.slice(join(p.root, dir).length + 1), sha256(readFileSync(at))])
        .sort(([x], [y]) => (x < y ? -1 : 1)),
    );
  /** What a person sees of a repository and of its submodule on one machine. */
  const look = async (p: Place, dir: string, submodule: boolean) => ({
    files: files(p, dir),
    git: await Promise.all(
      (submodule ? [dir, `${dir}/${SUB}`] : [dir]).map(async (at) => [
        await git(p, at, "status", "--porcelain=v2", "--branch", "--untracked-files=all"),
        await git(p, at, "for-each-ref", "--format=%(refname) %(objectname)"),
      ]),
    ),
    points: await git(p, dir, "submodule", "status"),
  });
  /** Waits until all three machines say the same as the first computer and nothing moves; then every repository is whole. */
  async function same(dir: string, submodule = true): Promise<Awaited<ReturnType<typeof look>>> {
    let [last, since] = ["", Date.now()];
    const seenLast = await waitFor(`${dir} is the same on all three`, async (seen) => {
      const now = await Promise.all(all.map((p) => look(p, dir, submodule).catch((e: Error) => `${p.name}: ${e.message}`)));
      seen.value = now;
      const [first] = now;
      const text = JSON.stringify(first);
      if (typeof first === "string" || first === undefined || now.some((x) => JSON.stringify(x) !== text)) last = "";
      else if (text !== last) [last, since] = [text, Date.now()];
      else if (Date.now() - since > QUIET_MS) return first;
      return undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 500 });
    for (const p of all) {
      for (const at of submodule ? [dir, `${dir}/${SUB}`] : [dir]) expect(await git(p, at, "fsck", "--full", "--strict", "--no-dangling"), `git fsck on ${p.name} in ${at}`).toBe("");
    }
    expect(Object.keys(seenLast.files).filter((f) => CONFLICT_COPY.test(f)), "no second copy of a file").toEqual([]);
    return seenLast;
  }
  /** Each commit has a branch or the HEAD on every machine, and not only a line in a log. */
  async function kept(dir: string, ids: string[]): Promise<void> {
    for (const p of all) {
      for (const id of ids) {
        const names = await git(p, dir, "for-each-ref", "--contains", id, "--format=%(refname)", "refs/heads");
        const head = await git(p, dir, "merge-base", "--is-ancestor", id, "HEAD").then(() => true, () => false);
        expect(names !== "" || head, `on ${p.name} something leads to ${id.slice(0, 8)} in ${dir}`).toBe(true);
      }
    }
  }

  /** A project with the submodule on its branch, made beside the linked folder on the first computer, on all three. */
  async function project(name: string): Promise<string> {
    const away: Place = { name: mac.name, root: join(laptop.home, "fresh") };
    write(away, `${name}/readme.md`, "the project\n");
    await git(away, name, "init", "-q", "-b", "main");
    await git(away, name, "submodule", "add", "-q", origin, SUB);
    await git(away, name, "add", "-A");
    await git(away, name, "commit", "-q", "-m", "with a submodule");
    renameSync(join(away.root, name), join(mac.root, name));
    await same(name);
    return name;
  }
  /** Work that no commit has, in the submodule at `sub`: an edit, one that is staged, a new file, and one that is gone. */
  async function works(p: Place, sub: string, word: string): Promise<void> {
    write(p, `${sub}/greet.txt`, `${word}: edited\n`);
    write(p, `${sub}/src/one.txt`, `${word}: staged\n`);
    await git(p, sub, "add", "src/one.txt");
    write(p, `${sub}/notes/new ä.txt`, `${word}: nobody added this\n`);
    rmSync(join(p.root, sub, "src", "two.txt"), { force: true });
  }
  const WORK = [/^1 \.M .* greet\.txt$/m, /^1 M\. .* src\/one\.txt$/m, /^1 \.D .* src\/two\.txt$/m, /^\? .*notes\/new/m];
  /** The owner types a command for the server in `dir`; what it printed there. */
  async function there(dir: string, ...command: string[]): Promise<string> {
    const { code, stdout, stderr } = await runOnce(laptop.o.binaries.lunafold, ["run", MACHINE_NAME, "--", ...command], laptop.env(), "", join(laptop.spacePath, dir), LONG_MS / 2);
    expect(code, `${stdout}${stderr}`).toBe(0);
    return stdout;
  }

  beforeAll(async () => {
    const s = stack();
    laptop = s.laptop!;
    mac = { name: "Mac", root: laptop.spacePath };
    pc = { name: "PC", root: (await s.addLaptop("My-PC")).spacePath };
    all = [mac, pc, { name: "server", root: s.runner!.spaceRoot(s.space.davName) }];
    await serverIsUp(s);
    const from: Place = { name: "a maker", root: join(s.runDir, "origin") };
    for (const [path, text] of [["greet.txt", "hello\n"], ["src/one.txt", "one\n"], ["src/two.txt", "two\n"]] as const) write(from, `lib/${path}`, text);
    await git(from, "lib", "init", "-q", "-b", "main");
    await git(from, "lib", "add", "-A");
    await git(from, "lib", "commit", "-q", "-m", "the library");
    await git(from, "", "clone", "-q", "--bare", "lib", "lib.git");
    origin = join(from.root, "lib.git");
  }, LONG_MS);

  it("work in it that no commit has is the same on all three, both ways, and git says the same", async () => {
    const app = await project("app");
    await works(mac, `${app}/${SUB}`, "Mac");
    const first = await same(app);
    for (const line of WORK) expect(first.git[1]![0], "the submodule").toMatch(line);
    expect(first.git[0]![0], "the project around it").toMatch(/^1 \.M S\.MU .* vendor\/lib$/m);

    write(pc, `${app}/${SUB}/greet.txt`, "PC: edited after the Mac\n");
    write(pc, `${app}/${SUB}/from-the-pc.txt`, "PC: new\n");
    await waitFor("the PC's edit is on the Mac", () => (existsSync(join(mac.root, app, SUB, "from-the-pc.txt")) ? true : undefined), { timeoutMs: SYNC_MS });
    const then = await same(app);
    expect([then.files[join(SUB, "greet.txt")], then.files[join(SUB, "from-the-pc.txt")]]).toEqual([sha256("PC: edited after the Mac\n"), sha256("PC: new\n")]);
    expect(then.files[join(SUB, "notes", "new ä.txt")], "and the Mac's new file is still there").toBe(sha256("Mac: nobody added this\n"));
  }, LONG_MS);

  it("two commits at once in it, and in the project around it: both are on all three, and every pointer leads to a commit", async () => {
    const shop = await project("shop");
    const sub = `${shop}/${SUB}`;
    const made = await atOnce(shop, async (p, file) => {
      const inside = await commit(p, sub, file);
      await git(p, shop, "add", SUB);
      await git(p, shop, "commit", "-q", "-m", `${p.name} takes the newest library`);
      return { file, inside, around: await git(p, shop, "rev-parse", "HEAD") };
    });
    // Both go up before anybody looks: the same on three machines could be the moment before.
    await waitFor("both commits are on every machine", async () => {
      const found = await Promise.all(all.flatMap((p) => made.flatMap((m) => [git(p, sub, "cat-file", "-e", m.inside), git(p, shop, "cat-file", "-e", m.around)])).map((x) => x.then(() => true, () => false)));
      return found.every(Boolean) ? true : undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 500 });
    const now = await same(shop);
    await kept(sub, made.map((m) => m.inside));
    await kept(shop, made.map((m) => m.around));
    for (const [i, { file }] of made.entries()) expect(now.files[join(SUB, file)], "the file of each commit is on the disk").toBe(sha256(`${file} of ${[mac, pc][i]!.name}\n`));
    for (const p of all) {
      for (const { inside, around } of made) expect(await git(p, shop, "rev-parse", `${around}:${SUB}`), `where the commit of the project points, on ${p.name}`).toBe(inside);
    }

    // The person brings both together on the Mac, as git asks for it: first what one of them has already goes out of the way.
    const head = await git(mac, sub, "rev-parse", "HEAD");
    const others = made.map((m) => m.inside).filter((id) => id !== head);
    for (const id of others) {
      for (const file of (await git(mac, sub, "ls-files", "--others")).split("\n").filter((f) => f.startsWith("by-"))) rmSync(join(mac.root, sub, file));
      await git(mac, sub, "merge", "-q", "-m", "both", id);
    }
    const both = await git(mac, sub, "rev-parse", "HEAD");
    await git(mac, shop, "add", SUB);
    await git(mac, shop, "commit", "-q", "-m", "the library with both");
    await waitFor("the pointer moved on every machine", async (seen) => {
      seen.value = await Promise.all(all.map((p) => git(p, shop, "rev-parse", `HEAD:${SUB}`).catch(String)));
      return (seen.value as string[]).every((id) => id === both) ? true : undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 500 });
    const after = await same(shop);
    expect(after.points, "the submodule stands where the project says").toMatch(new RegExp(`^ ${both} ${SUB}`));
    expect(after.git.map(([status]) => status!.split("\n").filter((l) => !l.startsWith("#"))), "and nothing is left to do").toEqual([[], []]);
  }, LONG_MS);

  it("a command on the server reads the edit that was saved a moment before, from the project and from the submodule", async () => {
    const api = await project("api");
    for (const [i, [dir, path]] of ([[api, `${SUB}/greet.txt`], [`${api}/${SUB}`, "greet.txt"], [api, `${SUB}/greet.txt`]] as const).entries()) {
      write(mac, `${api}/${SUB}/greet.txt`, `edit ${i} of this moment\n`);
      expect(await there(dir, "cat", path)).toContain(`edit ${i} of this moment`);
    }
    write(mac, `${api}/${SUB}/just-made.txt`, "new\n");
    expect(await there(`${api}/${SUB}`, "git", "status", "--porcelain")).toMatch(/ M greet\.txt\n[^]*\?\? just-made\.txt/);
  }, LONG_MS);

  it.skipIf(!RELATIVE)("inside a linked worktree it is the same: work without a commit, two commits at once, and a command (git 2.48 or later)", async () => {
    const site = await project("site");
    const tree = "site-side";
    const sub = `${tree}/${SUB}`;
    await git(mac, site, "worktree", "add", "-q", "--relative-paths", "-b", "side", `../${tree}`);
    await git(mac, tree, "submodule", "update", "-q", "--init");
    await git(mac, sub, "checkout", "-q", "main");
    expect(readFileSync(join(mac.root, tree, ".git"), "utf8"), "a path that is right on each machine").toMatch(/^gitdir: \.\.\/site\//);
    await works(mac, sub, "side");
    const first = await same(tree);
    for (const line of WORK) expect(first.git[1]![0]).toMatch(line);
    expect((await look(mac, site, true)).git[1]![0], "the submodule of the project itself has none of it").not.toMatch(/^[12?]/m);

    write(mac, `${sub}/greet.txt`, "the worktree's newest edit\n");
    expect(await there(tree, "cat", `${SUB}/greet.txt`)).toContain("the worktree's newest edit");

    const ids = (await atOnce(tree, async (p, file) => ({ file, inside: await commit(p, sub, file) }))).map((m) => m.inside);
    await waitFor("both commits are on every machine", async () => {
      const found = await Promise.all(all.flatMap((p) => ids.map((id) => git(p, sub, "cat-file", "-e", id).then(() => true, () => false))));
      return found.every(Boolean) ? true : undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 500 });
    const now = await same(tree);
    await kept(sub, ids);
    expect(now.files[join(SUB, "greet.txt")], "the edit without a commit outlives both").toBe(sha256("the worktree's newest edit\n"));
    await same(site);
  }, LONG_MS);

  // git writes the whole path of the first computer into such a worktree. Where the linked folder has another path, git cannot work in
  // it (state.md §12.1 item 3): its files are there all the same, and Lunafold says it.
  it("a worktree with a path that only one computer has: every file of its submodule is on all three, and it is told", async () => {
    const blog = await project("blog");
    const tree = "blog-side";
    const sub = `${tree}/${SUB}`;
    await git(mac, blog, "worktree", "add", "-q", "-b", "side", `../${tree}`);
    expect(readFileSync(join(mac.root, tree, ".git"), "utf8")).toContain(mac.root);
    await git(mac, tree, "submodule", "update", "-q", "--init");
    await works(mac, sub, "far");
    write(pc, `${tree}/readme.md`, "the PC writes there too\n");
    await waitFor("the files are the same", (seen) => {
      const now = all.map((p) => (existsSync(join(p.root, tree)) ? Object.entries(files(p, tree)).filter(([path]) => !/(^|[\\/])\.git$/.test(path)) : []));
      seen.value = now;
      return now[0]!.length > 0 && now.every((x) => JSON.stringify(x) === JSON.stringify(now[0])) && now[0]!.some(([path, sum]) => path === "readme.md" && sum === sha256("the PC writes there too\n")) ? true : undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 500 });
    expect(files(pc, tree)[join(SUB, "notes", "new ä.txt")]).toBe(sha256("far: nobody added this\n"));
    await waitFor("the PC says why git does not work there", async (seen) => {
      const { warnings } = await stack().phone.status();
      seen.value = warnings;
      return JSON.stringify(warnings).includes("gitdir_outside_space") ? true : undefined;
    }, { timeoutMs: SYNC_MS });
    const id = await commit(mac, sub, "far.txt");
    await same(blog);
    expect(await git(mac, sub, "rev-parse", "HEAD"), "and nobody takes the first computer's own commit away").toBe(id);
    expect(await git(mac, sub, "fsck", "--full", "--strict", "--no-dangling")).toBe("");
  }, LONG_MS);

  it("a submodule that is taken out is gone on all three, and the project around it is whole", async () => {
    const old = await project("old");
    await git(mac, old, "submodule", "deinit", "-q", "-f", SUB);
    await git(mac, old, "rm", "-q", "-f", SUB);
    rmSync(join(mac.root, old, ".git", "modules", "vendor"), { recursive: true });
    await git(mac, old, "commit", "-q", "-m", "without the library");
    const id = await git(mac, old, "rev-parse", "HEAD");
    await waitFor("the commit and the folders are gone everywhere", async (seen) => {
      seen.value = await Promise.all(all.map(async (p) => [await git(p, old, "rev-parse", "HEAD").catch(String), existsSync(join(p.root, old, SUB)), existsSync(join(p.root, old, ".git", "modules", SUB))]));
      return JSON.stringify(seen.value) === JSON.stringify(all.map(() => [id, false, false])) ? true : undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 500 });
    const now = await same(old, false);
    expect(now.points).toBe("");
    expect(now.git[0]![0]!.split("\n").filter((l) => !l.startsWith("#"))).toEqual([]);
    expect(now.files["readme.md"]).toBe(sha256("the project\n"));
    // And one with the same name can come back.
    await git(mac, old, "submodule", "add", "-q", origin, SUB);
    await git(mac, old, "commit", "-q", "-m", "with it again");
    expect((await same(old)).points).toMatch(/^ [0-9a-f]{40} vendor\/lib/);
  }, LONG_MS);
});
