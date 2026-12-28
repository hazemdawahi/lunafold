// This file loads nothing but the look and the numbers, so a test can print setup's own words without the whole of setup.
import { DEFAULTS } from "./contract.ts";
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
/** A folder was named that is only a part of a repository (keep-here.md §1). */
export const KEEP_WHOLE = "run the same command again with the whole repository behind `--keep-here`, or without it.";
const ROOM = `make some room, then ${GOES_ON}`;
const DAY_MS = 86_400_000;
const CLOCK = new Intl.DateTimeFormat("en-US", { hour: "2-digit", minute: "2-digit", hourCycle: "h23" });
const DATE = new Intl.DateTimeFormat("en-US", { month: "short", day: "numeric" });

/**
 * When a hub whose free day is used up goes on, by this computer's clock: "16:00", "01:00 tomorrow". null: `e` is another
 * error, or a spending limit, which has no time. Whoever stands at the address wrote the answer: a time that cannot be the
 * day's end, with two clocks that differ, counts as none, and Cloudflare's days end at 00:00 UTC.
 */
export function restsUntil(e: unknown, now: number): string | null {
  if (!(e instanceof ApiError) || e.code !== "platform_quota_exceeded" || e.details.quota === "spendingCap") return null;
  const { resetAt } = e.details;
  const { restsClockSlackMs: slack } = DEFAULTS;
  const said = typeof resetAt === "number" && resetAt >= now - slack && resetAt <= now + DAY_MS + slack;
  const at = said ? resetAt : (Math.floor(now / DAY_MS) + 1) * DAY_MS;
  const tomorrow = new Date(now);
  tomorrow.setDate(tomorrow.getDate() + 1);
  const its = new Date(at).toDateString();
  const day = its === new Date(now).toDateString() ? "" : its === tomorrow.toDateString() ? " tomorrow" : ` on ${DATE.format(at)}`;
  return `${CLOCK.format(at)}${day}`;
}

/**
 * A hub that one of Cloudflare's limits stops, in plain words; null: `e` is another error. `way`: what to do after that,
 * where the same command is not it.
 */
export function atItsLimit(e: unknown, now: number, way?: string): { what: string; fix: string } | null {
  if (!(e instanceof ApiError) || e.code !== "platform_quota_exceeded") return null;
  const until = restsUntil(e, now);
  if (until !== null) return { what: "Your hub rests: Cloudflare's limit for today is reached.", fix: `after ${until}, ${way ?? AGAIN}` };
  return { what: "The spending limit that you set at Cloudflare is reached.", fix: `raise it there, then ${way ?? GOES_ON}` };
}

/**
 * What a call to a service, or the disk, did in plain words, or null for another error. `why`: the service's own words,
 * without the call, which `--verbose` shows. `now`: this computer's time.
 */
export function plainly(e: unknown, now = Date.now()): { what: string; why?: string; fix: string } | null {
  if ((e as { code?: unknown } | null)?.code === "ENOSPC") return { what: "This computer's disk is full.", fix: ROOM };
  if (!(e instanceof ApiError)) return null;
  if (e.status === 0) return { what: `${WHO[e.service]} did not answer.`, fix: `look at your network, then ${GOES_ON}` };
  const limit = atItsLimit(e, now);
  if (limit !== null) return limit;
  const said = e.message.replace(/^.*?\b(?:GET|POST|PUT|PATCH|DELETE) \S+: /s, "");
  return { what: `${WHO[e.service]} answered with ${e.status}.`, ...(said.startsWith("HTTP ") ? {} : { why: said }), fix: GOES_ON };
}

/** What setup prints when it stops. `verbose`: also the call that failed, or where an unexpected error came from. */
export function report(e: unknown, write: (s: string) => void, verbose = false, now = Date.now()): void {
  const look = lookOf(process.stderr);
  const say = (lines: string[]) => write(`${lines.join("\n")}\n`);
  if (e instanceof SetupError) return say(problemLines(look, { what: e.message, why: e.why, fix: e.hint }));
  const plain = plainly(e, now);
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
