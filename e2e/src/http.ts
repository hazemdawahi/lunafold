// JSON over HTTPS to the router (files-api.md §1, §3): one error type carrying the status and the error body.

export interface ErrorBody {
  code: string;
  message: string;
  retryable: boolean;
  retryAfterMs?: number;
  details?: Record<string, unknown>;
}

export class HttpError extends Error {
  readonly status: number;
  readonly body: ErrorBody | null;
  readonly text: string;

  constructor(method: string, url: string, status: number, text: string) {
    let body: ErrorBody | null = null;
    try {
      const parsed = JSON.parse(text) as { error?: ErrorBody };
      body = parsed.error ?? null;
    } catch {
      body = null;
    }
    super(`${method} ${new URL(url).pathname} → ${status}${body ? ` ${body.code}: ${body.message}` : ` ${text.slice(0, 200)}`}`);
    this.status = status;
    this.body = body;
    this.text = text;
  }

  get code(): string | undefined {
    return this.body?.code;
  }
}

export interface JsonResponse<T> {
  status: number;
  headers: Headers;
  body: T;
}

export interface RequestOptions {
  method?: string | undefined;
  headers?: Record<string, string> | undefined;
  body?: unknown;
  /** Statuses returned instead of thrown (default: 2xx only). */
  accept?: number[] | undefined;
  timeoutMs?: number | undefined;
}

/** While the test hub writes many small files to a busy disk, every request waits: 42 s were seen. */
export const ANSWER_MS = 90_000;

/** One request with a JSON body (unless `body` is a string or bytes) and a JSON (or empty) answer. */
export async function requestJson<T>(url: string, o: RequestOptions = {}): Promise<JsonResponse<T>> {
  const method = o.method ?? (o.body === undefined ? "GET" : "POST");
  const headers: Record<string, string> = { accept: "application/json", ...o.headers };
  let body: string | Uint8Array | undefined;
  if (typeof o.body === "string" || o.body instanceof Uint8Array) body = o.body;
  else if (o.body !== undefined) {
    body = JSON.stringify(o.body);
    headers["content-type"] = "application/json";
  }
  const init: RequestInit = { method, headers, redirect: "manual", signal: AbortSignal.timeout(o.timeoutMs ?? ANSWER_MS) };
  if (body !== undefined) init.body = typeof body === "string" ? body : new Uint8Array(body);
  const res = await fetch(url, init);
  const text = await res.text();
  const ok = (res.status >= 200 && res.status < 300) || (o.accept ?? []).includes(res.status);
  if (!ok) throw new HttpError(method, url, res.status, text);
  let parsed: unknown = null;
  if (text !== "" && (res.headers.get("content-type") ?? "").includes("json")) parsed = JSON.parse(text);
  return { status: res.status, headers: res.headers, body: parsed as T };
}

/** A fresh ULID-like idempotency key (files-api.md §1: 16–128 chars of [A-Za-z0-9_-]). */
export function idempotencyKey(): string {
  return ulid();
}

const CROCKFORD = "0123456789abcdefghjkmnpqrstvwxyz";

/** A ULID in lowercase Crockford base32 (README §4) for `now` (ms). */
export function ulid(now = Date.now()): string {
  let t = now;
  let time = "";
  for (let i = 0; i < 10; i++) {
    time = CROCKFORD.charAt(t % 32) + time;
    t = Math.floor(t / 32);
  }
  const rand = crypto.getRandomValues(new Uint8Array(16));
  let r = "";
  for (const b of rand) r += CROCKFORD.charAt(b % 32);
  return time + r;
}
