// Step 3b: Fly resources (machine.md §3.3) through providers/ `FlyProvider`, the only Fly Machines API client: org
// token (memory only), plan, spend alert, region, app, volume, machine, the pinned image (SEC-12), one app-scoped deploy
// token with expiry `flyTokenExpiryHours`; after bootstrap the app secrets.
import { DASHBOARD, FLY_TOKEN_WARN_MS } from "../constants.ts";
import { DEFAULT_SIZE, DEFAULTS, FLY_SIZES, MACHINE_IMAGE, ProviderError, sameImage, type Plan, type SetupMachine } from "../contract.ts";
import { type Ctx, persist, routerUrl } from "../context.ts";
import { SetupError } from "../errors.ts";
import type { SetupFly } from "../io/types.ts";
import { rand6 } from "../lib/names.ts";
import { CREDENTIAL_ENV } from "../lib/remote-script.ts";
import { withRetry } from "../lib/retry.ts";
import { fmtTime, machineImage, need, routerFor } from "./common.ts";

type FlyState = NonNullable<Ctx["state"]["fly"]>;

const isCode = (e: unknown, code: ProviderError["code"]): boolean => e instanceof ProviderError && e.code === code;

/** Failures worth another attempt; capacity, auth and state errors go to the caller at once. */
const transient = (e: unknown): boolean =>
  isCode(e, "provider_unavailable") || isCode(e, "provider_rate_limited") || isCode(e, "machine_lease_conflict");

const flyCall = <T>(ctx: Ctx, fn: () => Promise<T>): Promise<T> => withRetry(ctx.io.clock, fn, { retryIf: transient });

export const volumeSizeGb = (plan: Plan): number =>
  plan === "free" ? Math.min(DEFAULTS.flyVolumeSizeGb, DEFAULTS.flyFreeVolumeMaxGb) : DEFAULTS.flyVolumeSizeGb;

async function obtainFlyToken(ctx: Ctx): Promise<string> {
  const { io, state, session } = ctx;
  if (session.flyToken !== undefined) return session.flyToken;
  const viaFlyctl =
    (await io.flyctl.available()) &&
    (await io.prompt.select(
      "Setup needs a Fly organization token for a few minutes (it is never stored).",
      [
        { value: "flyctl", label: "Create one with flyctl (you are logged in to fly)" },
        { value: "paste", label: "Paste one (`fly tokens create org`, or the Fly dashboard → organization → Tokens)" },
      ],
      "flyctl",
    )) === "flyctl";
  if (viaFlyctl) {
    const org = state.fly?.orgSlug ?? (await io.prompt.text("Fly organization", { default: "personal" }));
    // The app's deploy token is derived from this token, so it gets the same lifetime (machine.md §3.1).
    session.flyToken = await io.flyctl.createOrgToken(org, "lunafold-setup", DEFAULTS.flyTokenExpiryHours);
  } else {
    if (!(await io.flyctl.available())) {
      io.out.info("Create an organization token in the Fly dashboard (organization → Tokens) or with `fly tokens create org`.");
    }
    session.flyToken = await io.prompt.secret("Fly organization token", {
      validate: (v) => (v.length >= 20 && !/[\r\n]/.test(v) ? null : "that does not look like a Fly token"),
    });
  }
  return session.flyToken;
}

/** The token's organization: `orgs()` is empty for an app-scoped token, which setup refuses (machine.md §3.3). */
async function flyOrg(ctx: Ctx, token: string, known: string | undefined): Promise<string> {
  const { io } = ctx;
  const orgs = await flyCall(ctx, () => io.fly({ token, plan: "paid" }).orgs());
  const first = orgs[0];
  if (first === undefined) {
    throw new SetupError(
      "fly_token_not_org",
      "This Fly token is not an organization token.",
      "Create one with `fly tokens create org` or in the Fly dashboard (organization → Tokens).",
    );
  }
  if (known !== undefined) {
    if (!orgs.some((o) => o.slug === known)) {
      throw new SetupError("fly_wrong_org", `This deployment's Fly app lives in organization ${known}, the token is for ${orgs.map((o) => o.slug).join(", ")}.`);
    }
    return known;
  }
  if (orgs.length === 1) return first.slug;
  return io.prompt.select(
    "Which Fly organization should run the machine?",
    orgs.map((o) => ({ value: o.slug, label: `${o.name} (${o.slug})` })),
    first.slug,
  );
}

