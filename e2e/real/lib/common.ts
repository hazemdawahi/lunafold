// What the scripts for real machines share (docs/integration/real-machines.md): each one says what it will do and does
// nothing without --yes, ends with one line that says whether the promise holds, and writes its numbers into one file.
import { execFile, execFileSync, spawn } from "node:child_process";
import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";
import type { JobView } from "../../../contracts/ts/src/jobs.ts";
import { HttpError } from "../../src/http.ts";
import { REPO_ROOT } from "../../src/paths.ts";
import { sleep } from "../../src/wait.ts";

/** The run cannot start or go on. It says nothing about the promise. */
export class Stopped extends Error {}

/** On a workers.dev address Cloudflare turns away a program that gives no name of its own (contracts/webdav.md §11). */
export const NAME = { "user-agent": "lunafold-test (+https://github.com/hazemdawahi/lunafold)" };

export const say = (text = ""): void => console.log(text);

/** What was broken: nothing at all when the promise holds, and null when there was nothing to judge. */
export type Verdict = string[] | null;

/** Runs one script to its last line: `HOLDS`, `BROKEN: <why>` (exit code 1), or `STOPPED: <why>` (exit code 2). */
export async function main(body: () => Promise<Verdict>): Promise<void> {
  // Ctrl-C ends the script through `exit`, so that every program it started ends too.
  for (const signal of ["SIGINT", "SIGTERM", "SIGHUP"] as const) process.on(signal, () => process.exit(130));
  try {
    const broken = await body();
    if (broken === null) return;
    say(broken.length === 0 ? "\nHOLDS" : `\nBROKEN: ${broken.join("; ")}`);
    process.exitCode = broken.length === 0 ? 0 : 1;
  } catch (err) {
    const wrongOption = String((err as NodeJS.ErrnoException).code).startsWith("ERR_PARSE_ARGS");
    say(`\nSTOPPED: ${err instanceof Stopped || wrongOption ? (err as Error).message : String((err as Error).stack ?? err)}`);
    process.exitCode = 2;
  }
}

/** Shows what the script will do. False without --yes: then nothing is done. */
export function agreed(plan: string, yes: boolean): boolean {
  say(plan.trim());
  if (!yes) say("\nNothing was done. To start, add --yes.");
  else say();
  return yes;
}

/** The one question of a script. Only a typed "yes" is a yes. */
export async function ask(question: string): Promise<boolean> {
  const lines = createInterface({ input: process.stdin, output: process.stdout });
  try {
    return await new Promise<boolean>((resolve) => {
      lines.on("close", () => resolve(false));
      lines.question(`${question} Type yes to go on: `, (answer) => resolve(answer.trim().toLowerCase() === "yes"));
    });
  } finally {
    lines.close();
  }
}

/** Installs the packages of one folder of the repository, once: a script is one command, also in a fresh clone. */
export function install(folder: "e2e" | "router"): void {
  if (existsSync(join(REPO_ROOT, folder, "node_modules"))) return;
  say("Installing what this script needs, once.");
  execFileSync(process.platform === "win32" ? "npm.cmd" : "npm", ["ci"], { cwd: join(REPO_ROOT, folder), stdio: "inherit", shell: process.platform === "win32" });
}

/**
 * Ends a run that needs a session which Lunafold starts and shows itself. There are none, unless the hub, this computer and
 * the servers all run with this variable, and then the script gets it too (contracts/config.md §3).
 */
export function needsOwnSessions(what: string): void {
  if (process.env.LUNAFOLD_SESSIONS !== "on") throw new Stopped(`${what} needs a session that Lunafold runs itself, and this Lunafold runs none. There is nothing to test here`);
}

/** The one folder that Lunafold links on this computer, and the hub's address. */
export function linkedFolder(): { path: string; hub: string } {
  const file = join(homedir(), ".lunafold", "config.json");
  if (!existsSync(file)) throw new Stopped("Lunafold is not set up on this computer. Set it up first, with a folder made for this test");
  const { routerUrl, spaces } = JSON.parse(readFileSync(file, "utf8")) as { routerUrl: string; spaces: { path: string }[] };
  if (spaces.length !== 1) throw new Stopped("this computer needs exactly one linked folder");
  return { path: spaces[0]!.path, hub: routerUrl };
}

