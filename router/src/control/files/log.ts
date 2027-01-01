// Commit log (state.md §6, §7): one row per commit (split into parts of ≤ LOG_PART_MAX_BYTES), items as JSON.
// History, "deleted" and "as of seq" are answered by scanning retained rows newest first.
import { DEFAULTS, type ChangeItem, type ChangeRecord, type ChangeSigned, type DeletedItem, type Entry, type HistoryVersion } from "../../../../contracts/ts/src/index.ts";
import type { Db } from "../db.ts";
import { cmpCodePoints, inSubtree } from "./tree.ts";

export const LOG_PART_MAX_BYTES = 1024 * 1024;

export type HistoryOp = HistoryVersion["op"];

/** One stored log item: the feed item plus what history needs. */
export interface LogItem {
  p: string;
  o: "put" | "mkdir" | "delete";
  e: Entry | null;
  m: string | null;
  h: HistoryOp;
  /** Entry before this commit touched the path (null when absent). */
  v: Entry | null;
  /** The signature of a delete; an entry has its own. */
  s?: ChangeSigned;
}

/** What was signed again (state.md §18.8): the entry as it is, or null for a delete. The feed says it, no history does. */
export interface LogSign {
  p: string;
  e: Entry | null;
  s: ChangeSigned;
}

export interface LogRecord {
  seq: number;
  at: number;
  writer: string;
  writerName: string;
  message: string | null;
  items: LogItem[];
  signs?: LogSign[];
}

interface LogRow {
  seq: number;
  part: number;
  at: number;
  writer: string;
  writer_name: string;
  message: string | null;
  items: string;
  /** Only read by the feed: what reads the history reads `items`. */
  signs?: string | null;
}

/** JSON arrays of at most LOG_PART_MAX_BYTES, always one. */
function partsOf(items: readonly unknown[]): string[] {
  const parts: string[] = [];
  let current: string[] = [];
  let size = 0;
  for (const item of items) {
    const j = JSON.stringify(item);
    if (current.length > 0 && size + j.length > LOG_PART_MAX_BYTES) {
      parts.push(`[${current.join(",")}]`);
      current = [];
      size = 0;
    }
    current.push(j);
    size += j.length + 1;
  }
  parts.push(`[${current.join(",")}]`);
  return parts;
}

const withoutChunks = (e: Entry | null): Entry | null => {
  if (e === null) return null;
  const { chunks: _c, ...rest } = e;
  return rest as Entry;
};

export class CommitLog {
  constructor(
    private readonly db: Db,
    private readonly sessionVersionsMax: number = DEFAULTS.historyMaxVersionsPerPath,
  ) {}

  /** The newest so many versions of a path are listed and restorable, and keep their blobs (state.md §7.2). */
  private versionsMax(ns: string, path: string): number {
    return ns.startsWith("agt_") && path.startsWith("sessions/") ? this.sessionVersionsMax : DEFAULTS.historyMaxVersionsPerPath;
  }

  /** state.md §7.2 (D-808): versions that were replaced before this time gave way. 0: none did. */
  get from(): number {
    return this.db.getMeta<number>("history_from") ?? 0;
  }

  /** It never goes back: what gave way may be deleted. */
  set from(at: number) {
    this.db.setMeta("history_from", Math.max(at, this.from));
  }

  /** Whether the version that this change replaced gave way. One that a delete removed stays as long as the log has the delete. */
  private gaveWay(by: { at: number; item: LogItem } | null, from: number): boolean {
    return by !== null && by.at < from && by.item.o !== "delete";
  }

  append(ns: string, r: LogRecord): void {
    const [items, signs] = [partsOf(r.items), r.signs?.length ? partsOf(r.signs) : []];
    for (let part = 0; part < Math.max(items.length, signs.length); part++) {
      this.db.run(
        "INSERT INTO log (ns, seq, part, at, writer, writer_name, message, items, signs) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
        ns,
        r.seq,
        part,
        r.at,
        r.writer,
        r.writerName,
        r.message,
        items[part] ?? "[]",
        signs[part] ?? null,
      );
    }
  }

  private rowsToRecords(rows: LogRow[]): LogRecord[] {
    const out: LogRecord[] = [];
    for (const row of rows) {
      const items = JSON.parse(row.items) as LogItem[];
      const signs = row.signs ? (JSON.parse(row.signs) as LogSign[]) : [];
      const last = out[out.length - 1];
      if (last !== undefined && last.seq === row.seq) {
        last.items.push(...items);
        last.signs!.push(...signs);
      } else out.push({ seq: row.seq, at: row.at, writer: row.writer, writerName: row.writer_name, message: row.message, items, signs });
    }
    return out;
  }

