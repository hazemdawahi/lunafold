import { type ChildProcess, spawn } from "node:child_process";
import { accessSync, constants } from "node:fs";
import { delimiter, isAbsolute, join } from "node:path";
import { AGENT_PROFILES, DEFAULTS } from "../contract.ts";
import { cleanPath } from "../lib/clean-path.ts";
import { isEnding, never, overFor, withTerminal } from "./over.ts";
import type { Exec, ExecOptions, ExecResult } from "./types.ts";

/** Credentials that none of the programs setup starts needs (D-359); wrangler gets its token through its own list. */
const WITHHELD = ["CLOUDFLARE_API_TOKEN", ...AGENT_PROFILES.flatMap((p) => p.signIn.secretEnv)];

/** The environment of a program setup starts: setup's own without those credentials. */
export function childEnv(baseEnv: Readonly<Record<string, string | undefined>>): Record<string, string> {
  const env: Record<string, string> = {};
  for (const [k, v] of Object.entries(baseEnv)) if (v !== undefined && !WITHHELD.includes(k)) env[k] = v;
  return env;
}

/** Between two looks whether a group of processes is gone. */
const LOOK_MS = 25;

/**
 * Ends a program and all that it started, and comes back when nobody of them is left: it leads a process group of its
 * own, and a child of it can outlive it. `now`: without asking them first. The first signal is out when this returns.
 */
async function end(child: ChildProcess, now = false): Promise<void> {
  const { pid } = child;
  if (pid === undefined) return;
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

/** `linked`: the folder that Lunafold syncs, once it is known (lib/clean-path.ts). */
export function nodeExec(baseEnv: Readonly<Record<string, string | undefined>>, linked: () => string | undefined = () => undefined): Exec {
  /** The programs that run without the terminal, each with the moment it is gone. */
  const running = new Map<ChildProcess, Promise<void>>();
  let closed = false;

  /** No program of a project runs, whoever made the environment. */
  const clean = (env: Record<string, string>): Record<string, string> =>
    env.PATH === undefined ? env : { ...env, PATH: cleanPath(env.PATH, linked()) };

  function run(cmd: string, args: readonly string[], opts: ExecOptions): Promise<ExecResult> {
    const over = overFor();
    if (over() || (closed && !isEnding())) return never();
    if (opts.signal?.aborted === true) return Promise.resolve({ code: 1, stdout: "", stderr: "", stopped: true });
    const letGo = opts.letGoAfterMs !== undefined;
    return new Promise((resolve) => {
      const stdinMode = opts.stdin !== undefined || opts.tied === true ? "pipe" : opts.inherit ? "inherit" : "ignore";
      const outMode = opts.inherit ? "inherit" : letGo ? "ignore" : "pipe";
      const child = spawn(cmd, [...args], {
        env: clean(opts.env ?? childEnv(baseEnv)),
        cwd: opts.cwd,
        stdio: [stdinMode, outMode, outMode],
        // Without the terminal it leads its own group, so that `end` reaches its children too.
        detached: opts.inherit !== true,
      });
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
      child.on("close", (code) =>
        void finish({ code: code ?? 1, stdout, stderr, ...(timedOut ? { timedOut } : {}), ...(stopped ? { stopped } : {}) }),
      );
      child.stdin?.on("error", () => undefined);
      if (opts.stdin !== undefined) child.stdin?.end(opts.stdin);
    });
  }

  return {
    run: (cmd, args, opts = {}) => (opts.inherit === true ? withTerminal(() => run(cmd, args, opts)) : run(cmd, args, opts)),
    async which(cmd: string): Promise<string | null> {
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
