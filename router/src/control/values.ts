// Environment values (values.md §3.2, §4, §5, §6.1; D-540 to D-543): the names in a project's environment files, the
// copies that a computer sealed for one holder of a key, and the yes of the owner's passkey that hands them to a machine.
// The router cannot read a value: it keeps bytes for a key that never leaves its holder, and only `mine/copy` and the
// owner's own copies (owner-key.ts) answer them. What is only about the owner's computers is in values-computers.ts.
// With a list of machines (§12) that list alone says who gets a copy, each one is kept as its computer signed it, and
// nobody asks for a yes here.
import { agentProfile } from "../../../contracts/ts/src/agent-profiles.ts";
import { DEFAULTS, signedBytes, type AgentKind, type DeviceId, type Machine, type MachineList, type Signed, type TrustCardValues } from "../../../contracts/ts/src/index.ts";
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
  type OpenedCopy,
  type MyValuesResponse,
  type PutValuesFileRequest,
  type RecoveryCopies,
  type ValuesAsk,
  type ValuesFile,
  type ValuesFileRef,
  type ValuesLeft,
  type ValuesOn,
  type ValuesProject,
  type ValuesText,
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
import { holds, readLists } from "./files/within.ts";
import { bodyOf, int, invalid, notFound, reply, route, str, type Handler, type Req, type Route } from "./http.ts";
import { bySigner, parseSigned } from "./lists.ts";
import { askForYes, dropYesCeremonies, verifyAssertion } from "./routes-auth.ts";
import { FolderTrustRecords, valuesDigest } from "./trust.ts";

/** Characters of `sealed` (values.md §2.1) for this many padded bytes: with the 65 byte key and the 16 byte tag. */
const sealedChars = (padded: number): number => Math.ceil(((65 + padded + 16) * 4) / 3);
/** From an empty file to one of `valueFileMaxBytes`, which its padding makes one step longer. The first byte is 0x04. */
export const SEALED = new RegExp(`^B[A-P][A-Za-z0-9_-]{${sealedChars(DEFAULTS.sealPadBytes) - 2},${sealedChars(DEFAULTS.valueFileMaxBytes + DEFAULTS.sealPadBytes) - 2}}$`);
const LEFT: readonly ValuesLeft[] = ["tracked", "too_large", "not_text", "link", "unreadable", "too_many"];

interface FileRow {
  space: string;
  root: string;
  name: string;
  names: string;
  writer: string;
  at: number;
  /** When the writer's file got its text (§4.4); null from a computer that does not say it. */
  edited: number | null;
  /** Why the writer has the file and does not send it (§4.1); then there are no names. */
  stays: ValuesLeft | null;
}

/** What a computer said of a file on its disk (§10.5). All that the hub says of who lacks what comes from these. */
export interface Has {
  device: string;
  /** Since when it has the file. */
  at: number;
  /** The latest `edited` of the copies that it took, or compared its own file with; null: it compared that with none yet. */
  edited: number | null;
  /** The names in it; null: it is gone there, or it stays as it is and the hub never heard its names. */
  names: string[] | null;
  /** The names that it had before: the owner took them out there. */
  past: string[];
  /** When its present text was written there; of a merge the newest part of it. */
  own: number;
  /** When it said that its file stays as it is, whatever comes: true of each text that it had by then. Null: it did not. */
  asIs: number | null;
  /** False: `value_file` says all of this about the computer whose names stand there, which needs no row of its own then. */
  row: boolean;
}

/** The names of a file on any computer, without those that the latest edit took out. */
export function namesOf(on: readonly Has[], latest: string): string[] {
  const out = on.find((o) => o.device === latest)?.past ?? [];
  return [...new Set(on.flatMap((o) => o.names ?? []))].filter((n) => !out.includes(n)).sort();
}
/** Those of `names` that a computer's file never had. Of a list that is full nobody knows what it lacks. */
export const missing = ({ names: has, past, asIs }: Has, names: readonly string[]): string[] =>
  has === null || asIs !== null || has.length >= DEFAULTS.valueNamesMax ? [] : names.filter((n) => !has.includes(n) && !past.includes(n));
/**
 * Whether a text of the time `when` brings something to a computer that has the file (§10.2). It compares its own one once.
 * Then only what is from before it had the file comes: a later text, or names that it never had (`more`).
 */
export const brings = (o: Has, more: boolean, when: number): boolean => o.edited === null || (when <= o.at && (more || when > o.edited + DEFAULTS.valuesLookIntervalMs));

interface HasRow extends Omit<Has, "names" | "past" | "row"> {
  space: string;
  root: string;
  name: string;
  names: string | null;
  past: string;
  kept: number;
}
/** What every computer that was not removed said, of all files or of those `where` names. Nobody has a file by the word of another one's id (`valuesSince`). */
const hasRows = (where: string): string => `
  SELECT space, root, name, device, at, edited, names, past, own, as_is AS asIs, 1 AS kept FROM value_on WHERE ended = 0 ${where}
  UNION ALL
  SELECT space, root, name, writer, at, coalesce(edited, at), iif(stays IS NULL, names, NULL), '[]', coalesce(edited, at), NULL, 0
  FROM value_file f JOIN device d ON d.id = f.writer
  WHERE (names <> '[]' OR stays IS NOT NULL) AND json_extract(d.data, '$.revokedAt') IS NULL AND at >= coalesce(json_extract(d.data, '$.valuesSince'), 0) ${where}
    AND NOT EXISTS (SELECT 1 FROM value_on o WHERE o.space = f.space AND o.root = f.root AND o.name = f.name AND o.device = f.writer AND o.ended = 0)`;
const hasOf = ({ device, at, edited, names, past, own, asIs, kept }: HasRow): Has => ({
  ...{ device, at, edited, names: names === null ? null : (JSON.parse(names) as string[]) },
  ...{ past: JSON.parse(past) as string[], own, asIs, row: kept === 1 },
});