async function chooseFlyRegion(ctx: Ctx, fly: SetupFly, exclude: readonly string[] = []): Promise<string> {
  const { io, opts } = ctx;
  const usable = (await flyCall(ctx, () => fly.regions())).filter((r) => !exclude.includes(r.code));
  const nearest = usable[0];
  if (nearest === undefined) throw new SetupError("fly_no_region", "Fly reports no usable region.");
  if (opts.region !== undefined && exclude.length === 0) {
    if (!usable.some((r) => r.code === opts.region)) {
      throw new SetupError("fly_region_unknown", `Fly region ${opts.region} is not available.`, `Use one of ${usable.map((r) => r.code).join(", ")}.`);
    }
    return opts.region;
  }
  const small = FLY_SIZES.find((s) => s.id === DEFAULT_SIZE) ?? FLY_SIZES[0];
  // regions() lists the nearest first: it is the default (machine.md §3.3).
  return io.prompt.select(
    "Fly region for the machine (it keeps its data there)",
    usable.map((r) => ({
      value: r.code,
      label: `${r.code} ${r.name}, $${(small.pricePerHourUsd * r.priceMultiplier).toFixed(4)}/hour running${r.code === nearest.code ? " (nearest)" : ""}`,
    })),
    nearest.code,
  );
}

/** Creates the app; the name is on disk before the call, so a run that crashed reuses it (machine.md §3.3). */
async function ensureApp(ctx: Ctx, fly: SetupFly, f: FlyState): Promise<string> {
  const { io } = ctx;
  for (let attempt = 0; attempt < DEFAULTS.setupFlyAppNameAttempts; attempt++) {
    if (f.app === undefined) {
      f.app = `lunafold-${rand6(io.random.bytes)}`;
      delete f.volumeId;
      delete f.machineId;
    }
    await persist(ctx);
    const name = f.app;
    try {
      const { appName } = await flyCall(ctx, () => fly.createApp({ orgSlug: f.orgSlug, name }));
      f.app = appName;
      io.out.success(`Fly app ${appName} in organization ${f.orgSlug}.`);
      return appName;
    } catch (e) {
      if (!isCode(e, "invalid_state")) throw e;
      delete f.app; // another organization owns the name
    }
  }
  throw new SetupError("fly_app_name", "Could not find a free Fly app name.");
}

async function pickExistingApp(ctx: Ctx, token: string, f: FlyState): Promise<string> {
  const { io } = ctx;
  const apps = await flyCall(ctx, () => io.fly({ token, plan: f.plan }).findApps(f.orgSlug));
  const first = apps[0];
  if (first === undefined) throw new SetupError("fly_app_not_found", `No lunafold-* app in Fly organization ${f.orgSlug}.`);
  if (apps.length === 1) return first;
  return io.prompt.select("Which Fly app is this deployment's machine?", apps.map((a) => ({ value: a, label: a })), first);
}

/** Polls the machine until it is down, for at most the provider's own stop deadline; false when it is still up. */
async function waitStopped(ctx: Ctx, fly: SetupFly): Promise<boolean> {
  const { io } = ctx;
  const deadline = io.clock.now() + (DEFAULTS.machineStopTimeoutS + DEFAULTS.flyWaitTimeoutS) * 1000;
  for (;;) {
    const s = await flyCall(ctx, () => fly.status());
    if (s.state === "stopped" || s.state === "failed") return true;
    if (io.clock.now() >= deadline) return false;
    await io.clock.sleep(Math.ceil(1000 / DEFAULTS.flyActionRateLimitPerS));
  }
}

