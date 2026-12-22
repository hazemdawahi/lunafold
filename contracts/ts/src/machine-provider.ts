// MachineProvider seam (contracts/machine.md §2): implemented in providers/ by the Fly, own-machine and local
// providers; used by the router (status, start, stop, resize, sizes) and by setup (the setup-only members).
import type { ErrorCode, Plan, ProviderKind, ProviderState, ProviderStatus, SizeId, SizeOption } from "./index.ts";
import { ERROR_CODES } from "./index.ts";

/** Codes a provider throws (machine.md §3.4), plus `invalid_state` for resize on a running machine. */
export type ProviderErrorCode = Extract<
  ErrorCode,
  | "provider_auth_failed"
  | "provider_rate_limited"
  | "machine_insufficient_capacity"
  | "machine_not_found"
  | "machine_lease_conflict"
  | "machine_start_timeout"
  | "machine_crashed"
  | "provider_unavailable"
  | "provider_error"
  | "invalid_state"
>;

export class ProviderError extends Error {
  readonly code: ProviderErrorCode;
  readonly retryable: boolean;
  /** HTTP status of the provider API answer, when there was one. */
  readonly providerStatus?: number;
  readonly retryAfterMs?: number;

  constructor(code: ProviderErrorCode, message: string, opts: { providerStatus?: number; retryAfterMs?: number; cause?: unknown } = {}) {
    super(message, opts.cause === undefined ? undefined : { cause: opts.cause });
    this.name = "ProviderError";
    this.code = code;
    this.retryable = ERROR_CODES[code].retryable;
    if (opts.providerStatus !== undefined) this.providerStatus = opts.providerStatus;
    if (opts.retryAfterMs !== undefined) this.retryAfterMs = opts.retryAfterMs;
  }
}

export interface StopOptions {
  /** Grace period before SIGKILL; default `machineStopTimeoutS`. */
  timeoutS?: number;
}

/**
 * What the router uses. Every method is async and throws ProviderError. Methods are safe to call concurrently
 * from different requests; the Fly provider serializes its own API calls (`flyActionRateLimitPerS`).
 */
export interface MachineProvider {
  readonly kind: ProviderKind;
  /** Provider view of the machine. Never throws for a stopped or failed machine; those are states. */
  status(): Promise<ProviderStatus>;
  /**
   * Idempotent (already started = success). Resolves when the provider reports `started`; the router then waits for
   * the runner's `hello`, `machineStartTimeoutMs` in total.
   */
  start(): Promise<void>;
  /** Idempotent; SIGTERM, then SIGKILL after `timeoutS` (default `machineStopTimeoutS`). */
  stop(opts?: StopOptions): Promise<void>;
  /** Only on a stopped machine (the router drains and stops first, modes.md §8); else `invalid_state`. */
  resize(sizeId: SizeId): Promise<void>;
  /** Fly: the §3.5 table priced for the machine's region; own and local providers: `[]`. */
  sizes(): Promise<SizeOption[]>;
}

/**
 * Provider configuration, read from the Worker bindings by the router (config.md §4) and built by setup for the Fly
 * setup members. The router builds one provider per Durable Object instance (the Fly rate limiter lives in it).
 */
export interface ProviderConfig {
  kind: ProviderKind;
  /** Fly only. Secret: never log it. */
  flyApiToken?: string;
  flyApp?: string;
  flyMachineId?: string;
  /** Fly only; unset = `paid`. */
  flyPlan?: Plan;
  /** `local` only (tests): `LOCAL_PROVIDER_URL`, the E2E local provider server (machine.md §5). */
  localProviderUrl?: string | undefined;
  /** Injected for tests; defaults to the global fetch. */
  fetch?: typeof fetch;
}

/**
 * The one factory the router (B1) and setup (C2) call: providers/ `createProvider` (C1). Kind `none` is never passed
 * (no provider exists for it); `local` without `localProviderUrl` throws TypeError.
 */
export type CreateProvider = (config: ProviderConfig) => MachineProvider;

/** The app's runner machine as setup sees it (`findMachine`). */
export interface SetupMachine {
  machineId: string;
  region: string;
  /** Fly `config.image` verbatim. */
  image: string | null;
  /** The volume mounted at `/data`, when there is one. */
  volumeId: string | null;
  state: ProviderState;
}

