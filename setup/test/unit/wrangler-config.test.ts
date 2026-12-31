import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { join, dirname } from "node:path";
import { Ajv } from "ajv";
import { describe, expect, it } from "vitest";
import { buildWranglerConfig, configSha256, type WorkerConfigParams } from "../../src/lib/wrangler-config.ts";
import { DEFAULTS } from "../../src/contract.ts";

// The JSON schema shipped with the pinned wrangler (definitions.RawConfig is the wrangler.json shape).
const require = createRequire(import.meta.url);
const schemaPath = join(dirname(require.resolve("wrangler/package.json")), "config-schema.json");
const schema = JSON.parse(readFileSync(schemaPath, "utf8")) as Record<string, unknown>;
const validate = new Ajv({ strict: false, allErrors: true }).compile({ ...schema, $ref: "#/definitions/RawConfig" });

const IMAGE = `ghcr.io/hazemdawahi/lunafold-machine:1.2.3@sha256:${"c".repeat(64)}`;

const base: WorkerConfigParams = {
  version: "1.2.3",
  workerName: "lunafold",
  accountId: "0123456789abcdef0123456789abcdef",
  plan: "paid",
  host: "lunafold.owner.workers.dev",
  customDomain: false,
  storage: "r2",
  bucketName: "lunafold-abc123",
  ownStorage: false,
  machine: { provider: "fly", app: "lunafold-abc123", machineId: "e2865013d47e18", region: "iad", flyPlan: "paid", image: IMAGE },
  workspace: "my notes",
  madeOn: "MacBook-Pro",
  installSha256: "d".repeat(64),
};

const variants: [string, WorkerConfigParams][] = [
  ["paid, Fly, r2", base],
  ["free, own machine", { ...base, plan: "free", machine: { provider: "own", image: IMAGE } }],
  ["no machine, s3 storage", { ...base, machine: { provider: "none", image: IMAGE }, storage: "s3" }],
  ["custom domain", { ...base, host: "files.example.com", customDomain: true }],
];