/**
 * machine.md §3.3: a running machine is drained and stopped by the router (admin token); on `409 machine_busy`, an
 * unreachable router or no admin token yet, the provider stops it (SIGTERM: running turns hand back).
 */
async function stopMachine(ctx: Ctx, fly: SetupFly, m: SetupMachine): Promise<void> {
  const { io, session } = ctx;
  if (m.state === "stopped" || m.state === "failed") return;
  if (m.state === "destroyed") throw new SetupError("fly_machine_not_found", `Fly machine ${m.machineId} is destroyed.`, "Re-run setup to create it again.");
  io.out.info("The machine is running: stopping it first (running turns hand back).");
  if (session.adminToken !== undefined) {
    try {
      await routerFor(ctx).stopMachine(session.adminToken);
      if (await waitStopped(ctx, fly)) return;
    } catch (e) {
      io.out.warn(`The router could not stop the machine (${(e as Error).message}); stopping it through Fly.`);
    }
  }
  await flyCall(ctx, () => fly.stop({ timeoutS: DEFAULTS.machineStopTimeoutS }));
}

/** SEC-12 (machine.md §3.3): the live machine must run the pinned image before any secret reaches it. */
async function pinImage(ctx: Ctx, fly: SetupFly, m: SetupMachine, image: string): Promise<void> {
  const { io } = ctx;
  if (sameImage(image, m.image)) return;
  if (m.image !== null && m.image.startsWith(`${MACHINE_IMAGE}:`)) io.out.info(`Updating the machine image to ${image}.`);
  else io.out.warn(`The machine runs an image setup did not deploy (${m.image ?? "none"}); setting it back to ${image}.`);
  await stopMachine(ctx, fly, m);
  await flyCall(ctx, () => fly.updateImage(image));
  m.image = image;
  m.state = "stopped";
  io.out.success(`Machine image set to ${image}.`);
}

async function createVolumeAndMachine(ctx: Ctx, fly: SetupFly, f: FlyState, image: string): Promise<SetupMachine> {
  const { io } = ctx;
  const tried: string[] = [];
  for (;;) {
    const region = f.region;
    let volumeId: string | undefined;
    try {
      const sizeGb = volumeSizeGb(f.plan);
      volumeId = (await flyCall(ctx, () => fly.createVolume({ region, sizeGb }))).volumeId;
      f.volumeId = volumeId;
      await persist(ctx);
      const vol = volumeId;
      const { machineId } = await flyCall(ctx, () =>
        fly.createMachine({ region, size: DEFAULT_SIZE, image, env: { LUNAFOLD_ROUTER_URL: routerUrl(ctx) }, volumeId: vol }),
      );
      io.out.success(`Machine lunafold-runner (${machineId}) with an encrypted ${sizeGb} GB volume in ${region}; it stays stopped until setup starts it once at the end.`);
      return { machineId, region, image, volumeId, state: "stopped" };
    } catch (e) {
      if (!isCode(e, "machine_insufficient_capacity")) throw e;
      io.out.warn(`Fly has no capacity in ${region} right now.`);
      if (volumeId !== undefined) {
        const vol = volumeId;
        await flyCall(ctx, () => fly.deleteVolume(vol)).catch(() => undefined);
        delete f.volumeId;
      }
      tried.push(region);
      f.region = await chooseFlyRegion(ctx, fly, tried);
      await persist(ctx);
    }
  }
}

/** The app's runner machine, created when this deployment has none yet. */
async function ensureMachine(ctx: Ctx, token: string, f: FlyState, image: string): Promise<{ fly: SetupFly; m: SetupMachine }> {
  const { io } = ctx;
  if (f.app !== undefined) {
    const bound = io.fly({ token, plan: f.plan, app: f.app, ...(f.machineId !== undefined ? { machineId: f.machineId } : {}) });
    const found = await flyCall(ctx, () => bound.findMachine()).catch((e: unknown) => {
      if (isCode(e, "machine_not_found")) return null; // the app is gone: create it again below
      throw e;
    });
    if (found !== null) return { fly: bound, m: found };
  }
  const fly = io.fly({ token, plan: f.plan });
  if (f.region === "") f.region = await chooseFlyRegion(ctx, fly);
  await persist(ctx);
  await ensureApp(ctx, fly, f);
  return { fly, m: await createVolumeAndMachine(ctx, fly, f, image) };
}