/** The `lunafold` that setup put on this computer. */
export const lunafoldProgram = (): string => ["lunafold", "lunafold.exe"].map((n) => join(homedir(), ".lunafold", "bin", n)).find((p) => existsSync(p)) ?? "lunafold";

export interface Machine { name: string; kind: "laptop" | "machine"; state: string; thisComputer: boolean }

/** Runs a command of Lunafold, in the folder `cwd`. Its code is not 0 when it failed, and when it needed longer than `timeoutMs`. */
export const lunafold = (args: string[], o: { cwd?: string; timeoutMs?: number } = {}): Promise<{ code: number; out: string; err: string }> =>
  new Promise((resolve) => execFile(lunafoldProgram(), args, { cwd: o.cwd, timeout: o.timeoutMs ?? 120_000, windowsHide: true }, (err, out, more) => resolve({ code: err === null ? 0 : 1, out, err: more })));

/** What a command of Lunafold prints. After a wake or on a bad line it is asked again for a minute. */
export const says = (...args: string[]): Promise<string> =>
  patiently(async () => {
    const { code, out, err } = await lunafold(args);
    if (code !== 0) throw new Error(`lunafold ${args[0]}: ${err.trim()}`);
    return out;
  });

export const machines = async (): Promise<Machine[]> => (JSON.parse(await says("machines", "--json")) as { machines: Machine[] }).machines;
export const jobs = async (): Promise<JobView[]> => (JSON.parse(await says("jobs", "--json")) as { jobs: JobView[] }).jobs;

/** Stops the run unless each name is another machine of this kind, and it is on. A name that was not given is none. */
export async function areOn(...named: (readonly [string | undefined, Machine["kind"]])[]): Promise<void> {
  const all = await machines();
  for (const [name, kind] of named) {
    if (name === undefined) continue;
    const it = all.find((m) => m.name === name);
    if (it === undefined) throw new Stopped(`no machine is called ${name}. "lunafold machines" lists the names`);
    if (it.kind !== kind || it.thisComputer) throw new Stopped(`${name} is ${it.thisComputer ? "this computer" : it.kind === "machine" ? "a server" : "a computer"}, and this needs ${kind === "machine" ? "a server" : "another computer"}`);
    if (it.state !== "online") throw new Stopped(`${name} is not online`);
  }
}

/** Looks every few seconds until `look` finds something, for at most `ms` in which this computer is awake. */
export async function until<T>(ms: number, look: () => Promise<T | undefined> | T | undefined): Promise<T | undefined> {
  for (let left = ms; ; left -= 2_000) {
    const found = await look();
    if (found !== undefined || left <= 0) return found;
    await awake(2_000);
  }
}

/**
 * Where a script makes its folder `name` in the linked folder at `path`. One that is there holds what another run left.
 * An empty linked folder looks to Lunafold like an unplugged disk (contracts/state.md §9), and what was deleted last comes
 * back. So a small file goes into an empty one, and stays.
 */
export function ownFolder(path: string, name: string): string {
  const dir = join(path, name);
  if (existsSync(dir)) throw new Stopped(`the folder ${name} is still there from another run. Look at it, remove it, and start again`);
  if (readdirSync(path).length === 0) writeFileSync(join(path, "lunafold-test.txt"), "This folder is for tests of Lunafold. Leave this file here: an empty folder looks like an unplugged disk.\n");
  return dir;
}

/** Asks for up to a minute: a real network has its bad moments, and a hub that Cloudflare just ended needs one to start. */
export async function patiently<T>(fn: () => Promise<T>): Promise<T> {
  for (let attempt = 1; ; attempt++) {
    try {
      return await fn();
    } catch (err) {
      const no = err instanceof HttpError && err.status >= 400 && err.status < 500 && err.status !== 429;
      if (no || attempt === 12) throw err;
      await sleep(5_000);
    }
  }
}

