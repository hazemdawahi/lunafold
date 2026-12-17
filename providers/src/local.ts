// Local provider (machine.md §5): HTTP to the E2E server at LOCAL_PROVIDER_URL, which runs `lunafold runner` as a
// local process. `GET /status`, `POST /start`, `POST /stop`, `POST /resize {"size"}` each answer ProviderStatus JSON.
import { systemClock, type Clock } from "./clock.ts";
import {
  DEFAULTS,
  ProviderError,
  type MachineProvider,
  type ProviderErrorCode,
  type ProviderExit,
  type ProviderState,
  type ProviderStatus,
  type SizeId,
  type SizeOption,
  type StopOptions,
} from "./contracts.ts";
import { isObject, malformed, mapHttpFailure, networkFailure, stringField } from "./errors.ts";
import { sizeById } from "./fly/sizes.ts";
import { isCrash } from "./fly/state.ts";

const PROVIDER_CODES: ReadonlySet<string> = new Set<ProviderErrorCode>([
  "provider_auth_failed",
  "provider_rate_limited",
  "machine_insufficient_capacity",
  "machine_not_found",
  "machine_lease_conflict",
  "machine_start_timeout",
  "machine_crashed",
  "provider_unavailable",
  "provider_error",
  "invalid_state",
]);
/** Spacing of GET /status while the server reports a transition (config.md §9). */
const POLL_MS = DEFAULTS.localProviderPollMs;
const STATES: ReadonlySet<string> = new Set<ProviderState>([
  "stopped",
  "starting",
  "started",
  "stopping",
  "failed",
  "destroyed",
  "always_on",
  "unknown",
]);

export interface LocalProviderOptions {
  /** `LOCAL_PROVIDER_URL`, e.g. `http://127.0.0.1:18790`. */
  url: string;
  fetch?: typeof fetch | undefined;
  clock?: Clock | undefined;
}

export class LocalProvider implements MachineProvider {
  readonly kind = "local" as const;
  private readonly base: string;
  private readonly fetchFn: typeof fetch;
  private readonly clock: Clock;

  constructor(opts: LocalProviderOptions) {
    let url: URL;
    try {
      url = new URL(opts.url);
    } catch {
      throw new TypeError("LOCAL_PROVIDER_URL must be an http:// URL");
    }
    if (url.protocol !== "http:" && url.protocol !== "https:") throw new TypeError("LOCAL_PROVIDER_URL must be an http:// URL");
    this.base = url.toString().replace(/\/+$/, "");
    this.fetchFn = opts.fetch ?? ((input: string | URL | Request, init?: RequestInit) => fetch(input, init));
    this.clock = opts.clock ?? systemClock;
  }

  status(): Promise<ProviderStatus> {
    const what = "read the local machine status";
    return this.call("GET", "/status", what, this.clock.now() + DEFAULTS.machineStartTimeoutMs);
  }

  /** Resolves once the server reports `started`; a `starting` answer is followed with GET /status until then. */
  async start(): Promise<void> {
    const what = "start the local machine";
    const deadline = this.clock.now() + DEFAULTS.machineStartTimeoutMs;
    let s = await this.call("POST", "/start", what, deadline);
    for (;;) {
      if (s.state === "started" || s.state === "always_on") return;
      if (s.state !== "starting") {
        if (isCrash(s.lastExit)) throw new ProviderError("machine_crashed", `${what}: the runner exited with code ${s.lastExit?.exitCode}`);
        throw new ProviderError("provider_error", `${what}: the local provider answered ${s.state}`);
      }
      if (!(await this.pause(deadline))) {
        throw new ProviderError("machine_start_timeout", `${what}: still starting after ${DEFAULTS.machineStartTimeoutMs / 1000} s`);
      }
      s = await this.call("GET", "/status", what, deadline);
    }
  }

  /**
   * The local server applies its own stop grace period; `timeoutS` is not sent (machine.md §5 lists no body). It
   * bounds the wait, as for Fly: a `stopping` answer is followed with GET /status for `timeoutS` + `flyWaitTimeoutS`.
   */
  async stop(opts: StopOptions = {}): Promise<void> {
    const what = "stop the local machine";
    const timeoutS = opts.timeoutS ?? DEFAULTS.machineStopTimeoutS;
    if (!Number.isInteger(timeoutS) || timeoutS < 1) throw new RangeError("stop timeoutS must be a whole number of seconds ≥ 1");
    const deadline = this.clock.now() + (timeoutS + DEFAULTS.flyWaitTimeoutS) * 1000;
    let s = await this.call("POST", "/stop", what, deadline);
    for (;;) {
      if (s.state === "stopped" || s.state === "failed" || s.state === "destroyed") return;
      if (s.state !== "stopping") throw new ProviderError("provider_error", `${what}: the local provider answered ${s.state}`);
      if (!(await this.pause(deadline))) throw new ProviderError("provider_error", `${what}: still stopping after ${timeoutS + DEFAULTS.flyWaitTimeoutS} s`);
      s = await this.call("GET", "/status", what, deadline);
    }
  }

  async resize(sizeId: SizeId): Promise<void> {
    sizeById(sizeId);
    await this.call("POST", "/resize", "resize the local machine", this.clock.now() + DEFAULTS.machineStartTimeoutMs, { size: sizeId });
  }

