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
      const { code = 0, stdout = "", stderr = "", timedOut, stopped } = await handler(r);
      return { code, stdout, stderr, ...(timedOut === true ? { timedOut } : {}), ...(stopped === true ? { stopped } : {}) };
    },
    async which(cmd) {
      return onPath[cmd] ?? null;
    },
    async stopAll() {
      // Every fake program has ended when `run` answers.
    },
  };
  return { exec, ran };
}
