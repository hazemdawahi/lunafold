// Machine lifecycle as the router sees it (modes.md §8, §11; machine.md §4; files-api.md §13).
import {
  DEFAULTS,
  type ErrorBody,
  type MachineState,
  type MachineStatus,
  type MachineUsage,
  type ProviderStatus,
  type Settings,
  type SizeId,
  type SizeOption,
} from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { sameImage, type MachineProvider } from "../../../contracts/ts/src/machine-provider.ts";
import { now, utcDay } from "../lib/clock.ts";
import { errorBodyOf } from "../lib/http.ts";
import type { Env } from "../env.ts";
import type { Db } from "./db.ts";
import type { StoredDevice } from "./devices.ts";
import type { Orders } from "./power/orders.ts";

type StoredState = "stopped" | "starting" | "ready" | "draining" | "stopping" | "failed";

interface MachineRec {
  state: StoredState;
  startedAt: number | null;
  lastError: ErrorBody | null;
  /** Start attempts used in this start cycle (index into machineStartRetryDelaysMs). */
  attempt: number;
  retryAt: number | null;
  startDeadline: number | null;
  drain: { reason: "resize" | "stop"; deadline: number; size: SizeId | null } | null;
  /** Start again once stopped (a start request or a resize while a session still wants the machine). */
  restart: boolean;
  /** The owner stopped it, and nobody asked for it since: no session starts it by itself (modes.md §8, D-453). */
  held?: boolean;
  usage: MachineUsage;
  /** Run-time accrual start (the runner's hello → stopped), for machineDailyRunMaxS. */
  runSince: number | null;
  status: Pick<ProviderStatus, "image" | "region" | "size" | "updatedAt"> | null;
}

/** What the machine needs from the rest of the DO. */
export interface MachineHost {
  readonly env: Env;
  readonly db: Db;
  /** The stop and the start of an own machine (power.md §10). */
  readonly orders: Orders;
  provider(): MachineProvider | null;
  settings(): Settings;
  updateMachineSize(size: SizeId): void;
  /** The oldest server. It is meant below where no `device` is given. */
  machineDevice(): StoredDevice | null;
  /** Every server of the owner's own, the oldest first; none where a provider runs the machine (D-619). */
  servers(): StoredDevice[];
  /** The runner has a welcomed socket seen within offlineAfterMs (or closed less than wsCloseGraceMs ago). */
  runnerOnline(at: number, device?: StoredDevice): boolean;
  /** The runner has an open welcomed socket seen within offlineAfterMs (no close grace). */
  runnerSeen(at: number, device?: StoredDevice): boolean;
  /** Some session that needs a runner has the machine as its desired runner. */
  wanted(at: number): boolean;
  /** A grant to the machine is waiting for its ack. */
  grantInFlight(): boolean;
  /** Sessions whose machine lease is busy (running or awaiting input). */
  busySessions(): string[];
  /** Sessions holding a machine lease. */
  leaseCount(): number;
  drainRunner(reason: "resize" | "stop", deadlineMs: number): void;
  /** Expiry actions (modes.md §5.5) for machine leases still held when the drain deadline passes (CR-23). */
  expireRunnerLeases(reason: "resize" | "shutdown", at: number): void;
  imageMismatch(expected: string, actual: string | null, at: number): void;
  /** A runner is still setting up past machineSetupTimeoutMs: warning `machine_setup_slow`, raised once (modes.md §8). */
  setupSlow(at: number, device?: StoredDevice): void;
  /** Called after any asynchronous provider result changed the record. */
  changed(): void;
  waitUntil(p: Promise<unknown>): void;
}

const META = "machine";

function freshRec(at: number): MachineRec {
  return {
    state: "stopped",
    startedAt: null,
    lastError: null,
    attempt: 0,
    retryAt: null,
    startDeadline: null,
    drain: null,
    restart: false,
    usage: { day: utcDay(at), runS: 0, apiCostUsd: 0 },
    runSince: null,
    status: null,
  };
}

