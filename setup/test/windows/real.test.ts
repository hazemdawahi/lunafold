// On a real Windows only: what the fake PC of the other tests takes for granted. It writes only in a folder of its own.
import { spawn } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { childEnv, nodeExec } from "../../src/io/exec.ts";
import { nodeFs } from "../../src/io/fs.ts";
import type { Exec, ExecResult } from "../../src/io/types.ts";
import { nativeArch, placeProgram, profileRoams, takePrograms } from "../../src/io/windows.ts";
import { npmCli } from "../../src/io/tools.ts";

const CLOCK = { now: () => Date.now(), sleep: (ms: number) => new Promise<void>((r) => setTimeout(r, ms)) };

describe.runIf(process.platform === "win32")("a real Windows", () => {
  let home = "";
  beforeAll(() => {
    home = mkdtempSync(join(tmpdir(), "lunafold setup "));
  });
  afterAll(() => rmSync(home, { recursive: true, force: true, maxRetries: 10, retryDelay: 200 }));
  const system = (name: string) => join(process.env["SystemRoot"] ?? "C:\\Windows", "System32", name);
  const folder = (name: string) => {
    mkdirSync(join(home, name));
    return join(home, name);
  };

  it("starts the program of the PATH, not the one of the folder it stands in", async () => {
    const [project, tools] = [folder("project"), folder("tools")];
    writeFileSync(join(project, "asks.cmd"), "@echo the project\r\n");
    writeFileSync(join(tools, "asks.cmd"), "@echo the PATH: %~1\r\n");
    const exec = nodeExec(process.env);
    const env = { ...childEnv(process.env), PATH: tools, Path: tools };
    const r = await exec.run("asks", ["two words"], { env, cwd: project, timeoutMs: 60_000 });
    expect([r.code, r.stdout.trim()]).toEqual([0, "the PATH: two words"]);
    expect((await exec.run("nobody-has-this", [], { env, cwd: project })).code).toBe(127);
  });

  it("ends a program with all that it started", async () => {
    const note = join(home, "pid");
    const child = `require("fs").writeFileSync(${JSON.stringify(note)}, String(process.pid)); setInterval(() => {}, 1000)`;
    const parent = `require("child_process").spawn(process.execPath, ["-e", ${JSON.stringify(child)}], { stdio: "inherit" }); setInterval(() => {}, 1000)`;
    const stop = new AbortController();
    const run = nodeExec(process.env).run(process.execPath, ["-e", parent], { signal: stop.signal });
    await expect.poll(() => existsSync(note) && readFileSync(note, "utf8"), { timeout: 60_000 }).toMatch(/^\d+$/);
    stop.abort();
    expect((await run).stopped).toBe(true);
    const pid = Number(readFileSync(note, "utf8"));
    await expect.poll(() => {
      try {
        return process.kill(pid, 0);
      } catch {
        return false;
      }
    }, { timeout: 30_000 }).toBe(false);
  }, 120_000);

  it("puts a new program in the place of one that runs, and takes both away once it ended", async () => {
    const bin = folder("bin");
    const program = join(bin, "lunafold.exe");
    copyFileSync(process.execPath, program);
    const runs = spawn(program, ["-e", "setInterval(() => {}, 1000)"], { stdio: "ignore", windowsHide: true });
    await new Promise((r) => runs.once("spawn", r));
    const next = readFileSync(system("where.exe"));
    await placeProgram(nodeFs(), CLOCK, program, next);
    expect(readFileSync(program).equals(next)).toBe(true);
    expect(readdirSync(bin)).toHaveLength(2);
    const ended = new Promise((r) => runs.once("close", r));
    runs.kill();
    await ended;
    expect(await takePrograms(nodeFs(), CLOCK, bin)).toBeNull();
    expect(readdirSync(bin)).toEqual([]);
  }, 120_000);

  it("writes a file whole, over one that is there, and a tree down to the disk", async () => {
    const fs = nodeFs();
    const tree = folder("tree");
    await fs.writeFileAtomic(join(tree, "a.json"), "1", 0o600);
    await fs.writeFileAtomic(join(tree, "a.json"), "2", 0o400);
    await fs.syncTree(tree);
    expect(readdirSync(tree)).toEqual(["a.json"]);
    expect(await fs.readText(join(tree, "a.json"))).toBe("2");
    await fs.remove(tree);
    expect(existsSync(tree)).toBe(false);
  });

  it("names its processor and starts npm", async () => {
    const exec = nodeExec(process.env);
    expect(["amd64", "arm64"]).toContain(await nativeArch({ exec, env: process.env }));
    const r = await npmCli(exec, nodeFs()).run(["--version"], { env: childEnv(process.env), cwd: home, timeoutMs: 120_000 });
    expect([r.code, r.stdout.trim()]).toEqual([0, expect.stringMatching(/^\d+\.\d+\.\d+/)]);
  }, 180_000);

  // GitHub runs this in PowerShell 7, whose folders of modules come along.
  it("says whether its profile roams", async () => {
    const { run, ...rest } = nodeExec(process.env);
    const said: ExecResult[] = [];
    const heard: Exec["run"] = async (...asked) => {
      said.push(await run(...asked));
      return said.at(-1) as ExecResult;
    };
    expect(await profileRoams({ exec: { ...rest, run: heard }, env: process.env })).toBe(false);
    expect(said).toMatchObject([{ code: 0, stdout: "0\r\n" }]);
  }, 60_000);
});
