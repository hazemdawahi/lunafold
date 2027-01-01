// The values of the owner's computers (values.md §10; D-890 to D-894, D-897): whose yes stands, which computer may take
// copies now, the hour at a new place, what each one has, and what the page counts. Names and bytes stay in values.ts: in
// here are ids, places and numbers. With a list of machines (§12.1) that list says which computer may take copies: no yes, no
// hour, and what it has stays as it is here.
import { DEFAULTS, parseJoin, type DeviceId, type JoinClaim, type JoinYes } from "../../../contracts/ts/src/index.ts";
import {
  parseValuesYes,
  type ComputerWait,
  type ComputerYes,
  type MyValuesCopy,
  type MyValuesResponse,
  type ValuesComputer,
  type ValuesFile,
  type ValuesFileRef,
  type ValuesHere,
  type ValuesLeft,
  type ValuesWaitWhy,
} from "../../../contracts/ts/src/values.ts";
import { DAY_MS } from "../lib/clock.ts";
import { newId } from "../lib/ids.ts";
import { isRecord } from "../lib/json.ts";
import type { App } from "./app.ts";
import type { StoredDevice } from "./devices.ts";
import { bodyOf, forbid, int, invalid, notFound, reply, route, str, type Req, type Route } from "./http.ts";
import { beforeTheList, brings, missing, namesOf, namesIn, placeOn, sealsNow, tellValuesChanged, type Has } from "./values.ts";

/** Where the yes of a computer stands in `value_yes`, whose other scopes are JSON. */
const scopeOf = (deviceId: string): string => `computer:${deviceId}`;
/** The reasons in the order of values.md §10.6: a project has the first that fits one of its files. */
const WHYS: ValuesWaitWhy[] = ["gone", "old", "off", "coming", "later", "left"];
const HOUR = DEFAULTS.valuesNewPlaceWaitMs;
const FILE = "space = ? AND root = ? AND name = ?";

interface Lack {
  from: string[];
  why?: "later" | "left";
}

const isComputer = (d: StoredDevice): boolean => d.kind === "laptop";
const projectKey = (f: ValuesFileRef): string => JSON.stringify([f.spaceId, f.root]);

/** The one key that a yes for a computer names: the statement of its join, or one for this computer and every project. */
function keyOf(statement: string): string | undefined {
  return parseJoin(statement)?.sealKey ?? parseValuesYes(statement)?.keys[0]?.sealKey;
}

export class ValuesComputers {
  constructor(private readonly app: App) {}

  private get db() {
    return this.app.db;
  }

  list(): StoredDevice[] {
    return this.app.devices.active().filter(isComputer);
  }

  find(deviceId: string): StoredDevice | undefined {
    return this.list().find((d) => d.deviceId === deviceId);
  }

  // -- the yes (§10.2) ----------------------------------------------------------------------------

  /** The yes that names the computer's present key. */
  yesOf(d: StoredDevice): ComputerYes | null {
    if (this.app.lists.newest() !== null) return null;
    const row = this.db.one<{ data: string }>("SELECT data FROM value_yes WHERE scope = ?", scopeOf(d.deviceId));
    if (row === null || d.sealKey === undefined) return null;
    const yes = JSON.parse(row.data) as ComputerYes;
    return keyOf(yes.statement) === d.sealKey ? yes : null;
  }

  /**
   * Whether a copy for this computer is kept: it has a yes, and is not `apart`, which nobody knows before its first
   * `hello`. It may still have to wait.
   */
  wants(d: StoredDevice): boolean {
    const list = this.app.lists.newest();
    if (list !== null) return list.machines.some((m) => m.id === d.deviceId && m.values.all === true);
    return d.lastSeenAt !== null && d.valuesApart === undefined && this.yesOf(d) !== null;
  }

  /** Whether it may fetch now. */
  takes(d: StoredDevice, at: number): boolean {
    return this.wants(d) && !this.held(d, at);
  }