export class Machine {
  private rec: MachineRec | null = null;

  constructor(private readonly host: MachineHost) {}

  /** `none` means none yet (D-631): with a server that was added it is `own`, for as long as that server is there. */
  private get kind(): Env["LUNAFOLD_MACHINE_PROVIDER"] {
    const kind = this.host.env.LUNAFOLD_MACHINE_PROVIDER;
    return kind === "none" && this.host.machineDevice() !== null ? "own" : kind;
  }

  private load(at: number): MachineRec {
    this.rec ??= this.host.db.getMeta<MachineRec>(META) ?? freshRec(at);
    this.rollDay(this.rec, at);
    return this.rec;
  }

  private save(): void {
    if (this.rec !== null) this.host.db.setMeta(META, this.rec);
  }

  reset(): void {
    this.rec = null;
  }

  /** Splits run time at UTC midnight so usageToday always covers one UTC day. */
  private rollDay(r: MachineRec, at: number): void {
    const day = utcDay(at);
    if (r.usage.day === day) return;
    r.usage = { day, runS: 0, apiCostUsd: 0 };
    if (r.runSince !== null) r.runSince = Math.max(r.runSince, Date.parse(`${day}T00:00:00Z`));
  }

  private accrue(r: MachineRec, at: number, stop: boolean): void {
    if (r.runSince === null) return;
    r.usage.runS += Math.max(0, Math.floor((at - r.runSince) / 1000));
    r.runSince = stop ? null : at;
  }

  // -- views --------------------------------------------------------------------------------

  /** Whether a machine exists for sessions: a provider (fly, local) or an enrolled own machine. */
  configured(): boolean {
    if (this.kind === "none") return false;
    if (this.kind === "own") return this.host.machineDevice() !== null;
    return this.host.provider() !== null && this.host.machineDevice() !== null;
  }

  stoppedByOwner(at: number): boolean {
    return this.load(at).held === true;
  }

  /** A person asked for a session on the machine to run: it may start again after the owner's stop. */
  askedFor(at: number): void {
    if (!this.stoppedByOwner(at)) return;
    this.load(at).held = false;
    this.save();
  }

  /**
   * When the set-up of the runner process that last said hello counts as ended at the latest (D-133):
   * machineSetupTimeoutMs after its first `hello {setup: "running"}`. Null once it said `presence.awake`, or when
   * its hello did not say `running`.
   */
  private setupDeadline(device = this.host.machineDevice()): number | null {
    const since = device?.settingUpSince ?? null;
    return since === null ? null : since + DEFAULTS.machineSetupTimeoutMs;
  }

  /** The runner is setting up and inside machineSetupTimeoutMs: the machine is `starting` and gets no session. */
  private settingUp(at: number, device?: StoredDevice): boolean {
    const deadline = this.setupDeadline(device);
    return deadline !== null && at < deadline;
  }

  /** Of an own server `device`, or of the oldest one; a provider's machine has the state that is kept for it. */
  state(at: number, device?: StoredDevice): MachineState {
    if (!this.configured()) return "not_configured";
    if (this.kind === "own") return !this.host.runnerOnline(at, device) ? "offline" : this.settingUp(at, device) ? "starting" : "ready";
    return this.load(at).state;
  }

  usage(at: number): MachineUsage {
    const r = this.load(at);
    const live = r.runSince === null ? 0 : Math.max(0, Math.floor((at - r.runSince) / 1000));
    return { day: r.usage.day, runS: r.usage.runS + live, apiCostUsd: Math.round(r.usage.apiCostUsd * 1e6) / 1e6 };
  }

  /** modes.md §11: today's machine time or API spend reached its setting (0 = no limit). */
  budgetExceeded(at: number): boolean {
    const s = this.host.settings();
    const u = this.usage(at);
    return (s.machineDailyRunMaxS > 0 && u.runS >= s.machineDailyRunMaxS) || (s.apiSpendDailyMaxUsd > 0 && u.apiCostUsd >= s.apiSpendDailyMaxUsd);
  }

