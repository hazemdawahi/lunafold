// Namespaces, reads and paging over the index (state.md §1, §3, §6; files-api.md §6, §7, §8).
import { DEFAULTS, type ChangeRecord, type Entry, type SignedGone, type Space } from "../../../../contracts/ts/src/index.ts";
import { FilesError, validatePath, type FilesPrincipal } from "../../../../contracts/ts/src/files-service.ts";
import type { Awake } from "../../../../contracts/ts/src/launch.ts";
import { newId } from "../../lib/ids.ts";
import { isAgentNs, sessionsOff } from "../background.ts";
import type { Db } from "../db.ts";
import { refusal } from "../launch.ts";
import { CommitLog } from "./log.ts";
import { Locks } from "./locks.ts";
import { Props } from "./props.ts";
import { cmpCodePoints, inSubtree, joinPath, nameOf, parentOf, Tree, type Item } from "./tree.ts";
import { carries, within, type Sight } from "./within.ts";

/** Which paths a server hears of: those of its list, if it has one, and none that is hidden from it (keep-here.md §5). */
function hearsOf(n: NsRow, list: readonly string[] | null): ReturnType<typeof within> {
  const belongs = within(list, n.case_insensitive === 1);
  return n.sight === undefined ? belongs : (path, folder) => !hides(n, path) && belongs(path, folder);
}
/** An entry for a server: a conflict copy names its file only where the server may hear of that (server-projects.md §2). */
const heard = (e: Entry, belongs: ReturnType<typeof within>): Entry => (!e.conflictOf || belongs(e.conflictOf.path, false) ? e : { ...e, conflictOf: null });
/** Beside what was left out: a device that does not know yet that these are closed uses none of it (keep-here.md §6). */
const closedIn = (n: NsRow): { kept?: string[] } => (n.sight === undefined ? {} : { kept: n.sight.closed });

/** The namespace of an agent's sessions and state (state.md §13.2); it is there once a session of the agent registered. */
export const agentNs = (kind: string): string => `agt_${kind}`;
export const NS_ID = /^(spc_[0-7][0-9a-hjkmnp-tv-z]{25}|agt_[a-z][a-z0-9]{1,31})$/;
const DAV_NAME = /^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$/;

export interface NsRow {
  id: string;
  kind: "space" | "agent";
  name: string | null;
  dav_name: string | null;
  case_insensitive: number;
  created_at: number;
  head_seq: number;
  tracked_files: number;
  /** Those of them that lie in a `.git`; null in a space from before the hub counted them. */
  git_files: number | null;
  total_bytes: number;
  /** How many changes its commits made since the hub counts them, one for each item (files-api.md §12, D-682). */
  changes: number;
  /** The last commit that the list of projects took in (state.md §17.3): a router from before projects leaves it behind. */
  proj_seq: number;
  /** What the caller of `access` does not see; in no table. */
  sight?: Sight;
}

/** Whether the caller that `n` was given to does not see this path. */
export const hides = (n: NsRow, path: string): boolean => n.sight?.hides(path) ?? false;

/** What lies in a `.git`, and the `.git` itself: no question about many deletes counts it (state.md §9). */
export const gitPath = (p: string): boolean => p === ".git" || p.startsWith(".git/") || p.includes("/.git/") || p.endsWith("/.git");

/** The files that a share of deletes is of (state.md §9). In a space from before the hub counted those in a `.git`, all of them. */
export const guardedFiles = (n: NsRow): number => n.tracked_files - (n.git_files ?? 0);

/** An entry as that caller sees it. */
export const shownTo = (n: NsRow, e: Entry): Entry => heard(e, hearsOf(n, null));

export const withoutChunks = (e: Entry): Entry => {
  const { chunks: _c, ...rest } = e;
  return rest as Entry;
};

export function spaceView(n: NsRow): Space {
  return {
    spaceId: n.id,
    name: n.name ?? n.id,
    davName: n.dav_name ?? n.id,
    caseInsensitive: n.case_insensitive === 1,
    createdAt: n.created_at,
    headSeq: n.head_seq,
    trackedFiles: n.tracked_files,
    totalBytes: n.total_bytes,
  };
}

