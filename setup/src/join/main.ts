// `npx lunafold join [<workspace> | <address> | <address>/<code>]`. Its options are its own: args.ts of setup never sees them.
import type { Ctx } from "../context.ts";
import { report } from "../errors.ts";
import { closeRun, type MainDeps, openRun, stopRun } from "../open-run.ts";
import { parseJoinArgs } from "./args.ts";
import { joinRun, SAME_AGAIN } from "./run.ts";

/** `argv`: what stands after `join`. Answers the exit status. */
export async function runJoin(argv: readonly string[], deps: MainDeps): Promise<number> {
  const args = parseJoinArgs(argv);
  if ("text" in args) {
    if (args.status === 0) process.stdout.write(args.text);
    else deps.write(args.text);
    return args.status;
  }
  let ctx: Ctx | null = null;
  try {
    ctx = await openRun(args.opts, deps);
    ctx.session.goOn = SAME_AGAIN;
    await joinRun(ctx, args);
    await closeRun(ctx);
    return 0;
  } catch (e) {
    if (ctx === null) report(e, deps.write, args.opts.verbose);
    else await stopRun(ctx, e, deps);
    return 1;
  }
}
