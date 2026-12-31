// Setup's own sign-in at Cloudflare, the account it works in, and the end of that sign-in (config.md §4 and §7; D-635,
// D-636). Every call to the account goes through `ask` or `guarded`, which know what to do when Cloudflare refuses one.
import { SIGN_IN_PERMISSIONS } from "../constants.ts";
import { DEFAULTS } from "../contract.ts";
import { type Ctx, persist } from "../context.ts";
import { aborted, ApiError, SetupError } from "../errors.ts";
import { CF } from "../io/cloudflare-api.ts";
import type { CloudflareAccount, CloudflareApi, SignInEnd, Wait, WranglerWhoami } from "../io/types.ts";
import { backoffMs, withRetry } from "../lib/retry.ts";
import { dropTempDir, openTempDir, SIGN_IN_PREFIX, staleTempDirs } from "../lib/temp.ts";
import { platformOf } from "../platform/index.ts";
import type { Background } from "../run/background.ts";
import { hasHub } from "../state.ts";
import { loadTool, toolIsHere, toolLoaded } from "./cloudflare-tool.ts";
import { during, need, PAGE_CLOSED, type Trouble, untilEnter, wranglerFor } from "./common.ts";

// ---- one sign-in --------------------------------------------------------------------------------------------------

/** Lets the person sign in and choose Allow, in a fresh folder of its own. Every way it can end is an answer. */
async function askForAllow(ctx: Ctx): Promise<SignInEnd> {
  const { io, session } = ctx;
  // Not in the temporary folder: that one can lie in the linked folder, and other setups and users can use the same.
  session.cloudflareHome = await openTempDir(io.fs, ctx.paths.dir, SIGN_IN_PREFIX);
  ctx.exit?.add(() => endSignIn(ctx, true));
  const asking = (session.cloudflareAsking = new AbortController());
  let wait: Wait | undefined;
  let quiet: (() => void) | undefined;

  const inBrowser = (link: string) => {
    const open = () =>
      void io.browser
        .open(link)
        .catch(() => false)
        .then((opened) => {
          if (!opened && !asking.signal.aborted) io.out.info(`Open this link in your browser:\n${link}`);
        });
    open();
    wait = io.out.wait("Waiting for Allow in your browser");
    if (!io.prompt.interactive) return;
    quiet = io.keys.listen((key) => {
      if (key !== "enter") return false;
      open();
    });
    // Not at once: most people are on Cloudflare's page by then.
    void io.clock.sleep(DEFAULTS.setupHelpAfterMs).then(() => {
      if (!asking.signal.aborted) wait?.say(`Waiting for Allow in your browser. ${PAGE_CLOSED}`);
    });
  };
  const onAnyDevice = (link: string, code: string) => {
    // First: where nothing can move, a line under the code would push its top out of the window.
    io.out.info(`Check that Cloudflare's page shows ${code}. It works for 5 minutes.`);
    wait = io.out.code(link, "Waiting for Allow on Cloudflare's page", {
      scan: `Open this link on any device, or scan it with your phone:\n${link}`,
      open: "Open this link on any device:",
    });
  };

  try {
    return await wranglerFor(ctx).login({
      permissions: SIGN_IN_PERMISSIONS,
      way: io.browser.here ? "browser" : "device",
      onLink: (link, code) => (code === null ? inBrowser(link) : onAnyDevice(link, code)),
      signal: asking.signal,
    });
  } finally {
    // Nothing of this try speaks any more.
    asking.abort();
    delete session.cloudflareAsking;
    quiet?.();
    wait?.clear();
  }
}

const didNotWork = (why: string | null = null): Trouble => ({
  code: "cloudflare_auth_failed",
  what: "The Cloudflare sign-in did not work.",
  ...(why === null ? {} : { why }),
  fix: "press Enter to try again.",
});

/** The code of Cloudflare's in what its tool says went wrong; null: Cloudflare gave no answer. */
const codeIn = (said = ""): string | null => /\[code: (\d+)\]/.exec(said)?.[1] ?? null;

/** After Allow nothing came from Cloudflare: the sign-in is there, and the network is not. */
const silent = (why?: string): Trouble => ({
  code: "cloudflare_silent",
  what: "Cloudflare did not answer.",
  ...(why === undefined ? {} : { why }),
  fix: "look at your network, then press Enter.",
});

