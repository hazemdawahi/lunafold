// The code for the phone (auth.md §3): a link that works once, as a code to scan. Whoever makes the passkey with it owns the
// hub, so the last line says who that was.
import { type Ctx, persist } from "../context.ts";
import { DEFAULTS, type Passkey } from "../contract.ts";
import { SetupError } from "../errors.ts";
import type { RouterClient } from "../io/types.ts";
import { isRetryable, withRetry } from "../lib/retry.ts";
import { fmtTime, need, routerFor } from "../steps/common.ts";

const OVER = {
  scan: "Scan this with your camera, then use your face, fingerprint or screen lock. No phone here? Press Enter.",
  open: "Open this link on your phone, then use your face, fingerprint or screen lock:",
};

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

async function connected(ctx: Ctx, passkey: Passkey, when: string): Promise<"connected"> {
  const { io, state } = ctx;
  state.done.passkey = io.clock.now();
  await persist(ctx);
  // Its name comes from the page: one line of it, and no command.
  const name = passkey.name.replace(/[\s`]+/g, " ").trim();
  io.out.success(`${/phone/i.test(name) ? "Your phone is connected" : "Connected"}: ${name}, ${when}.`);
  io.out.info("Not you? Run `npx lunafold --recover`");
  return "connected";
}

/**
 * Shows a code for the phone, waits until it is used, and shows a new one when its time is over, `setupCodesMax` in all.
 * Enter opens the link on this computer. `nobody`: none was used (`nobodyScanned` ends such a run).
 */
export async function connectPhone(ctx: Ctx): Promise<"connected" | "nobody"> {
  const { io, state, session } = ctx;
  const admin = need(session.adminToken, "admin token");
  const client = routerFor(ctx);
  const there = await withRetry(io.clock, () => client.listPasskeys(admin));
  if (there.some((p) => session.untrustedPasskeys?.includes(p.passkeyId))) {
    throw new SetupError(
      "passkey_not_deleted",
      "Your hub kept a passkey that you did not confirm, and no phone can connect beside it.",
      "delete it in the settings of the web app, on a device you trust, then run the same command again.",
    );
  }
  // From a run before this one, or one that recovery kept.
  if (there[0] !== undefined) return connected(ctx, there[0], `since ${fmtTime(there[0].createdAt)}`);

  const mint = async () => {
    // This computer's clock counts, whatever the hub's says.
    const until = io.clock.now() + DEFAULTS.setupCodeTtlMs;
    const { url } = await withRetry(io.clock, () => client.createSetupCode(admin));
    state.passkeyLinkShownAt = io.clock.now();
    await persist(ctx);
    return { url, until };
  };
  let code = await mint();
  const wait = io.out.code(code.url, "Waiting for your phone", OVER);
  let said = "";
  const openHere = async () => {
    const { url } = code;
    const opened = io.browser.here && (await io.browser.open(url).catch(() => false));
    if (said === url) return;
    said = url;
    io.out.info(opened ? "Opened here: use your fingerprint or this computer's password." : `${OVER.open}\n${url}`);
  };
  const deaf = io.keys.listen((key) => {
    if (key === "enter") void openHere();
  });
  try {
    for (let n = 1; ; n++) {
      const passkey = await newPasskey(ctx, client, admin, code.until);
      if (passkey !== null) {
        wait.clear();
        return await connected(ctx, passkey, "just now");
      }
      if (n === DEFAULTS.setupCodesMax) return "nobody";
      code = await mint();
      io.out.info("That code ran out. Here is a new one.");
      wait.renew(code.url);
    }
  } finally {
    deaf();
    wait.clear();
  }
}

/** The end of a run that made all but had no phone: the command ends with status 1. */
export function nobodyScanned({ io }: Ctx): void {
  io.out.finish(false, "nobody scanned the code.");
  io.out.info("Run the same command again with your phone at hand.");
}
