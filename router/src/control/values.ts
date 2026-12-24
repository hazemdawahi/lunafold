// Environment values (values.md §3.2, §4, §5, §6.1; D-540 to D-543): the names in a project's environment files, the
// copies that a computer sealed for one machine, and the yes of the owner's passkey that hands them over. The router
// cannot read a value: it keeps bytes for a key that never leaves its machine, and only `mine/copy` answers them.
import { agentProfile } from "../../../contracts/ts/src/agent-profiles.ts";
import { DEFAULTS, type AgentKind, type TrustCardValues } from "../../../contracts/ts/src/index.ts";
import { FilesError, foldPath, validatePath } from "../../../contracts/ts/src/files-service.ts";
import {
  isValueName,
  isValuesFile,
  parseValuesYes,
  SEAL_KEY,
  valuesYesCovers,
  valuesYesText,
  type CopyResult,
  type MyValuesCopy,
  type MyValuesResponse,
  type PutValuesFileRequest,
  type SealedCopy,
  type ValuesAsk,
  type ValuesFileRef,
  type ValuesProject,
  type ValuesView,
  type ValuesWait,
  type ValuesYes,
  type ValuesYesStatement,
} from "../../../contracts/ts/src/values.ts";
import { now } from "../lib/clock.ts";
import { newId } from "../lib/ids.ts";
import { isRecord } from "../lib/json.ts";
import type { App } from "./app.ts";
import type { Db } from "./db.ts";
import type { StoredDevice } from "./devices.ts";
import type { LogItem } from "./files/log.ts";
import { moverOf, unseen, type Move } from "./files/projects.ts";
import { inSubtree } from "./files/tree.ts";
import { bodyOf, int, invalid, notFound, reply, route, str, type Req, type Route } from "./http.ts";
import { askForYes, dropYesCeremonies, verifyAssertion } from "./routes-auth.ts";
import { FolderTrustRecords, valuesDigest } from "./trust.ts";

/** Characters of `sealed` (values.md §2.1) for this many padded bytes: with the 65 byte key and the 16 byte tag. */
const sealedChars = (padded: number): number => Math.ceil(((65 + padded + 16) * 4) / 3);
/** From an empty file to one of `valueFileMaxBytes`, which its padding makes one step longer. The first byte is 0x04. */
const SEALED = new RegExp(`^B[A-P][A-Za-z0-9_-]{${sealedChars(DEFAULTS.sealPadBytes) - 2},${sealedChars(DEFAULTS.valueFileMaxBytes + DEFAULTS.sealPadBytes) - 2}}$`);

interface FileRow {
  space: string;
  root: string;
  name: string;
  names: string;
  writer: string;
  at: number;
  /** When the writer's file got its text (§4.4); null from a computer that does not say it. */
  edited: number | null;
}

interface CopyRow {
  device: string;
  space: string;
  root: string;
  name: string;
  version: number;
  /** The machine's present key; null, as `sealed`, when the bytes were for an earlier one or the project left (§3.2, §5.4). */
  seal_key: string | null;
  writer: string;
  at: number;
  edited: number | null;
  /**
   * 1 once the machine fetched the file, in any version; 2 when the owner took its yes back since, 3 when the project left
   * the place, which no yes changes (values.md §5.4).
   */
  given: number;
  sealed: string | null;
}

const refOf = (r: { space: string; root: string; name: string }): ValuesFileRef => ({ spaceId: r.space, root: r.root, name: r.name });
const placeOf = (r: { space: string; root: string; name: string }): string => JSON.stringify([r.space, r.root, r.name]);
const COPY = "device = ? AND space = ? AND root = ? AND name = ?";
/** The copies that a yes is about, with `scopeOf`; null is every machine or every project. */
const SCOPE = "device = coalesce(?, device) AND space = coalesce(?, space) AND root = coalesce(?, root)";
const scopeOf = (s: ValuesYesStatement): (string | null)[] => [s.deviceId, s.project?.spaceId ?? null, s.project?.root ?? null];