  /** The key of the request and the yes that named it, in the transaction that made the device (auth.md §4.7). */
  joined(d: StoredDevice, sealKey: string | undefined, yes: JoinYes & { claim: JoinClaim }, network: string | undefined, at: number): void {
    if (network !== undefined) d.network = network;
    const named = sealKey !== undefined && keyOf(yes.statement) === sealKey && !this.app.devices.active().some((o) => o.sealKey === sealKey);
    if (named) d.sealKey = sealKey;
    this.app.devices.save(d);
    if (named) this.keepYes(d, { yesId: newId("yes_", at), ...yes }, at);
  }

  keepYes(d: StoredDevice, yes: ComputerYes, at: number): void {
    this.db.run(
      "INSERT INTO value_yes (scope, id, device, data) VALUES (?, ?, ?, ?) ON CONFLICT (scope) DO UPDATE SET id = excluded.id, data = excluded.data",
      scopeOf(d.deviceId),
      yes.yesId,
      d.deviceId,
      JSON.stringify(yes),
    );
    this.db.run("DELETE FROM value_refused WHERE device = ?", d.deviceId);
    // An hour that runs goes on: a page can give a yes, and no page ends the hour. The first computer never waits.
    if (d.primary || this.held(d, at) || d.network === undefined || this.known(d, d.network, at)) return;
    d.valuesHeldUntil = at + HOUR;
    this.app.devices.save(d);
  }

  /** The owner's Stop; the computer, or null when no computer has this yes. What it has not fetched goes. */
  stop(yesId: string): string | null {
    const row = this.db.one<{ device: string }>("SELECT device FROM value_yes WHERE id = ? AND scope LIKE 'computer:%'", yesId);
    if (row === null) return null;
    this.end(row.device);
    this.db.run("DELETE FROM value_place WHERE device = ?", row.device);
    this.empty(row.device);
    return row.device;
  }

  /** What waits for the computer goes, and the versions go on. */
  private empty(deviceId: string): void {
    this.db.run("UPDATE value_copy SET seal_key = NULL, sealed = NULL WHERE device = ? AND sealed IS NOT NULL", deviceId);
  }

  /** The yes of a computer ends: it has another key, or the owner says so. The next one starts a whole hour (§10.3). */
  end(deviceId: string): void {
    this.db.run("DELETE FROM value_yes WHERE scope = ?", scopeOf(deviceId));
    this.db.run("DELETE FROM value_refused WHERE device = ?", deviceId);
    const d = this.app.devices.get(deviceId);
    if (d?.valuesHeldUntil === undefined) return;
    delete d.valuesHeldUntil;
    this.app.devices.save(d);
  }

  /** Those that this passkey signed. A recovery (null) ends all of them, and no place counts any more. */
  dropYeses(passkeyId: string | null): void {
    for (const { device, data } of this.db.all<{ device: string; data: string }>("SELECT device, data FROM value_yes WHERE scope LIKE 'computer:%'")) {
      const { statement } = JSON.parse(data) as ComputerYes;
      if (passkeyId === null || (parseJoin(statement) ?? parseValuesYes(statement))?.passkeyId === passkeyId) this.end(device);
    }
    if (passkeyId === null) this.db.run("DELETE FROM value_place");
  }

  /** `POST /v1/values/refused`: `by` cannot check the yes that stands. */
  refused(d: StoredDevice, by: string): void {
    if (this.yesOf(d) !== null) this.db.run("INSERT INTO value_refused (device, by) VALUES (?, ?) ON CONFLICT (device, by) DO NOTHING", d.deviceId, by);
  }

  removed(deviceId: string): void {
    this.end(deviceId);
    this.db.run("DELETE FROM value_refused WHERE by = ?", deviceId);
    this.db.run("DELETE FROM value_on WHERE device = ?", deviceId);
    this.db.run("DELETE FROM value_place WHERE device = ?", deviceId);
    // A file that stayed on it is nobody's now. The names that it sent stay: the owner sees whose values are gone.
    this.db.run("DELETE FROM value_file WHERE writer = ? AND stays IS NOT NULL", deviceId);
  }