/** A copy that came, as it is kept: `sealed` is its bytes, or the whole `Signed` as it came (§12.2). */
interface Copy {
  to: string;
  sealKey: string;
  version: number;
  replaces: number;
  sealed: string;
  /** What the signed text says; absent without a list of machines. */
  text?: ValuesText;
}
/** Whom a copy is for that only the recovery code opens (§12.3). */
const RECOVERY = "recovery";
/** Whether the list gives a machine the values of a project (trust.md §3.1). */
export const mayHave = (m: Machine | undefined, { spaceId, root }: ValuesProject): boolean =>
  m !== undefined && (m.values.all === true || m.values.only?.some((p) => p.spaceId === spaceId && p.root === root) === true);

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

/** The text of a copy that was stored as a `Signed`. */
const signedText = (kept: string): ValuesText => JSON.parse((JSON.parse(kept) as Signed).text) as ValuesText;
const refOf = (r: { space: string; root: string; name: string }): ValuesFileRef => ({ spaceId: r.space, root: r.root, name: r.name });
const placeOf = (r: { space: string; root: string; name: string }): string => JSON.stringify([r.space, r.root, r.name]);
/** Where `Values.on` has a file. */
export const placeOn = (f: ValuesFileRef): string => placeOf({ ...f, space: f.spaceId });
function shown(on: readonly Has[], latest: string): { on?: ValuesOn[] } {
  if (!on.some((o) => o.row)) return {}; // nobody but the one whose names those are
  const names = namesOf(on, latest);
  return {
    on: on.map((o) => {
      const lacks = missing(o, names);
      return { deviceId: o.device, at: o.at, ...(o.edited === null ? {} : { edited: o.edited }), ...(lacks.length === 0 ? {} : { lacks }), ...(o.asIs === null ? {} : { asIs: true as const }) };
    }),
  };
}
const COPY = "device = ? AND space = ? AND root = ? AND name = ?";
/** The copies that a yes is about, with `scopeOf`; null is every machine or every project. */
const SCOPE = "device = coalesce(?, device) AND space = coalesce(?, space) AND root = coalesce(?, root)";
const scopeOf = (s: ValuesYesStatement): (string | null)[] => [s.deviceId, s.project?.spaceId ?? null, s.project?.root ?? null];