  addApiCost(deltaUsd: number, at: number): void {
    if (!(deltaUsd > 0)) return;
    this.load(at).usage.apiCostUsd += deltaUsd;
    this.save();
  }

  view(at: number, which?: StoredDevice): MachineStatus {
    const r = this.load(at);
    const device = which ?? this.host.machineDevice();
    const configured = this.configured();
    const sizes = r.status?.size ?? null;
    const state = this.state(at, which);
    const own = this.kind === "own" && device !== null ? device.deviceId : null;
    const older = own === null ? { alwaysOn: this.kind === "own" } : this.host.orders.older(own);
    const power = own === null ? null : this.host.orders.view(own);
    return {
      provider: this.kind,
      state: older.state ?? state,
      size: sizes,
      region: r.status?.region ?? this.host.env.FLY_REGION ?? null,
      deviceId: device?.deviceId ?? null,
      image: r.status?.image ?? null,
      claudeCodeVersion: (device?.claudeCodeVersion as MachineStatus["claudeCodeVersion"]) ?? null,
      startedAt: configured && this.kind !== "own" ? r.startedAt : null,
      lastError: r.lastError,
      retry: r.state === "starting" && r.retryAt !== null ? { attempt: r.attempt, nextAt: r.retryAt } : null,
      alwaysOn: older.alwaysOn,
      usageToday: this.usage(at),
      ...(state === "starting" && this.settingUp(at, which) && this.host.runnerSeen(at, which) ? { settingUp: true as const } : {}),
      ...(power !== null && { power }),
    };
  }

  /** Earliest stored deadline, for the DO alarm. Of the own servers it is the first end of a set-up. */
  nextDeadline(at: number): number | null {
    if (!this.configured()) return null;
    if (this.kind === "own") {
      const ends = this.host.servers().filter((d) => this.settingUp(at, d)).map((d) => this.setupDeadline(d)!);
      return ends.length === 0 ? null : Math.min(...ends);
    }
    const setup = this.settingUp(at) ? this.setupDeadline() : null;
    const r = this.load(at);
    const times = [r.retryAt, r.startDeadline, r.drain?.deadline ?? null, setup].filter((t): t is number => t !== null);
    if (r.state === "ready" || r.state === "draining" || r.state === "stopping") times.push(at + DEFAULTS.presenceCheckIntervalMs);
    // Taken for lost, and heard again on the connection it never lost: `tick` makes it ready.
    if ((r.state === "stopped" || r.state === "failed") && this.host.runnerSeen(at)) times.push(at + DEFAULTS.presenceCheckIntervalMs);
    return times.length === 0 ? null : Math.min(...times);
  }

  // -- provider calls -----------------------------------------------------------------------------

  private call(fn: (p: MachineProvider) => Promise<unknown>, onError: (e: ErrorBody) => void, onOk?: () => void): void {
    const provider = this.host.provider();
    if (provider === null) return;
    this.host.waitUntil(
      fn(provider).then(
        () => {
          onOk?.();
          this.save();
          this.host.changed();
        },
        (err: unknown) => {
          onError(providerErrorBody(err));
          this.save();
          this.host.changed();
        },
      ),
    );
  }

  private beginStart(at: number, resetRetries: boolean): void {
    const r = this.load(at);
    if (resetRetries) r.attempt = 0;
    r.state = "starting";
    r.retryAt = null;
    r.restart = false;
    r.held = false;
    r.startDeadline = at + DEFAULTS.machineStartTimeoutMs;
    this.save();
    this.call(
      (p) => p.start(),
      (e) => this.startFailed(e, now()),
    );
  }

  /** start() failed or no runner hello in time: retry after the next delay, or fail (modes.md §8). */
  private startFailed(error: ErrorBody, at: number): void {
    const r = this.load(at);
    if (r.state !== "starting") return;
    r.lastError = error;
    r.startDeadline = null;
    const delays = DEFAULTS.machineStartRetryDelaysMs;
    if (r.attempt < delays.length) {
      r.retryAt = at + delays[r.attempt]!;
      r.attempt += 1;
    } else {
      r.state = "failed";
      r.retryAt = null;
    }
  }

