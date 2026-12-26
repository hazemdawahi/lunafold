// The parts of setup that differ on a Windows PC, each by itself: how a program is started, npm, the keys, words and paths.
import { EventEmitter } from "node:events";
import { dirname, join } from "node:path/win32";
import { PassThrough } from "node:stream";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { childEnv, nodeExec } from "../../src/io/exec.ts";
import { npmCli } from "../../src/io/tools.ts";
import { wranglerEnv } from "../../src/io/wrangler.ts";
import { safePlace } from "../../src/join/place.ts";
import { npmEnv } from "../../src/lib/adapter.ts";
import { asCommand, onPath, tilde, typed } from "../../src/lib/shell-path.ts";
import { within } from "../../src/run/folder.ts";
import { terminalKeys } from "../../src/ui/keys.ts";
import { forHere, lay } from "../../src/ui/look.ts";
import { fakeExec } from "../helpers/fake-exec.ts";
import { FakeFs } from "../helpers/fake-fs.ts";
import { onWindowsHere, PC_BIN, PC_HOME } from "../helpers/windows-pc.ts";

const { spawned, disk } = vi.hoisted(() => ({ spawned: [] as { file: string; args: string[]; opts: Record<string, unknown> }[], disk: new Set<string>() }));
vi.mock("node:path", () => import("./paths.ts"));
vi.mock("node:child_process", () => ({
  spawn: (file: string, args: string[], opts: Record<string, unknown>) => {
    spawned.push({ file, args, opts });
    if (args.includes("blocked")) throw Object.assign(new Error("spawn UNKNOWN"), { code: "UNKNOWN", errno: -4094, syscall: "spawn" });
    const child = Object.assign(new EventEmitter(), { pid: 77, stdout: new PassThrough(), stderr: new PassThrough(), stdin: null, unref: () => undefined, kill: () => child.emit("close", null) });
    // taskkill ends at once; a program that is called "hangs" does not.
    if (!args.join(" ").includes("hangs")) setImmediate(() => child.emit("close", 0));
    return child;
  },
}));
vi.mock("node:fs", async (real) => ({
  ...(await real<typeof import("node:fs")>()),
  statSync: (path: string) => {
    if (!disk.has(path.toLowerCase())) throw Object.assign(new Error("ENOENT"), { code: "ENOENT" });
    return { isFile: () => true };
  },
  existsSync: (path: string) => disk.has(path.toLowerCase()),
}));
onWindowsHere();

const NODE = "C:\\Program Files\\nodejs";
const ENV = { SystemRoot: "C:\\Windows", Path: `${PC_HOME}\\dev\\app\\node_modules\\.bin;.;${NODE};C:\\Tools`, PATHEXT: ".EXE;.CMD", anthropic_api_key: "x", Cloudflare_Api_Token: "x" };
beforeEach(() => {
  spawned.length = 0;
  disk.clear();
  for (const path of [`${PC_HOME}\\dev\\app\\node_modules\\.bin\\git.exe`, "C:\\Tools\\git.exe", `${NODE}\\npm.cmd`]) disk.add(path.toLowerCase());
});

describe("a program that setup starts", () => {
  it("is named by its whole path, and never the one of a project", async () => {
    const exec = nodeExec(ENV);
    expect((await exec.run("git", ["status"])).code).toBe(0);
    expect(spawned).toMatchObject([{ file: "C:\\Tools\\git.exe", args: ["status"], opts: { detached: false, windowsHide: true, windowsVerbatimArguments: false } }]);
    const env = spawned[0]?.opts.env as Record<string, string>;
    expect(Object.keys(env).filter((name) => name.toUpperCase() === "PATH")).toEqual(["PATH"]);
    expect(env.PATH).toBe(`${NODE};C:\\Tools`);
    expect(await exec.which("git")).toBe("C:\\Tools\\git.exe");
    expect(await exec.which("gh")).toBeNull();
  });

  it("is not looked for where setup stands", async () => {
    expect(await nodeExec(ENV).run("gh", [])).toEqual({ code: 127, stdout: "", stderr: "gh was not found" });
    expect(spawned).toEqual([]);
  });

  it("that Windows blocks is one that did not start: Node throws there", async () => {
    expect(await nodeExec(ENV).run("git", ["blocked"])).toEqual({ code: 127, stdout: "", stderr: "spawn UNKNOWN" });
  });

  it("goes through cmd.exe only as a batch file, with nothing in it that is a command there", async () => {
    await nodeExec(ENV).run("npm", ["--version"]);
    expect(spawned).toMatchObject([{ file: "C:\\Windows\\System32\\cmd.exe", args: ["/d", "/s", "/c", `""${NODE}\\npm.cmd" "--version""`], opts: { windowsVerbatimArguments: true } }]);
    await expect(nodeExec(ENV).run("npm", ["a&calc"])).rejects.toMatchObject({ code: "unsafe_command" });
    expect(spawned).toHaveLength(1);
  });

  it("gets no key of an agent, in whatever case its name is", () => {
    expect(Object.keys(childEnv(ENV))).toEqual(["SystemRoot", "Path", "PATHEXT"]);
  });

  it("ends with all that it started", async () => {
    const r = await nodeExec(ENV).run("git", ["hangs"], { timeoutMs: 1 });
    expect(r).toMatchObject({ timedOut: true });
    expect(spawned[1]).toMatchObject({ file: "C:\\Windows\\System32\\taskkill.exe", args: ["/pid", "77", "/t", "/f"] });
  });

  it("does not hide the browser that it opens", async () => {
    await nodeExec(ENV).run("git", [], { letGoAfterMs: DEFAULTS.setupLinkOpenerMs });
    expect(spawned[0]?.opts.windowsHide).toBe(false);
  });
});

