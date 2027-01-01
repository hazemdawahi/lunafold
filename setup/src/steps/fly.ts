// Step 3b: Fly resources (machine.md §3.3) through providers/ `FlyProvider`, the only Fly Machines API client: org
// token (memory only), plan, spend alert, region, app, volume, machine, the pinned image (SEC-12), one app-scoped deploy
// token with expiry `flyTokenExpiryHours`; after bootstrap the app secrets.
import { DASHBOARD, FLY_TOKEN_WARN_MS } from "../constants.ts";
import { DEFAULT_SIZE, DEFAULTS, FLY_SIZES, MACHINE_IMAGE, ProviderError, sameImage, type Plan, type SetupMachine } from "../contract.ts";
import { awakeOn, type Ctx, persist, routerUrl } from "../context.ts";
import { SetupError } from "../errors.ts";
import type { Choice, FlyLogin, SetupFly } from "../io/types.ts";
import { rand6 } from "../lib/names.ts";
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

/**
 * A Fly token as the `Authorization` value FlyProvider sends verbatim (machine.md §3.1): one without a scheme gets
 * `FlyV1 ` when it is a macaroon (fm1_, fm2_), else `Bearer `.
 */
const withFlyScheme = (token: string): string =>
  /^(FlyV1|Bearer) /i.test(token) ? token : /^fm[12][a-z]?_/.test(token) ? `FlyV1 ${token}` : `Bearer ${token}`;

const TOKEN_QUESTION = "Setup needs a Fly organization token for a few minutes (it is never stored).";
const WITH_FLYCTL: Choice<"flyctl"> = { value: "flyctl", label: "Create one with flyctl (you are logged in to fly)" };
const SIGN_IN: Choice<"login"> = { value: "login", label: "Sign in to Fly in the browser" };
const INSTALL: Choice<"install"> = { value: "install", label: "Install flyctl with Homebrew, then sign in in the browser" };
const PASTE: Choice<"paste"> = { value: "paste", label: "Paste one (`fly tokens create org`, or the Fly dashboard → organization → Tokens)" };
const DASHBOARD_HINT = "Create an organization token in the Fly dashboard (organization → Tokens) or with `fly tokens create org`.";

/**
 * The org token of this run: asked in each run, kept in memory only (machine.md §3.1, §3.3). One that flyctl makes
 * expires after `expiryHours`.
 */
async function obtainFlyToken(ctx: Ctx, expiryHours: number = DEFAULTS.setupFlyOrgTokenHours): Promise<string> {
  const { io, session } = ctx;
  if (session.flyToken !== undefined) return session.flyToken;
  const minted = ctx.dryRun || !io.prompt.interactive ? await flyctlTokenAsBefore(ctx, expiryHours) : await flyctlToken(ctx, expiryHours);
  session.flyToken =
    minted ??
    withFlyScheme(
      await io.prompt.secret("Fly organization token", {
        validate: (v) => (v.length >= 20 && !/[\r\n]/.test(v) ? null : "that does not look like a Fly token"),
      }),
    );
  return session.flyToken;
}

/** `--dry-run`, and a run without a terminal: flyctl only when it is installed, no sign-in or install (as in 0.1.0). */
async function flyctlTokenAsBefore(ctx: Ctx, expiryHours: number): Promise<string | null> {
  const { io } = ctx;
  if (!(await io.flyctl.available())) {
    io.out.info(DASHBOARD_HINT);
    return null;
  }
  return (await io.prompt.select(TOKEN_QUESTION, [WITH_FLYCTL, PASTE], "flyctl")) === "flyctl" ? mintWithFlyctl(ctx, expiryHours) : null;
}

/**
 * D-130, a run at a terminal: flyctl makes the token, after `brew install flyctl` when it is missing and a sign-in in
 * the browser unless `fly auth whoami` says it is signed in. Whatever fails, the owner pastes a token instead (null).
 */
async function flyctlToken(ctx: Ctx, expiryHours: number): Promise<string | null> {
  const { io, session } = ctx;
  const installed = await io.flyctl.available();
  if (!installed && !(await io.flyctl.brewAvailable())) {
    io.out.info(DASHBOARD_HINT);
    io.out.info(
      "Or, to sign in to Fly in the browser instead: install flyctl (`curl -L https://fly.io/install.sh | sh`, then put it on your PATH as it says) and run setup again.",
    );
    return null;
  }
  let login: FlyLogin = installed ? await io.flyctl.loginState() : "signed-out";
  if (login === "unknown") io.out.info("`fly auth whoami` failed, so setup cannot tell whether flyctl is signed in to Fly.");
  const offer: Choice<"flyctl" | "login" | "install"> = !installed ? INSTALL : login === "signed-in" ? WITH_FLYCTL : SIGN_IN;
  const way = await io.prompt.select<"flyctl" | "login" | "install" | "paste">(TOKEN_QUESTION, [offer, PASTE], offer.value);
  if (way === "paste") return null;
  try {
    if (way === "install") {
      io.out.info("Installing flyctl with Homebrew (brew install flyctl).");
      await io.flyctl.install();
      io.out.success("Installed flyctl with Homebrew; setup leaves it installed (`brew uninstall flyctl` removes it).");
      login = await io.flyctl.loginState();
    }
    // The owner's own login: finish.ts asks whether to keep it (default: keep).
    if (login === "signed-in") session.flyLoggedInBefore = true;
    else await flyLogin(ctx, login);
    return await mintWithFlyctl(ctx, expiryHours);
  } catch (e) {
    if (e instanceof SetupError && e.code === "aborted") throw e;
    io.out.warn(`${(e as Error).message}\nPaste a token instead.`);
    io.out.info(DASHBOARD_HINT);
    return null;
  }
}

