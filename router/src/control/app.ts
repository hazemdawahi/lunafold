// Everything the DO `Control` holds, wired together: storage, auth, files, sessions, machine, sockets.
import {
  DEFAULTS,
  FREE_PLAN_DEFAULTS,
  PROTOCOL_VERSION,
  type AppPassword,
  type Caps,
  type CommitRequest,
  type CommitResult,
  type DeploymentStatus,
  type Device,
  type DeviceSync,
  type GuardConfirmation,
  type JsonObject,
  type Lock,
  type MachineList,
  type Mode,
  type Plan,
  type PurgeResponse,
  type Settings,
  type SettingsPatch,
  type SizeId,
  type StorageKind,
  type StorageStatus,
  type Warning,
} from "../../../contracts/ts/src/index.ts";
import { FilesError, type FilesPrincipal } from "../../../contracts/ts/src/files-service.ts";
import { awakeIn, SLEEPING, type Awake } from "../../../contracts/ts/src/launch.ts";
import type { MachineProvider } from "../../../contracts/ts/src/machine-provider.ts";
import { pastedLine } from "../../../contracts/ts/src/server-add.ts";
import { takeCalls } from "../blobs/calls.ts";
import type { Env } from "../env.ts";
import { capsOf } from "../lib/caps.ts";
import { DAY_MS, nextUtcMidnight, now, utcDay } from "../lib/clock.ts";
import { sha256Hex } from "../lib/crypto.ts";
import { retryAfterOf, toFilesError } from "../lib/http.ts";
import { sortedJson } from "../lib/json.ts";
import { blobKey, blobStore, type BlobStore } from "../lib/store.ts";
import { Adds } from "./adds.ts";
import { agentRoutes } from "./agents.ts";
import { Ask } from "./ask.ts";
import { Auth } from "./auth.ts";
import { isAgentNs, refuseWhileOff } from "./background.ts";
import { Data } from "./data/host.ts";
import { dataRoutes } from "./data/messages.ts";
import { DayCount } from "./daycount.ts";
import { Db, ownDay, RowQuota } from "./db.ts";
import { Devices, type StoredDevice } from "./devices.ts";
import { filesCall, type FilesCall } from "./files-rpc.ts";
import { evaluateCommit, type CommitEnv, type Committed } from "./files/commit.ts";
import { agentNs, FilesEngine, gitPath } from "./files/engine.ts";
import { Guards } from "./files/guards.ts";
import type { HistoryOp, LogItem } from "./files/log.ts";
import { Projects } from "./files/projects.ts";
import { inSubtree } from "./files/tree.ts";
import { Forwards, portRoutes } from "./forwards.ts";
import { goesOnLate, matchRoute, type Req, type Route } from "./http.ts";
import { Hub } from "./hub.ts";
import { idemLookup, idemStore } from "./idem.ts";
import { Jobs, type JobsHost } from "./jobs.ts";
import { Joins } from "./joins.ts";
import { jobStartRoutes } from "./job-start.ts";
import { Keep } from "./keep.ts";
import { listRoutes, Lists } from "./lists.ts";
import { checkDoor, refuseAsleep } from "./launch.ts";
import { Machine, type MachineHost } from "./machine.ts";
import { Maintenance } from "./maintenance.ts";
import { Notify, type NotifyHost } from "./notify/notify.ts";
import { pushRoutes } from "./notify/routes.ts";
import { ownerProof, yesStatus } from "./owner-yes.ts";
import { providerFor } from "./provider.ts";
import { RateLimiter } from "./ratelimit.ts";
import { isOwnServer, machineStatusOf, ownServers, powerHost, takesServers } from "./power/host.ts";
import { Orders } from "./power/orders.ts";
import { powerRoutes } from "./power/routes.ts";
import { kindAndCount, onlyHowMuch } from "./reports.ts";
import { authRoutes, passkeys } from "./routes-auth.ts";
import { filesRoutes } from "./routes-files.ts";
import { compareRoutes } from "./routes-compare.ts";
import { jobRoutes } from "./routes-jobs.ts";
import { joinRoutes } from "./routes-joins.ts";
import { keepRoutes } from "./routes-keep.ts";
import { miscRoutes, removeDevice } from "./routes-misc.ts";
import { sessionRoutes } from "./routes-sessions.ts";
import type { SessionRec } from "./sessions/model.ts";
import { Sessions, type SessionsHost } from "./sessions/sessions.ts";
import { SettingsStore } from "./settings.ts";
import { startKeyRoutes } from "./startkey/routes.ts";
import { StartKeys } from "./startkey/startkeys.ts";
import { syncView } from "./syncview.ts";
import { Tunnels } from "./tunnel.ts";
import type { ApiCall, ApiReply, BlobWrite, FromWorker, Principal, Result, Uploader } from "./types.ts";
import { OwnerKeys, ownerKeyRoutes } from "./owner-key.ts";
import { computerValuesRoutes, ValuesComputers } from "./values-computers.ts";
import { foldersChanged, tellValuesChanged, Values, valuesRoutes } from "./values.ts";
import { Warnings } from "./warnings.ts";
import { serverGets, refuseWithoutYes, waitsForYes } from "./whole-folder.ts";
import * as ws from "./ws.ts";

/** Set by the release build: `wrangler deploy --dry-run --define LUNAFOLD_ROUTER_VERSION:'"<version>"'` (config.md §4). */
declare const LUNAFOLD_ROUTER_VERSION: string | undefined;
export const ROUTER_VERSION = typeof LUNAFOLD_ROUTER_VERSION === "string" ? LUNAFOLD_ROUTER_VERSION : "0.0.0-dev";

type CommitPrincipal = FilesPrincipal & { deviceKind?: "laptop" | "machine"; stepUpAt?: number };
type AppPasswordPrincipal = Extract<FilesPrincipal, { kind: "app_password" }>;
/** Where this hub's files are (state.md §2.4): in its own storage, in a bucket, or some only here and some only there. */
type Home = "own" | "bucket" | "both";

const fullStorage = () => new FilesError("insufficient_storage", "the storage budget is used up", { limitName: "storageBudgetBytes" });

export class App implements SessionsHost, MachineHost, NotifyHost {
  readonly db: Db;
  readonly origin: string;
  readonly rpId: string;
  readonly plan: Plan;
  /** Sessions of our own (config.md §3): read once here, and no route changes it. */
  readonly sessionsOn: boolean;
  /** The separate way for very large files is awake. Else every device syncs each file as an ordinary one, whatever it says. */
  readonly bigFilesOn: boolean;
  /** Whether a feature is awake here; none is for people in this version (launch.md). */
  readonly awake: Awake;
  readonly version = ROUTER_VERSION;
  readonly settingsStore: SettingsStore;
  readonly warnings: Warnings;
  readonly rate: RateLimiter;
  readonly auth: Auth;
  readonly devices: Devices;
  readonly files: FilesEngine;
  readonly projects: Projects;
  readonly keep: Keep;
  readonly guards: Guards;
  readonly hub: Hub;
  readonly ask: Ask;
  readonly jobs: Jobs;
  readonly data: Data;
  readonly tunnels: Tunnels;
  readonly forwards: Forwards;
  /** The requests of the free day (stream.md §12.5). */
  readonly day: DayCount;
  readonly machine: Machine;
  readonly sessions: Sessions;
  readonly values: Values;
  readonly computers: ValuesComputers;
  readonly ownerKeys: OwnerKeys;
  readonly quota: RowQuota;
  readonly maintenance: Maintenance;
  readonly notify: Notify;
  readonly startKeys: StartKeys;
  readonly orders: Orders;
  readonly joins: Joins;
  readonly lists: Lists;
  readonly adds: Adds;
  private readonly routes: Route[];
  private readonly commitEnv: CommitEnv;
  private statusDirty = false;
  /** Something of a server's stop or start changed; `powerShown` is what the pages saw last of it, for every own server. */
  private powerDirty = false;
  private powerShown: string | undefined;
  /** What a pick of each server did when the sessions were looked at last (`Orders.pick`). */
  private picks: string | null = null;
  private homeRead: Home | null = null;
  /** Requests since the last flush, and messages of sockets but the tunnels'. */
  private requests = 0;
  private messages = 0;
  private alarmAt: number | null = null;
  /** The alarm waits for the cleanup now (`cleanUp`). */
  private cleaning = false;
  /** The pushes that this alarm sent: the platform counts the requests of the whole alarm (push.md §6). */
  private pushed = 0;
  /** `.git` files that are being read, so that two commits in a row read each one once. */
  private reading = new Set<string>();