  private refreshStatus(at: number): void {
    const expected = this.host.env.LUNAFOLD_MACHINE_IMAGE;
    this.call(
      async (p) => {
        const st = await p.status();
        const r = this.load(at);
        r.status = { image: st.image, region: st.region, size: st.size, updatedAt: st.updatedAt };
        if (expected !== undefined && expected !== "" && st.image !== null && !sameImage(expected, st.image)) this.host.imageMismatch(expected, st.image, at);
      },
      () => undefined,
    );
  }

  /** A session wants the machine: start it from `stopped` (never from `failed`: that needs an owner retry). */
  ensureStarted(at: number): void {
    if (!this.configured() || this.kind === "own") return;
    const r = this.load(at);
    if (r.state === "stopped") this.beginStart(at, true);
    else if (r.state === "draining" || r.state === "stopping") {
      if (!r.restart) {
        r.restart = true;
        this.save();
      }
    }
  }

  // -- runner events ------------------------------------------------------------------------------

  /**
   * The runner said hello, or is seen again on its welcomed socket (tick). While it is setting up the machine is
   * `starting` (D-133): the start deadline ends, the retry count and the last error stay. Else it is ready. Either way
   * the provider's status is read and the image checked (machine.md §1.1). A stop or resize that waits for the sessions
   * (`draining`) goes on (modes.md §8).
   */
  onRunnerHello(at: number): void {
    if (this.kind === "own" || !this.configured() || this.load(at).state === "draining") return;
    if (this.settingUp(at)) {
      const r = this.load(at);
      r.state = "starting";
      r.retryAt = null;
      r.startDeadline = null;
      r.drain = null;
      r.runSince ??= at;
      this.save();
    } else this.ready(at);
    this.refreshStatus(at);
  }

  /**
   * The runner's `presence.awake`: its set-up has ended, so a machine that was `starting` for it is ready. In any other
   * state nothing changes: a drain or stop the owner asked for goes on, and a runner taken for lost is found again by
   * the alarm.
   */
  onRunnerReady(at: number): void {
    if (this.kind === "own" || !this.configured()) return;
    if (this.load(at).state === "starting") this.ready(at);
  }

  private ready(at: number): void {
    const r = this.load(at);
    if (r.state !== "ready") {
      r.state = "ready";
      r.startedAt = at;
    }
    r.attempt = 0;
    r.retryAt = null;
    r.startDeadline = null;
    r.lastError = null;
    r.drain = null;
    r.held = false;
    r.runSince ??= at;
    this.save();
  }

  /** `presence.sleeping {reason: shutdown}` from the runner (idle exit, modes.md §8). */
  onRunnerShutdown(at: number): void {
    if (this.kind === "own") return;
    const busy = this.host.grantInFlight() || this.host.wanted(at);
    if (busy) throw new FilesError("machine_busy", "a session still wants the machine", { sessions: this.host.busySessions() });
    const r = this.load(at);
    if (r.state === "ready" || r.state === "draining") {
      r.state = "stopping";
      r.drain = null;
      this.save();
    }
  }

  onRunnerClosed(at: number): void {
    if (this.kind === "own" || !this.configured()) return;
    const r = this.load(at);
    if (r.state === "stopping") {
      this.accrue(r, at, true);
      r.state = "stopped";
      r.startedAt = null;
      this.save();
      if (r.restart) this.beginStart(at, true);
    }
  }

  // -- alarm --------------------------------------------------------------------------------------

