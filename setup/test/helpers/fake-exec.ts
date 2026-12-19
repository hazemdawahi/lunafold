import type { Exec, ExecOptions, ExecResult } from "../../src/io/types.ts";

export interface Ran {
  cmd: string;
  args: string[];
  opts: ExecOptions;
}

/** An Exec that records every command and answers with `handler`. */
export function fakeExec(
  handler: (r: Ran) => Partial<ExecResult> | Promise<Partial<ExecResult>> = () => ({}),
  onPath: Record<string, string> = {},
) {
  const ran: Ran[] = [];
  const exec: Exec = {
    async run(cmd, args, opts = {}) {
      const r: Ran = { cmd, args: [...args], opts };
      ran.push(r);
      const res = await handler(r);
      return { code: res.code ?? 0, stdout: res.stdout ?? "", stderr: res.stderr ?? "", ...(res.timedOut === true ? { timedOut: true } : {}) };
    },
    async which(cmd) {
      return onPath[cmd] ?? null;
    },
  };
  return { exec, ran };
}