/** The present key of a machine that is not removed; undefined for any other device, and for one that sent none. */
type SealKeyOf = (deviceId: string) => string | undefined;

/** A project's files that have at least one name. */
interface Project extends ValuesProject {
  files: { name: string; names: string[]; writer: string }[];
}

export class Values {
  /** What the owner answered to a machine's question (values.md §5.6). */
  private readonly trust: FolderTrustRecords;

  constructor(private readonly db: Db) {
    this.trust = new FolderTrustRecords(db);
  }

  /** `GET /v1/values`: what is known of every file, never its bytes. */
  view(at: number): ValuesView {
    const copies = Map.groupBy(this.db.all<CopyRow>("SELECT device, space, root, name, version, seal_key, writer, at, edited FROM value_copy"), placeOf);
    const files = this.db.all<FileRow>("SELECT * FROM value_file").map((f) => ({
      ...refOf(f),
      names: JSON.parse(f.names) as string[],
      by: f.writer,
      at: f.at,
      copies: (copies.get(placeOf(f)) ?? []).map((c) => ({
        to: c.device,
        version: c.version,
        sealKey: c.seal_key,
        by: c.writer,
        at: c.at,
        ...(c.edited === null ? {} : { edited: c.edited }),
      })),
    }));
    return { files, yeses: this.yeses(), now: at };
  }

  /**
   * values.md §4.2, steps 2 to 4, inside the caller's transaction. `fresh` are the machines that have a new copy: a
   * repeated request answers `stored` again and changes nothing, not even the names.
   */
  put(r: PutValuesFileRequest, by: string, at: number, sealKeyOf: SealKeyOf): { results: CopyResult[]; fresh: string[] } {
    const place = [r.spaceId, r.root, r.name];
    const known = this.db.one<FileRow>("SELECT * FROM value_file WHERE space = ? AND root = ? AND name = ?", ...place);
    if (known === null && this.db.one<{ n: number }>("SELECT count(*) AS n FROM value_file")!.n >= DEFAULTS.valueFilesMax) {
      throw new FilesError("too_large", "too many environment files", { limitName: "valueFilesMax", limit: DEFAULTS.valueFilesMax });
    }
    const edited = r.edited === undefined ? null : Math.min(r.edited, at);
    const fresh: string[] = [];
    const results = r.copies.map((c): CopyResult => {
      const held = this.db.one<CopyRow>(`SELECT * FROM value_copy WHERE ${COPY}`, c.to, ...place);
      const version = held?.version ?? 0;
      if (sealKeyOf(c.to) !== c.sealKey) return { to: c.to, status: "no_key", version };
      if (c.version === version && c.sealed === held?.sealed) return { to: c.to, status: "stored", version };
      if (c.replaces !== version || c.version <= version) return { to: c.to, status: "stale", version };
      this.db.run(
        "INSERT INTO value_copy (device, space, root, name, version, seal_key, writer, at, edited, sealed) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (device, space, root, name) DO UPDATE SET version = excluded.version, seal_key = excluded.seal_key, writer = excluded.writer, at = excluded.at, edited = excluded.edited, sealed = excluded.sealed, given = min(given, 2)",
        c.to,
        ...place,
        c.version,
        c.sealKey,
        by,
        at,
        edited,
        c.sealed,
      );
      fresh.push(c.to);
      return { to: c.to, status: "stored", version: c.version };
    });
    const later = known !== null && known.writer !== by && known.names !== "[]" && (known.edited ?? known.at) > (edited ?? at);
    if (!later && (r.copies.length === 0 || fresh.length > 0)) {
      this.db.run(
        "INSERT INTO value_file (space, root, name, names, writer, at, edited) VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (space, root, name) DO UPDATE SET names = excluded.names, writer = excluded.writer, at = excluded.at, edited = excluded.edited",
        ...place,
        JSON.stringify([...new Set(r.names)].sort()),
        by,
        at,
        edited,
      );
    }
    return { results, fresh };
  }