  /**
   * After a recovery another computer has this id (auth.md §6), and nothing of what the first one had. The names of a file
   * that a third one has are that one's now, so that it is sealed for the new computer too.
   */
  startsOver(deviceId: string): void {
    this.removed(deviceId);
    this.db.run("DELETE FROM value_copy WHERE device = ?", deviceId);
    for (const f of this.db.all<{ space: string; root: string; name: string; device: string }>(
      "SELECT o.space, o.root, o.name, min(o.device) AS device FROM value_on o JOIN value_file f ON f.space = o.space AND f.root = o.root AND f.name = o.name WHERE f.writer = ? AND o.ended = 0 AND o.names IS NOT NULL GROUP BY o.space, o.root, o.name",
      deviceId,
    )) {
      this.db.run(`UPDATE value_file SET writer = ? WHERE ${FILE}`, f.device, f.space, f.root, f.name);
    }
  }

  /** Whether what came under its id at `at` was sent by the computer that had the id before a recovery. */
  ownsNo(d: StoredDevice, at: number): boolean {
    return at < (d.valuesSince ?? 0);
  }

  // -- the hour (§10.3) ---------------------------------------------------------------------------

  private held(d: StoredDevice, at: number): boolean {
    return d.valuesHeldUntil !== undefined && at < d.valuesHeldUntil && this.app.lists.newest() === null;
  }

  /** Whether its places count, and its word: it made the deployment, or it has a yes, is in for an hour and waits for nothing. */
  private counts(d: StoredDevice, at: number): boolean {
    return d.primary || (at - d.createdAt >= HOUR && !this.held(d, at) && this.yesOf(d) !== null);
  }

  /** Whether another one was at this place: noted, or in its last hello, which one that stays connected says only once. */
  private known(d: StoredDevice, network: string, at: number): boolean {
    const since = at - DEFAULTS.ownerPlacesDays * DAY_MS;
    if (this.db.one("SELECT 1 FROM value_place WHERE place = ? AND device <> ? AND at > ?", network, d.deviceId, since) !== null) return true;
    return this.list().some((o) => o.deviceId !== d.deviceId && o.network === network && (o.lastSeenAt ?? 0) > since && this.counts(o, at));
  }

  /** Its `hello`, before the device is saved. */
  hello(d: StoredDevice, network: string | undefined, apart: unknown, at: number): void {
    if (apart === "managed" || apart === "shared") {
      if (d.valuesApart === undefined) this.empty(d.deviceId);
      d.valuesApart = apart;
    } else delete d.valuesApart;
    if (network === undefined) delete d.network;
    else d.network = network;
    if (network === undefined || !this.counts(d, at)) return;
    if (this.db.one("SELECT 1 FROM value_place WHERE device = ? AND place = ? AND at > ?", d.deviceId, network, at - DEFAULTS.ownerPlaceNoteMs) !== null) return;
    this.db.run("INSERT INTO value_place (device, place, at) VALUES (?, ?, ?) ON CONFLICT (device, place) DO UPDATE SET at = excluded.at", d.deviceId, network, at);
    this.db.run("DELETE FROM value_place WHERE at <= ?", at - DEFAULTS.ownerPlacesDays * DAY_MS);
    this.db.run(
      "DELETE FROM value_place WHERE device = ? AND place NOT IN (SELECT place FROM value_place WHERE device = ? ORDER BY at DESC, place LIMIT ?)",
      ...[d.deviceId, d.deviceId, DEFAULTS.ownerPlacesMax],
    );
  }

  /** `POST /v1/values/hold/end`: another computer that counts says that this one is the owner's. */
  endHour(d: StoredDevice, by: StoredDevice, at: number): void {
    if (by.deviceId === d.deviceId || !this.counts(by, at)) forbid("another of the owner's computers, with a yes and in for an hour, ends this wait (values.md §10.3)");
    this.release(d);
  }

