// Everything in wrangler.json (config.md §4) that depends on where a hub keeps the contents of files. Nothing calls this
// yet: buildWranglerConfig still writes r2 and s3 by itself.

/**
 * `do`: the hub's own storage, Durable Objects of the class `Blobs`, which an account without R2 has too. `r2`: a bucket
 * bound to the Worker. `s3`: a bucket behind R2's S3 API.
 */
export type StorageKind = "do" | "r2" | "s3";

export interface StorageParts {
  /** `LUNAFOLD_STORAGE`, then the `S3_*` of an s3 hub. */
  vars: Record<string, string>;
  durableObjects: { bindings: { name: string; class_name: string }[] };
  migrations: { tag: string; new_sqlite_classes: string[] }[];
  /** Only with r2. */
  r2Buckets?: { binding: string; bucket_name: string }[];
  /** Only with s3, else empty. */
  requiredSecrets: string[];
}

/**
 * `ownStorage`: the hub has the class `Blobs`, or gets it now. It stays true beside a bucket, for good: without the last
 * migration in the config wrangler sends all of them again, and Cloudflare refuses a class that is there.
 *
 * Setup deploys every hub again whose config has another hash (`configSha256`), and the hash sees the order of the keys.
 * So an r2 or s3 hub without `ownStorage` gets here what it always had. Its config has other variables between
 * `LUNAFOLD_STORAGE` and the `S3_*`: put `LUNAFOLD_STORAGE` in its place first, and assign `vars` where the `S3_*` stand.
 */
export function storageParts(p: { storage: StorageKind; accountId: string; bucketName?: string; ownStorage: boolean }): StorageParts {
  const parts: StorageParts = {
    vars: { LUNAFOLD_STORAGE: p.storage },
    durableObjects: { bindings: [{ name: "CONTROL", class_name: "Control" }] },
    migrations: [{ tag: "v1", new_sqlite_classes: ["Control"] }],
    requiredSecrets: [],
  };
  if (p.ownStorage) {
    parts.durableObjects.bindings.push({ name: "BLOBS", class_name: "Blobs" });
    parts.migrations.push({ tag: "v2", new_sqlite_classes: ["Blobs"] });
  }
  if (p.storage === "do") {
    if (!p.ownStorage) throw new Error("internal: storage do without its class");
    return parts;
  }
  if (!p.bucketName) throw new Error(`internal: storage ${p.storage} without a bucket name`);
  if (p.storage === "r2") {
    parts.r2Buckets = [{ binding: "BUCKET", bucket_name: p.bucketName }];
  } else {
    parts.vars.S3_ENDPOINT = `https://${p.accountId}.r2.cloudflarestorage.com`;
    parts.vars.S3_BUCKET = p.bucketName;
    parts.vars.S3_REGION = "auto";
    parts.requiredSecrets.push("S3_ACCESS_KEY_ID", "S3_SECRET_ACCESS_KEY");
  }
  return parts;
}
