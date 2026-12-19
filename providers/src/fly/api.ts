import type { Clock } from "../clock.ts";
import { DEFAULTS, ProviderError, type ProviderErrorCode } from "../contracts.ts";
import { isObject, mapHttpFailure, networkFailure, stringField } from "../errors.ts";
import { TokenBucket } from "../rate-limit.ts";

/** machine.md §3.1. */
export const FLY_API_BASE = "https://api.machines.dev/v1";

/** machine.md §3.1: every action 1 request/s per machine with bursts to 3; Get Machine 5/s with bursts to 10. */
const ACTION_BURST = 3;
const GET_MACHINE_RATE_PER_S = 5;
const GET_MACHINE_BURST = 10;
export const GET_MACHINE_ACTION = "get_machine";

export interface FlyRequest {
  method: "GET" | "POST" | "DELETE";
  /** Path below the base, e.g. `/apps/lunafold-abc123/machines/1234`. */
  path: string;
  /** Rate-limit bucket: one per Fly action. */
  action: string;
  /** For error messages, e.g. "start the machine". */
  what: string;
  query?: Record<string, string | number | boolean | undefined>;
  body?: unknown;
  headers?: Record<string, string>;
  /** Send the token (default true); `GET /platform/regions` needs none. */
  auth?: boolean;
  /** Code for a 409 that is not about capacity. */
  conflict?: ProviderErrorCode;
  /** Statuses returned to the caller instead of thrown, e.g. 408 for a timed-out wait (also for a 4xx `deadline_exceeded`). */
  allow?: number[];
  /**
   * Clock time at which the request is abandoned, so neither a rate-limit wait nor a hung connection outlives the
   * caller's deadline: no token in time fails with `provider_rate_limited`; no answer in time answers 408 (timed out)
   * to a call that allows 408 and fails with `provider_unavailable` otherwise.
   */
  deadline?: number | undefined;
}

export interface FlyResponse {
  status: number;
  body: unknown;
}

export interface FlyApiOptions {
  token: string | undefined;
  fetch: typeof fetch;
  clock: Clock;
  baseUrl?: string;
}

/**
 * Fly Machines API client: sends the token verbatim as `Authorization` (it starts with `FlyV1 `), paces every action
 * with its own token bucket, and turns every failure into a ProviderError (machine.md §3.4). It never retries on its
 * own; callers with a deadline retry transient errors. The token is never part of an error or log text.
 */
export class FlyApi {
  private readonly buckets = new Map<string, TokenBucket>();
  private readonly baseUrl: string;

  constructor(private readonly opts: FlyApiOptions) {
    this.baseUrl = (opts.baseUrl ?? FLY_API_BASE).replace(/\/+$/, "");
  }

  async call(req: FlyRequest): Promise<FlyResponse> {
    const auth = req.auth ?? true;
    const token = this.opts.token;
    if (auth && !token) throw new ProviderError("provider_auth_failed", `${req.what}: no Fly API token is configured`);
    const bucket = this.bucket(req.action);
    const { clock } = this.opts;
    if (req.deadline !== undefined && req.deadline <= clock.now()) {
      if (req.allow?.includes(408)) return { status: 408, body: undefined };
      throw new ProviderError("provider_unavailable", `${req.what}: no answer from the provider API in time`);
    }
    if (!(await bucket.take(req.deadline))) {
      // The action's pace (or a 429's Retry-After) leaves no time to send it before the caller's deadline. Not a 408
      // even for a wait: the caller then pauses for retryAfterMs instead of polling the machine.
      const retryAfterMs = Math.max(0, bucket.readyAt() - clock.now());
      throw new ProviderError("provider_rate_limited", `${req.what}: Fly's rate limit leaves no time before the deadline`, { retryAfterMs });
    }

    const headers: Record<string, string> = { accept: "application/json", ...req.headers };
    if (auth && token) headers.authorization = token;
    const controller = new AbortController();
    const init: RequestInit = { method: req.method, headers, signal: controller.signal };
    if (req.body !== undefined) {
      headers["content-type"] = "application/json";
      init.body = JSON.stringify(req.body);
    }
    // take() returned before the deadline, so there is time left to send the request.
    let expired = false;
    const cancel =
      req.deadline === undefined
        ? undefined
        : clock.setTimer(req.deadline - clock.now(), () => {
            expired = true;
            controller.abort();
          });
    const fetchFn = this.opts.fetch;
    let res: Response;
    let text: string;
    try {
      res = await fetchFn(this.url(req), init);
      text = await res.text();
    } catch (cause) {
      if (!expired) throw networkFailure(req.what, cause);
      if (req.allow?.includes(408)) return { status: 408, body: undefined };
      throw new ProviderError("provider_unavailable", `${req.what}: no answer from the provider API in time`, { cause });
    } finally {
      cancel?.();
    }
    const body = parseJson(text);
    if (res.ok || req.allow?.includes(res.status)) return { status: res.status, body };
    // A wait that timed out: the spec documents only 200 and 400 for Machines_wait and flyctl knows `deadline_exceeded`
    // errors, so a 4xx whose error starts with that is the same timeout as a 408.
    if (req.allow?.includes(408) && res.status >= 400 && res.status < 500 && isDeadlineExceeded(body, text)) return { status: 408, body };
    const now = this.opts.clock.now();
    const err = mapHttpFailure({ status: res.status, body, text, headers: res.headers }, { what: req.what, conflict: req.conflict ?? "provider_error", now });
    if (err.code === "provider_rate_limited") bucket.blockUntil(now + (err.retryAfterMs ?? 0));
    throw err;
  }

  private url(req: FlyRequest): string {
    const url = new URL(this.baseUrl + req.path);
    for (const [k, v] of Object.entries(req.query ?? {})) {
      if (v !== undefined) url.searchParams.set(k, String(v));
    }
    return url.toString();
  }

  private bucket(action: string): TokenBucket {
    let b = this.buckets.get(action);
    if (!b) {
      b =
        action === GET_MACHINE_ACTION
          ? new TokenBucket(GET_MACHINE_RATE_PER_S, GET_MACHINE_BURST, this.opts.clock)
          : new TokenBucket(DEFAULTS.flyActionRateLimitPerS, ACTION_BURST, this.opts.clock);
      this.buckets.set(action, b);
    }
    return b;
  }
}

function isDeadlineExceeded(body: unknown, text: string): boolean {
  const detail = isObject(body) ? (stringField(body, "error") ?? stringField(body, "message") ?? "") : text;
  return detail.trimStart().startsWith("deadline_exceeded");
}

function parseJson(text: string): unknown {
  if (text.trim() === "") return undefined;
  try {
    return JSON.parse(text);
  } catch {
    return undefined;
  }
}
