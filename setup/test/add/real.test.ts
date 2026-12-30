// The real half of the command, with stand-ins for ssh and for the installed lunafold. No server, no account, no home.
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, statSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { type AddIo, type AddSetup, DEFAULTS, nodeAddIo, type SshCall } from "../../src/add/io.ts";
import { IMAGE } from "./world.ts";

const SECRETS = { ANTHROPIC_API_KEY: "sk-ant-api03-not-for-a-child", CLOUDFLARE_API_TOKEN: "not-for-a-child" };
let home: string;
let stop: AbortController;
/** What a stand-in was started with, one argument a line. */
const started = (name: string): string[][] =>
  existsSync(join(home, `${name}.log`))
    ? readFileSync(join(home, `${name}.log`), "utf8")
        .split("\0\n")
        .slice(0, -1)
        .map((call) => call.split("\0"))
    : [];

/** A stand-in: it writes down its arguments and its environment, then does `body`. */
function standIn(path: string, body: string): void {
  mkdirSync(join(path, ".."), { recursive: true });
  const name = path.split("/").at(-1);
  writeFileSync(path, `#!/bin/sh\nprintf '%s\\0' "$@" >> '${home}/${name}.log'\necho >> '${home}/${name}.log'\nenv > '${home}/${name}.env'\n${body}\n`);
  chmodSync(path, 0o755);
}
const ssh = (body: string) => standIn(join(home, "bin", "ssh"), body);
const lunafold = (body: string) => standIn(join(home, ".lunafold", "bin", "lunafold"), body);

function io(options: AddSetup["options"] = {}, root = join(home, "package")): AddIo {
  const screen = { terminal: false, line: () => undefined, wait: () => () => undefined, ask: async () => null, raw: () => undefined };
  const env = { HOME: home, PATH: `${join(home, "bin")}:/usr/bin:/bin`, LUNAFOLD_SESSIONS: "on", ...SECRETS };
  return nodeAddIo({ interrupted: stop.signal, env, platform: process.platform, home, pid: process.pid, root, options }, screen);
}

beforeEach(() => {
  home = realpathSync(mkdtempSync(join(tmpdir(), "lunafold-add-")));
  mkdirSync(join(home, ".lunafold"));
  stop = new AbortController();
});
afterEach(() => {
  stop.abort();
  rmSync(home, { recursive: true, force: true });
});

/** One call, with all that it told and how long it took. */
async function call(options: Omit<SshCall, "args"> = {}, args = ["sam@build-box", "sh -s"]) {
  const since = performance.now();
  let text = "";
  const end = await io().ssh({ args, ...options, onOutput: (more) => ((text += more), options.onOutput?.(more) ?? false) });
  return { ...end, text, ms: performance.now() - since };
}