  /** When the commit after `seq` was made; null when there is none, or the log no longer reaches back to it. */
  nextAt(ns: string, seq: number): number | null {
    const next = this.db.one<{ seq: number; at: number }>("SELECT seq, at FROM log WHERE ns = ? AND seq > ? ORDER BY seq, part LIMIT 1", ns, seq);
    return next?.seq === seq + 1 ? next.at : null;
  }

  /** Oldest retained seq (head + 1 when the log is empty). */
  oldestSeq(ns: string, head: number): number {
    return this.db.one<{ s: number | null }>("SELECT min(seq) AS s FROM log WHERE ns = ?", ns)?.s ?? head + 1;
  }

  /** Whether a commit after `since` changed a path of those that `about` names, or the log no longer reaches back to it. */
  changedSince(ns: string, since: number, about: (path: string) => boolean): boolean {
    let last = since;
    for (const r of this.db.each<{ seq: number; items: string }>("SELECT seq, items FROM log WHERE ns = ? AND seq > ? ORDER BY seq, part", ns, since)) {
      if (r.seq > last + 1 || (JSON.parse(r.items) as LogItem[]).some((i) => about(i.p))) return true;
      last = r.seq;
    }
    return false;
  }

  /** Whether the commit `seq` changed a path of those that `about` names. */
  touches(ns: string, seq: number, about: (path: string) => boolean): boolean {
    return this.db.all<{ items: string }>("SELECT items FROM log WHERE ns = ? AND seq = ?", ns, seq).some((r) => (JSON.parse(r.items) as LogItem[]).some((i) => about(i.p)));
  }

  /** Records with seq > since, stopping at roughly `maxBytes` of items or `limit` records. */
  after(ns: string, since: number, limit: number, maxBytes: number): { records: LogRecord[]; more: boolean } {
    const rows = this.db.all<LogRow>(
      "SELECT seq, part, at, writer, writer_name, message, items, signs FROM log WHERE ns = ? AND seq > ? ORDER BY seq, part LIMIT ?",
      ns,
      since,
      limit * 4 + 4,
    );
    const picked: LogRow[] = [];
    let bytes = 0;
    let seqs = 0;
    let lastSeq = -1;
    for (const row of rows) {
      const size = row.items.length + (row.signs?.length ?? 0);
      if (row.seq !== lastSeq) {
        if (seqs >= limit || (seqs > 0 && bytes + size > maxBytes)) break;
        seqs++;
        lastSeq = row.seq;
      }
      picked.push(row);
      bytes += size;
    }
    const records = this.rowsToRecords(picked);
    const more = this.db.one("SELECT 1 AS x FROM log WHERE ns = ? AND seq > ? LIMIT 1", ns, lastSeq === -1 ? since : lastSeq) !== null;
    return { records, more };
  }

  /** Feed shape (state.md §6). */
  static toChangeRecord(r: LogRecord): ChangeRecord {
    return {
      seq: r.seq,
      committedAt: r.at,
      deviceId: r.writer,
      deviceName: r.writerName,
      message: r.message,
      items: [
        ...r.items.map((i): ChangeItem => ({ path: i.p, op: i.o, entry: i.e, movedFrom: i.m, ...(i.s && { signed: i.s }) })),
        ...(r.signs ?? []).map(({ p, e, s }): ChangeItem => ({ path: p, op: e === null ? "delete" : e.kind === "dir" ? "mkdir" : "put", entry: e, movedFrom: null, ...(e === null && { signed: s }) })),
      ],
    };
  }

  /** Rows (newest first) whose items mention `needle` as a JSON string (a cheap SQL prefilter). */
  private scan(ns: string, needle: string | null, beforeSeq: number, batch: number): LogRecord[] {
    const rows =
      needle === null
        ? this.db.all<LogRow>(
            "SELECT seq, part, at, writer, writer_name, message, items FROM log WHERE ns = ? AND seq < ? ORDER BY seq DESC, part LIMIT ?",
            ns,
            beforeSeq,
            batch,
          )
        : this.db.all<LogRow>(
            "SELECT seq, part, at, writer, writer_name, message, items FROM log WHERE ns = ? AND seq < ? AND instr(items, ?) > 0 ORDER BY seq DESC, part LIMIT ?",
            ns,
            beforeSeq,
            needle,
            batch,
          );
    const records = this.rowsToRecords(rows);
    // A full batch may end inside a multi-part record: drop that record, the next scan starts at its seq.
    if (rows.length === batch && records.length > 1) records.pop();
    return records;
  }

