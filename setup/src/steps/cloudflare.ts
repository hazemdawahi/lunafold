// Step 2a: Cloudflare plan, sign-in (wrangler with the OS keyring, or a scoped API token), account, spending limits.
import { DASHBOARD } from "../constants.ts";
import { FREE_PLAN_DEFAULTS, type Plan } from "../contract.ts";
import { type Ctx, persist } from "../context.ts";
import { SetupError } from "../errors.ts";
import type { CloudflareAccount } from "../io/types.ts";
import { wranglerFor } from "./common.ts";

export async function cloudflarePlan(ctx: Ctx): Promise<Plan> {
  const { io, opts, state } = ctx;
  const known = state.cloudflare?.plan;
  if (opts.plan !== undefined) return opts.plan;
  if (known !== undefined) return known;
  const freeMb = Math.round(FREE_PLAN_DEFAULTS.webdavPutMaxBytes / 1048576);
  return io.prompt.select<Plan>(
    "Which Cloudflare Workers plan does your account have?",
    [
      { value: "free", label: `Workers Free (uploads through WebDAV up to ${freeMb} MB, ${FREE_PLAN_DEFAULTS.workerCpuMs} ms CPU per request)` },
      { value: "paid", label: "Workers Paid ($5/month: large uploads, more CPU and requests)" },
    ],
    "free",
  );
}

async function pickAccount(ctx: Ctx, accounts: CloudflareAccount[]): Promise<CloudflareAccount> {
  const { io, opts, state } = ctx;
  const wanted = opts.accountId ?? state.cloudflare?.accountId;
  if (wanted !== undefined) {
    const found = accounts.find((a) => a.id === wanted);
    if (found) return found;
    if (accounts.length === 0) return { id: wanted, name: state.cloudflare?.accountName ?? wanted };
    throw new SetupError("cloudflare_account_unknown", `This Cloudflare login cannot see account ${wanted}.`);
  }
  if (accounts.length === 0) {
    throw new SetupError("cloudflare_account_unknown", "Cannot list your Cloudflare accounts.", "Pass --account-id <id>.");
  }
  const first = accounts[0] as CloudflareAccount;
  if (accounts.length === 1) return first;
  const id = await io.prompt.select(
    "Which Cloudflare account?",
    accounts.map((a) => ({ value: a.id, label: `${a.name} (${a.id})` })),
    first.id,
  );
  return accounts.find((a) => a.id === id) ?? first;
}

export async function cloudflareSignIn(ctx: Ctx): Promise<void> {
  const { io, session, state } = ctx;
  const plan = await cloudflarePlan(ctx);
  const envToken = io.sys.env.CLOUDFLARE_API_TOKEN;
  if (envToken !== undefined && envToken !== "") {
    session.cloudflareApiToken = envToken;
    session.cloudflareToken = envToken;
    io.out.info("Using the API token in CLOUDFLARE_API_TOKEN (kept in memory only).");
  }
  const wrangler = wranglerFor(ctx);
  let who = await wrangler.whoami();
  if (who.migratedPlaintextLogin === true) {
    io.out.warn(
      "wrangler moved your existing Cloudflare login from its plaintext file into its keyring store (setup runs it with CLOUDFLARE_AUTH_USE_KEYRING=true). Your own wrangler commands find that login again after `npx wrangler auth keyring enable`. The store's key is in your login keychain, readable without a prompt by any program running as you.",
    );
  }
  if (who.loggedIn && session.cloudflareApiToken === undefined) session.loggedInBefore = true;
  if (!who.loggedIn) {
    if (session.cloudflareApiToken !== undefined) {
      throw new SetupError("cloudflare_auth_failed", "Cloudflare did not accept CLOUDFLARE_API_TOKEN.");
    }
    io.out.info(
      "Sign in to Cloudflare in the browser (wrangler login). wrangler keeps the login in its own store, whose key sits in your login keychain where any program running as you can read it; setup offers to sign out at the end.",
    );
    await wrangler.login();
    session.loggedInBySetup = true;
    who = await wrangler.whoami();
    if (!who.loggedIn) throw new SetupError("cloudflare_auth_failed", "Cloudflare sign-in did not complete.");
  }
  const account = await pickAccount(ctx, who.accounts);
  if (session.cloudflareToken === undefined) session.cloudflareToken = await wrangler.authToken();
  const storage = ctx.opts.storage ?? state.cloudflare?.storage ?? "r2";
  if (state.cloudflare !== undefined && state.cloudflare.accountId !== account.id && state.router?.deployedAt !== undefined) {
    throw new SetupError(
      "cloudflare_account_changed",
      `This Mac's deployment lives in Cloudflare account ${state.cloudflare.accountId}, not ${account.id}.`,
      "Sign in to that account (npx wrangler logout, then re-run).",
    );
  }
  state.cloudflare = {
    ...state.cloudflare,
    plan,
    accountId: account.id,
    accountName: account.name,
    storage,
  };
  await persist(ctx);
  io.out.success(`Cloudflare account ${account.name}${who.email ? ` (${who.email})` : ""}, plan ${plan}.`);
}

/** SEC-10/SEC-11: no verified API sets spend limits, so the owner sets them and confirms. */
export async function spendingLimits(ctx: Ctx): Promise<void> {
  const { io, state } = ctx;
  const cf = state.cloudflare;
  if (cf === undefined || cf.spendLimitsConfirmedAt !== undefined) return;
  if (cf.plan === "free") {
    io.out.info("Workers Free has no usage billing: requests above the free limits fail instead of costing money.");
    return;
  }
  io.out.info(
    [
      "Set spending limits for Workers and Durable Objects so a bug or an attack cannot run up your bill:",
      `${DASHBOARD.cloudflare} → your account → Billing → Spend limits`,
      `Guide: ${DASHBOARD.spendLimitsGuide}`,
    ].join("\n"),
  );
  if (await io.prompt.confirm("Have you set the Cloudflare spending limits?", true)) {
    cf.spendLimitsConfirmedAt = io.clock.now();
    await persist(ctx);
  } else {
    io.out.warn("Continuing without confirmed spending limits; setup asks again next time.");
  }
}
