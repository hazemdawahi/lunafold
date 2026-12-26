// Big files in the router (contracts/data-moves.md): what their records need of the rest of it (DataHost), and what the rest
// calls. No path is logged here.
import { DEFAULTS, type DeviceId, type Entry, type SpaceId, type TimestampMs } from "../../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../../contracts/ts/src/files-service.ts";
import { now } from "../../lib/clock.ts";
import type { App } from "../app.ts";
import type { DataDevice, DataHost, DataProjectUse } from "../data-seams.ts";
import type { StoredDevice } from "../devices.ts";
import { deletesIn } from "../files/guards.ts";
import type { Placed } from "../sessions/model.ts";
import { Desk, onDataMessage } from "./messages.ts";
import { migrateData } from "./tables.ts";

/** The device has big files (stream.md §5). */
export const knowsData = (d: Pick<StoredDevice, "capabilities">): boolean => d.capabilities.includes("data");

/** A server that the owner picked for a project: the id of the project, "" for none, and where it was then. */
interface Use {
  spaceId: SpaceId;
  projectId: string;
  root: string;
  device: DeviceId;
}

export class Data {
  readonly desk: Desk;
  /** What each plan and each change asks for many times, until something changes or this turn of the router ends. */
  private facts: { devices?: DataDevice[]; projects: Map<SpaceId, DataProjectUse[]> } | null = null;
  private uses: Use[] | null = null;
  /** The plan that is due, and the timer that brings it when no entry does before. */
  private due: (() => void) | null = null;
  private timer: number | null = null;
  /** A transfer ended since the last plan: that one waits for no second. */
  private next = false;
  /** The last plan; 0: none since this object woke up, so it does not know what the alarm was set for. */
  private plannedAt = 0;
  private wakeTime: TimestampMs | null = null;

  constructor(private readonly app: App) {
    this.desk = new Desk(this.host(), { losses: () => app.settings() });
  }

  init(): void {
    migrateData(this.app.db);
  }

  private host(): DataHost {
    const { app } = this;
    const device = (id: DeviceId): StoredDevice | null => {
      const d = app.devices.get(id);
      return d !== null && d.revokedAt === null && knowsData(d) ? d : null;
    };
    return {
      db: app.db,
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
      ordinaryFiles: (spaceId) => app.files.nsRow(spaceId)?.tracked_files ?? 0,
      ordinaryDeletes: (spaceId, id, since) => ({ count: deletesIn(app.guards.window(spaceId, `device:${id}`, since)), held: app.guards.waiting(spaceId, id, since) }),
      entryVersion: (spaceId, path) => {
        const e = app.files.tree.get(spaceId, path);
        return e?.kind === "file" ? e.version : null;
      },
      checkReserve: () => app.quota.checkReserve(now(), DEFAULTS.doRowsReservePercent),
      ask: (id, msg, ms) => (device(id) === null ? Promise.reject(new FilesError("unavailable", "the device does not answer")) : app.ask.ask(id, msg, ms, true)),
      tell: (id, msg) => device(id) !== null && app.hub.toDevice(id, msg),
      viewChanged: (spaceId) => {
        const topic = `files:${spaceId}`;
        if (!app.hub.hasViewers(topic)) return false;
        app.hub.toViewers(topic, { type: "data.view_changed", spaceId });
        return true;
      },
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
        capable: knowsData(d),
        // A server has every workspace, a computer those that it linked.
        spaces: laptop ? all.filter((id) => d.paths?.spaces?.[id] !== undefined) : all,
      };
    });
  }

  private projects(spaceId: SpaceId): DataProjectUse[] {
    const { app } = this;
    const at = now();
    const uses = this.used().filter((u) => u.spaceId === spaceId);
    if (uses.length === 0) return app.projects.roots(spaceId, at).map((root) => ({ spaceId, root, on: [] }));
    const running = new Set<string>();
    for (const s of app.sessions.store.list()) if (s.spaceId === spaceId && s.lease !== null) running.add(`${s.lease.holderDeviceId} ${app.projects.folderOf(s, at).root}`);
    const on = new Map(app.projects.roots(spaceId, at).map((root) => [root, new Set<DeviceId>()]));
    for (const u of uses) {
      const root = (u.projectId === "" ? null : app.projects.rootOf(spaceId, u.projectId, at)) ?? u.root;
      on.set(root, (on.get(root) ?? new Set()).add(u.device));
    }
    return [...on].map(([root, devices]) => ({ spaceId, root, on: [...devices].map((deviceId) => ({ deviceId, running: running.has(`${deviceId} ${root}`) })) }));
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
    if (this.app.devices.active().some(knowsData)) this.desk.changed();
  }

  /** The owner started a session on a device, or moved it there. Nobody else calls this: a session of its own gives a server nothing. */
  sessionOn(s: Placed, d: StoredDevice, at: TimestampMs): void {
    this.use(s, d, at);
    this.changed();
  }

  /**
   * A server has the big files of a project from now on (§5.1): only the owner's act does this. One that never connected has
   * not said yet whether it knows them.
   */
  private use(s: Placed, d: StoredDevice, at: TimestampMs): void {
    if (d.kind !== "machine" || (d.instanceId !== null && !knowsData(d))) return;
    const { projectId, root } = this.app.projects.folderOf(s, at);
    const { spaceId } = s;
    const { deviceId } = d;
    if (this.used().some((u) => u.device === deviceId && u.spaceId === spaceId && u.projectId === projectId && u.root === root)) return;
    this.app.db.run("INSERT INTO data_use (space, project, root, device) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING", spaceId, projectId, root, deviceId);
    this.uses = null;
    this.facts = null;
  }

  forgetDevice(deviceId: DeviceId): void {
    this.app.db.run("DELETE FROM data_use WHERE device = ?", deviceId);
    this.uses = null;
    this.facts = null;
    this.desk.forgetDevice(deviceId);
  }

  /** What is left of a workspace or a device that is no more (maintenance.ts). */
  prune(): void {
    const { db, files, devices } = this.app;
    const spaces = new Set(files.spaces().map((s) => s.spaceId));
    for (const { space } of db.all<{ space: string }>("SELECT space FROM data_page UNION SELECT space FROM data_log UNION SELECT space FROM data_want UNION SELECT space FROM data_use")) {
      if (spaces.has(space)) continue;
      this.desk.forgetSpace(space);
      db.run("DELETE FROM data_use WHERE space = ?", space);
      this.uses = null;
    }
    const there = new Set(devices.active().map((d) => d.deviceId));
    for (const { device } of db.all<{ device: string }>("SELECT device FROM data_device UNION SELECT device FROM data_want UNION SELECT device FROM data_use")) if (!there.has(device)) this.forgetDevice(device);
  }

  /** A transaction of the router failed: what is in memory of the tables may be ahead of them. */
  undone(): void {
    this.uses = null;
    this.facts = null;
    this.desk.undone();
  }

  /** The entries of an answer, each with `data` where the file is a big one by now (§4.5). */
  marks<E extends Entry>(ns: string, entries: E[]): E[] {
    if (!ns.startsWith("spc_")) return entries;
    const big = this.desk.marked(ns, entries.filter((e) => e.kind === "file").map((e) => e.path));
    return big.size === 0 ? entries : entries.map((e) => (e.kind === "file" && big.has(e.path) ? { ...e, data: true } : e));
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
    if (this.plannedAt === 0 ? !this.app.devices.active().some(knowsData) : this.wakeTime === null || at < this.wakeTime) return;
    this.wakeTime = null;
    this.plannedAt = at;
    this.facts = null;
    this.desk.tick();
  }
}
