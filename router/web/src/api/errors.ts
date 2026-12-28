import { formatTime, freeDayWords } from "../lib/format.ts";
import { ERROR_CODES, type ErrorBody, type ErrorCode, type JsonObject, type Lock } from "../contract.ts";
import { removedWords } from "../state/agents.ts";
import { onFirstScreen, withSessions } from "../state/side.ts";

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
  const err = new ApiError(0, { code: "unavailable", message: "Network error: the hub could not be reached", retryable: true });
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
  // The hub's own word always has its error body (files-api.md §3.1). This is a network that asks for a sign-in, or
  // something else on the way that lets nothing through.
  const code = FALLBACK[res.status] ?? (res.status >= 500 && res.status !== 511 ? "internal" : null);
  return code === null ? networkError(null) : new ApiError(res.status, { code, message: `HTTP ${res.status}`, retryAfterMs: headerMs });
}

const FALLBACK: Record<number, ErrorCode> = { 413: "too_large", 429: "rate_limited", 503: "unavailable" };

/**
 * An error in the words of the app (state/words.ts has the names of things); a code this page does not know shows the
 * hub's own message, never the code. `agent` is the name of the agent it is about, where somebody knows it.
 */
export function describeError(e: unknown, agent = "This agent"): string {
  if (!(e instanceof ApiError) && !(e instanceof Error) && e && typeof e === "object" && typeof (e as { code?: unknown }).code === "string") {
    // A bare ErrorBody (machine lastError, turn error, session.error data).
    e = new ApiError(0, e as ErrorBody);
  }
  if (!(e instanceof ApiError)) return e instanceof Error ? e.message : String(e);
  const d = e.details as Record<string, unknown>;
  switch (e.code) {
    case "unavailable":
      return e.status === 0 ? "Your hub did not answer. Check the connection." : "Your hub is busy. Try again in a moment.";
    case "unauthorized":
      return "You are signed out.";
    case "step_up_required":
      return "Confirm it is you to go on.";
    case "protected_path":
      return `“${String(d.path ?? "")}” is protected (hooks, settings, git config). Confirm it is you to change it.`;
    case "never_synced_path":
      return `“${String(d.path ?? "")}” never syncs: secrets stay on their machine.`;
    case "locked": {
      const { kept, holder } = (d.lock ?? {}) as Partial<Lock>;
      if (kept) return `This project stays on ${holder?.name} only.`;
      return "Another app is using this file.";
    }
    case "queue_full":
      return `The queue is full (${String(d.limit ?? "")} messages).`;
    case "open_in_terminal":
      return "This session is open in a terminal. Type there, or close the terminal.";
    case "laptop_not_present":
      return "That computer is not awake and online.";
    case "state_unavailable":
      return "The newest part of this session is still on a computer that is offline.";
    case "machine_busy":
      return withSessions() ? "Sessions are working on this server." : "Something is running on this server.";
    case "machine_not_configured":
      return "No server is set up.";
    case "machine_always_on":
      return "This server is always on. Lunafold does not start or stop it.";
    case "too_large":
      return `Too large (limit ${String(d.limit ?? "")}).`;
    case "zip_too_large":
      return `This folder is too large to zip (${String(d.limitName ?? "")} ${String(d.limit ?? "")}).`;
    case "upload_budget_exceeded":
      return "Today's limit for uploads from browsers is used up.";
    case "insufficient_storage":
      // Two limits are the hub's; with any other the disk of a machine is meant (files-api.md §3.2).
      return d.limitName === "storageBudgetBytes" || d.limitName === "doStorage"
        ? "Your hub is full, so this was not added. Your hub's page under Machines shows what helps."
        : "The disk of that machine has no room for this.";
    case "rate_limited":
      return "Too many attempts. Wait a moment.";
    case "already_resolved":
      return "Already answered.";
    case "input_closed":
      return "This question was closed when the reply stopped.";
    case "expired":
      return "This request expired.";
    case "code_invalid":
      return "The code is wrong, used or expired.";
    case "platform_quota_exceeded":
      if (d.quota === "spendingCap") return "The spending limit that you set at Cloudflare is reached.";
      return `Cloudflare's limit for today is reached. It goes on ${freeDayWords(d.resetAt, Date.now())}.`;
    case "invalid_state":
      if (d.state === "no_way" || d.state === "no_laptop") return "Wake one of your computers, then try again.";
      return "Not possible right now.";
    case "case_conflict":
      return `A file with the same name in different case exists: ${String(d.existingPath ?? "")}`;
    case "parent_not_dir":
      return `“${String(d.blockingPath ?? "")}” is a file, not a folder.`;
    case "mass_delete_guard":
      return `Held until you decide ${onFirstScreen()}: this would delete or change many files.`;
    case "agent_not_available":
      return d.reason === "not_added" ? removedWords(agent) : `${agent} cannot start there now.`;
    case "agent_not_signed_in":
      return `${agent} is not signed in there.`;
    case "agent_install_failed":
      return `${agent} could not be installed there.`;
    case "internal":
      return "Something went wrong at your hub. Try again in a moment.";
    default:
      return e.message || "Something went wrong.";
  }
}