function troubleOf(ctx: Ctx, end: SignInEnd): Trouble {
  switch (end.end) {
    case "timed_out":
      return ctx.io.browser.here
        ? {
            code: "cloudflare_auth_failed",
            what: "The Cloudflare sign-in did not finish.",
            why: "nobody chose Allow in the browser, and its page waits 2 minutes.",
            fix: "press Enter to open the page again.",
          }
        : {
            code: "cloudflare_auth_failed",
            what: "The Cloudflare sign-in did not finish.",
            why: "the link works for 5 minutes, and nobody chose Allow.",
            fix: "press Enter for a new link.",
          };
    case "refused":
      return {
        code: "cloudflare_auth_failed",
        what: "Cloudflare did not allow access.",
        fix: "press Enter to try again, and choose Allow.",
      };
    case "port_in_use":
      return {
        code: "cloudflare_auth_failed",
        what: `The sign-in could not start: port 8976 on ${platformOf(ctx.io).thisComputer} is in use.`,
        why: "another Cloudflare sign-in may be waiting in another window.",
        fix: "finish or close it, then press Enter.",
      };
    case "failed":
      return didNotWork(end.why);
    default:
      return didNotWork();
  }
}

const PERMISSION_LEFT_OUT: Trouble = {
  code: "cloudflare_permission_left_out",
  what: "Cloudflare's page left out a permission that setup needs.",
  why: "one of its boxes was not ticked.",
  fix: "press Enter to sign in again, and keep every box ticked.",
};

/** The permissions that were asked for and not given; none when Cloudflare does not say what was given. */
function leftOut({ session }: Ctx): string[] {
  const given = session.cloudflarePermissions;
  return given === undefined ? [] : SIGN_IN_PERMISSIONS.filter((p) => !given.includes(p));
}

/** Who is signed in and what they may open, with the token for setup's own calls. A network that is away makes it slow. */
const whoIsIn = (ctx: Ctx): Promise<WranglerWhoami | Trouble> => during(ctx, "Looking at your account", askWho(ctx));

async function askWho(ctx: Ctx): Promise<WranglerWhoami | Trouble> {
  const { session } = ctx;
  for (let n = 1; ; n++) {
    try {
      const who = await wranglerFor(ctx).whoami();
      if (!who.loggedIn) return didNotWork();
      session.cloudflarePermissions = who.permissions;
      session.cloudflareToken = await wranglerFor(ctx).authToken();
      return who;
    } catch (e) {
      if (!(e instanceof SetupError)) throw e;
      // Allow was chosen. A network that fails for a moment right after it costs nobody a second click.
      if (n >= DEFAULTS.setupHttpAttempts) return codeIn(e.why) === null ? silent(e.why) : didNotWork(e.why);
      await ctx.io.clock.sleep(backoffMs(n));
    }
  }
}

/** One try, from the page to the list of accounts. The sign-in of the try before it ends first: it must not live on. */
async function signInOnce(ctx: Ctx): Promise<WranglerWhoami | Trouble> {
  await endSignIn(ctx);
  const end = await askForAllow(ctx);
  if (end.end === "signed_in") return whoIsIn(ctx);
  await endSignIn(ctx);
  if (end.end === "stopped") throw aborted();
  return troubleOf(ctx, end);
}

/** After Enter: where Allow was chosen, the sign-in that is there is asked first. A page opens only where that cannot help. */
async function onceMore(ctx: Ctx, { code }: Trouble): Promise<WranglerWhoami | Trouble> {
  if (code !== "cloudflare_silent" && code !== "cloudflare_no_account") return signInOnce(ctx);
  const again = await whoIsIn(ctx);
  // An account that was made meanwhile can belong to another login.
  const useless = "code" in again ? again.code !== "cloudflare_silent" : code === "cloudflare_no_account" && again.accounts.length === 0;
  return useless ? signInOnce(ctx) : again;
}

/**
 * Signs in and takes the account, as often as the person presses Enter. `midway`: the run works in that account already.
 * `tool`: what the first page waits for.
 */
