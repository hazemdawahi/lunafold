import { ERROR_CODES, type ErrorBody, type ErrorCode, type JsonObject } from "../contract.ts";

/** A router error (files-api.md §3) or a local failure mapped to the closest code. */
export class ApiError extends Error {
  readonly status: number;
  readonly code: ErrorCode | string;
  readonly retryable: boolean;
  readonly retryAfterMs: number | undefined;
  readonly details: JsonObject;

  /** `code` may be one this page does not know yet (a newer router). */
  constructor(status: number, body: Omit<Partial<ErrorBody>, "code"> & { code: string }) {
    super(body.message || body.code);
    this.name = "ApiError";
    this.status = status;
    this.code = body.code;
    const known = (ERROR_CODES as Record<string, { retryable: boolean }>)[body.code];
    this.retryable = typeof body.retryable === "boolean" ? body.retryable : (known?.retryable ?? false);
    this.retryAfterMs = typeof body.retryAfterMs === "number" ? body.retryAfterMs : undefined;
    this.details = body.details && typeof body.details === "object" ? body.details : {};
  }

  is(...codes: string[]): boolean {
    return codes.includes(this.code);
  }
}

export function isApiError(e: unknown, ...codes: string[]): e is ApiError {
  return e instanceof ApiError && (codes.length === 0 || codes.includes(e.code));
}

/** Network failures surface as `unavailable` (retryable). */
export function networkError(cause: unknown): ApiError {
  const err = new ApiError(0, { code: "unavailable", message: "Network error: the router could not be reached", retryable: true });
  (err as { cause?: unknown }).cause = cause;
  return err;
}

/** Builds an ApiError from a non-2xx response, tolerating bodies that are not the contract's JSON. */
export async function errorFromResponse(res: Response): Promise<ApiError> {
  let body: unknown = null;
  try {
    body = await res.json();
  } catch {
    body = null;
  }
  const retryAfterS = Number(res.headers.get("Retry-After"));
  const headerMs = Number.isFinite(retryAfterS) && retryAfterS > 0 ? retryAfterS * 1000 : undefined;
  const inner = body && typeof body === "object" && "error" in body ? (body as { error: unknown }).error : null;
  if (inner && typeof inner === "object" && typeof (inner as { code?: unknown }).code === "string") {
    const e = inner as ErrorBody;
    if (typeof e.retryAfterMs === "number") return new ApiError(res.status, e);
    // `429 rate_limited` carries the wait in `Retry-After` (files-api.md §1) and `details.retryAfterMs` (§3.2).
    const detailsMs = (e.details as { retryAfterMs?: unknown } | undefined)?.retryAfterMs;
    return new ApiError(res.status, { ...e, retryAfterMs: typeof detailsMs === "number" && detailsMs > 0 ? detailsMs : headerMs });
  }
  return new ApiError(res.status, { code: fallbackCode(res.status), message: `HTTP ${res.status}`, retryAfterMs: headerMs });
}

function fallbackCode(status: number): ErrorCode {
  switch (status) {
    case 400:
      return "bad_request";
    case 401:
      return "unauthorized";
    case 403:
      return "forbidden";
    case 404:
      return "not_found";
    case 409:
      return "conflict";
    case 413:
      return "too_large";
    case 429:
      return "rate_limited";
    case 503:
      return "unavailable";
    default:
      return status >= 500 ? "internal" : "bad_request";
  }
}

/** Short human text for an error code; the router's `message` stays available for details. */
export function describeError(e: unknown): string {
  if (!(e instanceof ApiError) && !(e instanceof Error) && e && typeof e === "object" && typeof (e as { code?: unknown }).code === "string") {
    // A bare ErrorBody (machine lastError, turn error, session.error data).
    e = new ApiError(0, e as ErrorBody);
  }
  if (!(e instanceof ApiError)) return e instanceof Error ? e.message : String(e);
  const d = e.details as Record<string, unknown>;
  switch (e.code) {
    case "unavailable":
      return e.status === 0 ? "Can't reach your router. Check the connection." : "The router is busy. Try again shortly.";
    case "unauthorized":
      return "You are signed out.";
    case "step_up_required":
      return "Confirm with your passkey to continue.";
    case "protected_path":
      return `“${String(d.path ?? "")}” is protected (hooks, settings, git config). Changing it needs a passkey confirmation.`;
    case "never_synced_path":
      return `“${String(d.path ?? "")}” is on the never-synced list (secrets stay on their device).`;
    case "locked":
      return "Another app holds a lock on this file.";
    case "queue_full":
      return `The prompt queue is full (${String(d.limit ?? "")} prompts).`;
    case "open_in_terminal":
      return "This session is open in a terminal on your laptop. Type there, or close the terminal.";
    case "laptop_not_present":
      return "Your laptop is not awake and online.";
    case "mode_forbids":
      return `The current mode (${String(d.mode ?? "")}) does not allow this.`;
    case "state_unavailable":
      return "This session's state is only on your laptop, which is offline.";
    case "machine_busy":
      return "The cloud machine is running turns.";
    case "machine_not_configured":
      return "No cloud machine is set up.";
    case "machine_always_on":
      return "Your own machine is always on; start and stop do not apply.";
    case "too_large":
      return `Too large (limit ${String(d.limit ?? "")}).`;
    case "zip_too_large":
      return `This folder is too large to zip (${String(d.limitName ?? "")} ${String(d.limit ?? "")}).`;
    case "upload_budget_exceeded":
      return "Today's web upload budget is used up.";
    case "insufficient_storage":
      return "Storage budget reached: uploads from the web are paused.";
    case "rate_limited":
      return "Too many attempts. Wait a moment.";
    case "already_resolved":
      return "Already answered.";
    case "input_closed":
      return "This request was closed when the session moved.";
    case "expired":
      return "This request expired.";
    case "code_invalid":
      return "The code is wrong, used or expired.";
    case "platform_quota_exceeded":
      return "Today's Cloudflare quota is used up. It resets at midnight UTC.";
    case "invalid_state":
      return "Not possible in the current state.";
    case "case_conflict":
      return `A file with the same name in different case exists: ${String(d.existingPath ?? "")}`;
    case "parent_not_dir":
      return `“${String(d.blockingPath ?? "")}” is a file, not a folder.`;
    case "mass_delete_guard":
      return "Held for confirmation: this would delete or change many files.";
    default:
      return e.message || e.code;
  }
}