  tick(at: number): void {
    if (!this.configured()) return;
    // modes.md §8 (D-133): past machineSetupTimeoutMs a connected runner that is still setting up counts as ready, own
    // machine or not; the warning stays until its `presence.awake` or the next runner process.
    const slow = (d?: StoredDevice) => at >= (this.setupDeadline(d) ?? Infinity) && this.host.runnerSeen(at, d);
    if (this.kind === "own") return this.host.servers().filter(slow).forEach((d) => this.host.setupSlow(at, d));
    if (slow()) this.host.setupSlow(at);
    const r = this.load(at);
    this.accrue(r, at, false);
    if ((r.state === "starting" || r.state === "stopped" || r.state === "failed") && this.host.runnerSeen(at)) {
      // Taken for lost while silent past offlineAfterMs (a stalled process, a paused VM), the runner is
      // seen again on the welcomed socket it never lost, so it sends no new hello: ready as after one.
      // A runner whose hello made the machine `starting` because it is setting up changes nothing here, so its
      // set-up costs no provider status call per alarm; past its deadline it is ready as after a hello.
      if (r.state === "starting" && r.retryAt === null && r.startDeadline === null && this.settingUp(at)) this.save();
      else this.onRunnerHello(at);
      return;
    }
    if (r.state === "starting") {
      if (r.retryAt !== null && at >= r.retryAt) {
        r.retryAt = null;
        r.startDeadline = at + DEFAULTS.machineStartTimeoutMs;
        this.call(
          (p) => p.start(),
          (e) => this.startFailed(e, now()),
        );
      } else if (r.startDeadline !== null && at >= r.startDeadline) {
        this.startFailed(new FilesError("machine_start_timeout", "the runner did not connect in time").toBody(), at);
      } else if (r.retryAt === null && r.startDeadline === null && !this.host.runnerOnline(at)) {
        // D-134: no deadline is left, so a runner said hello in this attempt, and it is gone past the close grace
        // before its set-up ended. That is a failed start attempt on the retry delays, not a new start cycle.
        this.accrue(r, at, true);
        if (this.host.wanted(at)) this.startFailed(new FilesError("machine_start_timeout", "the runner stopped during its set-up").toBody(), at);
        else r.state = "stopped";
      }
    } else if (r.state === "ready" && !this.host.runnerOnline(at)) {
      // Runner socket lost (not graceful) beyond the close grace (CR-22).
      this.accrue(r, at, true);
      r.startedAt = null;
      if (this.host.wanted(at)) this.beginStart(at, true);
      else r.state = "stopped";
    } else if (r.state === "draining" && r.drain !== null && (this.host.leaseCount() === 0 || at >= r.drain.deadline)) {
      const drain = r.drain;
      this.host.expireRunnerLeases(drain.reason === "resize" ? "resize" : "shutdown", at);
      this.stopNow(at, drain.size);
    } else if (r.state === "stopping" && !this.host.runnerOnline(at)) {
      this.accrue(r, at, true);
      r.state = "stopped";
      r.startedAt = null;
      if (r.restart) this.beginStart(at, true);
    }
    this.save();
  }

  private stopNow(at: number, resizeTo: SizeId | null): void {
    const r = this.load(at);
    r.state = "stopping";
    r.drain = null;
    r.startDeadline = null;
    r.retryAt = null;
    this.save();
    this.call(
      async (p) => {
        await p.stop({ timeoutS: DEFAULTS.machineStopTimeoutS });
        const done = now();
        const cur = this.load(done);
        if (cur.state !== "stopping") return;
        this.accrue(cur, done, true);
        cur.state = "stopped";
        cur.startedAt = null;
        if (resizeTo !== null) {
          await p.resize(resizeTo);
          this.host.updateMachineSize(resizeTo);
        }
        if (cur.restart || (resizeTo !== null && this.host.wanted(done))) this.beginStart(done, true);
      },
      (e) => {
        const cur = this.load(at);
        cur.lastError = e;
      },
    );
  }

  // -- owner actions (files-api.md §13) ------------------------------------------------------------

  private requireManaged(): void {
    if (this.kind === "own" && this.host.machineDevice() !== null) throw new FilesError("machine_always_on", "an own machine is always on");
    if (!this.configured()) throw new FilesError("machine_not_configured", "no cloud machine is set up");
  }

