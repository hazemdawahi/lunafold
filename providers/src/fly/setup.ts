// Setup-only Fly calls (machine.md §3.3): never used by the router.
import { DEFAULTS, MACHINE_IMAGE_REF, ProviderError, type Plan, type SizeId } from "../contracts.ts";
import { isObject, malformed, stringField } from "../errors.ts";
import type { FlyApi } from "./api.ts";
import { guestFor, regionMultiplier, sizeById } from "./sizes.ts";
import { asMachine, asMachines, asVolumes, type FlyMachine, type FlyMachineConfig } from "./types.ts";

export const MACHINE_NAME = "lunafold-runner";
export const VOLUME_NAME = "lunafold_data";
export const DATA_PATH = "/data";
/** Setup names apps `lunafold-<rand6>` (machine.md §3.3); recovery adopts apps with this prefix. */
export const APP_PREFIX = "lunafold-";
/** The API's largest page of `GET /v1/apps` (1–5000), the page size fly-go's ListApps uses. */
const APPS_PAGE_LIMIT = 5000;

/** The version tag of an image reference `<repository>:<version>@sha256:<digest>` (machine.md §1.1, SEC-13). */
export function imageTag(image: string): string {
  const m = MACHINE_IMAGE_REF.exec(image);
  if (!m) throw new TypeError("image must be <repository>:<version>@sha256:<digest> (machine.md §1.1)");
  return m[1] as string;
}

/** The config with `image` and the image tag as `metadata.lunafold_version` (machine.md §3.3). */
export function withImage(config: FlyMachineConfig, image: string): FlyMachineConfig {
  const metadata = isObject(config.metadata) ? config.metadata : {};
  return { ...config, image, metadata: { ...metadata, lunafold_version: imageTag(image) } };
}

/** Secrets travel as Fly app secrets, never as plain machine env (machine.md §1.4, §3.3; agents.md §2.2). */
const SECRET_ENV = new Set([
  "LUNAFOLD_MACHINE_TOKEN",
  "LUNAFOLD_ENROLL_CODE",
  "CLAUDE_CODE_OAUTH_TOKEN",
  "ANTHROPIC_API_KEY",
  "ANTHROPIC_AUTH_TOKEN",
  "CLAUDE_CODE_OAUTH_REFRESH_TOKEN",
  "FLY_API_TOKEN",
]);
/** Tests only (IM-16): never set by setup. */
const TEST_ONLY_ENV = new Set(["LUNAFOLD_ACP_AGENT_COMMAND"]);
const CREDENTIALS = ["CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"] as const;

export async function listOrgs(api: FlyApi): Promise<{ slug: string; name: string }[]> {
  const what = "read the token's organizations";
  const res = await api.call({ method: "GET", path: "/tokens/current", action: "tokens_current", what });
  if (!isObject(res.body) || !Array.isArray(res.body.tokens)) throw malformed(what, "expected tokens");
  const orgs = new Map<string, string>();
  for (const t of res.body.tokens) {
    if (!isObject(t)) continue;
    // An entry with `apps` is limited to those apps (research fly.md §1.2): it cannot create an app.
    if (Array.isArray(t.apps) && t.apps.length > 0) continue;
    const slug = stringField(t, "org_slug");
    if (slug && !orgs.has(slug)) orgs.set(slug, stringField(t, "organization") ?? slug);
  }
  return [...orgs].map(([slug, name]) => ({ slug, name }));
}

/**
 * Non-deprecated regions (D-58), nearest to Fly's `nearest` answer first, so the first entry is the default;
 * regions that need a paid plan are left out on the Free plan.
 */
