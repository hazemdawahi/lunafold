import { type ChildProcess, spawn } from "node:child_process";
import { accessSync, constants, statSync } from "node:fs";
import { delimiter, isAbsolute, join } from "node:path";
import { AGENT_PROFILES, DEFAULTS } from "../contract.ts";
import { cleanPath, pathOf, withPath } from "../lib/clean-path.ts";
import { onWindows, startOf, whichOnWindows, windowsVar } from "../lib/windows.ts";
import { isEnding, never, overFor, withTerminal } from "./over.ts";
import type { Exec, ExecOptions, ExecResult } from "./types.ts";
import { endTree } from "./windows.ts";

/** Credentials that none of the programs setup starts needs (D-359); wrangler gets its token through its own list. */
const WITHHELD = ["CLOUDFLARE_API_TOKEN", ...AGENT_PROFILES.flatMap((p) => p.signIn.secretEnv)];

/** The environment of a program setup starts: setup's own without those credentials. */
export function childEnv(baseEnv: Readonly<Record<string, string | undefined>>): Record<string, string> {
  const env: Record<string, string> = {};
  // Windows gives a program a variable under its name in any case.
  const withheld = (name: string) => WITHHELD.includes(onWindows() ? name.toUpperCase() : name);
  for (const [k, v] of Object.entries(baseEnv)) if (v !== undefined && !withheld(k)) env[k] = v;
  return env;
}

const isFile = (path: string): boolean => {
  try {
    return statSync(path).isFile();
  } catch {
    return false;
  }
};

/** The program that `cmd` names on Windows. Node would look in the folder it stands in first, and a project can have put one there. */
export const programOnWindows = (cmd: string, env: Readonly<Record<string, string | undefined>>): string | null =>
  whichOnWindows(cmd, pathOf(env), windowsVar(env, "PATHEXT"), isFile);

/** Between two looks whether a group of processes is gone. */
const LOOK_MS = 25;

/**
 * Ends a program and all that it started, and comes back when nobody of them is left: it leads a process group of its
 * own, and a child of it can outlive it. `now`: without asking them first. The first signal is out when this returns.
 */
async function end(child: ChildProcess, now = false): Promise<void> {
  const { pid } = child;
  if (pid === undefined) return;
  if (onWindows()) return endOnWindows(child, pid);
  /** false: the group is gone. macOS says EPERM while the last of it is on its way out. */
  const signal = (s: NodeJS.Signals | 0): boolean => {
    try {
      return process.kill(-pid, s);
    } catch (e) {
      return (e as NodeJS.ErrnoException).code === "EPERM";
    }
  };
  for (const s of now ? (["SIGKILL"] as const) : (["SIGTERM", "SIGKILL"] as const)) {
    signal(s);
    for (const until = Date.now() + DEFAULTS.setupProgramStopMs; Date.now() < until; ) {
      if (!signal(0)) break;
      await new Promise((r) => setTimeout(r, LOOK_MS));
    }
    if (!signal(0)) break;
  }
  // One that left the group can still hold the pipes: nobody waits for it.
  child.stdout?.destroy();
  child.stderr?.destroy();
}

/** Windows knows no groups of processes and no way to ask a program to end: its own taskkill ends it with its children. */
export async function endOnWindows(child: ChildProcess, pid: number): Promise<void> {
  await endTree(pid, process.env, (file, args) =>
    new Promise((resolve) => {
      const kill = spawn(file, args, { stdio: "ignore", windowsHide: true, timeout: DEFAULTS.setupProgramStopMs });
      kill.on("error", () => resolve()).on("close", () => resolve());
    }),
  );
  child.kill();
  child.stdout?.destroy();
  child.stderr?.destroy();
}