async function signIn(ctx: Ctx, midway: boolean, tool?: () => Promise<void>): Promise<void> {
  const { io } = ctx;
  // Without a network its page would not load either: the run stops here, with the words for that.
  await withRetry(io.clock, () => io.cloudflare("").reached());
  // Before the words: who reads that the browser opens now looks for it.
  await tool?.();
  if (ctx.opts.command === "join") {
    io.out.info(`${io.browser.here ? "Cloudflare opens in your browser. Sign in" : "Sign in to Cloudflare"} with the account your hub is in.`);
  } else {
    const sign = ctx.state.cloudflare === undefined && !ctx.opts.recover ? "sign in or sign up" : "sign in";
    const page = io.browser.here && !ctx.dryRun ? ` Your browser opens now: ${sign}, then choose Allow.` : "";
    io.out.info(`Your hub runs in your own account there.${page}`);
  }
  for (let who = await signInOnce(ctx); ; ) {
    const trouble = "code" in who ? who : await takeAccount(ctx, who, midway);
    if (trouble === null) return;
    await untilEnter(ctx, trouble, trouble.code === "cloudflare_silent" ? "look at your network, then run the same command again." : undefined);
    who = await onceMore(ctx, trouble);
  }
}

// ---- its end ------------------------------------------------------------------------------------------------------

/**
 * Ends this run's own sign-in: Cloudflare is told, for at most setupSignOutTimeoutMs, and then its folder goes, whatever
 * the answer. It may run twice, and from a signal while the first one runs. `stopped`: the run ends before its time.
 */
export async function endSignIn(ctx: Ctx, stopped = false): Promise<void> {
  const { io, session } = ctx;
  const home = session.cloudflareHome;
  if (home === undefined) return;
  const asking = session.cloudflareAsking;
  if (asking !== undefined) {
    // One that is still open would write its login into the folder after it is gone.
    asking.abort();
    await io.exec.stopAll();
  }
  const worked = (work: Promise<void>) => work.then(() => true, () => false);
  const told = await worked(wranglerFor(ctx).logout());
  const deleted = await worked(dropTempDir(io.fs, home));
  if (session.cloudflareHome === home) {
    delete session.cloudflareHome;
    delete session.cloudflareToken;
    delete session.cloudflarePermissions;
  }
  if (!deleted) io.out.warn(`Setup's Cloudflare sign-in could not be deleted. Delete this folder: ${home}`);
  else if (!told) io.out.info("Cloudflare could not be told that setup's sign-in ended. It is deleted from this computer.");
  else if (stopped && asking === undefined && !ctx.dryRun) io.out.info("Setup ended the Cloudflare sign-in it made.");
}

/**
 * The sign-in that a killed run left behind ends as this run's own does, but nothing is loaded for it: without Cloudflare's
 * tool only its folder goes (D-920). Whatever comes of it stops nothing.
 */
export async function endLeftSignIns({ io, paths }: Ctx): Promise<void> {
  for (const home of await staleTempDirs(io.fs, paths.dir, io.sys.uid, [SIGN_IN_PREFIX])) {
    const tool = await toolIsHere({ io, paths }).catch(() => false);
    if (tool) await io.wrangler({ apiToken: null, accountId: null, home }).logout().catch(() => undefined);
    await io.fs.remove(home).catch(() => undefined);
  }
}

// ---- the account --------------------------------------------------------------------------------------------------

const inAnotherAccount = (name: string): string => `Your hub is in another Cloudflare account: ${name}.`;

/**
 * Takes the account by the rule of config.md §7 and says which: `--account-id`, this computer's record, the only one, the
 * one Cloudflare named after the sign-in's email, the first. The last two are a guess (`Session.cloudflareGuess`).
 */
