import type { Ctx } from "../context.ts";
import { SetupError } from "../errors.ts";
import { removeStaleTempDirs } from "../lib/temp.ts";
import { laptopArch } from "./common.ts";

export function checkPlatform(ctx: Ctx): void {
  if (ctx.io.sys.platform !== "darwin") {
    throw new SetupError(
      "unsupported_platform",
      "`npx lunafold init` sets up a Mac laptop.",
      "Run it on your Mac; a Linux machine joins as the own cloud machine (choose it during setup).",
    );
  }
  laptopArch(ctx);
}

/** Runs under the setup lock: removes temp directories a killed run left behind (SEC-25). */
export async function preflight(ctx: Ctx): Promise<void> {
  const { io } = ctx;
  const stale = await removeStaleTempDirs(io.fs, io.sys.tmpdir);
  if (stale.length > 0) io.out.info(`Removed ${stale.length} temporary folder(s) left by an earlier run.`);
}

/** One setup at a time per Mac: `~/.lunafold/setup.lock` holds the pid of the running setup. */
export async function acquireLock(ctx: Ctx): Promise<() => Promise<void>> {
  const { io, paths } = ctx;
  const content = JSON.stringify({ pid: io.sys.pid, startedAt: io.clock.now() });
  for (let attempt = 0; attempt < 2; attempt++) {
    if (await io.fs.createExclusive(paths.lock, content, 0o600)) {
      return () => io.fs.remove(paths.lock);
    }
    let pid = Number.NaN;
    try {
      pid = (JSON.parse((await io.fs.readText(paths.lock)) ?? "{}") as { pid?: number }).pid ?? Number.NaN;
    } catch {
      // unreadable lock: treat as stale
    }
    if (Number.isInteger(pid) && pid !== io.sys.pid && io.sys.processAlive(pid)) {
      throw new SetupError("setup_running", `Another \`lunafold init\` is running (pid ${pid}).`, "Wait for it to finish.");
    }
    await io.fs.remove(paths.lock);
  }
  throw new SetupError("setup_running", "Could not take the setup lock.", `Delete ${paths.lock} if no setup is running.`);
}
