// `POST /v1/bootstrap` (auth.md §6, files-api.md §15) and recovery: `--recover`, or without a word when the one-time
// tokens of a first setup that was cut are gone.
import { type Ctx, persist } from "../context.ts";
import { type BootstrapResponse, DEFAULTS, type PasskeyNote } from "../contract.ts";
import { ApiError, SetupError } from "../errors.ts";
import { backoffMs, isRetryable, withRetry } from "../lib/retry.ts";
import { newBootstrapToken } from "../lib/tokens.ts";
import { platformOf } from "../platform/index.ts";
import { hubHere, hubRefuses } from "./again.ts";
import { laptopInfo, need, routerFor, wranglerFor } from "./common.ts";
import { serverRemoved } from "./own-machine.ts";

const refused = (e: unknown, code: string): e is ApiError => e instanceof ApiError && e.service === "router" && e.code === code;
/** The Worker may answer with the previous secret for a moment after it changed. */
const retryBootstrap = (e: unknown) => isRetryable(e) || refused(e, "code_invalid");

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
}

/** A server that was typed (`--machine own`) or is from before still waits for its install, which takes an admin token. */
export const serverPending = ({ state }: Ctx): boolean =>
  state.bootstrap !== undefined && state.machine !== undefined && state.machine.provider !== "none" && state.done.machineSecrets === undefined;

/**
 * Gives this run what it needs of the hub: its first tokens, or new ones where those of a run that was cut are gone and
 * nobody has a passkey (D-644). Where somebody has one, the answer is the newest: this run then holds no admin token.
 */
export async function bootstrapOrRecover(ctx: Ctx): Promise<PasskeyNote | null> {
  const { io, state, session, opts } = ctx;
  if (opts.recover) return recoverDeployment(ctx, "delete");
  if (state.bootstrap === undefined) return firstTokens(ctx);
  if (session.adminToken !== undefined) return null;
  const newest = (await newestPasskey(ctx)) ?? (await recoverDeployment(ctx, "none"));
  if (newest === null || !serverPending(ctx)) return newest;
  const all = "An earlier run stopped before your server was installed. To go on, every phone, browser and other device has to be connected again. Go on?";
  if (!(await io.prompt.confirm(all, true))) throw new SetupError("aborted", "Your server is not installed.", "run the same command again.");
  return recoverDeployment(ctx, "delete");
}

/** null: nobody has a passkey, so all that a recovery ends was made by the run that was cut. */
async function newestPasskey(ctx: Ctx): Promise<PasskeyNote | null> {
  const { io, state } = ctx;
  // No code is shown before this computer's token is stored.
  if (state.done.passkey === undefined && (state.done.keychain === undefined || ctx.dryRun)) return null;
  const until = io.clock.now() + DEFAULTS.setupRouterHealthWaitMs;
  for (let n = 1; ; n++) {
    // It stops the run when the hub does not know this computer, or when a passkey of the record is gone.
    const { status } = await hubHere(ctx);
    if (status?.passkeys !== undefined) return status.passkeys.newest;
    // The version that was there before may answer for a moment.
    if (io.clock.now() >= until) throw new SetupError("router_unreachable", `Your hub does not answer ${platformOf(io).thisComputer}.`, "run the same command again.");
    await io.clock.sleep(backoffMs(n));
  }
}

async function firstTokens(ctx: Ctx): Promise<PasskeyNote | null> {
  const { io, session, state } = ctx;
  const token = need(session.bootstrapToken, "bootstrap token");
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
    // This computer made the hub, but the answer with the tokens got lost.
    if (refused(e, "already_bootstrapped")) return recoverDeployment(ctx, "none");
    throw e;
  }
  delete session.bootstrapToken;
  applyBootstrap(ctx, res);
  await persist(ctx);
  return null;
}