  /** History of one path, newest first (state.md §7.1), at most `versionsMax` versions overall. */
  history(ns: string, path: string, beforeSeq: number, limit: number): { versions: HistoryVersion[]; nextBeforeSeq: number | null } {
    const cap = this.versionsMax(ns, path);
    const needle = `"p":${JSON.stringify(path)}`;
    const versions: HistoryVersion[] = [];
    const newer = this.db.one<{ n: number }>(
      "SELECT count(DISTINCT seq) AS n FROM log WHERE ns = ? AND seq >= ? AND instr(items, ?) > 0",
      ns,
      beforeSeq,
      needle,
    )!.n;
    const from = this.from;
    let before = beforeSeq;
    let more = false;
    // The rows met so far, listed or not, and the change that replaced the next one.
    let rows = 0;
    let by = from === 0 || newer === 0 ? null : this.firstAfter(ns, path, beforeSeq - 1);
    outer: for (;;) {
      const records = this.scan(ns, needle, before, 64);
      if (records.length === 0) break;
      for (const r of records) {
        before = r.seq;
        const items = r.items.filter((i) => i.p === path);
        for (const i of items) {
          if (newer + rows >= cap) break outer;
          // A delete has no contents: it says why the version below it is the last one.
          const listed = i.e === null || !this.gaveWay(by, from);
          if (listed && versions.length >= limit) {
            more = true;
            break outer;
          }
          rows++;
          if (!listed) continue;
          versions.push({
            seq: r.seq,
            op: i.h,
            entry: withoutChunks(i.e),
            deviceId: r.writer,
            deviceName: r.writerName,
            committedAt: r.at,
            message: r.message,
            ...(i.s && { signed: i.s }),
          });
        }
        if (items.length > 0) by = { seq: r.seq, at: r.at, item: items[0]! };
      }
    }
    // state.md §7.2 (D-333): the version the path had before its oldest retained change is still stored, as the earlier
    // entry of that change, and can be read and restored. It is the last row, after every retained change.
    const oldest = more ? null : this.firstAfter(ns, path, 0);
    const earlier = this.gaveWay(oldest, from) ? null : (oldest?.item.v ?? null);
    if (earlier !== null && earlier.version < beforeSeq && newer + rows < cap) {
      if (versions.length < limit) {
        versions.push({
          seq: earlier.version,
          op: earlier.kind === "dir" ? "mkdir" : "put",
          entry: withoutChunks(earlier),
          deviceId: earlier.deviceId,
          deviceName: earlier.deviceName,
          committedAt: earlier.committedAt,
          message: null,
        });
      } else more = true;
    }
    const last = versions[versions.length - 1];
    return { versions, nextBeforeSeq: more && last !== undefined ? last.seq : null };
  }

  /**
   * state.md §7.2: a version that gave way, or that has `versionsMax` newer versions of its path (B1 M8), is neither
   * listed nor restorable, and GC does not keep its blobs. `e.version` is the commit that wrote it.
   */
  hidden(ns: string, head: number, e: Entry): boolean {
    const from = this.from;
    return this.beyond(ns, head, e) || (from > 0 && this.gaveWay(this.firstAfter(ns, e.path, e.version), from));
  }

  beyond(ns: string, head: number, e: Entry): boolean {
    const cap = this.versionsMax(ns, e.path);
    if (head - e.version < cap) return false;
    const needle = `"p":${JSON.stringify(e.path)}`;
    return this.db.one<{ n: number }>("SELECT count(DISTINCT seq) AS n FROM log WHERE ns = ? AND seq > ? AND instr(items, ?) > 0", ns, e.version, needle)!.n >= cap;
  }

  /**
   * GC marking (state.md §7.4): adds the blob ids of every version that is not hidden (see `hidden`) to `refs`, and
   * those of the hidden ones to `released`, each with the time of the last commit that named it in one.
   */
  liveRefs(refs: Set<string>, released: Map<string, number>): void {
    const { from } = this;
    this.eachVersion((e, beyond, replacedAt) => {
      for (const c of e.chunks ?? []) {
        if (!beyond && replacedAt >= from) refs.add(c.sha256);
        else if (!refs.has(c.sha256)) released.set(c.sha256, Math.max(released.get(c.sha256) ?? 0, e.committedAt));
      }
    });
  }

