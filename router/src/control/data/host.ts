// Big files in the router (contracts/data-moves.md): what their records need of the rest of it (DataHost), and what the rest
// calls. No path is logged here.
import { DEFAULTS, FREE_PLAN_DEFAULTS, dataFolderIn, type DeviceId, type Entry, type GuardConfirmation, type RelPath, type RelPathOrRoot, type SpaceId, type TimestampMs } from "../../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../../contracts/ts/src/files-service.ts";
import { now } from "../../lib/clock.ts";
import type { App } from "../app.ts";
import { projectRoot, type DataDevice, type DataHost, type DataProjectUse, type DataStart } from "../data-seams.ts";
import type { StoredDevice } from "../devices.ts";
import { guardedFiles } from "../files/engine.ts";
import { deletesIn } from "../files/guards.ts";
import type { Placed } from "../sessions/model.ts";
import { Desk, onDataMessage } from "./messages.ts";
import { migrateData } from "./tables.ts";

/** The device says that it has big files (stream.md §5). Whether that counts here: `Data.knows`. */
const knowsData = (d: Pick<StoredDevice, "capabilities">): boolean => d.capabilities.includes("data");

/** A server that the owner picked for a project: the id of the project, "" for none, and where it was then. */
interface Use {
  spaceId: SpaceId;
  projectId: string;
  root: string;
  device: DeviceId;
}
/** A row of `data_start`. */
interface Start extends Use {
  by: DeviceId;
  since: TimestampMs;
}
/** What a start wrote before its device was asked, and the starts that need it and have no clear answer yet. */
interface Unsure {
  jobs: Set<string>;
  undo(): void;
}
/** A start waits on a device that asked for what is missing within this time (§5.5). */
const WAITS_MS = 2 * DEFAULTS.runDataAskMs;
/** The bytes that a free router passes on between two computers in a day (§5.8, §8.1). */
const DAY_BYTES = Math.floor((FREE_PLAN_DEFAULTS.doRequestsPerDay * DEFAULTS.forwardDaySharePercent) / 100) * DEFAULTS.tunnelMessageMaxBytes;

export class Data {
  readonly desk: Desk;
  /** What each plan and each change asks for many times, until something changes or this turn of the router ends. */
  private facts: { devices?: DataDevice[]; projects: Map<SpaceId, DataProjectUse[]> } | null = null;
  private uses: Use[] | null = null;
  private begun: Start[] | null = null;
  /** The projects in which a start waits, by device and project folder. In memory alone: who waits asks again. */
  private readonly waiting = new Map<string, { device: DeviceId; spaceId: SpaceId; root: RelPathOrRoot; at: TimestampMs }>();
  /** By what was written. In memory alone: without it the rows stay, as after an answer that did not come. */
  private readonly unsure = new Map<string, Unsure>();
  /** The plan that is due, and the timer that brings it when no entry does before. */
  private due: (() => void) | null = null;
  private timer: number | null = null;
  /** A transfer ended since the last plan: that one waits for no second. */
  private next = false;
  /** The last plan; 0: none since this object woke up, so it does not know what the alarm was set for. */
  private plannedAt = 0;
  private wakeTime: TimestampMs | null = null;

  constructor(private readonly app: App) {
    this.desk = new Desk(this.host(), {
      losses: () => app.settings(),
      asks: (device, spaceId, root) => this.asks(device, spaceId, root),
      ...(app.plan === "free" && { dayBytes: DAY_BYTES }),
    });
  }

  /** The device has big files, and so has this router: while that way is asleep no device has any (data-moves.md §2.1). */
  knows(d: Pick<StoredDevice, "capabilities">): boolean {
    return this.app.bigFilesOn && knowsData(d);
  }

  /** `DataDesk.guards`. The deletes of big files that waited before that way fell asleep ask nobody any more. */
  guards(ordinary: GuardConfirmation[]): GuardConfirmation[] {
    return this.app.bigFilesOn ? this.desk.guards(ordinary) : ordinary;
  }

  init(): void {
    migrateData(this.app.db);
  }

