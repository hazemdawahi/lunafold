import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, join } from "node:path";
import { Ajv } from "ajv";
import { describe, expect, it } from "vitest";
import type { StorageKind } from "../../src/contract.ts";
import { storageParts } from "../../src/lib/storage-config.ts";
import { buildWranglerConfig, configSha256, type WorkerConfigParams, type WorkerMachine } from "../../src/lib/wrangler-config.ts";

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

type Hub = Omit<WorkerConfigParams, "storage" | "ownStorage">;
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

const withParts = (hub: Hub, storage: StorageKind, ownStorage: boolean) => buildWranglerConfig({ ...hub, storage, ownStorage });

describe("what wrangler.json says about the storage", () => {
  // The hashes of these 12 hubs from before a hub could have its own storage. With another one every hub that is there
  // would be deployed again. A change of the template on purpose changes them.
  it.each([
    ["r2", "630915c5128217801de65a7008a8343841f7a079c29c395531a26257ab7f8edf", "30349f98118e468582ecedfd729640bd177c9ab7526e642f48b035266d3fbccb"],
    ["s3", "1237218992cb21c95802d81c79812aa016599d80b9b80af33dc54b3d556188bb", "9c90d9abdc39b2d1310bc76ea0a8fcd6666dc9de55b2d2f8a4a7315a6ff69a64"],
  ] as const)("%s without the own storage: the hash of before, so no hub is deployed again", (storage, first, all) => {
    const hashes = HUBS.map((hub) => configSha256(withParts(hub, storage, false)));
    expect(hashes[0]).toBe(first);
    expect(createHash("sha256").update(hashes.join("\n")).digest("hex")).toBe(all);
  });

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