  /** The projects of which a name of a value is known: all of them, or the one of this place. */
  private projects(space: string | null = null, root: string | null = null): Project[] {
    const rows = this.db.all<FileRow>("SELECT * FROM value_file WHERE names <> '[]' AND space = coalesce(?, space) AND root = coalesce(?, root)", space, root);
    return [...Map.groupBy(rows, (f) => JSON.stringify([f.space, f.root])).values()].map((of) => ({
      spaceId: of[0]!.space,
      root: of[0]!.root,
      files: of.map((f) => ({ name: f.name, names: JSON.parse(f.names) as string[], writer: f.writer })),
    }));
  }

  /**
   * `GET /v1/values/mine` (values.md §6.1): what the machine may fetch, the yeses for that, what the owner took back, what
   * he has not decided, and what he allowed that is not sealed for it yet.
   */
  mine(deviceId: string, sealKey: string, sealsNow: (deviceId: string) => boolean): MyValuesResponse {
    const yeses = this.yeses().map((yes) => ({ yes, says: parseValuesYes(yes.statement)!, used: false }));
    const out: MyValuesResponse = { files: [], ended: [], yeses: [] };
    const again = new Map(this.db.all<{ space: string; root: string; at: number }>("SELECT space, root, at FROM value_again WHERE device = ?", deviceId).map((a) => [JSON.stringify([a.space, a.root]), a.at]));
    const sealed = new Set<string>();
    for (const c of this.db.all<CopyRow>("SELECT space, root, name, version, seal_key, given FROM value_copy WHERE device = ?", deviceId)) {
      const f = refOf(c);
      const covering = yeses.filter((y) => valuesYesCovers(y.says, f, deviceId, sealKey));
      if (c.given === 3 || (covering.length === 0 && c.given === 2)) out.ended.push(f);
      if (c.seal_key === sealKey) sealed.add(placeOf(c));
      if (covering.length === 0 || c.seal_key !== sealKey) continue;
      const at = again.get(JSON.stringify([c.space, c.root]));
      out.files.push({ ...f, version: c.version, ...(at === undefined ? {} : { again: at }) });
      for (const y of covering) y.used = true;
    }
    out.yeses = yeses.filter((y) => y.used).map((y) => y.yes);
    const asks: ValuesAsk[] = [];
    const waiting: ValuesWait[] = [];
    for (const { spaceId, root, files } of sealKey === "" ? [] : this.projects()) {
      const missing = files.filter((f) => !sealed.has(placeOf({ space: spaceId, root, name: f.name })));
      const covering = yeses.filter((y) => valuesYesCovers(y.says, { spaceId, root }, deviceId, sealKey));
      // On the word of a yes alone, a computer seals only for a key that it names, and only for the project that it names (§3.3).
      const vouches = covering.some(({ says }) => says.project !== null && says.keys.some((k) => k.deviceId === deviceId && k.sealKey === sealKey));
      if (!vouches && (covering.length === 0 || missing.length === files.length)) asks.push({ spaceId, root, files: files.length, names: files.reduce((n, f) => n + f.names.length, 0) });
      else if (missing.length > 0) waiting.push({ spaceId, root, files: missing.length, soon: missing.some((f) => sealsNow(f.writer)) });
    }
    return { ...out, asks, waiting };
  }

  /** `TrustCard.values` (values.md §5.6): what a yes to this project on this machine is about; undefined when nothing is known of it. */
  card(deviceId: string, sealKey: string, { spaceId, root }: ValuesProject, agent: string, sealsNow: (deviceId: string) => boolean): TrustCardValues | undefined {
    const [p] = this.projects(spaceId, root);
    if (p === undefined || sealKey === "") return undefined;
    const held = new Set(this.db.all<{ name: string }>("SELECT name FROM value_copy WHERE device = ? AND space = ? AND root = ? AND seal_key = ?", deviceId, spaceId, root, sealKey).map((c) => c.name));
    const names = p.files.flatMap((f) => f.names);
    const signIn = agentProfile(agent as AgentKind)?.signIn.secretEnv ?? [];
    return {
      deviceId,
      root,
      files: p.files.length,
      names: names.length,
      ready: p.files.every((f) => held.has(f.name) || sealsNow(f.writer)),
      signIns: signIn.filter((n) => names.includes(n)),
    };
  }