describe("a call of ssh", () => {
  it("passes on the arguments, the script and the answer as they are, and no secret of this computer", async () => {
    ssh("cat; echo oops >&2; exit 7");
    const script = "echo 'a b' \"$HOME\"\n\u00e9\n";
    expect(await call({ stdin: script }, ["-T", "--", "sam@build-box", "sh -s; true"])).toMatchObject({ status: 7, errors: "oops\n", text: script });
    expect(started("ssh")).toEqual([["-T", "--", "sam@build-box", "sh -s; true"]]);
    const env = readFileSync(join(home, "ssh.env"), "utf8");
    expect(env).toContain("PATH=");
    expect(env).not.toContain("not-for-a-child");
  });

  it("has nothing to ask on: no terminal and an empty stdin", async () => {
    ssh("cat; if (: < /dev/tty) 2> /dev/null; then echo asks; else echo quiet; fi");
    expect(await call()).toMatchObject({ status: 0, text: "quiet\n" });
  });

  it("says so when there is no ssh", async () => {
    expect(await call()).toMatchObject({ status: expect.toBeOneOf([null, 255]) });
  });

  it("does not mind a server that reads nothing", async () => {
    ssh("exec < /dev/null; echo no thanks");
    expect(await call({ stdin: "x".repeat(4_000_000) })).toMatchObject({ status: 0, text: "no thanks\n" });
  });

  it("ends one that says nothing, and one that does not want to end", async () => {
    ssh("exec sleep 60");
    expect(await call({ limitMs: 200 })).toMatchObject({ status: null, text: "", ms: expect.toSatisfy((ms: number) => ms < 2000) });
    ssh("trap '' TERM; echo here; while :; do sleep 0.1; done");
    expect(await call({ limitMs: 500 })).toMatchObject({ status: null, text: "here\n", ms: expect.toSatisfy((ms: number) => ms > 2400 && ms < 6000) });
  });

  it("reads no more than it needs of one that never stops talking", async () => {
    ssh("exec yes 'no report'");
    let read = 0;
    const end = await call({ onOutput: (text) => (read += text.length) > DEFAULTS.addReplyMaxBytes });
    expect(end).toMatchObject({ status: null, ms: expect.toSatisfy((ms: number) => ms < 5000) });
    expect(read).toBeLessThan(DEFAULTS.addReplyMaxBytes + 100_000);
  });

  it("keeps the end of what ssh said itself, however much it is", async () => {
    ssh("yes noise | head -c 3000000 >&2; echo 'Permission denied (publickey).' >&2; exit 255");
    const end = await call();
    expect(end.status).toBe(255);
    expect(end.errors).toMatch(/Permission denied \(publickey\)\.\n$/);
    expect(end.errors.length).toBeLessThanOrEqual(4096);
  });

  it("does not wait for a pipe that its shared connection keeps", async () => {
    ssh("echo done; sleep 5 &");
    expect(await call()).toMatchObject({ status: 0, text: "done\n", ms: expect.toSatisfy((ms: number) => ms < 3000) });
  });

  it("stops at Ctrl-C, says nothing after it, and still closes the connection", async () => {
    ssh("trap 'echo late; exit 0' TERM; echo first; while :; do sleep 0.05; done");
    const told: string[] = [];
    const end = await call({
      onOutput: (text) => {
        told.push(text);
        setTimeout(() => stop.abort(), 10);
        return false;
      },
    });
    expect(end).toMatchObject({ status: null, text: "first\n" });
    expect(told).toEqual(["first\n"]);
    ssh("exit 0");
    expect(await call({}, ["-O", "exit", "--", "sam@build-box"])).toMatchObject({ status: 0 });
  });
});

