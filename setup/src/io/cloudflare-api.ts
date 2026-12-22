// Cloudflare REST API v4 (cloudflare.md §2, §5; endpoints and error codes as used by wrangler 4.175.0).
import { CLOUDFLARE_API_BASE } from "../constants.ts";
import { ApiError } from "../errors.ts";
import { asObject, asString, type FetchFn, isRetryableStatus, request, retryAfterMs } from "./http.ts";
import type { CloudflareApi, R2Bucket, Zone } from "./types.ts";

/** Cloudflare error codes setup switches on. */
export const CF = {
  unauthorized: "10000",
  invalidName: "10005",
  /** "not found" for the workers subdomain and for scripts/services. */
  notFound: "10007",
  workerNotFound: "10090",
  subdomainUnavailable: "10031",
  subdomainAvailable: "10032",
  r2NotEntitled: "10042",
  bucketConflict: "10073",
} as const;

interface Envelope {
  success: boolean;
  result: unknown;
}

export function cloudflareApi(fetchFn: FetchFn, token: string): CloudflareApi {
  async function call(method: string, path: string, body?: unknown): Promise<unknown> {
    const opts: { headers: Record<string, string>; body?: unknown } = { headers: { authorization: `Bearer ${token}` } };
    if (body !== undefined) opts.body = body;
    const res = await request(fetchFn, "cloudflare", method, `${CLOUDFLARE_API_BASE}${path}`, opts);
    const env = asObject(res.json) as Partial<Envelope> & { errors?: unknown };
    if (res.status >= 200 && res.status < 300 && env.success !== false) return env.result ?? null;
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

  return {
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
        return true;
      } catch (e) {
        if (codeIs(e, CF.notFound, CF.workerNotFound) || (e instanceof ApiError && e.status === 404)) return false;
        throw e;
      }
    },
    async workerBucket(accountId, name) {
      // In Cloudflare's reference this call is "Legacy", with no end date; the pinned wrangler makes it at every deploy.
      try {
        const r = asObject(await call("GET", `${acct(accountId)}/workers/scripts/${encodeURIComponent(name)}/settings`));
        const bindings = Array.isArray(r.bindings) ? r.bindings.map(asObject) : [];
        const find = (type: string, binding: string) => bindings.find((b) => b.type === type && b.name === binding);
        return asString(find("r2_bucket", "BUCKET")?.bucket_name) ?? asString(find("plain_text", "S3_BUCKET")?.text);
      } catch (e) {
        // No such Worker, or no such call any more. A credential that may not ask stops setup: the answer is there.
        if (e instanceof ApiError && !e.retryable && e.status !== 401 && e.status !== 403) return null;
        throw e;
      }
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
    async listBuckets(accountId) {
      // The largest page R2 gives; its default is 20 buckets.
      const r = asObject(await call("GET", `${acct(accountId)}/r2/buckets?per_page=1000`));
      const buckets = Array.isArray(r.buckets) ? r.buckets.map(asObject) : [];
      return buckets.flatMap((b) => {
        const name = asString(b.name);
        return name === null ? [] : [{ name }];
      });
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
