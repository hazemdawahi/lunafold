// Cloudflare REST API v4 (cloudflare.md §2, §5; endpoints and error codes as used by wrangler 4.175.0).
import { CLOUDFLARE_API_BASE } from "../constants.ts";
import { ApiError } from "../errors.ts";
import { asObject, asString, type FetchFn, isRetryableStatus, request, retryAfterMs } from "./http.ts";
import type { AccountWorker, CloudflareApi, R2Bucket, WorkerSettings, WorkerStorage, Zone } from "./types.ts";

/** Cloudflare error codes setup switches on. */
export const CF = {
  unauthorized: "10000",
  invalidName: "10005",
  /** "not found" for the workers subdomain and for scripts/services. */
  notFound: "10007",
  workerNotFound: "10090",
  /** "This Worker has no versions": an upload makes the name first, and one that was cut leaves it with nothing in it. */
  noVersions: "10222",
  subdomainUnavailable: "10031",
  subdomainAvailable: "10032",
  r2NotEntitled: "10042",
  bucketConflict: "10073",
} as const;

interface Envelope {
  success: boolean;
  result: unknown;
  result_info: unknown;
}

/** The bucket of a hub with these settings; null when they do not say. Its name was drawn, so it tells two hubs apart. */
export const bucketOf = ({ vars, bindings }: WorkerSettings): string | null =>
  bindings.find((b) => b.type === "r2_bucket" && b.name === "BUCKET")?.bucket ?? vars.S3_BUCKET ?? null;

/** Where a hub with these settings keeps its files; null when they do not say, or are not those of a hub. */
export function storageOf(its: WorkerSettings): WorkerStorage | null {
  const { LUNAFOLD_ORIGIN: origin, S3_BUCKET: s3, LUNAFOLD_STORAGE: said = s3 === undefined ? "r2" : "s3" } = its.vars;
  // A hub from before the variable has a bucket. A word that this version does not know says nothing.
  if (origin === undefined || (said !== "do" && said !== "r2" && said !== "s3")) return null;
  return { kind: said, bucket: bucketOf(its), own: its.bindings.some((b) => b.type === "durable_object_namespace" && b.name === "BLOBS") };
}

/** The most Workers that one page of the list holds. */
const WORKERS_PER_PAGE = 100;