export function defaultDavName(name: string): string {
  // files-api.md §6: other characters (code points, so one `-` for an emoji too) are replaced by `-`.
  let d = name.replace(/[^A-Za-z0-9 ._-]/gu, "-").slice(0, 64);
  if (!/^[A-Za-z0-9]/.test(d)) d = ("s" + d).slice(0, 64);
  return d;
}

export class FilesEngine {
  readonly tree: Tree;
  /** The newest signed delete of each path, for good (state.md §18.2). It stays while something is there again. */
  readonly gone: Tree<SignedGone>;
  readonly log: CommitLog;
  readonly locks: Locks;
  readonly props: Props;

  constructor(
    readonly db: Db,
    onLockChanged: (ns: string, path: string, lock: import("../../../../contracts/ts/src/index.ts").Lock | null) => void,
    sessionVersionsMax?: number,
    private readonly sessionsOn = true,
    private readonly awake: Awake = () => true,
    private readonly sight: (p: FilesPrincipal & { deviceKind?: string }, ns: string) => Sight | undefined = () => undefined,
  ) {
    this.tree = new Tree(db);
    this.gone = new Tree<SignedGone>(db, "gone");
    this.log = new CommitLog(db, sessionVersionsMax);
    this.locks = new Locks(db, onLockChanged);
    this.props = new Props(db);
  }

  // -- namespaces ---------------------------------------------------------------------------

  nsRow(ns: string): NsRow | null {
    if (!NS_ID.test(ns)) return null;
    return this.db.one<NsRow>("SELECT * FROM ns WHERE id = ?", ns);
  }

  spaces(): Space[] {
    return this.db.all<NsRow>("SELECT * FROM ns WHERE kind = 'space' ORDER BY created_at, id").map(spaceView);
  }

  firstSpace(): Space | null {
    return this.spaces()[0] ?? null;
  }

  namespaces(): NsRow[] {
    return this.db.all<NsRow>("SELECT * FROM ns ORDER BY created_at, id");
  }

  private davTaken(davName: string, except: string | null): boolean {
    return this.db
      .all<{ id: string; dav_name: string }>("SELECT id, dav_name FROM ns WHERE kind = 'space'")
      .some((r) => r.id !== except && r.dav_name.toLowerCase() === davName.toLowerCase());
  }

  createSpace(input: { name: string; davName?: string; caseInsensitive: boolean }, at: number): Space {
    const davName = input.davName ?? defaultDavName(input.name);
    if (!DAV_NAME.test(davName)) throw new FilesError("invalid_request", "invalid davName", { field: "davName", reason: "format" });
    if (this.davTaken(davName, null)) throw new FilesError("already_exists", "another workspace already has this name", { path: davName });
    const id = newId("spc_", at);
    this.db.run(
      "INSERT INTO ns (id, kind, name, dav_name, case_insensitive, created_at, git_files) VALUES (?, 'space', ?, ?, ?, ?, 0)",
      id,
      input.name,
      davName,
      input.caseInsensitive ? 1 : 0,
      at,
    );
    this.ensureAgentNamespace("claude", at);
    return spaceView(this.nsRow(id)!);
  }

  updateSpace(id: string, patch: { name?: string; davName?: string }): Space {
    const n = this.nsRow(id);
    if (n === null || n.kind !== "space") throw new FilesError("not_found", "no such space", { spaceId: id });
    if (patch.davName !== undefined) {
      if (!DAV_NAME.test(patch.davName)) throw new FilesError("invalid_request", "invalid davName", { field: "davName", reason: "format" });
      if (this.davTaken(patch.davName, id)) throw new FilesError("already_exists", "another workspace already has this name", { path: patch.davName });
      this.db.run("UPDATE ns SET dav_name = ? WHERE id = ?", patch.davName, id);
    }
    if (patch.name !== undefined) this.db.run("UPDATE ns SET name = ? WHERE id = ?", patch.name, id);
    return spaceView(this.nsRow(id)!);
  }

  /** A kind that makes no id of a namespace, which only an old or a wrong device reports, gets none: its sessions store nothing. */
  ensureAgentNamespace(kind: string, at: number): void {
    const id = agentNs(kind);
    if (!NS_ID.test(id) || this.nsRow(id) !== null) return;
    this.db.run(
      "INSERT INTO ns (id, kind, name, dav_name, case_insensitive, created_at) VALUES (?, 'agent', NULL, NULL, 0, ?) ON CONFLICT (id) DO NOTHING",
      id,
      at,
    );
  }

