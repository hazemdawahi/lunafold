// Fly Machines provider (machine.md §3): the router's MachineProvider and the setup-only members.
import { systemClock, type Clock } from "../clock.ts";
import {
  DEFAULTS,
  FLY_PAID_PLAN_REASON,
  flySizeOptions,
  ProviderError,
  type MachineProvider,
  type MachineProviderSetup,
  type Plan,
  type ProviderExit,
  type ProviderStatus,
  type SetupMachine,
  type SizeId,
  type SizeOption,
  type StopOptions,
} from "../contracts.ts";
import { isObject, isTransient, malformed, stringField } from "../errors.ts";
import { FlyApi, GET_MACHINE_ACTION } from "./api.ts";
import {
  createFlyApp,
  createFlyMachine,
  createFlyVolume,
  DATA_PATH,
  deleteFlyVolume,
  imageTag,
  listLunafoldApps,
  listOrgs,
  listRegions,
  MACHINE_NAME,
  mintFlyDeployToken,
  setFlySecrets,
  withImage,
  type CreateMachineOptions,
} from "./setup.ts";
import { guestFor, guestIs, regionMultiplier, sizeById, sizeOfGuest } from "./sizes.ts";
import { isCrash, lastExit, mapFlyState, newestEvent } from "./state.ts";
import { asEvents, asMachine, asMachines, asVolumes, type FlyMachine, type FlyMachineConfig, type FlyMachineEvent } from "./types.ts";

/** machine.md §3.2: `POST …/lease {"ttl": 60}`. */
const LEASE_TTL_S = 60;
/** machine.md §3.2: `GET …/events?limit=20`. */
const EVENTS_LIMIT = 20;
/** Fly allows a stop timeout of at most 5 minutes (config.md §9 `machineStopTimeoutS`, max 300). */
const MAX_STOP_TIMEOUT_S = 300;
/** Fly app names in URL paths: lowercase letters, digits and dashes (setup names apps `lunafold-<rand6>`). */
const APP_NAME = /^[a-z0-9][a-z0-9-]*$/;

export interface FlyProviderOptions {
  /** Deploy token (router) or org token (setup), sent verbatim. Secret: never logged. */
  token?: string | undefined;
  app?: string | undefined;
  machineId?: string | undefined;
  /** `FLY_PLAN`; default `paid`, as in FakeMachineProvider. */
  plan?: Plan | undefined;
  fetch?: typeof fetch | undefined;
  clock?: Clock | undefined;
  /** Default `https://api.machines.dev/v1`. */
  baseUrl?: string | undefined;
}

type Op = "start" | "stop" | "resize" | "update" | "destroy";
type WaitState = "started" | "stopped" | "destroyed";

export class FlyProvider implements MachineProvider, MachineProviderSetup {
  readonly kind = "fly" as const;
  readonly plan: Plan;
  private app: string | undefined;
  private machineId: string | undefined;
  private region: string | undefined;
  private readonly api: FlyApi;
  private readonly clock: Clock;
  /** lastExit of the event list read when the machine's newest event had this id. */
  private exitCache: { key: string; exit: ProviderExit | null } | undefined;
  private tail: Promise<void> = Promise.resolve();
  private last: { op: Op; done: Promise<void>; settled: boolean } | undefined;

  constructor(opts: FlyProviderOptions = {}) {
    this.clock = opts.clock ?? systemClock;
    this.plan = opts.plan ?? "paid";
    this.app = opts.app || undefined;
    this.machineId = opts.machineId || undefined;
    const fetchFn = opts.fetch ?? ((input: string | URL | Request, init?: RequestInit) => fetch(input, init));
    this.api = new FlyApi({ token: opts.token || undefined, fetch: fetchFn, clock: this.clock, ...(opts.baseUrl ? { baseUrl: opts.baseUrl } : {}) });
  }

  /** The app this provider manages (set by createApp during setup). */
  get appName(): string | undefined {
    return this.app;
  }

  /** The machine this provider manages (set by createMachine during setup). */
  get machine(): string | undefined {
    return this.machineId;
  }

  async status(): Promise<ProviderStatus> {
    const what = "read the machine status";
    const m = await this.getMachine(what);
    return {
      state: mapFlyState(m.state),
      providerState: m.state,
      region: m.region ?? null,
      size: sizeOfGuest(m.config?.guest, m.region, this.plan),
      image: typeof m.config?.image === "string" ? m.config.image : null,
      updatedAt: timestampOf(m.updated_at) ?? this.clock.now(),
      lastExit: await this.exitOf(m, what),
    };
  }

