import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { ApiError, SetupError } from "../../src/errors.ts";
import { childEnv, nodeExec } from "../../src/io/exec.ts";
import { downloader, flyctl, gh, icloud, launchd, lunafoldCli, ssh, UBIQUITOUS_JXA, validateSshHost } from "../../src/io/tools.ts";
import type { Exec, ExecResult } from "../../src/io/types.ts";
import { fakeExec } from "../helpers/fake-exec.ts";

const DEVICE_TOKEN = "lfd_test_not_real";

describe("lunafold CLI calls", () => {
  it("keychain set reads the device token from stdin only", async () => {
    const { exec, ran } = fakeExec();
    await lunafoldCli(exec).keychainSetDeviceToken("/b/lunafold", DEVICE_TOKEN);
    expect(ran[0]).toMatchObject({ cmd: "/b/lunafold", args: ["keychain", "set", "device-token"], opts: { stdin: DEVICE_TOKEN } });
    expect(ran[0]?.args.join(" ")).not.toContain(DEVICE_TOKEN);
  });
  it("failures become setup errors; doctor reports its exit status", async () => {
    const bad = lunafoldCli(fakeExec(() => ({ code: 1, stderr: "denied" })).exec);
    await expect(bad.keychainSetDeviceToken("/b", DEVICE_TOKEN)).rejects.toMatchObject({ code: "keychain_failed" });
    await expect(bad.hooksInstall("/b")).rejects.toMatchObject({ code: "hooks_failed" });
    expect(await bad.doctor("/b")).toBe(false);
    expect(await lunafoldCli(fakeExec().exec).doctor("/b")).toBe(true);
  });
  it("machine status: the router's MachineStatus through the CLI, null when it cannot be read (D-339)", async () => {
    const { exec, ran } = fakeExec(() => ({ stdout: '{"provider":"own","state":"ready","deviceId":"dev_x"}\n' }));
    expect(await lunafoldCli(exec).machineStatus("/b/lunafold")).toMatchObject({ provider: "own", state: "ready" });
    // Bounded: setup asks in a loop that must end (a CLI that hangs on a dead route ends after setupHttpTimeoutMs).
    expect(ran[0]).toMatchObject({ cmd: "/b/lunafold", args: ["machine", "status", "--json"], opts: { timeoutMs: DEFAULTS.setupHttpTimeoutMs } });
    expect(await lunafoldCli(fakeExec(() => ({ code: 1, stderr: "router unreachable" })).exec).machineStatus("/b")).toBeNull();
    expect(await lunafoldCli(fakeExec(() => ({ code: 143, timedOut: true })).exec).machineStatus("/b")).toBeNull();
    expect(await lunafoldCli(fakeExec(() => ({ stdout: "cloud machine: ready" })).exec).machineStatus("/b")).toBeNull();
  });
  it("agent login: on the owner's terminal, never captured; signed in is exit 0 (agents.md §3.10)", async () => {
    const { exec, ran } = fakeExec();
    for (const ifNeeded of [false, true]) expect(await lunafoldCli(exec).agentLogin("/b/lunafold", "me@box", ifNeeded)).toBe(true);
    const args = ["agent", "login", "claude", "--on", "me@box"];
    expect(ran).toEqual([args, [...args, "--if-needed"]].map((a) => ({ cmd: "/b/lunafold", args: a, opts: { inherit: true } })));
    for (const code of [1, 2, 127, 255]) expect(await lunafoldCli(fakeExec(() => ({ code })).exec).agentLogin("/b", "box", true)).toBe(false);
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
    await expect(launchd(fakeExec(() => ({ code: 5 })).exec, 501, clock).bootstrap("/p")).rejects.toMatchObject({ code: "launchd_failed" });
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
      which: real.which,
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
