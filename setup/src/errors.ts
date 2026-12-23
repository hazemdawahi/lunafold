// This file loads nothing but the look, so a test can print setup's own words without the whole of setup.
import { cleaned, lay, lookOf, problemLines } from "./ui/look.ts";

/**
 * A failure setup reports to the owner: `code` is stable for tests, `why` stands only where it adds something, `hint` is
 * the one command or step that helps (more lines in it stand under that one).
 */
export class SetupError extends Error {
  readonly code: string;
  readonly hint: string | undefined;
  readonly why: string | undefined;

  constructor(code: string, message: string, hint?: string, { why, ...options }: { why?: string; cause?: unknown } = {}) {
    super(message, options);
    this.name = "SetupError";
    this.code = code;
    this.hint = hint;
    this.why = why;
  }
}

export type Service = "cloudflare" | "fly" | "router" | "download";

/** A non-2xx answer or a network failure from one of the HTTP services. `status` 0 = no answer. */
export class ApiError extends Error {
  readonly service: Service;
  readonly status: number;
  /** Cloudflare: numeric error code; Fly: `status` field (`name_taken`, …); router: `error.code`. */
  readonly code: string | null;
  readonly retryable: boolean;
  readonly retryAfterMs: number | undefined;

  constructor(
    service: Service,
    status: number,
    code: string | null,
    message: string,
    retryable: boolean,
    retryAfterMs?: number,
  ) {
    super(message);
    this.name = "ApiError";
    this.service = service;
    this.status = status;
    this.code = code;
    this.retryable = retryable;
    this.retryAfterMs = retryAfterMs;
  }
}

export const isApiError = (e: unknown, service?: Service): e is ApiError =>
  e instanceof ApiError && (service === undefined || e.service === service);

const AGAIN = "run the same command again.";

/** What setup prints when it stops. `verbose`: also where an unexpected error came from. */
export function report(e: unknown, write: (s: string) => void, verbose = false): void {
  const look = lookOf(process.stderr);
  const say = (lines: string[]) => write(`${lines.join("\n")}\n`);
  if (e instanceof SetupError) return say(problemLines(look, { what: e.message, why: e.why, fix: e.hint }));
  if (e instanceof ApiError) return say(problemLines(look, { what: e.message, fix: `${AGAIN} It goes on from here.` }));
  const lines = problemLines(look, {
    what: "Something in setup went wrong that should not have.",
    why: cleaned(e instanceof Error ? e.message : String(e)),
    fix: `${AGAIN} If it comes back, tell us: https://github.com/hazemdawahi/lunafold/issues`,
  });
  const stack = verbose && e instanceof Error && e.stack !== undefined ? lay(look, cleaned(e.stack)) : [];
  say([...lines, ...stack]);
}

export const aborted = (what = "Stopped at your request."): SetupError => new SetupError("aborted", what);
