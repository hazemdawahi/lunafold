// What every command of setup starts from: the package, this computer, the record, and one way out for all of them.
// main.ts, add/main.ts and join/main.ts use it, so none of them imports another.
import { existsSync, readFileSync, rmSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import type { Options } from "./args.ts";
import { type Ctx, exitWork, pathsFor, type Session } from "./context.ts";
import { DEFAULTS } from "./contract.ts";
import { report, SetupError } from "./errors.ts";
import { dryRunIo } from "./io/dry-run.ts";
import { ending, meantForAnother, never, standStill } from "./io/over.ts";
import { realIo } from "./io/real.ts";
import type { Exec, Io, IoOptions } from "./io/types.ts";
import { parseReleaseDigests } from "./lib/release.ts";
import { liveTempDirs } from "./lib/temp.ts";
import { NOTHING, whatExists } from "./run/exists.ts";
import { emptyState, loadState, type SetupState } from "./state.ts";
import { lay, lookOf } from "./ui/look.ts";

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

/** A build from source has that of the release before its code, which scripts/from-source.mjs notes beside package.json (D-1768). */
export const packageVersion = (root: string): string => {
  const source = join(root, "source-version");
  if (existsSync(source)) return readFileSync(source, "utf8").trim();
  return (JSON.parse(readFileSync(join(root, "package.json"), "utf8")) as { version: string }).version;
};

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
  const paths = pathsFor(io.sys.home, io.sys.platform);
  const exit = exitWork();
  exit.add(() => io.keys.close());
  exit.add(() => io.exec.stopAll());
  const session: Session = {};
  let ctx: Ctx | undefined;
  if (deps.installSignalHandlers) {
    onSignals({
      work: () => exit.run(),
      exec: io.exec,
      lockPath: paths.lock,
      say: () => sayCut(io, ctx, deps),
      tell(e) {
        report(e, deps.write, opts.verbose);
        if (ctx !== undefined) deps.write(atMargin(lastLine(ctx, "stop")));
      },
    });
  }
  state = await loadState(io.fs, paths.state).catch((e: unknown) => {
    // It takes away what is there, also without a record that can be read.
    if (opts.command === "uninstall" && e instanceof SetupError) return emptyState();
    throw e;
  });
  ctx = {
    io,
    opts,
    pkg: { root, version, digests },
    paths,
    session,
    state,
    dryRun: opts.dryRun,
    exit,
    made: new Set(),
  };
  return ctx;
}

const atMargin = (text: string): string => (text === "" ? "" : `${lay(lookOf(process.stderr), text, { indent: 2 }).join("\n")}\n`);

/** What stands last when a run ends before its end. `uninstall` and `init --adapter` say themselves what they did. */
function lastLine(ctx: Ctx, after: "stop" | "cut"): string {
  if (ctx.opts.command === "init" && !ctx.opts.adapter) return whatExists(ctx, after);
  if (ctx.opts.command === "join") {
    // A stop of `join` that made nothing says so itself, or its fix is all there is to say.
    // Cloudflare's tool alone is no news: the next try finds it.
    if (after === "stop") return [...(ctx.made ?? [])].some((what) => what !== "tool") ? whatExists(ctx, after) : "";
    const there = whatExists(ctx, after);
    return there === NOTHING && ctx.session.goOn !== undefined ? `${NOTHING} ${ctx.session.goOn}.` : there;
  }
  return after === "cut" ? "Run the same command again to go on." : "";
}

/** What a run that a signal ends says at once. No `ctx`: it had not got to its record. */
export function sayCut(io: Pick<Io, "keys">, ctx: Ctx | undefined, { write }: Pick<MainDeps, "write">): void {
  // The line that waits goes first: nothing is drawn over what is said now.
  io.keys.close();
  write(`\n${atMargin(`Stopped. ${ctx === undefined ? NOTHING : lastLine(ctx, "cut")}`)}`);
}

/** The end of a run that stopped: what went wrong and what helps, the end of all that setup started, and what is there. */
export async function stopRun(ctx: Ctx, e: unknown, { write }: Pick<MainDeps, "write">): Promise<void> {
  if (signalled) return never();
  ctx.io.keys.close();
  report(e, write, ctx.opts.verbose, ctx.io.clock.now());
  await closeRun(ctx);
  // A system that setup does not know is told that, and no more.
  if (e instanceof SetupError && e.code === "unsupported_platform") return;
  write(atMargin(e instanceof SetupError && e.changedNothing ? "Nothing was changed." : lastLine(ctx, "stop")));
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

interface Ends {
  /** The exit work of the run. */
  work: () => Promise<void>;
  exec: Exec;
  lockPath: string;
  /** The words of a run that a signal ends. */
  say: () => void;
  /** Those of an error of our own. */
  tell: (e: unknown) => void;
}

/**
 * Every end that no step of the run sees: Ctrl-C, a stop from outside, a closed window, nobody who reads setup's lines any
 * more, an error of our own that nothing caught. Each does the exit work, then takes away what holds secrets and our lock.
 */
function onSignals({ work, exec, lockPath, say, tell }: Ends): void {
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
    if (wrong !== undefined) tell(wrong.error);
    process.exit(wrong === undefined ? 130 : 1);
  };
  let first = 0;
  const stop = (wrong?: { error: unknown }): void => {
    // The end that came first goes on: a line that nobody reads any more is an error for each line.
    if (signalled) return;
    signalled = true;
    first = performance.now();
    standStill();
    // At once: the end of a sign-in can take seconds. What is being made right now is in it too.
    if (wrong === undefined) say();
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