  private release(d: StoredDevice): void {
    if (d.valuesHeldUntil === undefined) return;
    delete d.valuesHeldUntil;
    this.app.devices.save(d);
    tellValuesChanged(this.app, (o) => o === d);
  }

  tick(at: number): void {
    for (const d of this.list()) if (!this.held(d, at)) this.release(d);
  }

  nextDeadline(): number | null {
    const next = Math.min(...this.list().map((d) => d.valuesHeldUntil ?? Infinity));
    return Number.isFinite(next) ? next : null;
  }

  // -- what a computer takes and has (§10.5) ------------------------------------------------------

  mine(d: StoredDevice, at: number): MyValuesResponse {
    const files = this.takes(d, at)
      ? this.db.all<{ spaceId: string; root: string; name: string; version: number }>("SELECT space AS spaceId, root, name, version FROM value_copy WHERE device = ? AND seal_key = ?", d.deviceId, d.sealKey!)
      : [];
    return { files, ended: this.ended(d), yeses: [], asks: [], waiting: [] };
  }

  /** One that may take nothing hears it too: what it has there is not of the project that is there now. */
  ended(d: StoredDevice): ValuesFileRef[] {
    return this.db.all<ValuesFileRef>("SELECT space AS spaceId, root, name FROM value_on WHERE device = ? AND ended = 1", d.deviceId);
  }

  copy(d: StoredDevice, f: ValuesFileRef, at: number): MyValuesCopy | null {
    if (!this.takes(d, at)) return null;
    return this.db.one<{ version: number; sealed: string }>(`SELECT version, sealed FROM value_copy WHERE device = ? AND ${FILE} AND seal_key = ?`, ...[d.deviceId, f.spaceId, f.root, f.name, d.sealKey!]);
  }

  /** The place of `ended` is the one of another project now, and this computer knows that. */
  dropEnded(d: StoredDevice, ended: readonly ValuesFileRef[]): void {
    for (const f of ended) this.db.run(`DELETE FROM value_on WHERE device = ? AND ${FILE} AND ended = 1`, d.deviceId, f.spaceId, f.root, f.name);
  }

  /**
   * These files are on its disk. One that the hub does not know, for example since it was forgotten, says nothing. True:
   * other computers can still send something for one of them.
   */
  have(d: StoredDevice, files: readonly ValuesHere[], at: number): boolean {
    const { values } = this.app;
    let wants = false;
    for (const { version, names, edited, ...f } of files) {
      const place = [f.spaceId, f.root, f.name];
      const known = this.db.one<{ writer: string; at: number; stays: ValuesLeft | null }>(`SELECT writer, at, stays FROM value_file WHERE ${FILE}`, ...place);
      const copy = this.db.one<{ version: number; at: number; edited: number | null; waits: number }>(`SELECT version, at, edited, sealed IS NOT NULL AS waits FROM value_copy WHERE device = ? AND ${FILE}`, d.deviceId, ...place);
      const took = version !== undefined && copy?.version === version;
      // A newer copy came since: the computer takes that one too, and says it then.
      if (known === null || (version !== undefined && !took && copy?.waits === 1)) continue;
      if (took && copy.waits === 1) this.db.run(`UPDATE value_copy SET seal_key = NULL, sealed = NULL WHERE device = ? AND ${FILE}`, d.deviceId, ...place);
      const writer = this.find(known.writer);
      // Nobody else is known to have it: from now on it is this one's, which then seals it for that one too.
      const nobodys = writer !== undefined && this.ownsNo(writer, known.at);
      if (nobodys) this.db.run(`UPDATE value_file SET writer = ? WHERE ${FILE}`, d.deviceId, ...place);
      values.says(place, d.deviceId, at, { names: names ?? null, own: Math.min(edited ?? at, at), compared: took ? (copy.edited ?? copy.at) : null, left: version !== undefined && names === undefined });
      const on = values.onFile(place);
      const lack = this.lack(d, { by: nobodys ? d.deviceId : known.writer, ...(known.stays === null ? {} : { left: known.stays }) }, on);
      wants ||= (lack !== null && lack.why === undefined) || on.find((o) => o.device === d.deviceId)?.edited === null;
    }
    return wants;
  }