  /**
   * `DELETE /v1/values/files` (values.md §4.6): what is known of the files of exactly this place, or of the one with this
   * name. What a machine was given ends there until a new copy comes, whose version goes on. Returns those machines.
   */
  forget(space: string, root: string, name: string | null): string[] {
    const place = [space, root, name];
    const WHERE = "space = ? AND root = ? AND name = coalesce(?, name)";
    const given = this.db.all<{ device: string }>(`SELECT DISTINCT device FROM value_copy WHERE ${WHERE} AND given > 0`, ...place);
    this.db.run(`DELETE FROM value_file WHERE ${WHERE}`, ...place);
    this.db.run(`DELETE FROM value_copy WHERE ${WHERE} AND given = 0`, ...place);
    this.db.run(`UPDATE value_copy SET seal_key = NULL, sealed = NULL, given = 3 WHERE ${WHERE}`, ...place);
    if (name === null) this.db.run("DELETE FROM value_again WHERE space = ? AND root = ?", space, root);
    return given.map((c) => c.device);
  }

  /** `POST /v1/values/again` (values.md §6.6); false when the machine has no copy of this project. */
  again(deviceId: string, { spaceId, root }: ValuesProject, at: number): boolean {
    if (this.db.one("SELECT 1 FROM value_copy WHERE device = ? AND space = ? AND root = ? AND sealed IS NOT NULL LIMIT 1", deviceId, spaceId, root) === null) return false;
    this.db.run("INSERT INTO value_again (device, space, root, at) VALUES (?, ?, ?, ?) ON CONFLICT (device, space, root) DO UPDATE SET at = max(at + 1, excluded.at)", deviceId, spaceId, root, at);
    return true;
  }

  /** `GET /v1/values/mine/copy`: the bytes of a file that `mine` lists, given from now on; null for any other. */
  give(deviceId: string, sealKey: string, f: ValuesFileRef): MyValuesCopy | null {
    const place = [deviceId, f.spaceId, f.root, f.name];
    const c = this.db.one<CopyRow>(`SELECT * FROM value_copy WHERE ${COPY}`, ...place);
    if (c === null || c.sealed === null) return null;
    if (!this.yeses().some((y) => valuesYesCovers(parseValuesYes(y.statement)!, f, deviceId, sealKey))) return null;
    if (c.given !== 1) this.db.run(`UPDATE value_copy SET given = 1 WHERE ${COPY}`, ...place);
    return { version: c.version, sealed: c.sealed };
  }

  yeses(): ValuesYes[] {
    return this.db.all<{ data: string }>("SELECT data FROM value_yes ORDER BY id").map((r) => JSON.parse(r.data) as ValuesYes);
  }

  /** Keeps a yes in the place of an older one for the same project and machine. What had ended there may stay again. */
  keepYes(yes: ValuesYes, says: ValuesYesStatement): void {
    const scope = scopeOf(says);
    this.db.run(
      "INSERT INTO value_yes (scope, id, device, data) VALUES (?, ?, ?, ?) ON CONFLICT (scope) DO UPDATE SET id = excluded.id, data = excluded.data",
      JSON.stringify(scope),
      yes.yesId,
      says.deviceId,
      JSON.stringify(yes),
    );
    this.db.run(`UPDATE value_copy SET given = 1 WHERE given = 2 AND ${SCOPE}`, ...scope);
  }