  /** Concurrent calls share one start; a start asked for after a stop runs after it. */
  start(): Promise<void> {
    return this.exclusive("start", true, () => this.startMachine());
  }

  async stop(opts: StopOptions = {}): Promise<void> {
    const timeoutS = opts.timeoutS ?? DEFAULTS.machineStopTimeoutS;
    if (!Number.isInteger(timeoutS) || timeoutS < 1 || timeoutS > MAX_STOP_TIMEOUT_S) {
      throw new RangeError(`stop timeoutS must be a whole number of seconds from 1 to ${MAX_STOP_TIMEOUT_S}`);
    }
    return this.exclusive("stop", true, () => this.stopMachine(timeoutS));
  }

  async resize(sizeId: SizeId): Promise<void> {
    const size = sizeById(sizeId);
    if (this.plan === "free" && size.cpuKind === "performance") {
      throw new ProviderError("invalid_state", `resize the machine to ${sizeId}: ${FLY_PAID_PLAN_REASON}`);
    }
    return this.exclusive("resize", false, () => this.resizeMachine(sizeId));
  }

  async sizes(): Promise<SizeOption[]> {
    const region = this.region ?? (await this.getMachine("read the machine region")).region;
    return flySizeOptions(regionMultiplier(region), this.plan);
  }

  // Setup-only members (machine.md §3.3).

  orgs(): Promise<{ slug: string; name: string }[]> {
    return listOrgs(this.api);
  }

  regions(): Promise<{ code: string; name: string; priceMultiplier: number }[]> {
    return listRegions(this.api, this.plan);
  }

  async findApps(orgSlug: string): Promise<string[]> {
    if (!orgSlug) throw new TypeError("orgSlug is required");
    return listLunafoldApps(this.api, orgSlug);
  }

  async createApp(opts: { orgSlug: string; name: string }): Promise<{ appName: string }> {
    if (!APP_NAME.test(opts.name)) throw new TypeError(`invalid Fly app name ${JSON.stringify(opts.name)}`);
    if (!opts.orgSlug) throw new TypeError("orgSlug is required");
    const appName = await createFlyApp(this.api, opts);
    this.app = appName;
    return { appName };
  }

  async createVolume(opts: { region: string; sizeGb: number }): Promise<{ volumeId: string }> {
    return { volumeId: await createFlyVolume(this.api, this.requireApp("create the volume"), this.plan, opts) };
  }

  async deleteVolume(volumeId: string): Promise<void> {
    if (!volumeId) throw new TypeError("volumeId is required");
    return deleteFlyVolume(this.api, this.requireApp("delete the volume"), volumeId);
  }

  async createMachine(opts: CreateMachineOptions): Promise<{ machineId: string }> {
    const m = await createFlyMachine(this.api, this.requireApp("create the machine"), this.plan, opts);
    this.machineId = m.id;
    this.region = m.region ?? opts.region;
    this.exitCache = undefined;
    return { machineId: m.id };
  }

  /** The bound machine if the app still has it, else the one named `lunafold-runner`; binds the provider to it. */
  async findMachine(): Promise<SetupMachine | null> {
    const what = "find the runner machine";
    const app = this.requireApp(what);
    const list = await this.api.call({ method: "GET", path: `/apps/${encodeURIComponent(app)}/machines`, action: "list_machines", what });
    const machines = asMachines(list.body, what).filter((m) => mapFlyState(m.state) !== "destroyed");
    const m = machines.find((x) => this.machineId !== undefined && x.id === this.machineId) ?? machines.find((x) => x.name === MACHINE_NAME);
    if (m === undefined) return null;
    if (typeof m.region !== "string" || m.region === "") throw malformed(what, "the machine has no region");
    if (m.id !== this.machineId) this.exitCache = undefined;
    this.machineId = m.id;
    this.region = m.region;
    return {
      machineId: m.id,
      region: m.region,
      image: typeof m.config?.image === "string" ? m.config.image : null,
      volumeId: dataVolumeOf(m.config),
      state: mapFlyState(m.state),
    };
  }