  // -- what the owner sees (§10.6) ----------------------------------------------------------------

  /**
   * What a computer lacks of a file; null: nothing. `from` are the computers that can send it. With `why` no copy brings it,
   * and they are those that have it.
   */
  private lack(d: StoredDevice, f: { by: string; left?: ValuesLeft }, on: readonly Has[]): Lack | null {
    const mine = on.find((o) => o.device === d.deviceId);
    if (f.left !== undefined) return mine === undefined ? { from: [f.by], why: "left" } : null;
    const others = on.filter((o) => o !== mine && o.names !== null);
    const ids = (of: readonly Has[]) => of.map((o) => o.device);
    if (mine === undefined) return { from: ids(others) };
    const names = missing(mine, namesOf(on, f.by));
    const having = others.filter((o) => o.names!.some((n) => names.includes(n)));
    // Its own file, which it compared with none yet, counts when it has every name.
    const from = mine.edited === null ? having : others.filter((o) => brings(mine, having.includes(o), o.own));
    if (from.length > 0) return { from: ids(from) };
    return names.length === 0 ? null : { from: ids(having), why: "later" };
  }

  view(all: readonly ValuesFile[], said: Map<string, Has[]>, at: number): ValuesComputer[] {
    const computers = this.list().filter((d) => d.lastSeenAt !== null);
    const on = new Set(computers.filter((d) => sealsNow(this.app, d.deviceId)));
    const projects = [...Map.groupBy(all.filter((f) => f.names.length > 0 || f.left !== undefined), projectKey).values()];
    const refusedBy = Map.groupBy(this.db.all<{ device: string; by: string }>("SELECT device, by FROM value_refused"), (r) => r.device);
    const old = this.app.lists.newest() === null;
    const ownerKey = old ? this.app.ownerKeys.first() : null;

    return computers.map((d) => {
      const copied = (f: ValuesFile) => f.copies.some((c) => c.to === d.deviceId && c.sealKey === d.sealKey);
      const openable = (f: ValuesFile) =>
        ownerKey !== null && f.copies.some((c) => c.to === ownerKey.passkeyId && c.sealKey === ownerKey.sealKey) && !f.on?.some((o) => o.deviceId === d.deviceId);
      const wait = (f: ValuesFile, { from, why }: Lack): { why: ValuesWaitWhy; by: string } => {
        // Of these the one with the latest edit; another one when that is none of them.
        const by = (of: string[]) => (of.includes(f.by) ? f.by : (of[0] ?? f.by));
        if (why !== undefined) return { why, by: by(from) };
        const holders = computers.filter((o) => from.includes(o.deviceId));
        const able = holders.filter((o) => o.capabilities.includes("values"));
        const now = able.filter((o) => on.has(o));
        const ids = (of: StoredDevice[]) => of.map((o) => o.deviceId);
        if (copied(f) || now.length > 0) return { why: "coming", by: by(ids(now)) };
        if (holders.length === 0) return { why: "gone", by: f.by };
        return able.length === 0 ? { why: "old", by: by(ids(holders)) } : { why: "off", by: by(ids(able)) };
      };

      const waits = new Map<string, ComputerWait>();
      let here = 0;
      let opens = 0;
      for (const files of projects) {
        const lacks = files.flatMap((f) => {
          const lack = this.lack(d, f, said.get(placeOn(f)) ?? []);
          return lack === null ? [] : [{ f, lack }];
        });
        if (lacks.length === 0) {
          here += 1;
          continue;
        }
        const { why, by } = lacks.map(({ f, lack }) => wait(f, lack)).reduce((a, b) => (WHYS.indexOf(b.why) < WHYS.indexOf(a.why) ? b : a));
        const gone = this.app.devices.get(by);
        const w = waits.get(`${why} ${by}`) ?? { why, by: by as DeviceId, ...(gone === null || gone.revokedAt === null ? {} : { name: gone.name }), projects: 0 };
        waits.set(`${why} ${by}`, { ...w, projects: w.projects + 1 });
        const sent = lacks.filter(({ lack }) => lack.why === undefined).map(({ f }) => f);
        if (sent.every((f) => copied(f) || openable(f)) && !sent.every(copied)) opens += 1;
      }

      const yes = this.yesOf(d);
      const refused = yes === null ? [] : (refusedBy.get(d.deviceId) ?? []).map((r) => r.by as DeviceId);
      return {
        deviceId: d.deviceId as DeviceId,
        sealKey: d.sealKey ?? null,
        ...(yes === null ? {} : { yes }),
        ...(yes === null || !this.held(d, at) ? {} : { heldUntil: d.valuesHeldUntil! }),
        ...(d.valuesApart === undefined || !old ? {} : { apart: d.valuesApart }),
        ...(refused.length === 0 ? {} : { refusedBy: refused }),
        projects: projects.length,
        here,
        waits: [...waits.values()],
        ...(opens === 0 || !this.takes(d, at) ? {} : { openable: opens }),
      };
    });
  }
}