  /**
   * values.md §5.4: the owner takes a yes back; null when there is no such yes. What its machines were given ends, unless
   * another yes covers it too. Only this act ends a file, never a yes that is missing: a machine empties what ended.
   */
  takeBack(yesId: string, sealKeyOf: SealKeyOf): ValuesYesStatement | null {
    const yes = this.yeses().find((y) => y.yesId === yesId);
    if (yes === undefined) return null;
    this.db.run("DELETE FROM value_yes WHERE id = ?", yesId);
    const says = parseValuesYes(yes.statement)!;
    const left = this.yeses().map((y) => parseValuesYes(y.statement)!);
    for (const c of this.db.all<CopyRow>(`SELECT device, space, root, name FROM value_copy WHERE given = 1 AND ${SCOPE}`, ...scopeOf(says))) {
      if (left.some((y) => valuesYesCovers(y, refOf(c), c.device, sealKeyOf(c.device) ?? ""))) continue;
      this.db.run(`UPDATE value_copy SET given = 2 WHERE ${COPY}`, c.device, c.space, c.root, c.name);
    }
    return says;
  }

  /** The places of a space that a copy, a file's names or a yes is for. */
  roots(space: string): string[] {
    const rows = this.db.all<{ root: string }>("SELECT root FROM value_file WHERE space = ? UNION SELECT root FROM value_copy WHERE space = ?", space, space);
    const allowed = this.yeses().map((y) => parseValuesYes(y.statement)!.project).filter((p) => p?.spaceId === space);
    return [...new Set([...rows, ...allowed.map((p) => p!)].map((r) => r.root))];
  }

  /** Since when the folder of a place is gone, for one that comes there later; null when it never was. */
  leftAt(space: string, root: string): number | null {
    return this.db.one<{ at: number }>("SELECT at FROM value_left WHERE space = ? AND root = ?", space, root)?.at ?? null;
  }

  folderGone(space: string, root: string, at: number): void {
    this.db.run("INSERT INTO value_left (space, root, at) VALUES (?, ?, ?) ON CONFLICT (space, root) DO UPDATE SET at = excluded.at", space, root, at);
  }

  /**
   * values.md §5.4: the project of this place is not there any more. What was sent and allowed for it until then ends, and a
   * machine that was given something of it empties its files, whatever else it may have. Returns those machines.
   */
  projectLeft(space: string, root: string, until: number): string[] {
    const given = this.db.all<{ device: string }>("SELECT DISTINCT device FROM value_copy WHERE space = ? AND root = ? AND given > 0", space, root);
    this.db.run("UPDATE value_copy SET seal_key = NULL, sealed = NULL, given = iif(given > 0, 3, 0) WHERE space = ? AND root = ? AND at <= ?", space, root, until);
    // Sent since, for the project that is there now: the machine still has the text of the one before.
    this.db.run("UPDATE value_copy SET given = 2 WHERE space = ? AND root = ? AND at > ? AND given = 1", space, root, until);
    this.db.run("UPDATE value_file SET names = '[]' WHERE space = ? AND root = ? AND at <= ?", space, root, until);
    this.db.run("DELETE FROM value_again WHERE space = ? AND root = ?", space, root);
    this.trust.forgetValues((s, i) => s === space && i.root === root);
    for (const y of this.yeses()) {
      const { project, at } = parseValuesYes(y.statement)!;
      if (project?.spaceId === space && project.root === root && at <= until) this.db.run("DELETE FROM value_yes WHERE id = ?", y.yesId);
    }
    return given.map((c) => c.device);
  }

  /** values.md §3.2: the machine has another key, so nothing opens these bytes any more. The versions go on. */
  keyChanged(deviceId: string): void {
    this.db.run("UPDATE value_copy SET seal_key = NULL, sealed = NULL WHERE device = ?", deviceId);
    this.db.run("DELETE FROM value_again WHERE device = ?", deviceId);
    this.dropNames();
  }

  /** values.md §3.4: its copies and the yeses that name only it, and what it was the last to name. */
  deviceRemoved(deviceId: string): void {
    this.db.run("DELETE FROM value_copy WHERE device = ?", deviceId);
    this.db.run("DELETE FROM value_yes WHERE device = ?", deviceId);
    this.db.run("DELETE FROM value_again WHERE device = ?", deviceId);
    this.dropNames();
  }

