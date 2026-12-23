import { runAdd } from "./add/main.ts";
import { type Options, parseOptions, USAGE } from "./args.ts";
import type { Ctx } from "./context.ts";
import { report } from "./errors.ts";
import { runJoin } from "./join/main.ts";
import { closeRun, type MainDeps, mainDeps, openRun, packageVersion } from "./open-run.ts";
import { runAdapter, runInit } from "./steps/init.ts";
import { runUninstall } from "./steps/uninstall.ts";

// The failure report lives in errors.ts, so a test can print setup's own words without loading the whole of setup.
export { report };

/** Answers the exit status: 0 done, 1 stopped, 2 a wrong command line. A signal ends the process itself, with 130. */
export async function main(argv: readonly string[], given: Partial<MainDeps> = {}): Promise<number> {
  const deps = mainDeps(given);
  // Commands with options of their own.
  if (argv[0] === "add") return runAdd(argv.slice(1), deps);
  if (argv[0] === "join") return runJoin(argv.slice(1), deps);
  let opts: Options;
  try {
    opts = parseOptions(argv);
  } catch (e) {
    report(e, deps.write);
    return 2;
  }
  if (opts.command === "help") {
    process.stdout.write(USAGE);
    return 0;
  }
  if (opts.command === "version") {
    process.stdout.write(`${packageVersion(deps.root)}\n`);
    return 0;
  }
  let ctx: Ctx | null = null;
  try {
    ctx = await openRun(opts, deps);
    if (opts.command === "init") await (opts.adapter ? runAdapter(ctx) : runInit(ctx));
    else await runUninstall(ctx);
    await closeRun(ctx);
    return 0;
  } catch (e) {
    if (ctx !== null) await closeRun(ctx);
    report(e, deps.write, opts.verbose);
    return 1;
  }
}