  constructor(
    readonly ctx: DurableObjectState,
    readonly env: Env,
  ) {
    this.db = new Db(ctx.storage);
    this.origin = env.LUNAFOLD_ORIGIN;
    this.rpId = env.LUNAFOLD_RP_ID;
    this.plan = env.LUNAFOLD_PLAN === "free" ? "free" : "paid";
    this.sessionsOn = env.LUNAFOLD_SESSIONS === "on";
    this.bigFilesOn = env.LUNAFOLD_BIG_FILES === "on";
    this.awake = awakeIn(env);
    this.settingsStore = new SettingsStore(this.db, env.FLY_REGION ?? null, () => (this.home === "own" ? DEFAULTS.doRoomBytes : Infinity));
    this.warnings = new Warnings(this.db, () => this.statusChanged());
    this.rate = new RateLimiter(this.db, this.warnings);
    this.auth = new Auth(this.db, this.rate, this.origin);
    this.devices = new Devices(this.db, (deviceId) => this.hub.infoOf(deviceId), this.awake);
    this.files = new FilesEngine(this.db, (ns, path, lock) => this.lockChanged(ns, path, lock), env.BLOBS === undefined ? undefined : DEFAULTS.doSessionVersionsMax, this.sessionsOn, this.awake, (p, ns) => this.keep.sight(p, ns));
    this.keep = new Keep(this);
    this.lists = new Lists(this);
    this.projects = new Projects(this.db, this.files, this.warnings, () => this.sessions.sessions(), (ns) => this.devices.serversOf(ns), this.sessionsOn, (ns, path) => this.keep.closed(ns, path));
    this.guards = new Guards(
      this.db,
      (write) => {
        if (write) this.intoBucket();
        return this.store();
      },
      (row) => this.guardResolved(row.guard, row.principal),
      (p) => this.waitUntil(p),
    );
    this.hub = new Hub(ctx, this.db, now, this.sessionsOn, this.awake, (deviceId) => {
      const d = this.devices.get(deviceId);
      return d !== null && waitsForYes(d);
    });
    this.ask = new Ask(this.hub, DEFAULTS.jobAsksMax);
    this.jobs = this.makeJobs();
    this.data = new Data(this);
    this.tunnels = new Tunnels(ctx, this);
    this.forwards = new Forwards(this);
    this.machine = new Machine(this);
    this.sessions = new Sessions(this);
    this.values = new Values(this.db);
    this.computers = new ValuesComputers(this);
    this.ownerKeys = new OwnerKeys(this.db);
    const free = this.plan === "free";
    this.quota = new RowQuota(this.db, free ? ownDay(FREE_PLAN_DEFAULTS.doRowsWrittenPerDay) : null, undefined, (at) => this.day.forwarded(at));
    const share = Math.floor((FREE_PLAN_DEFAULTS.doRequestsPerDay * DEFAULTS.forwardDaySharePercent) / 100);
    this.day = new DayCount(this.db, free ? share : null, this.tunnels, (at) => this.quota.entries(at) + this.requests + this.messages);
    this.maintenance = new Maintenance(this);
    this.notify = new Notify(this);
    this.startKeys = new StartKeys(this);
    this.orders = new Orders(powerHost(this));
    this.joins = new Joins(this);
    this.adds = new Adds(this.db, this.devices, this.rate, {
      takes: () => takesServers(this),
      line: (code) => {
        const { LUNAFOLD_ORIGIN: hub, LUNAFOLD_INSTALL_SHA256: sha256, LUNAFOLD_MACHINE_IMAGE: image } = this.env;
        return pastedLine({ version: this.version, sha256, hub, image, code });
      },
      security: (event, details, at, message) => this.warnings.raise("security_event", message, { event, ...details }, at, { key: `security_event:${event}:${at}` }),
      changed: () => this.statusChanged(),
      asks: (add, at) => this.notify.deviceAsks(add.addId, add.name!, "server", "/#/machines?connect=1", add.expiresAt, at),
      answered: (addId) => this.notify.close(addId),
      gone: (server, at) => removeDevice(this, server, at),
    });
    this.routes = [
      ...miscRoutes(), ...authRoutes(), ...filesRoutes(), ...sessionRoutes(), ...agentRoutes(), ...pushRoutes(), ...startKeyRoutes(), ...valuesRoutes(), ...jobStartRoutes(),
      ...joinRoutes(), ...powerRoutes(this.orders, machineStatusOf), ...portRoutes(), ...dataRoutes(this.data.desk, (id) => this.files.nsRow(id)?.kind === "space"),
      ...computerValuesRoutes(), ...ownerKeyRoutes(),
      ...jobRoutes(() => this), ...compareRoutes(() => this), ...keepRoutes(), ...listRoutes(),
    ];
    this.commitEnv = {
      engine: this.files,
      db: this.db,
      quota: this.quota,
      settings: () => this.settings(),
      list: () => this.trustList(),
      workspace: () => this.deployment()?.deploymentId ?? "",
      sessionsOn: this.sessionsOn,
      closed: (ns, targets, at) => this.keep.check(ns, targets, at),
      fence: (sid) => {
        const s = this.sessions.get(sid);
        if (s === null) return { epoch: 0, holderDeviceId: null, granted: false, lastHolderDeviceId: null };
        const l = s.lease;
        return {
          epoch: s.epoch,
          holderDeviceId: l?.holderDeviceId ?? null,
          granted: l?.status === "granted",
          lastHolderDeviceId: s.epoch === 0 ? (s.registeredByDeviceId ?? "") : (s.lastHolderDeviceId ?? ""),
        };
      },
      gitAuthority: (spaceId, root) => this.gitAuthority(spaceId, root),
      storageFull: () => this.storageFull(),
      blobGone: (sha256) => this.maintenance.isGone(sha256),
      pendingGuard: (ns, hash, at) => this.guards.pendingFor(ns, hash, at) as unknown as JsonObject | null,
      guardWindow: (ns, principal, since) => this.guards.window(ns, principal, since),
      big: this.data.desk,
      losses: (ns, deviceId, since) => {
        if (!this.bigFilesOn) return { count: 0, held: null, files: 0 };
        const l = this.data.desk.losses(ns, deviceId, since);
        return l.held !== null && this.guards.has(l.held) ? { ...l, held: null } : l;
      },
      run: (fn) => this.run(fn),
      projects: (ns, items, moves, get, at) => {
        foldersChanged(this, ns, items, moves, at);
        this.projects.commit(ns, items, moves, get, at);
      },
      committed: (ev) => this.onCommitted(ev),
    };
  }

  private makeJobs(): Jobs {
    const host: JobsHost = {
      db: this.db,
      device: (id) => {
        const d = this.devices.get(id);
        return d === null || d.revokedAt !== null ? null : d;
      },
      // The one before the last holder is not known: a session that moved twice before its job was first listed loses it.
      held: (id, sid) => {
        const s = this.sessions.get(sid);
        return s !== null && (s.lease?.holderDeviceId === id || s.lastHolderDeviceId === id);
      },
      holdsNow: (id, sid) => this.sessions.get(sid)?.lease?.holderDeviceId === id,
      homes: (id, sid) => {
        const s = this.sessions.get(sid);
        return s !== null && this.sessions.homeLaptop(s)?.deviceId === id;
      },
      started: (id, by, spaceId) => this.data.started(id, by, spaceId),
    };
    return new Jobs(host, {
      listMax: DEFAULTS.jobsReportMax,
      nameMaxChars: DEFAULTS.jobNameMaxChars,
      longMs: DEFAULTS.notifyLongReplyMs,
      reportMs: DEFAULTS.jobReportMs,
      keepMs: DEFAULTS.jobKeepDays * DAY_MS,
      endMaxBytes: DEFAULTS.jobEndKeepBytes,
      readMaxBytes: DEFAULTS.jobReadMaxBytes,
      findMaxChars: DEFAULTS.jobFindMaxChars,
      answerMs: DEFAULTS.jobAnswerMs,
      stopMs: DEFAULTS.jobStopGraceMs,
      waitMaxMs: DEFAULTS.jobRemoteWaitMs,
    });
  }

  async init(): Promise<void> {
    this.db.migrate();
    this.data.init();
    // Until the hub is set up its files are where its deploy says.
    if (this.deployment() === null) this.setHome(this.ownStorage ? "own" : "bucket");
    this.db.note(() => {
      if (!this.ownStorage && this.db.getMeta("bucket_kind") !== this.env.LUNAFOLD_STORAGE) this.db.setMeta("bucket_kind", this.env.LUNAFOLD_STORAGE);
      // files-api.md §3.3 (D-807): until this version nothing stopped a computer, so more than the budget can be here.
      if (this.db.getMeta("budget_held") === null) this.db.setMeta("budget_held", this.storageBytes() > this.budget() ? this.storageBytes() : 0);
    });
    this.lists.heal(now());
    this.alarmAt = await this.ctx.storage.getAlarm();
  }

  // -- plumbing -------------------------------------------------------------------------------

  /** state.md §2.4: this deploy keeps files in the hub's own storage. */
  get ownStorage(): boolean {
    return this.env.LUNAFOLD_STORAGE === "do";
  }