  private host(): DataHost {
    const { app } = this;
    const device = (id: DeviceId): StoredDevice | null => {
      const d = app.devices.get(id);
      return d !== null && d.revokedAt === null && this.knows(d) ? d : null;
    };
    return {
      db: app.db,
      asleep: !app.bigFilesOn,
      now,
      devices: () => (this.turn().devices ??= this.devices()),
      projects: (spaceId) => {
        const { projects } = this.turn();
        let list = projects.get(spaceId);
        if (list === undefined) projects.set(spaceId, (list = this.projects(spaceId)));
        return list;
      },
      pick: (deviceId, spaceId, root) => {
        const d = device(deviceId);
        if (d !== null) this.use({ spaceId, cwd: root }, d, now());
      },
      starts: (spaceId) => this.starts(spaceId),
      pausedUntil: () => app.day.pausedUntil(now()),
      head: (spaceId) => app.files.nsRow(spaceId)?.head_seq ?? 0,
      ordinaryFiles: (spaceId) => {
        const n = app.files.nsRow(spaceId);
        return n === null ? 0 : guardedFiles(n);
      },
      ordinaryDeletes: (spaceId, id, since) => ({ count: deletesIn(app.guards.window(spaceId, `device:${id}`, since)), held: app.guards.waiting(spaceId, id, since) }),
      entryAt: (spaceId, path) => app.files.tree.get(spaceId, path),
      checkReserve: () => app.quota.checkReserve(now(), DEFAULTS.doRowsReservePercent),
      ask: (id, msg, ms) => (device(id) === null ? Promise.reject(new FilesError("unavailable", "the device does not answer")) : app.ask.ask(id, msg, ms, true)),
      tell: (id, msg) => device(id) !== null && app.hub.toDevice(id, msg),
      viewChanged: (spaceId) => {
        const topic = `files:${spaceId}`;
        if (!app.hub.hasViewers(topic)) return false;
        app.hub.toViewers(topic, { type: "data.view_changed", spaceId });
        return true;
      },
      closed: (spaceId, path) => app.keep.closed(spaceId, path),
      mayTouch: (spaceId, path) => app.keep.check(spaceId, [{ path, recursive: false }], now()),
      removed: (id) => {
        const d = app.devices.get(id);
        return d === null || d.revokedAt === null ? null : d.name;
      },
      wakeAt: (at) => void (this.wakeTime = at),
      planSoon: (plan, next) => {
        this.due = plan;
        this.next ||= next;
        this.timer ??= setTimeout(() => {
          this.timer = null;
          this.settle(true);
          app.waitUntil(app.afterEntry(now()));
        }, Math.max(0, this.plannedAt + DEFAULTS.dataPlanEveryMs - now()));
      },
    };
  }

  private turn(): NonNullable<Data["facts"]> {
    if (this.facts === null) {
      this.facts = { projects: new Map() };
      queueMicrotask(() => (this.facts = null));
    }
    return this.facts;
  }

  private devices(): DataDevice[] {
    const { app } = this;
    const at = now();
    const all = app.files.spaces().map((s) => s.spaceId);
    return app.devices.active().map((d) => {
      const laptop = d.kind === "laptop";
      return {
        deviceId: d.deviceId,
        name: d.name,
        laptop,
        // `onClose` still lists the connection that closes.
        online: d.closedAt === null && app.hub.online(d.deviceId, null, at) && (!laptop || d.awake),
        since: Math.max(0, ...app.hub.deviceSockets(d.deviceId).map((ws) => app.hub.info(ws)?.openedAt ?? 0)),
        capable: this.knows(d),
        ...(laptop && d.capabilities.includes("data_relay") && { relay: true as const }),
        // A server has every workspace, a computer those that it linked.
        spaces: laptop ? all.filter((id) => d.paths?.spaces?.[id] !== undefined) : all,
      };
    });
  }