  /**
   * values.md §3.4: the names that a removed computer sent and of which no copy is left. It never comes back to seal them. A
   * computer that has the file sends the names of its own, since here are none.
   */
  private dropNames(): void {
    this.db.run(
      "UPDATE value_file SET names = '[]' WHERE names <> '[]' AND writer NOT IN (SELECT id FROM device WHERE json_extract(data, '$.revokedAt') IS NULL) AND NOT EXISTS (SELECT 1 FROM value_copy c WHERE c.space = value_file.space AND c.root = value_file.root AND c.name = value_file.name AND c.sealed IS NOT NULL)",
    );
  }

  /**
   * values.md §5.3: a recovery deletes every yes (null), and a deleted passkey those that it signed, since no device can
   * check them any more. The owner took none of them back, so the machines keep what they have, and he is asked again.
   */
  dropYeses(passkeyId: string | null): void {
    for (const y of this.yeses()) {
      const says = parseValuesYes(y.statement)!;
      if (passkeyId !== null && says.passkeyId !== passkeyId) continue;
      this.db.run("DELETE FROM value_yes WHERE id = ?", y.yesId);
      this.trust.forgetValues((space, i) => {
        const { root } = i;
        if (root === undefined || (says.project !== null && (says.project.spaceId !== space || says.project.root !== root))) return false;
        return says.keys.some((k) => valuesDigest(space, root, k.deviceId, k.sealKey) === i.digest);
      });
    }
  }
}

const machineOf = (app: App, deviceId: string): StoredDevice | undefined => app.devices.active().find((d) => d.kind === "machine" && d.deviceId === deviceId);
const sealKeysOf = (app: App): SealKeyOf => (deviceId) => machineOf(app, deviceId)?.sealKey;

/**
 * Whether this computer can seal now (values.md §6.1): it is online and awake, or it was when the router itself went
 * away. That closes every socket without a word, and the computer comes back by itself.
 */
export function sealsNow({ devices, hub }: Pick<App, "devices" | "hub">, deviceId: string): boolean {
  const d = devices.get(deviceId);
  if (d === null || d.revokedAt !== null || !d.awake) return false;
  return hub.online(deviceId, d.closedAt, now()) || (d.instanceId !== null && d.closedAt === null && !hub.connected(deviceId));
}

/** `values.changed` (values.md §4.3): these devices ask again. */
export function tellValuesChanged(app: App, whom: (d: StoredDevice) => boolean): void {
  for (const d of app.devices.active()) if (whom(d)) app.hub.toDevice(d.deviceId, { type: "values.changed" });
}

/**
 * Step 9 of a commit, before its projects change (values.md §5.4, state.md §17.2). Sealed values and a yes are for a place,
 * so they end where a move took the project away, and where a folder comes by a move to the place of a project that is
 * gone, or goes now. What was sent after that one went is for the folder that comes: a computer can send before its file
 * sync tells of the move. A folder that is deleted and made again there is the same project, and nothing ends.
 */
export function foldersChanged(app: App, space: string, items: readonly LogItem[], moves: readonly Move[], at: number): void {
  const gone = items.filter((it) => it.o === "delete" && it.v?.kind === "dir");
  if (gone.length + moves.length === 0) return;
  const roots = app.values.roots(space);
  const fold = app.files.nsRow(space)?.case_insensitive === 0 ? (path: string) => path : foldPath;
  const index = (path: string) => app.files.tree.get(space, path);
  const mover = moverOf(moves, fold, index);
  /** Up to when what is known of this place ends; null: it goes on. */
  const until = (root: string): number | null => {
    const mine = mover(root);
    if (mine !== undefined && !inSubtree(mine.to, root)) return Infinity;
    const m = moves.find((m) => inSubtree(fold(m.to), fold(root)));
    const there = index(root);
    if (m === undefined || unseen(m, there)) return null;
    return there === null ? app.values.leftAt(space, root) : Infinity;
  };
  const told = new Set<string>();
  for (const root of roots) {
    const end = until(root);
    if (end !== null) for (const id of app.values.projectLeft(space, root, end)) told.add(id);
  }
  dropYesCeremonies(app, "values-yes", (statement) => {
    const { project, at: asked } = parseValuesYes(statement)!;
    return project?.spaceId === space && asked <= (until(project.root) ?? -1);
  });
  const left = new Set(gone.map((it) => fold(it.p)));
  for (const root of roots) if (left.has(fold(root))) app.values.folderGone(space, root, at);
  tellValuesChanged(app, (d) => told.has(d.deviceId));
}