describe("wrangler.json (config.md §4)", () => {
  it.each(variants)("%s: valid for wrangler 4.175.0", (_name, p) => {
    const config = buildWranglerConfig(p);
    const ok = validate(config);
    expect(validate.errors ?? []).toEqual([]);
    expect(ok).toBe(true);
  });

  it("the schema check is real: unknown keys and wrong types fail", () => {
    expect(validate({ ...buildWranglerConfig(base), not_a_key: 1 })).toBe(false);
    expect(validate({ ...buildWranglerConfig(base), workers_dev: "yes" })).toBe(false);
  });

  it("matches the template for a paid Fly deployment", () => {
    expect(buildWranglerConfig(base)).toEqual({
      name: "lunafold",
      main: "worker.js",
      no_bundle: true,
      find_additional_modules: false,
      compatibility_date: "2026-12-10",
      compatibility_flags: ["nodejs_compat"],
      account_id: base.accountId,
      workers_dev: true,
      preview_urls: false,
      routes: [],
      durable_objects: { bindings: [{ name: "CONTROL", class_name: "Control" }] },
      migrations: [{ tag: "v1", new_sqlite_classes: ["Control"] }],
      r2_buckets: [{ binding: "BUCKET", bucket_name: "lunafold-abc123" }],
      assets: {
        directory: "./web",
        binding: "ASSETS",
        not_found_handling: "none",
        run_worker_first: ["/v1/*", "/dav", "/dav/*", "/share-target"],
      },
      vars: {
        LUNAFOLD_PLAN: "paid",
        LUNAFOLD_HUB_VERSION: "1.2.3",
        LUNAFOLD_ORIGIN: "https://lunafold.owner.workers.dev",
        LUNAFOLD_RP_ID: "lunafold.owner.workers.dev",
        LUNAFOLD_STORAGE: "r2",
        LUNAFOLD_MACHINE_PROVIDER: "fly",
        LUNAFOLD_WORKSPACE: "my notes",
        LUNAFOLD_MADE_ON: "MacBook-Pro",
        LUNAFOLD_INSTALL_SHA256: "d".repeat(64),
        FLY_APP_NAME: "lunafold-abc123",
        FLY_MACHINE_ID: "e2865013d47e18",
        FLY_REGION: "iad",
        FLY_PLAN: "paid",
        LUNAFOLD_MACHINE_IMAGE: IMAGE,
      },
      secrets: { required: ["LUNAFOLD_BOOTSTRAP_SHA256", "FLY_API_TOKEN"] },
      limits: { cpu_ms: DEFAULTS.workerCpuMs, subrequests: DEFAULTS.workerSubrequests },
      observability: { enabled: true, logs: { invocation_logs: false }, traces: { enabled: false } },
    });
  });

  it("LUNAFOLD_MACHINE_IMAGE: the pinned reference, also without a machine, for one that is added later (SEC-12)", () => {
    const vars = (p: WorkerConfigParams) => buildWranglerConfig(p).vars as Record<string, string>;
    for (const provider of ["own", "none"] as const) expect(vars({ ...base, machine: { provider, image: IMAGE } }).LUNAFOLD_MACHINE_IMAGE).toBe(IMAGE);
    // A checkout that was given no image knows none.
    expect(vars({ ...base, machine: { provider: "none" } })).not.toHaveProperty("LUNAFOLD_MACHINE_IMAGE");
  });

  it("the switch for sessions of our own is there only with them, and without them the config is the same to the byte", () => {
    const { vars, ...rest } = buildWranglerConfig(base);
    expect(buildWranglerConfig({ ...base, sessions: true })).toEqual({ ...rest, vars: { ...(vars as object), LUNAFOLD_SESSIONS: "on" } });
    expect(validate(buildWranglerConfig({ ...base, sessions: true }))).toBe(true);
    expect(JSON.stringify(buildWranglerConfig({ ...base, sessions: false }))).toBe(JSON.stringify(buildWranglerConfig(base)));
    expect(vars).not.toHaveProperty("LUNAFOLD_SESSIONS");
  });

  it("free plan: no limits block; custom domain: a custom_domain route; s3: endpoint vars and no binding", () => {
    expect(buildWranglerConfig({ ...base, plan: "free" })).not.toHaveProperty("limits");
    expect(buildWranglerConfig({ ...base, host: "files.example.com", customDomain: true }).routes).toEqual([
      { pattern: "files.example.com", custom_domain: true },
    ]);
    const s3 = buildWranglerConfig({ ...base, storage: "s3" });
    expect(s3).not.toHaveProperty("r2_buckets");
    expect(s3.vars).toMatchObject({
      S3_ENDPOINT: `https://${base.accountId}.r2.cloudflarestorage.com`,
      S3_BUCKET: "lunafold-abc123",
      S3_REGION: "auto",
    });
  });

  it("required secrets follow the machine and storage", () => {
    const required = (p: Partial<WorkerConfigParams>) => (buildWranglerConfig({ ...base, ...p }).secrets as { required: string[] }).required;
    expect(required({ machine: { provider: "own", image: IMAGE }, storage: "r2" })).toEqual(["LUNAFOLD_BOOTSTRAP_SHA256"]);
    expect(required({ machine: { provider: "own", image: IMAGE }, storage: "do", ownStorage: true })).toEqual(["LUNAFOLD_BOOTSTRAP_SHA256"]);
    expect(required({ machine: { provider: "none" }, storage: "s3" })).toEqual([
      "LUNAFOLD_BOOTSTRAP_SHA256",
      "S3_ACCESS_KEY_ID",
      "S3_SECRET_ACCESS_KEY",
    ]);
  });

  it("the config hash changes with the config", () => {
    expect(configSha256(buildWranglerConfig(base))).toMatch(/^[0-9a-f]{64}$/);
    expect(configSha256(buildWranglerConfig(base))).not.toBe(configSha256(buildWranglerConfig({ ...base, plan: "free" })));
  });
});
