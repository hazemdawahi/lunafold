// Runs one of the scripts for real machines as a person does: a program of its own, whose lines are read and answered.
import { spawn, type ChildProcess } from "node:child_process";
import { join } from "node:path";
import { E2E_ROOT } from "../../src/paths.ts";
import { waitFor } from "../../src/wait.ts";

export class Script {
  readonly process: ChildProcess;
  out = "";
  private code: number | null | undefined;

  constructor(name: string, args: string[], env: Record<string, string>) {
    this.process = spawn(process.execPath, [join(E2E_ROOT, "real", name), ...args], { env: { PATH: process.env.PATH ?? "", ...env }, stdio: ["pipe", "pipe", "pipe"] });
    for (const stream of [this.process.stdout, this.process.stderr]) stream?.on("data", (c: Buffer) => (this.out += c.toString("utf8")));
    this.process.on("close", (code) => (this.code = code));
  }

  /** Waits until the script has said `text` for the `nth` time. */
  async says(text: string, nth = 1, timeoutMs = 60_000): Promise<void> {
    await waitFor(
      `the script says "${text}"`,
      (seen) => {
        seen.value = this.out.slice(-1_500);
        if (this.out.split(text).length > nth) return true;
        if (this.code !== undefined) throw new Error(`the script ended with ${this.code} before it said "${text}":\n${this.out}`);
        return undefined;
      },
      { timeoutMs, intervalMs: 50 },
    );
  }

  answer(text: string): void {
    this.process.stdin?.write(`${text}\n`);
  }

  /** The exit code, once the script has ended. */
  async end(timeoutMs = 60_000): Promise<number | null> {
    return waitFor("the script ends", () => (this.code === undefined ? undefined : { code: this.code }), { timeoutMs, intervalMs: 50 }).then((x) => x.code);
  }
}