  /** Sets the stopped machine's image and its tag in `metadata.lunafold_version` (machine.md §3.3). */
  async updateImage(image: string): Promise<void> {
    imageTag(image);
    return this.exclusive("update", false, () => this.replaceImage(image));
  }

  async setSecrets(values: Record<string, string>): Promise<{ version: number }> {
    return { version: await setFlySecrets(this.api, this.requireApp("set the app secrets"), values) };
  }

  async updateForSecrets(version: number, image: string): Promise<void> {
    if (!Number.isInteger(version) || version < 0) throw new RangeError("version must be the secrets version setSecrets returned");
    imageTag(image);
    return this.exclusive("update", false, () => this.applySecrets(version, image));
  }

  async mintDeployToken(opts: { expiryHours: number }): Promise<{ token: string }> {
    return { token: await mintFlyDeployToken(this.api, this.requireApp("mint the deploy token"), opts.expiryHours) };
  }

  /** Destroys every machine and volume of the app, then the app. The volume's data is lost. */
  destroy(): Promise<void> {
    return this.exclusive("destroy", true, () => this.destroyAll());
  }

  /** Mutations run one at a time; a call joins the last queued one of the same kind when `joinable`. */
  private exclusive(op: Op, joinable: boolean, run: () => Promise<void>): Promise<void> {
    const last = this.last;
    if (joinable && last !== undefined && last.op === op && !last.settled) return last.done;
    const done = this.tail.then(run);
    const entry = { op, done, settled: false };
    const settle = () => {
      entry.settled = true;
    };
    done.then(settle, settle);
    this.tail = done.catch(() => undefined);
    this.last = entry;
    return done;
  }

  private async startMachine(): Promise<void> {
    const what = "start the machine";
    const deadline = this.clock.now() + DEFAULTS.machineStartTimeoutMs;
    let requested = false;
    let marker: FlyMachineEvent | undefined;
    let state: string | undefined;
    let lastError: ProviderError | undefined;
    for (;;) {
      if (this.clock.now() >= deadline) {
        if (state === undefined && lastError) throw lastError;
        throw new ProviderError(
          "machine_start_timeout",
          `${what}: the machine was not started within ${DEFAULTS.machineStartTimeoutMs / 1000} s (last state ${state ?? "unknown"})`,
        );
      }
      try {
        const m = await this.getMachine(what, deadline);
        state = m.state;
        switch (mapFlyState(m.state)) {
          case "started":
            return;
          case "destroyed":
            throw new ProviderError("machine_not_found", `${what}: the machine is ${m.state}; run \`lunafold setup\` to create it again`);
          case "stopping":
            await this.waitFor(m, "stopped", deadline, what, m.version);
            break;
          case "stopped":
          case "failed":
            if (requested) await this.throwIfCrashed(m.state, marker, deadline, what);
            marker ??= newestEvent(m.events) ?? newestEvent(await this.listEvents(what, deadline));
            await this.api.call({ method: "POST", path: `${this.machinePath(what)}/start`, action: "start", what, conflict: "machine_lease_conflict", deadline });
            requested = true;
            if (await this.waitFor(m, "started", deadline, what)) return;
            break;
          default:
            if (await this.waitFor(m, "started", deadline, what)) return;
        }
      } catch (err) {
        if (!isTransient(err)) throw err;
        lastError = err;
        await this.pause(lastError, deadline);
      }
    }
  }

  /** After our start request the machine is down again: report a crash (machine.md §3.4) or a failed launch. */
  private async throwIfCrashed(state: string, marker: FlyMachineEvent | undefined, deadline: number, what: string): Promise<void> {
    const exit = lastExit(await this.listEvents(what, deadline), marker);
    if (exit !== null && isCrash(exit)) {
      const oom = exit.oomKilled ? ", out of memory" : "";
      throw new ProviderError("machine_crashed", `${what}: the machine exited with code ${exit.exitCode}${oom}`);
    }
    if (mapFlyState(state) === "failed") throw new ProviderError("provider_error", `${what}: Fly could not launch the machine (state ${state})`);
  }

