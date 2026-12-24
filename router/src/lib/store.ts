// Where the contents of files are (state.md §2), by LUNAFOLD_STORAGE: the router's own storage (do, src/blobs/), a bucket
// behind the R2 binding (r2), or behind any S3 API through aws4fetch (s3).
import { AwsClient } from "aws4fetch";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { MovingStore } from "../blobs/moving.ts";
import { OwnStore } from "../blobs/own.ts";
import type { Env } from "../env.ts";
import { control, unwrap } from "../worker/rpc.ts";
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
  putBlob(sha256: string, bytes: Uint8Array, keep?: boolean): Promise<{ existed: boolean }>;
  put(key: string, body: string | Uint8Array): Promise<void>;
  list(prefix: string, cursor: string | null, limit: number): Promise<{ objects: StoredObject[]; cursor: string | null }>;
  /** Throws `KeptObjects` when only some of them are gone. */
  delete(keys: string[]): Promise<void>;
  /** Many at once, answered in their order, where the store has a call for it; else the caller goes one by one. */
  heads?(keys: string[]): Promise<(StoredObject | null)[]>;
  putBlobs?(blobs: { sha256: string; bytes: Uint8Array }[], keep?: boolean): Promise<("stored" | "existed" | "digest_mismatch")[]>;
  /** Whole objects, all in memory at once: the caller bounds their sizes. Null for one that is gone. */
  getAll?(objects: StoredObject[]): Promise<(Uint8Array | null)[]>;
  /** The bytes this store takes, exactly; absent where only an estimate exists. */
  used?(): Promise<number>;
  /** The sizes of the blobs that the own storage took through this object; absent for a bucket alone. */
  readonly took?: number[];
}

/** A deletion that took all of its objects but these. */
export class KeptObjects extends FilesError {
  constructor(
    code: string,
    readonly keys: string[],
  ) {
    super("unavailable", `storage kept an object: ${code}`);
  }
}

export const blobKey = (sha256: string) => `blobs/${sha256}`;

const unescapeXml = (s: string) => s.replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&quot;/g, '"').replace(/&apos;/g, "'").replace(/&amp;/g, "&");

