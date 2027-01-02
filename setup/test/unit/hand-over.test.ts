// A command of the installed program, typed where this package stands before it on the PATH (src/hand-over.ts): the built
// package as its own process, and as the program another Node, which runs the file that the first word names.
import { spawn, spawnSync } from "node:child_process";
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { buildSync } from "esbuild";
import { afterAll, beforeAll, describe, expect, it } from "vitest";

const setupRoot = resolve(import.meta.dirname, "../..");
const windows = process.platform === "win32";
let root = "";
let home = "";

beforeAll(() => {
  root = realpathSync(mkdtempSync(join(tmpdir(), "lunafold-c2-test-")));
  home = join(root, "a home");
  const esm = { bundle: true, platform: "node", format: "esm", logLevel: "error" } as const;
  buildSync({ ...esm, entryPoints: [join(setupRoot, "src/cli.ts")], outfile: join(root, "dist/cli.js"), target: "es2018", external: ["./main.js"] });
  buildSync({ ...esm, entryPoints: [join(setupRoot, "src/main.ts")], outfile: join(root, "dist/main.js"), target: "node22" });
  writeFileSync(join(root, "package.json"), JSON.stringify({ name: "lunafold", version: "1.2.3", type: "module" }));
  const bin = join(home, ".lunafold/bin");
  mkdirSync(bin, { recursive: true });
  mkdirSync(join(root, "nobody"));
  copyFileSync(process.execPath, join(bin, windows ? "lunafold.exe" : "lunafold"));
  // What the program does: `run` says its words and what it was told, `waits` ends by itself after Ctrl-C.
  writeFileSync(join(root, "run.cjs"), `process.stdin.resume().on("data", (d) => process.stdout.write("told " + d)).on("end", () => { console.log(JSON.stringify(process.argv.slice(2))); process.exitCode = 7; });`);
  writeFileSync(
    join(root, "waits.cjs"),
    `for (const s of ["SIGINT", "SIGTERM"]) process.on(s, () => setTimeout(() => { console.log("it goes on, " + s); process.exit(s === "SIGINT" ? 5 : 6); }, 300));
     if (process.argv[2] === "killed") process.kill(process.pid, "SIGKILL");
     setInterval(() => {}, 1000); console.log("ready");`,
  );
}, 60_000);
afterAll(() => rmSync(root, { recursive: true, force: true }));

function typed(args: string[], { at = home, stdin = "" } = {}) {
  const child = spawn(process.execPath, [join(root, "dist/cli.js"), ...args], { cwd: root, env: { ...process.env, HOME: at, USERPROFILE: at, NO_COLOR: "1" }, detached: !windows });
  let said = "";
  let wrong = "";
  child.stdout.on("data", (d) => (said += d));
  child.stderr.on("data", (d) => (wrong += d));
  child.stdin.end(stdin);
  const ready = new Promise<void>((done) => child.stdout.on("data", () => said.includes("ready") && done()));
  // What the program wrote is there when this process ends, as a shell sees it.
  const end = new Promise((done) => child.on("exit", (code, signal) => done({ code: code ?? signal, said: said.trim(), wrong: wrong.trim() })));
  return { child, ready, end };
}