/** `linked`: the folder that Lunafold syncs, once it is known (lib/clean-path.ts). */
export function nodeExec(baseEnv: Readonly<Record<string, string | undefined>>, linked: () => string | undefined = () => undefined): Exec {
  /** The programs that run without the terminal, each with the moment it is gone. */
  const running = new Map<ChildProcess, Promise<void>>();
  let closed = false;

  /** No program of a project runs, whoever made the environment. */
  const clean = (env: Record<string, string>): Record<string, string | undefined> =>
    pathOf(env) === undefined ? env : withPath(env, cleanPath(pathOf(env), linked()));

  function run(cmd: string, args: readonly string[], opts: ExecOptions): Promise<ExecResult> {
    const over = overFor();
    if (over() || (closed && !isEnding())) return never();
    if (opts.signal?.aborted === true) return Promise.resolve({ code: 1, stdout: "", stderr: "", stopped: true });
    const letGo = opts.letGoAfterMs !== undefined;
    return new Promise((resolve) => {
      const stdinMode = opts.stdin !== undefined || opts.tied === true ? "pipe" : opts.inherit ? "inherit" : "ignore";
      const errMode = opts.inherit ? "inherit" : letGo ? "ignore" : "pipe";
      const outMode = opts.answers ? "pipe" : errMode;
      const env = clean(opts.env ?? childEnv(baseEnv));
      const program = onWindows() ? programOnWindows(cmd, env) : cmd;
      if (program === null) return resolve({ code: 127, stdout: "", stderr: `${cmd} was not found` });
      const start = onWindows() ? startOf(program, args, baseEnv) : { file: program, args: [...args], verbatim: false };
      let child: ChildProcess;
      try {
        child = spawn(start.file, start.args, {
          env,
          cwd: opts.cwd,
          stdio: [stdinMode, outMode, errMode],
          // Without the terminal it leads its own group, so that `end` reaches its children too. On Windows that would open a window.
          detached: opts.inherit !== true && !onWindows(),
          windowsVerbatimArguments: start.verbatim,
          // What opens a link would hide the browser with it.
          windowsHide: opts.inherit !== true && !letGo,
        });
      } catch (e) {
        // For a program that Windows blocks, Node throws ("spawn UNKNOWN") and does not say `error`.
        return resolve({ code: 127, stdout: "", stderr: (e as Error).message });
      }
      let gone = (): void => undefined;
      if (opts.inherit !== true && !letGo) running.set(child, new Promise((r) => (gone = r)));
      let stdout = "";
      let stderr = "";
      child.stdout?.setEncoding("utf8").on("data", (d: string) => {
        stdout += d;
        opts.onOutput?.(d, "stdout");
      });
      child.stderr?.setEncoding("utf8").on("data", (d: string) => {
        stderr += d;
        opts.onOutput?.(d, "stderr");
      });
      let timer: NodeJS.Timeout | undefined;
      let timedOut = false;
      let stopped = false;
      let ended: Promise<void> | undefined;
      const stop = () => {
        stopped = true;
        ended ??= end(child);
      };
      const finish = async (r: ExecResult) => {
        if (timer) clearTimeout(timer);
        opts.signal?.removeEventListener("abort", stop);
        // It is gone; with a stop, what it started has to go too.
        await ended;
        running.delete(child);
        gone();
        if (!over()) resolve(r);
      };
      if (letGo) {
        child.unref();
        timer = setTimeout(() => void finish({ code: 0, stdout, stderr }), opts.letGoAfterMs);
      } else if (opts.timeoutMs !== undefined) {
        timer = setTimeout(() => {
          timedOut = true;
          if (opts.inherit === true) child.kill("SIGTERM");
          else ended ??= end(child);
        }, opts.timeoutMs);
      }
      opts.signal?.addEventListener("abort", stop, { once: true });
      child.on("error", (e) => void finish({ code: 127, stdout, stderr: `${stderr}${e.message}` }));
      // Ctrl-C can end a program before it listens for it: 130 then too, as a shell says it.
      child.on("close", (code, signal) =>
        void finish({ code: code ?? (signal === "SIGINT" ? 130 : 1), stdout, stderr, ...(timedOut ? { timedOut } : {}), ...(stopped ? { stopped } : {}) }),
      );
      child.stdin?.on("error", () => undefined);
      if (opts.stdin !== undefined) child.stdin?.end(opts.stdin);
    });
  }

  return {
    run: (cmd, args, opts = {}) => (opts.inherit === true ? withTerminal(() => run(cmd, args, opts)) : run(cmd, args, opts)),
    async which(cmd: string): Promise<string | null> {
      if (onWindows()) return programOnWindows(cmd, withPath(baseEnv, cleanPath(pathOf(baseEnv), linked())));
      const candidates = isAbsolute(cmd) ? [cmd] : cleanPath(baseEnv.PATH, linked()).split(delimiter).map((d) => join(d, cmd));
      for (const p of candidates) {
        try {
          accessSync(p, constants.X_OK);
          return p;
        } catch {
          // not here
        }
      }
      return null;
    },
    async stopAll(now) {
      closed = true;
      const all = [...running];
      await Promise.all(all.map(([child, gone]) => Promise.all([end(child, now), gone])));
    },
  };
}