  /** This deploy has a bucket and the hub's own storage beside it. */
  get besideBucket(): boolean {
    return !this.ownStorage && this.env.BLOBS !== undefined;
  }

  /** This deploy has a bucket, and the own storage has something that the bucket lacks, as far as the hub knows. */
  get moving(): boolean {
    return !this.ownStorage && !this.settled;
  }

  /** The plan's caps as they are now: while the files move, a chunk takes more calls. */
  get caps(): Caps {
    return capsOf(this.env, this.moving);
  }

  /** The record says that the bucket has everything, also in an object that still runs with the variables of another deploy. */
  get settled(): boolean {
    return this.home === "bucket";
  }

  private get home(): Home {
    // A hub from before the own storage has no record: its files are in a bucket.
    return (this.homeRead ??= this.db.getMeta<Home>("home") ?? "bucket");
  }

  private setHome(home: Home): void {
    const before = this.home;
    if (home === before) return;
    const live = this.deployment() !== null;
    this.run(() => {
      this.db.setMeta("home", home);
      this.homeRead = home;
      if (before !== "own" || !live) return;
      this.settingsStore.leftOwn();
      this.db.setMeta("budget_held", 0);
    });
    if (!live) return;
    // The budget and the caps go by the record. A device that waits for room tries again.
    this.settingsChanged();
    this.statusChanged();
  }

  /** From here on something may be in the bucket alone. */
  private intoBucket(): void {
    if (this.besideBucket && this.home === "own") this.setHome("both");
  }

  /** This deploy does not name the storage that has the hub's files (state.md §2.4). */
  private get wrongDeploy(): boolean {
    return this.deployment() !== null && (this.ownStorage ? this.home !== "own" : this.home !== "bucket" && this.env.BLOBS === undefined);
  }

  /**
   * The store of this hub's files. A deploy that names another one is refused, before anything is read or written there.
   * So is a Worker of another deploy than this object's (`asked`, state.md §2.4): it would store where this one does not look.
   */
  store(asked: string = this.env.LUNAFOLD_STORAGE): BlobStore {
    if (asked !== this.env.LUNAFOLD_STORAGE) throw new FilesError("unavailable", "the router is being replaced by another version; try again", { retryAfterMs: 5_000 });
    if (this.wrongDeploy) {
      throw new FilesError("unavailable", `the files of this hub are in ${this.ownStorage ? "a bucket" : "its own storage"}, and it was deployed without it; run setup again`, { retryAfterMs: 60_000 });
    }
    return blobStore(this.env);
  }

  /** Rows of the free day that stored or deleted objects of these sizes take in the own storage. */
  countRows(sizes: number[]): void {
    this.db.addRows(sizes.reduce((n, size) => n + Math.ceil(size / DEFAULTS.doPieceMaxBytes), 0));
  }

  /** Runs `fn` in one SQLite transaction; in-memory caches are dropped when it fails. */
  run<T>(fn: () => T): T {
    try {
      return this.db.tx(fn);
    } catch (err) {
      this.resetCaches();
      this.data.undone(); // not in resetCaches, which each refused request calls: a transfer that began just now is in memory alone
      throw err;
    }
  }

  resetCaches(): void {
    this.homeRead = null;
    this.sessions.reset();
    this.devices.reset();
    this.settingsStore.reset();
    this.machine.reset();
    this.files.locks.reset();
    this.notify.reset();
    this.projects.reset();
    this.forwards.reset();
    this.keep.reset();
    this.lists.reset();
  }

  statusChanged(): void {
    this.statusDirty = true;
  }

  powerChanged(): void {
    this.powerDirty = true;
  }

  waitUntil(p: Promise<unknown>): void {
    this.ctx.waitUntil(p.catch((err: unknown) => console.error("background task failed", err)));
  }

  deployment(): { deploymentId: string; createdAt: number } | null {
    return this.db.getMeta<{ deploymentId: string; createdAt: number }>("deployment");
  }

  /** `names`: with the names of files, only for the owner's own eyes: a web session or an admin token (D-682). */
  deviceView(d: StoredDevice, names = false): Device {
    const presence = d.revokedAt !== null ? "offline" : this.hub.presence(d.deviceId, d.kind, d.awake, d.closedAt, now());
    const sync = this.deviceSync(d, names);
    return { ...this.devices.view(d, presence), ...(sync === undefined ? {} : { fileSync: sync }) };
  }

  /** How far a device is behind (files-api.md §12); undefined before its first report and once it is removed. */
  deviceSync(d: StoredDevice, names: boolean): DeviceSync | undefined {
    if (d.revokedAt !== null || d.sync === undefined) return undefined;
    const at = now();
    const there = this.hub.connected(d.deviceId) && this.hub.presence(d.deviceId, d.kind, d.awake, null, at) === "online";
    const info = this.hub.infoOf(d.deviceId);
    const heard = info !== null && info.statusAt >= info.openedAt; // else much can have changed there since its last connection
    return syncView(d.sync, {
      there,
      old: !heard || this.reportOld(d, at),
      names,
      waiting: d.report?.waiting,
      position: (ns) => this.files.nsRow(ns),
      missedAt: (ns, applied) => this.files.log.nextAt(ns, applied),
    });
  }

  /** Whether the device's newest report no longer says that it is in sync. A server without a lease reports seldom (D-612). */
  private reportOld(d: StoredDevice, at: number): boolean {
    const age = at - (d.sync?.at ?? 0);
    if (age < DEFAULTS.deviceReportStaleMs) return false;
    const seldom = d.kind === "machine" && !this.sessions.sessions().some((s) => s.lease?.holderDeviceId === d.deviceId);
    return !seldom || age >= DEFAULTS.deviceStatusIdleIntervalMs + DEFAULTS.deviceReportStaleMs;
  }

  /**
   * While a page is open: when time alone changes what it shows. A report gets too old, and a device that stands still says
   * nothing, nor may anybody else; or the day ends about which there is a warning.
   */
  private nextOld(at: number): number | null {
    if (!this.hub.hasViewers("status")) return null;
    const { deviceReportStaleMs: stale, deviceStatusIdleIntervalMs: seldom } = DEFAULTS;
    const ends = this.devices.active().flatMap((d) => {
      if (d.sync === undefined || !this.hub.connected(d.deviceId)) return [];
      return d.kind === "machine" ? [d.sync.at + stale, d.sync.at + seldom + stale] : [d.sync.at + stale];
    });
    if (this.quotaStep(at) > 0) ends.push(nextUtcMidnight(at));
    const next = Math.min(...ends.filter((t) => t > at));
    return next === Infinity ? null : next;
  }

  // -- settings and mode (config.md §6, modes.md §1) -----------------------------------------------

  settings(): Settings {
    return this.settingsStore.get();
  }

  /** The settings, or the owner's passkeys or yes (auth.md §4.5), changed. */
  settingsChanged(): void {
    this.hub.toDevices({ type: "settings.changed", settings: this.settings(), caps: this.caps, owner: ownerProof(this, now()) });
  }

  updateSettings(patch: SettingsPatch & Pick<Settings, "agents">, at: number): Settings {
    const s = this.settingsStore.update(patch);
    if (patch.storageBudgetBytes !== undefined) this.db.setMeta("budget_held", 0);
    this.settingsChanged();
    this.sessions.evaluateAll(at);
    this.statusChanged();
    return s;
  }

  updateMachineSize(size: SizeId): void {
    this.settingsStore.update({ machineSize: size });
    this.settingsChanged();
  }

  modeView(): { mode: Mode; changedAt: number } {
    return { mode: this.settings().mode, changedAt: this.db.getMeta<number>("mode_changed_at") ?? this.deployment()?.createdAt ?? 0 };
  }

  /** Where a new session starts that names no device. It moves none (D-451). */
  changeMode(mode: Mode, at: number): { mode: Mode; changedAt: number } {
    if (this.settings().mode === mode) return this.modeView();
    this.settingsStore.update({ mode });
    this.db.setMeta("mode_changed_at", at);
    this.settingsChanged();
    this.statusChanged();
    return this.modeView();
  }

  // -- machine host ---------------------------------------------------------------------------------

  provider(): MachineProvider | null {
    return this.env.LUNAFOLD_MACHINE_PROVIDER === "fly" && !this.awake("fly") ? null : providerFor(this.env);
  }

  machineDevice(): StoredDevice | null {
    return this.devices.machine();
  }

  servers(): StoredDevice[] {
    return ownServers(this);
  }

  runnerOnline(at: number, m = this.devices.machine()): boolean {
    return m !== null && this.hub.online(m.deviceId, m.closedAt, at);
  }

  runnerSeen(at: number, m = this.devices.machine()): boolean {
    return m !== null && this.hub.online(m.deviceId, null, at);
  }

  wanted(at: number): boolean {
    return this.awake("power") && this.sessions.machineWanted(at);
  }