/**
 * `hello.sealKey` of a machine (values.md §3.2): a first key is kept; another one drops its copies and is an event. The key
 * of another machine is not taken: two of them never share one.
 */
export function takeSealKey(app: App, d: StoredDevice, key: unknown, at: number): void {
  if (d.kind !== "machine" || typeof key !== "string" || !SEAL_KEY.test(key) || key === d.sealKey) return;
  if (app.devices.active().some((o) => o.sealKey === key)) return;
  if (d.sealKey !== undefined) {
    app.values.keyChanged(d.deviceId);
    app.warnings.security("seal_key_changed", { deviceId: d.deviceId }, at);
  }
  d.sealKey = key;
}

// -- routes (values.md §4.3) ----------------------------------------------------------------------

function projectOf(app: App, o: Record<string, unknown>): ValuesProject {
  const spaceId = str(o, "spaceId");
  if (app.files.nsRow(spaceId)?.kind !== "space") notFound("no such space", { spaceId });
  const root = str(o, "root", { min: 0 });
  validatePath(root, true);
  return { spaceId, root };
}

function putFile(req: Req) {
  const { app, at } = req;
  const b = bodyOf(req);
  const project = projectOf(app, b);
  const name = str(b, "name");
  validatePath(name);
  if (!isValuesFile(name)) throw invalid("name", "no_environment_file");
  const names = b["names"];
  if (!Array.isArray(names) || names.length > DEFAULTS.valueNamesMax) throw invalid("names", "count");
  // The error does not repeat it: what is no name can be a value.
  if (!names.every((n) => typeof n === "string" && isValueName(n))) throw invalid("names", "format");
  if (!Array.isArray(b["copies"]) || b["copies"].length > DEFAULTS.valueCopiesPerRequestMax) throw invalid("copies", "count");
  const copies = b["copies"].map((c: unknown): SealedCopy => {
    if (!isRecord(c)) throw invalid("copies", "type");
    const [version, replaces] = [int(c, "version", { min: 1 }), int(c, "replaces", { min: 0 })];
    return { to: str(c, "to"), sealKey: str(c, "sealKey"), version, replaces, sealed: str(c, "sealed", { pattern: SEALED }) };
  });
  if (new Set(copies.map((c) => c.to)).size < copies.length) throw invalid("copies", "machine_twice");
  const edited = b["edited"] === undefined ? {} : { edited: int(b, "edited", { min: 0 }) };
  const { results, fresh } = app.run(() => app.values.put({ ...project, name, names, copies, ...edited }, req.principal!.id, at, sealKeysOf(app)));
  tellValuesChanged(app, (d) => fresh.includes(d.deviceId));
  return reply(200, { copies: results });
}

/** The machine that asks and its present key; "" when it sent none yet, for which nothing is sealed. */
function asking(req: Req): [deviceId: string, sealKey: string] {
  const { id } = req.principal!;
  return [id, machineOf(req.app, id)?.sealKey ?? ""];
}

function mineCopy(req: Req) {
  const { spaceId = "", root = "", name = "" } = req.query;
  return reply(200, req.app.values.give(...asking(req), { spaceId, root, name }) ?? notFound("no copy of this file for this machine"));
}

