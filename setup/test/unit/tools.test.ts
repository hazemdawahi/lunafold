import { existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";
import projects from "../../../contracts/examples/config/FolderProjects.json" with { type: "json" };
import { DEFAULTS } from "../../src/contract.ts";
import { ApiError, KEEP_WHOLE, SetupError } from "../../src/errors.ts";
import { childEnv, nodeExec } from "../../src/io/exec.ts";
import { ending, meantForAnother } from "../../src/io/over.ts";
import { realIo } from "../../src/io/real.ts";
import { browser, downloader, flyctl, gh, goBuilder, icloud, launchd, look, lunafoldCli, ssh, UBIQUITOUS_JXA, validateSshHost } from "../../src/io/tools.ts";
import type { Exec, ExecResult } from "../../src/io/types.ts";
import { WINDOWS_PROGRAMS } from "../../src/lib/windows.ts";
import { darwin } from "../../src/platform/darwin.ts";
import { linux } from "../../src/platform/linux.ts";
import { fakeExec } from "../helpers/fake-exec.ts";
import { FakeFs } from "../helpers/fake-fs.ts";

const DEVICE_TOKEN = "lfd_test_not_real";

describe("what `lunafold first-look` says", () => {
  const SAID = {
    first: { complete: true, agents: [], folders: [{ path: "/dev", why: "here", projects: 1, lastProject: null }] },
    size: { files: 1, folders: 2, bytes: 3, over: false },
    hub: { deploymentId: "dep_1", devices: [], spaces: [] },
    projects,
    room: { files: 2, bytes: 5, roomBytes: 9, storage: "do", fits: true, projects: [], more: 0, waiting: [], waitingMore: 0, tooLarge: [], tooLargeMore: 0, left: [], leftMore: 0 },
  };
  const ASKS = {
    first: ["--cwd", "/dev/app", "--folder", "/dev"],
    size: ["--size", "/dev", "--max-bytes", "9"],
    room: ["--room", "/dev"],
    hub: ["--hub"],
    projects: ["--projects", "/dev"],
  };
  const ask = async (what: keyof typeof SAID, answer: Partial<ExecResult>) => {
    const { exec, ran } = fakeExec(() => answer);
    const its = look(exec);
    const said = await { first: () => its.first("/b", { cwd: "/dev/app", folder: "/dev" }), size: () => its.size("/b", "/dev", 9), room: () => its.room("/b", "/dev"), hub: () => its.hub("/b"), projects: () => its.projects("/b", "/dev") }[what]();
    expect(ran).toMatchObject([{ cmd: "/b", args: ["first-look", ...ASKS[what]], opts: { timeoutMs: expect.any(Number) } }]);
    return said;
  };
  it.each(["first", "size", "hub", "projects", "room"] as const)("%s: an older program, a late answer and another shape say nothing", async (what) => {
    expect(await ask(what, { stdout: JSON.stringify(SAID[what]) })).toEqual(SAID[what]);
    for (const answer of [{ code: 2, stderr: "unknown command" }, { code: 1 }, { stdout: "" }, { stdout: "[]" }, { stdout: '{"later":1}' }]) {
      expect(await ask(what, answer)).toBeNull();
    }
  });
  it("a list of projects with one that has no path or no name is none", async () => {
    for (const wrong of [null, 1, {}, { path: "a" }, { name: "a" }]) expect(await ask("projects", { stdout: JSON.stringify({ projects: [wrong], more: 0 }) })).toBeNull();
    expect(await ask("projects", { stdout: '{"projects":[],"more":0}' })).toEqual({ projects: [], more: 0 });
  });
  it("a key that is not there is told from a hub that refuses it", async () => {
    expect(await ask("hub", { code: 3 })).toBe("refused");
    expect(await ask("hub", { code: 4 })).toBe("no_key");
    expect(await ask("hub", { code: 5, stdout: '{"copyOf":"MacBook"}' })).toBe("copied");
    expect(await ask("hub", { code: 6 })).toBe("gone");
  });
});

describe("lunafold CLI calls", () => {
  it("projects --keep-here takes one path, and fails with the program's own words", async () => {
    const { exec, ran } = fakeExec();
    await lunafoldCli(exec).keepHere("/b/lunafold", "/dev/--my app");
    expect(ran).toMatchObject([{ cmd: "/b/lunafold", args: ["projects", "--keep-here", "/dev/--my app"], opts: { timeoutMs: expect.any(Number) } }]);
    const fails = (answer: Partial<ExecResult>) => lunafoldCli(fakeExec(() => answer).exec).keepHere("/b", "/dev/a");
    await expect(fails({ code: 1, stderr: "the disk is full\n" })).rejects.toThrow("the disk is full");
    await expect(fails({ code: 1 })).rejects.toThrow("ended with status 1");
    await expect(fails({ code: 0, timedOut: true })).rejects.toThrow();
    // What never works is told from what may work the next time.
    const never = "src belongs to the repository api, so it cannot stay on this computer alone.";
    await expect(fails({ code: 2, stderr: `${never}\n` })).rejects.toMatchObject({ code: "project_not_whole", message: never, hint: KEEP_WHOLE });
    for (const later of [{ code: 1, stderr: never }, { code: 2 }, { code: 2, stderr: never, timedOut: true }]) await expect(fails(later)).rejects.not.toBeInstanceOf(SetupError);
  });
  it("keychain set reads the device token from stdin only", async () => {
    const { exec, ran } = fakeExec();
    await lunafoldCli(exec).keychainSetDeviceToken("/b/lunafold", DEVICE_TOKEN);
    expect(ran[0]).toMatchObject({ cmd: "/b/lunafold", args: ["keychain", "set", "device-token"], opts: { stdin: DEVICE_TOKEN } });
    expect(ran[0]?.args.join(" ")).not.toContain(DEVICE_TOKEN);
  });
  it("failures become setup errors", async () => {
    const bad = lunafoldCli(fakeExec(() => ({ code: 1, stderr: "denied" })).exec);
    // Over SSH a Mac keeps its Keychain locked, so the way on is at the computer itself.
    await expect(bad.keychainSetDeviceToken("/b", DEVICE_TOKEN)).rejects.toMatchObject({
      code: "keychain_failed",
      message: "This computer's key could not be stored.",
      why: "denied",
      hint: "run the same command again in a terminal window on this computer itself.",
    });
    await expect(bad.hooksInstall("/b")).rejects.toMatchObject({ code: "hooks_failed" });
  });
  it("agent login: on the owner's terminal, never captured; signed in is exit 0 (agents.md §3.10)", async () => {
    const { exec, ran } = fakeExec();
    for (const ifNeeded of [false, true]) expect(await lunafoldCli(exec).agentLogin("/b/lunafold", "me@box", ifNeeded)).toBe(true);
    const args = ["agent", "login", "claude", "--on", "me@box"];
    expect(ran).toEqual([args, [...args, "--if-needed"]].map((a) => ({ cmd: "/b/lunafold", args: a, opts: { inherit: true } })));
    for (const code of [1, 2, 127, 255]) expect(await lunafoldCli(fakeExec(() => ({ code })).exec).agentLogin("/b", "box", true)).toBe(false);
  });
  it("data-link: the script goes in over stdin, one word says why there is no way, and an older program has none (data-moves.md §10)", async () => {
    const server = { host: "me@box", deviceId: "dev_1" };
    const two = { host: "sam@build-box", deviceId: "dev_2" };
    const { exec, ran } = fakeExec(({ args }) => ({ stdout: args[1] === "connect" ? '{"ok":true}\n' : '{"left":[{"host":"box","line":"lunafold-data:dev_2"}]}\n' }));
    const cli = lunafoldCli(exec);
    expect(await cli.openDataWay("/b/lunafold", "# script", server)).toBe("");
    expect(await cli.closeDataWays("/b/lunafold", "# script", [server, two])).toEqual([{ host: "box", line: "lunafold-data:dev_2" }]);
    expect(await cli.closeDataWays("/b/lunafold", "# script", [])).toHaveLength(1);
    const to = ["--ssh", "me@box", "--machine", "dev_1"];
    expect(ran.map((r) => r.args)).toEqual([["data-link", "connect", ...to], ["data-link", "disconnect", ...to, "--ssh", "sam@build-box", "--machine", "dev_2"], ["data-link", "disconnect"]]);
    for (const { opts } of ran) expect(opts).toEqual({ stdin: "# script", timeoutMs: expect.any(Number) });
    const answers = async (end: Partial<ExecResult>) => {
      const other = lunafoldCli(fakeExec(() => end).exec);
      return [await other.openDataWay("/b", "", server), await other.closeDataWays("/b", "", [])];
    };
    expect(await answers({ stdout: '{"ok":false,"reason":"jump"}' })).toEqual(["jump", null]);
    for (const end of [{ code: 2, stderr: 'unknown command "data-link"' }, { code: 143, timedOut: true }, { stdout: "" }, { stdout: "null" }]) {
      expect(await answers(end)).toEqual(["failed", null]);
    }
    const broken = lunafoldCli({ ...exec, run: () => Promise.reject(new Error("ENOENT")) });
    expect([await broken.openDataWay("/b", "", server), await broken.closeDataWays("/b", "", [])]).toEqual(["failed", null]);
  });
});

describe("launchd", () => {
  it("bootstrap retries twice after a bootout race, then fails", async () => {
    const sleeps: number[] = [];
    const clock = { now: () => 0, sleep: async (ms: number) => void sleeps.push(ms) };
    let n = 0;
    const flaky = fakeExec(() => ({ code: ++n < 3 ? 5 : 0 }));
    await launchd(flaky.exec, 501, clock).bootstrap("/p.plist");
    expect(flaky.ran.map((r) => r.args)).toEqual(Array(3).fill(["bootstrap", "gui/501", "/p.plist"]));
    expect(sleeps).toEqual([1000, 2000]);
    // With nobody logged in at the Mac there is no place for it.
    const nobody = fakeExec(() => ({ code: 125, stderr: "Bootstrap failed: 125: Domain does not support specified action\n" }));
    await expect(launchd(nobody.exec, 501, clock).bootstrap("/p")).rejects.toMatchObject({
      code: "launchd_failed",
      message: "Lunafold could not be started in the background.",
      why: "Bootstrap failed: 125: Domain does not support specified action",
      hint: "run the same command again in a terminal window on this computer itself.",
    });
  });
  it("bootout is skipped when not loaded and tolerated when the job is gone", async () => {
    const clock = { now: () => 0, sleep: async () => undefined };
    const none = fakeExec(() => ({ code: 113 }));
    await launchd(none.exec, 501, clock).bootout("label");
    expect(none.ran.map((r) => r.args[0])).toEqual(["print"]);
    let prints = 0;
    const race = fakeExec((r) => (r.args[0] === "print" ? { code: prints++ === 0 ? 0 : 113 } : { code: 3 }));
    await launchd(race.exec, 501, clock).bootout("label");
    const stuck = fakeExec((r) => (r.args[0] === "print" ? { code: 0 } : { code: 3 }));
    await expect(launchd(stuck.exec, 501, clock).bootout("label")).rejects.toMatchObject({ code: "launchd_failed" });
  });
  it("one that `lunafold daemon stop` ended is loaded and does not run", async () => {
    const clock = { now: () => 0, sleep: async () => undefined };
    const said = (code: number, stdout = "") => launchd(fakeExec(() => ({ code, stdout })).exec, 501, clock).runs("label");
    expect(await said(0, "gui/501/label = {\n\tstate = running\n\n\tprogram = /b/lunafold\n\tpid = 4711\n}\n")).toBe(true);
    expect(await said(0, "gui/501/label = {\n\tstate = not running\n\n\tprogram = /b/lunafold\n\tlast exit code = 0\n}\n")).toBe(false);
    expect(await said(113)).toBe(false);
  });
});

describe("ssh", () => {
  it("accepts hosts and aliases, never options", () => {
    for (const h of ["user@host.example.com", "box", "user@[::1]", "10.0.0.2"]) expect(validateSshHost(h)).toBeNull();
    for (const h of ["-oProxyCommand=evil", "a b", "x;y", ""]) expect(validateSshHost(h)).not.toBeNull();
  });
  it("runs `ssh -T host sh -s` with the script on stdin and nothing of the owner's forwarded (D-359)", async () => {
    const { exec, ran } = fakeExec();
    await ssh(exec).runScript("me@box", "echo hi\n");
    expect(ran[0]).toMatchObject({
      cmd: "ssh",
      args: ["-T", "-a", "-k", "-x", "-o", "ClearAllForwardings=yes", "--", "me@box", "sh -s"],
      opts: { stdin: "echo hi\n", inherit: true },
    });
    await expect(ssh(exec).runScript("-oProxyCommand=x", "")).rejects.toMatchObject({ code: "usage" });
  });
});

describe("gh and flyctl", () => {
  it("gh attestation verify for the repository", async () => {
    const { exec, ran } = fakeExec(() => ({ code: 1, stderr: "no attestations found" }), { gh: "/opt/homebrew/bin/gh" });
    expect(await gh(exec).available()).toBe(true);
    expect(await gh(exec).attestationVerify("/t/a.tar.gz", "hazemdawahi/lunafold")).toEqual({ ok: false, output: "no attestations found" });
    expect(ran.at(-1)?.args).toEqual(["attestation", "verify", "/t/a.tar.gz", "--repo", "hazemdawahi/lunafold"]);
  });
  it("creates an org token with the contract expiry, from fly or flyctl", async () => {
    const { exec, ran } = fakeExec(() => ({ stdout: '{"token":"FlyV1 fm2_not_real"}' }), { flyctl: "/usr/local/bin/flyctl" });
    expect(await flyctl(exec).createOrgToken("personal", "lunafold-setup", 8760)).toBe("FlyV1 fm2_not_real");
    expect(ran[0]).toMatchObject({
      cmd: "/usr/local/bin/flyctl",
      args: ["tokens", "create", "org", "--org", "personal", "--name", "lunafold-setup", "--expiry", "8760h", "--json"],
    });
    await expect(flyctl(fakeExec(() => ({ stdout: "oops" }), { fly: "/f" }).exec).createOrgToken("o", "n", 1)).rejects.toMatchObject({
      code: "flyctl_failed",
    });
    await expect(flyctl(fakeExec().exec).createOrgToken("o", "n", 1)).rejects.toMatchObject({ code: "flyctl_missing" });
  });
});

describe("iCloud Drive check", () => {
  it("one osascript asks macOS whether the path, symlinks resolved, is in iCloud Drive", async () => {
    const { exec, ran } = fakeExec(() => ({ stdout: "yes\n" }));
    expect(await icloud(exec).holds("/Users/o/Desktop/my notes")).toBe(true);
    expect(ran).toEqual([
      { cmd: "/usr/bin/osascript", args: ["-l", "JavaScript", "-e", UBIQUITOUS_JXA, "/Users/o/Desktop/my notes"], opts: { timeoutMs: 5_000 } },
    ]);
    expect(UBIQUITOUS_JXA).toContain("URLByResolvingSymlinksInPath");
    expect(UBIQUITOUS_JXA).toContain("NSURLIsUbiquitousItemKey");
  });
  it("no, a script error, a missing osascript or a timeout: not in iCloud Drive", async () => {
    for (const r of [{ stdout: "no\n" }, { code: 1, stderr: "execution error: Error: boom (-2700)" }, { code: 127 }, { code: 1 }]) {
      expect(await icloud(fakeExec(() => r).exec).holds("/x")).toBe(false);
    }
  });
  it.runIf(process.platform === "darwin")("the script runs on this Mac: a temp folder is not in iCloud Drive", async () => {
    const dir = mkdtempSync(join(tmpdir(), "lunafold-icloud-"));
    const real = nodeExec(process.env);
    const results: ExecResult[] = [];
    const exec: Exec = {
      ...real,
      run: async (cmd, args, opts) => {
        const r = await real.run(cmd, args, opts);
        results.push(r);
        return r;
      },
    };
    try {
      expect(await icloud(exec).holds(dir)).toBe(false);
      expect(results).toMatchObject([{ code: 0, stdout: "no\n" }]);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });
});

describe("downloader", () => {
  const stream = (chunks: number[], fail = false) =>
    new ReadableStream<Uint8Array>({
      start(c) {
        for (const n of chunks) c.enqueue(new Uint8Array(n).fill(1));
        if (fail) c.error(new Error("connection reset"));
        else c.close();
      },
    });
  const dl = (res: Response | Error) =>
    downloader(async (_url, init) => {
      expect(init.redirect).toBe("follow");
      expect(init.signal).toBeInstanceOf(AbortSignal);
      if (res instanceof Error) throw res;
      return res;
    });

  it("returns the whole body", async () => {
    expect(Array.from(await dl(new Response(stream([2, 3]))).download("https://x/a", 10))).toEqual([1, 1, 1, 1, 1]);
  });
  it("stops at the size limit, declared or streamed", async () => {
    await expect(dl(new Response("abcdef", { headers: { "content-length": "6" } })).download("https://x/a", 5)).rejects.toMatchObject({
      code: "download_too_large",
    });
    await expect(dl(new Response(stream([4, 4, 4]))).download("https://x/a", 10)).rejects.toMatchObject({ code: "download_too_large" });
  });
  it("HTTP errors, network errors and broken streams", async () => {
    const e404 = await dl(new Response("no", { status: 404 })).download("https://x/a", 10).catch((e: unknown) => e);
    expect(e404).toBeInstanceOf(ApiError);
    expect(e404).toMatchObject({ status: 404, retryable: false });
    await expect(dl(new Response("busy", { status: 503 })).download("https://x/a", 10)).rejects.toMatchObject({ retryable: true });
    await expect(dl(new TypeError("fetch failed")).download("https://x/a", 10)).rejects.toMatchObject({ status: 0, retryable: true });
    await expect(dl(new Response(stream([1], true))).download("https://x/a", 10)).rejects.toMatchObject({ status: 0, retryable: true });
  });
});

describe("node exec", () => {
  const exec = nodeExec({ PATH: "/usr/bin:/bin" });
  it("feeds stdin, captures output and exit code", async () => {
    expect(await exec.run("/bin/sh", ["-c", "cat; echo err >&2; exit 3"], { stdin: "in" })).toEqual({ code: 3, stdout: "in", stderr: "err\n" });
  });
  it("uses only the given environment", async () => {
    const r = await exec.run("/usr/bin/env", [], { env: { ONLY: "1" } });
    expect(r.stdout).toBe("ONLY=1\n");
  });
  it("a program setup starts gets setup's environment without the agents' and Cloudflare's credentials (D-359)", async () => {
    const kept = { PATH: "/usr/bin:/bin", HOME: "/Users/o", SSH_AUTH_SOCK: "/tmp/agent.sock", GH_TOKEN: "gho_not_real" };
    const secret = { ANTHROPIC_API_KEY: "a", ANTHROPIC_AUTH_TOKEN: "b", CLAUDE_CODE_OAUTH_TOKEN: "c", OPENAI_API_KEY: "d", CODEX_API_KEY: "e", CLOUDFLARE_API_TOKEN: "f", GEMINI_API_KEY: "g" };
    const r = await nodeExec({ ...kept, ...secret, UNSET: undefined }).run("/usr/bin/env", []);
    expect(r.stdout.trim().split("\n").sort()).toEqual(Object.entries(kept).map(([k, v]) => `${k}=${v}`).sort());
    expect(childEnv({ ...kept, ...secret })).toEqual(kept);
  });
  it("a missing command is exit 127; a timeout kills the child", async () => {
    expect((await exec.run("/nonexistent/cmd", [])).code).toBe(127);
    const r = await exec.run("/bin/sleep", ["5"], { timeoutMs: 100 });
    expect(r.code).not.toBe(0);
  });
  it("which looks on PATH", async () => {
    expect(["/usr/bin/sh", "/bin/sh"]).toContain(await exec.which("sh"));
    expect(await exec.which("definitely-not-a-command-c2")).toBeNull();
    expect(await exec.which("/bin/sh")).toBe("/bin/sh");
  });
  it("a setup error keeps its code and hint", () => {
    const e = new SetupError("x", "m", "h");
    expect([e.code, e.message, e.hint]).toEqual(["x", "m", "h"]);
  });
});

const temps: string[] = [];
const left: number[] = [];
/** A real path: macOS gives its temporary folder by a link. */
const tempDir = () => {
  const d = realpathSync(mkdtempSync(join(tmpdir(), "lunafold-c2-test-")));
  temps.push(d);
  return d;
};
afterEach(() => {
  vi.unstubAllEnvs();
  vi.restoreAllMocks();
  for (const pid of left.splice(0)) if (alive(pid)) process.kill(pid, "SIGKILL");
  for (const d of temps.splice(0)) rmSync(d, { recursive: true, force: true });
});
const alive = (pid: number): boolean => {
  try {
    return process.kill(pid, 0);
  } catch {
    return false;
  }
};

describe("programs that end when the run does", () => {
  const SH = { PATH: "/usr/bin:/bin" };
  /** Starts a script that prints the number of a process it started, and answers when it has. */
  async function started(exec: Exec, script: string, opts: { signal?: AbortSignal; timeoutMs?: number } = {}) {
    let done!: Promise<ExecResult>;
    const pid = await new Promise<number>((resolve) => {
      done = exec.run("/bin/sh", ["-c", script], { ...opts, onOutput: (text) => resolve(Number(text)) });
    });
    left.push(pid);
    expect(alive(pid)).toBe(true);
    return { pid, done };
  }
  const WITH_CHILD = "/bin/sleep 60 & echo $!; wait";
  // The child holds no pipe of its parent and takes no SIGTERM, which its parent does.
  const STUBBORN = "(trap '' TERM; exec /bin/sleep 60 >/dev/null 2>&1) & sleep 0.2; echo $!; wait";

  it("a stop takes a program and what it started, and answers when both are gone", async () => {
    const stop = new AbortController();
    const { pid, done } = await started(nodeExec(SH), WITH_CHILD, { signal: stop.signal });
    stop.abort();
    expect(await done).toMatchObject({ stopped: true });
    expect(alive(pid)).toBe(false);
  });

  it("a program that comes after the stop does not start", async () => {
    const dir = tempDir();
    const r = await nodeExec(SH).run("/usr/bin/touch", [join(dir, "ran")], { signal: AbortSignal.abort() });
    expect(r).toMatchObject({ stopped: true });
    expect(existsSync(join(dir, "ran"))).toBe(false);
  });

  it("a time limit takes what it started too", async () => {
    const { pid, done } = await started(nodeExec(SH), WITH_CHILD, { timeoutMs: 2_000 });
    expect(await done).toMatchObject({ timedOut: true });
    expect(alive(pid)).toBe(false);
  });

  it("the end of the run waits for a child that outlives its parent and does not listen", async () => {
    const exec = nodeExec(SH);
    const [one, other] = await Promise.all([started(exec, STUBBORN), started(exec, WITH_CHILD)]);
    await exec.stopAll();
    expect([alive(one.pid), alive(other.pid)]).toEqual([false, false]);
    expect((await Promise.all([one.done, other.done])).map((r) => r.code)).toEqual([1, 1]);
  });

  it("one that is on its way out is still there: macOS answers EPERM for its group", async () => {
    const exec = nodeExec(SH);
    await started(exec, WITH_CHILD);
    const kill = process.kill.bind(process);
    let looks = 0;
    const signals = vi.spyOn(process, "kill").mockImplementation((pid, signal) => {
      if (signal !== 0 || ++looks > 3) return kill(pid, signal);
      throw Object.assign(new Error("kill EPERM"), { code: "EPERM" });
    });
    await exec.stopAll();
    expect(looks).toBeGreaterThan(3);
    // And it was gone in time: nobody had to be killed.
    expect(signals).not.toHaveBeenCalledWith(expect.anything(), "SIGKILL");
  });

  it("after the end only the work that ends the run starts a program", async () => {
    const exec = nodeExec(SH);
    await exec.stopAll();
    const dir = tempDir();
    const late = vi.fn();
    void exec.run("/usr/bin/touch", [join(dir, "late")]).then(late);
    expect((await ending(() => exec.run("/usr/bin/touch", [join(dir, "sign-out")]))).code).toBe(0);
    await new Promise((r) => setTimeout(r, 100));
    expect(late).not.toHaveBeenCalled();
    expect([existsSync(join(dir, "late")), existsSync(join(dir, "sign-out"))]).toEqual([false, true]);
  });

  it("a browser is let go: it holds up nobody, and the end of the run leaves it open", async () => {
    const exec = nodeExec(SH);
    const file = join(tempDir(), "pid");
    const answer = exec.run("/bin/sh", ["-c", `echo $$ > ${file}; exec /bin/sleep 60`], { letGoAfterMs: 500 });
    const pid = await vi.waitFor(() => {
      const started = Number(existsSync(file) && readFileSync(file, "utf8"));
      expect(started).toBeGreaterThan(0);
      return started;
    }, 10_000);
    left.push(pid);
    // Also when Ctrl-C comes right after the page opened.
    await exec.stopAll();
    expect(await answer).toMatchObject({ code: 0 });
    expect(alive(pid)).toBe(true);
  });

  it("one that cannot open the page says so at once", async () => {
    expect((await nodeExec(SH).run("/bin/sh", ["-c", "exit 3"], { letGoAfterMs: 60_000 })).code).toBe(3);
    expect((await nodeExec(SH).run("/nonexistent/xdg-open", [], { letGoAfterMs: 60_000 })).code).toBe(127);
  });

  it("a Ctrl-C while a program has the terminal is that program's, also when it comes again a moment later", async () => {
    const program = () => nodeExec(SH).run("/bin/sh", ["-c", "exit 0"], { inherit: true });
    // It ended by itself: the next Ctrl-C is setup's at once.
    await program();
    expect(meantForAnother()).toBe(false);
    const running = program();
    expect(meantForAnother()).toBe(true);
    await running;
    expect(meantForAnother()).toBe(true);
    await vi.waitFor(() => expect(meantForAnother()).toBe(false), { timeout: 5_000 });
  });
});

describe("a project's own programs", () => {
  const NAMES = ["claude", "codex", "git", "gh", "open", "xdg-open", "ssh", "npm", "node", "systemctl"];

  /** A folder of programs that write down that they ran, and with what. */
  function programs(dir: string, names = NAMES): string {
    mkdirSync(dir, { recursive: true });
    for (const name of names) writeFileSync(join(dir, name), `#!/bin/sh\necho "$0 $*" >> "$RAN"\n`, { mode: 0o755 });
    return dir;
  }

  /** What `npx` in a project makes of the PATH, and the owner's own programs behind it. */
  function computer() {
    const root = tempDir();
    const linked = join(root, "dev");
    const planted = [
      programs(join(root, ".npm", "_npx", "5b2f7c0a", "node_modules", ".bin")),
      programs(join(linked, "app", "node_modules", ".bin")),
      programs(join(root, "node_modules", ".bin")),
    ];
    const inFolder = programs(join(linked, "app", "bin"));
    const own = programs(join(root, "own"));
    const ran = join(root, "ran");
    writeFileSync(ran, "");
    const PATH = [...planted, inFolder, own, "/usr/bin", "/bin"].join(":");
    return { linked, own, env: { PATH, RAN: ran, HOME: root }, ran: () => readFileSync(ran, "utf8").trim().split("\n") };
  }

  it("never run: not by name, not from another program, not with an environment of its own, and nobody finds them", async () => {
    const { linked, own, env, ran } = computer();
    const exec = nodeExec(env, () => linked);
    for (const name of NAMES) {
      expect(await exec.which(name)).toBe(join(own, name));
      expect((await exec.run(name, ["a"])).code).toBe(0);
      expect((await exec.run("/bin/sh", ["-c", `${name} b`])).code).toBe(0);
      expect((await exec.run(name, ["c"], { env })).code).toBe(0);
    }
    expect(ran()).toEqual(NAMES.flatMap((name) => ["a", "b", "c"].map((arg) => `${join(own, name)} ${arg}`)));
  });

  it("the linked folder counts from the moment it is known", async () => {
    const { linked, own, env } = computer();
    let folder: string | undefined;
    const exec = nodeExec(env, () => folder);
    expect(await exec.which("git")).toBe(join(linked, "app", "bin", "git"));
    folder = linked;
    expect(await exec.which("git")).toBe(join(own, "git"));
  });

  it("setup's own tools take the same way", async () => {
    const { linked, own, env, ran } = computer();
    for (const [name, value] of Object.entries(env)) vi.stubEnv(name, value);
    const io = realIo("1.2.3", { linked: () => linked });
    expect(await io.gh.available()).toBe(true);
    await io.gh.authenticated();
    await io.ssh.runScript("build-box", "true");
    expect(await io.npm.which()).toBe(join(own, "npm"));
    await io.npm.run(["ci"], { env, cwd: linked, timeoutMs: 10_000 });
    await linux.open(io.exec, "https://hub.example/");
    expect(ran()).toEqual([
      `${join(own, "gh")} auth status`,
      `${join(own, "ssh")} -T -a -k -x -o ClearAllForwardings=yes -- build-box sh -s`,
      `${join(own, "npm")} ci`,
      `${join(own, "xdg-open")} https://hub.example/`,
    ]);
  });
});

describe("browser", () => {
  const link = "https://hub.example/#code=abc";
  const of = (exec: Exec, env: Record<string, string>, on = linux, fs = new FakeFs()) => browser({ exec, fs, home: "/home/sam" }, env, on);
  it("a Mac opens it with its own program, by its full path", async () => {
    const { exec, ran } = fakeExec();
    expect(await of(exec, {}, darwin).open(link)).toBe(true);
    expect(ran).toEqual([{ cmd: "/usr/bin/open", args: [link], opts: {} }]);
    expect(await of(fakeExec(() => ({ code: 1 })).exec, {}, darwin).open(link)).toBe(false);
  });

  it("Linux opens it only where there is a screen, and lets the browser go", async () => {
    const { exec, ran } = fakeExec();
    expect(await of(exec, { DISPLAY: "", TERM: "xterm" }).open(link)).toBe(false);
    expect(ran).toEqual([]);
    expect(await of(exec, { DISPLAY: ":0" }).open(link)).toBe(true);
    expect(await of(exec, { WAYLAND_DISPLAY: "wayland-0" }).open(link)).toBe(true);
    expect(ran.map((r) => [r.cmd, r.args, r.opts.letGoAfterMs])).toEqual(Array(2).fill(["xdg-open", [link], 3_000]));
  });

  // Every user of a computer can read the arguments of its programs, and this link makes its first user the hub's owner.
  it("a link that is a secret stands among no program's arguments", async () => {
    const mac = fakeExec();
    expect(await of(mac.exec, {}, darwin).openSecret(link)).toBe(true);
    expect(mac.ran).toEqual([{ cmd: "/usr/bin/osascript", args: ["-"], opts: { stdin: `open location "${link}"\n` } }]);
    expect(await of(fakeExec(() => ({ code: 1 })).exec, {}, darwin).openSecret(link)).toBe(false);

    const { exec, ran } = fakeExec();
    const fs = new FakeFs();
    expect(await of(exec, {}, linux, fs).openSecret(link)).toBe(false);
    expect([ran, [...fs.files.keys()]]).toEqual([[], []]);
    expect(await of(exec, { DISPLAY: ":0" }, linux, fs).openSecret(`${link}&"<>`)).toBe(true);
    const [page = ""] = ran[0]?.args ?? [];
    expect(ran.map((r) => [r.cmd, r.args.length])).toEqual([["xdg-open", 1]]);
    expect(page).toMatch(/^\/home\/sam\/.*lunafold\.html$/);
    expect(fs.files.get(page)?.mode).toBe(0o600);
    expect(fs.text(page)).toContain(`url=${link}&#38;&#34;&#60;&#62;"`);
  });

  it("the person is at this computer only when it has a screen and nobody came over SSH", () => {
    const here = (env: Record<string, string>, on = linux) => of(fakeExec().exec, env, on).here;
    expect([here({ DISPLAY: ":0" }), here({}), here({ DISPLAY: "localhost:10", SSH_CONNECTION: "a 1 b 22" })]).toEqual([true, false, false]);
    expect([here({}, darwin), here({ SSH_TTY: "/dev/ttys001" }, darwin)]).toEqual([true, false]);
  });
});

describe("a program built from a checkout", () => {
  it.each([["darwin", "1"], ["linux", "0"]] as const)("on %s it is built as a release is: CGO_ENABLED=%s", async (os, cgo) => {
    const { exec, ran } = fakeExec();
    await goBuilder(exec, { PATH: "/usr/bin" }, os).buildLaptopBinary("/src/lunafold", "/tmp/out");
    expect(ran[0]).toEqual({ cmd: "go", args: ["build", "-o", "/tmp/out", "./cmd/lunafold"], opts: { cwd: "/src/lunafold/app", env: { PATH: "/usr/bin", CGO_ENABLED: cgo } } });
  });
  it("on a PC both have the icon beside the clock, and the one that starts at sign-in has no window", async () => {
    const { exec, ran } = fakeExec();
    for (const name of WINDOWS_PROGRAMS) await goBuilder(exec, { PATH: "/usr/bin" }, "windows").buildLaptopBinary("/src/lunafold", `/tmp/${name}`);
    expect(ran.map((r) => [r.args, r.opts?.env])).toEqual([
      [["build", "-tags", "lunafold_tray", "-o", "/tmp/lunafold.exe", "./cmd/lunafold"], { PATH: "/usr/bin", CGO_ENABLED: "0" }],
      [["build", "-tags", "lunafold_tray", "-ldflags", "-H=windowsgui", "-o", "/tmp/lunafoldw.exe", "./cmd/lunafold"], { PATH: "/usr/bin", CGO_ENABLED: "0" }],
    ]);
  });
});