export const digestMismatch = (sha256: string) => new FilesError("digest_mismatch", "the bytes do not hash to the blob name", { sha256 });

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
      return { existed: put === null };
    } catch (err) {
      const text = String((err as Error)?.message ?? err);
      if (/10037|digest|checksum|sha-?256/i.test(text)) throw digestMismatch(sha256);
      if (/10058/.test(text) && (await this.head(key)) !== null) return { existed: true };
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

/**
 * The client sends a request that got a 5xx or a 429 again by itself, up to 10 times. A deletion (the one POST) goes once:
 * one that failed may still land, and the hub waits for that only when it hears of it (state.md §7.4).
 */
class S3Client extends AwsClient {
  override async fetch(...[url, init]: Parameters<AwsClient["fetch"]>): Promise<Response> {
    return init?.method === "POST" ? fetch(await this.sign(url, init)) : super.fetch(url, init);
  }
}

class S3Store implements BlobStore {
  private readonly client: AwsClient;
  private readonly base: string;

  constructor(env: Env) {
    if (!env.S3_ENDPOINT || !env.S3_BUCKET || !env.S3_ACCESS_KEY_ID || !env.S3_SECRET_ACCESS_KEY) {
      throw new FilesError("internal", "S3 storage is not configured");
    }
    this.client = new S3Client({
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

  /**
   * One call and its whole answer, for all that the cleanup waits for. A service that never answers would hold the alarm
   * until the platform ends it after 15 minutes, and the object with every connection too (state.md §7.4).
   */
  private async ask(url: string, init: RequestInit): Promise<{ r: Response; text: string }> {
    const stop = new AbortController();
    const timer = setTimeout(() => stop.abort(), DEFAULTS.s3TimeoutMs);
    try {
      const r = await this.client.fetch(url, { ...init, signal: stop.signal });
      return { r, text: await r.text() };
    } catch (err) {
      throw stop.signal.aborted ? new FilesError("unavailable", "storage does not answer") : err;
    } finally {
      clearTimeout(timer);
    }
  }

  async head(key: string): Promise<StoredObject | null> {
    const { r } = await this.ask(this.url(key), { method: "HEAD" });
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
    if (r.status === 412) return { existed: true };
    if (!r.ok) throw new FilesError("unavailable", `storage answered ${r.status}`);
    return { existed: false };
  }

  async put(key: string, body: string | Uint8Array): Promise<void> {
    const { r } = await this.ask(this.url(key), { method: "PUT", body });
    if (!r.ok) throw new FilesError("unavailable", `storage answered ${r.status}`);
  }

  async list(prefix: string, cursor: string | null, limit: number) {
    const q = new URLSearchParams({ "list-type": "2", prefix, "max-keys": String(limit) });
    if (cursor !== null) q.set("continuation-token", cursor);
    const { r, text: xml } = await this.ask(`${this.base}?${q}`, { method: "GET" });
    if (!r.ok) throw new FilesError("unavailable", `storage answered ${r.status}`);
    const objects: StoredObject[] = [];
    for (const m of xml.matchAll(/<Contents>([\s\S]*?)<\/Contents>/g)) {
      const body = m[1]!;
      const key = /<Key>([\s\S]*?)<\/Key>/.exec(body)?.[1] ?? "";
      objects.push({
        key: unescapeXml(key),
        size: Number(/<Size>(\d+)<\/Size>/.exec(body)?.[1] ?? 0),
        uploaded: Date.parse(/<LastModified>([^<]+)<\/LastModified>/.exec(body)?.[1] ?? ""),
      });
    }
    const truncated = /<IsTruncated>true<\/IsTruncated>/.test(xml);
    const next = /<NextContinuationToken>([^<]+)<\/NextContinuationToken>/.exec(xml)?.[1] ?? null;
    return { objects, cursor: truncated ? next : null };
  }

  /** `DeleteObjects`, 1,000 keys a request: a request for each key would hold a large cleanup for minutes. */
  async delete(keys: string[]): Promise<void> {
    for (let i = 0; i < keys.length; i += 1000) {
      const objects = keys.slice(i, i + 1000).map((key) => `<Object><Key>${key.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;")}</Key></Object>`);
      const body = new TextEncoder().encode(`<Delete xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Quiet>true</Quiet>${objects.join("")}</Delete>`);
      // S3 takes this request only with a checksum of its body.
      const md5 = btoa(String.fromCharCode(...new Uint8Array(await crypto.subtle.digest("MD5", body))));
      const { r, text: answer } = await this.ask(`${this.base}?delete`, { method: "POST", body, headers: { "Content-Type": "application/xml", "Content-MD5": md5 } });
      if (!r.ok) throw new FilesError("unavailable", `storage answered ${r.status}`);
      // It answers 200 also when it kept some of them, and names those. A key that is not there counts as deleted.
      const errors = [...answer.matchAll(/<Error>[\s\S]*?<\/Error>/g)].map(([e]) => (tag: string) => unescapeXml(new RegExp(`<${tag}>([\\s\\S]*?)</${tag}>`).exec(e)?.[1] ?? ""));
      if (errors.length > 0) {
        const kept = errors.map((e) => e("Key"));
        // An error that names no object is about the whole request.
        throw new KeptObjects(errors[0]!("Code"), kept.includes("") ? keys.slice(i) : [...kept, ...keys.slice(i + 1000)]);
      }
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
  if (env.LUNAFOLD_STORAGE === "do") {
    if (env.BLOBS === undefined) throw new FilesError("internal", "the BLOBS binding is missing");
    return new OwnStore(env.BLOBS);
  }
  const bucket = env.LUNAFOLD_STORAGE === "s3" ? new S3Store(env) : r2Store(env);
  if (env.BLOBS === undefined) return bucket;
  return new MovingStore(bucket, new OwnStore(env.BLOBS, true), () => unwrap(control(env).bucketRefused()));
}

function r2Store(env: Env): BlobStore {
  if (env.BUCKET === undefined) throw new FilesError("internal", "the BUCKET binding is missing");
  return new R2Store(env.BUCKET);
}
