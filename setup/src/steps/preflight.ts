import { SETS_UP } from "../constants.ts";
import type { Ctx } from "../context.ts";
import { SetupError } from "../errors.ts";
import { removeStaleTempDirs } from "../lib/temp.ts";
import { platformOf } from "../platform/index.ts";
import { laptopArch } from "./common.ts";

/** `anyRelease`: uninstall runs on any macOS, so a Mac that cannot update can still remove Lunafold. */
export function checkPlatform(ctx: Ctx, { anyRelease = false }: { anyRelease?: boolean } = {}): void {
  const { sys } = ctx.io;
  if (!SETS_UP.includes(sys.platform)) {
    throw new SetupError(
      "unsupported_platform",
      "`npx lunafold init` sets up a Mac laptop.",
      "Run it on your Mac; a Linux machine joins as the own cloud machine (choose it during setup).",
    );
  }
  const problem = anyRelease ? null : platformOf(ctx.io).setsUp(sys);
  if (problem !== null) throw new SetupError("unsupported_platform", problem.what, problem.fix, { why: problem.why });
  laptopArch(ctx);
}

/** Runs under the setup lock: removes temp directories a killed run left behind (SEC-25). */
export async function preflight(ctx: Ctx): Promise<void> {
  const { io } = ctx;
  const stale = await removeStaleTempDirs(io.fs, io.sys.tmpdir, io.sys.uid);
  if (stale.length > 0) io.out.info(`Removed ${stale.length} temporary folder(s) left by an earlier run.`);
}

/** The pid of another setup that runs on this computer; null when none does, also when a killed one left its lock. */
export async function runningSetup({ io, paths }: Ctx): Promise<number | null> {
  let pid = Number.NaN;
  try {
    pid = (JSON.parse((await io.fs.readText(paths.lock)) ?? "{}") as { pid?: number }).pid ?? Number.NaN;
  } catch {
    // unreadable lock: treat as stale
  }
  return Number.isInteger(pid) && pid !== io.sys.pid && io.sys.processAlive(pid) ? pid : null;
}

/** One setup at a time per Mac: `~/.lunafold/setup.lock` holds the pid of the running setup. */
export async function acquireLock(ctx: Ctx): Promise<() => Promise<void>> {
  const { io, paths } = ctx;
  const content = JSON.stringify({ pid: io.sys.pid, startedAt: io.clock.now() });
  for (let attempt = 0; attempt < 2; attempt++) {
    if (await io.fs.createExclusive(paths.lock, content, 0o600)) {
      return () => io.fs.remove(paths.lock);
    }
    const pid = await runningSetup(ctx);
    if (pid !== null) {
      throw new SetupError("setup_running", `Another \`lunafold init\` is running (pid ${pid}).`, "Wait for it to finish.");
    }
    await io.fs.remove(paths.lock);
  }
  throw new SetupError("setup_running", "Could not take the setup lock.", `Delete ${paths.lock} if no setup is running.`);
}