/**
 * Setup-only members (C2, `npx lunafold init`); never called by the router. providers/ `FlyProvider` is the only Fly
 * Machines API client: setup builds it with `createFlyProvider({kind: "fly", flyApiToken, flyPlan, flyApp?,
 * flyMachineId?})` and makes every Fly call through these members and `status`/`stop` (machine.md §3.3). Errors are
 * ProviderError with the codes of machine.md §3.4.
 */
export interface MachineProviderSetup {
  /** Organizations of the token's organization-scoped entries (`GET /v1/tokens/current`); [] for an app-scoped token. */
  orgs(): Promise<{ slug: string; name: string }[]>;
  /**
   * Non-deprecated regions, nearest to Fly's `nearest` answer first (the first is the default); on the Free plan
   * without regions that need a paid plan. `priceMultiplier` against `iad` (1 when unknown).
   */
  regions(): Promise<{ code: string; name: string; priceMultiplier: number }[]>;
  /** Names of the organization's apps that start with `lunafold-` (recovery and takeover adopt one of them). */
  findApps(orgSlug: string): Promise<string[]>;
  /**
   * Creates the app with an Idempotency-Key and binds the provider to it; the same name in the same organization (an
   * earlier run) is reused. A name taken by another organization → `invalid_state` (setup picks another name).
   */
  createApp(opts: { orgSlug: string; name: string }): Promise<{ appName: string }>;
  /** Creates the encrypted `lunafold_data` volume in the bound app, or returns an unattached one an earlier run made in that region. */
  createVolume(opts: { region: string; sizeGb: number }): Promise<{ volumeId: string }>;
  /** Deletes a volume of the bound app (after a capacity failure, before another region is tried); a missing one is success. */
  deleteVolume(volumeId: string): Promise<void>;
  /**
   * Creates `lunafold-runner` stopped with the machine.md §3.3 config and binds the provider to it; an existing
   * `lunafold-runner` in that region is reused, one in another region → `invalid_state`. `image` must match
   * MACHINE_IMAGE_REF; `env` holds `LUNAFOLD_ROUTER_URL` (the provider adds the fixed variables) and never a secret
   * (TypeError).
   */
  createMachine(opts: {
    region: string;
    size: SizeId;
    image: string;
    env: Record<string, string>;
    volumeId: string;
  }): Promise<{ machineId: string }>;
  /** Binds the provider to the app's runner machine (the bound id, else the one named `lunafold-runner`); null when there is none. */
  findMachine(): Promise<SetupMachine | null>;
  /**
   * Sets `config.image` (and `metadata.lunafold_version`, the image tag) of the bound machine with `skip_launch`;
   * `invalid_state` unless it is stopped (setup stops it first). `image` must match MACHINE_IMAGE_REF.
   */
  updateImage(image: string): Promise<void>;
  /**
   * Sets app secrets; returns the secrets version to pass to updateForSecrets. Values are non-empty; at most one agent
   * credential, and setting one deletes the other (exactly one, D-25).
   */
  setSecrets(values: Record<string, string>): Promise<{ version: number }>;
  /**
   * Updates the bound machine's config with `min_secrets_version: version` and `image` in one update (skip_launch when
   * stopped), so new secrets never start an image setup did not pin (SEC-12). `image` must match MACHINE_IMAGE_REF.
   */
  updateForSecrets(version: number, image: string): Promise<void>;
  /**
   * Mints an app-scoped deploy token with an explicit expiry (`flyTokenExpiryHours`, machine.md §3). The value is a
   * secret: never log it, never store it on the laptop.
   */
  mintDeployToken(opts: { expiryHours: number }): Promise<{ token: string }>;
  /** Deletes every machine and volume of the app, then the app (data loss: setup asks the owner first). */
  destroy(): Promise<void>;
}

/** `<repository>:<version>@sha256:<64 hex>`: the only image reference setup deploys (machine.md §1.1, SEC-13). */
export const MACHINE_IMAGE_REF = /^[^\s@]+:([A-Za-z0-9_][A-Za-z0-9_.-]{0,127})@(sha256:[0-9a-f]{64})$/;

/** The `sha256:<64 hex>` digest an image reference pins, or null. */
export function imageDigestOf(ref: string | null | undefined): string | null {
  const m = /@(sha256:[0-9a-f]{64})$/.exec(ref ?? "");
  return m === null ? null : m[1]!;
}

/**
 * SEC-12 check of `ProviderStatus.image` against the reference setup recorded (`LUNAFOLD_MACHINE_IMAGE`): equal digests
 * when the expected reference pins one (the registry may spell the repository differently), else equal strings.
 */
