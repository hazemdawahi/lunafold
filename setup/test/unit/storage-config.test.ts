import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, join } from "node:path";
import { Ajv } from "ajv";
import { describe, expect, it } from "vitest";
import { type StorageKind, storageParts } from "../../src/lib/storage-config.ts";
import {
  buildWranglerConfig,
  configSha256,
  requiredSecrets,
  type WorkerConfigParams,
  type WorkerMachine,
} from "../../src/lib/wrangler-config.ts";

// The JSON schema shipped with the pinned wrangler, as in wrangler-config.test.ts.
const require = createRequire(import.meta.url);
const schemaPath = join(dirname(require.resolve("wrangler/package.json")), "config-schema.json");
const schema = JSON.parse(readFileSync(schemaPath, "utf8")) as Record<string, unknown>;
const validate = new Ajv({ strict: false, allErrors: true }).compile({ ...schema, $ref: "#/definitions/RawConfig" });

const IMAGE = `ghcr.io/hazemdawahi/lunafold-machine:1.2.3@sha256:${"c".repeat(64)}`;
const ACCOUNT = "0123456789abcdef0123456789abcdef";
const BUCKET = "lunafold-abc123";
const MACHINES: WorkerMachine[] = [
  { provider: "fly", app: "lunafold-abc123", machineId: "e2865013d47e18", region: "iad", flyPlan: "paid", image: IMAGE },
  { provider: "own", image: IMAGE },
  { provider: "none" },
];

/** What a hub says about itself: nothing of it depends on the storage. */
const ABOUT = { workspace: "my notes", madeOn: "MacBook-Pro", installSha256: "d".repeat(64) };

type Hub = Omit<WorkerConfigParams, "storage">;
/** Every hub that buildWranglerConfig can write, but for its storage. */
const HUBS: Hub[] = (["free", "paid"] as const).flatMap((plan) =>
  ["lunafold.owner.workers.dev", "files.example.com"].flatMap((host) =>
    MACHINES.map((machine) => ({
      workerName: "lunafold",
      accountId: ACCOUNT,
      plan,
      host,
      customDomain: host === "files.example.com",
      bucketName: BUCKET,
      machine,
      ...ABOUT,
    })),
  ),
);

/** Every storage, and whether the hub has the class of its own storage. */
const STORAGES: [StorageKind, boolean][] = [["do", true], ["r2", false], ["r2", true], ["s3", false], ["s3", true]];

/** wrangler.json with its storage from storageParts. Everything else is buildWranglerConfig's, in its place. */
function withParts(hub: Hub, storage: StorageKind, ownStorage: boolean) {
  const parts = storageParts({ storage, accountId: hub.accountId, bucketName: hub.bucketName, ownStorage });
  const config = buildWranglerConfig({ ...hub, storage: "r2" });
  Object.assign(config.vars as Record<string, string>, parts.vars);
  config.durable_objects = parts.durableObjects;
  config.migrations = parts.migrations;
  if (parts.r2Buckets !== undefined) config.r2_buckets = parts.r2Buckets;
  else delete config.r2_buckets;
  config.secrets = { required: [...requiredSecrets({ machine: hub.machine, storage: "r2" }), ...parts.requiredSecrets] };
  return config;
}

describe("what wrangler.json says about the storage", () => {
  it("r2 and s3 without the own storage: byte for byte buildWranglerConfig, so no hub is deployed again", () => {
    for (const hub of HUBS) {
      for (const storage of ["r2", "s3"] as const) {
        const today = buildWranglerConfig({ ...hub, storage });
        const config = withParts(hub, storage, false);
        expect(JSON.stringify(config)).toBe(JSON.stringify(today));
        expect(configSha256(config)).toBe(configSha256(today));
      }
    }
  });

  // Written out, because the test above proves nothing any more once buildWranglerConfig takes its storage from here.
  const CONTROL = `{"name":"CONTROL","class_name":"Control"}`;
  const V1 = `{"tag":"v1","new_sqlite_classes":["Control"]}`;
  const without = [`{"bindings":[${CONTROL}]}`, `[${V1}]`];
  const withOwn = [
    `{"bindings":[${CONTROL},{"name":"BLOBS","class_name":"Blobs"}]}`,
    `[${V1},{"tag":"v2","new_sqlite_classes":["Blobs"]}]`,
  ];
  const s3Vars =
    `{"LUNAFOLD_STORAGE":"s3","S3_ENDPOINT":"https://${ACCOUNT}.r2.cloudflarestorage.com",` + `"S3_BUCKET":"${BUCKET}","S3_REGION":"auto"}`;
  const s3Secrets = `["S3_ACCESS_KEY_ID","S3_SECRET_ACCESS_KEY"]`;
  const r2Buckets = `[{"binding":"BUCKET","bucket_name":"${BUCKET}"}]`;
  it.each([
    ["do", true, `{"LUNAFOLD_STORAGE":"do"}`, withOwn, undefined, "[]"],
    ["r2", false, `{"LUNAFOLD_STORAGE":"r2"}`, without, r2Buckets, "[]"],
    ["r2", true, `{"LUNAFOLD_STORAGE":"r2"}`, withOwn, r2Buckets, "[]"],
    ["s3", false, s3Vars, without, undefined, s3Secrets],
    ["s3", true, s3Vars, withOwn, undefined, s3Secrets],
  ] as const)("%s, own storage %s: exactly these parts", (storage, ownStorage, vars, [bindings, migrations], buckets, secrets) => {
    // The bucket's name is there for `do` too: a move that was begun has one before its hub has a bucket.
    const parts = storageParts({ storage, accountId: ACCOUNT, bucketName: BUCKET, ownStorage });
    const { vars: v, durableObjects, migrations: m, r2Buckets: b, requiredSecrets: s } = parts;
    expect([v, durableObjects, m, b, s].map((part) => JSON.stringify(part))).toEqual([vars, bindings, migrations, buckets, secrets]);
    expect("r2Buckets" in parts).toBe(buckets !== undefined);
  });

  it("every storage on every hub is valid for wrangler 4.175.0", () => {
    for (const hub of HUBS) {
      for (const [storage, ownStorage] of STORAGES) {
        validate(withParts(hub, storage, ownStorage));
        expect(validate.errors ?? [], `${storage}, own storage ${ownStorage}, ${hub.machine.provider}`).toEqual([]);
      }
    }
  });

  it("the schema check is real: a made-up key or a missing one in these parts fails", () => {
    const config = withParts(HUBS[0] as Hub, "do", true);
    const blobs = { name: "BLOBS", class_name: "Blobs" };
    expect(validate(config)).toBe(true);
    expect(validate({ ...config, durable_objects: { bindings: [{ ...blobs, not_a_key: 1 }] } })).toBe(false);
    expect(validate({ ...config, durable_objects: { bindings: [{ name: "BLOBS" }] } })).toBe(false);
    expect(validate({ ...config, migrations: [{ tag: "v2", not_a_key: ["Blobs"] }] })).toBe(false);
  });

  it("stops at what only a mistake in setup can ask for", () => {
    const accountId = ACCOUNT;
    expect(() => storageParts({ storage: "do", accountId, ownStorage: false })).toThrow("storage do without its class");
    for (const storage of ["r2", "s3"] as const) {
      for (const ownStorage of [false, true]) {
        for (const bucketName of [undefined, ""]) {
          expect(() => storageParts({ storage, accountId, bucketName, ownStorage })).toThrow(`storage ${storage} without a bucket name`);
        }
      }
    }
  });
});