async function takeAccount(ctx: Ctx, who: WranglerWhoami, midway: boolean): Promise<Trouble | null> {
  const { io, opts, session, state } = ctx;
  const kept = state.cloudflare;
  const byToken = session.cloudflareApiToken !== undefined;
  const wanted = opts.accountId;
  /** The one that was named or written down, for where nobody lists any. */
  let unlisted: CloudflareAccount | undefined;
  if (wanted !== undefined) unlisted = { id: wanted, name: kept?.accountId === wanted ? kept.accountName : wanted };
  else if (kept !== undefined) unlisted = { id: kept.accountId, name: kept.accountName };
  const accounts = ctx.dryRun && unlisted !== undefined ? [unlisted] : who.accounts;

  let account: CloudflareAccount | undefined;
  /** Nobody named it and nothing holds it: the line says how to take another one. */
  let guessed = false;
  let own: CloudflareAccount | undefined;
  if (accounts.length === 0) {
    if (!byToken) {
      if (leftOut(ctx).length > 0) return PERMISSION_LEFT_OUT;
      return {
        code: "cloudflare_no_account",
        what: "This Cloudflare sign-in has no account.",
        fix: "make one at dash.cloudflare.com, then press Enter.",
      };
    }
    // An API token that may work in an account without the right to list it.
    account = unlisted;
    if (account === undefined) {
      throw new SetupError("cloudflare_account_unknown", "Cannot list your Cloudflare accounts.", `name yours: \`npx lunafold ${opts.command} --account-id <id>\``);
    }
  } else if (wanted !== undefined) {
    account = accounts.find((a) => a.id === wanted);
    if (account === undefined) {
      throw new SetupError(
        "cloudflare_account_unknown",
        `This sign-in cannot open the Cloudflare account ${wanted}.`,
        "sign in with a login that can, or leave --account-id out.",
      );
    }
  } else {
    account = accounts.find((a) => a.id === kept?.accountId);
    if (account === undefined && kept !== undefined && (hasHub(state) || midway)) {
      if (byToken) {
        throw new SetupError(
          "cloudflare_account_changed",
          inAnotherAccount(kept.accountName),
          "set a CLOUDFLARE_API_TOKEN that can open it, or unset it: setup then signs in in your browser.",
          { why: "this one cannot open it." },
        );
      }
      return {
        code: "cloudflare_account_changed",
        what: inAnotherAccount(kept.accountName),
        why: "this sign-in cannot open it.",
        fix: "press Enter to sign in again, with the login that can.",
      };
    }
    const made = kept?.addressName !== undefined || state.bucket?.privateCheckedAt !== undefined || state.router?.recovering === true || hasHub(state);
    guessed = accounts.length > 1 && (account === undefined || !made);
    const named = `${who.email ?? ""}'s Account`.toLowerCase();
    own = accounts.find((a) => a.name.toLowerCase() === named);
    account ??= own ?? accounts[0];
  }

  const { id, name } = need(account, "Cloudflare account");
  if (kept !== undefined && kept.accountId !== id) {
    // What the record holds of the account before does not lie in this one.
    delete kept.addressName;
    delete state.bucket;
    delete state.router;
  }
  state.cloudflare = {
    ...kept,
    plan: opts.plan ?? kept?.plan ?? "free",
    accountId: id,
    accountName: name,
  };
  await persist(ctx);
  delete session.cloudflareGuess;
  if (guessed) session.cloudflareGuess = { others: accounts.filter((a) => a.id !== id), own: own?.id === id };
  // It says next which hub it found.
  if (opts.command === "join") return null;
  const signedIn = byToken ? "Signed in with CLOUDFLARE_API_TOKEN" : "Signed in";
  if (!guessed) io.out.success(`${signedIn}: ${name}.`);
  // The hub says which account it is, not this rule (steps/router-host.ts).
  else if (opts.recover) io.out.success(`${signedIn}.`);
  else io.out.success(`${signedIn}. Your hub goes into ${name}, one of ${accounts.length}. For another, run \`npx lunafold init --account-id <id>\`.`);
  return null;
}

const tokenRefused = (): SetupError =>
  new SetupError(
    "cloudflare_auth_failed",
    "Cloudflare did not accept CLOUDFLARE_API_TOKEN.",
    "set one that works, or unset it: setup then signs in in your browser.",
  );

/**
 * The account this run works in, with a sign-in for it: setup's own, or the person's CLOUDFLARE_API_TOKEN. Cloudflare's tool
 * loads in `behind`, and every other call of it comes after this one, so nothing else has to wait for it.
 */