  /** Scope (auth.md §12, webdav.md §12): admin reaches no files; only devices reach agent namespaces, and a server only with sessions of our own. In this version nobody does (launch.md §4). */
  access(p: FilesPrincipal, ns: string, write: boolean): NsRow {
    if (p.kind === "admin") throw new FilesError("forbidden", "admin tokens do not reach files (auth.md §12)");
    // state.md §4.2: scope (step 1) comes before "namespace exists" (step 2), so a restricted app password learns
    // nothing about spaces outside its list.
    if (p.kind === "app_password") {
      if (p.spaces !== null && !p.spaces.includes(ns)) throw new FilesError("space_not_allowed", "this app password cannot access the space", { spaceId: ns });
      if (write && p.readOnly) throw new FilesError("read_only", "read-only app password");
    }
    if (!this.sessionsOn && isAgentNs(ns) && p.kind === "device" && p.deviceKind === "machine") throw sessionsOff();
    if (isAgentNs(ns) && p.kind === "device" && !this.awake("agent_state")) throw refusal("agent_state"); // launch.md §4
    const n = this.nsRow(ns);
    if (n === null) throw new FilesError("not_found", "no such namespace", { namespace: ns });
    if (n.kind === "agent" && p.kind !== "device") throw new FilesError("forbidden", "only devices reach agent namespaces");
    const sight = this.sight(p, ns);
    return sight === undefined ? n : { ...n, sight };
  }

  rootEntry(n: NsRow): Entry {
    return {
      path: "",
      kind: "dir",
      version: n.head_seq,
      size: 0,
      mtimeMs: n.created_at,
      exec: false,
      etag: null,
      deviceId: "router",
      deviceName: "Lunafold",
      committedAt: n.created_at,
      conflictOf: null,
    };
  }

  // -- reads --------------------------------------------------------------------------------

  /** Current or historical entry with chunks; `atSeq` outside retained history → null. */
  stat(n: NsRow, path: string, atSeq?: number): Entry | null {
    validatePath(path, true);
    if (path === "") return this.rootEntry(n);
    if (hides(n, path)) return null;
    const current = this.tree.get(n.id, path);
    if (atSeq === undefined) return current && shownTo(n, current);
    if (atSeq < 0 || atSeq > n.head_seq) return null;
    const e = this.log.stateAt(n.id, path, atSeq, current, this.log.oldestSeq(n.id, n.head_seq));
    if (e == null || this.log.hidden(n.id, n.head_seq, e) || this.wasHidden(n, e)) return null;
    return shownTo(n, e);
  }

  /** A version from when a project that is hidden from this caller now had another name; what is there today is no such one (keep-here.md §5). */
  wasHidden(n: NsRow, e: Entry): boolean {
    return n.sight !== undefined && n.sight.was(e) && this.tree.get(n.id, e.path)?.version !== e.version;
  }

  /**
   * files-api.md §7.2 order: directories first, then by name in code point order. `asOfSeq` is the head the page was
   * read at: what a folder delete made from this listing sends as `seenSeq` (state.md §4.1).
   */
  listDir(n: NsRow, dir: string, cursor: string | null, limit: number): { dir: Entry; entries: Entry[]; nextCursor: string | null; asOfSeq: number } {
    validatePath(dir, true);
    const d = dir === "" ? this.rootEntry(n) : hides(n, dir) ? null : this.tree.get(n.id, dir);
    if (d === null || d.kind !== "dir") throw new FilesError("not_found", "no such directory", { path: dir });
    const belongs = hearsOf(n, null);
    const kids = this.tree
      .children(n.id, dir)
      .filter((e) => !hides(n, e.path))
      .map((e) => heard(e, belongs))
      .sort((a, b) => ((a.kind === "dir") !== (b.kind === "dir") ? (a.kind === "dir" ? -1 : 1) : cmpCodePoints(a.path, b.path)));
    let start = 0;
    if (cursor !== null) {
      const at = kids.findIndex((e) => e.path === cursor);
      start = at >= 0 ? at + 1 : kids.findIndex((e) => cmpCodePoints(e.path, cursor) > 0 && e.kind !== "dir");
      if (start < 0) start = kids.length;
    }
    const page = kids.slice(start, start + limit);
    const more = start + limit < kids.length;
    return { dir: withoutChunks(d), entries: page.map(withoutChunks), nextCursor: more ? page[page.length - 1]!.path : null, asOfSeq: n.head_seq };
  }