  grantInFlight(): boolean {
    return this.sessions.machineLeases().some((s) => s.lease?.status === "granted");
  }

  busySessions(): string[] {
    return this.sessions
      .machineLeases()
      .filter((s) => this.sessions.busy(s))
      .map((s) => s.sessionId);
  }

  leaseCount(): number {
    return this.sessions.machineLeases().length;
  }

  drainRunner(reason: "resize" | "stop", deadlineMs: number): void {
    const m = this.devices.machine();
    if (m !== null) this.hub.push(m.deviceId, { type: "device.drain", reason, deadlineMs });
  }

  expireRunnerLeases(reason: "resize" | "shutdown", at: number): void {
    for (const s of this.sessions.machineLeases()) {
      if (s.lease?.status === "granted") this.sessions.withdrawGrant(s, at, true);
      else this.sessions.expire(s, at, "superseded", reason);
    }
  }

  imageMismatch(expected: string, actual: string | null, at: number): void {
    this.warnings.raise("security_event", "The machine runs another image than the one setup recorded", { event: "machine_image_mismatch", expected, actual }, at, {
      key: "machine_image_mismatch",
    });
  }

  setupSlow(at: number, server?: StoredDevice): void {
    const key = setupSlowKey(server);
    if (this.warnings.has("machine_setup_slow", at, key)) return;
    const [message, details] =
      server === undefined
        ? ["The cloud machine is still setting up; sessions start on it before its set-up has ended", null]
        : [`${server.name} is still setting up, after more than ${DEFAULTS.machineSetupTimeoutMs / 60_000} minutes`, { deviceId: server.deviceId, name: server.name }];
    this.warnings.raise("machine_setup_slow", message, details, at, { key });
  }

  /**
   * The runner of `d` said hello, or that its set-up ended (modes.md §8): the warning about that set-up goes, and no other
   * (D-619). False for a copy of a provider's machine, whose set-up nobody waits for.
   */
  setupHeard(d: StoredDevice): boolean {
    const own = isOwnServer(this, d.deviceId);
    if (!own && this.devices.machine()?.deviceId !== d.deviceId) return false;
    this.warnings.clear("machine_setup_slow", setupSlowKey(own ? d : undefined));
    return true;
  }

  /** An asynchronous provider result arrived: re-evaluate sessions, notify viewers, reschedule. */
  changed(): void {
    const at = now();
    try {
      this.run(() => {
        this.sessions.evaluateAll(at);
        this.statusChanged();
      });
    } catch (err) {
      console.error("re-evaluation failed", err);
    }
    this.waitUntil(this.afterEntry(at));
  }

  // -- files ----------------------------------------------------------------------------------------

  /** The newest list of machines (trust.md §3); null while the workspace has none. */
  trustList(): MachineList | null {
    return this.lists.newest();
  }

  /** state.md §12 item 3: the device whose lease of a session in that worktree was granted last, else the primary laptop. */
  gitAuthority(spaceId: string, root: string): string | null {
    for (const r of this.db.all<{ cwd: string; device: string }>("SELECT cwd, device FROM lease_cwd WHERE space = ? ORDER BY at DESC", spaceId)) {
      if (root === "" || inSubtree(root, r.cwd)) {
        const d = this.devices.get(r.device);
        if (d !== null && d.revokedAt === null) return d.deviceId;
      }
    }
    return this.devices.primaryLaptop()?.deviceId ?? null;
  }

  async commit(p: CommitPrincipal, ns: string, req: CommitRequest, route: string, opts: { hash?: string; historyOp?: HistoryOp; skipGuards?: boolean } = {}): Promise<CommitResult> {
    const hash = opts.hash ?? (await sha256Hex(sortedJson(req)));
    const at = now();
    const call = { p, ns, req, route, hash, at, ...(opts.historyOp !== undefined ? { historyOp: opts.historyOp } : {}), ...(opts.skipGuards === true ? { skipGuards: true } : {}) };
    const out = evaluateCommit(this.commitEnv, call);
    if (out.kind === "done") return out.result;
    const guard = await this.guards.hold(out.draft);
    this.statusChanged();
    throw new FilesError("mass_delete_guard", "this commit needs the owner's confirmation", guard as unknown as JsonObject);
  }

  /** files-api.md §8.8: applies the held commit; failures (except `locked`) mark the guard failed. */
  async confirmGuard(id: string, at: number): Promise<{ guard: GuardConfirmation; result: CommitResult }> {
    const row = this.guards.get(id, at);
    const { desk } = this.data;
    const waits = desk.waits(id); // deletes of big files, alone or beside ordinary ones (data-moves.md §4.3)
    if (waits) desk.mayConfirm(id); // before the ordinary ones are done
    if (waits && row?.guard.state !== "pending") {
      const guard = desk.resolve(id, true);
      this.statusChanged();
      return { guard, result: { seq: this.files.nsRow(guard.namespace)?.head_seq ?? 0, committedAt: at, results: [], conflictCopy: null } };
    }
    if (row === null) throw new FilesError("not_found", "no such guard confirmation");
    if (row.guard.state === "expired") throw new FilesError("expired", "the confirmation expired");
    if (row.guard.state !== "pending") throw new FilesError("already_resolved", "the guard was already resolved", { resolvedBy: row.guard.state });
    const req = await this.guards.request(id);
    let result: CommitResult;
    try {
      const out = evaluateCommit(this.commitEnv, { p: row.principal, ns: row.guard.namespace, req, route: row.route, hash: row.hash, at, confirmed: true });
      if (out.kind !== "done") throw new FilesError("internal", "a confirmed commit was held again");
      result = out.result;
    } catch (err) {
      const e = toFilesError(err);
      if (e.code !== "locked") {
        await this.guards.resolve(id, "failed", null);
        this.statusChanged();
      }
      throw e;
    }
    const guard = await this.guards.resolve(id, "confirmed", result.seq);
    if (desk.waits(id)) desk.resolve(id, true);
    this.statusChanged();
    return { guard, result };
  }

  /** The owner, or the device that deleted, says no. */
  async rejectGuard(id: string, at: number, by: string | null): Promise<GuardConfirmation> {
    const row = this.guards.get(id, at);
    const { desk } = this.data;
    const big = desk.waits(id) ? (desk.guards([]).find((g) => g.confirmationId === id) ?? null) : null;
    const guard = big !== null && row?.guard.state !== "pending" ? big : row?.guard;
    if (guard === undefined) throw new FilesError("not_found", "no such guard confirmation");
    if (by !== null && !(guard.principal.kind === "device" && guard.principal.id === by)) throw new FilesError("forbidden", "only the writing device rejects its guard");
    if (guard.state === "expired") throw new FilesError("expired", "the confirmation expired");
    if (guard.state !== "pending") throw new FilesError("already_resolved", "the guard was already resolved", { resolvedBy: guard.state });
    const said = big === null ? null : desk.resolve(id, false);
    const out = guard === big ? said! : await this.guards.resolve(id, "rejected", null);
    this.statusChanged();
    return out;
  }

  private guardResolved(guard: GuardConfirmation, principal: FilesPrincipal): void {
    if (principal.kind === "device") {
      this.hub.push(principal.id, { type: "guard.resolved", confirmationId: guard.confirmationId, namespace: guard.namespace, decision: guard.state, seq: guard.resolvedSeq });
    }
    this.statusChanged();
  }

