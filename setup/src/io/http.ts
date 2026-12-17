import { DEFAULTS } from "../contract.ts";
import { ApiError, type Service } from "../errors.ts";

export type FetchFn = (url: string, init: RequestInit) => Promise<Response>;

export interface HttpResponse {
  status: number;
  headers: Headers;
  /** Parsed JSON, or null for an empty or non-JSON body. */
  json: unknown;
  text: string;
}

export interface RequestOptions {
  headers?: Record<string, string>;
  body?: unknown;
  timeoutMs?: number;
}

/** One HTTP exchange. Network failures and timeouts become a retryable `ApiError` with status 0. */
export async function request(
  fetchFn: FetchFn,
  service: Service,
  method: string,
  url: string,
  opts: RequestOptions = {},
): Promise<HttpResponse> {
  const headers: Record<string, string> = { accept: "application/json", ...opts.headers };
  let body: string | undefined;
  if (opts.body !== undefined) {
    headers["content-type"] = "application/json";
    body = JSON.stringify(opts.body);
  }
  let res: Response;
  let text: string;
  try {
    const init: RequestInit = { method, headers, signal: AbortSignal.timeout(opts.timeoutMs ?? DEFAULTS.setupHttpTimeoutMs) };
    if (body !== undefined) init.body = body;
    res = await fetchFn(url, init);
    text = await res.text();
  } catch (e) {
    const reason = e instanceof Error ? e.message : String(e);
    throw new ApiError(service, 0, null, `${method} ${redact(url)}: ${reason}`, true);
  }
  let json: unknown = null;
  if (text !== "") {
    try {
      json = JSON.parse(text);
    } catch {
      json = null;
    }
  }
  return { status: res.status, headers: res.headers, json, text };
}

/** `Retry-After` in seconds → ms. */
export function retryAfterMs(headers: Headers): number | undefined {
  const v = headers.get("retry-after");
  if (v === null) return undefined;
  const s = Number(v);
  return Number.isFinite(s) && s >= 0 ? s * 1000 : undefined;
}

export const isRetryableStatus = (status: number): boolean => status === 0 || status === 429 || status >= 500;

/** Drop the query string from URLs in messages (it may carry ids, never secrets, but keep logs short). */
export const redact = (url: string): string => url.split("?")[0] ?? url;

export const asObject = (v: unknown): Record<string, unknown> =>
  typeof v === "object" && v !== null && !Array.isArray(v) ? (v as Record<string, unknown>) : {};

export const asString = (v: unknown): string | null => (typeof v === "string" ? v : null);
