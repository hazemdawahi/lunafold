import { REQUEST_HEADER, REQUEST_HEADER_VALUE } from "../contract.ts";
import { backoffDelay } from "../lib/backoff.ts";
import { ApiError, errorFromResponse, networkError } from "./errors.ts";

export type Query = Record<string, string | number | boolean | null | undefined>;

export interface RequestOptions {
  query?: Query;
  /** JSON body. */
  body?: unknown;
  /** Raw body (blob uploads). */
  rawBody?: Blob | ArrayBuffer | Uint8Array;
  contentType?: string;
  headers?: Record<string, string>;
  signal?: AbortSignal;
  keepalive?: boolean;
  /** Retry network failures and retryable errors (only for GETs and idempotent requests). */
  retries?: number;
}

type FetchFn = (input: string, init: RequestInit) => Promise<Response>;
let fetchFn: FetchFn = (input, init) => fetch(input, init);
let unauthorizedHandler: (() => void) | null = null;
let reachedHandler: ((there: boolean) => void) | null = null;
let sleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));

/** Test seams. */
export function setFetch(fn: FetchFn): void {
  fetchFn = fn;
}
export function setSleep(fn: (ms: number) => Promise<void>): void {
  sleep = fn;
}
/** Called on every 401 so the app can show sign-in (auth.md §2: the page always offers it on 401). */
export function onUnauthorized(fn: (() => void) | null): void {
  unauthorizedHandler = fn;
}
/** Called after every request: whether the hub answered it, whatever it said, or it never got through. */
export function onReached(fn: ((there: boolean) => void) | null): void {
  reachedHandler = fn;
}

/** Query strings: percent-encoded UTF-8 (files-api.md §1), booleans as 0/1. */
export function buildQuery(query: Query | undefined): string {
  if (!query) return "";
  const parts: string[] = [];
  for (const [k, v] of Object.entries(query)) {
    if (v === undefined || v === null) continue;
    const value = typeof v === "boolean" ? (v ? "1" : "0") : String(v);
    parts.push(`${encodeURIComponent(k)}=${encodeURIComponent(value)}`);
  }
  return parts.length ? `?${parts.join("&")}` : "";
}

export function url(path: string, query?: Query): string {
  return `${path}${buildQuery(query)}`;
}

/** One HTTP call; non-GET requests always carry `Lunafold-Request: 1` (auth.md §8). */
export async function send(method: string, path: string, opts: RequestOptions = {}): Promise<Response> {
  const headers: Record<string, string> = { ...opts.headers };
  const upper = method.toUpperCase();
  if (upper !== "GET" && upper !== "HEAD") headers[REQUEST_HEADER] = REQUEST_HEADER_VALUE;
  let body: BodyInit | undefined;
  if (opts.body !== undefined) {
    headers["Content-Type"] = "application/json";
    body = JSON.stringify(opts.body);
  } else if (opts.rawBody !== undefined) {
    headers["Content-Type"] = opts.contentType ?? "application/octet-stream";
    body = opts.rawBody as BodyInit;
  }
  const init: RequestInit = { method: upper, headers, body, credentials: "same-origin", cache: "no-store", redirect: "error" };
  if (opts.signal) init.signal = opts.signal;
  if (opts.keepalive) init.keepalive = true;
  const attempts = Math.max(0, opts.retries ?? 0) + 1;
  let lastError: ApiError | null = null;
  for (let attempt = 0; attempt < attempts; attempt++) {
    if (attempt > 0) await sleep(lastError?.retryAfterMs ?? backoffDelay(attempt));
    let res: Response;
    try {
      res = await fetchFn(url(path, opts.query), init);
    } catch (e) {
      if (opts.signal?.aborted) throw e;
      reachedHandler?.(false);
      lastError = networkError(e);
      continue;
    }
    reachedHandler?.(true);
    if (res.ok || res.status === 304) return res;
    const err = await errorFromResponse(res);
    // Only a missing or expired session signs out; `401 code_invalid` is a wrong setup or user code.
    if (err.status === 401 && err.code === "unauthorized" && unauthorizedHandler) unauthorizedHandler();
    if (!err.retryable || err.code === "upload_budget_exceeded" || err.code === "platform_quota_exceeded") throw err;
    lastError = err;
  }
  throw lastError ?? networkError(null);
}

export async function json<T>(method: string, path: string, opts: RequestOptions = {}): Promise<T> {
  const res = await send(method, path, opts);
  if (res.status === 204) return undefined as T;
  const text = await res.text();
  return (text ? JSON.parse(text) : undefined) as T;
}

export const http = {
  get: <T>(path: string, query?: Query, opts: Omit<RequestOptions, "query"> = {}) => json<T>("GET", path, { retries: 2, ...opts, query }),
  post: <T>(path: string, body: unknown = {}, opts: RequestOptions = {}) => json<T>("POST", path, { ...opts, body }),
  put: <T>(path: string, body: unknown, opts: RequestOptions = {}) => json<T>("PUT", path, { ...opts, body }),
  patch: <T>(path: string, body: unknown, opts: RequestOptions = {}) => json<T>("PATCH", path, { ...opts, body }),
  del: <T>(path: string, query?: Query, opts: Omit<RequestOptions, "query"> = {}) => json<T>("DELETE", path, { ...opts, query }),
};

/** Path segment for ids that go into URL paths. */
export function seg(id: string): string {
  return encodeURIComponent(id);
}
