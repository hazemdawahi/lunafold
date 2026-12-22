import { spawn } from "node:child_process";
import { accessSync, constants } from "node:fs";
import { delimiter, isAbsolute, join } from "node:path";
import type { Exec, ExecOptions, ExecResult } from "./types.ts";

/** Credentials that none of the programs setup starts needs (D-359); wrangler gets its token through its own list. */
const WITHHELD = ["ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN", "OPENAI_API_KEY", "CODEX_API_KEY", "CLOUDFLARE_API_TOKEN"];

/** The environment of a program setup starts: setup's own without those credentials. */
export function childEnv(baseEnv: Readonly<Record<string, string | undefined>>): Record<string, string> {
  const env: Record<string, string> = {};
  for (const [k, v] of Object.entries(baseEnv)) if (v !== undefined && !WITHHELD.includes(k)) env[k] = v;
  return env;
}

export function nodeExec(baseEnv: Readonly<Record<string, string | undefined>>): Exec {
  return {
    run(cmd: string, args: readonly string[], opts: ExecOptions = {}): Promise<ExecResult> {
      return new Promise((resolve) => {
        const stdinMode = opts.stdin !== undefined ? "pipe" : opts.inherit ? "inherit" : "ignore";
        const outMode = opts.inherit ? "inherit" : "pipe";
        const child = spawn(cmd, [...args], {
          env: opts.env ?? childEnv(baseEnv),
          cwd: opts.cwd,
          stdio: [stdinMode, outMode, outMode],
        });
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
        if (opts.timeoutMs !== undefined) {
          timer = setTimeout(() => {
            timedOut = true;
            child.kill("SIGTERM");
          }, opts.timeoutMs);
        }
        child.on("error", (e) => {
          if (timer) clearTimeout(timer);
          resolve({ code: 127, stdout, stderr: `${stderr}${e.message}` });
        });
        child.on("close", (code) => {
          if (timer) clearTimeout(timer);
          resolve({ code: code ?? 1, stdout, stderr, ...(timedOut ? { timedOut } : {}) });
        });
        if (opts.stdin !== undefined && child.stdin) {
          child.stdin.on("error", () => undefined);
          child.stdin.end(opts.stdin);
        }
      });
    },
    async which(cmd: string): Promise<string | null> {
      const candidates = isAbsolute(cmd) ? [cmd] : (baseEnv.PATH ?? "").split(delimiter).filter(Boolean).map((d) => join(d, cmd));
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
  };
}