  /** `POST /v1/machine/start` and session retry: from failed or stopped, with retries reset. */
  start(at: number): MachineStatus {
    this.requireManaged();
    this.tick(at); // the alarm may not have noticed yet that the runner is gone, and this start would be lost
    const r = this.load(at);
    if (r.state === "failed" || r.state === "stopped") this.beginStart(at, true);
    else if (r.state === "draining" || r.state === "stopping") {
      r.restart = true;
      r.held = false;
      this.save();
    }
    return this.view(at);
  }

  /** Owner retry of a session paused by machine_start_failed: a failed machine starts again. */
  retryFailed(at: number): void {
    if (!this.configured() || this.kind === "own") return;
    if (this.load(at).state === "failed") this.beginStart(at, true);
  }

  stop(at: number, force: boolean): MachineStatus {
    this.requireManaged();
    const busy = this.host.busySessions();
    if (busy.length > 0 && !force) throw new FilesError("machine_busy", "turns are running on the machine", { sessions: busy });
    const r = this.load(at);
    r.restart = false;
    r.held = true;
    if (r.state === "ready") this.drain(at, "stop", null);
    else if (r.state === "starting" || r.state === "failed") this.stopNow(at, null);
    this.save();
    return this.view(at);
  }

  async resize(at: number, size: string, force: boolean): Promise<MachineStatus> {
    if (this.kind === "own" && this.host.machineDevice() !== null) throw new FilesError("not_supported", "an own machine cannot be resized here");
    this.requireManaged();
    const sizes = await this.sizes();
    const option = sizes.find((s) => s.id === size);
    if (option === undefined || !option.available) throw new FilesError("invalid_request", "unknown or unavailable size", { field: "size", reason: option === undefined ? "unknown" : "unavailable" });
    const busy = this.host.busySessions();
    if (busy.length > 0 && !force) throw new FilesError("machine_busy", "turns are running on the machine", { sessions: busy });
    const r = this.load(at);
    if (r.state === "ready") this.drain(at, "resize", option.id);
    else if (r.state === "stopped" || r.state === "failed") {
      const provider = this.host.provider()!;
      try {
        await provider.resize(option.id);
      } catch (err) {
        throw toFilesError(err);
      }
      this.host.updateMachineSize(option.id);
    } else {
      this.stopNow(at, option.id);
    }
    return this.view(at);
  }

  async sizes(): Promise<SizeOption[]> {
    const provider = this.host.provider();
    if (provider === null || this.kind === "own") return [];
    try {
      return await provider.sizes();
    } catch (err) {
      throw toFilesError(err);
    }
  }

  private drain(at: number, reason: "resize" | "stop", size: SizeId | null): void {
    const r = this.load(at);
    r.state = "draining";
    r.drain = { reason, deadline: at + DEFAULTS.revokeDeadlineMs, size };
    this.save();
    this.host.drainRunner(reason, DEFAULTS.revokeDeadlineMs);
  }
}

function providerErrorBody(err: unknown): ErrorBody {
  return toFilesError(err).toBody();
}

function toFilesError(err: unknown): FilesError {
  if (err instanceof FilesError) return err;
  const e = err as { code?: unknown; message?: unknown; retryAfterMs?: unknown };
  const known = new Set([
    "provider_error",
    "provider_auth_failed",
    "provider_rate_limited",
    "provider_unavailable",
    "machine_not_found",
    "machine_crashed",
    "machine_lease_conflict",
    "machine_insufficient_capacity",
    "machine_start_timeout",
    "invalid_state",
  ]);
  if (typeof e?.code === "string" && known.has(e.code)) {
    const details = typeof e.retryAfterMs === "number" ? { retryAfterMs: e.retryAfterMs } : undefined;
    return new FilesError(e.code as "provider_error", typeof e.message === "string" ? e.message : e.code, details);
  }
  return new FilesError("provider_error", errorBodyOf(err).message);
}
