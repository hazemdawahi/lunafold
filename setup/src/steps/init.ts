// `init --adapter`: one part of setup alone. The whole run is steps/start.ts.
import type { Ctx } from "../context.ts";
import { SetupError } from "../errors.ts";
import { FIRST_AGENT } from "../run/agents.ts";
import { endLeftSignIns } from "./cloudflare.ts";
import { acpAdapter } from "./laptop.ts";
import { acquireLock, checkPlatform, clearLeft } from "./preflight.ts";

export { runInit } from "./start.ts";

/**
 * `init --adapter` (`lunafold setup --adapter`, doctor's fix, agents.md §2.1): only Claude's ACP adapter (npm and its
 * registry), under the setup lock; no question, no other step, nothing else installed or restarted. The daemon needs no
 * restart: it looks for the adapter at each session start, and doctor reads its version from disk.
 */
export async function runAdapter(ctx: Ctx): Promise<void> {
  const { io } = ctx;
  if (ctx.dryRun) io.out.warn("Dry run: every step is printed, nothing is changed or contacted.");
  await checkPlatform(ctx);
  await io.fs.mkdir(ctx.paths.dir, 0o700);
  const unlock = ctx.dryRun ? null : await acquireLock(ctx);
  try {
    await clearLeft(ctx);
    await endLeftSignIns(ctx);
    if (!(await acpAdapter(ctx, ctx.state.binary?.sha256))) {
      throw new SetupError("adapter_not_installed", `${FIRST_AGENT.name}'s part is not installed.`, "do what stands above, then run `npx lunafold init --adapter` again.");
    }
  } finally {
    if (!ctx.dryRun) {
      await clearLeft(ctx);
      await unlock?.();
    }
  }
}
