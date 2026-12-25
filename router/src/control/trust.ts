// Folder trust (agents.md §3.9, files-api.md §10.3, D-344 to D-349): per (space, folder, agent kind, kind of device) the
// items of a folder's own files that the owner trusted with a fresh passkey (`tap`), that the agent itself trusts on a
// laptop (`claude`), or that a session started with (`start`). The device decides on its own disk; the router keeps the
// records, sends their digests with `session.create` and `lease.granted`, and shows names and counts only.
import { DEFAULTS, TRUST_GROUPS, type FolderTrust, type TrustCard, type TrustCardChange, type TrustCardGroup, type TrustGrant, type TrustGroup, type TrustItem } from "../../../contracts/ts/src/index.ts";
import { validatePath } from "../../../contracts/ts/src/files-service.ts";
import { isRecord } from "../lib/json.ts";
import { sha256HexSync } from "../lib/sha256.ts";
import type { Db } from "./db.ts";

export type TrustSource = "tap" | "claude" | "start";
/** The kind of device whose list a record is: a laptop takes only what a laptop listed, a machine both (D-349). */
export type ListedBy = "laptop" | "machine";

const DIGEST = /^[0-9a-f]{64}$/;

/** A device's list (`session.create_failed {trust_required}` details, `session.trust_needed`, a registration); null when malformed. */
export function parseFolderTrust(v: unknown): FolderTrust | null {
  if (!isRecord(v) || !Array.isArray(v["items"]) || typeof v["agentTrusted"] !== "boolean") return null;
  const items: TrustItem[] = [];
  for (const it of v["items"].slice(0, DEFAULTS.trustItemsMax)) {
    if (!isRecord(it)) return null;
    const { group, name, digest, root } = it;
    if (typeof group !== "string" || typeof name !== "string" || name.length < 1 || typeof digest !== "string" || !DIGEST.test(digest)) return null;
    // An item of a group that only a newer device knows counts under `more`: the owner sees it, and its digest is trusted.
    if (!(TRUST_GROUPS as readonly string[]).includes(group)) items.push({ group: "more", name: "1", digest });
    else items.push({ group: group as TrustGroup, name: Array.from(name).slice(0, DEFAULTS.trustNameMaxChars).join(""), digest, ...(group === "values" && isRoot(root) ? { root } : {}) });
  }
  return { items, agentTrusted: v["agentTrusted"] };
}

/** The project's folder of a `values` item; without one that is a path the card says nothing more about it. */
function isRoot(root: unknown): root is string {
  if (typeof root !== "string") return false;
  try {
    validatePath(root, true);
    return true;
  } catch {
    return false;
  }
}

/**
 * The digest of a machine's item of group `values` (values.md §5.6), as Go's `TrustDigest` makes it: Go's JSON writes
 * U+2028 and U+2029 as escapes.
 */
export function valuesDigest(spaceId: string, root: string, deviceId: string, sealKey: string): string {
  const text = JSON.stringify(["values", root, "values", [spaceId, deviceId, sealKey]]);
  return sha256HexSync(text.replace(/[\u2028\u2029]/g, (c) => `\\u${c.charCodeAt(0).toString(16)}`));
}

const hashOf = (items: TrustItem[]): string => sha256HexSync(items.map((i) => i.digest).sort().join("\n"));

/** Whether `dir` is `cwd` or one of its parents, "" being the space's own folder. */
const holds = (dir: string, cwd: string): boolean => dir === "" || dir === cwd || cwd.startsWith(`${dir}/`);
/** A server's own items, of values and of packages, count whatever agent they were listed for (D-782, D-791). */
const forEveryAgent = (i: TrustItem): boolean => i.group === "values" || i.group === "setup";
const named = (i: { group: string; name: string }): string => `${i.group}\u0000${i.name}`;

export class FolderTrustRecords {
  constructor(private readonly db: Db) {}

  /** auth.md §6: after a recovery the owner is asked again. */
  forget(): void {
    this.db.run("DELETE FROM folder_trust");
  }

  /**
   * The records that count for a device: those of `cwd` and its parents (near) and the others of the space, newest first.
   * Of another agent's records only the server's own items count.
   */
  private records(space: string, cwd: string, kind: string, by: ListedBy): { near: TrustItem[][]; far: TrustItem[][] } {
    const near: TrustItem[][] = [];
    const far: TrustItem[][] = [];
    const rows = this.db.all<{ cwd: string; kind: string; items: string }>("SELECT cwd, kind, items FROM folder_trust WHERE space = ? AND device IN ('laptop', ?) ORDER BY at DESC", space, by);
    for (const r of rows) {
      const items = JSON.parse(r.items) as TrustItem[];
      if (r.kind === kind) (holds(r.cwd, cwd) ? near : far).push(items);
      else if (items.some(forEveryAgent)) far.push(items.filter(forEveryAgent));
    }
    return { near, far };
  }