export async function listRegions(api: FlyApi, plan: Plan): Promise<{ code: string; name: string; priceMultiplier: number }[]> {
  const what = "list Fly regions";
  const res = await api.call({ method: "GET", path: "/platform/regions", action: "regions", what, auth: false });
  if (!isObject(res.body) || !Array.isArray(res.body.Regions)) throw malformed(what, "expected Regions");
  const rows = res.body.Regions.filter(isObject);
  const nearestCode = stringField(res.body, "nearest");
  const nearest = rows.find((r) => r.code === nearestCode);
  const distance = (r: Record<string, unknown>) =>
    nearest === undefined ? 0 : greatCircleKm(num(nearest.latitude), num(nearest.longitude), num(r.latitude), num(r.longitude));
  return rows
    .filter((r) => typeof r.code === "string" && r.deprecated !== true && !(plan === "free" && r.requires_paid_plan === true))
    .sort((a, b) => distance(a) - distance(b))
    .map((r) => {
      const code = r.code as string;
      return { code, name: stringField(r, "name") ?? code, priceMultiplier: regionMultiplier(code) };
    });
}

/**
 * Names of the organization's apps that start with `lunafold-`, in the API's order. Follows `next_cursor` page by
 * page as fly-go's ListApps does, and refuses a cursor the API already gave.
 */
export async function listLunafoldApps(api: FlyApi, orgSlug: string): Promise<string[]> {
  const what = "list the organization's Fly apps";
  const names = new Set<string>();
  const cursors = new Set<string>();
  let cursor: string | undefined;
  for (;;) {
    const res = await api.call({ method: "GET", path: "/apps", action: "list_apps", what, query: { org_slug: orgSlug, limit: APPS_PAGE_LIMIT, cursor } });
    if (!isObject(res.body) || !Array.isArray(res.body.apps)) throw malformed(what, "expected apps");
    for (const app of res.body.apps) {
      const name = isObject(app) ? stringField(app, "name") : undefined;
      if (name?.startsWith(APP_PREFIX)) names.add(name);
    }
    const next = stringField(res.body, "next_cursor");
    if (next === undefined || next === "") return [...names];
    if (cursors.has(next)) throw malformed(what, "the API returned the same page cursor again");
    cursors.add(next);
    cursor = next;
  }
}

/** Deletes a volume of the app; one that is already gone is success (setup retries in another region). */
export async function deleteFlyVolume(api: FlyApi, app: string, volumeId: string): Promise<void> {
  const what = "delete the volume";
  await api.call({
    method: "DELETE",
    path: `/apps/${encodeURIComponent(app)}/volumes/${encodeURIComponent(volumeId)}`,
    action: "delete_volume",
    what,
    allow: [404],
  });
}

/**
 * Creates the app with an Idempotency-Key, so a retried request returns the first app. A re-run of setup after the
 * key expired finds the app by name in the same organization and reuses it.
 */
export async function createFlyApp(api: FlyApi, opts: { orgSlug: string; name: string }): Promise<string> {
  const what = "create the Fly app";
  const res = await api.call({
    method: "POST",
    path: "/apps",
    action: "create_app",
    what,
    body: { name: opts.name, org_slug: opts.orgSlug },
    headers: { "idempotency-key": `lunafold-create-app-${opts.orgSlug}-${opts.name}` },
    allow: [422],
  });
  if (res.status !== 422) return isObject(res.body) && typeof res.body.id === "string" ? res.body.id : opts.name;
  const body = isObject(res.body) ? res.body : {};
  if (body.status !== "name_taken") {
    const detail = stringField(body, "error");
    throw new ProviderError("provider_error", `${what}: Fly rejected the app (HTTP 422${detail ? `: ${detail}` : ""})`, { providerStatus: 422 });
  }
  const existing = await api.call({ method: "GET", path: `/apps/${encodeURIComponent(opts.name)}`, action: "get_app", what, allow: [403, 404] });
  const org = existing.status === 200 && isObject(existing.body) && isObject(existing.body.organization) ? existing.body.organization : undefined;
  if (org?.slug === opts.orgSlug) return opts.name;
  throw new ProviderError("invalid_state", `${what}: the app name ${opts.name} is taken; choose another`, { providerStatus: 422 });
}

