// The launch as one run on a Windows PC: a file that is in no commit, on MacBook Air, on the PC and on a Linux server; an agent runs
// the tests on the server; a training starts on the PC, the laptop is closed, and the results are in its folder when it is open
// again; and the same without an agent and without git. Then what only a PC makes hard: names that Windows cannot hold, two
// spellings of a name, line ends, paths of more than 260 letters, a file that a program has open, and a PC that sleeps in the middle.
//
// All three have the whole folder. The hub, the PC and the first computer are this Windows machine, and the server is a Linux of its
// own in WSL2 with the server's image (linux-server.ts). GitHub's machine runs it (.github/workflows/launch-windows.yml). On a Mac or
// on Linux, with LUNAFOLD_E2E_SERVER_IMAGE, the PC is one more computer in a folder of the run: that proves the scenes, and nothing
// about Windows.
import { execFileSync } from "node:child_process";
import { createHash, randomBytes } from "node:crypto";
import { closeSync, cpSync, existsSync, mkdirSync, openSync, readdirSync, readFileSync, renameSync, writeFileSync, writeSync } from "node:fs";
import { dirname, join } from "node:path";
import { afterAll, describe, expect, it } from "vitest";
import { runOnce, type Laptop } from "../src/instances.ts";
import { McpClient } from "../src/mcp-client.ts";
import { E2E_ROOT, harnessEnv, WINDOWS } from "../src/paths.ts";
import { packedRelease } from "../src/release.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";
import { LinuxServer, NO_SERVER } from "./linux-server.ts";
import { Pc } from "./pc.ts";
import { computer, holds, kept, same, server, type Side } from "./sides.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const [PC, SERVER] = ["Work-PC", "gpu-box"];
/** A saved file is on the other computers within seconds, and on a server where nothing runs within a minute. What it took is printed. */
const SYNC_MS = 90_000;
const LONG_MS = 5 * 60_000;
const DONE = /ended (?:on .+ )?after .+[,:] done\./;
const JOB_ID = /job_[0-9a-hjkmnp-tv-z]{26}/;

const waits = [...gate.missing, ...(NO_SERVER === null ? [] : [NO_SERVER])];
if (waits.length > 0) {
  if (env.requireScenarios) throw new Error(`the launch cannot run: ${waits.join("; ")}`);
  it.skip(`the launch on a PC waits for: ${waits.join("; ")}`, () => {});
}

