// A PC whose programs are built at home (docs/guide/early-version.md): setup's own join with --dev <the clone>, the hub of the test
// and a yes on the first computer. home.ps1 starts it, after the guide's lines made the clone. Windows only.
import { execFileSync, spawn } from "node:child_process";
import { existsSync, mkdirSync, readdirSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import { runOnce, type Laptop } from "../src/instances.ts";
import { harnessEnv } from "../src/paths.ts";
import { LAPTOP_NAME, startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";
import { Pc, RUN_KEY, regValue, windowsSays } from "./pc.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const CLONE = process.env.LUNAFOLD_HOME_CLONE ?? "";
const CLEAN = process.env.LUNAFOLD_HOME_PATH ?? "";
const ROUND = process.env.LUNAFOLD_HOME_ROUND ?? "";
/** Of a user with the rights of an administrator who is not signed in: Windows starts a program for him without those rights. */
const PASSWORD = process.env.LUNAFOLD_HOME_PASSWORD ?? "";
const PC = "Work-PC";
const LONG_MS = 5 * 60_000;
const say = (what: string): void => console.info(`[home ${ROUND}] ${what}`);
const since = (from: number): string => `${((Date.now() - from) / 1000).toFixed(1)} s`;

describe("a PC that was built at home", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, laptopFolder: "dev" }));
  let pc: Pc;
  const first = (): Laptop => stack().laptop!;
  const put = (root: string, path: string, text: string): void => {
    mkdirSync(dirname(join(root, path)), { recursive: true });
    writeFileSync(join(root, path), text);
  };
  const arrives = async (root: string, path: string, text: string): Promise<string> => {
    const from = Date.now();
    await waitFor(`${path} arrives`, () => (existsSync(join(root, path)) && readFileSync(join(root, path), "utf8") === text ? true : undefined), { timeoutMs: 90_000, intervalMs: 50 });
    return since(from);
  };
  const typed = async (l: Laptop, program: string, folder: string, ...args: string[]): Promise<{ code: number | null; text: string }> => {
    const from = Date.now();
    const r = await runOnce(program, args, l.env(), "", join(l.spacePath, folder), LONG_MS);
    const text = r.stdout + r.stderr;
    say(`${l === pc ? "the PC" : "the first computer"} types: lunafold ${args.join(" ")}  (${r.code}, ${since(from)})\n${text}`);
    return { code: r.code, text };
  };

  it("joins with --dev, and its programs are the ones it built", async () => {
    put(first().spacePath, "album/from-before.md", "the first computer had this\n");
    put(first().spacePath, "shop/page.txt", "one\n");
    for (const args of [["init", "--quiet"], ["add", "."], ["-c", "user.name=e2e", "-c", "user.email=e2e@example.com", "commit", "--quiet", "-m", "one"]]) {
      execFileSync("git", args, { cwd: join(first().spacePath, "shop"), env: first().env(), stdio: "ignore", windowsHide: true });
    }
    pc = await Pc.add(stack(), PC);
    // The PATH of a clean PC with Git, Go and Node. Its first build loads Go's packages, which the harness keeps from others.
    const before = pc.o.env;
    (pc.o as { env?: Record<string, string> }).env = { ...before, PATH: `${pc.o.stubs.binDir};${CLEAN}`, HTTPS_PROXY: "", HTTP_PROXY: "" };
    const from = Date.now();
    const run = pc.join("--dev", CLONE);
    await run.terminal.sees(/On .+: .*lunafold yes|(?=A new password for your yes)/, 15 * 60_000);
    say(`both programs are built, and it asks for the yes after ${since(from)}`);
    await first().yesTo(run.number().then((number) => new RegExp(`Does \\S+ show ${number} too\\?`)), "yes");
    await run.says(true);
    const said = await run.ok();
    say(`join ended after ${since(from)}. What stood in its window:\n${said}\n---- and where it asks for the yes:\n${run.terminal.screen}`);
    (pc.o as { env?: Record<string, string> }).env = { ...before, PATH: `${pc.o.stubs.binDir};${CLEAN}` };
    pc.spacePath = join(pc.home, "dev");
    expect(said).toContain(`This computer is ${PC} in Demo`);
    await pc.waitConnected();
    const bin = dirname(pc.lunafold);
    say(`${bin}: ${readdirSync(bin).map((n) => `${n} ${(statSync(join(bin, n)).size / 1e6).toFixed(1)} MB`).join(", ")}; task ${pc.task()}; at sign-in ${regValue(RUN_KEY, "Lunafold")?.data}; Path ${pc.userPath}`);
    expect(pc.running().length, "its background program runs").toBeGreaterThan(0);
  }, 20 * 60_000);

  it("a file goes each way", async () => {
    say(`the file from before: ${await arrives(pc.spacePath, "album/from-before.md", "the first computer had this\n")}`);
    put(pc.spacePath, "album/from the PC.md", "written on the PC\r\n");
    say(`PC to first: ${await arrives(first().spacePath, "album/from the PC.md", "written on the PC\r\n")}`);
    put(first().spacePath, "album/from the first.md", "written on the first computer\n");
    say(`first to PC: ${await arrives(pc.spacePath, "album/from the first.md", "written on the first computer\n")}`);
  }, LONG_MS);

  it("says how it is", async () => {
    for (const args of [["version"], ["status"], ["machines"], ["doctor"], ["jobs"], ["add", "user@server"]]) await typed(pc, pc.lunafold, "album", ...args);
    await typed(first(), first().o.binaries.lunafold, "album", "machines");
    const ids = pc.running(/./).join(",");
    const ask = `Get-NetTCPConnection -State Listen | Where-Object { $_.OwningProcess -in ${ids} } | ForEach-Object { $_.LocalAddress + ' ' + $_.LocalPort }; 'rules of the firewall: ' + @(Get-NetFirewallApplicationFilter -ErrorAction SilentlyContinue | Where-Object Program -Like '*lunafold*').Count`;
    say(`its programs (${ids}) listen at: ${windowsSays("WindowsPowerShell\\v1.0\\powershell.exe", "-NoProfile", "-NonInteractive", "-Command", ask)}`);
    expect((await pc.cli("status")).code).toBe(0);
  }, LONG_MS);

  it("a command from the PC runs on the other computer", async () => {
    const r = await typed(pc, pc.lunafold, "album", "run", LAPTOP_NAME, "--", "echo from the PC> made-there.txt && dir /b");
    say(`its result comes home: ${r.code === 0 ? await arrives(pc.spacePath, "album/made-there.txt", "from the PC \r\n").catch((e) => String(e).slice(0, 300)) : "it did not run"}`);
    if (!ROUND.includes("elevated")) expect(r.code, r.text).toBe(0);
  }, 2 * LONG_MS);

  it("a command from the other computer runs on the PC", async () => {
    const r = await typed(first(), first().o.binaries.lunafold, "album", "run", PC, "--", "whoami && node --version && git --version && whoami /groups | findstr S-1-16-");
    await typed(first(), first().o.binaries.lunafold, "shop", "run", PC, "--", "git status && git log --oneline");
    if (ROUND !== "admin-elevated") expect(r.code, r.text).toBe(0);
  }, 2 * LONG_MS);

  it("the person signs out of Windows and in again", async () => {
    await pc.cut();
    put(first().spacePath, "album/while-away.md", "saved while nobody was signed in\n");
    put(pc.spacePath, "album/on-the-pc.md", "written while Lunafold was off\r\n");
    const start = regValue(RUN_KEY, "Lunafold")!.data;
    const from = Date.now();
    if (PASSWORD !== "") {
      windowsSays("schtasks.exe", "/create", "/tn", "signs-in", "/tr", start, "/sc", "once", "/st", "00:00", "/ru", process.env.USERNAME!, "/rp", PASSWORD, "/rl", "LIMITED", "/f");
      windowsSays("schtasks.exe", "/run", "/tn", "signs-in");
    } else spawn(join(process.env.SystemRoot ?? "C:\\Windows", "System32", "cmd.exe"), ["/d", "/s", "/c", `"start "" ${start}"`], { env: pc.env(), cwd: pc.home, windowsVerbatimArguments: true, windowsHide: true, stdio: "ignore", detached: true }).unref();
    await pc.waitConnected();
    say(`connected ${since(from)} after the sign-in; ${await arrives(pc.spacePath, "album/while-away.md", "saved while nobody was signed in\n")}, ${await arrives(first().spacePath, "album/on-the-pc.md", "written while Lunafold was off\r\n")}`);
    const r = await typed(first(), first().o.binaries.lunafold, "album", "run", PC, "--", "echo again && whoami /groups | findstr S-1-16-");
    await typed(pc, pc.lunafold, "album", "doctor");
    const g = await typed(first(), first().o.binaries.lunafold, "shop", "run", PC, "--", "git status && git log --oneline && dir /q");
    put(pc.spacePath, "shop/page.txt", "two, on the PC\n");
    put(pc.spacePath, "album/from-before.md", "changed on the PC\n");
    say(`changes after the sign-in: ${await arrives(first().spacePath, "shop/page.txt", "two, on the PC\n")}, ${await arrives(first().spacePath, "album/from-before.md", "changed on the PC\n")}`);
    put(first().spacePath, "album/from the PC.md", "changed on the first\n");
    say(`and the other way: ${await arrives(pc.spacePath, "album/from the PC.md", "changed on the first\n")}`);
    expect([r.code, g.code], r.text + g.text).toEqual([0, 0]);
  }, 2 * LONG_MS);

  it("setup runs again with the same line, and uninstall takes it away", async () => {
    (pc.o as { env?: Record<string, string> }).env = { ...pc.o.env, HTTPS_PROXY: "", HTTP_PROXY: "" };
    const from = Date.now();
    const again = pc.join("--dev", CLONE);
    say(`join once more (${await again.end(LONG_MS)}, ${since(from)}):\n${again.screen}`);
    const leaves = pc.leave();
    say(`uninstall (${await leaves.end(LONG_MS)}):\n${leaves.screen}`);
    pc.nothingStarts();
    expect(readdirSync(join(pc.spacePath, "album")).sort()).toContain("from the PC.md");
    say(`git still works in the clone: ${execFileSync("git", ["status", "--porcelain"], { cwd: CLONE, encoding: "utf8", windowsHide: true }).slice(0, 400) || "clean"}`);
  }, 2 * LONG_MS);
});