export async function cloudflareSignIn(ctx: Ctx, behind: Background): Promise<void> {
  const { io, opts, session, state } = ctx;
  if (hasHub(state) && opts.accountId !== undefined && opts.accountId !== state.cloudflare?.accountId) {
    throw new SetupError("cloudflare_account_changed", inAnotherAccount(need(state.cloudflare, "Cloudflare account").accountName), "leave --account-id out.");
  }
  const load = loadTool(behind);
  const tool = (): Promise<void> => toolLoaded(ctx, load);
  const token = io.sys.env.CLOUDFLARE_API_TOKEN;
  if (!token) return signIn(ctx, false, tool);
  await tool();
  session.cloudflareApiToken = token;
  session.cloudflareToken = token;
  const who = await wranglerFor(ctx).whoami();
  if (!who.loggedIn) throw tokenRefused();
  await takeAccount(ctx, who, false);
}

// ---- calls to the account -----------------------------------------------------------------------------------------

/** Setup's own calls, with the login of now. */
export const cloudflareFor = (ctx: Ctx): CloudflareApi => ctx.io.cloudflare(need(ctx.session.cloudflareToken, "Cloudflare token"));

/** What helps when Cloudflare refused a call, done: true when the call is worth another try. */
async function mended(ctx: Ctx, e: unknown, first: boolean): Promise<boolean> {
  const { io, session } = ctx;
  const byApi = e instanceof ApiError && e.service === "cloudflare";
  const byWrangler = e instanceof SetupError && e.code === "wrangler_failed";
  if (!byApi && !byWrangler) return false;
  const said = e instanceof SetupError ? (e.why ?? "") : e.message;
  if (/email_verification_required|verify your account's email/.test(said)) {
    await untilEnter(ctx, {
      code: "cloudflare_email_unconfirmed",
      what: "Cloudflare wants you to confirm your email first.",
      fix: "open the email from Cloudflare, click its link, then press Enter.",
    });
    return true;
  }
  const code = byApi ? e.code : codeIn(said);
  const ranOut = byApi && e.status === 401;
  // 403 with the code of a storage that is off is an answer, no refusal.
  if (!ranOut && code !== CF.unauthorized && !(byApi && e.status === 403 && code !== CF.r2NotEntitled)) return false;
  if (session.cloudflareApiToken !== undefined) {
    if (ranOut) throw tokenRefused();
    return false;
  }
  if (first && byApi) {
    // wrangler renews a login that ran out when it is asked for it.
    const before = session.cloudflareToken;
    const now = await wranglerFor(ctx)
      .authToken()
      .catch(() => before);
    session.cloudflareToken = now;
    if (ranOut || now !== before) return true;
  }
  const missing = leftOut(ctx);
  if (missing.length > 0) {
    io.out.program("Cloudflare", `permissions that were left out: ${missing.join(", ")}`);
    await untilEnter(ctx, PERMISSION_LEFT_OUT);
  } else if (!ranOut) return false;
  await signIn(ctx, true);
  return true;
}

/** Runs `run`, which works in the account, and again when what Cloudflare refused could be helped. `words`: the wait. */
export async function guarded<T>(ctx: Ctx, run: () => Promise<T>, words?: string): Promise<T> {
  for (let first = true; ; first = false) {
    // A new wait each time: what the person had to do meanwhile stands above it.
    const wait = words === undefined ? undefined : ctx.io.out.wait(words);
    try {
      return await run();
    } catch (e) {
      wait?.clear();
      if (!(await mended(ctx, e, first))) throw e;
    } finally {
      wait?.clear();
    }
  }
}

/** One call to the account, with its retries. */
export const ask = <T>(ctx: Ctx, call: (cf: CloudflareApi) => Promise<T>): Promise<T> =>
  guarded(ctx, () => withRetry(ctx.io.clock, () => call(cloudflareFor(ctx))));

/** The lines that delete a Worker, after the sentence on what Cloudflare does then. The hub's name stands on a line that no window breaks. */
export function deletes({ io }: Pick<Ctx, "io">, accountId: string | undefined, name: string): string[] {
  const command = `npx wrangler delete --name ${name}`;
  return [
    "Cloudflare asks you to sign in again for it. It may warn of containers: Lunafold made none.",
    // No shell of Windows sets a variable in front of a command. wrangler asks there which account it is.
    ...(platformOf(io).os === "windows" ? [`  ${command}`] : [`  CLOUDFLARE_ACCOUNT_ID=${accountId} \\`, `    ${command}`]),
  ];
}
