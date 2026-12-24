// The code for the phone (auth.md §3): a link that works once, as a code to scan. Whoever makes the passkey with it owns the
// hub, so the last line says who that was.
import { type Ctx, persist } from "../context.ts";
import { DEFAULTS, type Passkey, type PasskeyNote } from "../contract.ts";
import type { RouterClient } from "../io/types.ts";
import { isRetryable, withRetry } from "../lib/retry.ts";
import { fmtTime, need, routerFor } from "../steps/common.ts";
import { oneLine } from "../ui/look.ts";
import { whatExists } from "./exists.ts";

const OVER = {
  scan: "Scan this with your camera, then use your face, fingerprint or screen lock.",
  open: "Open this link on your phone, then use your face, fingerprint or screen lock:",
};
const WAITING = "Waiting for your phone";
/** In the line under the code, which is always in the window. */
const NO_PHONE = `${WAITING}. No\u00a0phone\u00a0here?\u00a0Press\u00a0Enter.`;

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

async function connected(ctx: Ctx, passkey: PasskeyNote, when: string, openedHere = false): Promise<"connected"> {
  const { io, session, state } = ctx;
  /** An earlier run has shown it. */
  const known = state.done.passkey !== undefined;
  state.done.passkey = io.clock.now();
  await persist(ctx);
  // Its name comes from the page, and whoever had the code first chose it: one short line of it, and no command.
  const name = [...oneLine(passkey.name)].slice(0, DEFAULTS.deviceNameMaxChars).join("");
  const phone = /phone/i.test(name);
  if (openedHere && !phone) session.connectedHere = true;
  io.out.success(`${phone ? "Your phone is connected" : "Connected"}: ${name}, ${when}.`);
  if (!known) io.out.info("Not you? Run `npx lunafold --recover`");
  return "connected";
}

/**
 * Shows a code for the phone, waits until it is used, and shows a new one when its time is over, `setupCodesMax` in all.
 * Enter opens the link on this computer. `nobody`: none was used (`nobodyScanned` ends such a run). `known`: the newest
 * passkey that the hub names, for a run that holds no admin token.
 */
export async function connectPhone(ctx: Ctx, known: PasskeyNote | null = null): Promise<"connected" | "nobody"> {
  const { io, session } = ctx;
  if (session.adminToken === undefined && known !== null) return connected(ctx, known, `since ${fmtTime(known.createdAt)}`);
  if (ctx.dryRun) {
    io.out.info("[dry run] would show a code for your phone, and wait until it is used");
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
  io.out.step("Your phone", { n: 2, of: 2 });
  let code = await mint();
  const { here } = io.browser;
  const words = here ? NO_PHONE : WAITING;
  const wait = io.out.code(code.url, words, OVER);
  let openedHere = false;
  const openHere = async () => {
    const { url } = code;
    const opened = await io.browser.openSecret(url).catch(() => false);
    openedHere ||= opened;
    // Another code came meanwhile: the words are its own again.
    if (url !== code.url) return;
    if (opened) wait.say("Opened here: use your fingerprint or this computer's password.");
    else wait.bare();
  };
  const deaf = io.keys.listen((key) => {
    if (key !== "enter" || !here) return false;
    void openHere();
  });
  try {
    for (let n = 1; ; n++) {
      const passkey = await newPasskey(ctx, client, admin, code.until);
      if (passkey !== null) {
        wait.clear();
        return await connected(ctx, passkey, "just now", openedHere);
      }
      if (n === DEFAULTS.setupCodesMax) return "nobody";
      code = await mint();
      io.out.info("That code ran out. Here is a new one.");
      wait.renew(code.url);
      wait.say(words);
    }
  } finally {
    deaf();
    wait.clear();
  }
}

/** The end of a run that made all but had no phone: the command ends with status 1. */
export function nobodyScanned(ctx: Ctx): void {
  const { out } = ctx.io;
  out.finish(false, "nobody scanned the code.");
  out.info("Run the same command again with your phone at hand.");
  out.info(whatExists(ctx, "stop"));
}
