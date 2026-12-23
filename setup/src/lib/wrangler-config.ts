// wrangler.json generated from the template of config.md §4.
import { createHash } from "node:crypto";
import { COMPATIBILITY_DATE, RUN_WORKER_FIRST } from "../constants.ts";
import { DEFAULTS, type Plan } from "../contract.ts";
import type { Storage } from "../state.ts";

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
  storage: Storage;
  bucketName: string;
  machine: WorkerMachine;
  /** The workspace's name, the computer that made the hub, and the SHA-256 of the packed deploy/install.sh (D-637). */
  workspace: string;
  madeOn: string;
  installSha256: string;
}

export const WORKER_MAIN = "worker.js";
export const WORKER_ASSETS_DIR = "web";

/** Secrets the Worker cannot start without (`secrets.required`). */
export function requiredSecrets(p: Pick<WorkerConfigParams, "machine" | "storage">): string[] {
  const names = ["LUNAFOLD_BOOTSTRAP_SHA256"];
  if (p.machine.provider === "fly") names.push("FLY_API_TOKEN");
  if (p.storage === "s3") names.push("S3_ACCESS_KEY_ID", "S3_SECRET_ACCESS_KEY");
  return names;
}

export function buildWranglerConfig(p: WorkerConfigParams): Record<string, unknown> {
  const vars: Record<string, string> = {
    LUNAFOLD_PLAN: p.plan,
    LUNAFOLD_ORIGIN: `https://${p.host}`,
    LUNAFOLD_RP_ID: p.host,
    LUNAFOLD_STORAGE: p.storage,
    LUNAFOLD_MACHINE_PROVIDER: p.machine.provider,
    LUNAFOLD_WORKSPACE: p.workspace,
    LUNAFOLD_MADE_ON: p.madeOn,
    LUNAFOLD_INSTALL_SHA256: p.installSha256,
  };
  if (p.machine.provider === "fly") {
    vars.FLY_APP_NAME = p.machine.app;
    vars.FLY_MACHINE_ID = p.machine.machineId;
    vars.FLY_REGION = p.machine.region;
    vars.FLY_PLAN = p.machine.flyPlan;
  }
  if (p.machine.image !== undefined) vars.LUNAFOLD_MACHINE_IMAGE = p.machine.image;
  if (p.storage === "s3") {
    vars.S3_ENDPOINT = `https://${p.accountId}.r2.cloudflarestorage.com`;
    vars.S3_BUCKET = p.bucketName;
    vars.S3_REGION = "auto";
  }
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
    durable_objects: { bindings: [{ name: "CONTROL", class_name: "Control" }] },
    migrations: [{ tag: "v1", new_sqlite_classes: ["Control"] }],
  };
  if (p.storage === "r2") config.r2_buckets = [{ binding: "BUCKET", bucket_name: p.bucketName }];
  config.assets = {
    directory: `./${WORKER_ASSETS_DIR}`,
    binding: "ASSETS",
    not_found_handling: "single-page-application",
    run_worker_first: [...RUN_WORKER_FIRST],
  };
  config.vars = vars;
  config.secrets = { required: requiredSecrets(p) };
  if (p.plan === "paid") config.limits = { cpu_ms: DEFAULTS.workerCpuMs, subrequests: DEFAULTS.workerSubrequests };
  config.observability = { enabled: true, logs: { invocation_logs: false }, traces: { enabled: false } };
  return config;
}

export const configSha256 = (config: Record<string, unknown>): string =>
  createHash("sha256").update(JSON.stringify(config)).digest("hex");