  /**
   * files-api.md §8.9: one delete commit of what is current, then every history item of those subtrees goes; their blobs
   * are queued for GC without grace. `internal` skips the access check (session purge of the agent namespace).
   */
  async purge(p: FilesPrincipal, ns: string, roots: string[], key: string, hash: string, internal = false): Promise<PurgeResponse> {
    const at = now();
    const n = internal ? this.files.nsRow(ns) : this.files.access(p, ns, true);
    if (n === null) throw new FilesError("not_found", "no such namespace");
    const scope = { principalKind: p.kind, principalId: p.id, route: `POST /v1/ns/${ns}/purge`, key };
    const hit = idemLookup(this.db, scope, hash, at);
    if (hit !== null) return hit.body as PurgeResponse;
    this.keep.check(ns, roots.map((path) => ({ path, recursive: true })), at);
    this.quota.check(at);
    let hook: () => void = () => undefined;
    let seq: number | null = null;
    let made = 0;
    const out = this.run(() => {
      const current = new Map<string, NonNullable<ReturnType<FilesEngine["tree"]["get"]>>>();
      for (const root of roots) for (const e of this.files.subtree(n, root, Infinity, () => undefined as never)) current.set(e.path, e);
      const purged = this.files.log.purgePaths(ns, roots);
      if (current.size > 0) {
        seq = n.head_seq + 1;
        const items: LogItem[] = [...current.keys()].map((path) => ({ p: path, o: "delete", e: null, m: null, h: "delete", v: null }));
        if (n.kind === "space") this.projects.commit(ns, items, [], (path) => (current.has(path) ? null : this.files.tree.get(ns, path)), at);
        hook = this.files.tree.write(ns, new Map([...current.keys()].map((k) => [k, null])));
        const files = [...current.values()].filter((e) => e.kind !== "dir");
        this.db.run(
          "UPDATE ns SET head_seq = ?, proj_seq = ?, changes = changes + ?, tracked_files = tracked_files - ?, git_files = git_files - ?, total_bytes = total_bytes - ? WHERE id = ?",
          seq,
          seq,
          items.length,
          files.length,
          files.filter((e) => gitPath(e.path)).length,
          files.reduce((s, e) => s + e.size, 0),
          ns,
        );
        made = items.length;
        this.files.log.append(ns, { seq, at, writer: p.id, writerName: p.name, message: "purge", items });
        this.files.locks.afterCommit(ns, roots, new Map(), [], at);
        for (const root of roots) this.files.props.dropSubtree(ns, root);
      }
      const shas = new Set<string>();
      for (const e of [...purged.entries, ...current.values()]) for (const c of e.chunks ?? []) shas.add(c.sha256);
      // A new time for a blob that is queued already: a GC step that runs now drops only the rows it read.
      for (const sha of shas) this.db.run("INSERT INTO gc_queue (sha, at) VALUES (?, ?) ON CONFLICT (sha) DO UPDATE SET at = max(excluded.at, at + 1)", sha, at);
      const result: PurgeResponse = { purgedVersions: purged.versions, seq };
      idemStore(this.db, scope, hash, 200, result, at);
      return result;
    });
    hook();
    if (seq !== null) this.onCommitted({ ns, seq, at, items: made, principal: p, result: { seq, committedAt: at, results: [], conflictCopy: null }, conflicts: [] });
    return out;
  }

  private onCommitted(ev: Committed): void {
    const writer = ev.principal.kind === "device" ? this.devices.get(ev.principal.id) : null;
    const own = writer?.sync?.namespaces.find((n) => n.ns === ev.ns);
    if (writer != null && own !== undefined) {
      // What a device sent itself is nothing that it lacks. Its connection keeps that, no row does.
      own.changes += ev.items;
      if (own.applied === ev.seq - 1) own.applied = ev.seq;
      this.hub.keepReport(writer.deviceId, writer.sync!);
    }
    if (writer != null) this.sessions.stored(ev.ns, ev.result.results.flatMap((r) => (r.entry === null ? [] : [r.path])), writer.deviceId, ev.at);
    this.hub.toDevices({ type: "sync.head", namespace: ev.ns, seq: ev.seq });
    this.hub.toViewers(`files:${ev.ns}`, { type: "files.changed", namespace: ev.ns, seq: ev.seq });
    for (const c of ev.conflicts) this.hub.toViewers("status", { type: "files.conflict", namespace: ev.ns, path: c.path, originalPath: c.originalPath, deviceName: c.deviceName, at: c.at });
    this.statusChanged();
  }

  /** SHOULD `lock.changed` (stream.md §5) to devices. */
  private lockChanged(ns: string, path: string, lock: Lock | null): void {
    const msg = { type: "lock.changed", namespace: ns, path, lock };
    if (this.keep.closed(ns, path)) this.hub.toLaptops(msg); // no server hears a path in there (keep-here.md §5)
    else this.hub.toDevices(msg);
  }

  /**
   * state.md §17.3: reads the `.git` files that commits wrote, each once and at most `gitFileMaxBytes` of it, as many as
   * one request may read under the plan. What is left, or cannot be read, waits for the space's next commit or the
   * hourly maintenance.
   */
  private async readGitFiles(ns: string): Promise<void> {
    const max = DEFAULTS.gitFileMaxBytes;
    const files = this.projects
      .toRead(ns, now())
      .map(({ root, entry }) => ({ root, entry, key: `${ns}\n${root}\n${entry.contentId}` }))
      .filter((f) => !this.reading.has(f.key))
      .slice(0, this.caps.downloadMaxChunkReads);
    const texts = new Map<string, { contentId: string; text: string }>();
    await Promise.all(
      files.map(async ({ root, entry, key }) => {
        this.reading.add(key);
        try {
          const chunk = entry.chunks?.[0];
          const got = chunk === undefined ? null : await this.store().get(blobKey(chunk.sha256), { offset: 0, length: Math.min(chunk.size, max) });
          if (chunk !== undefined && got === null) return;
          const text = got === null ? "" : await new Response(got.body).text();
          // A line that goes on past the limit is no whole line.
          texts.set(root, { contentId: entry.contentId ?? "", text: entry.size > max ? text.slice(0, text.lastIndexOf("\n") + 1) : text });
        } catch (err) {
          console.error("a .git file was not read", err);
        } finally {
          this.reading.delete(key);
        }
      }),
    );
    if (texts.size === 0) return;
    const at = now();
    this.run(() => this.projects.read(ns, texts, at));
    await this.afterEntry(at);
  }

  // -- storage and upload budgets (files-api.md §3.3) ----------------------------------------------------

  storageBytes(): number {
    return this.db.getMeta<number>("storage_bytes") ?? 0;
  }

  /** storageBudgetBytes, or what it is once the files leave the own storage: right before the next upload. */
  private budget(): number {
    return this.besideBucket && this.home === "own" ? DEFAULTS.storageBudgetBytes : this.settings().storageBudgetBytes;
  }

  storageFull(): boolean {
    return this.storageBytes() >= this.budget();
  }

  /** files-api.md §3.3 (D-807): the stored bytes at which a device's next upload is refused. */
  private deviceLimit(now: boolean): number {
    const budget = this.budget();
    const reserve = DEFAULTS.doRoomReserveBytes;
    if (!now) return this.ownStorage ? budget - reserve : budget;
    // What was stored when a budget came to this hub, as long as that is more than the budget; else 0.
    const held = this.db.getMeta<number>("budget_held") ?? 0;
    if (!this.ownStorage) return Math.max(budget, held) + reserve;
    return held === 0 ? budget : Math.min(held + reserve, DEFAULTS.doRoomBytes);
  }

  /** What a device may still store: what can wait, or what cannot (`now`). */
  room(now: boolean): number {
    return Math.max(0, this.deviceLimit(now) - this.storageBytes());
  }

  /** What big files of a device may still take: the rest of the budget stays for code, settings and conversations. */
  roomBig(): number {
    return Math.max(0, Math.floor((this.budget() * DEFAULTS.bigFilesPercent) / 100) - this.storageBytes());
  }

  /** Throws what a device's next upload would be refused with, for the day or for the room. */
  checkDeviceUpload(at: number, now: boolean): void {
    if (this.ownStorage) this.quota.checkReserve(at, now ? DEFAULTS.doNowReservePercent : DEFAULTS.doWaitReservePercent);
    if (this.room(now) === 0) throw fullStorage();
  }

  /** `now`: it cannot wait, which counts for a device alone (state.md §2.5). */
  checkUploadBudget(p: Principal, length: number, at: number, now = false): Uploader {
    if (p.kind === "admin") throw new FilesError("forbidden", "admin tokens do not upload blobs", { required: ["laptop", "machine", "web"] });
    if (p.kind === "app_password" && p.readOnly) throw new FilesError("read_only", "this app password is read-only");
    const device = p.kind === "device";
    const up: Uploader = { kind: p.kind, id: p.id, ...(device && now ? { now } : {}) };
    if (device) this.checkDeviceUpload(at, now);
    else {
      if (this.ownStorage) this.quota.checkReserve(at, DEFAULTS.doRowsReservePercent);
      if (this.storageFull()) throw fullStorage();
    }
    const daily = this.dailyKey(p, at);
    if (daily !== null) {
      const used = this.db.one<{ bytes: number }>("SELECT bytes FROM upl WHERE k = ?", daily.key)?.bytes ?? 0;
      if (used + length > daily.limit) {
        throw new FilesError("upload_budget_exceeded", "today's upload budget is used up", { limitName: daily.limitName, limit: daily.limit, resetAt: nextUtcMidnight(at) });
      }
    }
    if (this.besideBucket) {
      this.intoBucket();
      // The second copy takes rows of the day, so it ends where such an upload ends without a bucket.
      if (this.quota.percent(at) < 100 - (device && !now ? DEFAULTS.doWaitReservePercent : DEFAULTS.doRowsReservePercent)) up.keep = true;
    }
    return up;
  }

  private dailyKey(p: { kind: string; id: string }, at: number): { key: string; limit: number; limitName: string } | null {
    if (p.kind === "app_password") return { key: `${utcDay(at)}\napp_password\n${p.id}`, limit: DEFAULTS.appPasswordDailyUploadBytes, limitName: "appPasswordDailyUploadBytes" };
    if (p.kind === "web_session") return { key: `${utcDay(at)}\nweb`, limit: DEFAULTS.webDailyUploadBytes, limitName: "webDailyUploadBytes" };
    return null;
  }