  /**
   * `trust` of `session.create` and `lease.granted`: the digests of the whole space, since a digest names the folder of
   * its file, those of the session's folder and its parents first; undefined with no record at all.
   */
  grant(space: string, cwd: string, kind: string, to: ListedBy): TrustGrant | undefined {
    const { near, far } = this.records(space, cwd, kind, to);
    if (near.length + far.length === 0) return undefined;
    // The server's own first: one that the limit cut off would be asked again at every start.
    const all = [...near, ...far].flat();
    const items = new Set([...all.filter(forEveryAgent), ...all].map((i) => i.digest));
    return { items: [...items].slice(0, DEFAULTS.trustGrantItemsMax), known: near.length > 0 };
  }

  /**
   * Merges a list into the record of exactly `cwd`: the newest first, at most `trustItemsMax`. An empty list is a record
   * too: the folder is known, so what comes later is new there. False when nothing changed.
   */
  record(space: string, cwd: string, kind: string, by: ListedBy, items: TrustItem[], source: TrustSource, at: number): boolean {
    const old = this.db.one<{ items: string; hash: string }>("SELECT items, hash FROM folder_trust WHERE space = ? AND cwd = ? AND kind = ? AND device = ?", space, cwd, kind, by);
    const seen = new Set<string>();
    const merged = [...items, ...(old === null ? [] : (JSON.parse(old.items) as TrustItem[]))].filter((i) => !seen.has(i.digest) && seen.add(i.digest)).slice(0, DEFAULTS.trustItemsMax);
    const hash = hashOf(merged);
    if (old?.hash === hash) return false;
    this.db.run(
      "INSERT INTO folder_trust (space, cwd, kind, device, items, hash, source, at) VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (space, cwd, kind, device) DO UPDATE SET items = excluded.items, hash = excluded.hash, source = excluded.source, at = excluded.at",
      space,
      cwd,
      kind,
      by,
      JSON.stringify(merged),
      hash,
      source,
      at,
    );
    return true;
  }

  /** Forgets that these items of group `values` were decided, so the next start on their machine asks (values.md §5.3, §5.4). */
  forgetValues(which: (space: string, item: TrustItem) => boolean): void {
    for (const r of this.db.all<{ space: string; cwd: string; kind: string; device: string; items: string }>(`SELECT space, cwd, kind, device, items FROM folder_trust WHERE items LIKE '%"group":"values"%'`)) {
      const items = JSON.parse(r.items) as TrustItem[];
      const left = items.filter((i) => i.group !== "values" || !which(r.space, i));
      if (left.length === items.length) continue;
      this.db.run("UPDATE folder_trust SET items = ?, hash = ? WHERE space = ? AND cwd = ? AND kind = ? AND device = ?", JSON.stringify(left), hashOf(left), r.space, r.cwd, r.kind, r.device);
    }
  }

  /**
   * files-api.md §10.3: what of a device's list nobody trusted yet, per group (counts and names), and where the folder
   * has a record, what of it was added or changed since, by name. Never a digest or a value.
   */
  card(space: string, cwd: string, kind: string, by: ListedBy, list: TrustItem[], listedAt: number): TrustCard {
    const { near, far } = this.records(space, cwd, kind, by);
    const held = new Set([...near, ...far].flat().map((i) => i.digest));
    const items = list.filter((i) => !held.has(i.digest));
    const groups: TrustCardGroup[] = [];
    for (const group of TRUST_GROUPS) {
      const of = items.filter((i) => i.group === group);
      if (of.length === 0) continue;
      if (group === "more") groups.push({ group, count: of.reduce((n, i) => n + (Number.parseInt(i.name, 10) || 1), 0), names: [] });
      else groups.push({ group, count: of.length, names: [...new Set(of.map((i) => i.name))] });
    }
    const changes = new Map<string, TrustCardChange>();
    if (near.length > 0) {
      const before = new Set(near.flat().map(named));
      for (const i of items) changes.set(named(i), { group: i.group, name: i.name, change: before.has(named(i)) ? "changed" : "added" });
    }
    return { spaceId: space, cwd, listedAt, groups, changes: [...changes.values()] };
  }
}