/**
 * `fly auth login` in the browser, for at most `setupFlyLoginTimeoutMs`. finish.ts offers to end the login: as setup's
 * (default: sign out) when flyctl had none before, else as the owner's (default: keep), since a whoami that failed for
 * another reason can hide the owner's own login.
 */
async function flyLogin(ctx: Ctx, before: FlyLogin): Promise<void> {
  const { io, session } = ctx;
  const limit = DEFAULTS.setupFlyLoginTimeoutMs;
  const minutes = `${limit / 60_000} minutes`;
  const loggedIn = () => {
    if (before === "signed-out") session.flyLoggedInBySetup = true;
    else session.flyLoggedInBefore = true;
  };
  io.out.info(
    `Sign in to Fly in the browser (fly auth login; setup waits up to ${minutes}). flyctl keeps the login in ~/.fly, where any program running as you can read it; setup offers to sign out at the end.`,
  );
  const started = io.clock.now();
  try {
    await io.flyctl.login(limit, (url) => io.out.info(`If the browser does not open, go to ${url}`));
  } catch (e) {
    const timedOut = io.clock.now() - started >= limit;
    // flyctl saves the login before it reads the account: after a failure there can still be a login on the Mac.
    const after = await io.flyctl.loginState();
    if (after !== "signed-out") loggedIn();
    if (after !== "signed-in") throw timedOut ? new SetupError("flyctl_login_timeout", `The Fly sign-in did not finish within ${minutes}.`) : e;
  }
  loggedIn();
  io.out.success("Signed in to Fly.");
}

async function mintWithFlyctl(ctx: Ctx, expiryHours: number): Promise<string> {
  const { io, state } = ctx;
  const org = state.fly?.orgSlug ?? (await io.prompt.text("Fly organization", { default: "personal" }));
  return io.flyctl.createOrgToken(org, "lunafold-setup", expiryHours);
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
  if (state.machine?.provider !== "fly" || !awakeOn(ctx)("fly")) return;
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
  // The app's deploy token is derived from the org token, so flyctl's gets the same lifetime when this run mints one
  // (machine.md §3.1, §3.3); otherwise it only has to last the run.
  const mintsDeployToken = (rotate || opts.recover) && session.flyDeployToken === undefined;
  const token = await obtainFlyToken(ctx, mintsDeployToken ? DEFAULTS.flyTokenExpiryHours : DEFAULTS.setupFlyOrgTokenHours);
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

  if (mintsDeployToken) {
    const { token: minted } = await flyCall(ctx, () => fly.mintDeployToken({ expiryHours: DEFAULTS.flyTokenExpiryHours }));
    const deployToken = withFlyScheme(minted);
    await checkRouterToken(ctx, f, deployToken);
    session.flyDeployToken = { token: deployToken, expiresAt: io.clock.now() + DEFAULTS.flyTokenExpiryHours * 3600_000 };
  }
}

/**
 * The router's FLY_API_TOKEN, before it is stored: one read the router makes with it (the machine's status). Fly's
 * answers can differ from its spec, so a token Fly refuses (401, 403) stops setup here, not the router's first start.
 */
async function checkRouterToken(ctx: Ctx, f: FlyState, token: string): Promise<void> {
  const router = ctx.io.fly({ token, plan: f.plan, app: need(f.app, "Fly app"), machineId: need(f.machineId, "Fly machine id") });
  try {
    await flyCall(ctx, () => router.status());
  } catch (e) {
    if (!isCode(e, "provider_auth_failed")) throw e;
    const status = (e as ProviderError).providerStatus;
    const refused = `Fly refused the deploy token setup made for the router${status === undefined ? "" : ` (HTTP ${status})`}`;
    throw new SetupError(
      "fly_deploy_token_refused",
      `${refused}, so the router could not start or stop the machine with it; setup did not store it.`,
      "Run setup again to make another.",
      { cause: e },
    );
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
  if (state.machine?.provider !== "fly" || state.done.machineSecrets === undefined || !awakeOn(ctx)("fly")) return;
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
  if (state.machine?.provider !== "fly" || !awakeOn(ctx)("fly")) return;
  const values: Record<string, string> = {};
  if (session.machineToken !== undefined) values.LUNAFOLD_MACHINE_TOKEN = session.machineToken;
  const { apiKey } = session;
  if (apiKey !== undefined) {
    // The provider deletes a CLAUDE_CODE_OAUTH_TOKEN of an earlier setup: one credential at most (D-25).
    values.ANTHROPIC_API_KEY = apiKey;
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
  if (apiKey !== undefined) state.credential = { kind: "api_key", setAt: now };
  delete session.machineToken;
  delete session.apiKey;
  await persist(ctx);
  io.out.success("Machine secrets set (device token and API key, straight into Fly).");
}
