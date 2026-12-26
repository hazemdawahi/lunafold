import { dirname } from "node:path";
import { SETS_UP } from "../constants.ts";
import type { Ctx } from "../context.ts";
import { SetupError } from "../errors.ts";
import { nativeArch, profileRoams, takeOldPrograms } from "../io/windows.ts";
import { removeHalfFiles, removeStaleTempDirs } from "../lib/temp.ts";
import { noRelease, NOT_64_BIT, ROAMING } from "../lib/windows.ts";
import { platformOf } from "../platform/index.ts";
import { during, laptopArch } from "./common.ts";

/** `anyRelease`: uninstall runs on any macOS, so a Mac that cannot update can still remove Lunafold. */
export async function checkPlatform(ctx: Ctx, { anyRelease = false }: { anyRelease?: boolean } = {}): Promise<void> {
  const { sys } = ctx.io;
  if (!SETS_UP.includes(sys.platform)) {
    throw new SetupError("unsupported_platform", "Lunafold does not set up this system. Use a Mac, a Linux computer or a Windows PC.");
  }
  // The files and the program would be root's, and the person's own session could not use them.
  if (sys.uid === 0 && sys.env.SUDO_USER) {
    throw new SetupError("runs_as_root", "Setup runs as root here, through sudo.", "run the same command again without sudo.");
  }
  const problem = anyRelease ? null : platformOf(ctx.io).setsUp(sys);
  if (problem !== null) throw new SetupError("unsupported_platform", problem.what, problem.fix, { why: problem.why });
  if (platformOf(ctx.io).os === "windows" && !anyRelease) return checkPc(ctx);
  laptopArch(ctx);
}

/** What only Windows can say of this PC, and whether this version is there for it (D-864). Nothing is changed before. */
async function checkPc(ctx: Ctx): Promise<void> {
  const { io, opts, pkg, state } = ctx;
  const pc = { exec: io.exec, env: io.sys.env };
  const here = state.binary !== undefined;
  // PowerShell can take its time. Where Lunafold is already, a stop would only keep it from being updated.
  const [arch, roams] = await during(ctx, "Looking at this PC", Promise.all([nativeArch(pc), !here && profileRoams(pc)]));
  if (arch !== null) io.sys.arch = arch;
  const known = io.sys.arch === "amd64" || io.sys.arch === "arm64" ? io.sys.arch : null;
  const missing = known !== null && opts.dev === undefined && pkg.digests !== null && pkg.digests.archives[platformOf(io).archive(pkg.version, known)] === undefined;
  const problem = known === null ? NOT_64_BIT : roams ? ROAMING : missing ? noRelease(here) : null;
  if (problem !== null) throw new SetupError("unsupported_platform", problem.what, problem.fix);
}

/** Runs under the setup lock: takes away the temporary folders (SEC-25) and the half files that a killed run left. */
export async function clearLeft({ io, paths }: Ctx): Promise<void> {
  const { home, tmpdir, uid } = io.sys;
  for (const dir of [tmpdir, home]) await removeStaleTempDirs(io.fs, dir, uid);
  await removeHalfFiles(io.fs, [paths.dir, paths.binDir, dirname(platformOf(io).startsIt(io.sys, paths))]);
  if (platformOf(io).os === "windows") await takeOldPrograms(io.fs, paths.binDir);
}

/** The pid of another setup that runs on this computer; null when none does, also when a killed one left its lock. */
export async function runningSetup({ io, paths }: Ctx): Promise<number | null> {
  let lock: { pid?: number; startedAt?: number } = {};
  try {
    lock = JSON.parse((await io.fs.readText(paths.lock)) ?? "{}") as typeof lock;
  } catch {
    // unreadable lock: treat as stale
  }
  const { pid = Number.NaN, startedAt = 0 } = lock;
  // One from before this computer's start names a process that is gone, and another one can have its number.
  return Number.isInteger(pid) && pid !== io.sys.pid && startedAt >= io.sys.bootedAt && io.sys.processAlive(pid) ? pid : null;
}

/** One setup at a time per computer: `~/.lunafold/setup.lock` holds the pid of the running setup. */
export async function acquireLock(ctx: Ctx): Promise<() => Promise<void>> {
  const { io, paths } = ctx;
  const content = JSON.stringify({ pid: io.sys.pid, startedAt: io.clock.now() });
  for (let attempt = 0; attempt < 2; attempt++) {
    if (await io.fs.createExclusive(paths.lock, content, 0o600)) {
      return () => io.fs.remove(paths.lock);
    }
    const pid = await runningSetup(ctx);
    if (pid !== null) {
      throw new SetupError("setup_running", `Another \`lunafold init\` is running (pid ${pid}).`, "wait until it ends.");
    }
    await io.fs.remove(paths.lock);
  }
  throw new SetupError("setup_running", "Another setup seems to run here.", `delete ${paths.lock} if none does.`);
}
