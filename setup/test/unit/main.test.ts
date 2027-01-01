import { type ChildProcess, spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, realpathSync, rmSync, symlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { buildSync } from "esbuild";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { usage } from "../../src/args.ts";
import { DEFAULTS } from "../../src/contract.ts";
import { ApiError, SetupError } from "../../src/errors.ts";
import { main, report } from "../../src/main.ts";
import { ACP_LOCK, ACP_MANIFEST, HOME, INSTALL_SH, World } from "../helpers/world.ts";

const temps: string[] = [];
afterEach(() => {
  for (const d of temps.splice(0)) rmSync(d, { recursive: true, force: true });
  vi.restoreAllMocks();
  vi.unstubAllEnvs();
});
/** Sessions of our own (config.md §3) and what sleeps in this version (launch.md §2): `main` reads this process's environment before there is a run. */
beforeEach(() => void vi.stubEnv("LUNAFOLD_SESSIONS", "on").stubEnv("LUNAFOLD_TEST_HOOKS", "1").stubEnv("LUNAFOLD_AWAKE", "all"));

/** A package root on disk (package.json, release-digests.json) whose assets live in the world's filesystem. */
function packageRoot(w: World, digests: string | null): string {
  const root = mkdtempSync(join(tmpdir(), "lunafold-c2-test-"));
  temps.push(root);
  writeFileSync(join(root, "package.json"), JSON.stringify({ name: "lunafold", version: "1.2.3" }));
  if (digests !== null) writeFileSync(join(root, "release-digests.json"), digests);
  w.fs.writeSync(join(root, "assets/router/worker.js"), "export default {};");
  w.fs.writeSync(join(root, "assets/router/web/index.html"), "<!doctype html>");
  w.fs.writeSync(join(root, "assets/router/web/_headers"), "/*\n");
  w.fs.writeSync(join(root, "assets/deploy/install.sh"), INSTALL_SH);
  w.packTool(join(root, "assets/wrangler"));
  return root;
}

function run(argv: string[], w: World, root: string, io = () => w.io()) {
  const errors: string[] = [];
  return main(argv, { root, makeIo: io, write: (s) => void errors.push(s), installSignalHandlers: false }).then((code) => ({
    code,
    errors: errors.join(""),
  }));
}

describe("main", () => {
  it("usage errors exit 2", async () => {
    const w = new World();
    const r = await run(["deploy"], w, packageRoot(w, null));
    expect(r).toEqual({ code: 2, errors: "  × Setup has no command deploy, and Lunafold is not set up on this computer yet.\n    Fix: set it up first: `npx lunafold`\n" });
    expect(await run(["--deploy"], w, packageRoot(w, null))).toMatchObject({ code: 2, errors: expect.stringContaining("Unknown option '--deploy'") });
  });

  it("add and join get what stands after them", async () => {
    const w = new World();
    const io = vi.fn(() => w.io());
    const root = packageRoot(w, null);
    // `--mystery` is no option of init: the other commands read their own.
    expect(await run(["add", "me@box", "--mystery"], w, root, io)).toEqual({
      code: 2,
      errors: "Unknown option '--mystery'. This shows every option: npx lunafold add --help\n",
    });
    expect(await run(["join", "dev", "--mystery"], w, root, io)).toEqual({ code: 2, errors: "Unknown option '--mystery'. This shows every option: npx lunafold join --help\n" });
    expect(io).not.toHaveBeenCalled();
  });

  it("help and version print to stdout", async () => {
    const w = new World();
    const root = packageRoot(w, null);
    const out = vi.spyOn(process.stdout, "write").mockImplementation(() => true);
    expect((await run(["--help"], w, root)).code).toBe(0);
    expect((await run(["--version"], w, root)).code).toBe(0);
    expect(out.mock.calls.map((c) => c[0])).toEqual([usage(true), "1.2.3\n"]);
  });

  it("without sessions of our own there is no --adapter, not in the help either", async () => {
    vi.stubEnv("LUNAFOLD_SESSIONS", undefined);
    const w = new World();
    const root = packageRoot(w, null);
    const out = vi.spyOn(process.stdout, "write").mockImplementation(() => true);
    expect(await run(["init", "--adapter"], w, root)).toEqual({ code: 2, errors: "  × Unknown option '--adapter'\n    Fix: run `npx lunafold --help`.\n" });
    expect(w.calls).toEqual([]);
    expect((await run(["--help"], w, root)).code).toBe(0);
    expect(out.mock.calls.map((c) => c[0])).toEqual([usage(false)]);
    expect(usage(false)).toBe(usage(true).replace(/.*--adapter.*\n/, ""));
    expect(usage(false)).not.toMatch(/adapter|agent|session|phone/i);
  });

  it("init --adapter runs only the adapter step; exit 1 when it is not installed", async () => {
    const w = new World();
    const root = packageRoot(w, JSON.stringify(w.digests));
    expect(await run(["init", "--adapter"], w, root)).toEqual({
      code: 1,
      errors: "  × Claude Code's part is not installed.\n    Fix: do what stands above, then run `npx lunafold init --adapter` again.\n",
    });
    w.fs.writeSync(join(root, "assets/acp/package.json"), ACP_MANIFEST);
    w.fs.writeSync(join(root, "assets/acp/package-lock.json"), ACP_LOCK);
    expect(await run(["init", "--adapter"], w, root)).toEqual({ code: 0, errors: "" });
    expect(w.npmRuns).toHaveLength(1);
    expect(w.out.filter((l) => l.startsWith("== "))).toEqual(["== Claude Code's part", "== Claude Code's part"]);
  });

  it("init --dry-run with the published digests runs the whole flow and writes nothing", async () => {
    const w = new World();
    const root = packageRoot(w, JSON.stringify(w.digests));
    const r = await run(["init", "--dry-run"], w, root);
    expect(r).toEqual({ code: 0, errors: "" });
    expect(w.fs.writes).toEqual([]);
    expect(w.output()).toContain("lunafold keychain set device-token");
  });

  it("a release-digests.json for another version stops before any step", async () => {
    const w = new World();
    const root = packageRoot(w, JSON.stringify({ ...w.digests, version: "9.9.9" }));
    const r = await run(["init"], w, root);
    expect(r.code).toBe(1);
    expect(r.errors).toContain("release-digests.json is invalid");
    expect(w.out).toEqual([]);
  });

  it("a failing step exits 1 with its message", async () => {
    const w = new World();
    const root = packageRoot(w, JSON.stringify(w.digests));
    w.sys = { platform: "freebsd" };
    expect(await run([], w, root)).toEqual({ code: 1, errors: "  × Lunafold does not set up this system. Use a Mac, a Linux computer or a Windows PC.\n" });
  });

  it("a stop on the way says what went wrong, then what is there", async () => {
    const w = new World();
    const root = packageRoot(w, JSON.stringify(w.digests));
    const r = await run(["--folder", `${HOME}/gone`], w, root);
    expect(r.code).toBe(1);
    expect(r.errors).toBe(
      "  × There is no folder ~/gone.\n    Fix: name the folder you want: `npx lunafold init --folder <path>`\n" +
        "  What exists now: Lunafold's program in ~/.lunafold. To take it off this computer: `npx lunafold uninstall`\n",
    );
    expect(w.fs.files.has(`${HOME}/.lunafold/setup.lock`)).toBe(false);
  });

  it("a run without a terminal exits 2, and so does one where nobody can read the recovery code; one that nobody confirms exits 1", async () => {
    const w = new World();
    const root = packageRoot(w, JSON.stringify(w.digests));
    w.prompt.interactive = false;
    expect(await run([], w, root)).toEqual({ code: 2, errors: "" });
    w.prompt.interactive = true;
    w.router.reportedVersion = "1.2.3";
    w.codeCanShow = false;
    expect(await run([], w, root)).toEqual({ code: 2, errors: "" });
    w.trustSays = [{ ok: false, code: "nobody", what: "Nobody answered. Nothing was changed.", fix: "run npx lunafold again" }];
    expect(await run([], w, root)).toMatchObject({ code: 1, errors: expect.stringContaining("Nobody confirmed the recovery code.") });
  });

  it("reports API errors with the re-run hint, and unexpected errors with where to tell them; --verbose shows their stack", async () => {
    const lines: string[] = [];
    report(new ApiError("fly", 503, null, "Fly POST /v1/apps: busy", true), (s) => void lines.push(s));
    report(new SetupError("x", "Message.", "Hint."), (s) => void lines.push(s));
    report(new Error("boom"), (s) => void lines.push(s));
    expect(lines[0]).toBe("  × Fly.io answered with 503.\n    Why: busy\n    Fix: run the same command again. It goes on from here.\n");
    expect(lines[1]).toBe("  × Message.\n    Fix: Hint.\n");
    const unexpected =
      "  × Something in setup went wrong that should not have.\n    Why: boom\n    Fix: run the same command again. If it comes back, tell us: https://github.com/hazemdawahi/lunafold/issues\n";
    expect(lines[2]).toBe(unexpected);
    const w = new World();
    const root = packageRoot(w, null);
    w.fs.readText = async () => {
      throw new Error("boom");
    };
    expect(await run(["uninstall"], w, root)).toEqual({ code: 1, errors: unexpected });
    const { errors } = await run(["uninstall", "--verbose"], w, root);
    expect(errors.startsWith(unexpected)).toBe(true);
    expect(errors).toContain("main.test.ts:");
  });

  it("uninstall goes on with a record that cannot be read, says so, and leaves it as it is", async () => {
    const state = `${HOME}/.lunafold/setup-state.json`;
    const w = new World();
    const root = packageRoot(w, JSON.stringify(w.digests));
    w.prompt.on(/^Remove /, true);
    for (const damaged of ['{"version":1,"rou', '{"version":7}']) {
      w.fs.writeSync(state, damaged, 0o600);
      w.fs.writeSync(`${HOME}/.lunafold/bin/lunafold`, "a program", 0o755);
      w.out.length = 0;
      expect((await run(["init"], w, root)).errors).toContain("Fix:");
      expect(await run(["uninstall"], w, root)).toEqual({ code: 0, errors: "" });
      expect([w.fs.files.has(`${HOME}/.lunafold/bin/lunafold`), w.fs.text(state)]).toEqual([false, damaged]);
      expect(w.output()).toContain("Setup could not read what it had noted about your hub. If you have one, it is still in your Cloudflare account.");
    }
    expect(await run(["uninstall", "--purge"], w, root)).toEqual({ code: 0, errors: "" });
    expect(w.fs.files.has(state)).toBe(false);
  });
});

describe("a run that is stopped", () => {
  const setupRoot = resolve(import.meta.dirname, "../..");
  let built = "";
  const started: ChildProcess[] = [];

  /**
   * What an end can meet: the lock, a folder with secrets, a sign-in to end (it takes the first argument's time), and a
   * program that runs behind the screen or, with "terminal", has the terminal. On SIGUSR2 the run comes to its own end.
   */
  const RUN = `
    import { appendFileSync } from "node:fs";
    import { join } from "node:path";
    import { parseOptions } from "./src/args.ts";
    import { TEMP_PREFIXES, withTempDir } from "./src/lib/temp.ts";
    import { closeRun, mainDeps, openRun } from "./src/open-run.ts";
    import { acquireLock } from "./src/steps/preflight.ts";
    const [root, signOutMs, how] = process.argv.slice(2);
    const note = (text) => appendFileSync(join(root, "notes"), text + "\\n");
    const ctx = await openRun(parseOptions(["init"]), mainDeps({ root }));
    const { io, paths } = ctx;
    await io.fs.mkdir(paths.dir, 0o700);
    const unlock = await acquireLock(ctx);
    void withTempDir(io.fs, io.sys.tmpdir, TEMP_PREFIXES.secrets, () => new Promise(() => {}));
    ctx.exit.add(async () => {
      await io.clock.sleep(Number(signOutMs));
      note("signed out");
    });
    const close = async () => {
      await unlock();
      await closeRun(ctx);
      note("closed");
      process.exit(0);
    };
    if (how === "terminal") {
      await io.exec.run("/bin/sh", ["-c", 'echo "program $$" >> ' + join(root, "notes") + "; exec /bin/sleep 60"], { inherit: true });
      note("went on");
      await close();
    }
    // The first process of it ends in order when it is told to; the second does not listen, and holds no pipe.
    const script = "trap 'echo told >> " + join(root, "notes") + "; exit' TERM; (trap '' TERM; exec /bin/sleep 60 >/dev/null 2>&1) & sleep 0.2; echo $!; wait";
    process.once("SIGUSR2", close);
    await io.exec.run("/bin/sh", ["-c", script], { onOutput: (text) => note("program " + text.trim()) });
    note("went on");
  `;

  beforeAll(() => {
    built = realpathSync(mkdtempSync(join(tmpdir(), "lunafold-c2-test-")));
    symlinkSync(join(setupRoot, "node_modules"), join(built, "node_modules"));
    buildSync({
      stdin: { contents: RUN, resolveDir: setupRoot, loader: "js" },
      outfile: join(built, "run.mjs"),
      bundle: true,
      platform: "node",
      format: "esm",
      target: "node22",
      packages: "external",
    });
  });
  afterAll(() => rmSync(built, { recursive: true, force: true }));

  const alive = (pid: number): boolean => {
    try {
      return process.kill(pid, 0);
    } catch {
      return false;
    }
  };
  let program = 0;
  afterEach(() => {
    for (const child of started.splice(0)) child.kill("SIGKILL");
    if (program > 0 && alive(program)) process.kill(program, "SIGKILL");
    program = 0;
  });

  async function start(signOutMs: number, how = "") {
    const root = realpathSync(mkdtempSync(join(tmpdir(), "lunafold-c2-test-")));
    temps.push(root);
    writeFileSync(join(root, "package.json"), JSON.stringify({ name: "lunafold", version: "1.2.3" }));
    mkdirSync(join(root, "tmp"));
    const child = spawn(process.execPath, [join(built, "run.mjs"), root, String(signOutMs), how], {
      env: { PATH: "/usr/bin:/bin", HOME: root, TMPDIR: join(root, "tmp"), LUNAFOLD_TEST_HOOKS: "1", LUNAFOLD_SESSIONS: "on" },
      stdio: ["ignore", "pipe", "pipe"],
    });
    started.push(child);
    let said = "";
    child.stdout.on("data", (d) => (said += d));
    child.stderr.on("data", (d) => (said += d));
    const ended = new Promise<number | null>((done) => child.on("close", done));
    const notes = () => (existsSync(join(root, "notes")) ? readFileSync(join(root, "notes"), "utf8").trim().split("\n") : []);
    program = await vi.waitFor(
      () => {
        const pid = Number(notes().find((l) => l.startsWith("program "))?.slice("program ".length));
        expect(pid, said).toBeGreaterThan(0);
        return pid;
      },
      { timeout: 15_000 },
    );
    const lock = join(root, ".lunafold", "setup.lock");
    expect([existsSync(lock), readdirSync(join(root, "tmp")).length]).toEqual([true, 1]);
    /** The steps' notes, once the process is gone; nothing of it may be left. */
    const left = async () => {
      const code = await ended;
      expect([existsSync(lock), readdirSync(join(root, "tmp"))]).toEqual([false, []]);
      await vi.waitFor(() => expect(alive(program)).toBe(false), { timeout: 5_000 });
      return { code, said, notes: notes().slice(1) };
    };
    return { child, left };
  }
  const wait = (ms: number) => new Promise((r) => setTimeout(r, ms));

  it("one Ctrl-C, which npx hands on a second time, ends everything first: the sign-in, the programs, the folder, the lock", async () => {
    const { child, left } = await start(1_000);
    child.kill("SIGINT");
    await wait(50);
    child.kill("SIGINT");
    expect(await left()).toEqual({ code: 130, said: "\n  Stopped. Nothing was created or changed.\n", notes: ["signed out", "told"] });
  });

  it("a run that comes to its own end leaves nothing behind either", async () => {
    const { child, left } = await start(0);
    child.kill("SIGUSR2");
    const { notes, ...rest } = await left();
    expect(rest).toEqual({ code: 0, said: "" });
    // Whoever waited for the program hears that it ended.
    expect(notes.filter((note) => note !== "went on")).toEqual(["signed out", "told", "closed"]);
  });

  it("a second Ctrl-C does not wait for the sign-in, and still leaves no program behind", async () => {
    const { child, left } = await start(60_000);
    child.kill("SIGINT");
    await wait(2 * DEFAULTS.setupSameSignalMs);
    child.kill("SIGINT");
    expect(await left()).toMatchObject({ code: 130, notes: [] });
  });

  it("a closed window: the end does not break on a terminal that is gone", async () => {
    const { child, left } = await start(100);
    child.stdout?.destroy();
    child.stderr?.destroy();
    child.kill("SIGHUP");
    expect(await left()).toMatchObject({ code: 130, notes: ["signed out", "told"] });
  });

  it("Ctrl-C in a program that has the terminal ends that program, and setup goes on to its own end", async () => {
    const { child, left } = await start(0, "terminal");
    // The terminal sends it to both.
    child.kill("SIGINT");
    process.kill(program, "SIGINT");
    expect(await left()).toEqual({ code: 0, said: "", notes: ["went on", "signed out", "closed"] });
  });

  it("a stop from outside ends setup also while a program has the terminal", async () => {
    const { child, left } = await start(0, "terminal");
    const gone = new Promise((done) => child.on("exit", done));
    child.kill("SIGTERM");
    await gone;
    process.kill(program, "SIGTERM");
    expect(await left()).toMatchObject({ code: 130, notes: ["signed out"] });
  });
});