  private async stopMachine(timeoutS: number): Promise<void> {
    const what = "stop the machine";
    const deadline = this.clock.now() + (timeoutS + DEFAULTS.flyWaitTimeoutS) * 1000;
    let requested = false;
    let state: string | undefined;
    let lastError: ProviderError | undefined;
    for (;;) {
      if (this.clock.now() >= deadline) {
        if (state === undefined && lastError) throw lastError;
        throw new ProviderError("provider_error", `${what}: the machine is still ${state ?? "unknown"} after ${timeoutS + DEFAULTS.flyWaitTimeoutS} s`);
      }
      try {
        const m = await this.getMachine(what, deadline);
        state = m.state;
        switch (mapFlyState(m.state)) {
          case "stopped":
          case "failed":
          case "destroyed":
            return;
          case "starting":
            if (!requested) {
              await this.waitFor(m, "started", deadline, what);
              break;
            }
            if (await this.waitFor(m, "stopped", deadline, what, m.version)) return;
            break;
          case "stopping":
            if (await this.waitFor(m, "stopped", deadline, what, m.version)) return;
            break;
          default:
            if (!requested) {
              await this.api.call({
                method: "POST",
                path: `${this.machinePath(what)}/stop`,
                action: "stop",
                what,
                body: { signal: "SIGTERM", timeout: `${timeoutS}s` },
                conflict: "machine_lease_conflict",
                deadline,
              });
              requested = true;
            }
            if (await this.waitFor(m, "stopped", deadline, what, m.version)) return;
        }
      } catch (err) {
        if (!isTransient(err)) throw err;
        lastError = err;
        await this.pause(lastError, deadline);
      }
    }
  }

  private async resizeMachine(sizeId: SizeId): Promise<void> {
    const what = `resize the machine to ${sizeId}`;
    const updated = await this.withLease(what, async (nonce) => {
      const m = await this.getMachine(what);
      if (!isDown(m.state)) throw new ProviderError("invalid_state", `${what}: the machine must be stopped first (it is ${m.state})`);
      if (guestIs(m.config?.guest, sizeId)) return undefined;
      const config = { ...configOf(m, what), guest: guestFor(sizeId) };
      return this.update(nonce, what, { config, ...versionOf(m), skip_launch: true });
    });
    if (updated) await this.settle(updated, "stopped", what);
  }

  /** Checked before the lease, so a running machine gets no request that changes it, and again under the lease. */
  private async replaceImage(image: string): Promise<void> {
    const what = "update the machine image";
    const mustBeDown = (m: FlyMachine) => {
      if (!isDown(m.state)) throw new ProviderError("invalid_state", `${what}: the machine must be stopped first (it is ${m.state})`);
    };
    mustBeDown(await this.getMachine(what));
    const updated = await this.withLease(what, async (nonce) => {
      const m = await this.getMachine(what);
      mustBeDown(m);
      const config = configOf(m, what);
      const metadata = isObject(config.metadata) ? config.metadata : {};
      if (config.image === image && metadata.lunafold_version === imageTag(image)) return undefined;
      return this.update(nonce, what, { config: withImage(config, image), ...versionOf(m), skip_launch: true });
    });
    if (updated) await this.settle(updated, "stopped", what);
  }

  private async applySecrets(version: number, image: string): Promise<void> {
    const what = "apply the new secrets to the machine";
    const { machine, target } = await this.withLease(what, async (nonce) => {
      const m = await this.getMachine(what);
      const state = mapFlyState(m.state);
      if (state === "destroyed") throw new ProviderError("machine_not_found", `${what}: the machine is ${m.state}`);
      if (state !== "started" && !isDown(m.state)) {
        throw new ProviderError("invalid_state", `${what}: the machine is ${m.state}; retry once it is stopped`);
      }
      const running = state === "started";
      // The pinned image goes in the same update, so the new secrets never start an image setup did not pin (SEC-12).
      const config = withImage(configOf(m, what), image);
      const body = { config, ...versionOf(m), min_secrets_version: version, ...(running ? {} : { skip_launch: true }) };
      return { machine: await this.update(nonce, what, body), target: running ? ("started" as const) : ("stopped" as const) };
    });
    await this.settle(machine, target, what);
  }