/** `DELETE /v1/values/files` (values.md §4.6): also of a space that is gone, and `204` when nothing is known there. */
function forgetFiles(req: Req) {
  const { app } = req;
  const { spaceId, root, name } = req.query;
  // An empty `root` is the space's own folder: a field that is missing must never mean that, nor an empty name every file.
  if (!spaceId) throw invalid("spaceId", "required");
  if (root === undefined) throw invalid("root", "required");
  if (name === "") throw invalid("name", "required");
  const told = app.run(() => app.values.forget(spaceId, root, name ?? null));
  tellValuesChanged(app, (d) => told.includes(d.deviceId));
  return reply(204);
}

/** `POST /v1/values/again` (values.md §6.6). */
function useComputers(req: Req) {
  const { app, at } = req;
  const b = bodyOf(req);
  const project = projectOf(app, b);
  const { deviceId } = machineOf(app, str(b, "deviceId")) ?? notFound("no such machine");
  if (!app.run(() => app.values.again(deviceId, project, at))) notFound("the machine has no values of this project");
  tellValuesChanged(app, (d) => d.deviceId === deviceId);
  return reply(204);
}

/** values.md §5.2 step 1: asks the owner's passkey to sign what the yes is for. */
async function yesOptions(req: Req) {
  const { app } = req;
  const b = bodyOf(req);
  // Null is every project, and every machine below: a field that is missing must never mean that.
  if (b["project"] !== null && !isRecord(b["project"])) throw invalid("project", "required");
  const project = b["project"] === null ? null : projectOf(app, b["project"]);
  const deviceId = b["deviceId"] === null ? null : str(b, "deviceId");
  const machines = deviceId === null ? app.devices.active().filter((d) => d.kind === "machine") : [machineOf(app, deviceId) ?? notFound("no such machine")];
  const keys = machines.flatMap((d) => (d.sealKey === undefined ? [] : [{ deviceId: d.deviceId, sealKey: d.sealKey }]));
  if (deviceId !== null && keys.length === 0) throw new FilesError("invalid_state", "the machine has no seal key", { state: "no_seal_key" });
  return reply(200, await askForYes(req, "values-yes", (by) => valuesYesText({ lunafold: "values-yes", v: 1, ...by, project, deviceId, keys })));
}

/** values.md §5.2 step 3. */
async function giveYes(req: Req) {
  const { app, at } = req;
  const signed = (await verifyAssertion(req, "values-yes")).yes!;
  const says = parseValuesYes(signed.statement)!;
  const { deviceId } = says;
  if (deviceId !== null && machineOf(app, deviceId) === undefined) notFound("no such machine"); // removed since it was asked
  const yes: ValuesYes = { yesId: newId("yes_", at), ...signed };
  app.run(() => app.values.keepYes(yes, says));
  tellValuesChanged(app, (d) => d.kind === "laptop" || deviceId === null || deviceId === d.deviceId);
  return reply(201, yes);
}

function takeBack(req: Req) {
  const { app } = req;
  const { deviceId } = app.run(() => app.values.takeBack(req.params["id"]!, sealKeysOf(app))) ?? notFound("no such yes");
  tellValuesChanged(app, (d) => d.kind === "machine" && (deviceId === null || deviceId === d.deviceId));
  return reply(204);
}

export function valuesRoutes(): Route[] {
  return [
    route("GET", "/v1/values", ["web", "admin", "laptop"], (req) => reply(200, req.app.values.view(req.at))),
    route("PUT", "/v1/values/files", ["laptop"], putFile),
    route("DELETE", "/v1/values/files", ["web", "admin", "laptop"], forgetFiles),
    route("POST", "/v1/values/again", ["web", "admin"], useComputers),
    route("GET", "/v1/values/mine", ["machine"], (req) => reply(200, req.app.values.mine(...asking(req), (id) => sealsNow(req.app, id)))),
    route("GET", "/v1/values/mine/copy", ["machine"], mineCopy),
    route("POST", "/v1/values/yes/options", ["web"], yesOptions),
    route("POST", "/v1/values/yes", ["web"], giveYes),
    route("DELETE", "/v1/values/yes/{id}", ["web", "admin"], takeBack),
  ];
}
