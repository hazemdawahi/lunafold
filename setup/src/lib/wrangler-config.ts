// wrangler.json generated from the template of config.md §4.
import { createHash } from "node:crypto";
import { COMPATIBILITY_DATE, RUN_WORKER_FIRST } from "../constants.ts";
import { DEFAULTS, type Plan, type StorageKind } from "../contract.ts";
import { storageParts } from "./storage-config.ts";

/**
 * `image`: the expected machine image reference with digest, `LUNAFOLD_MACHINE_IMAGE` (SEC-12). Without a server it is
 * for the one that is added later; a dev mode that was given none has none.
 */
export type WorkerMachine =
  | { provider: "fly"; app: string; machineId: string; region: string; flyPlan: Plan; image: string }
  | { provider: "own"; image: string }
  | { provider: "none"; image?: string };

export interface WorkerConfigParams {
  workerName: string;
  accountId: string;
  plan: Plan;
  /** Router host: `<worker>.<subdomain>.workers.dev` or the custom domain. */
  host: string;
  customDomain: boolean;
  storage: StorageKind;
  /** Not with `do`. */
  bucketName?: string;
  /** The hub has the class of its own storage, or gets it now. */
  ownStorage: boolean;
  machine: WorkerMachine;
  /** The workspace's name, the computer that made the hub, and the SHA-256 of the packed deploy/install.sh (D-637). */
  workspace: string;
  madeOn: string;
  installSha256: string;
  /** The version that is uploaded: the next upload reads it at Cloudflare, not from the hub. */
  version: string;
  /** For tests: sessions of our own (config.md §3). The hub gets the variable only then. */
  sessions?: boolean;
}

export const WORKER_MAIN = "worker.js";
export const WORKER_ASSETS_DIR = "web";

export function buildWranglerConfig(p: WorkerConfigParams): Record<string, unknown> {
  const stored = storageParts(p);
  const vars: Record<string, string> = {
    LUNAFOLD_PLAN: p.plan,
    LUNAFOLD_ORIGIN: `https://${p.host}`,
    LUNAFOLD_RP_ID: p.host,
    LUNAFOLD_STORAGE: p.storage,
    LUNAFOLD_MACHINE_PROVIDER: p.machine.provider,
    LUNAFOLD_WORKSPACE: p.workspace,
    LUNAFOLD_MADE_ON: p.madeOn,
    LUNAFOLD_INSTALL_SHA256: p.installSha256,
    LUNAFOLD_HUB_VERSION: p.version,
  };
  if (p.machine.provider === "fly") {
    vars.FLY_APP_NAME = p.machine.app;
    vars.FLY_MACHINE_ID = p.machine.machineId;
    vars.FLY_REGION = p.machine.region;
    vars.FLY_PLAN = p.machine.flyPlan;
  }
  if (p.machine.image !== undefined) vars.LUNAFOLD_MACHINE_IMAGE = p.machine.image;
  Object.assign(vars, stored.vars);
  if (p.sessions === true) vars.LUNAFOLD_SESSIONS = "on";
  // The secrets that the Worker cannot start without.
  const required = ["LUNAFOLD_BOOTSTRAP_SHA256"];
  if (p.machine.provider === "fly") required.push("FLY_API_TOKEN");
  required.push(...stored.requiredSecrets);
  const config: Record<string, unknown> = {
    name: p.workerName,
    main: WORKER_MAIN,
    no_bundle: true,
    // Not in the template: without it wrangler uploads every file next to `main` (web/ included) as a module.
    find_additional_modules: false,
    compatibility_date: COMPATIBILITY_DATE,
    compatibility_flags: ["nodejs_compat"],
    account_id: p.accountId,
    workers_dev: true,
    preview_urls: false,
    routes: p.customDomain ? [{ pattern: p.host, custom_domain: true }] : [],
    durable_objects: stored.durableObjects,
    migrations: stored.migrations,
  };
  if (stored.r2Buckets !== undefined) config.r2_buckets = stored.r2Buckets;
  config.assets = {
    directory: `./${WORKER_ASSETS_DIR}`,
    binding: "ASSETS",
    // A name without a file goes to the Worker: a phone would keep a page that comes in the place of a script (D-1128).
    not_found_handling: "none",
    run_worker_first: [...RUN_WORKER_FIRST],
  };
  config.vars = vars;
  config.secrets = { required };
  if (p.plan === "paid") config.limits = { cpu_ms: DEFAULTS.workerCpuMs, subrequests: DEFAULTS.workerSubrequests };
  config.observability = { enabled: true, logs: { invocation_logs: false }, traces: { enabled: false } };
  return config;
}

export const configSha256 = (config: Record<string, unknown>): string =>
  createHash("sha256").update(JSON.stringify(config)).digest("hex");
