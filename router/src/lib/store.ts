// Bucket access (state.md §2): R2 binding, or any S3 API through aws4fetch when LUNAFOLD_STORAGE=s3.
import { AwsClient } from "aws4fetch";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import type { Env } from "../env.ts";
import { sha256Hex } from "./crypto.ts";

export interface StoredObject {
  key: string;
  size: number;
  uploaded: number;
}

export interface BlobStore {
  head(key: string): Promise<StoredObject | null>;
  /** Bytes of an object, optionally a range; null when absent. */
  get(key: string, range?: { offset: number; length: number }): Promise<{ body: ReadableStream<Uint8Array>; size: number } | null>;
  getText(key: string): Promise<string | null>;
  /** Create-only blob write with digest verification (state.md §2.2). */
  putBlob(sha256: string, bytes: Uint8Array): Promise<{ existed: boolean; uploaded: number | null }>;
  put(key: string, body: string | Uint8Array): Promise<void>;
  list(prefix: string, cursor: string | null, limit: number): Promise<{ objects: StoredObject[]; cursor: string | null }>;
  delete(keys: string[]): Promise<void>;
}

export const blobKey = (sha256: string) => `blobs/${sha256}`;

const digestMismatch = (sha256: string) => new FilesError("digest_mismatch", "the bytes do not hash to the blob name", { sha256 });

class R2Store implements BlobStore {
  constructor(private readonly bucket: R2Bucket) {}

  async head(key: string): Promise<StoredObject | null> {
    const o = await this.bucket.head(key);
    return o === null ? null : { key, size: o.size, uploaded: o.uploaded.getTime() };
  }

  async get(key: string, range?: { offset: number; length: number }) {
    const o = await this.bucket.get(key, range === undefined ? undefined : { range: { offset: range.offset, length: range.length } });
    if (o === null) return null;
    return { body: o.body as ReadableStream<Uint8Array>, size: o.size };
  }

  async getText(key: string): Promise<string | null> {
    const o = await this.bucket.get(key);
    return o === null ? null : await o.text();
  }

  async putBlob(sha256: string, bytes: Uint8Array) {
    const key = blobKey(sha256);
    try {
      const put = await this.bucket.put(key, bytes, { sha256, onlyIf: new Headers({ "If-None-Match": "*" }) });
      if (put === null) {
        const h = await this.head(key);
        return { existed: true, uploaded: h?.uploaded ?? null };
      }
      return { existed: false, uploaded: put.uploaded.getTime() };
    } catch (err) {
      const text = String((err as Error)?.message ?? err);
      if (/10037|digest|checksum|sha-?256/i.test(text)) throw digestMismatch(sha256);
      if (/10058/.test(text)) {
        const h = await this.head(key);
        if (h !== null) return { existed: true, uploaded: h.uploaded };
      }
      throw err;
    }
  }

  async put(key: string, body: string | Uint8Array): Promise<void> {
    await this.bucket.put(key, body);
  }

  async list(prefix: string, cursor: string | null, limit: number) {
    const r = await this.bucket.list(cursor === null ? { prefix, limit } : { prefix, limit, cursor });
    return {
      objects: r.objects.map((o) => ({ key: o.key, size: o.size, uploaded: o.uploaded.getTime() })),
      cursor: r.truncated ? r.cursor : null,
    };
  }

  async delete(keys: string[]): Promise<void> {
    for (let i = 0; i < keys.length; i += 1000) await this.bucket.delete(keys.slice(i, i + 1000));
  }
}

class S3Store implements BlobStore {
  private readonly client: AwsClient;
  private readonly base: string;

  constructor(env: Env) {
    if (!env.S3_ENDPOINT || !env.S3_BUCKET || !env.S3_ACCESS_KEY_ID || !env.S3_SECRET_ACCESS_KEY) {
      throw new FilesError("internal", "S3 storage is not configured");
    }
    this.client = new AwsClient({
      accessKeyId: env.S3_ACCESS_KEY_ID,
      secretAccessKey: env.S3_SECRET_ACCESS_KEY,
      service: "s3",
      region: env.S3_REGION ?? "auto",
    });
    this.base = `${env.S3_ENDPOINT.replace(/\/+$/, "")}/${encodeURIComponent(env.S3_BUCKET)}`;
  }

  private url(key: string): string {
    return `${this.base}/${key.split("/").map(encodeURIComponent).join("/")}`;
  }

