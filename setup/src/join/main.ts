// `npx lunafold join [<workspace> | <address> | <address>/<code>]`. Its options are its own: args.ts of setup never sees them.
import type { Ctx } from "../context.ts";
import { report } from "../errors.ts";
import { closeRun, type MainDeps, openRun, stopRun } from "../open-run.ts";
import { forHere } from "../ui/look.ts";
import { parseJoinArgs } from "./args.ts";
import { joinRun, SAME_AGAIN } from "./run.ts";

/** `argv`: what stands after `join`. Answers the exit status. */
export async function runJoin(argv: readonly string[], deps: MainDeps): Promise<number> {
  const args = parseJoinArgs(argv);
  if ("text" in args) {
    if (args.status === 0) process.stdout.write(forHere(args.text));
    else deps.write(forHere(args.text));
    return args.status;
  }
  let ctx: Ctx | null = null;
  try {
    ctx = await openRun(args.opts, deps);
    ctx.session.goOn = SAME_AGAIN;
    if (await joinRun(ctx, args)) await showWhatComes(ctx);
    await closeRun(ctx);
    return 0;
  } catch (e) {
    if (ctx === null) report(e, deps.write, args.opts.verbose);
    else await stopRun(ctx, e, deps);
    return 1;
  }
}

/**
 * Counts what comes in front of the person, until his work is here (state.md §13.8). All of it comes without this too, so
 * how this ends says nothing about the join.
 */
async function showWhatComes({ io, paths }: Ctx): Promise<void> {
  if (!io.prompt.interactive || process.stdout.isTTY !== true) return;
  await io.exec.run(paths.bin, ["back", "--watch"], { inherit: true }).catch(() => undefined);
}