  async sizes(): Promise<SizeOption[]> {
    return [];
  }

  /** Waits one poll interval, never past `deadline`; false when no time is left for another status read. */
  private async pause(deadline: number): Promise<boolean> {
    const left = deadline - this.clock.now();
    if (left <= POLL_MS) return false;
    await this.clock.sleep(POLL_MS);
    return true;
  }

  /** One request, abandoned at `deadline` (a hung server is `provider_unavailable`, like an unreachable one). */
  private async call(method: "GET" | "POST", path: string, what: string, deadline: number, body?: unknown): Promise<ProviderStatus> {
    const headers: Record<string, string> = { accept: "application/json" };
    const controller = new AbortController();
    const init: RequestInit = { method, headers, signal: controller.signal };
    if (body !== undefined) {
      headers["content-type"] = "application/json";
      init.body = JSON.stringify(body);
    }
    const fetchFn = this.fetchFn;
    const cancel = this.clock.setTimer(Math.max(0, deadline - this.clock.now()), () => controller.abort());
    let res: Response;
    let text: string;
    try {
      res = await fetchFn(this.base + path, init);
      text = await res.text();
    } catch (cause) {
      throw controller.signal.aborted
        ? new ProviderError("provider_unavailable", `${what}: no answer from the local provider in time`, { cause })
        : networkFailure(what, cause);
    } finally {
      cancel();
    }
    let json: unknown;
    try {
      json = text.trim() === "" ? undefined : JSON.parse(text);
    } catch {
      json = undefined;
    }
    if (!res.ok) throw this.failure(res, json, text, what);
    return asStatus(json, what);
  }

  /** The E2E server may answer the files-api error envelope with a provider code; else map the HTTP status. */
  private failure(res: Response, json: unknown, text: string, what: string): ProviderError {
    const error = isObject(json) && isObject(json.error) ? json.error : undefined;
    const code = error ? stringField(error, "code") : undefined;
    if (code !== undefined && PROVIDER_CODES.has(code)) {
      const message = stringField(error ?? {}, "message") ?? code;
      const retryAfterMs = error?.retryAfterMs;
      return new ProviderError(code as ProviderErrorCode, `${what}: ${message}`, {
        providerStatus: res.status,
        ...(typeof retryAfterMs === "number" && retryAfterMs >= 0 ? { retryAfterMs } : {}),
      });
    }
    return mapHttpFailure({ status: res.status, body: json, text, headers: res.headers }, { what, now: this.clock.now() });
  }
}

function asStatus(json: unknown, what: string): ProviderStatus {
  if (!isObject(json)) throw malformed(what, "expected ProviderStatus JSON");
  const { state, providerState, region, size, image, updatedAt, lastExit } = json;
  if (typeof state !== "string") throw malformed(what, "state is not a string");
  if (typeof providerState !== "string") throw malformed(what, "providerState is not a string");
  if (region !== null && typeof region !== "string") throw malformed(what, "region is not a string or null");
  if (image !== null && typeof image !== "string") throw malformed(what, "image is not a string or null");
  if (!isTimestamp(updatedAt)) throw malformed(what, "updatedAt is not a timestamp");
  return {
    state: STATES.has(state) ? (state as ProviderState) : "unknown",
    providerState,
    region,
    size: asSize(size, what),
    image,
    updatedAt,
    lastExit: asExit(lastExit, what),
  };
}

function asSize(size: unknown, what: string): SizeOption | null {
  if (size === null) return null;
  if (!isObject(size) || typeof size.id !== "string" || !["small", "medium", "large"].includes(size.id)) {
    throw malformed(what, "size is not a SizeOption or null");
  }
  const numbers = ["cpus", "memoryMb", "regionMultiplier", "pricePerHourUsd", "pricePerMonthUsd"];
  const ok =
    typeof size.label === "string" &&
    (size.cpuKind === "shared" || size.cpuKind === "performance") &&
    numbers.every((k) => typeof size[k] === "number" && Number.isFinite(size[k])) &&
    typeof size.available === "boolean" &&
    (size.unavailableReason === null || typeof size.unavailableReason === "string");
  if (!ok) throw malformed(what, "size is not a SizeOption or null");
  // Only the known fields: the router re-sends this status, and v1 schemas are closed.
  return {
    id: size.id as SizeOption["id"],
    label: size.label as string,
    cpuKind: size.cpuKind as SizeOption["cpuKind"],
    cpus: size.cpus as number,
    memoryMb: size.memoryMb as number,
    regionMultiplier: size.regionMultiplier as number,
    pricePerHourUsd: size.pricePerHourUsd as number,
    pricePerMonthUsd: size.pricePerMonthUsd as number,
    available: size.available as boolean,
    unavailableReason: size.unavailableReason as string | null,
  };
}

function asExit(exit: unknown, what: string): ProviderExit | null {
  if (exit === null) return null;
  if (!isObject(exit) || !Number.isInteger(exit.exitCode) || typeof exit.oomKilled !== "boolean" || !isTimestamp(exit.at)) {
    throw malformed(what, "lastExit is not {exitCode, oomKilled, at} or null");
  }
  return { exitCode: exit.exitCode as number, oomKilled: exit.oomKilled, at: exit.at };
}

function isTimestamp(x: unknown): x is number {
  return typeof x === "number" && Number.isInteger(x) && x >= 0;
}