/** Creates the `/data` volume, or returns the one an earlier setup run made in that region. */
export async function createFlyVolume(api: FlyApi, app: string, plan: Plan, opts: { region: string; sizeGb: number }): Promise<string> {
  const what = "create the volume";
  if (!Number.isInteger(opts.sizeGb) || opts.sizeGb < 1) throw new RangeError(`volume size must be a whole number of GB ≥ 1, got ${opts.sizeGb}`);
  if (plan === "free" && opts.sizeGb > DEFAULTS.flyFreeVolumeMaxGb) {
    throw new ProviderError("invalid_state", `${what}: the Fly Free plan allows volumes of at most ${DEFAULTS.flyFreeVolumeMaxGb} GB`);
  }
  const list = await api.call({ method: "GET", path: `/apps/${encodeURIComponent(app)}/volumes`, action: "list_volumes", what });
  const reusable = asVolumes(list.body, what).find(
    (v) => v.name === VOLUME_NAME && v.region === opts.region && !/destroy/.test(v.state ?? ""),
  );
  if (reusable) return reusable.id;
  const res = await api.call({
    method: "POST",
    path: `/apps/${encodeURIComponent(app)}/volumes`,
    action: "create_volume",
    what,
    body: { name: VOLUME_NAME, size_gb: opts.sizeGb, region: opts.region, encrypted: true },
  });
  if (!isObject(res.body) || typeof res.body.id !== "string") throw malformed(what, "expected a Volume with an id");
  return res.body.id;
}

export interface CreateMachineOptions {
  region: string;
  size: SizeId;
  image: string;
  env: Record<string, string>;
  volumeId: string;
}

/** Creates `lunafold-runner` stopped (machine.md §3.3), or returns the one an earlier setup run made. */
export async function createFlyMachine(api: FlyApi, app: string, plan: Plan, opts: CreateMachineOptions): Promise<FlyMachine> {
  const what = "create the machine";
  const body = machineCreateBody(plan, opts);
  const list = await api.call({ method: "GET", path: `/apps/${encodeURIComponent(app)}/machines`, action: "list_machines", what });
  const existing = asMachines(list.body, what).find((m) => m.name === MACHINE_NAME && !/destroy/.test(m.state));
  if (existing && existing.region !== undefined && existing.region !== opts.region) {
    throw new ProviderError("invalid_state", `${what}: ${MACHINE_NAME} already exists in ${existing.region}; destroy it before creating it in ${opts.region}`);
  }
  if (existing) return existing;
  const res = await api.call({ method: "POST", path: `/apps/${encodeURIComponent(app)}/machines`, action: "create_machine", what, body });
  return asMachine(res.body, what);
}

export function machineCreateBody(plan: Plan, opts: CreateMachineOptions): Record<string, unknown> {
  const version = imageTag(opts.image);
  const size = sizeById(opts.size);
  if (plan === "free" && size.cpuKind === "performance") {
    throw new ProviderError("invalid_state", `create the machine: size ${opts.size} needs a paid Fly plan`);
  }
  if (!opts.volumeId) throw new TypeError("volumeId is required");
  const env: Record<string, string> = {
    LUNAFOLD_PROVIDER: "fly",
    LUNAFOLD_IDLE_EXIT: String(DEFAULTS.idleExitS),
    LUNAFOLD_DATA: DATA_PATH,
    LUNAFOLD_LOG_LEVEL: "info",
    ...opts.env,
  };
  checkMachineEnv(env);
  return {
    name: MACHINE_NAME,
    region: opts.region,
    skip_launch: true,
    config: {
      image: opts.image,
      guest: guestFor(opts.size),
      env,
      restart: { policy: "on-failure", max_retries: DEFAULTS.flyRestartMaxRetries },
      stop_config: { signal: "SIGTERM", timeout: `${DEFAULTS.machineStopTimeoutS}s` },
      auto_destroy: false,
      mounts: [{ volume: opts.volumeId, path: DATA_PATH }],
      metadata: { lunafold_role: "runner", lunafold_version: version },
    },
  };
}

