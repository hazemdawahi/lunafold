import type { Ctx } from "../context.ts";
import { persist, routerUrl } from "../context.ts";
import {
  PATH_EXPORT,
  PATH_LINE,
  PATH_MARKER,
  hasPathLine,
  loginProfile,
  onPath,
  pathLineCommentedOut,
  readProfile,
  tilde,
  withPathLine,
  writeProfile,
} from "../lib/shell-path.ts";
import { wranglerFor } from "./common.ts";

/**
 * The `lunafold` command on PATH: unless ~/.lunafold/bin is on PATH already, adds one marked line to the login
 * shell's profile (lib/shell-path.ts) without asking (D-126), which uninstall removes. `--no-modify-path` (kept in
 * setup-state.json for later runs), or a shell setup does not write, gets the line to add by hand. A profile setup
 * cannot read or write (EACCES, a directory) gets the same: it must not fail a run that set everything up. A marked
 * line the owner commented out is the owner's choice: setup adds nothing.
 */
export async function commandOnPath(ctx: Ctx): Promise<void> {
  const { io, opts, paths, state } = ctx;
  if (!opts.modifyPath && state.noModifyPath !== true) {
    state.noModifyPath = true;
    await persist(ctx);
  }
  if (onPath(io.sys.env.PATH, paths.binDir)) return;
  io.out.step("The lunafold command");
  const byHand = (where: string) => io.out.info(`To use the \`lunafold\` command, add this line to ${where}:\n  ${PATH_EXPORT}`);
  let profile: string | null = null;
  let text: string | null;
  try {
    profile = await loginProfile(io.fs, io.sys.home, io.sys.env);
    if (profile === null) {
      io.out.info("To use the `lunafold` command, add ~/.lunafold/bin to your PATH in your shell's startup file (setup writes it for zsh and bash).");
      return;
    }
    text = await readProfile(io.fs, profile);
  } catch (e) {
    io.out.warn(`Could not read your shell profile: ${(e as Error).message}`);
    return byHand(profile === null ? "your shell profile" : tilde(io.sys.home, profile));
  }
  const shown = tilde(io.sys.home, profile);
  if (text !== null && hasPathLine(text)) {
    io.out.info(`${shown} puts ~/.lunafold/bin on your PATH: open a new terminal to use the \`lunafold\` command.`);
    return;
  }
  if (text !== null && pathLineCommentedOut(text)) {
    io.out.info(`${shown} has setup's PATH line commented out, so setup leaves it as it is.`);
    return;
  }
  if (state.noModifyPath === true) return byHand(shown);
  if (ctx.dryRun) {
    io.out.info(`Would add this line to ${shown}:\n  ${PATH_LINE}`);
    return;
  }
  try {
    await writeProfile(io.fs, profile, withPathLine(text));
  } catch (e) {
    io.out.warn(`Could not write ${shown}: ${(e as Error).message}`);
    return byHand(shown);
  }
  state.pathLine = { profile, created: text === null };
  await persist(ctx);
  io.out.success(
    `Added ~/.lunafold/bin to your PATH in ${shown} with a line marked "${PATH_MARKER}" (uninstall removes it): open a new terminal to use the \`lunafold\` command.`,
  );
}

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

/**
 * D-130, as SEC-14 and S-4 for wrangler: a flyctl login setup made in this run ends with `fly auth logout` unless the
 * owner keeps it; one from before setup that setup used is kept unless the owner signs out. Asked once. flyctl keeps
 * the login in ~/.fly, readable by any program running as the owner.
 */
export async function flyLogout(ctx: Ctx): Promise<void> {
  const { io, session } = ctx;
  const bySetup = session.flyLoggedInBySetup === true;
  if (!bySetup && session.flyLoggedInBefore !== true) return;
  session.flyLoggedInBySetup = false;
  session.flyLoggedInBefore = false;
  const risk = "Any program running as you can read that login and use your Fly account (the machine and its secrets, and new machines on your bill).";
  const stay = bySetup
    ? await io.prompt.confirm(`Stay signed in to Fly with flyctl on this Mac? ${risk}`, false)
    : await io.prompt.confirm(`Stay signed in to Fly with the flyctl login you had before setup? ${risk}`, true);
  if (stay) {
    io.out.info("flyctl keeps the login in ~/.fly. Sign out with `fly auth logout`.");
    return;
  }
  try {
    await io.flyctl.logout();
    io.out.success("Signed out of Fly (fly auth logout).");
  } catch (e) {
    io.out.warn(`${(e as Error).message}\nSign out with \`fly auth logout\`.`);
  }
}

export async function doctor(ctx: Ctx): Promise<void> {
  const { io, paths } = ctx;
  io.out.step("Checking the installation (lunafold doctor)");
  if (!(await io.lunafold.doctor(paths.bin))) {
    io.out.warn("`lunafold doctor` reported problems (above). Re-run it after fixing them.");
  }
}

export function summary(ctx: Ctx): void {
  const { io, state, session } = ctx;
  const pending: string[] = [];
  if (session.signInLater !== undefined) pending.push(`Claude's sign-in on your server (\`${session.signInLater}\`)`);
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
