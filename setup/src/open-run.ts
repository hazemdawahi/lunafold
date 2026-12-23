// What every command of setup starts from: the package, this computer, the record, and one way out for all of them.
// main.ts, add/main.ts and join/main.ts use it, so none of them imports another.
import { existsSync, readFileSync, rmSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import type { Options } from "./args.ts";
import { type Ctx, exitWork, pathsFor } from "./context.ts";
import { DEFAULTS } from "./contract.ts";
import { report, SetupError } from "./errors.ts";
import { dryRunIo } from "./io/dry-run.ts";
import { ending, meantForAnother, never, standStill } from "./io/over.ts";
import { realIo } from "./io/real.ts";
import type { Exec, Io, IoOptions } from "./io/types.ts";
import { parseReleaseDigests } from "./lib/release.ts";
import { liveTempDirs } from "./lib/temp.ts";
import { emptyState, loadState, type SetupState } from "./state.ts";

export interface MainDeps {
  /** Package root: holds package.json, assets/ and release-digests.json. */
  root: string;
  /** Builds the real Io; tests pass a fake world. */
  makeIo: (version: string, options: IoOptions) => Io;
  /** Where a stop is told, and the one line of a command that this version does not have. */
  write: (s: string) => void;
  installSignalHandlers: boolean;
}

/** A file in dist/ (published) or in src/ (checkout): the package root is one level up. */
export const packageRoot = (): string => dirname(dirname(fileURLToPath(import.meta.url)));

export const mainDeps = (given: Partial<MainDeps> = {}): MainDeps => ({
  root: packageRoot(),
  makeIo: realIo,
  write: (s) => void process.stderr.write(s),
  installSignalHandlers: true,
  ...given,
});

export const packageVersion = (root: string): string =>
  (JSON.parse(readFileSync(join(root, "package.json"), "utf8")) as { version: string }).version;

/** Starts a run. Whoever calls it calls `closeRun` at the end, also after an error, before anything is said of it. */
export async function openRun(opts: Options, deps: MainDeps): Promise<Ctx> {
  const { root } = deps;
  const version = packageVersion(root);
  const digestsPath = join(root, "release-digests.json");
  const digests =
    opts.dev === undefined && existsSync(digestsPath) ? parseReleaseDigests(readFileSync(digestsPath, "utf8"), version) : null;
  let state: SetupState | undefined;
  const base = deps.makeIo(version, { verbose: opts.verbose, linked: () => state?.folder?.path });
  const io = opts.dryRun ? dryRunIo(base) : base;
  const paths = pathsFor(io.sys.home);
  const exit = exitWork();
  exit.add(() => io.keys.close());
  exit.add(() => io.exec.stopAll());
  if (deps.installSignalHandlers) onSignals(() => exit.run(), io.exec, paths.lock, (e) => report(e, deps.write, opts.verbose));
  state = await loadState(io.fs, paths.state).catch((e: unknown) => {
    // It takes away what is there, also without a record that can be read.
    if (opts.command === "uninstall" && e instanceof SetupError) return emptyState();
    throw e;
  });
  return {
    io,
    opts,
    pkg: { root, version, digests },
    paths,
    session: {},
    state,
    dryRun: opts.dryRun,
    exit,
    made: new Set(),
  };
}

let signalled = false;

/** What a step that stands still cannot take away itself any more; some of it holds secrets. */
const dropTempDirs = (): void => {
  for (const dir of liveTempDirs()) rmSync(dir, { recursive: true, force: true });
};

/** Runs the exit work. After a signal it does not come back: the signal's own end is the one that counts. */
export async function closeRun(ctx: Ctx): Promise<void> {
  if (signalled) return never();
  await ending(async () => ctx.exit?.run());
  dropTempDirs();
}

/**
 * Every end that no step of the run sees: Ctrl-C, a stop from outside, a closed window, nobody who reads setup's lines any
 * more, an error of our own that nothing caught. Each does the exit work, then takes away what holds secrets and our lock.
 */
function onSignals(work: () => Promise<void>, exec: Exec, lockPath: string, tell: (e: unknown) => void): void {
  const end = (wrong?: { error: unknown }): void => {
    // Where nobody waited for the work: a program behind the screen would run on without setup.
    void exec.stopAll(true);
    dropTempDirs();
    try {
      const lock = JSON.parse(readFileSync(lockPath, "utf8")) as { pid?: number };
      if (lock.pid === process.pid) rmSync(lockPath, { force: true });
    } catch {
      // no lock of ours
    }
    if (wrong === undefined) process.stderr.write("\nInterrupted. Re-run setup to continue.\n");
    else tell(wrong.error);
    process.exit(wrong === undefined ? 130 : 1);
  };
  let first = 0;
  const stop = (wrong?: { error: unknown }): void => {
    // The end that came first goes on: a line that nobody reads any more is an error for each line.
    if (signalled) return;
    signalled = true;
    first = performance.now();
    standStill();
    void ending(work).then(() => end(wrong), () => end(wrong));
  };
  const told = (signal: NodeJS.Signals): void => {
    if (signal === "SIGINT" && meantForAnother()) return;
    // Another one does not wait.
    if (signalled && performance.now() - first >= DEFAULTS.setupSameSignalMs) end();
    stop();
  };
  for (const signal of ["SIGINT", "SIGTERM", "SIGHUP", "SIGQUIT"] as const) process.on(signal, told);
  for (const out of [process.stdout, process.stderr]) out.on("error", () => stop());
  process.on("uncaughtException", (error) => stop({ error }));
}