// -- routes (values.md §4.3) ----------------------------------------------------------------------

/** The computer that asks. */
const asker = (req: Req): StoredDevice => req.app.computers.find(req.principal!.id)!;

function have(req: Req) {
  const { app, at } = req;
  const b = bodyOf(req);
  const refs = (field: string): ValuesHere[] => {
    const list = b[field] ?? [];
    if (!Array.isArray(list) || list.length > DEFAULTS.valueHaveFilesMax) throw invalid(field, "count");
    return list.map((f: unknown): ValuesHere => {
      if (!isRecord(f)) throw invalid(field, "type");
      return {
        ...{ spaceId: str(f, "spaceId"), root: str(f, "root", { min: 0 }), name: str(f, "name") },
        ...(f["version"] === undefined ? {} : { version: int(f, "version", { min: 1 }) }),
        ...(f["names"] === undefined ? {} : { names: namesIn(f["names"], field) }),
        ...(f["edited"] === undefined ? {} : { edited: int(f, "edited", { min: 0 }) }),
      };
    });
  };
  const [files, ended] = [refs("files"), refs("ended")];
  if (files.length + ended.length === 0) throw invalid("files", "count");
  const wants = app.run(() => {
    app.computers.dropEnded(asker(req), ended);
    return app.computers.have(asker(req), files, at);
  });
  if (wants) tellValuesChanged(app, (d) => d.kind === "laptop" && d.deviceId !== req.principal!.id);
  return reply(204);
}

function refused(req: Req) {
  const { app } = req;
  const b = bodyOf(req);
  const d = app.computers.find(str(b, "deviceId"));
  if (d === undefined || d.sealKey !== str(b, "sealKey")) notFound("no computer with this key");
  app.run(() => app.computers.refused(d, req.principal!.id));
  return reply(204);
}

function endHour(req: Req) {
  const { app, at } = req;
  const d = app.computers.find(str(bodyOf(req), "deviceId")) ?? notFound("no such computer");
  app.run(() => app.computers.endHour(d, asker(req), at));
  return reply(204);
}

export function computerValuesRoutes(): Route[] {
  return [
    route("POST", "/v1/values/mine/have", ["laptop"], have),
    route("POST", "/v1/values/refused", ["laptop"], beforeTheList(refused)),
    route("POST", "/v1/values/hold/end", ["laptop"], beforeTheList(endHour)),
  ];
}