/** Before bootstrap: everything the Worker's vars and FLY_API_TOKEN need, and the pinned image on the live machine. */
export async function flyResources(ctx: Ctx): Promise<void> {
  const { io, opts, state, session } = ctx;
  if (state.machine?.provider !== "fly") return;
  const image = machineImage(ctx);
  const now = io.clock.now();
  const f0 = state.fly;
  const expiresAt = f0?.deployTokenExpiresAt;
  const tokenOk = state.router?.flyTokenSetAt !== undefined && expiresAt !== undefined && expiresAt - now > FLY_TOKEN_WARN_MS;
  const settled = f0?.machineId !== undefined && state.done.machineSecrets !== undefined && !opts.recover;
  let rotate = !tokenOk;
  if (settled && !tokenOk && expiresAt !== undefined && expiresAt > now) {
    io.out.warn(`The router's Fly token expires on ${fmtTime(expiresAt)}.`);
    rotate = await io.prompt.confirm("Give the router a new Fly token now?", true);
  }

  // Every run reads the live machine: its image, not this Mac's state file, says whether it is up to date (SEC-12).
  const token = await obtainFlyToken(ctx);
  const orgSlug = await flyOrg(ctx, token, f0?.orgSlug);
  const plan =
    f0?.plan ??
    opts.flyPlan ??
    (await io.prompt.select<Plan>(
      "Which Fly plan is this organization on?",
      [
        { value: "paid", label: "Pay as you go (a card on file)" },
        { value: "free", label: "Free (no card on file)" },
      ],
      "paid",
    ));
  if (plan === "free" && f0 === undefined) {
    io.out.warn(
      `Fly Free plan: without a card on file Fly stops every machine after 5 minutes of runtime, the volume is at most ${DEFAULTS.flyFreeVolumeMaxGb} GB, and the medium and large sizes are unavailable.`,
    );
  }
  const f: FlyState = f0 ?? { plan, orgSlug, region: "" };
  state.fly = f;
  f.plan = plan;
  if (f.spendAlertConfirmedAt === undefined) {
    io.out.info(`Set a Fly spend alert: ${DASHBOARD.flyBilling} → organization → Spend Alert card (${DASHBOARD.flySpendAlerts}).`);
    if (await io.prompt.confirm("Have you set a Fly spend alert?", true)) f.spendAlertConfirmedAt = now;
    else io.out.warn("Continuing without a confirmed spend alert; setup asks again next time.");
  }

  let fly: SetupFly;
  let m: SetupMachine;
  // Recovery, or a Mac that took the deployment over: adopt the existing app and machine, never create new ones.
  if (opts.recover || (state.bootstrap !== undefined && f0?.app === undefined)) {
    f.app ??= await pickExistingApp(ctx, token, f);
    fly = io.fly({ token, plan, app: f.app, ...(f.machineId !== undefined ? { machineId: f.machineId } : {}) });
    const found = await flyCall(ctx, () => fly.findMachine());
    if (found === null) throw new SetupError("fly_machine_not_found", `No lunafold-runner machine in Fly app ${f.app}.`);
    m = found;
  } else {
    ({ fly, m } = await ensureMachine(ctx, token, f, image));
  }
  f.machineId = m.machineId;
  f.region = m.region;
  if (m.volumeId !== null) f.volumeId = m.volumeId;
  await persist(ctx);
  await pinImage(ctx, fly, m, image);
  f.image = image;
  await persist(ctx);

  if ((rotate || opts.recover) && session.flyDeployToken === undefined) {
    const { token: deployToken } = await flyCall(ctx, () => fly.mintDeployToken({ expiryHours: DEFAULTS.flyTokenExpiryHours }));
    session.flyDeployToken = { token: deployToken, expiresAt: io.clock.now() + DEFAULTS.flyTokenExpiryHours * 3600_000 };
  }
}

