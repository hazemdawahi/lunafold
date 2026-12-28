// The step "Your dashboard" (auth.md §3, D-1089): a link that works once, in this computer's browser or as a code for a
// phone. Whoever makes the passkey with it owns the hub, so the last line says who that was.
import { type Ctx, persist } from "../context.ts";
import { DEFAULTS, type Passkey, type PasskeyNote } from "../contract.ts";
import type { RouterClient, Wait } from "../io/types.ts";
import { platformOf } from "../platform/index.ts";
import { isRetryable, withRetry } from "../lib/retry.ts";
import { fmtTime, need, PAGE_CLOSED, routerFor } from "../steps/common.ts";
import { oneLine } from "../ui/look.ts";
import { whatExists } from "./exists.ts";

/** Few computers with Linux have a reader or a lock that a browser takes. */
const onLinux = (ctx: Ctx): boolean => platformOf(ctx.io).os === "linux";
/** What each wait offers is held together: it stays also where the window has no room for the first sentence. */
const IN_BROWSER = "Waiting for you in the browser. Use\u00a0your\u00a0phone?\u00a0Press\u00a0Enter";
const PAGE_WAS_OPENED = `Waiting for you to confirm. ${PAGE_CLOSED}`;
const LINK_ALONE = "Waiting for you to confirm. No\u00a0phone?\u00a0Open\u00a0the\u00a0link\u00a0above";

/** The passkey made with a code, or null when its time is over. The hub makes no code once there is one. */
async function newPasskey({ io: { clock } }: Ctx, client: RouterClient, admin: string, until: number): Promise<Passkey | null> {
  for (;;) {
    // Asked once more after its end: it may have been used in its last second.
    const last = clock.now() >= until;
    await clock.sleep(DEFAULTS.cliPollIntervalMs);
    try {
      const [made] = await client.listPasskeys(admin);
      if (made !== undefined) return made;
    } catch (e) {
      // A network that is away for a moment ends no wait.
      if (!isRetryable(e)) throw e;
    }
    if (last) return null;
  }
}

async function connected(ctx: Ctx, passkey: PasskeyNote, when: string): Promise<"connected"> {
  const { io, state } = ctx;
  /** An earlier run has shown it. */
  const known = state.done.passkey !== undefined;
  state.done.passkey = io.clock.now();
  await persist(ctx);
  // Its name comes from the page, and whoever had the link first chose it: one short line of it, and no command.
  const name = [...oneLine(passkey.name)].slice(0, DEFAULTS.deviceNameMaxChars).join("");
  io.out.success(`${/phone/i.test(name) ? "Your phone is connected" : "Connected"}: ${name}, ${when}.`);
  if (!known) io.out.info("Not you? Run `npx lunafold --recover`");
  return "connected";
}

/**
 * Opens the link in this computer's browser, once, and waits until it is used. Enter shows it, as text and as a code for a
 * phone, and from then on opens its page again; a run where no browser is or opens shows it at once. The page in the browser
 * stays good beside it. A link whose time is over gets a new one, which is only shown, `setupCodesMax` in all. `nobody`: none
 * was used (`nobodyConfirmed` ends such a run). `known`: the newest passkey that the hub names, for a run that holds no
 * admin token.
 */
export async function connectPhone(ctx: Ctx, known: PasskeyNote | null = null): Promise<"connected" | "nobody"> {
  const { io, session } = ctx;
  if (session.adminToken === undefined && known !== null) return connected(ctx, known, `since ${fmtTime(known.createdAt)}`);
  if (ctx.dryRun) {
    io.out.info("[dry run] would open your dashboard in the browser, and wait until you confirm there");
    return "connected";
  }
  const admin = need(session.adminToken, "admin token");
  const client = routerFor(ctx);

  const mint = async () => {
    // This computer's clock counts, whatever the hub's says.
    const until = io.clock.now() + DEFAULTS.setupCodeTtlMs;
    const { url } = await withRetry(io.clock, () => client.createSetupCode(admin));
    return { url, until };
  };
  io.out.step("Your dashboard", { n: 2, of: 2 });
  let code = await mint();
  let wait: Wait | undefined;
  /** This computer's browser takes the link, as far as anybody knows. */
  let opens = io.browser.here;
  let shown = false;
  let over = false;
  // Nobody can press Enter where no terminal is.
  const waiting = () => (opens && io.prompt.interactive ? PAGE_WAS_OPENED : LINK_ALONE);
  const show = () => {
    shown = true;
    wait?.clear();
    // As lines that stay, and first: in a usual window the code takes every row but the last one.
    io.out.info(`Open this link on any device. Then confirm with your fingerprint, face or screen lock.\n${code.url}`);
    wait = io.out.code(code.url, waiting(), { scan: "Or scan this with your phone:" });
  };
  // Not waited for: a browser that takes long to start holds up no key.
  const open = () =>
    void io.browser
      .openSecret(code.url)
      .catch(() => false)
      .then((opened) => {
        // Two that were slow say it once.
        if (opened || over || !opens) return;
        opens = false;
        io.out.info("No browser opened here.");
        if (shown) wait?.say(waiting());
        else show();
      });
  const deaf = io.keys.listen((key) => {
    if (key !== "enter" || (shown && !opens)) return false;
    if (shown) open();
    else show();
  });
  try {
    if (opens) {
      const how = onLinux(ctx) ? "a phone, a security key or a password manager" : "your fingerprint, face, screen lock or security key";
      io.out.info(`It opens in your browser now. Confirm there with ${how}.`);
      if (io.prompt.interactive) wait = io.out.wait(IN_BROWSER);
      open();
    }
    if (wait === undefined) show();
    for (let n = 1; ; n++) {
      const passkey = await newPasskey(ctx, client, admin, code.until);
      if (passkey !== null) {
        wait?.clear();
        return await connected(ctx, passkey, "just now");
      }
      if (n === DEFAULTS.setupCodesMax) return "nobody";
      code = await mint();
      io.out.info("That link ran out. Here is a new one.");
      show();
    }
  } finally {
    over = true;
    deaf();
    wait?.clear();
  }
}

/** The end of a run that made all but a passkey: the command ends with status 1. */
export function nobodyConfirmed(ctx: Ctx): void {
  const { out } = ctx.io;
  out.finish(false, "nobody confirmed in the browser.");
  if (onLinux(ctx)) out.info("A phone, a security key or a password manager can confirm. Run the same command again when you have one.");
  else out.info("Run the same command again. It goes on from here.");
  out.info(whatExists(ctx, "stop"));
}