describe.skipIf(waits.length > 0)("the launch on a Windows PC", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, laptopFolder: "dev", routerVars: { LUNAFOLD_MACHINE_PROVIDER: "own" }, laptopEnv: WINDOWS ? {} : { SHELL: "/bin/bash" } }));
  const took: string[] = [];
  let pc: Pc;
  let box: LinuxServer;
  let sides: Side[];

  const first = (): Laptop => stack().laptop!;
  const git = (at: Laptop, folder: string, ...args: string[]): string =>
    execFileSync("git", ["-c", "user.name=e2e", "-c", "user.email=e2e@example.com", ...args], { cwd: join(at.spacePath, folder), env: at.env(), encoding: "utf8", windowsHide: true });
  /** `lunafold <args>` in a terminal of the first computer, in a folder of its folder. */
  const typed = async (folder: string, ...args: string[]): Promise<string> => {
    const { code, stdout, stderr } = await runOnce(first().o.binaries.lunafold, args, first().env(), "", join(first().spacePath, folder), LONG_MS);
    if (code !== 0) throw new Error(`lunafold ${args.join(" ")} ended with ${code}: ${stdout}${stderr}`);
    return stdout + stderr;
  };
  /** Waits until this text is at that path on all of `on`, and notes how long each took. */
  const arrives = async (path: string, text: string, on: Side[] = sides): Promise<void> => {
    const from = Date.now();
    const times = await Promise.all(on.map(async (s) => {
      await waitFor(`${s.name} has ${path}`, async (seen) => ((seen.value = (await s.tree(path.split("/")[0]))[path]) === text ? true : undefined), { timeoutMs: SYNC_MS, intervalMs: 100 });
      return `${s.name} ${((Date.now() - from) / 1000).toFixed(1)} s`;
    }));
    took.push(`${path.length > 60 ? `${path.slice(0, 57)}...` : path}: ${times.join(", ")}`);
  };
  /** Saves, and gives back the text that was there at that moment. */
  const put = async (s: Side, path: string, text: string): Promise<string | undefined> => {
    const done = (await s.act([{ do: "put", path, text }]))[0]!;
    expect(done.not, `${s.name} writes ${path}`).toBeUndefined();
    return done.took[path];
  };

  afterAll(async () => {
    console.info(`[launch] how long a save took to each side\n${took.join("\n")}`);
    await box?.close();
  });

  it("a Windows PC and a Linux server come to the workspace, and both have the whole folder", async () => {
    // As people get it: nothing that sleeps in this version is awake, and the hub of a packed release is the package's.
    expect([process.env.LUNAFOLD_E2E_AWAKE, process.env.LUNAFOLD_E2E_SESSIONS].filter(Boolean)).toEqual([]);
    const release = packedRelease(env.stateDir);
    if (release !== null) expect((await stack().phone.status()).routerVersion).toBe(release.version);
    const at = join(first().home, "fresh");
    mkdirSync(at);
    cpSync(join(E2E_ROOT, "windows", "train.py"), join(at, "train.py"));
    writeFileSync(join(at, "price.py"), "def price(n):\n    return n * 2\n");
    writeFileSync(join(at, "test_price.py"), "import unittest\nfrom price import price\n\nclass Price(unittest.TestCase):\n    def test_price(self):\n        self.assertEqual(price(2), 5)\n\nif __name__ == '__main__':\n    unittest.main()\n");
    writeFileSync(join(at, ".gitignore"), "__pycache__/\ncheckpoints/\n");
    renameSync(at, join(first().spacePath, "shop"));
    git(first(), "shop", "init", "--quiet", "--initial-branch=main");
    git(first(), "shop", "add", ".");
    git(first(), "shop", "commit", "--quiet", "-m", "one");
    mkdirSync(join(first().spacePath, "album"));
    writeFileSync(join(first().spacePath, "album", "list.txt"), "one\ntwo\nthree\n");

    pc = await Pc.add(stack(), PC);
    if (!WINDOWS) {
      // The owner's shell says where his programs are, and Python has another name here.
      writeFileSync(join(pc.o.stubs.binDir, "python"), '#!/bin/sh\nexec /usr/bin/python3 "$@"\n', { mode: 0o755 });
      writeFileSync(join(pc.home, ".bash_profile"), `export PATH="${pc.o.stubs.binDir}:$PATH"\n`);
    }
    await pc.joins(stack(), "dev");
    box = await LinuxServer.add(stack(), SERVER);
    sides = [computer(first(), "MacBook Air"), computer(pc, PC), server(box)];
    await same(sides, "", LONG_MS, (files) => files["shop/price.py"] !== undefined && files["album/list.txt"] !== undefined);
  }, 2 * LONG_MS);

  it("an edit that is in no commit is on the PC and on the server, and git says the same there", async () => {
    const [mac] = sides;
    await put(mac!, "shop/price.py", "def price(n):\n    return n * 2 + 1  # not committed\n");
    await put(mac!, "shop/notes/untracked.md", "nobody added this to git\n");
    await arrives("shop/price.py", "def price(n):\n    return n * 2 + 1  # not committed\n");
    await arrives("shop/notes/untracked.md", "nobody added this to git\n");
    const status = " M price.py\n?? notes/\n";
    const log = git(first(), "shop", "log", "--format=%H");
    await waitFor("git says the same on all three", async (seen) => {
      const there = (seen.value = [git(first(), "shop", "status", "--porcelain"), git(pc, "shop", "status", "--porcelain"), await box.sh("shop", "git status --porcelain"),
        git(pc, "shop", "log", "--format=%H"), await box.sh("shop", "git log --format=%H")]) as string[];
      return JSON.stringify(there) === JSON.stringify([status, status, status, log, log]) ? true : undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 500 });
  }, LONG_MS);

  it("an agent runs the tests on the server, with the edit that is in no commit", async () => {
    const folder = join(first().spacePath, "shop");
    const agent = await McpClient.start(first(), folder);
    const machines = await agent.call("machines");
    console.info(`[launch] the agent reads:\n${machines.text}`);
    for (const name of [PC, SERVER]) expect(machines.text).toMatch(new RegExp(`^${name}: .*online`, "m"));
    const tests = await agent.call("run", { machine: SERVER, command: "python3 -m unittest -v && uname -s", folder });
    await agent.close();
    expect([tests.isError, tests.text]).toEqual([false, expect.stringMatching(DONE)]);
    expect(tests.text).toContain("Ran 1 test");
    expect(tests.text, "it ran on Linux").toContain("Linux");
  }, 2 * LONG_MS);

  it("a training runs on the PC while the laptop is closed, and its results are in the folder when it is open again", async () => {
    const [mac, desk] = sides;
    const line = await typed("shop", "run", PC, "--", "python train.py --name launch --out results");
    const id = JOB_ID.exec(line)![0];
    const steps = (): number => (existsSync(join(pc.home, "saves.log")) ? readFileSync(join(pc.home, "saves.log"), "utf8").split("\n").length : 0);
    await waitFor("the training saves", () => (steps() > 4 ? true : undefined), { timeoutMs: LONG_MS });
    first().daemon!.signal("SIGKILL");
    await first().daemon!.wait();
    const closed = steps();
    await waitFor("it goes on without the laptop", () => (steps() > closed + 12 ? true : undefined), { timeoutMs: LONG_MS });
    writeFileSync(join(pc.home, "finish-launch"), "");
    await waitFor("the training ends", () => (existsSync(join(pc.home, "ends.log")) ? true : undefined), { timeoutMs: LONG_MS });
    const results = await waitFor("its results rest", async () => {
      const [a, b] = [await desk!.tree("shop/results"), (await new Promise((r) => setTimeout(r, 1_000)), await desk!.tree("shop/results"))];
      return JSON.stringify(a) === JSON.stringify(b) ? b : undefined;
    }, { timeoutMs: SYNC_MS });
    expect(Object.keys(results), "last.bin, best.bin and state.json").toEqual(expect.arrayContaining(["last.bin", "best.bin", "state.json"].map((f) => `shop/results/${f}`)));
    const open = Date.now();
    await first().start();
    await same(sides, "shop/results", LONG_MS, (files) => JSON.stringify(Object.entries(files).sort()) === JSON.stringify(Object.entries(results).sort()));
    took.push(`the results after the laptop was opened: ${((Date.now() - open) / 1000).toFixed(1)} s`);
    expect(await mac!.tree("shop/results")).toEqual(results);
    expect(await waitFor("jobs says it", async (seen) => {
      const said = (seen.value = await typed("shop", "jobs", "read", id)) as string;
      return DONE.test(said) ? said : undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 1_000 })).toContain(PC);
    const saves = readFileSync(join(pc.home, "saves.log"), "utf8").split("\n").filter((l) => l !== "").map((l) => JSON.parse(l) as { way: string; error: string | null });
    expect(saves.filter((s) => s.error !== null && s.way !== "folder"), "Lunafold reads what it saves, and no save fails").toEqual([]);
  }, 4 * LONG_MS);

  it("results that git ignores come home when their folder is named", async () => {
    const line = await typed("shop", "run", SERVER, "--results", "checkpoints/", "--", "mkdir -p checkpoints && echo weights > checkpoints/model.txt");
    console.info(`[launch] run said:\n${line}`);
    await arrives("shop/checkpoints/model.txt", "weights\n", [sides[0]!]);
  }, 2 * LONG_MS);

  it("the same with ordinary files and a terminal: no agent, no git", async () => {
    const line = await typed("album", "run", SERVER, "--", "sort list.txt > sorted.txt && wc -l < list.txt");
    expect(line).toMatch(DONE);
    await arrives("album/sorted.txt", "one\nthree\ntwo\n");
    await put(sides[1]!, "album/from the PC.txt", "written on the PC\r\n");
    await arrives("album/from the PC.txt", "written on the PC\r\n");
    expect(existsSync(join(first().spacePath, "album", ".git"))).toBe(false);
  }, 2 * LONG_MS);

  it("line ends, letters outside ASCII and a path of more than 260 letters are the same everywhere", async () => {
    const [mac, desk, linux] = sides;
    const long = `names/${Array.from({ length: 6 }, (_, i) => `a folder with a really long name for one project number ${i}`).join("/")}/deep.txt`;
    expect(join(pc.spacePath, long).length).toBeGreaterThan(300);
    for (const [s, path, text] of [
      [desk, "names/crlf.txt", "one\r\ntwo\r\n"], [linux, "names/lf.txt", "one\ntwo\n"], [mac, "names/mixed.txt", "one\r\ntwo\nthree\rfour"],
      [desk, "names/Zoë und Ärger.txt", "from the PC\n"], [linux, "names/日本語 🌙.txt", "from Linux\n"], [linux, long, "deep, from Linux\n"],
    ] as const) await put(s!, path, text);
    await same(sides, "names", SYNC_MS, (files) => Object.keys(files).length === 6 && files["names/crlf.txt"] === "one\r\ntwo\r\n" && files["names/mixed.txt"] === "one\r\ntwo\nthree\rfour");
    await put(desk!, long, "deep, and changed on the PC\r\n");
    await arrives(long, "deep, and changed on the PC\r\n");
  }, LONG_MS);

  it("a program of the server that is changed on the PC still runs on the server", async () => {
    const [, desk, linux] = sides;
    await put(linux!, "tools/hello.sh", "#!/bin/sh\necho one\n");
    await box.sh("tools", "chmod 755 hello.sh");
    await arrives("tools/hello.sh", "#!/bin/sh\necho one\n");
    await put(desk!, "tools/hello.sh", "#!/bin/sh\necho from the PC\n");
    await arrives("tools/hello.sh", "#!/bin/sh\necho from the PC\n");
    expect(await box.sh("tools", "./hello.sh")).toBe("from the PC\n");
  }, LONG_MS);

  it("a name that Windows cannot hold stays on the others, the PC names it, and nothing waits behind it", async () => {
    const [mac, desk, linux] = sides;
    const names = ["odd/aux.c", "odd/a:b.txt", "odd/what?.txt", "odd/end.", "odd/con/inside.txt"];
    for (const path of names) await put(linux!, path, `${path}, from Linux\n`);
    await put(linux!, "odd/after.txt", "behind them\n");
    await arrives("odd/after.txt", "behind them\n");
    await put(desk!, "odd/back.txt", "and back\n");
    await arrives("odd/back.txt", "and back\n", [mac!]);
    const files = await same(sides, "odd", SYNC_MS);
    for (const path of names) expect(files[path], `${path} is still on the server`).toBe(`${path}, from Linux\n`);
    if (!WINDOWS) return;
    const { stdout } = await pc.cli("doctor", "--json");
    const check = (JSON.parse(stdout) as { checks: { id: string; ok: boolean; message: string; fix: string | null }[] }).checks.find((c) => c.id === "names");
    const said = `${check?.message}\n${(await pc.cli("status")).stdout}`;
    console.info(`[launch] the PC says: ${said}\n${check?.fix}`);
    expect(check?.ok).toBe(false);
    expect(check?.fix ?? "", "and a way out").not.toBe("");
    expect(["odd/aux.c", "odd/a:b.txt", "odd/what?.txt", "odd/end.", "odd/con"].filter((name) => !said.includes(name)), "each one is named, not only the first").toEqual([]);
  }, LONG_MS);

  it("two spellings of one name on the server: both texts are on every side", async () => {
    const [, , linux] = sides;
    const texts = ["capital letter\n", "all capitals, and longer\n", "one letter\n", "a letter and its accent\n"];
    await linux!.act([
      { do: "put", path: "twice/Read.md", text: texts[0]! }, { do: "put", path: "twice/READ.md", text: texts[1]! },
      { do: "put", path: "twice/caf\u00e9.txt", text: texts[2]! }, { do: "put", path: "twice/cafe\u0301.txt", text: texts[3]! },
    ]);
    const files = await same(sides, "twice", SYNC_MS, (all) => Object.keys(all).length === 4);
    expect(Object.values(files).sort()).toEqual([...texts].sort());
    // The other way: the PC changes the letters of a name, which is one file there.
    expect((await sides[1]!.act([{ do: "put", path: "twice/page.txt", text: "a page\n" }]))[0]!.not).toBeUndefined();
    await arrives("twice/page.txt", "a page\n", [sides[0]!]);
    renameSync(join(pc.spacePath, "twice", "page.txt"), join(pc.spacePath, "twice", "PAGE.txt"));
    const after = await same(sides, "twice", SYNC_MS, (all) => all["twice/PAGE.txt"] !== undefined && all["twice/page.txt"] === undefined);
    expect(Object.values(after).filter((t) => t === "a page\n")).toHaveLength(1);
  }, LONG_MS);

  it("a file that a program on the PC has open holds nothing up, and no text of it goes", async () => {
    const [mac, desk, linux] = sides;
    await put(desk!, "office/plan.txt", "the plan\n");
    await arrives("office/plan.txt", "the plan\n");
    const close = await holds(pc.spacePath, "office/plan.txt");
    try {
      await put(linux!, "office/plan.txt", "the plan, changed on the server\n");
      await put(linux!, "office/other.txt", "this one goes on\n");
      await arrives("office/other.txt", "this one goes on\n");
      await arrives("office/plan.txt", "the plan, changed on the server\n", [mac!]);
    } finally {
      await close();
    }
    await arrives("office/plan.txt", "the plan, changed on the server\n");
    // And changed on both while it is open: both texts are there afterwards.
    await put(desk!, "office/plan.txt", "the plan of the PC\n");
    const again = await holds(pc.spacePath, "office/plan.txt");
    const seen = await put(linux!, "office/plan.txt", "the other plan of the server\n");
    await again();
    const files = await same(sides, "office", SYNC_MS, (all) => Object.keys(all).length >= 2);
    const texts = Object.values(files);
    expect(texts).toContain("the other plan of the server\n");
    // An idle server looks once a minute: nearly always its person has not seen the PC's text, and both stay. If he saw it, he saved
    // over it, and it is an older version.
    if (seen === "the plan of the PC\n") expect(await kept(stack(), "office/plan.txt", seen), "it is an older version").toBe(true);
    else expect(texts, "nobody saw the PC's text, so it is beside").toContain("the plan of the PC\n");
  }, LONG_MS);

  it("the PC sleeps in the middle of the work, and when it wakes every text is on every side", async () => {
    const [mac, desk, linux] = sides;
    for (const path of ["night/both.txt", "night/mine.txt", "night/gone.txt"]) await put(mac!, path, `${path} from before\n`);
    await same(sides, "night", SYNC_MS, (all) => Object.keys(all).length === 3);
    // Saves of the last moment, and the lid.
    const pids = pc.running();
    await put(desk!, "night/mine.txt", "saved on the PC right before the lid\r\n");
    await pc.control.power("will_sleep");
    await pc.cut(pids);
    // While it sleeps: its person cannot save, but a program that Windows let run on for a moment did, and the others work on.
    await put(desk!, "night/both.txt", "the PC's own\r\n");
    await put(linux!, "night/both.txt", "the server's own\n");
    await put(mac!, "night/new.txt", "made while the PC slept\n");
    expect((await mac!.act([{ do: "delete", path: "night/gone.txt" }]))[0]!.not).toBeUndefined();
    await same([mac!, linux!], "night", SYNC_MS, (all) => all["night/new.txt"] !== undefined && all["night/gone.txt"] === undefined);
    await pc.start();
    const files = await same(sides, "night", SYNC_MS, (all) => Object.keys(all).length === 4);
    expect(Object.values(files).sort()).toEqual(["made while the PC slept\n", "saved on the PC right before the lid\r\n", "the PC's own\r\n", "the server's own\n"].sort());
  }, LONG_MS);

  it("a project that the PC keeps for itself is on no other machine, not even its name, until its owner says so", async () => {
    const [mac, desk, linux] = sides;
    // It is private before the sync sees it for the first time.
    await pc.cut();
    await put(desk!, "at-home/secret.txt", "only on the PC\n");
    git(pc, "at-home", "init", "--quiet");
    await pc.cliOk("projects", "--keep-here", "at-home");
    await pc.start();
    await put(desk!, "beside/open.txt", "this one goes\n");
    await arrives("beside/open.txt", "this one goes\n");
    expect([readdirSync(first().spacePath), (await box.sh("", "ls -A")).split("\n")].map((names) => names.includes("at-home")), "on the MacBook and on the server").toEqual([false, false]);
    await put(mac!, "beside/open.txt", "and back\n");
    await arrives("beside/open.txt", "and back\n", [desk!, linux!]);
    expect((await desk!.tree("at-home"))["at-home/secret.txt"]).toBe("only on the PC\n");
    await pc.yesTo(/It goes to your hub and to all your machines/, "projects", "--sync-again", "at-home");
    await arrives("at-home/secret.txt", "only on the PC\n");
  }, 2 * LONG_MS);

  it("an ordinary file of 1 GB is the same on all three", async () => {
    const at = join(first().home, "film.bin");
    const [out, sum] = [openSync(at, "w"), createHash("sha256")];
    for (let i = 0; i < 64; i++) {
      const piece = randomBytes(16 * 1024 * 1024);
      sum.update(piece);
      writeSync(out, piece);
    }
    closeSync(out);
    const whole = sum.digest("hex");
    mkdirSync(join(first().spacePath, "big"));
    const from = Date.now();
    renameSync(at, join(first().spacePath, "big", "film.bin"));
    await same(sides, "big", 2 * LONG_MS, (files) => files["big/film.bin"]?.startsWith(`${1024 ** 3} bytes`) === true && files["big/film.bin"].endsWith(whole));
    took.push(`1 GB to both: ${((Date.now() - from) / 1000).toFixed(1)} s`);
    expect((await sides[0]!.act([{ do: "delete", path: "big/film.bin" }]))[0]!.not).toBeUndefined();
    await same(sides, "big", SYNC_MS, (files) => Object.keys(files).length === 0);
  }, 3 * LONG_MS);

  it("the server's programs end without a word, and what was saved and installed there is there when it is back", async () => {
    const [mac, desk, linux] = sides;
    const tool = "~/tools/bin/python -c 'print(6 * 7)'";
    expect(await typed("album", "run", SERVER, "--", `python3 -m venv ~/tools && ${tool}`)).toMatch(DONE);
    await put(linux!, "down/last.txt", "saved on the server right before\n");
    await box.cut();
    await put(desk!, "down/while.txt", "saved on the PC meanwhile\n");
    await arrives("down/while.txt", "saved on the PC meanwhile\n", [mac!]);
    await box.start();
    await same(sides, "down", LONG_MS, (all) => all["down/last.txt"] === "saved on the server right before\n" && all["down/while.txt"] === "saved on the PC meanwhile\n");
    const again = await typed("album", "run", SERVER, "--", tool);
    expect([DONE.test(again), again], "a command finds what the one before installed").toEqual([true, expect.stringMatching(/^42$/m)]);
  }, 2 * LONG_MS);

  it("in the end all three have the same whole folder, git says the same on each, and nothing of Lunafold's own is in it", async () => {
    const files = await same(sides, "", LONG_MS);
    for (const ask of ["status --porcelain", "log --all --oneline", "fsck --no-progress --no-dangling"]) {
      const said = git(first(), "shop", ...ask.split(" "));
      expect([git(pc, "shop", ...ask.split(" ")), await box.sh("shop", `git ${ask}`)], `git ${ask}`).toEqual([said, said]);
    }
    expect(Object.keys(files).filter((p) => p.includes(".lunafold-tmp"))).toEqual([]);
    expect(Object.entries(files).filter(([, text]) => text.startsWith("not read:"))).toEqual([]);
    console.info(`[launch] ${Object.keys(files).length} files, the same on ${sides.map((s) => s.name).join(", ")}`);
  }, 2 * LONG_MS);
});
