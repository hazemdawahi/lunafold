// What the installed program does between itself and the person (contracts/trust.md §14 to §16): keys, the recovery code, the
// number and the yes, on this computer's own page or its own terminal. Setup sees none of them. It names the step, starts the
// program with the terminal and reads one answer.
import { type Ctx, persist } from "../context.ts";
import { GOES_ON, SetupError } from "../errors.ts";
import type { TrustNo } from "../io/types.ts";

/** The program's own words for a no. */
export const stopOf = ({ code, what, fix }: TrustNo): SetupError => new SetupError(code, what, fix ?? GOES_ON);

/**
 * This computer in its list of machines: the first one of a new workspace, with the recovery code, or a new first list after
 * `--recover`. A computer that is in its list already hears nothing. `taken`: another computer was quicker and the person
 * was told so in the run before, or this one was taken off the list: it joins. `no_screen`: nobody can read a code here.
 */
export async function inTheList(ctx: Ctx, at: { n: number; of: number }): Promise<"in" | "taken" | "no_screen"> {
  const { io, opts, paths, session, state } = ctx;
  const known = state.done.trust !== undefined;
  if (!known) {
    io.out.step("Your recovery code", at);
    io.out.info(`${io.browser.here ? "It opens in your browser now." : "It comes here in your terminal."} Save it, then confirm.`);
  }
  // Only the run that took the hub back holds this token, and a list of before counts for nothing then.
  const anew = !known && opts.recover && session.adminToken !== undefined;
  const answer = await io.lunafold.trust(paths.bin, anew ? "new" : "first", anew ? { adminToken: session.adminToken } : {});
  // Every other no is a stop with the program's words.
  if (!answer.ok) {
    // Who began there is only the hub's word, so the person reads it first. The run after that joins.
    if (answer.code === "taken" && state.taken === undefined) {
      state.taken = true;
      await persist(ctx);
      throw stopOf(answer);
    }
    if (answer.code === "taken" || answer.code === "removed") {
      // The run goes on as a join now, so the program's "run it again" is behind him. What it means if he does not know that computer is not.
      io.out.warn(answer.code === "taken" ? `${answer.what} If it is not yours, somebody is in your Cloudflare account: change its password.` : answer.what);
      return "taken";
    }
    // The hub is there by now, so the program's "nothing was changed" is not all of it.
    if (answer.code === "no" || answer.code === "nobody") throw new SetupError(answer.code, "Nobody confirmed the recovery code.", GOES_ON);
    if (answer.code !== "no_screen") throw stopOf(answer);
    io.out.fail({ what: answer.what, fix: answer.fix ?? "run `npx lunafold` in a terminal of your own. It shows your recovery code." });
    return "no_screen";
  }
  if (known) return "in";
  state.done.trust = io.clock.now();
  delete state.listAnew;
  await persist(ctx);
  io.out.success("Your recovery code is saved. This computer is in your list of machines.");
  return "in";
}