  private projects(spaceId: SpaceId): DataProjectUse[] {
    const { app } = this;
    const at = now();
    const uses = this.used().filter((u) => u.spaceId === spaceId);
    const running = new Set<string>();
    if (uses.length > 0) for (const s of app.sessions.store.list()) if (s.spaceId === spaceId && s.lease !== null) running.add(`${s.lease.holderDeviceId} ${app.projects.folderOf(s, at).root}`);
    const on = new Map(app.projects.roots(spaceId, at).map((root) => [root, new Set<DeviceId>()]));
    const of = (root: string) => on.get(root) ?? on.set(root, new Set()).get(root)!;
    for (const u of uses) of(this.rootNow(u, at)).add(u.device);
    for (const s of this.starts(spaceId)) of(s.root); // also where it is no project
    const waits = new Set<string>();
    for (const [key, w] of this.waiting) {
      if (at - w.at > WAITS_MS) this.waiting.delete(key);
      if (w.spaceId !== spaceId || at - w.at > WAITS_MS) continue;
      // A server gets the files of a project by the owner's word alone, and not because it asked.
      if (!of(w.root).has(w.device) && app.devices.get(w.device)?.kind !== "laptop") continue;
      of(w.root).add(w.device);
      waits.add(`${w.device} ${w.root}`);
    }
    return [...on].map(([root, devices]) => ({
      spaceId,
      root,
      on: [...devices].map((deviceId) => {
        const start = waits.has(`${deviceId} ${root}`);
        return { deviceId, running: start || running.has(`${deviceId} ${root}`), ...(start && { waits: true as const }) };
      }),
    }));
  }

  /** The folder of a project now. */
  private rootNow({ spaceId, projectId, root }: Use, at: TimestampMs): string {
    return (projectId === "" ? null : this.app.projects.rootOf(spaceId, projectId, at)) ?? root;
  }

  private starts(spaceId: SpaceId): DataStart[] {
    const at = now();
    const there = new Set(this.app.devices.active().map((d) => d.deviceId));
    const rows = new Map<string, DataStart>(); // a folder that became a project has two
    for (const s of this.allStarts()) {
      const { device, by, since } = s;
      if (s.spaceId !== spaceId || !there.has(device) || !there.has(by)) continue;
      const root = this.rootNow(s, at);
      const key = `${device} ${by} ${root}`;
      rows.set(key, { spaceId, root, device, by, since: Math.min(since, rows.get(key)?.since ?? since) });
    }
    return [...rows.values()];
  }

  private allStarts(): Start[] {
    return (this.begun ??= this.app.db
      .all<{ space: string; project: string; root: string; device: string; by: string; since: number }>("SELECT * FROM data_start")
      .map(({ space, project, ...r }) => ({ spaceId: space, projectId: project, ...r })));
  }

  private used(): Use[] {
    return (this.uses ??= this.app.db.all<{ space: string; project: string; root: string; device: string }>("SELECT * FROM data_use").map((r) => ({ spaceId: r.space, projectId: r.project, root: r.root, device: r.device })));
  }

  // -- what the rest of the router says ------------------------------------------------------------------------

  /** A message of data-moves.md §3 from a device: the `result` of its `ack`. */
  message(deviceId: DeviceId, msg: Record<string, unknown>): unknown {
    const result = onDataMessage(this.desk, deviceId, msg);
    if (result !== undefined && "answers" in result && result.answers.some((a) => a.held !== undefined)) this.app.statusChanged();
    return result;
  }

  /** A device woke, went to sleep or away. */
  changed(): void {
    this.facts = null;
    if (this.app.devices.active().some((d) => this.knows(d))) this.desk.changed();
  }

  /** The owner started a session on a device, or moved it there. Nobody else calls this: a session of its own gives a server nothing. */
  sessionOn(s: Placed, d: StoredDevice, at: TimestampMs): void {
    this.use(s, d, at);
    this.changed();
  }

