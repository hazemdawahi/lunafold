// The tables of big files (data-moves.md §4.1). No table has the secret of a transfer.
import type { Db } from "../db.ts";

/**
 * `data_page`: the records of a workspace, many in a row, as they were when the row `upto` of its log was written. `data_log`:
 * what each message changed since, one row for each, in slots that are used again. `data_want`: what was asked for on a device,
 * by the owner or by that server. `data_move`: a transfer that runs for a while. `data_out`: the bytes that left a server in a
 * month, without those of transfers that still run. `data_held`: many deletes that wait for the owner, or that he refused.
 * `data_lost`: what a laptop's changes took from others lately. `data_device`: the last report of a device. `data_pace`: when
 * the last result of a folder came home. `data_use`: the servers that the owner picked for a project: `project` is its id, and
 * `root` where it was then, which counts when it is no project. `data_start`: the devices that run commands of a project, in
 * the same words, the computer that asked, and when it asked first (jobs.md §13). `data_forgot`: the highest version that a
 * record of a workspace had when it was forgotten.
 */
export const DATA_SQL = `
CREATE TABLE IF NOT EXISTS data_page (space TEXT NOT NULL, n INTEGER NOT NULL, upto INTEGER NOT NULL, data TEXT NOT NULL, PRIMARY KEY (space, n)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS data_log (space TEXT NOT NULL, slot INTEGER NOT NULL, n INTEGER NOT NULL, data TEXT NOT NULL, PRIMARY KEY (space, slot)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS data_want (space TEXT NOT NULL, path TEXT NOT NULL, device TEXT NOT NULL, owner INTEGER NOT NULL, at INTEGER NOT NULL, PRIMARY KEY (space, path, device, owner)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS data_move (id TEXT PRIMARY KEY, data TEXT NOT NULL) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS data_out (device TEXT NOT NULL, month TEXT NOT NULL, bytes INTEGER NOT NULL, PRIMARY KEY (device, month)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS data_held (space TEXT NOT NULL, path TEXT NOT NULL, device TEXT NOT NULL, id TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY (space, path, device)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS data_lost (space TEXT NOT NULL, device TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY (space, device)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS data_device (device TEXT PRIMARY KEY, data TEXT NOT NULL) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS data_pace (space TEXT NOT NULL, path TEXT NOT NULL, device TEXT NOT NULL, kind TEXT NOT NULL, at INTEGER NOT NULL, PRIMARY KEY (space, path, device, kind)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS data_use (space TEXT NOT NULL, project TEXT NOT NULL, root TEXT NOT NULL, device TEXT NOT NULL, PRIMARY KEY (space, project, root, device)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS data_start (space TEXT NOT NULL, project TEXT NOT NULL, root TEXT NOT NULL, device TEXT NOT NULL, "by" TEXT NOT NULL, since INTEGER NOT NULL, PRIMARY KEY (space, project, root, device, "by")) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS data_forgot (space TEXT PRIMARY KEY, version INTEGER NOT NULL) WITHOUT ROWID;
`;

/** Makes only what is missing: on a day whose free rows are used up, also a CREATE for a table that is there is refused (D-504). */
export function migrateData(db: Db): void {
  const made = new Set(db.all<{ name: string }>("SELECT name FROM sqlite_master WHERE type = 'table'").map((r) => r.name));
  for (const [sql, name] of DATA_SQL.matchAll(/CREATE TABLE IF NOT EXISTS (\w+)[^;]*/g)) if (!made.has(name!)) db.run(sql);
}