  async head(key: string): Promise<StoredObject | null> {
    const r = await this.client.fetch(this.url(key), { method: "HEAD" });
    if (r.status === 404) return null;
    if (!r.ok) throw new FilesError("unavailable", `storage answered ${r.status}`);
    const lm = r.headers.get("Last-Modified");
    return { key, size: Number(r.headers.get("Content-Length") ?? 0), uploaded: lm === null ? 0 : Date.parse(lm) };
  }

  async get(key: string, range?: { offset: number; length: number }) {
    const headers = range === undefined ? undefined : { Range: `bytes=${range.offset}-${range.offset + range.length - 1}` };
    const r = await this.client.fetch(this.url(key), headers === undefined ? { method: "GET" } : { method: "GET", headers });
    if (r.status === 404) return null;
    if (!r.ok || r.body === null) throw new FilesError("unavailable", `storage answered ${r.status}`);
    const total = /\/(\d+)$/.exec(r.headers.get("Content-Range") ?? "")?.[1];
    return { body: r.body, size: Number(total ?? r.headers.get("Content-Length") ?? 0) };
  }

  async getText(key: string): Promise<string | null> {
    const g = await this.get(key);
    return g === null ? null : await new Response(g.body).text();
  }

  async putBlob(sha256: string, bytes: Uint8Array) {
    // The S3 path verifies the digest itself (R2 bindings do it natively).
    if ((await sha256Hex(bytes)) !== sha256) throw digestMismatch(sha256);
    const r = await this.client.fetch(this.url(blobKey(sha256)), { method: "PUT", body: bytes, headers: { "If-None-Match": "*" } });
    if (r.status === 412) {
      const h = await this.head(blobKey(sha256));
      return { existed: true, uploaded: h?.uploaded ?? null };
    }
    if (!r.ok) throw new FilesError("unavailable", `storage answered ${r.status}`);
    return { existed: false, uploaded: Date.now() };
  }

  async put(key: string, body: string | Uint8Array): Promise<void> {
    const r = await this.client.fetch(this.url(key), { method: "PUT", body });
    if (!r.ok) throw new FilesError("unavailable", `storage answered ${r.status}`);
  }

  async list(prefix: string, cursor: string | null, limit: number) {
    const q = new URLSearchParams({ "list-type": "2", prefix, "max-keys": String(limit) });
    if (cursor !== null) q.set("continuation-token", cursor);
    const r = await this.client.fetch(`${this.base}?${q}`, { method: "GET" });
    if (!r.ok) throw new FilesError("unavailable", `storage answered ${r.status}`);
    const xml = await r.text();
    const objects: StoredObject[] = [];
    for (const m of xml.matchAll(/<Contents>([\s\S]*?)<\/Contents>/g)) {
      const body = m[1]!;
      const key = /<Key>([\s\S]*?)<\/Key>/.exec(body)?.[1] ?? "";
      objects.push({
        key: key.replace(/&amp;/g, "&").replace(/&lt;/g, "<").replace(/&gt;/g, ">"),
        size: Number(/<Size>(\d+)<\/Size>/.exec(body)?.[1] ?? 0),
        uploaded: Date.parse(/<LastModified>([^<]+)<\/LastModified>/.exec(body)?.[1] ?? ""),
      });
    }
    const truncated = /<IsTruncated>true<\/IsTruncated>/.test(xml);
    const next = /<NextContinuationToken>([^<]+)<\/NextContinuationToken>/.exec(xml)?.[1] ?? null;
    return { objects, cursor: truncated ? next : null };
  }

  async delete(keys: string[]): Promise<void> {
    for (const key of keys) {
      const r = await this.client.fetch(this.url(key), { method: "DELETE" });
      if (!r.ok && r.status !== 404) throw new FilesError("unavailable", `storage answered ${r.status}`);
    }
  }
}

let testStore: BlobStore | null = null;

/** Test seam: replaces the store for every caller in this isolate. */
export function setBlobStoreForTests(store: BlobStore | null): void {
  testStore = store;
}

export function blobStore(env: Env): BlobStore {
  if (testStore !== null) return testStore;
  if (env.LUNAFOLD_STORAGE === "s3") return new S3Store(env);
  if (env.BUCKET === undefined) throw new FilesError("internal", "the BUCKET binding is missing");
  return new R2Store(env.BUCKET);
}