  /**
   * The computer `by` asks a device for a command in a folder (jobs.md §13.2): the row of `data_start`, for a server that of a
   * session, and what it deleted itself comes again (§8.1). In the caller's transaction, before the device is asked.
   */
  startOn(d: StoredDevice, by: DeviceId, spaceId: SpaceId, cwd: RelPathOrRoot, at: TimestampMs, jobId: string, databases: RelPath[] = []): void {
    const place = { spaceId, cwd };
    this.use(place, d, at, jobId);
    const { projectId, root } = this.app.projects.folderOf(place, at);
    const { deviceId: device } = d;
    const isRow = (s: Start) => s.device === device && s.by === by && s.spaceId === spaceId && s.projectId === projectId && s.root === root;
    const first = !this.allStarts().some(isRow);
    if (first) {
      this.app.db.run('INSERT INTO data_start (space, project, root, device, "by", since) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING', spaceId, projectId, root, device, by, at);
      this.begun = null;
    }
    this.needs(["start", device, by, spaceId, projectId, root], jobId, first, () => {
      this.app.db.run('DELETE FROM data_start WHERE space = ? AND project = ? AND root = ? AND device = ? AND "by" = ?', spaceId, projectId, root, device, by);
      this.begun = null;
    });
    if (!this.app.bigFilesOn) return;
    const projects = this.projects(spaceId);
    if (d.kind === "machine") {
      this.facts = null;
      const undo = this.desk.records.comeAgain(device, spaceId, (set) => projectRoot(projects, set) === root && (set.home !== device || dataFolderIn(root, set)?.is === "inputs"));
      this.needs(["deleted", device, spaceId, root], jobId, undo !== null, undo ?? (() => {}));
    }
    this.desk.records.opened(spaceId, by, databases, (set) => projectRoot(projects, set) === root);
    // Its next question is a first one: what the last plan said can be from before this start.
    for (const [key, w] of this.waiting) if (w.device === device && w.spaceId === spaceId) this.waiting.delete(key);
    this.changed();
  }

  /** Whether the computer `by` ever asked the device for a command in this space. */
  started(device: DeviceId, by: DeviceId, spaceId: SpaceId): boolean {
    return this.allStarts().some((s) => s.device === device && s.by === by && s.spaceId === spaceId);
  }

  /** What the start `jobId` needs under a key; `made`: it was not there before. Without a start somebody else needs it, so it stays. */
  private needs(what: string[], jobId: string | undefined, made: boolean, undo: () => void): void {
    const key = what.join("\n");
    if (made && jobId !== undefined) this.unsure.set(key, { jobs: new Set([jobId]), undo });
    else if (jobId === undefined) this.unsure.delete(key);
    else this.unsure.get(key)?.jobs.add(jobId);
  }

  /**
   * The device said yes or no to a start. With a no, what was written for this one goes again, unless another start needs it
   * too: so a device that takes no commands gets no files for one. Without an answer nobody calls this: it may have the start.
   */
  startSaid(jobId: string, taken: boolean): void {
    const mine = [...this.unsure].filter(([, u]) => u.jobs.delete(jobId) && (taken || u.jobs.size === 0));
    for (const [key, { undo }] of mine) {
      this.unsure.delete(key);
      if (!taken) undo();
    }
    if (!taken && mine.length > 0) this.changed();
  }

  /** A device asks what is missing for a start in a project; true when none waited there so far, so the plan is an old one. */
  private asks(device: DeviceId, spaceId: SpaceId, root: RelPathOrRoot): boolean {
    const key = `${device} ${spaceId} ${root}`;
    const at = now();
    const last = this.waiting.get(key);
    this.waiting.set(key, { device, spaceId, root, at });
    if (last !== undefined && at - last.at <= WAITS_MS) return false;
    this.facts = null;
    return true;
  }

  /**
   * A server has the big files of a project from now on (§5.1): only the owner's act does this, a session or the start `jobId`.
   * One that never connected has not said yet whether it knows them.
   */
  private use(s: Placed, d: StoredDevice, at: TimestampMs, jobId?: string): void {
    if (d.kind !== "machine" || !this.app.bigFilesOn || (d.instanceId !== null && !this.knows(d))) return;
    const { projectId, root } = this.app.projects.folderOf(s, at);
    const { spaceId } = s;
    const { deviceId } = d;
    const first = !this.used().some((u) => u.device === deviceId && u.spaceId === spaceId && u.projectId === projectId && u.root === root);
    if (first) {
      this.app.db.run("INSERT INTO data_use (space, project, root, device) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING", spaceId, projectId, root, deviceId);
      this.uses = null;
      this.facts = null;
    }
    this.needs(["use", deviceId, spaceId, projectId, root], jobId, first, () => {
      this.app.db.run("DELETE FROM data_use WHERE space = ? AND project = ? AND root = ? AND device = ?", spaceId, projectId, root, deviceId);
      this.uses = null;
      this.facts = null;
    });
  }