export function sameImage(expected: string, actual: string | null): boolean {
  const digest = imageDigestOf(expected);
  return digest === null ? expected === actual : digest === imageDigestOf(actual);
}

/** machine.md §3.5: Fly guest sizes with `iad` prices in USD. */
export const FLY_SIZES = [
  { id: "small", label: "Small: 2 shared CPUs, 4 GB", cpuKind: "shared", cpus: 2, memoryMb: 4096, pricePerHourUsd: 0.0353, pricePerMonthUsd: 25.39 },
  { id: "medium", label: "Medium: 2 performance CPUs, 4 GB", cpuKind: "performance", cpus: 2, memoryMb: 4096, pricePerHourUsd: 0.0917, pricePerMonthUsd: 66.0 },
  { id: "large", label: "Large: 4 performance CPUs, 8 GB", cpuKind: "performance", cpus: 4, memoryMb: 8192, pricePerHourUsd: 0.1833, pricePerMonthUsd: 132.01 },
] as const satisfies readonly Omit<SizeOption, "regionMultiplier" | "available" | "unavailableReason">[];

export const DEFAULT_SIZE: SizeId = "small";

/**
 * The SizeOption list for a region: `iad` prices × `regionMultiplier`, rounded to 4 decimals (hour) and 2 decimals
 * (month); on the Fly Free plan performance sizes are unavailable (machine.md §3.5).
 */
export function flySizeOptions(regionMultiplier: number, flyPlan: Plan): SizeOption[] {
  const round = (n: number, digits: number) => Math.round(n * 10 ** digits) / 10 ** digits;
  return FLY_SIZES.map((s) => {
    const unavailable = flyPlan === "free" && s.cpuKind === "performance";
    return {
      ...s,
      regionMultiplier,
      pricePerHourUsd: round(s.pricePerHourUsd * regionMultiplier, 4),
      pricePerMonthUsd: round(s.pricePerMonthUsd * regionMultiplier, 2),
      available: !unavailable,
      unavailableReason: unavailable ? FLY_PAID_PLAN_REASON : null,
    };
  });
}

/** `unavailableReason` of performance sizes on the Fly Free plan. */
export const FLY_PAID_PLAN_REASON = "Needs a paid Fly plan (the Free plan has no performance machines)";

/**
 * In-memory MachineProvider for router tests (B1): `start`/`stop`/`resize` move the state at once; `failNext` makes
 * the next call of a method throw; `calls` records method names in order; `image` is what `status()` reports.
 */
export class FakeMachineProvider implements MachineProvider {
  readonly kind: ProviderKind;
  readonly calls: string[] = [];
  state: ProviderStatus["state"] = "stopped";
  size: SizeId = DEFAULT_SIZE;
  image: string | null = null;
  now: () => number = () => Date.now();
  private failures = new Map<string, ProviderError>();

  private readonly flyPlan: Plan;

  // A plain field and no parameter property: Node reads this file as it is, without a build (the tests' router fixture).
  constructor(kind: ProviderKind = "fly", flyPlan: Plan = "paid") {
    this.flyPlan = flyPlan;
    this.kind = kind;
  }

  failNext(method: "status" | "start" | "stop" | "resize" | "sizes", error: ProviderError): void {
    this.failures.set(method, error);
  }

  private enter(method: string): void {
    this.calls.push(method);
    const err = this.failures.get(method);
    if (err) {
      this.failures.delete(method);
      throw err;
    }
  }

  async status(): Promise<ProviderStatus> {
    this.enter("status");
    const size = flySizeOptions(1, this.flyPlan).find((s) => s.id === this.size) ?? null;
    return { state: this.state, providerState: this.state, region: "iad", size, image: this.image, updatedAt: this.now(), lastExit: null };
  }

  async start(): Promise<void> {
    this.enter("start");
    this.state = "started";
  }

  async stop(): Promise<void> {
    this.enter("stop");
    this.state = "stopped";
  }

  async resize(sizeId: SizeId): Promise<void> {
    this.enter("resize");
    if (this.state !== "stopped") throw new ProviderError("invalid_state", "resize needs a stopped machine");
    this.size = sizeId;
  }

  async sizes(): Promise<SizeOption[]> {
    this.enter("sizes");
    return this.kind === "fly" ? flySizeOptions(1, this.flyPlan) : [];
  }
}
