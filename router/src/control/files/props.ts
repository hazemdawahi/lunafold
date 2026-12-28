// WebDAV dead properties and `seen` records (webdav.md §4, §6, §12; files-api.md §3.3 caps).
import { DEFAULTS } from "../../../../contracts/ts/src/index.ts";
import type { DeadProp, PropPatchOp, PropPatchResult } from "../../../../contracts/ts/src/files-service.ts";
import { utf8Bytes } from "../../lib/json.ts";
import type { Db } from "../db.ts";
import { inSubtree } from "./tree.ts";

const propBytes = (list: DeadProp[]) => list.reduce((s, d) => s + utf8Bytes(d.ns) + utf8Bytes(d.name) + utf8Bytes(d.valueXml), 0);

export class Props {
  constructor(private readonly db: Db) {}

  get(ns: string, path: string): DeadProp[] {
    const row = this.db.one<{ data: string }>("SELECT data FROM prop WHERE ns = ? AND path = ?", ns, path);
    return row === null ? [] : (JSON.parse(row.data) as DeadProp[]);
  }

  /** All or nothing (webdav.md §4.2): the first failing op gets 403/507, the others 424. */
  patch(ns: string, path: string, ops: PropPatchOp[]): PropPatchResult {
    const working = this.get(ns, path);
    const before = propBytes(working);
    const names = ops.map((o) => (o.op === "set" ? { ns: o.prop.ns, name: o.prop.name } : { ns: o.ns, name: o.name }));
    let failed: { index: number; status: 403 | 507 } | null = null;
    const spaceTotal = this.db.one<{ n: number | null }>("SELECT sum(bytes) AS n FROM prop WHERE ns = ?", ns)?.n ?? 0;
    for (const [index, op] of ops.entries()) {
      const id = names[index]!;
      if (id.ns === "DAV:") {
        failed = { index, status: 403 };
        break;
      }
      const at = working.findIndex((d) => d.ns === id.ns && d.name === id.name);
      if (op.op === "remove") {
        if (at >= 0) working.splice(at, 1);
        continue;
      }
      if (at >= 0) working[at] = structuredClone(op.prop);
      else working.push(structuredClone(op.prop));
      const total = propBytes(working);
      if (
        working.length > DEFAULTS.webdavDeadPropsMax ||
        utf8Bytes(op.prop.valueXml) > DEFAULTS.webdavDeadPropValueMaxBytes ||
        total > DEFAULTS.webdavDeadPropsTotalMaxBytes ||
        spaceTotal - before + total > DEFAULTS.webdavDeadPropsSpaceMaxBytes
      ) {
        failed = { index, status: 507 };
        break;
      }
    }
    if (failed !== null) {
      const f = failed;
      return { ok: false, results: names.map((id, i) => ({ ...id, status: i === f.index ? f.status : (424 as const) })) };
    }
    this.put(ns, path, working);
    return { ok: true, results: names.map((id) => ({ ...id, status: 200 as const })) };
  }

  private put(ns: string, path: string, list: DeadProp[]): void {
    if (list.length === 0) this.db.run("DELETE FROM prop WHERE ns = ? AND path = ?", ns, path);
    else
      this.db.run(
        "INSERT INTO prop (ns, path, data, bytes) VALUES (?, ?, ?, ?) ON CONFLICT (ns, path) DO UPDATE SET data = excluded.data, bytes = excluded.bytes",
        ns,
        path,
        JSON.stringify(list),
        propBytes(list),
      );
  }

  /** Props of `root` and its subtree. */
  private subtree(ns: string, root: string): { path: string; data: DeadProp[] }[] {
    const rows =
      root === ""
        ? this.db.all<{ path: string; data: string }>("SELECT path, data FROM prop WHERE ns = ?", ns)
        : this.db.all<{ path: string; data: string }>(
            // Two searches (D-1127): as one with OR, SQLite reads every row of the namespace.
            "SELECT path, data FROM prop WHERE ns = ? AND path = ? UNION ALL SELECT path, data FROM prop WHERE ns = ? AND path >= ? AND path < ?",
            ns,
            root,
            ns,
            root + "/",
            root + "0",
          );
    return rows.filter((r) => inSubtree(root, r.path)).map((r) => ({ path: r.path, data: JSON.parse(r.data) as DeadProp[] }));
  }

  /** move/copy carry dead properties; deletes drop them (webdav.md §12.3). */
  moveOrCopy(ns: string, from: string, to: string, move: boolean): void {
    for (const r of this.subtree(ns, from)) {
      this.put(ns, to + r.path.slice(from.length), r.data);
      if (move) this.put(ns, r.path, []);
    }
  }

  dropSubtree(ns: string, root: string): void {
    for (const r of this.subtree(ns, root)) this.put(ns, r.path, []);
  }

  // -- seen (implied base, webdav.md §6) --------------------------------------------------------

  recordSeen(principalId: string, ns: string, path: string, etag: string, at: number): void {
    this.db.run(
      "INSERT INTO seen (k, etag, at) VALUES (?, ?, ?) ON CONFLICT (k) DO UPDATE SET etag = excluded.etag, at = excluded.at",
      `${principalId}\n${ns}\n${path}`,
      etag,
      at,
    );
  }

  seen(principalId: string, ns: string, path: string, at: number): string | null {
    const row = this.db.one<{ etag: string; at: number }>("SELECT etag, at FROM seen WHERE k = ?", `${principalId}\n${ns}\n${path}`);
    return row !== null && at - row.at < DEFAULTS.webdavSeenTtlMs ? row.etag : null;
  }

  dropSeenOf(principalId: string): void {
    this.db.run("DELETE FROM seen WHERE k >= ? AND k < ?", `${principalId}\n`, `${principalId}\u000b`);
  }

  pruneSeen(at: number): void {
    this.db.run("DELETE FROM seen WHERE at <= ?", at - DEFAULTS.webdavSeenTtlMs);
  }
}