/**
 * machine.md §3.3, DECISIONS.md D-110: once the machine has its secrets and the laptop's LaunchAgent runs (the
 * machine reads the laptop's Claude Code version), setup starts it once for each image it deploys. That first start
 * downloads Claude Code and the ACP adapter from npm (machine.md §1.7) during setup instead of in the owner's first
 * session; the runner stops the machine after `idleExitS` without sessions. A start that fails only warns: the next
 * run tries again, and meanwhile the first session pays the download.
 */
export async function flyFirstStart(ctx: Ctx): Promise<void> {
  const { io, state } = ctx;
  if (state.machine?.provider !== "fly" || state.done.machineSecrets === undefined) return;
  const f = need(state.fly, "Fly state");
  const image = machineImage(ctx);
  if (f.firstStartImage === image) return;
  const token = await obtainFlyToken(ctx);
  const fly = io.fly({ token, plan: f.plan, app: need(f.app, "Fly app"), machineId: need(f.machineId, "Fly machine id") });
  try {
    await flyCall(ctx, () => fly.start());
  } catch (e) {
    io.out.warn(`The machine did not start now (${(e as Error).message}); its first session downloads Claude Code instead.`);
    return;
  }
  f.firstStartImage = image;
  await persist(ctx);
  io.out.success(
    `Machine started once to download Claude Code and its ACP adapter from npm (about a minute); it stops by itself after ${DEFAULTS.idleExitS / 60} minutes without sessions.`,
  );
}

/**
 * After bootstrap: app secrets, then `updateForSecrets` with `min_secrets_version` and the pinned image in one update
 * (machine.md §3.3). The live machine is checked first, so new secrets never reach an image setup did not pin.
 */
export async function flySecrets(ctx: Ctx): Promise<void> {
  const { io, state, session } = ctx;
  if (state.machine?.provider !== "fly") return;
  const values: Record<string, string> = {};
  if (session.machineToken !== undefined) values.LUNAFOLD_MACHINE_TOKEN = session.machineToken;
  const cred = session.agentCredential;
  if (cred !== undefined) {
    // The provider deletes the other credential: exactly one (D-25).
    values[CREDENTIAL_ENV[cred.kind]] = cred.value;
    values.LUNAFOLD_AGENT_CREDENTIAL_SET_AT = String(io.clock.now());
  }
  if (Object.keys(values).length === 0) return;
  if (values.LUNAFOLD_MACHINE_TOKEN === undefined && state.done.machineSecrets === undefined) {
    throw new Error("internal: no machine token for the first Fly secrets");
  }
  const f = need(state.fly, "Fly state");
  const image = machineImage(ctx);
  const token = await obtainFlyToken(ctx);
  const fly = io.fly({ token, plan: f.plan, app: need(f.app, "Fly app"), machineId: need(f.machineId, "Fly machine id") });
  const m = await flyCall(ctx, () => fly.findMachine());
  if (m === null) throw new SetupError("fly_machine_not_found", `Fly machine ${f.machineId} is gone.`, "Re-run setup to create it again.");
  await stopMachine(ctx, fly, m);
  if (!sameImage(image, m.image)) await pinImage(ctx, fly, { ...m, state: "stopped" }, image);
  const { version } = await flyCall(ctx, () => fly.setSecrets(values));
  await flyCall(ctx, () => fly.updateForSecrets(version, image));
  const now = io.clock.now();
  state.done.machineSecrets = now;
  if (cred !== undefined) state.credential = { kind: cred.kind, setAt: now };
  delete session.machineToken;
  delete session.agentCredential;
  await persist(ctx);
  io.out.success("Machine secrets set (device token and agent credential, straight into Fly).");
}
