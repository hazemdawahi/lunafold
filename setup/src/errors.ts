/** A failure setup reports to the owner: `code` is stable for tests, `hint` says what to do next. */
export class SetupError extends Error {
  readonly code: string;
  readonly hint: string | undefined;

  constructor(code: string, message: string, hint?: string, options?: { cause?: unknown }) {
    super(message, options);
    this.name = "SetupError";
    this.code = code;
    this.hint = hint;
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

/** What setup prints when it stops: the message, then its hint or how to go on. */
export function report(e: unknown, write: (s: string) => void): void {
  if (e instanceof SetupError) {
    write(`\nSetup stopped: ${e.message}\n${e.hint ? `${e.hint}\n` : ""}`);
  } else if (e instanceof ApiError) {
    write(`\nSetup stopped: ${e.message}\nRe-run setup to continue; finished steps are skipped.\n`);
  } else {
    write(`\nSetup stopped by an unexpected error: ${e instanceof Error ? (e.stack ?? e.message) : String(e)}\n`);
  }
}

export const aborted = (what = "Stopped at your request."): SetupError => new SetupError("aborted", what);