  forgetDevice(deviceId: DeviceId): void {
    this.app.db.run("DELETE FROM data_use WHERE device = ?", deviceId);
    this.app.db.run('DELETE FROM data_start WHERE device = ? OR "by" = ?', deviceId, deviceId);
    this.uses = this.begun = null;
    this.facts = null;
    this.desk.forgetDevice(deviceId);
  }

  /** What is left of a workspace or a device that is no more (maintenance.ts). */
  prune(): void {
    const { db, files, devices } = this.app;
    const spaces = new Set(files.spaces().map((s) => s.spaceId));
    for (const { space } of db.all<{ space: string }>("SELECT space FROM data_page UNION SELECT space FROM data_log UNION SELECT space FROM data_want UNION SELECT space FROM data_use UNION SELECT space FROM data_start")) {
      if (spaces.has(space)) continue;
      this.desk.forgetSpace(space);
      for (const table of ["data_use", "data_start"]) db.run(`DELETE FROM ${table} WHERE space = ?`, space);
      this.uses = this.begun = null;
    }
    const there = new Set(devices.active().map((d) => d.deviceId));
    for (const { device } of db.all<{ device: string }>("SELECT device FROM data_device UNION SELECT device FROM data_want UNION SELECT device FROM data_use UNION SELECT device FROM data_start UNION SELECT \"by\" FROM data_start")) if (!there.has(device)) this.forgetDevice(device);
  }

  /** A transaction of the router failed: what is in memory of the tables may be ahead of them. */
  undone(): void {
    this.uses = this.begun = null;
    this.facts = null;
    this.desk.undone();
  }

  /** The entries of an answer, each with `data` where the file is a big one by now, and with `wasData` where it was one (§4.5). */
  marks<E extends Entry>(ns: string, entries: E[]): E[] {
    if (!ns.startsWith("spc_")) return entries;
    if (!this.app.bigFilesOn) {
      return entries.map((e) => {
        const dataOn = e.kind === "file" ? this.desk.records.onlyNewerOn(ns, e.path, (d) => this.isBefore(d)) : null;
        return dataOn === null ? e : { ...e, data: true, dataOn };
      });
    }
    const big = this.desk.marked(ns, entries.filter((e) => e.kind === "file").map((e) => e.path));
    return entries.map((e) => (e.kind === "file" && big.has(e.path) ? { ...e, data: true } : this.after(ns, e.path, e.version, e)));
  }

  /** The name of a machine whose program is still one with big files, or that was removed: what it has does not come by itself. null: any other. */
  private isBefore(id: DeviceId): string | null {
    const d = this.app.devices.get(id);
    return d !== null && (d.revokedAt !== null || knowsData(d)) ? d.name : null;
  }

  /** The change `to` of a path with this version: with `wasData` when a big file ended there with it or before it (§4.5). */
  after<T extends object>(ns: string, path: string, version: number, to: T): T {
    const end = this.app.bigFilesOn && ns.startsWith("spc_") ? this.desk.ended(ns, path) : null;
    return end === null || version < end.entry ? to : { ...to, wasData: end.version };
  }

  // -- when it plans ---------------------------------------------------------------------------------------------

  /** At the end of an entry: the plan that is due, unless there was one just now. */
  settle(late = false): void {
    const plan = this.due;
    if (plan === null || (!late && !this.next && now() - this.plannedAt < DEFAULTS.dataPlanEveryMs)) return;
    this.due = null;
    this.next = false;
    if (this.timer !== null) clearTimeout(this.timer);
    this.timer = null;
    this.plannedAt = now();
    this.facts = null;
    try {
      plan();
    } catch (err) {
      console.error("the big files were not planned", err);
    }
  }

  nextDeadline(): number | null {
    return this.wakeTime;
  }

  /** At each alarm. An object that just woke up cannot know what the alarm was set for. */
  tick(at: number): void {
    if (this.plannedAt === 0 ? !this.app.devices.active().some((d) => this.knows(d)) : this.wakeTime === null || at < this.wakeTime) return;
    this.wakeTime = null;
    this.plannedAt = at;
    this.facts = null;
    this.desk.tick();
  }
}
