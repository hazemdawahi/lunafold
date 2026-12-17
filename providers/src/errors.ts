import { DEFAULTS, ProviderError, type ProviderErrorCode } from "./contracts.ts";

/** The fix shown after the start retries end with `machine_insufficient_capacity` (modes.md §8, CR-38). */
export const CAPACITY_FIX = "re-run `lunafold setup` to recreate the machine in another region";

/** Fly error `status` values that mean no capacity (machine.md §3.4). */
const CAPACITY_STATUSES = new Set(["insufficient_capacity", "volume_placement_capacity"]);

/**
 * flyd's host-capacity phrases inside a 409 body (fly-go flaps/flaps_error.go, the client flyctl uses): the
 * machine's host cannot fit it, which for a volume-pinned machine is the same failure as `volume_placement_capacity`.
 */
const HOST_CAPACITY_PHRASES = [
  "insufficient CPUs available to fulfill request",
  "insufficient memory available to fulfill request",
  "insufficient IPs available to fulfill request",
  "insufficient resources available to fulfill request",
];

export interface HttpFailure {
  status: number;
  /** Parsed JSON body, when the body was JSON. */
  body: unknown;
  text: string;
  headers: Headers;
}

export interface MapOptions {
  /** What the call was for, e.g. "start the machine". */
  what: string;
  /** Code for a 409 that is not about capacity (default `provider_error`). */
  conflict?: ProviderErrorCode;
  now: number;
}

/** machine.md §3.4: an HTTP answer of the provider API → ProviderError. */
export function mapHttpFailure(f: HttpFailure, opts: MapOptions): ProviderError {
  const body = isObject(f.body) ? f.body : {};
  const detail = stringField(body, "error") ?? stringField(body, "message") ?? "";
  const status = stringField(body, "status");
  const providerStatus = f.status;
  const suffix = detail ? `: ${detail}` : "";
  if ((status && CAPACITY_STATUSES.has(status)) || (f.status === 409 && isHostCapacity(detail || f.text))) {
    return new ProviderError(
      "machine_insufficient_capacity",
      `${opts.what}: Fly has no capacity for the machine (HTTP ${f.status}${status ? `, ${status}` : ""}); ${CAPACITY_FIX}`,
      { providerStatus },
    );
  }
  switch (true) {
    case f.status === 401 || f.status === 403:
      return new ProviderError(
        "provider_auth_failed",
        `${opts.what}: the provider rejected the API token (HTTP ${f.status}); it may have expired or been revoked, so mint a new one with \`lunafold setup\``,
        { providerStatus },
      );
    case f.status === 404:
      return new ProviderError("machine_not_found", `${opts.what}: the app or machine does not exist (HTTP 404)${suffix}`, {
        providerStatus,
      });
    case f.status === 409:
      return new ProviderError(opts.conflict ?? "provider_error", `${opts.what}: conflict (HTTP 409)${suffix}`, { providerStatus });
    case f.status === 429:
      return new ProviderError("provider_rate_limited", `${opts.what}: rate limited (HTTP 429)`, {
        providerStatus,
        retryAfterMs: retryAfterMs(f.headers, opts.now),
      });
    case f.status >= 500:
      return new ProviderError("provider_unavailable", `${opts.what}: the provider API failed (HTTP ${f.status})${suffix}`, {
        providerStatus,
      });
    default:
      return new ProviderError("provider_error", `${opts.what}: unexpected answer (HTTP ${f.status})${suffix}`, { providerStatus });
  }
}

export function networkFailure(what: string, cause: unknown): ProviderError {
  return new ProviderError("provider_unavailable", `${what}: cannot reach the provider API`, { cause });
}

export function malformed(what: string, detail: string): ProviderError {
  return new ProviderError("provider_error", `${what}: malformed answer (${detail})`);
}

/** `Retry-After` in seconds or as an HTTP date; without one, the spacing of `flyActionRateLimitPerS`. */
export function retryAfterMs(headers: Headers, now: number): number {
  const fallback = Math.ceil(1000 / DEFAULTS.flyActionRateLimitPerS);
  const value = headers.get("retry-after");
  if (value === null || value.trim() === "") return fallback;
  if (/^\d+$/.test(value.trim())) return Number(value.trim()) * 1000;
  const at = Date.parse(value);
  return Number.isNaN(at) ? fallback : Math.max(0, at - now);
}

/** Errors worth retrying inside a deadline-bounded wait loop: the API was briefly unreachable or busy. */
export function isTransient(err: unknown): err is ProviderError {
  return err instanceof ProviderError && (err.code === "provider_unavailable" || err.code === "provider_rate_limited");
}

function isHostCapacity(text: string): boolean {
  return HOST_CAPACITY_PHRASES.some((p) => text.includes(p)) || text.trim().endsWith("no capacity");
}

export function isObject(x: unknown): x is Record<string, unknown> {
  return typeof x === "object" && x !== null && !Array.isArray(x);
}

export function stringField(o: Record<string, unknown>, key: string): string | undefined {
  const v = o[key];
  return typeof v === "string" ? v : undefined;
}
