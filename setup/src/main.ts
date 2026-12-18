import { existsSync, readFileSync, rmSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { type Options, parseOptions, USAGE } from "./args.ts";
import { type Ctx, pathsFor } from "./context.ts";
import { ApiError, SetupError } from "./errors.ts";
import { dryRunIo } from "./io/dry-run.ts";
import { realIo } from "./io/real.ts";
import type { Io } from "./io/types.ts";
import { parseReleaseDigests } from "./lib/release.ts";
import { liveTempDirs } from "./lib/temp.ts";
import { loadState } from "./state.ts";
import { runAdapter, runInit } from "./steps/init.ts";
import { runUninstall } from "./steps/uninstall.ts";

/** dist/cli.js (published) or src/main.ts (checkout): the package root is one level up. */
export const packageRoot = (): string => dirname(dirname(fileURLToPath(import.meta.url)));

export function report(e: unknown, write: (s: string) => void): void {
  if (e instanceof SetupError) {
    write(`\nSetup stopped: ${e.message}\n${e.hint ? `${e.hint}\n` : ""}`);
  } else if (e instanceof ApiError) {
    write(`\nSetup stopped: ${e.message}\nRe-run setup to continue; finished steps are skipped.\n`);
  } else {
    write(`\nSetup stopped by an unexpected error: ${e instanceof Error ? (e.stack ?? e.message) : String(e)}\n`);
  }
}

/** Ctrl-C: delete secrets temp folders now (their `finally` would not run), drop our lock, exit. */
function onSignal(lockPath: string): void {
  for (const dir of liveTempDirs()) rmSync(dir, { recursive: true, force: true });
  try {
    const lock = JSON.parse(readFileSync(lockPath, "utf8")) as { pid?: number };
    if (lock.pid === process.pid) rmSync(lockPath, { force: true });
  } catch {
    // no lock of ours
  }
  process.stderr.write("\nInterrupted. Re-run setup to continue.\n");
  process.exit(130);
}

export interface MainDeps {
  root: string;
  /** Builds the real Io; tests pass a fake world. */
  makeIo: (version: string) => Io;
  write: (s: string) => void;
  installSignalHandlers: boolean;
}

export async function main(argv: readonly string[], deps: Partial<MainDeps> = {}): Promise<number> {
  const write = deps.write ?? ((s: string) => void process.stderr.write(s));
  let opts: Options;
  try {
    opts = parseOptions(argv);
  } catch (e) {
    report(e, write);
    return 2;
  }
  const root = deps.root ?? packageRoot();
  const version = (JSON.parse(readFileSync(join(root, "package.json"), "utf8")) as { version: string }).version;
  if (opts.command === "help") {
    process.stdout.write(USAGE);
    return 0;
  }
  if (opts.command === "version") {
    process.stdout.write(`${version}\n`);
    return 0;
  }
  try {
    const digestsPath = join(root, "release-digests.json");
    const digests =
      opts.dev === undefined && existsSync(digestsPath) ? parseReleaseDigests(readFileSync(digestsPath, "utf8"), version) : null;
    const base = (deps.makeIo ?? realIo)(version);
    const io = opts.dryRun ? dryRunIo(base) : base;
    const paths = pathsFor(io.sys.home);
    if (deps.installSignalHandlers ?? true) {
      process.once("SIGINT", () => onSignal(paths.lock));
      process.once("SIGTERM", () => onSignal(paths.lock));
    }
    const ctx: Ctx = {
      io,
      opts,
      pkg: { root, version, digests },
      paths,
      session: {},
      state: await loadState(io.fs, paths.state),
      dryRun: opts.dryRun,
    };
    if (opts.command === "init") await (opts.adapter ? runAdapter(ctx) : runInit(ctx));
    else await runUninstall(ctx);
    return 0;
  } catch (e) {
    report(e, write);
    return 1;
  }
}
