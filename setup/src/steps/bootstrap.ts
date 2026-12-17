// `POST /v1/bootstrap` (auth.md §6, files-api.md §15) and recovery: `--recover`, a takeover answer of "no", a router
// that was bootstrapped before, or a re-run that lost the one-time tokens of an interrupted run.
import { type Ctx, persist } from "../context.ts";
import type { BootstrapResponse, Passkey } from "../contract.ts";
import { ApiError, SetupError } from "../errors.ts";
import { isRetryable, withRetry } from "../lib/retry.ts";
import { newBootstrapToken } from "../lib/tokens.ts";
import { fmtTime, laptopInfo, need, routerFor, wranglerFor } from "./common.ts";

/** The Worker may answer with the previous secret for a moment after it changed. */
const retryBootstrap = (e: unknown) => isRetryable(e) || (e instanceof ApiError && e.service === "router" && e.code === "code_invalid");

function applyBootstrap(ctx: Ctx, res: BootstrapResponse): void {
  const { session, state, io } = ctx;
  session.adminToken = res.admin.token;
  session.laptopToken = res.laptop.token;
  delete session.machineToken;
  delete session.enrollment;
  let machineDeviceId: string | null = null;
  if (res.machine !== null && "token" in res.machine) {
    session.machineToken = res.machine.token;
    machineDeviceId = res.machine.device.deviceId;
  } else if (res.machine !== null && "enrollmentCode" in res.machine) {
    session.enrollment = { code: res.machine.enrollmentCode, expiresAt: res.machine.expiresAt };
  }
  state.bootstrap = {
    deploymentId: res.deploymentId,
    laptopDeviceId: res.laptop.device.deviceId,
    machineDeviceId,
    spaceId: res.space.spaceId,
    spaceName: res.space.name,
    at: io.clock.now(),
  };
  // Every step that used the old tokens runs again.
  delete state.done.keychain;
  delete state.done.machineSecrets;
  delete state.done.launchd;
  delete state.passkeyLinkShownAt;
}

/** What an interrupted earlier run left undone that needs the one-time tokens of bootstrap. */
export function pendingAfterBootstrap(ctx: Ctx): "tokens" | "passkey" | null {
  const { state } = ctx;
  if (state.bootstrap === undefined || ctx.session.adminToken !== undefined) return null;
  const machinePending = state.machine?.provider !== "none" && state.done.machineSecrets === undefined;
  if (state.done.keychain === undefined || machinePending) return "tokens";
  if (state.done.passkey !== undefined) return null;
  // Only a link that was shown can have been used; without one, a new link needs an admin token (recovery).
  return state.passkeyLinkShownAt !== undefined ? "passkey" : "tokens";
}

export async function bootstrapOrRecover(ctx: Ctx): Promise<void> {
  const { io, state, opts } = ctx;
  if (opts.recover) return recoverDeployment(ctx);
  if (state.bootstrap !== undefined) {
    const pending = pendingAfterBootstrap(ctx);
    if (pending === null) return;
    if (pending === "passkey") {
      const done = await io.prompt.confirm("Did you register a passkey with the setup link of the earlier run?", true);
      if (done) {
        state.done.passkey = io.clock.now();
        await persist(ctx);
        return;
      }
    }
    io.out.warn("An earlier setup run stopped after the router was initialized; its one-time tokens are gone.");
    const ok = await io.prompt.confirm(
      "Continue with recovery? It issues new tokens and revokes the old ones (devices, web sessions, app passwords).",
      true,
    );
    if (!ok) throw new SetupError("aborted", "Stopped.", "Re-run setup and accept recovery to finish.");
    return recoverDeployment(ctx);
  }
  const token = need(ctx.session.bootstrapToken, "bootstrap token");
  const folder = need(state.folder, "folder");
  const machine = need(state.machine, "machine choice");
  let res: BootstrapResponse;
  try {
    res = await withRetry(
      io.clock,
      () =>
        routerFor(ctx).bootstrap(token.token, {
          laptop: laptopInfo(ctx),
          space: { name: folder.name, caseInsensitive: folder.caseInsensitive },
          machine: { provider: machine.provider, name: machine.name },
        }),
      { retryIf: retryBootstrap },
    );
  } catch (e) {
    if (e instanceof ApiError && e.code === "already_bootstrapped") {
      io.out.warn("This router was set up before (from another Mac, or before this Mac's setup state was lost).");
      if (await io.prompt.confirm("Take it over with this Mac now (recovery)?", false)) {
        opts.recover = true;
        return recoverDeployment(ctx);
      }
      throw new SetupError("already_bootstrapped", "The router is already set up.", "Run `npx lunafold@<version> init --recover` to take it over.");
    }
    throw e;
  }
  delete ctx.session.bootstrapToken;
  applyBootstrap(ctx, res);
  await persist(ctx);
  ctx.io.out.success(`Router initialized: deployment ${res.deploymentId}, space "${res.space.name}".`);
}