describe("the installed program", () => {
  const ANSWER = { hub: "https://moon.example.workers.dev", connects: ["server"] };

  it("reads the server's key, and says only whether it did", async () => {
    lunafold("echo 'cannot reach it' >&2; exit 1");
    expect(await io().trust("sam@build-box", null)).toBe(false);
    expect(started("lunafold")).toEqual([["values", "trust", "--ssh", "sam@build-box"]]);
    // Through the add's own connection: a server with a password asks for it once.
    lunafold('env > "$HOME/lunafold.env"');
    expect(await io().trust("sam@build-box", "/s/m1")).toBe(true);
    expect(readFileSync(join(home, "lunafold.env"), "utf8")).toContain("LUNAFOLD_SSH_SOCKET=/s/m1\n");
  });

  it("is asked with its own arguments, and gets no secret", async () => {
    writeFileSync(join(home, ".lunafold", "config.json"), "{}");
    lunafold(`case $2 in --hub) echo '${JSON.stringify(ANSWER)}' ;; --code) echo '{"code":"abc"}' ;; --whole-folder) echo '{}' ;; esac`);
    expect(await io().hub()).toEqual(ANSWER);
    expect(await io().code("Build box", "sam@build-box")).toEqual({ code: "abc" });
    expect(await io().wholeFolder("dev_01m2h6rpe8nq3q1hhw4qwhkr9d")).toEqual({});
    await io().stopped("add_01mc4y8n7q2r5s8t1v4w7x0y3z");
    expect(await io().login("claude", "sam@build-box", "/s/m1")).toBe(true);
    expect(started("lunafold")).toEqual([
      ["add", "--hub"],
      ["add", "--code", "--name", "Build box", "--address", "sam@build-box", "--agreed"],
      ["add", "--whole-folder", "dev_01m2h6rpe8nq3q1hhw4qwhkr9d"],
      ["add", "--stopped", "add_01mc4y8n7q2r5s8t1v4w7x0y3z"],
      ["agent", "login", "claude", "--on", "sam@build-box", "--if-needed"],
    ]);
    const env = readFileSync(join(home, "lunafold.env"), "utf8");
    expect(env).not.toContain("not-for-a-child");
    expect(env).toContain("LUNAFOLD_SSH_SOCKET=/s/m1\n");
  });

  it("is not there, or belongs to no hub yet", async () => {
    expect(await io().hub()).toEqual({ error: { code: "not_set_up", message: "" } });
    lunafold("exit 0");
    expect(await io().hub()).toEqual({ error: { code: "not_set_up", message: "" } });
    expect(started("lunafold")).toEqual([]);
  });

  it.each([
    ["its own words", `echo '{"error":{"code":"no_hub","message":"away"}}'; exit 1`, { code: "no_hub", message: "away" }],
    ["an older one", "echo 'unknown command: add' >&2; exit 2", { code: "old_program", message: "" }],
    ["no JSON", "echo hello; echo 'first' >&2; echo 'last words' >&2", { code: "no_answer", message: "last words" }],
    ["another JSON", "echo '{\"hub\":7}'", { code: "no_answer", message: "the program lunafold gave no answer" }],
    ["null", "echo null; exit 1", { code: "no_answer", message: "the program lunafold gave no answer" }],
    ["a crash", "kill -9 $$", { code: "no_answer", message: "the program lunafold gave no answer" }],
  ])("fails with %s", async (_, body, error) => {
    writeFileSync(join(home, ".lunafold", "config.json"), "{}");
    lunafold(body);
    expect(await io().hub()).toEqual({ error });
  });

  it("is asked once more when a night was in between", async () => {
    writeFileSync(join(home, ".lunafold", "config.json"), "{}");
    lunafold(`[ -e '${home}/night' ] && echo '${JSON.stringify(ANSWER)}' && exit\ntouch '${home}/night'\nexec sleep 60`);
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      const asked = io().hub();
      await vi.waitFor(() => expect(existsSync(join(home, "night"))).toBe(true));
      vi.advanceTimersByTime(2 * DEFAULTS.setupHttpTimeoutMs);
      let answer: unknown;
      void asked.then((a) => (answer = a));
      // Each look lets the clock go on, by which setup waits until the first one is gone.
      await vi.waitFor(() => expect(answer).toEqual(ANSWER), { timeout: 15_000 });
      expect(started("lunafold").length).toBe(2);
    } finally {
      vi.useRealTimers();
    }
  });

  it("tells whether the sign-in happened", async () => {
    lunafold("exit 1");
    expect(await io().login("claude", "build-box", null)).toBe(false);
    expect(readFileSync(join(home, "lunafold.env"), "utf8")).not.toContain("LUNAFOLD_SSH_SOCKET");
  });
});

