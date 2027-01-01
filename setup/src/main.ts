import { spawnSync } from "node:child_process";
import { runAdd } from "./add/main.ts";
import { type Options, parseOptions, usage } from "./args.ts";
import { awakeOn, type Ctx, pathsFor, sessionsOn } from "./context.ts";
import { report } from "./errors.ts";
import { runJoin } from "./join/main.ts";
import { closeRun, type MainDeps, mainDeps, openRun, packageVersion, stopRun } from "./open-run.ts";
import { runAdapter, runInit } from "./steps/init.ts";
import { runUninstall } from "./steps/uninstall.ts";
import { forHere } from "./ui/look.ts";

// The failure report lives in errors.ts, so a test can print setup's own words without loading the whole of setup.
export { report };

/** Answers the exit status: 0 done, 1 stopped, 2 a wrong command line or no terminal. A signal ends the process itself, with 130. */
export async function main(argv: readonly string[], given: Partial<MainDeps> = {}): Promise<number> {
  const deps = mainDeps(given);
  // Commands with options of their own.
  if (argv[0] === "add") return runAdd(argv.slice(1), deps);
  if (argv[0] === "join") return runJoin(argv.slice(1), deps);
  // `npx lunafold user@server`: the same command as on every computer, with the server's address.
  if (argv[0]?.includes("@") && !argv[0].startsWith("-")) return runAdd(argv, deps);
  // After `npm install -g` this package can stand before the program on the PATH, as with nvm: a command of the program is the program's.
  if (/^[a-z]/.test(argv[0] ?? "") && !["init", "uninstall", "help"].includes(argv[0]!)) {
    const { fs, sys } = deps.makeIo(packageVersion(deps.root), {});
    const { bin } = pathsFor(sys.home, sys.platform);
    if ((await fs.stat(bin)) !== null) return spawnSync(bin, argv, { stdio: "inherit" }).status ?? 130;
  }
  const sessions = sessionsOn({ io: { sys: process } });
  let opts: Options;
  try {
    opts = parseOptions(argv, sessions, awakeOn({ io: { sys: process } }));
  } catch (e) {
    report(e, deps.write);
    return 2;
  }
  if (opts.command === "help") {
    process.stdout.write(forHere(usage(sessions)));
    return 0;
  }
  if (opts.command === "version") {
    process.stdout.write(`${packageVersion(deps.root)}\n`);
    return 0;
  }
  let ctx: Ctx | null = null;
  try {
    ctx = await openRun(opts, deps);
    let status = 0;
    if (opts.command === "uninstall") await runUninstall(ctx);
    else if (opts.adapter) await runAdapter(ctx);
    else status = await runInit(ctx);
    await closeRun(ctx);
    return status;
  } catch (e) {
    if (ctx === null) report(e, deps.write, opts.verbose);
    else await stopRun(ctx, e, deps);
    return 1;
  }
}