  private async destroyAll(): Promise<void> {
    const what = "destroy the Fly app";
    const app = this.requireApp(what);
    const base = `/apps/${encodeURIComponent(app)}`;
    const list = await this.api.call({ method: "GET", path: `${base}/machines`, action: "list_machines", what, allow: [404] });
    if (list.status !== 404) {
      for (const m of asMachines(list.body, what)) {
        if (mapFlyState(m.state) === "destroyed") continue;
        const path = `${base}/machines/${encodeURIComponent(m.id)}`;
        await this.api.call({ method: "DELETE", path, action: "delete_machine", what, query: { force: true }, conflict: "machine_lease_conflict", allow: [404] });
        await this.awaitDestroyed(path, what);
      }
      const volumes = await this.api.call({ method: "GET", path: `${base}/volumes`, action: "list_volumes", what, allow: [404] });
      for (const v of volumes.status === 404 ? [] : asVolumes(volumes.body, what)) {
        if (/destroy/.test(v.state ?? "")) continue;
        await this.api.call({ method: "DELETE", path: `${base}/volumes/${encodeURIComponent(v.id)}`, action: "delete_volume", what, allow: [404] });
      }
      await this.api.call({ method: "DELETE", path: base, action: "delete_app", what, allow: [404] });
    }
    this.app = undefined;
    this.machineId = undefined;
    this.region = undefined;
    this.exitCache = undefined;
  }

  /** Waits (bounded by `machineStartTimeoutMs`) until a force-deleted machine is gone, so its volume can go next. */
  private async awaitDestroyed(path: string, what: string): Promise<void> {
    const deadline = this.clock.now() + DEFAULTS.machineStartTimeoutMs;
    while (this.clock.now() < deadline) {
      const timeout = Math.min(DEFAULTS.flyWaitTimeoutS, Math.floor((deadline - this.clock.now()) / 1000));
      if (timeout < 1) break;
      const res = await this.api.call({ method: "GET", path: `${path}/wait`, action: "wait", what, query: { state: "destroyed", timeout }, allow: [404, 408], deadline });
      if (res.status !== 408) return;
    }
    throw new ProviderError("provider_error", `${what}: a machine was not destroyed in time`);
  }

  private async withLease<T>(what: string, fn: (nonce: string) => Promise<T>): Promise<T> {
    const path = `${this.machinePath(what)}/lease`;
    const res = await this.api.call({ method: "POST", path, action: "lease", what, body: { ttl: LEASE_TTL_S }, conflict: "machine_lease_conflict", allow: [412] });
    // Spec, Machines_create_lease 412: "The Machine or its lease changed during acquisition", a conflict like 409.
    if (res.status === 412) {
      throw new ProviderError("machine_lease_conflict", `${what}: conflict (HTTP 412): the machine or its lease changed while taking the lease`, {
        providerStatus: 412,
      });
    }
    const data = isObject(res.body) && isObject(res.body.data) ? res.body.data : undefined;
    const nonce = typeof data?.nonce === "string" && data.nonce !== "" ? data.nonce : undefined;
    if (nonce === undefined) throw malformed(what, "expected a lease nonce");
    try {
      return await fn(nonce);
    } finally {
      // Best effort: an unreleased lease expires after LEASE_TTL_S.
      await this.api
        .call({ method: "DELETE", path, action: "release_lease", what, headers: { "fly-machine-lease-nonce": nonce }, allow: [403, 404] })
        .catch(() => undefined);
    }
  }

  private async update(nonce: string, what: string, body: Record<string, unknown>): Promise<FlyMachine> {
    const res = await this.api.call({
      method: "POST",
      path: this.machinePath(what),
      action: "update",
      what,
      body,
      headers: { "fly-machine-lease-nonce": nonce },
      conflict: "machine_lease_conflict",
    });
    this.exitCache = undefined;
    return asMachine(res.body, what);
  }

  /** Waits until the updated version of the machine is `target`, within `machineStartTimeoutMs`. */
  private async settle(updated: FlyMachine, target: "started" | "stopped", what: string): Promise<void> {
    const deadline = this.clock.now() + DEFAULTS.machineStartTimeoutMs;
    let state = updated.state;
    while (this.clock.now() < deadline) {
      try {
        if (await this.waitFor(updated, target, deadline, what, updated.version)) return;
        state = (await this.getMachine(what, deadline)).state;
        if (mapFlyState(state) === target) return;
      } catch (err) {
        if (!isTransient(err)) throw err;
        await this.pause(err, deadline);
      }
    }
    const code = target === "started" ? "machine_start_timeout" : "provider_error";
    throw new ProviderError(code, `${what}: the updated machine did not reach ${target} in time (it is ${state})`);
  }