  /**
   * Full index in UTF-8 byte (code point) order, `cursor` = last path returned (files-api.md §7.1). With a server's list
   * only what belongs to it comes, and a folder without any of that is not read. `gone`: the signed deletes of the paths that
   * the page covers and that have no entry; a page is full when both together have `limit` lines (state.md §18.6). `left`:
   * the entry is of a machine that is not on the list any more, so nobody counts it, and the delete below it comes too.
   */
  indexPage(n: NsRow, prefix: string, cursor: string | null, limit: number, list: readonly string[] | null = null, left: (e: Entry) => boolean = () => false): { asOfSeq: number; entries: Entry[]; gone?: SignedGone[]; nextCursor: string | null; kept?: string[] } {
    validatePath(prefix, true);
    const out: (Entry | SignedGone)[] = [];
    const after = (p: string) => cursor === null || cmpCodePoints(p, cursor) > 0;
    const belongs = hearsOf(n, list);
    // The folders with a signed delete somewhere below, by the folder above them: their own entries can be gone too.
    const deleted = new Map<string, Set<string>>();
    const withGone = new Set(this.gone.dirs(n.id, prefix));
    for (const dir of withGone) {
      for (let d = dir; d !== ""; d = parentOf(d)) {
        const all = deleted.get(parentOf(d));
        if (all?.has(d)) break;
        if (all === undefined) deleted.set(parentOf(d), new Set([d]));
        else all.add(d);
      }
    }
    const walk = (dir: string): boolean => {
      const keys: { key: string; entry: Item; subtree: boolean }[] = [];
      const below = new Set(deleted.get(dir));
      const there = this.tree.children(n.id, dir);
      for (const e of there) {
        if (!belongs(e.path, e.kind === "dir")) continue;
        keys.push({ key: nameOf(e.path), entry: e, subtree: false });
        if (e.kind === "dir") below.add(e.path);
      }
      if (withGone.has(dir)) {
        const names = new Set(there.map((e) => e.path));
        for (const g of this.gone.children(n.id, dir)) if (!names.has(g.path) && belongs(g.path, true)) keys.push({ key: nameOf(g.path), entry: g, subtree: false });
      }
      for (const path of below) if (belongs(path, true)) keys.push({ key: nameOf(path) + "/", entry: { path }, subtree: true });
      keys.sort((a, b) => cmpCodePoints(a.key, b.key));
      for (const k of keys) {
        if (!k.subtree) {
          if (after(k.entry.path)) {
            out.push(k.entry as Entry | SignedGone);
            if (out.length > limit) return false;
          }
          continue;
        }
        const sub = k.entry.path + "/";
        if (cursor !== null && cmpCodePoints(sub, cursor) < 0 && !cursor.startsWith(sub)) continue;
        if (!walk(k.entry.path)) return false;
      }
      return true;
    };
    if (prefix !== "") {
      const top = this.tree.get(n.id, prefix) ?? this.gone.get(n.id, prefix);
      const dir = top === null || !("kind" in top) || top.kind === "dir";
      if (belongs(prefix, dir)) {
        if (top !== null && after(prefix)) out.push(top);
        if (dir) walk(prefix);
      }
    } else {
      walk("");
    }
    const more = out.length > limit;
    const page = out.slice(0, limit);
    const entries = page.filter((e): e is Entry => "kind" in e).map((e) => heard(e, belongs));
    const gone = page.flatMap((e) => (!("kind" in e) ? e : left(e) ? (this.gone.get(n.id, e.path) ?? []) : []));
    return { asOfSeq: n.head_seq, entries, ...(gone.length > 0 && { gone }), nextCursor: more ? page[page.length - 1]!.path : null, ...closedIn(n) };
  }

  conflicts(n: NsRow, cursor: string | null, limit: number): { items: Entry[]; nextCursor: string | null } {
    const all = this.tree
      .descendants(n.id, "")
      .filter((e) => e.conflictOf !== null && !hides(n, e.path))
      .map((e) => heard(e, hearsOf(n, null)))
      .sort((a, b) => cmpCodePoints(a.path, b.path));
    const start = cursor === null ? 0 : all.findIndex((e) => cmpCodePoints(e.path, cursor) > 0);
    const from = start < 0 ? all.length : start;
    const page = all.slice(from, from + limit);
    return { items: page.map(withoutChunks), nextCursor: from + limit < all.length ? page[page.length - 1]!.path : null };
  }