  /** The Worker stored blobs for `up`: storage estimate, daily upload bytes, touches (state.md §2.2). */
  blobsStored(up: Uploader, writes: BlobWrite[], at: number): void {
    this.run(() => {
      const fresh = writes.filter((w) => !w.existed).reduce((s, w) => s + w.size, 0);
      this.countRows(up.took ?? []);
      if (fresh > 0) {
        this.db.setMeta("storage_bytes", this.storageBytes() + fresh);
        const daily = this.dailyKey(up, at);
        if (daily !== null) this.db.run("INSERT INTO upl (k, bytes) VALUES (?, ?) ON CONFLICT (k) DO UPDATE SET bytes = bytes + excluded.bytes", daily.key, fresh);
      }
      this.touchBlobs(writes, at);
      this.storageWarning(at);
    });
  }

  /** state.md §2.2: a writer met these stored blobs and may name them next; GC leaves them to it (§7.4). */
  touchBlobs(writes: BlobWrite[], at: number): void {
    for (const { sha256 } of writes.filter((w) => w.existed)) {
      const touched = this.db.one<{ at: number }>("SELECT at FROM blob_touch WHERE sha = ?", sha256)?.at ?? 0;
      if (at - touched > DEFAULTS.blobTouchAfterDays * DAY_MS) this.db.run("INSERT INTO blob_touch (sha, at) VALUES (?, ?) ON CONFLICT (sha) DO UPDATE SET at = excluded.at", sha256, at);
    }
  }

  blobsDeleted(sizes: number[]): void {
    if (this.ownStorage) this.countRows(sizes);
    this.setStorageBytes(this.storageBytes() - sizes.reduce((a, b) => a + b, 0));
  }

  /**
   * The end of a GC run corrects the estimate. The own storage knows its size. A bucket has what the run `listed`, and
   * maybe what came since: that only raises it, for an upload whose report was lost.
   */
  async recount(listed: number): Promise<void> {
    this.setStorageBytes((await this.store().used?.()) ?? Math.max(listed, this.storageBytes()));
  }

  private setStorageBytes(bytes: number): void {
    this.db.setMeta("storage_bytes", Math.max(0, bytes));
    if (!this.storageFull() && this.db.getMeta("budget_held") !== 0) this.db.setMeta("budget_held", 0);
    this.storageWarning(now());
  }

  /** The bucket has everything (state.md §2.4). */
  filesMoved(): void {
    this.run(() => {
      this.setHome("bucket");
      this.db.deleteMeta("move");
    });
    this.statusChanged();
  }

  /** The move began, or the bucket refused something that the own storage has alone now. */
  filesApart(): void {
    this.setHome("both");
  }

  private storageWarning(at: number): void {
    const budget = this.settings().storageBudgetBytes;
    const used = this.storageBytes();
    const percent = Math.floor((used * 100) / budget);
    if (percent >= DEFAULTS.storageWarnPercent) {
      this.warnings.raise("storage_over_budget", "Stored files are near the storage budget", { limitName: "storageBudgetBytes", percent }, at, { key: "storage_over_budget" });
    } else this.warnings.clear("storage_over_budget", "storage_over_budget");
  }

  /** files-api.md §3.2: the DO's own database above 50 % and again above 80 % of 10 GB (1 GB on Free). */
  private doStorageWarning(at: number): void {
    const limit = (this.plan === "free" ? 1 : 10) * 1_000_000_000;
    const percent = Math.floor((this.db.databaseSize * 100) / limit);
    const band = percent >= 80 ? 80 : percent >= 50 ? 50 : 0;
    const shown = this.db.getMeta<number>("do_storage_band");
    if (band === 0) {
      if (shown !== null) {
        this.db.deleteMeta("do_storage_band");
        this.warnings.clear("storage_over_budget", "doStorage");
      }
      return;
    }
    if (shown !== band) {
      this.db.setMeta("do_storage_band", band);
      this.warnings.raise("storage_over_budget", "The router's database is filling up", { limitName: "doStorage", percent }, at, { key: "doStorage", ttlMs: 30 * DAY_MS });
    }
  }

  // -- status (files-api.md §14.1) -------------------------------------------------------------------

  /** The files of a session go, from the namespace of its agent. */
  async purgeSession(s: SessionRec, p: FilesPrincipal): Promise<void> {
    const ns = agentNs(s.agent);
    if (this.files.nsRow(ns) === null) return;
    await this.purge(p, ns, [`sessions/${s.sessionId}`], `purge-session-${s.sessionId}`.slice(0, 128), `session:${s.sessionId}`, true);
  }

  /** handoff.md §13 item 6: a change of the agent failed, and its new session's agent is gone. */
  private async purgeGivenUp(s: SessionRec, at: number): Promise<void> {
    await this.purgeSession(s, { kind: "web_session", id: "router", name: "Lunafold" });
    this.run(() => {
      this.sessions.events.deleteSession(s.sessionId);
      this.sessions.touch(Object.assign(s, { purged: true, queue: [], turnPrompts: {}, pendingContinuation: null }), at);
    });
  }

  private storageStatus(names: boolean): StorageStatus {
    const { env, ownStorage } = this;
    const inOwn = this.home === "own";
    const move = this.maintenance.move.view();
    const waiting = this.devices.waiting();
    const historyFrom = this.files.log.from;
    return {
      // Where the files are, also when a version from before the move was put back.
      kind: inOwn ? "do" : ownStorage ? (this.db.getMeta<StorageKind>("bucket_kind") ?? "r2") : env.LUNAFOLD_STORAGE,
      usedBytes: this.storageBytes(),
      ...(this.wrongDeploy ? { wrongDeploy: true } : {}),
      ...(this.room(true) === 0 ? { full: true } : {}),
      ...(env.BLOBS === undefined || (inOwn && ownStorage) ? {} : { own: true }),
      ...(move === undefined ? {} : { move }),
      ...(waiting === null ? {} : { waiting: names ? waiting : onlyHowMuch(waiting) }),
      ...(historyFrom === 0 ? {} : { historyFrom }),
    };
  }

  /** `names`: as for `deviceView`. */
  status(at: number, names = false, to: Principal | null = null): DeploymentStatus {
    const settings = this.settings();
    const ownerYes = yesStatus(this, (id) => this.devices.get(id)?.revokedAt === null);
    const newest = passkeys(this).at(-1);
    const counts = { total: 0, running: 0, awaitingPermission: 0, paused: 0, error: 0 };
    for (const s of this.sessions.sessions()) {
      if (s.continuedBy !== undefined) continue; // one conversation counts once
      const d = this.sessions.derive(s, at);
      counts.total += 1;
      if (d.state === "running") counts.running += 1;
      else if (d.state === "awaiting_permission") counts.awaitingPermission += 1;
      else if (d.state === "paused") counts.paused += 1;
      else if (d.state === "error") counts.error += 1;
    }
    const adds = this.adds.list(at);
    const servers = ownServers(this);
    // A start key of an earlier version sleeps: that it failed then is no news, and nobody can act on it.
    const warnings: Warning[] = this.warnings.list(at).filter((w) => (w.code !== "start_key_failed" || this.awake("power")) && (w.code !== "app_password_exposed" || this.awake("file_apps")));
    for (const d of this.devices.active()) {
      // Its texts name files, also such that are only there: another device hears no more than the code, and of a server what kind and how many.
      for (const w of d.report?.warnings ?? []) {
        warnings.push({ ...w, ...(names ? {} : { message: "", details: d.kind === "machine" ? kindAndCount(w.details) : null }), deviceId: d.deviceId });
      }
    }
    const joins = this.joins.list(at);
    const jobs = this.jobs.recent(at);
    const list = this.lists.newest();
    const awake = SLEEPING.filter((f) => f !== "sessions" && this.awake(f));
    if (this.quotaStep(at) > 0) {
      const spent = this.quota.spent(at);
      const what = spent.quota === "doRequestsPerDay" ? "request" : "database write";
      warnings.push({ code: "free_plan_quota", message: `The Free plan's daily ${what} quota is ${spent.percent < 100 ? "almost used" : "used up"}`, details: { ...spent }, deviceId: null });
    }
    return {
      deploymentId: this.deployment()?.deploymentId ?? "",
      routerVersion: this.version,
      protocol: PROTOCOL_VERSION,
      serverTime: at,
      mode: settings.mode,
      settings,
      caps: this.caps,
      devices: this.devices.active().map((d) => this.deviceView(d, names)),
      machine: this.machine.view(at),
      ...(servers.length === 0 ? {} : { machines: servers.map((d) => this.machine.view(at, d)) }),
      spaces: this.files.spaces().map((s) => this.keep.sums(to, s.spaceId, s)),
      sync: { namespaces: this.files.namespaces().map((n) => this.keep.sums(to, n.id, { namespace: n.id, headSeq: n.head_seq, trackedFiles: n.tracked_files, totalBytes: n.total_bytes })) },
      guards: this.guardsShown("pending", at, to),
      sessions: counts,
      warnings,
      ...(ownerYes === null ? {} : { ownerYes }),
      passkeys: { newest: newest === undefined ? null : { name: newest.name, createdAt: newest.createdAt } },
      ...(joins.length === 0 ? {} : { joins }),
      storage: this.storageStatus(names),
      connects: [...this.joins.connects(), ...this.adds.connects(at).filter((way) => way !== "line" || list === null)],
      ...(adds.length === 0 ? {} : { adds }),
      ports: this.forwards.status(at),
      ...(this.sessionsOn ? { agentSessions: true as const } : {}),
      ...(awake.length === 0 ? {} : { awake }),
      ...(list === null ? {} : { list: list.n }),
      ...(jobs.length === 0 ? {} : { jobs }),
      folder: serverGets(this, at),
    };
  }

