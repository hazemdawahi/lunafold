// Step 5/6: passkey registration link + QR (auth.md §3), the takeover check "Is this you?" (SEC-16), and step 7, the
// optional app password (auth.md §7, webdav.md §11).
import { SUGGESTED_WEBDAV_APPS, WEBDAV_USERNAME } from "../constants.ts";
import { DEFAULTS, type Passkey } from "../contract.ts";
import { type Ctx, persist, routerUrl } from "../context.ts";
import { SetupError } from "../errors.ts";
import { validateDisplayName } from "../lib/names.ts";
import { renderQr } from "../lib/qr.ts";
import { withRetry } from "../lib/retry.ts";
import { fmtTime, need, routerFor } from "./common.ts";

/** Waits for a passkey that was not in `known`; null when the setup code expired first. */
async function waitForNewPasskey(ctx: Ctx, admin: string, known: Set<string>, expiresAt: number): Promise<Passkey | null> {
  const { io } = ctx;
  const client = routerFor(ctx);
  while (io.clock.now() < expiresAt) {
    await io.clock.sleep(DEFAULTS.cliPollIntervalMs);
    const list = await withRetry(io.clock, () => client.listPasskeys(admin));
    const fresh = list.filter((p) => !known.has(p.passkeyId)).sort((a, b) => a.createdAt - b.createdAt);
    if (fresh[0] !== undefined) return fresh[0];
  }
  return null;
}

/**
 * Registers the owner's passkey. `onTakeover` runs recovery and the steps after it when the owner answers "no" to
 * "Is this you?"; registration then starts over with the new admin token.
 */
export async function passkey(ctx: Ctx, onTakeover: () => Promise<void>): Promise<void> {
  const { io, state, session } = ctx;
  if (state.done.passkey !== undefined) return;
  for (;;) {
    const admin = need(session.adminToken, "admin token");
    const client = routerFor(ctx);
    const before = await withRetry(io.clock, () => client.listPasskeys(admin));
    if (before.length > 0) {
      const untrusted = before.filter((p) => session.untrustedPasskeys?.includes(p.passkeyId));
      if (untrusted.length > 0) {
        // The router keeps passkeys the owner rejected, and mints no setup code while any passkey exists.
        throw new SetupError(
          "passkey_not_deleted",
          `The router kept ${untrusted.length} passkey(s) you did not confirm, so setup cannot register a new one.`,
          "Delete them on the web page (Settings → Passkeys) from a session you trust, then re-run setup.",
        );
      }
      // Recovery kept a passkey the owner trusts: nothing to register.
      state.done.passkey = io.clock.now();
      await persist(ctx);
      return;
    }
    const code = await withRetry(io.clock, () => client.createSetupCode(admin));
    io.out.step("Passkey");
    io.out.info("Scan the code with your phone, or open the link, and create a passkey (Face ID / Touch ID):");
    io.out.block(renderQr(code.url));
    io.out.info(`${code.url}\nThe link works once, until ${fmtTime(code.expiresAt)}. Then add the page to your home screen.`);
    state.passkeyLinkShownAt = io.clock.now();
    await persist(ctx);
    if (await io.prompt.confirm("Open the link on this Mac instead?", false)) await io.browser.open(code.url);
    io.out.info("Waiting for the passkey...");
    const p = await waitForNewPasskey(ctx, admin, new Set(before.map((x) => x.passkeyId)), code.expiresAt);
    if (p === null) {
      if (await io.prompt.confirm("The link expired. Make a new one?", true)) continue;
      throw new SetupError("passkey_not_registered", "No passkey was registered.", "Re-run setup to get a new link.");
    }
    const sessions = await withRetry(io.clock, () => client.listWebSessions(admin));
    const first = sessions.filter((s) => s.passkeyId === p.passkeyId).sort((a, b) => a.createdAt - b.createdAt)[0];
    io.out.info(
      [
        "A passkey was registered:",
        `  name:    ${p.name}`,
        `  created: ${fmtTime(p.createdAt)}`,
        `  browser: ${first?.userAgent ?? "unknown"}`,
      ].join("\n"),
    );
    if (await io.prompt.confirm("Is this you?", true)) {
      state.done.passkey = io.clock.now();
      await persist(ctx);
      io.out.success("Passkey registered.");
      return;
    }
    io.out.warn("Someone else used the link. Starting recovery: every token and web session is revoked.");
    await onTakeover();
  }
}

export async function appPassword(ctx: Ctx): Promise<void> {
  const { io, state, session } = ctx;
  if (state.done.appPassword !== undefined) return;
  const admin = session.adminToken;
  if (admin === undefined) return;
  const wanted = await io.prompt.confirm(
    "Create an app password so a file app on your phone can open the folder over WebDAV? (You can also do it later on the web page.)",
    false,
  );
  if (wanted) {
    const name = await io.prompt.text("Name for this app password", { default: "Phone files app", validate: validateDisplayName });
    const res = await withRetry(io.clock, () => routerFor(ctx).createAppPassword(admin, { name, spaces: null }), { attempts: 1 });
    io.out.block(
      [
        "",
        `  WebDAV URL: ${routerUrl(ctx)}/dav/`,
        `  Username:   ${WEBDAV_USERNAME}`,
        `  Password:   ${res.password}`,
        "",
        "  The password is shown only now.",
        `  Apps: iPhone/iPad: ${SUGGESTED_WEBDAV_APPS.ios.join(", ")}; Android: ${SUGGESTED_WEBDAV_APPS.android.join(", ")}.`,
        "",
      ].join("\n"),
    );
  }
  state.done.appPassword = io.clock.now();
  await persist(ctx);
}