export function cloudflareApi(fetchFn: FetchFn, token: string): CloudflareApi {
  const call = async (method: string, path: string, body?: unknown) => (await answer(method, path, body)).result ?? null;

  async function answer(method: string, path: string, body?: unknown): Promise<Partial<Envelope>> {
    const opts: { headers: Record<string, string>; body?: unknown } = { headers: { authorization: `Bearer ${token}` } };
    if (body !== undefined) opts.body = body;
    const res = await request(fetchFn, "cloudflare", method, `${CLOUDFLARE_API_BASE}${path}`, opts);
    const env = asObject(res.json) as Partial<Envelope> & { errors?: unknown };
    if (res.status >= 200 && res.status < 300 && env.success !== false) return env;
    const errors = Array.isArray(env.errors) ? env.errors.map(asObject) : [];
    const first = errors[0] ?? {};
    const code = first.code === undefined ? null : String(first.code);
    const message = asString(first.message) ?? `HTTP ${res.status}`;
    throw new ApiError(
      "cloudflare",
      res.status,
      code,
      `Cloudflare ${method} ${path.split("?")[0]}: ${message}`,
      isRetryableStatus(res.status),
      retryAfterMs(res.headers),
    );
  }
  const codeIs = (e: unknown, ...codes: string[]) => e instanceof ApiError && e.code !== null && codes.includes(e.code);
  const acct = (id: string) => `/accounts/${encodeURIComponent(id)}`;

  /** In Cloudflare's reference this call is "Legacy", with no end date; the pinned wrangler makes it at every deploy. */
  const settingsOf = (accountId: string, name: string) =>
    call("GET", `${acct(accountId)}/workers/scripts/${encodeURIComponent(name)}/settings`);

  async function workerSettings(accountId: string, name: string): Promise<WorkerSettings | null> {
    let bindings: Record<string, unknown>[];
    try {
      const r = asObject(await settingsOf(accountId, name));
      bindings = Array.isArray(r.bindings) ? r.bindings.map(asObject) : [];
    } catch (e) {
      // No such Worker, or no such call any more. A credential that may not ask stops setup: the answer is there.
      if (e instanceof ApiError && !e.retryable && e.status !== 401 && e.status !== 403) return null;
      throw e;
    }
    const settings: WorkerSettings = { vars: {}, bindings: [] };
    for (const b of bindings) {
      const [bindingName, type, bucket] = [asString(b.name), asString(b.type), asString(b.bucket_name)];
      if (bindingName === null || type === null) continue;
      if (type === "plain_text") settings.vars[bindingName] = asString(b.text) ?? "";
      else settings.bindings.push({ name: bindingName, type, ...(bucket === null ? {} : { bucket }) });
    }
    return settings;
  }

  return {
    async reached() {
      await call("GET", "/ips").catch((e: unknown) => {
        // Any answer is one.
        if (!(e instanceof ApiError) || e.status === 0) throw e;
      });
    },
    async listWorkers(accountId) {
      const all: AccountWorker[] = [];
      for (let page = 1; ; page++) {
        const { result, result_info: info } = await answer(
          "GET",
          `${acct(accountId)}/workers/workers?order_by=created_on&order=asc&per_page=${WORKERS_PER_PAGE}&page=${page}`,
        );
        const workers = Array.isArray(result) ? result.map(asObject) : [];
        for (const w of workers) {
          const name = asString(w.name);
          const createdAt = Date.parse(asString(w.created_on) ?? "");
          if (name !== null) all.push({ name, createdAt: Number.isNaN(createdAt) ? null : createdAt });
        }
        const pages = asObject(info).total_pages;
        if (workers.length === 0 || (typeof pages === "number" ? page >= pages : workers.length < WORKERS_PER_PAGE)) return all;
      }
    },
    workerSettings,
    async deleteWorker(accountId, name) {
      // `force`: its Durable Objects are its own, and go with it.
      await call("DELETE", `${acct(accountId)}/workers/scripts/${encodeURIComponent(name)}?force=true`);
    },
    async getWorkersSubdomain(accountId) {
      try {
        const r = asObject(await call("GET", `${acct(accountId)}/workers/subdomain`));
        return asString(r.subdomain);
      } catch (e) {
        if (codeIs(e, CF.notFound)) return null;
        throw e;
      }
    },
    async subdomainAvailable(accountId, name) {
      try {
        await call("GET", `${acct(accountId)}/workers/subdomains/${encodeURIComponent(name)}`);
        return true;
      } catch (e) {
        if (codeIs(e, CF.subdomainAvailable)) return true;
        if (codeIs(e, CF.subdomainUnavailable)) return false;
        throw e;
      }
    },
    async createWorkersSubdomain(accountId, name) {
      await call("PUT", `${acct(accountId)}/workers/subdomain`, { subdomain: name });
    },
    async workerExists(accountId, name) {
      try {
        await call("GET", `${acct(accountId)}/workers/services/${encodeURIComponent(name)}`);
      } catch (e) {
        if (codeIs(e, CF.notFound, CF.workerNotFound) || (e instanceof ApiError && e.status === 404)) return false;
        throw e;
      }
      try {
        await settingsOf(accountId, name);
      } catch (e) {
        if (codeIs(e, CF.noVersions)) return false;
        if (!(e instanceof ApiError) || e.retryable || e.status === 401) throw e;
      }
      return true;
    },
    async workerStorage(accountId, name) {
      const its = await workerSettings(accountId, name);
      return its === null ? null : storageOf(its);
    },
    async listBuckets(accountId) {
      const { buckets } = asObject(await call("GET", `${acct(accountId)}/r2/buckets`));
      const names = Array.isArray(buckets) ? buckets.map((b) => asString(asObject(b).name)) : [];
      return names.filter((n): n is string => n !== null).map((name) => ({ name }));
    },
    async createBucket(accountId, name) {
      try {
        await call("POST", `${acct(accountId)}/r2/buckets`, { name });
        return "created";
      } catch (e) {
        if (codeIs(e, CF.bucketConflict)) return "exists";
        throw e;
      }
    },
    async getBucket(accountId, name): Promise<R2Bucket | null> {
      try {
        const r = asObject(await call("GET", `${acct(accountId)}/r2/buckets/${encodeURIComponent(name)}`));
        return { name: asString(r.name) ?? name };
      } catch (e) {
        if (e instanceof ApiError && e.status === 404) return null;
        throw e;
      }
    },
    async getManagedDomain(accountId, bucket) {
      const r = asObject(await call("GET", `${acct(accountId)}/r2/buckets/${encodeURIComponent(bucket)}/domains/managed`));
      return { enabled: r.enabled === true, domain: asString(r.domain) };
    },
    async setManagedDomain(accountId, bucket, enabled) {
      await call("PUT", `${acct(accountId)}/r2/buckets/${encodeURIComponent(bucket)}/domains/managed`, { enabled });
    },
    async listBucketCustomDomains(accountId, bucket) {
      const r = asObject(await call("GET", `${acct(accountId)}/r2/buckets/${encodeURIComponent(bucket)}/domains/custom`));
      const domains = Array.isArray(r.domains) ? r.domains.map(asObject) : [];
      return domains.map((d) => asString(d.domain)).filter((d): d is string => d !== null);
    },
    async findZone(accountId, host): Promise<Zone | null> {
      // Same walk as wrangler's getZoneIdFromHost: drop leading labels until a zone matches.
      const pieces = host.toLowerCase().split(".");
      while (pieces.length > 1) {
        const name = pieces.join(".");
        const q = new URLSearchParams({ name, "account.id": accountId });
        const list = await call("GET", `/zones?${q.toString()}`);
        const first = Array.isArray(list) ? asObject(list[0]) : {};
        const id = asString(first.id);
        if (id !== null) return { id, name: asString(first.name) ?? name };
        pieces.shift();
      }
      return null;
    },
    async getAlwaysUseHttps(zoneId) {
      const r = asObject(await call("GET", `/zones/${encodeURIComponent(zoneId)}/settings/always_use_https`));
      return r.value === "on";
    },
    async setAlwaysUseHttps(zoneId) {
      await call("PATCH", `/zones/${encodeURIComponent(zoneId)}/settings/always_use_https`, { value: "on" });
    },
  };
}