  /**
   * The feed (state.md §6). With a server's list only what belongs to it; the position counts the rest too, and a page ends
   * with the delete of a project's folder (server-projects.md §2).
   */
  changes(n: NsRow, since: number, limit: number, compact: boolean, list: readonly string[] | null = null): { head: number; changes: ChangeRecord[]; nextSince: number; hasMore: boolean; kept?: string[] } {
    const oldest = this.log.oldestSeq(n.id, n.head_seq);
    if (since < n.head_seq && since + 1 < oldest) throw new FilesError("feed_expired", "the change feed no longer reaches that seq", { oldestSeq: oldest });
    if (since >= n.head_seq) return { head: n.head_seq, changes: [], nextSince: Math.max(since, n.head_seq), hasMore: false, ...closedIn(n) };
    const { records, more } = this.log.after(n.id, since, limit, 4 * 1024 * 1024);
    let changes = records.map(CommitLog.toChangeRecord);
    let [nextSince, hasMore] = [records.at(-1)?.seq ?? since, more];
    if (list !== null || n.sight !== undefined) {
      const belongs = hearsOf(n, list);
      changes = changes.flatMap((c) => {
        const items = c.items
          .filter((it) => belongs(it.path, it.entry === null || it.entry.kind === "dir") && (it.entry === null || !this.wasHidden(n, it.entry)))
          .map((it) => ({ ...it, movedFrom: it.movedFrom === null || belongs(it.movedFrom, true) ? it.movedFrom : null, entry: it.entry && heard(it.entry, belongs) }));
        return items.length === 0 ? [] : [{ ...c, items, message: items.length === c.items.length ? c.message : null }];
      });
      // What comes to the place of a project that went can be another one: the server asks for it with its list as it is then.
      const carrying = carries(list ?? [""], n.case_insensitive === 1);
      const end = changes.findIndex((c) => c.items.some((it) => it.op === "delete" && carrying(it.path)));
      if (end >= 0 && changes[end]!.seq < nextSince) {
        [nextSince, hasMore] = [changes[end]!.seq, true];
        changes = changes.slice(0, end + 1);
      }
    }
    if (compact && changes.length > 1) {
      // Latest item per path, kept in the record that carried it (state.md §6).
      const latest = new Map<string, number>();
      changes.forEach((c, i) => c.items.forEach((it) => latest.set(it.path, i)));
      changes = changes
        .map((c, i) => ({ ...c, items: c.items.filter((it) => latest.get(it.path) === i) }))
        .filter((c) => c.items.length > 0 || c === changes[changes.length - 1]);
    }
    return { head: n.head_seq, changes, nextSince, hasMore, ...closedIn(n) };
  }

  /** Locks on `dir` and its direct children (files-api.md §7.2). */
  dirLocks(n: NsRow, dir: string, p: FilesPrincipal, at: number) {
    return this.locks.list(n.id, at, (l) => (l.path === dir || parentOf(l.path) === dir) && !hides(n, l.path), p);
  }

  locksUnder(n: NsRow, prefix: string, p: FilesPrincipal, at: number) {
    return this.locks.list(n.id, at, (l) => (prefix === "" || inSubtree(prefix, l.path)) && !hides(n, l.path), p);
  }

  /** Deletes the locks, lock tombstones and seen records of a principal (auth.md §7, §11). */
  dropPrincipalState(kind: "app_password" | "device" | "web_session", id: string): void {
    this.locks.dropHolder(kind, id);
    if (kind === "app_password") this.props.dropSeenOf(id);
  }

  /** Entries of a subtree (root included when it exists), for zip and recursive restore. */
  subtree(n: NsRow, root: string, limit: number, tooMany: (count: number) => never): Entry[] {
    const top = root === "" ? null : this.tree.get(n.id, root);
    const below = top === null && root !== "" ? [] : this.tree.descendants(n.id, root, limit, tooMany);
    return top === null ? below : [top, ...below];
  }

  childPath = joinPath;
  readonly pageMax = DEFAULTS.pageMax;
}