/** The present key of whoever may have copies: a machine, a computer with a yes, an owner's key; undefined for any other. */
type SealKeyOf = (to: string) => string | undefined;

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

  /** What every computer said of every file, by `placeOn`. */
  on(): Map<string, Has[]> {
    const on = Map.groupBy(this.db.all<HasRow>(hasRows("")), placeOf);
    return new Map([...on].map(([place, rows]) => [place, rows.map(hasOf)]));
  }

  /** The same of one file. */
  onFile(place: string[]): Has[] {
    return this.db.all<HasRow>(hasRows("AND space = ? AND root = ? AND name = ?"), ...place, ...place).map(hasOf);
  }

  /** `GET /v1/values`: what is known of every file, never its bytes. */
  view(at: number, on: Map<string, Has[]>): ValuesView & { files: ValuesFile[] } {
    // Of a copy for the code that another computer signed again the computers hear who made it (§12.6).
    const was = `CASE WHEN device = '${RECOVERY}' THEN json_extract(json_extract(sealed, '$.text'), '$.was') END AS was`;
    const copies = Map.groupBy(this.db.all<CopyRow & { was: string | null }>(`SELECT device, space, root, name, version, seal_key, writer, at, edited, ${was} FROM value_copy`), placeOf);
    const files = this.db.all<FileRow>("SELECT * FROM value_file").map((f) => ({
      ...refOf(f),
      names: JSON.parse(f.names) as string[],
      by: f.writer,
      at: f.at,
      ...(f.edited === null ? {} : { edited: f.edited }),
      ...(f.stays === null ? {} : { left: f.stays }),
      copies: (copies.get(placeOf(f)) ?? []).map((c) => ({
        to: c.device,
        version: c.version,
        sealKey: c.seal_key,
        by: c.writer,
        at: c.at,
        ...(c.edited === null ? {} : { edited: c.edited }),
        ...(c.was === null ? {} : { was: c.was }),
      })),
      ...shown(on.get(placeOf(f)) ?? [], f.writer),
    }));
    return { files, yeses: this.yeses(), now: at };
  }

  /**
   * values.md §4.2, steps 2 to 4, inside the caller's transaction. `fresh` are the machines that have a new copy: a
   * repeated request answers `stored` again and changes nothing, not even the names. `gone`: the computer that sent this
   * at that time is removed, or another one has its id since a recovery.
   */
  put(r: Omit<PutValuesFileRequest, "copies"> & { copies: Copy[] }, by: string, at: number, sealKeyOf: SealKeyOf, gone: (deviceId: string, sentAt: number) => boolean, since = 0): { results: CopyResult[]; fresh: string[] } {
    const place = [r.spaceId, r.root, r.name];
    const known = this.db.one<FileRow>("SELECT * FROM value_file WHERE space = ? AND root = ? AND name = ?", ...place);
    if (known === null && this.db.one<{ n: number }>("SELECT count(*) AS n FROM value_file")!.n >= DEFAULTS.valueFilesMax) {
      throw new FilesError("too_large", "too many environment files", { limitName: "valueFilesMax", limit: DEFAULTS.valueFilesMax });
    }
    const edited = r.edited === undefined ? null : Math.min(r.edited, at);
    const names = [...new Set(r.names)].sort();
    const fresh: string[] = [];
    const results = r.copies.map((c): CopyResult => {
      const { stored, ...result } = this.keepCopy(place, c, sealKeyOf(c.to), by, at, edited, names, gone);
      if (stored) fresh.push(c.to);
      return result;
    });
    const had = known === null ? [] : (JSON.parse(known.names) as string[]);
    const stays = r.left ?? null;
    const others = known !== null && known.writer !== by && !gone(known.writer, known.at);
    // A computer works the router's clock out anew at each look, so one edit comes again with a time that is a little off
    // (§4.4), also from another computer, which took the whole text and passes it on. It is no new one.
    const again = edited !== null && known?.edited != null && Math.abs(edited - known.edited) <= DEFAULTS.valuesLookIntervalMs && known.names === JSON.stringify(names);
    // What another computer sent stands when its edit is later. A file that is gone here, or stays here, says nothing of the
    // one there.
    const none = names.length === 0 && (stays !== null || edited !== null);
    const stands = others && (none ? had.length > 0 || known.stays !== null : had.length > 0 && (again || (known.edited ?? known.at) > (edited ?? at)));
    // Without `edited` the row's own time counts, and one from before the folder went, or from before `since`, when another
    // computer got this id by a recovery, is not about the file that is there now.
    const same = again && known.writer === by && known.stays === stays && known.at > Math.max(since, this.leftAt(r.spaceId, r.root) ?? -1);
    if (r.copies.length === 0 || fresh.length > 0) {
      const on = this.onFile(place);
      const here = names.length + r.copies.length > 0;
      // The row's `at` is since when its writer has the file, and what another computer changed after that stays there (§10.5),
      // whichever of the two speaks first. An edit moves it, so from the first one on the writer has a row of its own.
      const file = !stands && (same || known?.writer !== by);
      if (here || stays !== null || on.some((o) => o.device === by)) this.says(place, by, at, { names: here ? names : null, own: edited ?? at, compared: null }, file);
      if (!stands && !same) {
        // The one whose names those were still has its file.
        for (const o of on) if (!o.row && o.device !== by) this.keep(place, o);
        this.db.run(
          "INSERT INTO value_file (space, root, name, names, writer, at, edited, stays) VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (space, root, name) DO UPDATE SET names = excluded.names, writer = excluded.writer, at = excluded.at, edited = excluded.edited, stays = excluded.stays",
          ...place,
          JSON.stringify(names),
          by,
          at,
          edited,
          stays,
        );
      }
    }
    // The file is gone from the computer that sent it, or git takes it along from now on, so what nobody took yet is not
    // brought any more (§4.4). What the owner allowed a machine stays.
    if (known?.writer === by && (stays === null || stays === "tracked") && names.length + r.copies.length === 0) {
      this.db.run(
        "UPDATE value_copy SET seal_key = NULL, sealed = NULL WHERE space = ? AND root = ? AND name = ? AND sealed IS NOT NULL AND device <> ? AND device NOT IN (SELECT id FROM device WHERE json_extract(data, '$.kind') = 'machine')",
        ...place,
        RECOVERY,
      );
    }
    return { results, fresh };
  }

  /**
   * What a computer says of its file (values.md §10.5). `names`: null for one that is gone there, or `left` there as it is: that
   * one has the names that it had, since a computer says by itself when its file is gone (§4.4).
   * `compared`: the `edited` of the copy that it took, or compared its own file with; null for none. `file`: `value_file` says
   * the same from now on.
   */
  says(place: string[], device: string, at: number, { names, own, compared, left }: { names: string[] | null; own: number; compared: number | null; left?: boolean }, file = false): void {
    const on = this.onFile(place);
    const before = on.find((o) => o.device === device);
    // What it said before the folder went was of another file.
    const was = before !== undefined && before.at > (this.leftAt(place[0]!, place[1]!) ?? -1) ? before : undefined;
    const others = on.some((o) => o.device !== device && o.names !== null);
    const now = compared ?? (others && names !== null ? null : own); // where nobody else has the file it is compared with all
    const edited = was === undefined || was.edited === null ? now : Math.max(was.edited, now ?? 0);
    // A file with the time of the copy has the whole text of that one. It replaced the one of an earlier copy, so nobody took
    // out what only that had.
    const had = own === compared ? [] : (was?.names ?? []);
    const past = [...new Set([...had, ...(was?.past ?? [])])].filter((n) => names === null || !names.includes(n)).slice(0, DEFAULTS.valueNamesMax);
    if (file && !others && past.length === 0 && before?.row !== true) return;
    // That it sends the same text for the others, or its names, takes nothing back.
    const same = compared === null && was !== undefined && was.asIs !== null && own <= was.asIs;
    const asIs = left === true ? at : same ? was.asIs : null;
    // A merge has an earlier time as a text that is sent (§4.4) than as one that is here: what it brings is as new as its newest part.
    // Of a file that was left as it is nobody said the time, so what stood there is none (`own` is when it said so).
    const text = left === true && was !== undefined && was.names !== null ? { names: was.names, past: was.past, own: was.own } : { names, past, own: Math.max(own, was?.row === true && was.names !== null ? was.own : 0) };
    const is: Has = { device, at: was === undefined || (was.edited === null && edited !== null) ? at : was.at, edited, ...text, asIs, row: was?.row ?? true };
    if (JSON.stringify(is) !== JSON.stringify(was)) this.keep(place, is);
  }

  private keep(place: string[], { device, at, edited, names, past, own, asIs }: Has): void {
    this.db.run(
      "INSERT INTO value_on (space, root, name, device, at, edited, names, past, own, as_is) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (space, root, name, device) DO UPDATE SET at = excluded.at, edited = excluded.edited, names = excluded.names, past = excluded.past, own = excluded.own, as_is = excluded.as_is WHERE ended = 0",
      ...place,
      device,
      at,
      edited,
      names === null ? null : JSON.stringify(names),
      JSON.stringify(past),
      own,
      asIs,
    );
  }

  /** values.md §4.2, step 3, for one copy. `stored`: it is new here. `key`: the present one of whoever it is for. `gone` as in `put`. */
  private keepCopy(place: string[], c: Copy, key: string | undefined, by: string, at: number, edited: number | null, names: string[], gone: (deviceId: string, sentAt: number) => boolean): CopyResult & { stored: boolean } {
    const held = this.db.one<CopyRow>(`SELECT * FROM value_copy WHERE ${COPY}`, c.to, ...place);
    const version = held?.version ?? 0;
    const refused = (status: CopyResult["status"]) => ({ to: c.to, status, version, stored: false });
    if (key !== c.sealKey) return refused("no_key");
    if (c.version === version && c.sealed === held?.sealed) return refused("stored");
    if (c.text?.was !== undefined) {
      // The same bytes with another signature, before the computer that sealed them is removed (§12.6): no new text, and no
      // word about the file on the computer that signs.
      if (c.version !== version || held?.sealed == null || signedText(held.sealed).sealed !== c.text.sealed) return refused("stale");
      this.db.run(`UPDATE value_copy SET writer = ?, sealed = ? WHERE ${COPY}`, by, c.sealed, c.to, ...place);
      return refused("stored");
    }
    // A number ahead of the clock counts only while the computer that made it is on the list (§12.2).
    const maker = (): string => (held!.sealed !== null && c.text !== undefined ? signedText(held!.sealed).was : undefined) ?? held!.writer;
    const taken = version > at + DEFAULTS.trustClockSlackMs && gone(maker(), held!.at) ? 0 : version;
    if (c.replaces !== version || c.version <= taken) return refused("stale");
    const on = this.onFile(place).find((o) => o.device === c.to);
    const follows = held?.sealed != null && held.writer === by; // what still waits is as the file that it is of
    if (on !== undefined && !follows && !brings(on, missing(on, names).length > 0, edited ?? at)) return refused("stale"); // it has it (§10.5)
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
    return { to: c.to, status: "stored", version: c.version, stored: true };
  }

  /**
   * values.md §11.4 step 3: what the page sealed for the computer `to` from the copies of the owner's key `k`. Each counts
   * as sent by whoever sealed the one it opened, and only while that one is the present one. `key`: the computer's, while
   * it takes any.
   */
  putOpened(copies: OpenedCopy[], to: string, sealKey: string, key: string | undefined, k: { passkeyId: string; sealKey: string }, at: number): { results: CopyResult[]; fresh: boolean } {
    let fresh = false;
    const results = copies.map(({ spaceId, root, name, from, version, replaces, sealed }): CopyResult => {
      const place = [spaceId, root, name];
      const of = this.db.one<CopyRow>(`SELECT * FROM value_copy WHERE ${COPY}`, k.passkeyId, ...place);
      if (of === null || of.seal_key !== k.sealKey || of.version !== from) {
        const held = this.db.one<{ version: number }>(`SELECT version FROM value_copy WHERE ${COPY}`, to, ...place);
        return { to, status: "stale", version: held?.version ?? 0 };
      }
      const { stored, ...result } = this.keepCopy(place, { to, sealKey, version, replaces, sealed }, key, of.writer, at, of.edited, [], () => false);
      fresh ||= stored;
      return result;
    });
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
   * he has not decided, and what he allowed that is not sealed for it yet. The last two are only of projects that it `has`.
   */
  mine(deviceId: string, sealKey: string, sealsNow: (deviceId: string) => boolean, has: (p: ValuesProject) => boolean, sees: Sees = () => true): MyValuesResponse {
    const yeses = this.yeses().map((yes) => ({ yes, says: parseValuesYes(yes.statement)!, used: false }));
    const out: MyValuesResponse = { files: [], ended: [], yeses: [] };
    const again = new Map(this.db.all<{ space: string; root: string; at: number }>("SELECT space, root, at FROM value_again WHERE device = ?", deviceId).map((a) => [JSON.stringify([a.space, a.root]), a.at]));
    const sealed = new Set<string>();
    for (const c of this.db.all<CopyRow>("SELECT space, root, name, version, seal_key, given FROM value_copy WHERE device = ?", deviceId)) {
      const f = refOf(c);
      if (!sees(f)) continue;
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
    for (const { spaceId, root, files } of sealKey === "" ? [] : this.projects().filter(has)) {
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
   * name. What a machine was given ends there until a new copy comes, whose version goes on. Returns those machines. `listed`:
   * there is a list of machines (§12.1), so every version stays, since a machine takes no lower one, and the copy for the
   * recovery code too, but for `code`.
   */
  forget(space: string, root: string, name: string | null, { listed = false, code = false } = {}): string[] {
    const place = [space, root, name];
    const WHERE = "space = ? AND root = ? AND name = coalesce(?, name)";
    const given = this.db.all<{ device: string }>(`SELECT DISTINCT device FROM value_copy WHERE ${WHERE} AND given > 0`, ...place);
    this.db.run(`DELETE FROM value_file WHERE ${WHERE}`, ...place);
    if (!listed) this.db.run(`DELETE FROM value_copy WHERE ${WHERE} AND given = 0`, ...place);
    this.db.run(`UPDATE value_copy SET seal_key = NULL, sealed = NULL, given = 3 WHERE ${WHERE} AND device <> ?`, ...place, code ? "" : RECOVERY);
    this.db.run(`DELETE FROM value_on WHERE ended = 0 AND ${WHERE}`, ...place);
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

  // -- with a list of machines (§12) ---------------------------------------------------------------

  /**
   * `GET /v1/values/mine` there: the copies for this machine of the projects that the list gives it. `asks` and `waiting` only
   * tell a server that there is more: whether that may come, it reads in its own list.
   */
  listed(m: Machine, sealsNow: (deviceId: string) => boolean, has: (p: ValuesProject) => boolean = () => true, sees: Sees = () => true): Required<MyValuesResponse> {
    const files = this.db
      .all<CopyRow>("SELECT space, root, name, version FROM value_copy WHERE device = ? AND sealed IS NOT NULL", m.id)
      .filter((c) => mayHave(m, refOf(c)) && sees(refOf(c)))
      .map((c) => ({ ...refOf(c), version: c.version }));
    const out: Required<MyValuesResponse> = { files, ended: [], yeses: [], asks: [], waiting: [] };
    if (m.kind === "computer") return out;
    const sealed = new Set(files.map(placeOn));
    for (const { spaceId, root, files: known } of this.projects().filter(has)) {
      const missing = known.filter((f) => !sealed.has(placeOn({ spaceId, root, name: f.name })));
      if (!mayHave(m, { spaceId, root })) out.asks.push({ spaceId, root, files: known.length, names: known.reduce((n, f) => n + f.names.length, 0) });
      else if (missing.length > 0) out.waiting.push({ spaceId, root, files: missing.length, soon: missing.some((f) => sealsNow(f.writer)) });
    }
    return out;
  }

  /** `GET /v1/values/mine/copy` there: the copy as its computer signed it; null for one that `listed` does not name. */
  signedCopy(m: Machine, f: ValuesFileRef): MyValuesCopy | null {
    if (!mayHave(m, f)) return null;
    const c = this.db.one<CopyRow>(`SELECT sealed FROM value_copy WHERE ${COPY} AND sealed IS NOT NULL`, m.id, f.spaceId, f.root, f.name);
    return c === null ? null : { signed: JSON.parse(c.sealed!) as Signed };
  }

  /** `GET /v1/values/recovery`: the copies that the recovery code opens, in the order of their places, those behind `after`. */
  recovery(after: ValuesFileRef | null): RecoveryCopies {
    const { spaceId = "", root = "", name = "" } = after ?? {};
    const max = DEFAULTS.valueCopiesPerRequestMax;
    const rows = this.db.all<CopyRow>(
      "SELECT space, root, name, sealed FROM value_copy WHERE device = ? AND sealed IS NOT NULL AND (space, root, name) > (?, ?, ?) ORDER BY space, root, name LIMIT ?",
      ...[RECOVERY, spaceId, root, name, max + 1],
    );
    const copies = rows.slice(0, max).map((c) => JSON.parse(c.sealed!) as Signed);
    return rows.length > max ? { copies, next: placeOf(rows[max - 1]!) } : { copies };
  }

  /**
   * A new list came (trust.md §11.1): what was sealed for a machine that is gone, or that lost the project, goes, and so does
   * what nobody signed. The versions stay, and the copies for the recovery code.
   */
  listChanged(list: MachineList): void {
    const of = new Map(list.machines.map((m) => [m.id as string, m]));
    for (const c of this.db.all<CopyRow & { signed: number }>("SELECT device, space, root, name, sealed LIKE '{%' AS signed FROM value_copy WHERE sealed IS NOT NULL")) {
      if (c.signed === 1 && (c.device === RECOVERY || mayHave(of.get(c.device), refOf(c)))) continue;
      this.db.run(`UPDATE value_copy SET seal_key = NULL, sealed = NULL WHERE ${COPY}`, c.device, c.space, c.root, c.name);
    }
  }

  /** Whether a value of any project is known: the card of a computer that asks says that it gets them (auth.md §4.7). */
  any(): boolean {
    return this.db.one("SELECT 1 FROM value_file WHERE names <> '[]' LIMIT 1") !== null;
  }

  /** The yeses for machines: that of a computer has a scope of its own (values-computers.ts). */
  yeses(): ValuesYes[] {
    return this.db.all<{ data: string }>("SELECT data FROM value_yes WHERE scope LIKE '[%' ORDER BY id").map((r) => JSON.parse(r.data) as ValuesYes);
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

  /** What a computer has there it compares once more with the file that comes there next, all of its names (§10.5). */
  folderGone(space: string, root: string, at: number): void {
    this.db.run("INSERT INTO value_left (space, root, at) VALUES (?, ?, ?) ON CONFLICT (space, root) DO UPDATE SET at = excluded.at", space, root, at);
    this.db.run("UPDATE value_on SET edited = NULL, past = '[]', as_is = NULL WHERE space = ? AND root = ? AND ended = 0", space, root);
  }

  /**
   * values.md §5.4: the project of this place is not there any more. What was sent and allowed for it until then ends, and a
   * machine that was given something of it empties its files, whatever else it may have. Returns those machines. On the disk
   * of each of `computers` the project's files may still lie there, and they hear it (§10.5). The copy for the recovery code
   * stays (§12.5).
   */
  projectLeft(space: string, root: string, until: number, computers: readonly string[] = []): string[] {
    const given = this.db.all<{ device: string }>("SELECT DISTINCT device FROM value_copy WHERE space = ? AND root = ? AND given > 0", space, root);
    this.db.run("UPDATE value_copy SET seal_key = NULL, sealed = NULL, given = iif(given > 0, 3, 0) WHERE space = ? AND root = ? AND at <= ? AND device <> ?", space, root, until, RECOVERY);
    // Sent since, for the project that is there now: the machine still has the text of the one before.
    this.db.run("UPDATE value_copy SET given = 2 WHERE space = ? AND root = ? AND at > ? AND given = 1", space, root, until);
    this.db.run("UPDATE value_file SET names = '[]', stays = NULL WHERE space = ? AND root = ? AND at <= ?", space, root, until);
    // One that said since then that it has the file means the project that is there now.
    this.db.run("DELETE FROM value_on WHERE space = ? AND root = ? AND at <= ?", space, root, until);
    for (const { name } of this.db.all<{ name: string }>("SELECT name FROM value_file WHERE space = ? AND root = ?", space, root)) {
      for (const d of computers) this.db.run("INSERT INTO value_on (space, root, name, device, at, ended) VALUES (?, ?, ?, ?, 0, 1) ON CONFLICT DO NOTHING", space, root, name, d);
    }
    this.db.run("DELETE FROM value_again WHERE space = ? AND root = ?", space, root);
    this.trust.forgetValues((s, i) => s === space && i.root === root);
    for (const y of this.yeses()) {
      const { project, at } = parseValuesYes(y.statement)!;
      if (project?.spaceId === space && project.root === root && at <= until) this.db.run("DELETE FROM value_yes WHERE id = ?", y.yesId);
    }
    return given.map((c) => c.device);
  }

  /** values.md §3.2: the device has another key, so nothing opens these bytes any more. The versions go on. */
  keyChanged(deviceId: string): void {
    this.db.run("UPDATE value_copy SET seal_key = NULL, sealed = NULL WHERE device = ?", deviceId);
    this.db.run("DELETE FROM value_again WHERE device = ?", deviceId);
  }

  /** values.md §3.4: its copies and the yeses that name only it. */
  deviceRemoved(deviceId: string): void {
    this.db.run("DELETE FROM value_copy WHERE device = ?", deviceId);
    this.db.run("DELETE FROM value_yes WHERE device = ?", deviceId);
    this.db.run("DELETE FROM value_again WHERE device = ?", deviceId);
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
/**
 * For everybody but `sender`. A computer without a yes, or one that takes none (values.md §10.4), has no key here. With a list
 * of machines only that says who may have `project`, and with which key (§12.2).
 */
const sealKeysOf = (app: App, sender?: string, project?: ValuesProject): SealKeyOf => (to) => {
  const list = app.lists.newest();
  if (list !== null) {
    if (to === RECOVERY) return list.recovery.seal;
    const m = list.machines.find((m) => m.id === to);
    return project !== undefined && to !== sender && mayHave(m, project) ? m!.seal : undefined;
  }
  const d = app.devices.get(to);
  if (d === null) return app.ownerKeys.of(to)?.sealKey;
  if (d.revokedAt !== null || to === sender) return undefined;
  return d.kind === "machine" || app.computers.wants(d) ? d.sealKey : undefined;
};

/** Whether this computer can seal now (values.md §6.1): it is on and awake. */
export const sealsNow = (app: Pick<App, "devices" | "hub">, deviceId: string): boolean => app.devices.get(deviceId)?.awake === true && isOn(app, deviceId);

/** Whether this computer was online when the router itself went away. That closes every socket without a word, and it comes back by itself. */
export function wasCut({ devices, hub }: Pick<App, "devices" | "hub">, deviceId: string): boolean {
  const d = devices.get(deviceId);
  return d !== null && d.revokedAt === null && d.instanceId !== null && d.closedAt === null && !hub.connected(deviceId);
}

/** Whether this computer is on: it is online, or the router itself cut its line. */
export function isOn(app: Pick<App, "devices" | "hub">, deviceId: string): boolean {
  const d = app.devices.get(deviceId);
  return d !== null && d.revokedAt === null && (app.hub.online(deviceId, d.closedAt, now()) || wasCut(app, deviceId));
}

/** `values.changed` (values.md §4.3): these devices ask again. */
export function tellValuesChanged(app: App, whom: (d: StoredDevice) => boolean): void {
  for (const d of app.devices.active()) if (whom(d)) app.hub.toDevice(d.deviceId, { type: "values.changed" });
}

/**
 * Step 9 of a commit, before its projects change (values.md §5.4, state.md §17.2). Sealed values and a yes are for a place,
 * so they end where a move took the project away, and where a folder comes by a move to the place of a project that is
 * gone, or goes now. What was sent after that one went is for the folder that comes: a computer can send before its file
 * sync tells of the move. A folder that is deleted and made again there is the same project, and nothing ends. The computer
 * on whose disk the folder moved took its environment files along; the file sync leaves those of the others where they are.
 */
export function foldersChanged(app: App, space: string, items: readonly LogItem[], moves: readonly Move[], at: number): void {
  const gone = items.filter((it) => it.o === "delete" && it.v?.kind === "dir");
  if (gone.length + moves.length === 0) return;
  const roots = app.values.roots(space);
  const fold = app.files.nsRow(space)?.case_insensitive === 0 ? (path: string) => path : foldPath;
  const index = (path: string) => app.files.tree.get(space, path);
  const mover = moverOf(moves, fold, index);
  /** The move that ends what is known of this place, and up to when; null: it goes on. */
  const end = (root: string): { m: Move; until: number } | null => {
    const mine = mover(root);
    if (mine !== undefined && !inSubtree(mine.to, root)) return { m: mine, until: Infinity };
    const m = moves.find((m) => inSubtree(fold(m.to), fold(root)));
    const there = index(root);
    if (m === undefined || unseen(m, there)) return null;
    const until = there === null ? app.values.leftAt(space, root) : Infinity;
    return until === null ? null : { m, until };
  };
  const told = new Set<string>();
  for (const root of roots) {
    const e = end(root);
    if (e === null) continue;
    const computers = app.computers.list().map((d) => d.deviceId);
    // The one that moved it looks again too: what it sent for the new place can be from before this commit.
    for (const id of [...computers, ...app.values.projectLeft(space, root, e.until, computers.filter((id) => id !== e.m.by))]) told.add(id);
  }
  dropYesCeremonies(app, "values-yes", (statement) => {
    const { project, at: asked } = parseValuesYes(statement)!;
    return project?.spaceId === space && asked <= (end(project.root)?.until ?? -1);
  });
  const left = new Set(gone.map((it) => fold(it.p)));
  for (const root of roots) if (left.has(fold(root))) app.values.folderGone(space, root, at);
  tellValuesChanged(app, (d) => told.has(d.deviceId));
}

/**
 * `hello.sealKey` (values.md §3.2, §10.1): a first key is kept; another one drops the device's copies and a computer's yes,
 * and is an event. The key of another device is not taken: two of them never share one. With a list of machines nobody reads it.
 */
export function takeSealKey(app: App, d: StoredDevice, key: unknown, at: number): void {
  if (app.lists.newest() !== null) return; // it stands in the list
  if (typeof key !== "string" || !SEAL_KEY.test(key) || key === d.sealKey) return;
  if (app.devices.active().some((o) => o.sealKey === key)) return;
  if (d.sealKey !== undefined) {
    app.values.keyChanged(d.deviceId);
    app.computers.end(d.deviceId);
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

/** Names of values in a request. The error does not repeat one: what is no name can be a value. */
export function namesIn(names: unknown, field: string): string[] {
  if (!Array.isArray(names) || names.length > DEFAULTS.valueNamesMax) throw invalid(field, "count");
  if (!names.every((n) => typeof n === "string" && isValueName(n))) throw invalid(field, "format");
  return names;
}

/**
 * A copy in a workspace with a list of machines (§12.2). The hub reads the text for its own work, looks whether this computer
 * signed it for this file, so that no fault of a program takes the place of a good copy, and keeps it as it came. It proves
 * nothing to a machine: each one checks for itself.
 */
function signedCopy({ app, principal }: Req, c: Record<string, unknown>, f: ValuesFileRef): Copy {
  const signed = parseSigned(c["signed"]);
  const me = app.lists.newest()!.machines.find((m) => m.id === principal!.id);
  let t: unknown;
  let good = false;
  try {
    t = JSON.parse(signed.text);
    good = me?.kind === "computer" && signed.by === me.id && signed.with === "day" && bySigner(me, signedBytes("values", app.deployment()?.deploymentId ?? "", signed, signed.text), signed);
  } catch {
    // no text that anybody could read or sign
  }
  if (!good) throw invalid("signed", "signature");
  if (!isRecord(t) || t["spaceId"] !== f.spaceId || t["root"] !== f.root || t["name"] !== f.name) throw invalid("signed", "file");
  const to = str(t, "to");
  const [version, edited, sealed] = [int(t, "version", { min: 1 }), int(t, "edited", { min: 0 }), str(t, "sealed", { pattern: SEALED })];
  const out = t["out"] === undefined ? {} : { out: namesIn(t["out"], "out") };
  const was = t["was"] === undefined ? {} : { was: str(t, "was") as DeviceId };
  // It was sealed by the list that it names. A copy for an earlier recovery code never takes the place of one for this code.
  const then = app.lists.at(signed.list);
  const sealKey = (to === RECOVERY ? then?.recovery.seal : then?.machines.find((m) => m.id === to)?.seal) ?? "";
  return { to, sealKey, version, replaces: int(c, "replaces", { min: 0 }), sealed: JSON.stringify(signed), text: { ...f, to: to as ValuesText["to"], version, edited, sealed, ...out, ...was } };
}

function putFile(req: Req) {
  const { app, at } = req;
  const b = bodyOf(req);
  const project = projectOf(app, b);
  const name = str(b, "name");
  validatePath(name);
  if (!isValuesFile(name)) throw invalid("name", "no_environment_file");
  const names = namesIn(b["names"], "names");
  if (!Array.isArray(b["copies"]) || b["copies"].length > DEFAULTS.valueCopiesPerRequestMax) throw invalid("copies", "count");
  const copies = b["copies"].map((c: unknown): Copy => {
    if (!isRecord(c)) throw invalid("copies", "type");
    if (app.lists.newest() !== null) return signedCopy(req, c, { ...project, name });
    const [version, replaces] = [int(c, "version", { min: 1 }), int(c, "replaces", { min: 0 })];
    return { to: str(c, "to"), sealKey: str(c, "sealKey"), version, replaces, sealed: str(c, "sealed", { pattern: SEALED }) };
  });
  if (new Set(copies.map((c) => c.to)).size < copies.length) throw invalid("copies", "machine_twice");
  const edited = b["edited"] === undefined ? {} : { edited: int(b, "edited", { min: 0 }) };
  const why = LEFT.find((why) => why === b["left"]);
  if (b["left"] !== undefined && why === undefined) throw invalid("left", "enum");
  if (why !== undefined && names.length + copies.length > 0) throw invalid("left", "alone");
  const gone = (id: string, sentAt: number) => {
    const d = app.devices.get(id);
    return d === null || d.revokedAt !== null || app.computers.ownsNo(d, sentAt);
  };
  const file = { ...project, name, names, copies, ...edited, ...(why === undefined ? {} : { left: why }) };
  const { results, fresh } = app.run(() => app.values.put(file, req.principal!.id, at, sealKeysOf(app, req.principal!.id, project), gone, app.devices.get(req.principal!.id)?.valuesSince));
  tellValuesChanged(app, (d) => fresh.includes(d.deviceId) && (d.kind === "machine" || app.computers.takes(d, at)));
  return reply(200, { copies: results });
}

/** The machine that asks and its present key; "" when it sent none yet, for which nothing is sealed. */
function asking(req: Req): [deviceId: string, sealKey: string] {
  const { id } = req.principal!;
  return [id, machineOf(req.app, id)?.sealKey ?? ""];
}

function wholeView({ app, at, principal }: Req) {
  const on = app.values.on();
  const old = app.lists.newest() === null;
  const all = app.values.view(at, on);
  const view = old ? all : { ...all, yeses: [] };
  const ownerKeys = old ? app.ownerKeys.list() : [];
  // A computer sends the names of its own files only when others stand here. After a recovery it has to: see `ownsNo`.
  const d = app.computers.find(principal!.id);
  const files = d === undefined ? view.files : view.files.map((f) => (f.by === d.deviceId && app.computers.ownsNo(d, f.at) ? { ...f, names: [] } : f));
  return reply(200, { ...view, files, computers: app.computers.view(view.files, on, at), ...(ownerKeys.length === 0 ? {} : { ownerKeys }) } satisfies ValuesView);
}

/** Whether the machine that asks may hear of a project or of a file: a server hears of none in a closed folder (keep-here.md §5). */
type Sees = (at: ValuesProject & { name?: string }) => boolean;
const seenBy = ({ app, principal }: Req): Sees => ({ spaceId, root, name }) => app.keep.sight(principal, spaceId)?.hides([root, name].filter(Boolean).join("/")) !== true;

/** Which projects the machine that asks has: those on the lists that it sends, all of them without any (values.md §6.1). */
function onItsLists(req: Req): (p: ValuesProject) => boolean {
  const lists = readLists(req.query["within"]);
  const seen = seenBy(req);
  if (lists === null) return seen;
  const has = new Map([...lists].map(([space, list]) => [space, holds(list, req.app.files.nsRow(space)?.case_insensitive !== 0)]));
  return (p) => seen(p) && has.get(p.spaceId)?.(p.root) === true;
}

/** The machine that asks as the newest list has it (§12); null: there is no list. */
function onTheList({ app, principal }: Req): Machine | null {
  const list = app.lists.newest();
  return list === null ? null : (list.machines.find((m) => m.id === principal!.id) ?? notFound("this machine is not on the list"));
}

function mine(req: Req) {
  const { app, at } = req;
  const m = onTheList(req);
  const computer = app.computers.find(req.principal!.id);
  if (m !== null) return reply(200, { ...app.values.listed(m, (id) => sealsNow(app, id), onItsLists(req), seenBy(req)), ...(computer !== undefined && { ended: app.computers.ended(computer) }) } satisfies MyValuesResponse);
  return reply(200, computer !== undefined ? app.computers.mine(computer, at) : app.values.mine(...asking(req), (id) => sealsNow(app, id), onItsLists(req), seenBy(req)));
}

function mineCopy(req: Req) {
  const { app, at } = req;
  const { spaceId = "", root = "", name = "" } = req.query;
  const f = { spaceId, root, name };
  if (!seenBy(req)(f)) notFound("no copy of this file for this device");
  const m = onTheList(req);
  const computer = app.computers.find(req.principal!.id);
  const copy = m !== null ? app.values.signedCopy(m, f) : computer !== undefined ? app.computers.copy(computer, f, at) : app.values.give(...asking(req), f);
  return reply(200, copy ?? notFound("no copy of this file for this device"));
}

/** `GET /v1/values/recovery` (values.md §12.3), for a computer: whoever has no recovery code opens none of these. */
function recoveryCopies(req: Req) {
  const { after } = req.query;
  if (after === undefined) return reply(200, req.app.values.recovery(null));
  let place: unknown;
  try {
    place = JSON.parse(after);
  } catch {
    place = null;
  }
  if (!Array.isArray(place) || place.length !== 3 || !place.every((p): p is string => typeof p === "string")) throw invalid("after", "form");
  return reply(200, req.app.values.recovery({ spaceId: place[0]!, root: place[1]!, name: place[2]! }));
}

/**
 * `DELETE /v1/values/files` (values.md §4.6, §12.1). The copy for the recovery code stays, and goes only when a
 * computer says `recovery=1`, as `lunafold values forget` does. Also of a space that is gone,
 * and `204` when nothing is known there.
 */
function forgetFiles(req: Req) {
  const { app } = req;
  const { spaceId, root, name, recovery } = req.query;
  // An empty `root` is the space's own folder: a field that is missing must never mean that, nor an empty name every file.
  if (!spaceId) throw invalid("spaceId", "required");
  if (root === undefined) throw invalid("root", "required");
  if (name === "") throw invalid("name", "required");
  const told = app.run(() => app.values.forget(spaceId, root, name ?? null, { listed: app.lists.newest() !== null, code: recovery === "1" && app.computers.find(req.principal!.id) !== undefined }));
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
  const computer = deviceId === null ? undefined : app.computers.find(deviceId);
  if (computer !== undefined && project !== null) throw invalid("project", "every_project"); // values.md §10.2
  const machines = deviceId === null ? app.devices.active().filter((d) => d.kind === "machine") : [computer ?? machineOf(app, deviceId) ?? notFound("no such device")];
  const keys = machines.flatMap((d) => (d.sealKey === undefined ? [] : [{ deviceId: d.deviceId, sealKey: d.sealKey }]));
  if (deviceId !== null && keys.length === 0) throw new FilesError("invalid_state", "the device has no seal key", { state: "no_seal_key" });
  return reply(200, await askForYes(req, "values-yes", (by) => valuesYesText({ lunafold: "values-yes", v: 1, ...by, project, deviceId, keys }), computer !== undefined));
}

/** values.md §5.2 step 3. */
async function giveYes(req: Req) {
  const { app, at } = req;
  const signed = (await verifyAssertion(req, "values-yes")).yes!;
  const says = parseValuesYes(signed.statement)!;
  const { deviceId } = says;
  const computer = deviceId === null ? undefined : app.computers.find(deviceId);
  if (deviceId !== null && computer === undefined && machineOf(app, deviceId) === undefined) notFound("no such device"); // removed since it was asked
  const yes: ValuesYes = { yesId: newId("yes_", at), ...signed };
  app.run(() => {
    if (computer === undefined) return app.values.keepYes(yes, says);
    app.computers.keepYes(computer, yes, at);
    app.warnings.security("values_allowed", { deviceId: computer.deviceId, name: computer.name }, at);
  });
  tellValuesChanged(app, (d) => d.kind === "laptop" || deviceId === null || deviceId === d.deviceId);
  return reply(201, yes);
}

function takeBack(req: Req) {
  const { app } = req;
  const yesId = req.params["id"]!;
  const computer = app.run(() => app.computers.stop(yesId));
  if (computer !== null) {
    tellValuesChanged(app, (d) => d.deviceId === computer);
    return reply(204);
  }
  const { deviceId } = app.run(() => app.values.takeBack(yesId, sealKeysOf(app))) ?? notFound("no such yes");
  tellValuesChanged(app, (d) => d.kind === "machine" && (deviceId === null || deviceId === d.deviceId));
  return reply(204);
}

/** What a list of machines took the place of (values.md §12.1): the yes of the hub's page, and all that went with it. */
export const beforeTheList = (handler: Handler): Handler => (req) => {
  if (req.app.lists.newest() !== null) throw new FilesError("invalid_state", "with a list of machines this is said on one of the owner's computers", { state: "update" });
  return handler(req);
};

/** In the transaction that keeps a new list (trust.md §11.1). */
export const valuesListChanged = (app: App, list: MachineList): void => app.values.listChanged(list);

export function valuesRoutes(): Route[] {
  return [
    route("GET", "/v1/values", ["web", "admin", "laptop"], wholeView),
    route("PUT", "/v1/values/files", ["laptop"], putFile),
    route("DELETE", "/v1/values/files", ["web", "admin", "laptop"], forgetFiles),
    route("POST", "/v1/values/again", ["web", "admin"], beforeTheList(useComputers)),
    route("GET", "/v1/values/mine", ["machine", "laptop"], mine),
    route("GET", "/v1/values/mine/copy", ["machine", "laptop"], mineCopy),
    route("GET", "/v1/values/recovery", ["laptop"], recoveryCopies),
    route("POST", "/v1/values/yes/options", ["web"], beforeTheList(yesOptions)),
    route("POST", "/v1/values/yes", ["web"], beforeTheList(giveYes)),
    route("DELETE", "/v1/values/yes/{id}", ["web", "admin"], beforeTheList(takeBack)),
  ];
}