describe("a command that setup does not have", () => {
  it("gets its words as they were typed, what it reads, and its exit status", async () => {
    const words = ["build box", "--", "sh", "-c", 'echo "$HOME" && ls *.txt', "--help", "", "é"];
    expect(await typed(["run.cjs", ...words], { stdin: "yes\n" }).end).toEqual({ code: 7, said: `told yes\n${JSON.stringify(words)}`, wrong: "" });
  });

  it.skipIf(windows)("gets Ctrl-C as the terminal sends it, and its last words come before the end", async () => {
    const { child, ready, end } = typed(["waits.cjs"]);
    await ready;
    process.kill(-child.pid!, "SIGINT");
    expect(await end).toEqual({ code: 5, said: "ready\nit goes on, SIGINT", wrong: "" });
  });

  it.runIf(windows)("gets Ctrl-C of its window, and its last words come before the end", () => {
    // A window of its own, where Ctrl-C counts: the one of the tests would end them too.
    writeFileSync(
      join(root, "ctrl-c.ps1"),
      `$ErrorActionPreference = 'Stop'
Add-Type -Namespace Win -Name Con -MemberDefinition '[DllImport("kernel32.dll")] public static extern bool FreeConsole(); [DllImport("kernel32.dll")] public static extern bool AllocConsole(); [DllImport("kernel32.dll")] public static extern bool GenerateConsoleCtrlEvent(uint e, uint g); [DllImport("kernel32.dll")] public static extern bool SetConsoleCtrlHandler(IntPtr h, bool add);'
$null = [Win.Con]::FreeConsole(); $null = [Win.Con]::AllocConsole(); $null = [Win.Con]::SetConsoleCtrlHandler([IntPtr]::Zero, $false)
$p = Start-Process -FilePath $env:LF_NODE -ArgumentList 'dist/cli.js', 'waits.cjs' -NoNewWindow -PassThru -RedirectStandardOutput said.txt
$null = $p.Handle
while (-not ("$(Get-Content said.txt -Raw)" -match 'ready')) { if ($p.HasExited) { exit 99 }; Start-Sleep -Milliseconds 100 }
$null = [Win.Con]::SetConsoleCtrlHandler([IntPtr]::Zero, $true)
$null = [Win.Con]::GenerateConsoleCtrlEvent(0, 0)
$p.WaitForExit()
exit $p.ExitCode
`,
    );
    const r = spawnSync("powershell.exe", ["-NoProfile", "-ExecutionPolicy", "Bypass", "-File", "ctrl-c.ps1"], {
      cwd: root,
      env: { ...process.env, USERPROFILE: home, LF_NODE: process.execPath },
      encoding: "utf8",
      timeout: 60_000,
    });
    expect([r.status, readFileSync(join(root, "said.txt"), "utf8").trim().split(/\r?\n/)], r.stderr).toEqual([5, ["ready", "it goes on, SIGINT"]]);
  }, 90_000);

  it.skipIf(windows)("gets a stop from outside that only this process hears, and a signal that ends it is in the status", async () => {
    const { child, ready, end } = typed(["waits.cjs"]);
    await ready;
    child.kill("SIGTERM");
    expect(await end).toEqual({ code: 6, said: "ready\nit goes on, SIGTERM", wrong: "" });
    expect(await typed(["waits.cjs", "killed"]).end).toMatchObject({ code: 137 });
  });

  it("says one sentence where no program is installed, and setup's own words stay its own", async () => {
    expect(await typed(["status"], { at: join(root, "nobody") }).end).toEqual({
      code: 2,
      said: "",
      wrong: expect.stringMatching(/^. Setup has no command status, and Lunafold is not set up on this computer yet\.\r?\n {4}Fix: set it up first: `npx(\.cmd)? lunafold`$/),
    });
    expect(await typed(["--version"]).end).toEqual({ code: 0, said: "1.2.3", wrong: "" });
    for (const word of ["init", "uninstall", "add", "join"]) expect(await typed([word, "--help"]).end).toMatchObject({ code: 0, said: expect.stringContaining("npx") });
  });

  it("answers help itself where it is installed, and setup does where it is not", async () => {
    writeFileSync(join(root, "help"), `console.log("the program's " + JSON.stringify(process.argv.slice(2)));`);
    for (const more of [[], ["--all"], ["run"]]) expect(await typed(["help", ...more]).end).toEqual({ code: 0, said: `the program's ${JSON.stringify(more)}`, wrong: "" });
    for (const word of [["--help"], ["-h"]]) expect(await typed(word).end).toMatchObject({ code: 0, said: expect.stringContaining("npx") });
    expect(await typed(["help"], { at: join(root, "nobody") }).end).toMatchObject({ code: 0, said: expect.stringContaining("npx") });
    for (const more of ["run", "--all"]) {
      expect(await typed(["help", more], { at: join(root, "nobody") }).end).toEqual({
        code: 2,
        said: "",
        wrong: expect.stringMatching(/^. Lunafold is not set up on this computer yet\.\r?\n {4}Fix: set it up first: `npx(\.cmd)? lunafold`$/),
      });
    }
  });
});