  /** One `wait` call (machine.md §3.2): true when the machine reached `state`, false when the wait timed out. */
  private async waitFor(m: FlyMachine, state: WaitState, deadline: number, what: string, version?: string): Promise<boolean> {
    const timeout = Math.min(DEFAULTS.flyWaitTimeoutS, Math.floor((deadline - this.clock.now()) / 1000));
    if (timeout < 1) return false;
    const res = await this.api.call({
      method: "GET",
      path: `${this.machinePathOf(m.id)}/wait`,
      action: "wait",
      what,
      query: { state, timeout, version },
      allow: [408],
      deadline,
    });
    return res.status !== 408;
  }

  private async pause(err: ProviderError, deadline: number): Promise<void> {
    const delay = err.retryAfterMs ?? Math.ceil(1000 / DEFAULTS.flyActionRateLimitPerS);
    await this.clock.sleep(Math.max(0, Math.min(delay, deadline - this.clock.now())));
  }

  private async getMachine(what: string, deadline?: number): Promise<FlyMachine> {
    const res = await this.api.call({ method: "GET", path: this.machinePath(what), action: GET_MACHINE_ACTION, what, deadline });
    const m = asMachine(res.body, what);
    if (m.region) this.region = m.region;
    return m;
  }

  /** A machine that is gone (destroyed between calls) has no events to report, not an error. */
  private async listEvents(what: string, deadline?: number): Promise<FlyMachineEvent[]> {
    const res = await this.api.call({
      method: "GET",
      path: `${this.machinePath(what)}/events`,
      action: "list_events",
      what,
      query: { limit: EVENTS_LIMIT },
      allow: [404],
      deadline,
    });
    return res.status === 404 ? [] : asEvents(res.body, what);
  }

  /**
   * lastExit (machine.md §3.2). The machine's own `events` are its newest, so an exit among them is the newest exit;
   * otherwise the event list is read, and reused while the machine's newest event stays the same.
   */
  private async exitOf(m: FlyMachine, what: string): Promise<ProviderExit | null> {
    const own = lastExit(m.events);
    if (own !== null) return own;
    const key = newestEvent(m.events)?.id;
    if (key !== undefined && this.exitCache?.key === key) return this.exitCache.exit;
    const exit = lastExit(await this.listEvents(what));
    if (key !== undefined) this.exitCache = { key, exit };
    return exit;
  }

  private machinePath(what: string): string {
    if (!this.app || !this.machineId) {
      throw new ProviderError("machine_not_found", `${what}: no Fly machine is configured; run \`lunafold setup\``);
    }
    return this.machinePathOf(this.machineId);
  }

  private machinePathOf(id: string): string {
    return `/apps/${encodeURIComponent(this.app ?? "")}/machines/${encodeURIComponent(id)}`;
  }

  private requireApp(what: string): string {
    if (!this.app) throw new ProviderError("machine_not_found", `${what}: no Fly app is configured; create it first`);
    return this.app;
  }
}

/** Down: safe to update without a running workload (stopped, created, suspended, archived, failed). */
function isDown(state: string): boolean {
  const s = mapFlyState(state);
  return s === "stopped" || s === "failed";
}

/** The whole config an update sends back. Never `incomplete_config`: it may be stale or lack fields. */
function configOf(m: FlyMachine, what: string): FlyMachineConfig {
  if (m.config === undefined) {
    throw new ProviderError("provider_unavailable", `${what}: the machine's host is not reachable, so Fly sent no config to update; try again later`);
  }
  return m.config;
}

/** The volume mounted at `/data`, if the config has one (Fly omits the config when the host is unreachable). */
function dataVolumeOf(config: FlyMachineConfig | undefined): string | null {
  const mounts = config?.mounts;
  if (!Array.isArray(mounts)) return null;
  for (const mount of mounts) {
    if (isObject(mount) && mount.path === DATA_PATH) return stringField(mount, "volume") ?? null;
  }
  return null;
}

function versionOf(m: FlyMachine): { current_version?: string } {
  return m.version ? { current_version: m.version } : {};
}

/** RFC 3339 → ms; Fly sends the zero time when the host is unreachable. */
function timestampOf(s: string | undefined): number | undefined {
  if (s === undefined) return undefined;
  const t = Date.parse(s);
  return Number.isFinite(t) && t > 0 ? t : undefined;
}