function checkMachineEnv(env: Record<string, string>): void {
  for (const [name, value] of Object.entries(env)) {
    if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(name)) throw new TypeError(`invalid environment variable name ${JSON.stringify(name)}`);
    if (SECRET_ENV.has(name)) throw new TypeError(`${name} is a secret: set it with setSecrets, never as machine env`);
    if (TEST_ONLY_ENV.has(name)) throw new TypeError(`${name} is for tests only and never set by setup`);
    if (typeof value !== "string") throw new TypeError(`${name} must be a string`);
  }
  if (env.LUNAFOLD_PROVIDER !== "fly") throw new TypeError("LUNAFOLD_PROVIDER must be fly on a Fly machine");
  if (env.LUNAFOLD_DATA !== DATA_PATH) throw new TypeError(`LUNAFOLD_DATA must be ${DATA_PATH}, where the volume is mounted`);
  if (!/^\d+$/.test(env.LUNAFOLD_IDLE_EXIT ?? "")) throw new TypeError("LUNAFOLD_IDLE_EXIT must be a whole number of seconds");
  const router = env.LUNAFOLD_ROUTER_URL;
  let url: URL | undefined;
  try {
    url = router === undefined ? undefined : new URL(router);
  } catch {
    url = undefined;
  }
  if (!url || url.protocol !== "https:" || url.username || url.password || url.search || url.hash || !["", "/"].includes(url.pathname)) {
    throw new TypeError("LUNAFOLD_ROUTER_URL must be https://<host>");
  }
}

/**
 * App secrets (machine.md §3.3): exactly one agent credential, so setting one deletes the other (null); values never
 * appear in errors. Returns the secrets version for `min_secrets_version`.
 */
export async function setFlySecrets(api: FlyApi, app: string, values: Record<string, string>): Promise<number> {
  const what = "set the app secrets";
  const update: Record<string, string | null> = {};
  for (const [name, value] of Object.entries(values)) {
    if (!/^[A-Za-z0-9_]+$/.test(name)) throw new TypeError(`invalid secret name ${JSON.stringify(name)}`);
    if (typeof value !== "string" || value === "") throw new TypeError(`secret ${name} needs a non-empty string value`);
    update[name] = value;
  }
  const given = CREDENTIALS.filter((c) => c in values);
  if (given.length > 1) throw new TypeError("set exactly one agent credential: CLAUDE_CODE_OAUTH_TOKEN or ANTHROPIC_API_KEY");
  for (const other of CREDENTIALS) if (given.length === 1 && !given.includes(other)) update[other] = null;
  if (Object.keys(update).length === 0) throw new TypeError("no secrets to set");
  const res = await api.call({ method: "POST", path: `/apps/${encodeURIComponent(app)}/secrets`, action: "secrets", what, body: { values: update } });
  if (!isObject(res.body) || typeof res.body.version !== "number") throw malformed(what, "expected a secrets version");
  return res.body.version;
}

/** One app-scoped deploy token with an explicit expiry (machine.md §3.1, SEC-12). Never logged or stored here. */
export async function mintFlyDeployToken(api: FlyApi, app: string, expiryHours: number): Promise<string> {
  const what = "mint the deploy token";
  if (!Number.isInteger(expiryHours) || expiryHours < 1) throw new RangeError("expiryHours must be a whole number ≥ 1");
  const res = await api.call({ method: "POST", path: `/apps/${encodeURIComponent(app)}/deploy_token`, action: "deploy_token", what, body: { expiry: `${expiryHours}h` } });
  if (!isObject(res.body) || typeof res.body.token !== "string" || res.body.token === "") throw malformed(what, "expected a token");
  return res.body.token;
}

function num(x: unknown): number {
  return typeof x === "number" && Number.isFinite(x) ? x : 0;
}

function greatCircleKm(lat1: number, lon1: number, lat2: number, lon2: number): number {
  const rad = Math.PI / 180;
  const dLat = (lat2 - lat1) * rad;
  const dLon = (lon2 - lon1) * rad;
  const a = Math.sin(dLat / 2) ** 2 + Math.cos(lat1 * rad) * Math.cos(lat2 * rad) * Math.sin(dLon / 2) ** 2;
  return 2 * 6371 * Math.asin(Math.min(1, Math.sqrt(a)));
}