/** auth.md §6: new bootstrap secret, `POST /v1/bootstrap {recover: true}`, re-enroll the machine, review passkeys. */
export async function recoverDeployment(ctx: Ctx): Promise<void> {
  const { io, state, session } = ctx;
  const router = need(state.router, "router host");
  const accountId = need(state.cloudflare, "Cloudflare account").accountId;
  const token = newBootstrapToken(io.random.bytes);
  const secrets: Record<string, string> = { LUNAFOLD_BOOTSTRAP_SHA256: token.sha256 };
  const newFlyToken = session.flyDeployToken !== undefined;
  if (session.flyDeployToken !== undefined) secrets.FLY_API_TOKEN = session.flyDeployToken.token;
  await wranglerFor(ctx).putSecrets({ workerName: router.workerName, accountId, secrets });
  if (session.flyDeployToken !== undefined) {
    router.flyTokenSetAt = io.clock.now();
    need(state.fly, "Fly state").deployTokenExpiresAt = session.flyDeployToken.expiresAt;
    delete session.flyDeployToken;
  }
  const client = routerFor(ctx);
  const res = await withRetry(io.clock, () => client.bootstrap(token.token, { laptop: laptopInfo(ctx), recover: true }), {
    retryIf: retryBootstrap,
  });
  applyBootstrap(ctx, res);
  delete state.done.passkey;
  await persist(ctx);
  io.out.success("Recovery done: every earlier device token, web session and app password is revoked.");

  const admin = need(session.adminToken, "admin token");
  const machine = need(state.machine, "machine choice");
  if (machine.provider === "fly") {
    // The machine device outlives recovery without a token: rotate it; `POST /v1/devices` answers 409 while it exists.
    const devices = await withRetry(io.clock, () => client.listDevices(admin));
    const existing = devices.find((d) => d.kind === "machine" && d.revokedAt === null);
    if (existing !== undefined) {
      session.machineToken = await withRetry(io.clock, () => client.rotateDeviceToken(admin, existing.deviceId));
      need(state.bootstrap, "bootstrap").machineDeviceId = existing.deviceId;
    } else {
      const dev = await withRetry(io.clock, () => client.createDevice(admin, { kind: "machine", name: machine.name }));
      session.machineToken = dev.token;
      need(state.bootstrap, "bootstrap").machineDeviceId = dev.device.deviceId;
    }
  } else if (machine.provider === "own") {
    const code = await withRetry(io.clock, () => client.createEnrollmentCode(admin, { kind: "machine", name: machine.name }));
    session.enrollment = { code: code.code, expiresAt: code.expiresAt };
  }
  await persist(ctx);
  await reviewPasskeys(ctx);
  if (machine.provider === "fly") {
    // DECISIONS open question 11: revoking an organization token may revoke the deploy tokens made from it.
    io.out.info(
      [
        newFlyToken ? "The router got a new Fly deploy token." : "The router keeps its Fly deploy token.",
        "To revoke Fly tokens you no longer trust: `fly tokens list`, then `fly tokens revoke <id>`. Keep the app's newest",
        "deploy token and the organization token it was made from (setup's is named lunafold-setup): whether revoking an",
        "organization token also revokes the deploy tokens made from it is not documented.",
      ].join("\n"),
    );
  }
}

/** auth.md §6: every passkey the owner does not re-confirm is deleted. */
async function reviewPasskeys(ctx: Ctx): Promise<void> {
  const { io, session } = ctx;
  const admin = need(session.adminToken, "admin token");
  const client = routerFor(ctx);
  const passkeys = await withRetry(io.clock, () => client.listPasskeys(admin));
  if (passkeys.length === 0) return;
  io.out.info("Passkeys of this deployment: keep only the ones you recognize.");
  const remove: Passkey[] = [];
  for (const p of passkeys) {
    const used = p.lastUsedAt === null ? "never used" : `last used ${fmtTime(p.lastUsedAt)}`;
    if (!(await io.prompt.confirm(`Keep passkey "${p.name}" (created ${fmtTime(p.createdAt)}, ${used})?`, false))) remove.push(p);
  }
  const blocked: Passkey[] = [];
  for (const [i, p] of remove.entries()) {
    const last = i === remove.length - 1 && remove.length === passkeys.length;
    try {
      await withRetry(io.clock, () => client.deletePasskey(admin, p.passkeyId, last));
      io.out.success(`Deleted passkey "${p.name}".`);
    } catch (e) {
      if (!(e instanceof ApiError && (e.status === 401 || e.status === 403))) throw e;
      blocked.push(p);
    }
  }
  session.untrustedPasskeys = blocked.map((p) => p.passkeyId);
  if (blocked.length > 0) {
    io.out.warn(
      [
        "The router did not let setup delete these passkeys:",
        ...blocked.map((p) => `  "${p.name}" (created ${fmtTime(p.createdAt)})`),
        "Delete them on the web page (Settings → Passkeys) after signing in with a passkey you trust.",
      ].join("\n"),
    );
  }
}