  /**
   * Every version that the log names, some of them twice: whether it has `versionsMax` newer ones, and when it was
   * replaced. That is Infinity for a current one, and for one that a delete removed: neither gives way (D-808).
   */
  eachVersion(visit: (e: Entry, beyond: boolean, replacedAt: number) => void): void {
    // Newest first per namespace: `seen` counts the commits of each path met so far. The whole log can be larger than the
    // object's memory, so it is read row by row, along its key backwards: any other order would make SQLite sort it.
    const seen = new Map<string, { commits: number; seq: number; replacedAt: number; next: number }>();
    for (const r of this.db.each<{ ns: string; seq: number; at: number; items: string }>("SELECT ns, seq, at, items FROM log ORDER BY ns DESC, seq DESC, part DESC")) {
      for (const i of JSON.parse(r.items) as LogItem[]) {
        const key = `${r.ns}\n${i.p}`;
        const c = seen.get(key) ?? { commits: 0, seq: -1, replacedAt: Infinity, next: Infinity };
        if (c.seq !== r.seq) {
          c.commits += 1;
          c.seq = r.seq;
          c.replacedAt = c.next;
          c.next = r.at;
          seen.set(key, c);
        }
        if (i.o === "delete") c.next = Infinity;
        const newer = c.commits - 1;
        const cap = this.versionsMax(r.ns, i.p);
        if (i.e !== null) visit(i.e, newer >= cap, c.replacedAt);
        // `v` is the version before this commit: one rank older.
        if (i.v !== null) visit(i.v, newer + 1 >= cap, i.o === "delete" ? Infinity : r.at);
      }
    }
  }

  /** The first retained item of `path` in a commit after `seq`, with that commit's seq and time. */
  private firstAfter(ns: string, path: string, seq: number): { seq: number; at: number; item: LogItem } | null {
    const rows = this.db.all<LogRow>(
      "SELECT seq, part, at, writer, writer_name, message, items FROM log WHERE ns = ? AND seq > ? AND instr(items, ?) > 0 ORDER BY seq, part LIMIT 16",
      ns,
      seq,
      `"p":${JSON.stringify(path)}`,
    );
    for (const r of this.rowsToRecords(rows)) {
      const item = r.items.find((i) => i.p === path);
      if (item !== undefined) return { seq: r.seq, at: r.at, item };
    }
    return null;
  }

  /**
   * The entry at `path` right after commit `seq` (with chunks), or null when absent then. `current` is today's entry.
   * Undefined when `seq` is older than the retained log and the answer cannot be known.
   */
  stateAt(ns: string, path: string, seq: number, current: Entry | null, oldestSeq: number): Entry | null | undefined {
    const needle = `"p":${JSON.stringify(path)}`;
    const latest = this.db.all<LogRow>(
      "SELECT seq, part, at, writer, writer_name, message, items FROM log WHERE ns = ? AND seq <= ? AND instr(items, ?) > 0 ORDER BY seq DESC, part LIMIT 16",
      ns,
      seq,
      needle,
    );
    for (const r of this.rowsToRecords(latest)) {
      const hits = r.items.filter((i) => i.p === path);
      const last = hits[hits.length - 1];
      if (last !== undefined) return last.e;
    }
    const next = this.firstAfter(ns, path, seq);
    if (next !== null) {
      // Every commit after `seq` is retained: the entry this change replaced is the answer.
      if (seq + 1 >= oldestSeq) return next.item.v;
      // Commits between `seq` and this change were pruned. The entry it replaced still answers when it was written at
      // or before `seq`: the change itself shows that nothing touched the path in between (state.md §7.2).
      return next.item.v !== null && next.item.v.version <= seq ? next.item.v : undefined;
    }
    return seq + 1 < oldestSeq && current !== null && current.version > seq ? undefined : current;
  }

  /**
   * The seq of the delete that removed the entry which stood at `path` right after commit `seq`. Null when the path
   * was absent then, when it was written again before it was deleted, or when the retained log cannot tell.
   */
  removedAt(ns: string, path: string, seq: number, oldestSeq: number): number | null {
    const next = this.firstAfter(ns, path, seq);
    if (next === null || next.item.o !== "delete" || next.item.v === null) return null;
    return seq + 1 >= oldestSeq || next.item.v.version <= seq ? next.seq : null;
  }