  /** The deletes that wait, without those in an agent's namespace while no device reaches one. */
  guardsShown(state: "all" | "pending", at: number, to: Principal | null = null): GuardConfirmation[] {
    const guards = this.data.guards(this.guards.list(state, at)).map((g) => {
      const sight = this.keep.sight(to, g.namespace);
      return sight === undefined ? g : { ...g, samplePaths: g.samplePaths.filter((p) => !sight.hides(p)) };
    });
    return this.awake("agent_state") ? guards : guards.filter((g) => !isAgentNs(g.namespace));
  }

  // -- entry points ---------------------------------------------------------------------------------

  /** One RPC entry: errors travel as an ErrorBody (custom error fields do not survive RPC); then flush and reschedule. */
  async rpc<T>(fn: (at: number) => T | Promise<T>): Promise<Result<T>> {
    const at = now();
    this.requests += 1;
    let out: Result<T>;
    try {
      out = { ok: true, value: await fn(at) };
    } catch (err) {
      this.resetCaches();
      out = { ok: false, error: toFilesError(err).toBody() };
    }
    await this.afterEntry(at);
    return out;
  }

  filesRpc(call: FilesCall & FromWorker): Promise<Result<unknown>> {
    this.requests += call.calls ?? 0;
    return this.rpc((at) => {
      // The two calls after which the Worker reads or writes contents.
      if (call.op === "openRead" || call.op === "ingest") this.store(call.storage);
      if (call.op === "ingest" || call.op === "locks.acquire" || call.op === "props.patch") this.quota.check(at); // a commit asks itself
      return filesCall(this, call, at);
    });
  }

  /**
   * auth.md §7 and §10: B3 hashes the normalized password; unknown ones count as failures per client IP. The password is
   * checked first: a valid one always passes, only failing attempts above the limit get `429 rate_limited`.
   */
  verifyAppPassword(hash: string | null, ip: string | null): Promise<Result<AppPasswordPrincipal | null>> {
    return this.rpc((at) => {
      const out = this.run((): { principal: AppPasswordPrincipal } | { error: FilesError } => {
        const row = hash === null ? null : this.db.one<{ data: string }>("SELECT data FROM apppw WHERE hash = ?", hash);
        if (row === null) return { error: this.rate.fail("app_password", ip, at, new FilesError("unauthorized", "unknown app password")) };
        const ap = JSON.parse(row.data) as AppPassword;
        // lastUsedAt is coarse (one write per appPasswordTouchIntervalMs) to spare DO row writes.
        if (ap.lastUsedAt === null || at - ap.lastUsedAt >= DEFAULTS.appPasswordTouchIntervalMs) {
          ap.lastUsedAt = at;
          this.db.note(() => this.db.run("UPDATE apppw SET data = ? WHERE id = ?", JSON.stringify(ap), ap.appPasswordId));
        }
        return { principal: { kind: "app_password", id: ap.appPasswordId, name: ap.name, spaces: ap.spaces, readOnly: ap.readOnly } };
      });
      if ("principal" in out) return out.principal;
      if (out.error.code === "rate_limited") throw out.error;
      return null;
    });
  }

  /** SEC-23 (webdav.md §1): an app password sent over plain http is revoked and `app_password_exposed` raised. */
  revokeExposedAppPassword(id: string): Promise<Result<null>> {
    return this.rpc((at) =>
      this.run(() => {
        const row = this.db.one<{ data: string }>("SELECT data FROM apppw WHERE id = ?", id);
        if (row === null) return null;
        const ap = JSON.parse(row.data) as AppPassword;
        this.db.run("DELETE FROM apppw WHERE id = ?", id);
        this.files.dropPrincipalState("app_password", id);
        this.warnings.raise("app_password_exposed", "An app password was sent over plain http and was revoked", { appPasswordId: id, name: ap.name }, at, {
          key: `app_password_exposed:${id}`,
        });
        this.warnings.security("app_password_exposed", { appPasswordId: id }, at);
        this.statusChanged();
        return null;
      }),
    );
  }

  /**
   * The Worker stored blobs (PUT, batch, WebDAV ingest) or probed existing ones (missing). Answers with those that GC
   * deleted: they are not stored (state.md §2.2).
   */
  blobsReported(up: Uploader | null, writes: BlobWrite[]): Promise<Result<string[]>> {
    return this.rpc((at) => {
      if (up !== null) this.blobsStored(up, writes, at);
      else this.run(() => this.touchBlobs(writes, at));
      return this.maintenance.gone(writes.map((w) => w.sha256));
    });
  }

  async api(call: ApiCall): Promise<ApiReply> {
    const at = now();
    this.requests += 1 + (call.calls ?? 0);
    const cookies: string[] = [];
    let out: ApiReply;
    try {
      const m = matchRoute(this.routes, call.method, call.path);
      if (m === null) throw new FilesError("not_found", "no such route");
      if ("allow" in m) throw new FilesError("method_not_allowed", "method not allowed here", { allow: m.allow });
      const lenient = m.route.allow.includes("none") || m.route.allow.includes("bootstrap");
      const resolved = await this.auth.resolve(call.auth, at, !lenient);
      if (resolved.setCookie !== undefined) cookies.push(resolved.setCookie);
      checkDoor(m.route, resolved.principal, this.lists.newest() !== null);
      if (!this.sessionsOn) refuseWhileOff(m.route, resolved.principal);
      refuseAsleep(m.route, resolved.principal, this.awake);
      refuseWithoutYes(this, m.route, resolved.principal);
      // Two things go on when the hub's day is over: `batch-get`, with which a device gets its files, only reads (D-1126), and
      // access can always be taken away and work be stopped (D-1129). A route with `ownDay` answers that by itself.
      const reads = call.method === "GET" || call.method === "HEAD" || call.path === "/v1/blobs/batch-get";
      if (!reads && !m.route.ownDay && !goesOnLate(m.route, resolved.principal)) this.quota.check(at);
      const req: Req = { app: this, call, at, principal: resolved.principal, params: m.params, query: call.query, cookies };
      if (resolved.bootstrapToken !== undefined) req.bootstrapToken = resolved.bootstrapToken;
      out = await m.route.handler(req);
      if (out.plan !== undefined) this.store(call.storage);
    } catch (err) {
      this.resetCaches();
      out = errorReply(err);
    }
    if (cookies.length > 0) out = { ...out, headers: [...(out.headers ?? []), ...cookies.map((c): [string, string] => ["Set-Cookie", c])] };
    await this.afterEntry(at);
    return out;
  }

  async upgrade(request: Request): Promise<Response> {
    const at = now();
    this.requests += 1;
    const res = await ws.upgrade(this, request, at);
    await this.afterEntry(at);
    return res;
  }

  async wsMessage(socket: WebSocket, data: string | ArrayBuffer): Promise<void> {
    const at = now();
    const tunnel = this.tunnels.info(socket);
    if (tunnel !== null) {
      // Thousands of these make up one download, and they change nothing that the end of an entry looks at.
      if (this.tunnels.onMessage(socket, tunnel, data, at)) await this.afterEntry(at);
      return;
    }
    this.messages += 1;
    ws.onMessage(this, socket, data, at);
    await this.afterEntry(at);
  }

  async wsClose(socket: WebSocket, code: number): Promise<void> {
    const at = now();
    try {
      socket.close(code === 1005 || code === 1006 ? 1000 : code, "closed");
    } catch {
      // already closed
    }
    const tunnel = this.tunnels.info(socket);
    if (tunnel !== null) this.tunnels.onClose(socket, tunnel, at);
    else ws.onClose(this, socket, at);
    await this.afterEntry(at);
  }

  async alarm(): Promise<void> {
    this.requests += 1;
    this.alarmAt = null;
    this.pushed = 0;
    try {
      const at = now();
      this.tick(at);
      await this.cleanUp(at);
    } catch (err) {
      console.error("alarm failed", err);
    }
    await this.afterEntry(now());
  }

