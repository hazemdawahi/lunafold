import type { Ctx } from "../context.ts";
import { routerUrl } from "../context.ts";
import { wranglerFor } from "./common.ts";

/**
 * SEC-14, S-4: a wrangler login made by setup ends with `wrangler logout` unless the owner keeps it; a login that
 * existed before setup is kept unless the owner signs out. On macOS wrangler's keyring key is readable by any
 * program running as the owner, so a kept login is a live credential for the account.
 */
export async function wranglerLogout(ctx: Ctx): Promise<void> {
  const { io, session } = ctx;
  if (!session.loggedInBySetup && !session.loggedInBefore) return;
  const risk = "Any program running as you can read that login and use your Cloudflare account (the Worker, the bucket, the Fly token).";
  const stay = session.loggedInBySetup
    ? await io.prompt.confirm(`Stay signed in to Cloudflare with wrangler on this Mac? ${risk}`, false)
    : await io.prompt.confirm(`Stay signed in to Cloudflare with the wrangler login you had before setup? ${risk}`, true);
  if (stay) {
    io.out.info("The login is in wrangler's keyring store: your own wrangler commands use it after `npx wrangler auth keyring enable`. Sign out with `npx wrangler logout`.");
    return;
  }
  await wranglerFor(ctx).logout();
  session.loggedInBySetup = false;
  session.loggedInBefore = false;
  io.out.success("Signed out of Cloudflare (wrangler logout).");
}

export async function doctor(ctx: Ctx): Promise<void> {
  const { io, paths } = ctx;
  io.out.step("Checking the installation (lunafold doctor)");
  if (!(await io.lunafold.doctor(paths.bin))) {
    io.out.warn("`lunafold doctor` reported problems (above). Re-run it after fixing them.");
  }
}

export function summary(ctx: Ctx): void {
  const { io, state } = ctx;
  const pending: string[] = [];
  if (state.done.hooks === undefined) pending.push("Claude Code hooks (`lunafold hooks install`)");
  if (state.cloudflare?.plan === "paid" && state.cloudflare.spendLimitsConfirmedAt === undefined) pending.push("Cloudflare spending limits");
  if (state.machine?.provider === "fly" && state.fly?.spendAlertConfirmedAt === undefined) pending.push("Fly spend alert");
  io.out.step("Done");
  io.out.info(
    [
      `Router:  ${routerUrl(ctx)}`,
      `Folder:  ${state.folder?.path ?? ""} (space "${state.bootstrap?.spaceName ?? state.folder?.name ?? ""}")`,
      `Machine: ${state.machine?.provider === "fly" ? `Fly app ${state.fly?.app} (${state.fly?.region})` : state.machine?.provider === "own" ? "own Linux machine" : "none"}`,
      "Open the router address on your phone and sign in with your passkey.",
    ].join("\n"),
  );
  if (pending.length > 0) io.out.warn(`Still to do: ${pending.join("; ")}.`);
}