  /**
   * Every path under `root` as it was right after `seq`, from today's entries rolled back through newer commits, but for
   * the versions that gave way.
   */
  subtreeAt(ns: string, root: string, seq: number, current: Entry[]): Map<string, Entry> {
    const { from } = this;
    const state = new Map<string, Entry>();
    for (const e of current) if (inSubtree(root, e.path)) state.set(e.path, e);
    let before = Number.MAX_SAFE_INTEGER;
    for (;;) {
      const records = this.scan(ns, null, before, 64).filter((r) => r.seq > seq);
      if (records.length === 0) break;
      for (const r of records) {
        before = r.seq;
        for (let k = r.items.length - 1; k >= 0; k--) {
          const i = r.items[k]!;
          if (!inSubtree(root, i.p)) continue;
          if (i.v === null || this.gaveWay({ at: r.at, item: i }, from)) state.delete(i.p);
          else state.set(i.p, i.v);
        }
      }
      if (before <= seq + 1) break;
    }
    return state;
  }

  /** Paths whose latest log record is a delete (state.md §7.3), newest first. `leftOut`: it is current, or the caller does not see it. */
  deleted(ns: string, prefix: string, leftOut: (p: string, last: Entry) => boolean, cursor: string | null, limit: number, chunks = false): { items: DeletedItem[]; nextCursor: string | null } {
    const seen = new Set<string>();
    const out: (DeletedItem & { key: string })[] = [];
    let before = Number.MAX_SAFE_INTEGER;
    for (;;) {
      const records = this.scan(ns, null, before, 64);
      if (records.length === 0) break;
      for (const r of records) {
        before = r.seq;
        for (let k = r.items.length - 1; k >= 0; k--) {
          const i = r.items[k]!;
          if (seen.has(i.p)) continue;
          seen.add(i.p);
          if (i.o !== "delete" || i.v === null || (prefix !== "" && !inSubtree(prefix, i.p)) || leftOut(i.p, i.v)) continue;
          out.push({ key: `${String(r.seq).padStart(16, "0")}\n${i.p}`, path: i.p, deletedSeq: r.seq, deletedAt: r.at, deviceName: r.writerName, lastEntry: chunks ? i.v : withoutChunks(i.v)!, ...(i.s && { signed: i.s }) });
        }
      }
    }
    out.sort((a, b) => b.deletedSeq - a.deletedSeq || cmpCodePoints(a.path, b.path));
    const start = cursor === null ? 0 : out.findIndex((x) => x.key === cursor) + 1;
    const page = out.slice(start, start + limit);
    const more = start + limit < out.length;
    return { items: page.map(({ key: _k, ...rest }) => rest), nextCursor: more ? page[page.length - 1]!.key : null };
  }

  /** Every retained item of `paths` and their subtrees is removed (purge, files-api.md §8.9). Returns the count. */
  purgePaths(ns: string, roots: string[]): { versions: number; entries: Entry[] } {
    const removed: Entry[] = [];
    let versions = 0;
    const rows = this.db.all<LogRow>("SELECT seq, part, at, writer, writer_name, message, items FROM log WHERE ns = ?", ns);
    for (const row of rows) {
      const items = JSON.parse(row.items) as LogItem[];
      const kept = items.filter((i) => {
        const hit = roots.some((root) => inSubtree(root, i.p) || (i.m !== null && inSubtree(root, i.m)));
        if (hit) {
          versions++;
          if (i.e !== null) removed.push(i.e);
          if (i.v !== null) removed.push(i.v);
        }
        return !hit;
      });
      if (kept.length === items.length) continue;
      this.db.run("UPDATE log SET items = ? WHERE ns = ? AND seq = ? AND part = ?", JSON.stringify(kept), ns, row.seq, row.part);
    }
    return { versions, entries: removed };
  }

  /** What `prune` would drop at `cutoffAt`: the history entries (one for each changed path of a commit) and the time of the oldest. */
  olderThan(ns: string, cutoffAt: number): { versions: number; oldestAt: number } {
    const r = this.db.one<{ n: number | null; oldest: number | null }>("SELECT sum(json_array_length(items)) AS n, min(at) AS oldest FROM log WHERE ns = ? AND at < ?", ns, cutoffAt);
    return { versions: r?.n ?? 0, oldestAt: r?.oldest ?? cutoffAt };
  }

  /** Drops records older than `cutoffAt` (state.md §7.2). */
  prune(ns: string, cutoffAt: number): number {
    return this.db.run("DELETE FROM log WHERE ns = ? AND at < ?", ns, cutoffAt);
  }
}
