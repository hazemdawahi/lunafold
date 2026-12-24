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
  /** It came before this run changed anything, on a computer that has Lunafold: that is all its last line says. */
  readonly changedNothing: boolean;

  constructor(
    code: string,
    message: string,
    hint?: string,
    { why, changedNothing = false, ...options }: { why?: string; changedNothing?: boolean; cause?: unknown } = {},
  ) {
    super(message, options);
    this.name = "SetupError";
    this.code = code;
    this.hint = hint;
    this.why = why;
    this.changedNothing = changedNothing;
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
  /** What the hub adds to its code (files-api.md §3.2). */
  readonly details: Record<string, unknown>;

  constructor(
    service: Service,
    status: number,
    code: string | null,
    message: string,
    retryable: boolean,
    retryAfterMs?: number,
    details: Record<string, unknown> = {},
  ) {
    super(message);
    this.name = "ApiError";
    this.service = service;
    this.status = status;
    this.code = code;
    this.retryable = retryable;
    this.retryAfterMs = retryAfterMs;
    this.details = details;
  }

  /** Router, `invalid_state`: how it stands instead (`error.details.state`). */
  get state(): string | undefined {
    return typeof this.details.state === "string" ? this.details.state : undefined;
  }
}

export const isApiError = (e: unknown, service?: Service): e is ApiError =>
  e instanceof ApiError && (service === undefined || e.service === service);

const WHO: Record<Service, string> = { cloudflare: "Cloudflare", fly: "Fly.io", router: "Your hub", download: "github.com" };
const AGAIN = "run the same command again.";
export const GOES_ON = `${AGAIN} It goes on from here.`;
const ROOM = `make some room, then ${GOES_ON}`;

/**
 * What a call to a service, or the disk, did in plain words, or null for another error. `why`: the service's own words,
 * without the call, which `--verbose` shows.
 */
export function plainly(e: unknown): { what: string; why?: string; fix: string } | null {
  if ((e as { code?: unknown } | null)?.code === "ENOSPC") return { what: "This computer's disk is full.", fix: ROOM };
  if (!(e instanceof ApiError)) return null;
  if (e.status === 0) return { what: `${WHO[e.service]} did not answer.`, fix: `look at your network, then ${GOES_ON}` };
  const said = e.message.replace(/^.*?\b(?:GET|POST|PUT|PATCH|DELETE) \S+: /s, "");
  return { what: `${WHO[e.service]} answered with ${e.status}.`, ...(said.startsWith("HTTP ") ? {} : { why: said }), fix: GOES_ON };
}

/** What setup prints when it stops. `verbose`: also the call that failed, or where an unexpected error came from. */
export function report(e: unknown, write: (s: string) => void, verbose = false): void {
  const look = lookOf(process.stderr);
  const say = (lines: string[]) => write(`${lines.join("\n")}\n`);
  if (e instanceof SetupError) return say(problemLines(look, { what: e.message, why: e.why, fix: e.hint }));
  const plain = plainly(e);
  const lines = problemLines(
    look,
    plain ?? {
      what: "Something in setup went wrong that should not have.",
      why: cleaned(e instanceof Error ? e.message : String(e)),
      fix: `${AGAIN} If it comes back, tell us: https://github.com/hazemdawahi/lunafold/issues`,
    },
  );
  const more = !verbose || !(e instanceof Error) ? undefined : plain === null ? e.stack : e.message;
  say([...lines, ...(more === undefined ? [] : lay(look, cleaned(more)))]);
}

export const aborted = (what = "Stopped at your request."): SetupError => new SetupError("aborted", what);
