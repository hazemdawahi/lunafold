// Forwarded ports (stream.md §7.8, §12.1; files-api.md §13.1): the records, the state of each, which is worked out and
// never stored, the list each device gets, and the routes.
import { DEFAULTS, type Forward, type ForwardState, type ListeningPort, type PortsStatus } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { newId } from "../lib/ids.ts";
import type { App } from "./app.ts";
import type { StoredDevice } from "./devices.ts";
import { bodyOf, forbid, int, isDevice, notFound, optStr, reply, requireStepUp, route, type Req, type Route } from "./http.ts";
import { PORT_MAX } from "./reports.ts";

/** `heard`: when the laptop's connection was opened that said `forward.listening`; it counts for that connection only. */
type StoredForward = Omit<Forward, "state"> & { heard: number | null };

/** What a device says in `hello.capabilities` when it takes part. */
const CAPABILITY = { laptop: "forwards", machine: "ports" } as const;
const takesPart = (d: StoredDevice): boolean => d.capabilities.includes(CAPABILITY[d.kind]);

/** What listens on a machine by its last report, null when it does not say. */
const portsOf = (d: StoredDevice): ListeningPort[] | null => (takesPart(d) ? (d.report?.ports ?? null) : null);

export class Forwards {
  private cache: Map<string, StoredForward> | null = null;
  /** What each device's present connection got last, and what the pages were shown. After a hibernation both go out again. */
  private sent = new Map<string, string>();
  private shown = "[[],null]";

  constructor(private readonly app: App) {}

  private load(): Map<string, StoredForward> {
    this.cache ??= new Map(
      this.app.db.all<{ data: string }>("SELECT data FROM forward ORDER BY id").map((r) => {
        const f = JSON.parse(r.data) as StoredForward;
        return [f.forwardId, f];
      }),
    );
    return this.cache;
  }

  private save(f: StoredForward): void {
    this.app.db.run("INSERT INTO forward (id, data) VALUES (?, ?) ON CONFLICT (id) DO UPDATE SET data = excluded.data", f.forwardId, JSON.stringify(f));
    this.load().set(f.forwardId, f);
  }

  /** What a laptop's connection said. On a day whose free rows are used up only the memory has it (D-504). */
  private hear(f: StoredForward): void {
    this.app.db.note(() => this.save(f));
    this.load().set(f.forwardId, f);
  }

  /** Forgets the cache (after a rolled-back transaction). */
  reset(): void {
    this.cache = null;
  }

  get(forwardId: string): StoredForward | null {
    return this.load().get(forwardId) ?? null;
  }

  /** Whether two devices have a forward between them, and so may have a tunnel. */
  shares(a: string, b: string): boolean {
    return [...this.load().values()].some((f) => (f.deviceId === a && f.machineId === b) || (f.deviceId === b && f.machineId === a));
  }

  // -- states (stream.md §12.1) -----------------------------------------------------------------------

  /**
   * When the router noticed that a restart of its own had ended the device's connection, which tells nobody; else null.
   * Forwards then keep the grace of a closed connection, or a laptop would close its ports until the machine's next
   * hello. For everything else such a device is gone at once.
   */
  private lostAt(d: StoredDevice, at: number): number | null {
    return d.closedAt !== null || d.instanceId === null || this.app.hub.connected(d.deviceId) ? null : (d.lostAt ?? at);
  }

  /** Online and awake; a server that stops or is off is gone with its connection (D-765). */
  private online(d: StoredDevice, at: number): boolean {
    const lost = this.lostAt(d, at);
    const there = lost === null ? this.app.sessions.there(d, at) : at - lost < DEFAULTS.wsCloseGraceMs;
    return there && (d.kind === "machine" || d.awake);
  }

  /** The end of that grace, which nothing else waits for. */
  nextDeadline(at: number): number | null {
    const ends = this.app.devices.active().map((d) => (d.lostAt ?? -Infinity) + DEFAULTS.wsCloseGraceMs).filter((end) => end > at);
    return ends.length === 0 ? null : Math.min(...ends);
  }

  private state(f: StoredForward, at: number): ForwardState {
    const laptop = this.app.devices.get(f.deviceId);
    const machine = this.app.devices.get(f.machineId);
    if (laptop === null || !takesPart(laptop) || !this.online(laptop, at)) return "waiting";
    if (machine === null || !this.online(machine, at) || !portsOf(machine)?.some((p) => p.port === f.port)) return "waiting";
    return f.heard !== null && f.heard === this.app.hub.connectedSince(f.deviceId) ? "open" : "opening";
  }

  private view(f: StoredForward, at: number): Forward {
    const { heard: _heard, ...forward } = f;
    return { ...forward, state: this.state(f, at) };
  }

  /** `GET /v1/ports`, and `ports` in the deployment's status. */
  status(at: number): PortsStatus {
    const machines = this.app.devices.active().filter((d) => d.kind === "machine");
    return {
      machines: machines.map((d) => {
        const online = this.online(d, at);
        return { deviceId: d.deviceId, name: d.name, online, ports: online ? portsOf(d) : null };
      }),
      forwards: [...this.load().values()].map((f) => this.view(f, at)),
      pausedUntil: this.app.day.pausedUntil(at),
    };
  }

