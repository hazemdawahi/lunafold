// recoverAfterFailure: what a failed chaos test leaves in place is undone before the next test of its file. Here the
// failing test freezes a process (SIGSTOP), as B6 left the runner frozen in CI run 50180244913, and the next test finds
// it running. The stack here has no laptop and no provider, so only the run's processes are continued.
import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterAll, describe, expect, it } from "vitest";
import { ManagedProcess } from "../../src/proc.ts";
import type { Stack } from "../../src/stack.ts";
import { waitFor } from "../../src/wait.ts";
import { recoverAfterFailure } from "./recover.ts";

const dir = mkdtempSync(join(tmpdir(), "lunafold-chaos-recover-"));
const sleeper = new ManagedProcess("sleeper", { command: "/bin/sleep", args: ["120"], env: { PATH: "/usr/bin:/bin" }, cwd: dir, logFile: join(dir, "sleeper.log") });
/** ps STAT of the sleeper: `T` while stopped. */
const stat = (): string => execFileSync("/bin/ps", ["-o", "stat=", "-p", String(sleeper.pid)], { encoding: "utf8" }).trim();

afterAll(async () => {
  await sleeper.stop({ graceMs: 1_000, group: true });
  rmSync(dir, { recursive: true, force: true });
});

describe("recoverAfterFailure", () => {
  recoverAfterFailure(() => ({ laptop: null, provider: null }) as unknown as Stack);

  it.fails("a test fails with a process of the run frozen", async () => {
    sleeper.signal("SIGSTOP");
    await waitFor("the sleeper is stopped", () => (stat().startsWith("T") ? true : undefined), { timeoutMs: 5_000, intervalMs: 20 });
    throw new Error("chaos: this test fails on purpose with its fault in place");
  });

  it("the next test finds the process running", () => {
    expect(sleeper.running).toBe(true);
    expect(stat()).not.toMatch(/^T/);
  });
});
