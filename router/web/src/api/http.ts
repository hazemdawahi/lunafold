import { D, REQUEST_HEADER, REQUEST_HEADER_VALUE } from "../contract.ts";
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
  /** Each try is given up after so long without a byte of the answer. A file has no such limit: it takes the time that it takes. */
  limitMs?: number;
  /** A field that the hub's answer always has: one without it is not the hub's. */
  has?: string;
  /** It asks whether a passkey counts: a `401` says that it does not, and nothing of the web session. */
  passkey?: boolean;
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
/** Called on every 401 of the hub's own so the app can show sign-in (auth.md §2: the page always offers it on 401). */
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

/** One try. A phone that lost its signal can keep a request open for minutes, and nothing of it ever comes, or only its start. */
async function once(input: string, init: RequestInit, { signal, limitMs }: RequestOptions): Promise<Response> {
  if (limitMs === undefined) return fetchFn(input, signal ? { ...init, signal } : init);
  const stop = new AbortController();
  if (signal?.aborted) stop.abort(signal.reason);
  else signal?.addEventListener("abort", () => stop.abort(signal.reason), { once: true });
  let timer: ReturnType<typeof setTimeout> | undefined;
  let giveUp = (_: Error) => {};
  const silence = new Promise<never>((_, reject) => (giveUp = reject));
  const wait = () => {
    clearTimeout(timer);
    timer = setTimeout(() => {
      giveUp(new Error("no answer"));
      stop.abort();
    }, limitMs);
  };
  const whole = async () => {
    wait();
    const res = await fetchFn(input, { ...init, signal: stop.signal });
    const utf8 = new TextDecoder();
    let text = "";
    for (const body = res.body?.getReader(); body; ) {
      wait();
      const { done, value } = await body.read();
      if (done) break;
      text += utf8.decode(value, { stream: true });
    }
    return new Response(text || null, res);
  };
  try {
    return await Promise.race([whole(), silence]);
  } finally {
    clearTimeout(timer);
  }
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
  if (opts.keepalive) init.keepalive = true;
  const attempts = Math.max(0, opts.retries ?? 0) + 1;
  let lastError: ApiError | null = null;
  for (let attempt = 0; attempt < attempts; attempt++) {
    if (attempt > 0) await sleep(lastError?.retryAfterMs ?? backoffDelay(attempt));
    let res: Response;
    try {
      res = await once(url(path, opts.query), init, opts);
    } catch (e) {
      if (opts.signal?.aborted) throw e;
      reachedHandler?.(false);
      lastError = networkError(e);
      continue;
    }
    const err = res.ok || res.status === 304 ? null : await errorFromResponse(res);
    // The page of a network that asks for a sign-in is no answer of the hub's.
    reachedHandler?.(err?.status !== 0);
    if (!err) return res;
    // Only a missing or expired session signs out; `401 code_invalid` is a wrong setup or user code.
    if (err.status === 401 && err.code === "unauthorized" && !opts.passkey && unauthorizedHandler) unauthorizedHandler();
    if (!err.retryable || err.code === "upload_budget_exceeded" || err.code === "platform_quota_exceeded") throw err;
    lastError = err;
  }
  throw lastError ?? networkError(null);
}

export async function json<T>(method: string, path: string, { has, ...opts }: RequestOptions = {}): Promise<T> {
  const res = await send(method, path, { limitMs: D.webRequestTimeoutMs, ...opts });
  try {
    const text = await res.text();
    const body: unknown = text ? JSON.parse(text) : undefined;
    if (has !== undefined && !(typeof body === "object" && body !== null && has in body)) throw new Error(`no ${has}`);
    return body as T;
  } catch (e) {
    // Something between the page and the hub answered in its place.
    reachedHandler?.(false);
    throw networkError(e);
  }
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
