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
const ABOUT = { version: "1.2.3", workspace: "my notes", madeOn: "MacBook-Pro", installSha256: "d".repeat(64) };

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
    ["r2", "fd323196832d5cb1816772e64c5bb5db3248a837ecccbb417585af73097af7f0", "35fafbc4fd3a906f13a1f481d7b41ffaced065d4a69dc6d7c5bb171833eadffa"],
    ["s3", "7f8f3ba715be5d4ec42086055c792eaa0802ba3bfd7377d16b16b84105659661", "56973862ecbdaadaa695a738a71c6d6029f9dadf7d129243ad2854d568a3ac46"],
  ] as const)("%s without the own storage: the hash of before, so no hub is deployed again", (storage, first, all) => {
    const hashes = HUBS.map((hub) => {
      const config = withParts(hub, storage, false);
      // It changes with each version, and that is an upload anyway.
      delete (config.vars as Record<string, string>).LUNAFOLD_HUB_VERSION;
      return configSha256(config);
    });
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