describe("npm and Cloudflare's tool", () => {
  it("npm is its own script, started by node", async () => {
    const opts = { env: {}, cwd: PC_HOME, timeoutMs: 1_000 };
    const beside = join(dirname(process.execPath), "node_modules", "npm", "bin", "npm-cli.js");
    disk.add(beside.toLowerCase());
    const { exec, ran } = fakeExec();
    await npmCli(exec, new FakeFs()).run(["ci"], opts);
    expect([ran[0]?.cmd, ran[0]?.args]).toEqual([process.execPath, [beside, "ci"]]);
  });

  it("get what Windows needs, and never the person's own settings", () => {
    const npm = npmEnv(ENV, PC_HOME, "C:\\T\\cache");
    expect(npm).toMatchObject({ SystemRoot: "C:\\Windows", USERPROFILE: PC_HOME, PATH: ENV.Path, npm_config_cache: "C:\\T\\cache" });
    const wrangler = wranglerEnv({ baseEnv: { ...ENV, PATH: ENV.Path }, apiToken: null, accountId: null, home: "C:\\T\\sign-in" }, "C:\\T");
    expect(wrangler).toMatchObject({ SystemRoot: "C:\\Windows", HOME: "C:\\T\\sign-in", USERPROFILE: "C:\\T\\sign-in", APPDATA: "C:\\T\\sign-in\\AppData\\Roaming" });
    expect(JSON.stringify([npm, wrangler])).not.toMatch(/api_?(?:key|token)/i);
  });
});

describe("Ctrl-C and Ctrl-Z", () => {
  it("Ctrl-C is told and kills nothing; Ctrl-Z does nothing", async () => {
    const kill = vi.spyOn(process, "kill").mockReturnValue(true);
    const heard = vi.fn();
    process.on("SIGINT", heard);
    const input = Object.assign(new PassThrough(), { isTTY: true, setRawMode: () => input }) as PassThrough & { setRawMode: (on: boolean) => unknown };
    const output = Object.assign(new PassThrough(), { isTTY: true, columns: 80, rows: 24 });
    const keys = terminalKeys({ input: input as unknown as NodeJS.ReadStream, output: output as unknown as NodeJS.WriteStream });
    const told = vi.fn();
    try {
      keys.listen(told);
      input.write("\u001a");
      await new Promise((r) => setImmediate(r));
      expect(heard).not.toHaveBeenCalled();
      input.write("\u0003");
      await vi.waitFor(() => expect(heard).toHaveBeenCalledTimes(1), { timeout: 5_000 });
      expect(told).toHaveBeenCalledWith("interrupt");
      expect(kill).not.toHaveBeenCalled();
    } finally {
      keys.close();
      process.off("SIGINT", heard);
      kill.mockRestore();
    }
  });
});

describe("words and paths", () => {
  it("every command starts with npx.cmd, which runs in PowerShell and in CMD", () => {
    expect(forHere("run `npx lunafold init`, `npx lunafold@latest`, npx --yes lunafold or npx wrangler delete")).toBe(
      "run `npx.cmd lunafold init`, `npx.cmd lunafold@latest`, npx.cmd --yes lunafold or npx.cmd wrangler delete",
    );
    expect(forHere(forHere("npx lunafold"))).toBe("npx.cmd lunafold");
    const look = { color: false, unicode: true, draws: true, background: null, columns: () => 80, rows: () => 24 };
    expect(lay(look, "`npx lunafold add`")).toEqual(["    `npx.cmd lunafold add`"]);
    // The command of another computer.
    expect(lay(look, "`npx\u00a0lunafold init`")).toEqual(["    `npx lunafold init`"]);
  });

  it("a path stands whole, with quotes that both shells read", () => {
    const dev = `${PC_HOME}\\dev`;
    expect(tilde(PC_HOME, dev)).toBe(dev);
    expect([typed(PC_HOME, dev), typed(PC_HOME, `${dev} two\\R&D`)]).toEqual([dev, `"${dev} two\\R&D"`]);
    // PowerShell would only print a path in quotes that stands first.
    expect([asCommand(PC_HOME, `${PC_BIN}\\lunafold.exe`), asCommand("C:\\Users\\Hü X", "C:\\Users\\Hü X\\a.exe")]).toEqual([`${PC_BIN}\\lunafold.exe`, '& "C:\\Users\\Hü X\\a.exe"']);
    expect(within("C:\\Users\\Owner\\Dev", "c:\\users\\owner\\dev\\app")).toBe(true);
    expect(within("C:\\Users\\Owner\\Dev", "C:\\Users\\Owner\\Dev-2")).toBe(false);
    expect(onPath(`C:\\x;"${PC_BIN.toUpperCase()}\\"`, PC_BIN)).toBe(true);
    expect(onPath("C:\\x;", PC_BIN)).toBe(false);
  });

  it.each(["dev/con", "dev/nul.txt", "a:b", "what?", "dev/end.", "dev/end ", "a|b"])("the hub's place %j is none: Windows makes no such folder", (place) => {
    expect(safePlace(place)).toBeNull();
  });
  it("another place is taken", () => {
    expect(safePlace("Dev/my projects/console")).toBe("Dev/my projects/console");
  });
});