describe("setup's files", () => {
  const state = () => join(home, ".lunafold", "setup-state.json");

  it("keep what `init` wrote, and get the fields of a server", async () => {
    writeFileSync(state(), JSON.stringify({ version: 1, account: "moon", own: { mode: "one-liner" }, credential: { kind: "old", setAt: 1 }, done: { deployed: 5 } }));
    const record = await io().record.read();
    expect(record).toEqual({ own: { mode: "one-liner" }, credential: { kind: "old", setAt: 1 }, done: {} });
    const own = { mode: "ssh", host: "sam@build-box", image: IMAGE, signIn: "wanted" as const };
    const servers = [{ host: "sam@build-box", deviceId: "dev_1" }, { host: "sam@attic", deviceId: "dev_2" }];
    await io().record.write({ machine: { provider: "own", name: "build-box" }, own, servers, done: { machineSecrets: 7 } });
    expect(JSON.parse(readFileSync(state(), "utf8"))).toEqual({
      version: 1,
      account: "moon",
      machine: { provider: "own", name: "build-box" },
      own,
      servers,
      done: { deployed: 5, machineSecrets: 7 },
    });
    expect((await io().record.read()).servers).toEqual(servers);
    expect(statSync(state()).mode & 0o777).toBe(0o600);
  });

  it("are made when there are none, and never written over when they cannot be read", async () => {
    expect(await io().record.read()).toEqual({ done: {} });
    await io().record.write({ done: { machineSecrets: 7 } });
    expect(JSON.parse(readFileSync(state(), "utf8"))).toEqual({ version: 1, done: { machineSecrets: 7 } });
    writeFileSync(state(), "{ half");
    await expect(io().record.read()).rejects.toThrow("is no JSON");
    await expect(io().record.write({ done: {} })).rejects.toThrow("is no JSON");
    expect(readFileSync(state(), "utf8")).toBe("{ half");
  });

  it("have one lock, which a setup that has ended loses", async () => {
    const lock = join(home, ".lunafold", "setup.lock");
    // The parent of this process lives as long as the test.
    writeFileSync(lock, JSON.stringify({ pid: process.ppid, startedAt: 1 }));
    expect(await io().lock()).toBeNull();
    writeFileSync(lock, JSON.stringify({ pid: 2 ** 30, startedAt: 1 }));
    const release = await io().lock();
    expect(JSON.parse(readFileSync(lock, "utf8"))).toMatchObject({ pid: process.pid });
    await release?.();
    expect(existsSync(lock)).toBe(false);
  });

  it("have a folder for the connection, empty and for this user alone", async () => {
    const old = join(home, ".lunafold", "ssh", "left-over");
    mkdirSync(join(old, ".."), { mode: 0o755 });
    writeFileSync(old, "");
    expect(await io().sockets()).toBe(join(home, ".lunafold", "ssh"));
    expect(existsSync(old)).toBe(false);
    expect(statSync(join(home, ".lunafold", "ssh")).mode & 0o777).toBe(0o700);
  });
});

describe("what this version installs", () => {
  const put = (path: string, text: string) => (mkdirSync(join(home, path, ".."), { recursive: true }), writeFileSync(join(home, path), text));

  it("comes from the package", async () => {
    put("package/assets/deploy/install.sh", "packed\n");
    await expect(io().release()).rejects.toThrow(/names no server image.*--dev <repo> and --image/);
    put("package/release-digests.json", JSON.stringify({ image: { reference: IMAGE } }));
    // A copy without gpu.sh adds servers without their GPU.
    expect(await io().release()).toEqual({ script: "packed\n", gpu: "", image: IMAGE });
    put("package/assets/deploy/gpu.sh", "packed gpu\n");
    expect(await io().release()).toEqual({ script: "packed\n", gpu: "packed gpu\n", image: IMAGE });
  });

  it("comes from a checkout with --dev", async () => {
    await expect(io({ dev: join(home, "repo"), image: IMAGE }).release()).rejects.toThrow("no install.sh");
    put("repo/deploy/install.sh", "checkout\n");
    put("repo/deploy/gpu.sh", "gpu of the checkout\n");
    expect(await io({ dev: join(home, "repo"), image: IMAGE }).release()).toEqual({ script: "checkout\n", gpu: "gpu of the checkout\n", image: IMAGE });
    await expect(io({ dev: join(home, "repo") }).release()).rejects.toThrow("names no server image");
  });
});