  /** What is due now, but for the cleanup: the checks of start keys, leases and moves, the machine, presence, and rings. */
  private tick(at: number): void {
    if (this.awake("power")) this.waitUntil(this.startKeys.tick(at)); // no key of an earlier version is tried
    this.run(() => {
      const before = this.machine.state(at);
      this.sessions.tick(at);
      this.machine.tick(at);
      this.doStorageWarning(at);
      this.joins.tick(at);
      this.computers.tick(at);
      if (this.machine.state(at) !== before) this.statusChanged();
      this.lookAround(at);
    });
    try {
      this.orders.tick();
    } catch (err) {
      console.error("a stop or a start failed", err);
    }
    this.sendDuePushes(at);
    try {
      this.run(() => this.adds.tick(at)); // apart from the sessions' own run, as the pushes are
    } catch (err) {
      console.error("the adds failed", err);
    }
    try {
      this.data.tick(at);
    } catch (err) {
      console.error("the big files failed", err);
    }
  }

  /**
   * stream.md §3: what only time changes in the status, the presence of the devices, a report that got too old to say
   * "in sync", and the warning about the day's quota.
   * Nothing calls for it: a device whose connection broke without a close is silent, and so is one that is heard again on
   * it. This runs at every alarm and at every report of any device. What it saw is stored: this object sleeps in between.
   */
  lookAround(at: number): void {
    const devices = this.devices.active().map((d) => {
      const presence = this.hub.presence(d.deviceId, d.kind, d.awake, d.closedAt, at);
      return `${d.deviceId} ${presence}${presence === "online" && d.sync !== undefined && this.reportOld(d, at) ? " old" : ""}`;
    });
    const seen = [...devices, `quota ${this.quotaStep(at)}`].join(", ");
    if (this.db.getMeta<string>("seen") === seen) return;
    this.db.setMeta("seen", seen);
    this.statusChanged();
  }

  /** The warning about the day's quota: none (0), almost used (80), or used up (100). */
  private quotaStep(at: number): 0 | 80 | 100 {
    const percent = this.quota.percent(at);
    return percent >= 100 ? 100 : percent >= 80 ? 80 : 0;
  }

  /**
   * state.md §7.4: the cleanup waits for the bucket, for seconds in a large hub and for minutes when the bucket hangs.
   * The platform runs no other alarm before this one has ended, so this one does meanwhile what the next one would.
   */
  private async cleanUp(at: number): Promise<void> {
    this.cleaning = true;
    try {
      const run = this.maintenance.run(at);
      while (!(await endsWithin(run, DEFAULTS.maintenanceLookIntervalMs))) {
        const t = now();
        if (this.alarmAt !== null && t < this.alarmAt) continue;
        this.alarmAt = null;
        try {
          this.tick(t);
          await this.afterEntry(t);
        } catch (err) {
          console.error("alarm failed", err);
        }
      }
    } finally {
      this.cleaning = false;
    }
  }

  /** push.md §6: apart from the sessions' own run, so that a fault here stops no lease. */
  private sendDuePushes(at: number): void {
    if (!this.awake("push")) return;
    try {
      const jobs = this.run(() => this.notify.due(at, DEFAULTS.pushSendsPerRun - this.pushed));
      this.pushed += jobs.length;
      // Sent once that is stored, and not awaited: a slow push service holds up nothing.
      if (jobs.length > 0) this.waitUntil(this.notify.send(jobs));
    } catch (err) {
      console.error("notifications failed", err);
      this.notify.postpone(at);
    }
  }

  /** After every entry: a stop goes on once no reply runs, and the sessions of a server follow its power (modes.md §8.1). */
  private followPower(at: number): void {
    const servers = ownServers(this);
    for (const { deviceId } of servers) this.orders.idle(deviceId);
    const picks = servers.map(({ deviceId }) => this.orders.pick(deviceId)).join();
    if (servers.length === 0 || picks === this.picks) return;
    this.run(() => this.sessions.evaluateAll(at));
    this.picks = picks;
  }

  /** The stop and the start of every own server, as `machines` shows them. */
  private powerNow(): string {
    return JSON.stringify(ownServers(this).map((d) => [d.deviceId, this.orders.view(d.deviceId)]));
  }

  private flush(at: number): void {
    // First, because what follows writes rows and can fail: at its share of the free day forwarding stops, whatever else does.
    if (this.day.pausedUntil(at) !== null) this.tunnels.closeAll(4429, "rate_limited");
    this.followPower(at);
    const lists = this.projects.takeChanged();
    if (lists.length > 0) {
      // stream.md §6 (D-386): each list whole, then the sessions whose project changed with it.
      if (this.hub.hasViewers("sessions")) {
        for (const ns of lists) {
          const projects = this.projects.pushed(ns, at);
          if (projects !== null) this.hub.toViewers("sessions", { type: "projects.changed", spaceId: ns, projects, ...this.keep.shown([ns]) });
        }
      }
      this.sessions.markAll();
    }
    for (const s of this.sessions.takeGivenUp()) this.waitUntil(this.purgeGivenUp(s, at));
    if (this.projects.takeAdded()) tellValuesChanged(this, (d) => d.kind === "laptop"); // values.md §4.3
    if (this.sessions.flush(at)) this.statusDirty = true;
    // A step that no page shows is no news.
    if (this.powerDirty && this.hub.hasViewers("status") && this.powerNow() !== this.powerShown) this.statusDirty = true;
    this.powerDirty = false;
    if (this.forwards.push(at)) this.statusDirty = true;
    if (this.statusDirty) {
      this.statusDirty = false;
      if (this.hub.hasViewers("status")) {
        const status = this.status(at, true);
        this.powerShown = this.powerNow();
        this.hub.toViewers("status", { type: "status.changed", status });
      }
    }
    this.data.settle();
    this.day.save(at);
    const [requests, messages] = [this.requests + takeCalls(), this.messages];
    this.requests = this.messages = 0;
    this.quota.record(at, requests, messages);
  }

  async afterEntry(at: number): Promise<void> {
    try {
      this.flush(at);
    } catch (err) {
      console.error("flush failed", err);
      this.resetCaches();
    }
    for (const ns of this.projects.takeWaiting()) this.waitUntil(this.readGitFiles(ns));
    const deadlines = [this.sessions.nextDeadline(at), this.machine.nextDeadline(at), this.maintenance.nextDeadline(at, this.cleaning), this.awake("push") ? this.notify.nextDeadline() : null, this.awake("power") ? this.startKeys.nextDeadline() : null, this.orders.nextDeadline(), this.joins.nextDeadline(), this.computers.nextDeadline(), this.adds.nextChangeAt(at), this.forwards.nextDeadline(at), this.data.nextDeadline(), this.nextOld(at)];
    const times = deadlines.filter((t): t is number => t !== null);
    if (times.length === 0) return;
    const next = Math.max(Math.min(...times), at + 100);
    if (this.alarmAt !== null && Math.abs(this.alarmAt - next) < 500) return;
    if (this.alarmAt !== null && this.alarmAt > now() && this.alarmAt <= next) return;
    try {
      await this.ctx.storage.setAlarm(next);
      this.alarmAt = next;
      this.db.addRows(1);
      this.quota.record(at); // `flush` has counted already, and the object may sleep now
    } catch (err) {
      // The free day's rows are used up, and an alarm is a row (D-504). The answer stands; the next entry tries again.
      console.error("the alarm was not set", err);
    }
  }
}

/** Each own server has a warning of its own; a provider's machine is the only one (D-619). */
const setupSlowKey = (server?: StoredDevice): string => (server === undefined ? "machine_setup_slow" : `machine_setup_slow:${server.deviceId}`);

/** Whether `p` ends within `ms`; its failure is thrown. */
async function endsWithin(p: Promise<unknown>, ms: number): Promise<boolean> {
  let timer: number | null = null;
  const late = new Promise<false>((done) => (timer = setTimeout(done, ms, false)));
  try {
    return await Promise.race([p.then(() => true), late]);
  } finally {
    clearTimeout(timer);
  }
}

/** files-api.md §3.1 error body; `Retry-After` (seconds) on 429/503, `Allow` on 405. */
export function errorReply(err: unknown): ApiReply {
  const e = toFilesError(err);
  const body = e.toBody();
  const headers: [string, string][] = [];
  const retry = retryAfterOf(e);
  if (retry !== undefined) {
    body.retryAfterMs = retry;
    if (e.status === 429 || e.status === 503) headers.push(["Retry-After", String(Math.max(1, Math.ceil(retry / 1000)))]);
  }
  if (e.code === "method_not_allowed" && Array.isArray(e.details?.["allow"])) headers.push(["Allow", (e.details["allow"] as string[]).join(", ")]);
  return { status: e.status, body: { error: body }, headers };
}