/** A hole this long in the script's own clock means that the computer slept. */
const HOLE_MS = 10_000;

/** Waits for `ms` of time in which this computer is awake, and returns how long it slept meanwhile. */
export async function awake(ms: number): Promise<number> {
  let slept = 0;
  for (let last = Date.now(), left = ms; left > 0; ) {
    await sleep(Math.min(500, left));
    const now = Date.now();
    if (now - last > HOLE_MS) slept += now - last;
    left -= Math.min(now - last, 500);
    last = now;
  }
  return slept;
}

/** Keeps a Mac awake for as long as this script runs. Elsewhere the page asks for it. */
export function stayAwake(): void {
  if (process.platform === "darwin") spawn("/usr/bin/caffeinate", ["-i", "-w", String(process.pid)], { stdio: "ignore" }).unref();
}

export function version(): string {
  try {
    return execFileSync("git", ["-C", REPO_ROOT, "describe", "--tags", "--always", "--dirty"], { encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] }).trim();
  } catch {
    return "unknown";
  }
}

const system = { darwin: "macOS", linux: "Linux", win32: "Windows" } as Record<string, string>;

/**
 * Writes a result as Markdown to `<stateDir>/results/<name>-<date>-<time>.md` and returns its path. `broken` is what was
 * broken, or what stopped the run. The file is made to be shown to others: what looks like a key, an account's id, an
 * email or an address is taken out, and so is each text of `secret`.
 */
export function writeResult(stateDir: string, name: string, title: string, broken: string[] | Error, lines: string[], secret: string[] = []): string {
  const now = new Date().toISOString();
  const head = [
    `# ${title}`,
    "",
    `- Date: ${now.slice(0, 16).replace("T", " ")} UTC`,
    `- Version: ${version()}`,
    `- System: ${system[process.platform] ?? process.platform}, ${process.arch}`,
    `- Result: ${broken instanceof Error ? `STOPPED: ${broken.message}` : broken.length === 0 ? "HOLDS" : `BROKEN: ${broken.join("; ")}`}`,
  ];
  const dir = join(stateDir, "results");
  mkdirSync(dir, { recursive: true });
  const file = join(dir, `${name}-${now.slice(0, 16).replace("T", "-").replace(":", "")}.md`);
  writeFileSync(file, `${withoutSecrets([...head, ...lines].join("\n"), secret)}\n`);
  return file;
}

export function withoutSecrets(text: string, secret: string[] = []): string {
  let out = text;
  for (const s of [...secret].filter((x) => x.length >= 4).sort((a, b) => b.length - a.length)) out = out.replaceAll(s, "(left out)");
  return out
    .replace(/\blf[a-z]?[_-][A-Za-z0-9_-]{16,}/g, "(left out)")
    .replace(/\b[0-9a-f]{32,}\b/g, "(left out)")
    .replace(/[\w.+-]+@[\w-]+(\.[\w-]+)+/g, "(left out)")
    .replace(/\bhttps?:\/\/[^\s)|]+/g, "(left out)")
    .replace(/\b[\w.-]+\.workers\.dev\b/g, "(left out)");
}

export function duration(ms: number): string {
  if (ms < 10_000) return `${(ms / 1000).toFixed(1)} s`;
  const s = Math.round(ms / 1000);
  if (s < 90) return `${s} s`;
  const [big, bigName, small, smallName] = s < 3_600 ? [Math.floor(s / 60), "min", s % 60, "s"] : [Math.floor(s / 3_600), "h", Math.floor((s % 3_600) / 60), "min"];
  return small === 0 ? `${big} ${bigName}` : `${big} ${bigName} ${small} ${smallName}`;
}

export const number = (n: number): string => Math.round(n).toLocaleString("en-US");
export const times = (n: number): string => (n === 1 ? "once" : `${number(n)} times`);