  /** From App.flush: each device that takes part gets its list when that changed. True: the pages must hear of it too. */
  push(at: number): boolean {
    for (const d of this.app.devices.active()) {
      if (!takesPart(d) || d.lostAt !== undefined || this.lostAt(d, at) === null) continue;
      d.lostAt = at;
      this.app.db.note(() => this.app.devices.save(d));
    }
    const forwards = [...this.load().values()].map((f) => {
      const forward = this.view(f, at);
      // The laptop closes the port of a forward that waits, so what it said about it no longer counts.
      if (forward.state === "waiting" && f.heard !== null) this.hear({ ...f, heard: null });
      return forward;
    });
    const pausedUntil = this.app.day.pausedUntil(at);
    for (const d of this.app.devices.active()) {
      if (!takesPart(d)) continue;
      const msg = { type: "forwards.changed", forwards: forwards.filter((f) => f.deviceId === d.deviceId || f.machineId === d.deviceId), pausedUntil };
      const text = JSON.stringify(msg);
      if (this.sent.get(d.deviceId) !== text && this.app.hub.toDevice(d.deviceId, msg)) this.sent.set(d.deviceId, text);
    }
    const shown = JSON.stringify([forwards, pausedUntil]);
    const changed = shown !== this.shown;
    this.shown = shown;
    return changed;
  }

  /** After every `welcome` a device gets its list, changed or not. */
  welcomed(deviceId: string): void {
    this.sent.delete(deviceId);
  }

  // -- changes ----------------------------------------------------------------------------------------

  /** One forward per laptop, machine and port: the one that exists is returned as it is. */
  create(deviceId: string, machineId: string, port: number, at: number): { forward: Forward; created: boolean } {
    const all = [...this.load().values()];
    const found = all.find((f) => f.deviceId === deviceId && f.machineId === machineId && f.port === port);
    if (found !== undefined) return { forward: this.view(found, at), created: false };
    if (all.length >= DEFAULTS.forwardsMax) throw new FilesError("too_large", "too many forwarded ports; close one first", { limitName: "forwardsMax", limit: DEFAULTS.forwardsMax });
    const f: StoredForward = { forwardId: newId("fwd_", at), machineId, port, deviceId, localPort: null, createdAt: at, heard: null };
    this.save(f);
    return { forward: this.view(f, at), created: true };
  }

  /** `forward.listening` from the forward's laptop, on the connection that was opened at `openedAt`. */
  listening(deviceId: string, forwardId: string, localPort: number, openedAt: number): void {
    const f = this.get(forwardId);
    if (f?.deviceId !== deviceId) notFound("no such forward");
    this.hear({ ...f, localPort, heard: openedAt });
  }

  remove(f: StoredForward): void {
    this.app.db.run("DELETE FROM forward WHERE id = ?", f.forwardId);
    this.load().delete(f.forwardId);
    if (!this.shares(f.deviceId, f.machineId)) this.app.tunnels.closePair(f.deviceId, f.machineId);
  }

  /** auth.md §11: a revoked device takes its forwards along. */
  dropDevice(deviceId: string): void {
    for (const f of [...this.load().values()]) if (f.deviceId === deviceId || f.machineId === deviceId) this.remove(f);
  }

  /** auth.md §6: a recovery deletes them all. */
  clear(): void {
    this.app.db.run("DELETE FROM forward");
    this.cache = null;
  }
}

// -- routes (files-api.md §13.1) ------------------------------------------------------------------------

/** The laptop that listens: a laptop itself, from the web page the one it names, else the primary or the one seen last. */
function laptopFor(req: Req, id: string | undefined): StoredDevice {
  const { app, principal: p } = req;
  if (isDevice(p)) {
    if (id !== undefined && id !== p.id) forbid("a laptop opens ports for itself only");
    return app.devices.get(p.id)!;
  }
  const laptops = app.devices.active().filter((d) => d.kind === "laptop" && (id === undefined || d.deviceId === id));
  if (id !== undefined && laptops.length === 0) notFound("no such laptop");
  const present = laptops.filter((d) => app.deviceView(d).presence === "online").sort((a, b) => (b.lastSeenAt ?? 0) - (a.lastSeenAt ?? 0));
  const able = present.filter(takesPart); // a Windows PC does not (D-529)
  const laptop = able.find((d) => d.primary) ?? able[0] ?? present[0];
  if (laptop === undefined) throw new FilesError("laptop_not_present", "no laptop is there to open the port");
  return laptop;
}

function createForward(req: Req) {
  requireStepUp(req); // of a web page: programs of that laptop go to fixed ports by themselves (D-529)
  const { app, at } = req;
  const b = bodyOf(req);
  const port = int(b, "port", { min: 1, max: PORT_MAX });
  const laptop = laptopFor(req, optStr(b, "deviceId"));
  const machineId = optStr(b, "machineId");
  const machine = machineId === undefined ? app.devices.machine() : (app.devices.active().find((d) => d.kind === "machine" && d.deviceId === machineId) ?? notFound("no such machine"));
  if (machine === null) throw new FilesError("machine_not_configured", "no machine is set up");
  for (const d of [machine, laptop]) {
    if (takesPart(d)) continue;
    const why = d.os === "windows" ? "is a Windows PC, which opens no port of a server" : "runs a version that does not forward ports";
    throw new FilesError("not_supported", `${d.name} ${why}`, { capability: CAPABILITY[d.kind] });
  }
  const { forward, created } = app.forwards.create(laptop.deviceId, machine.deviceId, port, at);
  return reply(created ? 201 : 200, forward);
}

function deleteForward(req: Req) {
  const { app, principal: p } = req;
  const f = app.forwards.get(req.params["id"]!) ?? notFound("no such forward");
  if (isDevice(p) && p.id !== f.deviceId) forbid("a laptop closes its own forwards only");
  app.forwards.remove(f);
  return reply(204);
}

export function portRoutes(): Route[] {
  return [
    route("GET", "/v1/ports", ["web", "admin", "laptop", "machine"], (req) => reply(200, req.app.forwards.status(req.at))),
    route("POST", "/v1/forwards", ["laptop", "web"], createForward),
    route("DELETE", "/v1/forwards/{id}", ["web", "admin", "laptop"], deleteForward),
  ];
}