/** A new one-time secret in the hub, with Fly's new token where this run has one. */
async function newSecret(ctx: Ctx): Promise<ReturnType<typeof newBootstrapToken>> {
  const { io, state, session } = ctx;
  const router = need(state.router, "router host");
  const token = newBootstrapToken(io.random.bytes);
  const secrets: Record<string, string> = { LUNAFOLD_BOOTSTRAP_SHA256: token.sha256 };
  if (session.flyDeployToken !== undefined) secrets.FLY_API_TOKEN = session.flyDeployToken.token;
  const { accountId } = need(state.cloudflare, "Cloudflare account");
  // As often as an upload: Cloudflare may refuse one that comes right after it.
  await withRetry(io.clock, () => wranglerFor(ctx).putSecrets({ workerName: router.workerName, accountId, secrets }), {
    attempts: DEFAULTS.setupUploadAttempts,
    retryIf: (e) => isRetryable(e) || (e instanceof SetupError && e.code === "wrangler_failed"),
  });
  if (session.flyDeployToken !== undefined) {
    router.flyTokenSetAt = io.clock.now();
    need(state.fly, "Fly state").deployTokenExpiresAt = session.flyDeployToken.expiresAt;
    delete session.flyDeployToken;
  }
  return token;
}

/**
 * auth.md §6: a new bootstrap secret, `POST /v1/bootstrap {recover: true}`, and a new code for the server. `delete`
 * (`--recover`): every passkey goes with it. `none`, without a word: only while nobody has one. Where somebody has, this
 * run goes on with that passkey if the hub still answers this computer's key, and stops if it does not (D-644).
 */
export async function recoverDeployment(ctx: Ctx, passkeys: "none" | "delete"): Promise<PasskeyNote | null> {
  const { io, state, session } = ctx;
  const client = routerFor(ctx);
  const newFlyToken = session.flyDeployToken !== undefined;
  let token = await newSecret(ctx);
  const recover = async (): Promise<BootstrapResponse> => {
    // The call ends this computer's key, also when its answer gets lost.
    delete state.done.keychain;
    delete state.done.passkey;
    await persist(ctx);
    return withRetry(io.clock, () => client.bootstrap(token.token, { laptop: laptopInfo(ctx), recover: true, passkeys }), { retryIf: retryBootstrap });
  };
  let res: BootstrapResponse;
  try {
    res = await recover().catch(async (e: unknown) => {
      if (!refused(e, "code_invalid")) throw e;
      // A secret works once: the answer to this one got lost.
      token = await newSecret(ctx);
      return recover();
    });
  } catch (e) {
    const its = refused(e, "invalid_state") ? e.details.state : undefined;
    if (its === "passkey_exists") {
      // This computer never had a key of a hub that never answered it.
      if (state.bootstrap === undefined) throw hubRefuses(ctx, false);
      state.done.keychain = io.clock.now();
      return newestPasskey(ctx);
    }
    if (its !== "not_bootstrapped") throw e;
    // A run that was cut has uploaded this hub, and nobody has set it up.
    session.bootstrapToken = token;
    return firstTokens(ctx);
  }
  applyBootstrap(ctx, res);
  delete need(state.router, "router host").recovering;
  // The hub that was taken back keeps its workspace's name, whatever this computer's folder is called.
  if (passkeys === "delete" && state.folder !== undefined) state.folder.name = res.space.name;
  await persist(ctx);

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
    const devices = ctx.dryRun ? null : await withRetry(io.clock, () => client.listDevices(admin));
    if (devices !== null && serverRemoved(ctx, devices)) {
      const now = devices.find((d) => d.kind === "machine" && d.revokedAt === null);
      if (now !== undefined) io.out.info(`To use ${now.name} again, remove it on your dashboard, then add it: \`npx lunafold add user@server\`.`);
    } else {
      const code = await withRetry(io.clock, () => client.createEnrollmentCode(admin, { kind: "machine", name: machine.name }));
      session.enrollment = { code: code.code, expiresAt: code.expiresAt };
    }
  }
  await persist(ctx);
  if (passkeys === "delete" && machine.provider === "fly") {
    // DECISIONS open question 11: revoking an organization token may revoke the deploy tokens made from it.
    io.out.info(
      [
        newFlyToken ? "Your hub got a new Fly deploy token." : "Your hub keeps its Fly deploy token.",
        "To revoke Fly tokens you no longer trust: `fly tokens list`, then `fly tokens revoke <id>`. Keep the app's newest",
        "deploy token and the organization token it was made from (setup's is named lunafold-setup): whether revoking an",
        "organization token also revokes the deploy tokens made from it is not documented.",
      ].join("\n"),
    );
  }
  return null;
}
