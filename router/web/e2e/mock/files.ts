import { isNeverSyncedIn, isProtectedIn, type Base, type Entry } from "../../src/contract.ts";
import { requireStepUp } from "./auth.ts";
import { isBig } from "./bigFiles.ts";
import { checkClosed } from "./keep.ts";
import type { FileRec, Namespace, State, WebSessionRec } from "./state.ts";
import { devicesOf } from "./story.ts";
import { crc32, fail, hashContent, noContent, ok, sha256Hex, ulid, type ApiReq, type Out } from "./util.ts";
import type { Viewers } from "./viewer.ts";

// Files API of the mock router (files-api.md §5, §7–§9; state.md §4.2).

const TEXT = "txt md csv tsv log json yaml yml toml ini xml html htm css js mjs ts tsx jsx py go rs java c h cpp sh rb php sql svg".split(" ");
/** Text types that are never inline (files-api.md §9.1). */
const NEVER_INLINE = new Set(["html", "htm", "svg", "xml", "js", "mjs"]);
const INLINE: Record<string, string> = {
  png: "image/png",
  jpg: "image/jpeg",
  jpeg: "image/jpeg",
  gif: "image/gif",
  webp: "image/webp",
  avif: "image/avif",
  pdf: "application/pdf",
  mp3: "audio/mpeg",
  m4a: "audio/mp4",
  wav: "audio/wav",
  mp4: "video/mp4",
  mov: "video/quicktime",
  webm: "video/webm",
};
const TYPES: Record<string, string> = { xlsx: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", zip: "application/zip", heic: "image/heic" };

function extOf(path: string): string {
  const name = path.slice(path.lastIndexOf("/") + 1);
  const i = name.lastIndexOf(".");
  return i <= 0 ? "" : name.slice(i + 1).toLowerCase();
}

function asciiFallback(name: string): string {
  return [...name].map((ch) => (/^[\x20-\x7e]$/.test(ch) && !/["\\;%]/.test(ch) ? ch : "_")).join("");
}

function disposition(kind: "inline" | "attachment", name: string): string {
  return `${kind}; filename="${asciiFallback(name)}"; filename*=UTF-8''${encodeURIComponent(name)}`;
}

function getNs(st: State, id: string): Namespace {
  const ns = st.ns.get(id);
  if (!ns) fail(404, "not_found", { namespace: id });
  return ns!;
}

const parentOf = (p: string) => (p.includes("/") ? p.slice(0, p.lastIndexOf("/")) : "");

function validPath(p: unknown): string {
  if (typeof p !== "string" || p === "" || p.startsWith("/") || p.endsWith("/") || p.split("/").some((s) => s === "" || s === "." || s === "..")) {
    fail(400, "invalid_path", { path: String(p) });
  }
  return p as string;
}

function bytesOf(st: State, e: Entry): Buffer {
  return Buffer.concat((e.chunks ?? []).map((c) => st.blobs.get(c.sha256) ?? Buffer.alloc(0)));
}

function matches(base: Base | undefined, cur: FileRec | undefined): boolean {
  if (!base) return true;
  if ("absent" in base) return !cur;
  if ("version" in base) return !!cur && cur.entry.version === base.version;
  if ("etag" in base) return !!cur && cur.entry.etag === base.etag;
  return false;
}

interface Writer {
  id: string;
  name: string;
}

function makeEntry(path: string, kind: "file" | "dir", version: number, w: Writer, fields: Partial<Entry> = {}): Entry {
  const now = Date.now();
  return {
    path,
    kind,
    version,
    size: 0,
    mtimeMs: now,
    exec: false,
    etag: null,
    deviceId: w.id,
    deviceName: w.name,
    committedAt: now,
    conflictOf: null,
    ...fields,
  } as unknown as Entry;
}

function setFile(ns: Namespace, rec: FileRec): void {
  ns.files.set(rec.entry.path, rec);
  ns.history.set(rec.entry.path, [...(ns.history.get(rec.entry.path) ?? []), rec]);
  ns.deleted.delete(rec.entry.path);
}

function removePath(ns: Namespace, path: string, seq: number, w: Writer): number {
  let n = 0;
  const at = Date.now();
  for (const [p, rec] of [...ns.files]) {
    if (p === path || p.startsWith(`${path}/`)) {
      ns.files.delete(p);
      // A row of Recently deleted for every entry the delete removed, a folder included (files-api.md §8.5).
      ns.deleted.set(p, { deletedSeq: seq, deletedAt: at, deviceName: w.name, lastEntry: rec.entry });
      n++;
    }
  }
  return n;
}

/**
 * The entries a restore of `path` at `seq` puts back, the path's own first (state.md §7.3), or null when the path did
 * not exist at `seq`. A deleted path comes back as its delete found it, for any `seq` from the version its delete
 * removed (`lastEntry.version`) to the commit before the delete (`deletedSeq - 1`); with `recursive` a deleted folder
 * brings back what that same delete removed below it, and not what an earlier commit deleted from it.
 */
function restoredState(ns: Namespace, path: string, seq: number, recursive: boolean): Entry[] | null {
  const gone = ns.files.has(path) ? undefined : ns.deleted.get(path);
  if (gone && seq >= gone.lastEntry.version && seq < gone.deletedSeq) {
    const below =
      recursive && gone.lastEntry.kind === "dir"
        ? [...ns.deleted.entries()].filter(([p, d]) => p.startsWith(`${path}/`) && d.deletedSeq === gone.deletedSeq).map(([, d]) => d.lastEntry)
        : [];
    return [gone.lastEntry, ...below.sort((a, b) => a.path.localeCompare(b.path))];
  }
  // A version from the path's history: the newest one at or before `seq`, unless a delete came after it.
  const version = (ns.history.get(path) ?? []).filter((v) => v.entry.version <= seq).at(-1);
  if (!version || (gone && gone.deletedSeq > version.entry.version && gone.deletedSeq <= seq)) return null;
  return [version.entry];
}

function ensureParents(ns: Namespace, path: string, version: number, w: Writer): void {
  const parts = path.split("/");
  for (let i = 1; i < parts.length; i++) {
    const p = parts.slice(0, i).join("/");
    const cur = ns.files.get(p);
    if (cur && cur.entry.kind !== "dir") fail(409, "parent_not_dir", { blockingPath: p });
    if (!cur) setFile(ns, { entry: makeEntry(p, "dir", version, w), bytes: null });
  }
}

/** Whether the space's path rules fold case (files-api.md §6; a space the mock does not list folds, as the default). */
function foldsCase(st: State, nsId: string): boolean {
  return st.spaces.find((s) => s.spaceId === nsId)?.caseInsensitive ?? true;
}

/**
 * The entries a change removes or creates, which the protected rules apply to (state.md §4.2 step 2, §10.4), in the
 * router's order (router/src/control/files/commit.ts checkSpaceRules): the change's own paths, the members of a delete
 * or of a move's source, the copies a move or copy creates, a replaced destination's members, then the folders
 * `autoParents` adds.
 */
function touched(ns: Namespace, c: Record<string, unknown>, autoParents: boolean): string[] {
  const members = (root: string) => [...ns.files.keys()].filter((p) => p.startsWith(`${root}/`)).sort();
  const two = c.op === "move" || c.op === "copy";
  const [from, to, path] = [c.from as string, c.to as string, c.path as string];
  let paths: string[];
  if (c.op === "delete") paths = [path, ...members(path)];
  else if (two) {
    const source = members(from);
    paths = [from, to, ...(c.op === "move" ? source : []), ...source.map((m) => to + m.slice(from.length)), ...members(to)];
  } else paths = [path];
  if (autoParents) {
    const parts = (two ? to : path).split("/");
    paths.push(...parts.slice(1).map((_, i) => parts.slice(0, i + 1).join("/")).filter((p) => !ns.files.has(p)));
  }
  return paths;
}

/** One commit: checks every change, then applies all of them under one seq (state.md §4.2). */
export function applyCommit(st: State, nsId: string, body: Record<string, unknown>, ws: WebSessionRec | null, viewers: Viewers, writer?: Writer): Out {
  const ns = getNs(st, nsId);
  const key = body.idempotencyKey;
  if (typeof key !== "string" || !/^[0-7][0-9a-hjkmnp-tv-z]{25}$/.test(key)) fail(422, "invalid_request", { field: "idempotencyKey" });
  const raw = JSON.stringify(body);
  const seen = st.commits.get(`${nsId}:${key}`);
  if (seen) {
    if (seen.body !== raw) fail(422, "idempotency_mismatch");
    return ok(seen.response);
  }
  const changes = Array.isArray(body.changes) ? (body.changes as Array<Record<string, unknown>>) : [];
  if (changes.length === 0 || changes.length > 1000) fail(422, "invalid_request", { field: "changes" });
  const options = (body.options ?? {}) as { autoParents?: boolean; allowProtected?: boolean };
  // The hub's own name for every browser (router/src/control/auth.ts).
  const w: Writer = writer ?? { id: ws?.webSessionId ?? "wss_unknown", name: "Web" };

  const ci = foldsCase(st, nsId);
  const conflicts: Array<{ path: string; expected: Base; current: Entry | null }> = [];
  for (const c of changes) {
    const paths = c.op === "move" || c.op === "copy" ? [validPath(c.from), validPath(c.to)] : [validPath(c.path)];
    checkClosed(st, nsId, paths);
    for (const p of paths) if (isNeverSyncedIn(p, ci)) fail(422, "never_synced_path", { path: p });
    if (!writer) {
      const hit = touched(ns, c, options.autoParents !== false).find((p) => isProtectedIn(p, ci));
      if (hit !== undefined) {
        if (!options.allowProtected) fail(403, "protected_path", { path: hit });
        requireStepUp(ws);
      }
    }
    if (c.op === "put") {
      for (const ch of (c.chunks as Array<{ sha256: string }>) ?? []) if (!st.blobs.has(ch.sha256)) fail(409, "blob_missing", { sha256: ch.sha256 });
      const cur = ns.files.get(c.path as string);
      const big = isBig(st, nsId, c.path as string);
      if (big || !matches(c.base as Base, cur)) conflicts.push({ path: c.path as string, expected: c.base as Base, current: cur?.entry ?? null, ...(big && { data: true }) });
    } else if (c.op === "delete" || c.op === "mkdir") {
      const cur = ns.files.get(c.path as string);
      if (!matches(c.base as Base, cur)) conflicts.push({ path: c.path as string, expected: c.base as Base, current: cur?.entry ?? null });
    } else if (c.op === "move") {
      const from = ns.files.get(c.from as string);
      const to = ns.files.get(c.to as string);
      if (!matches(c.base as Base, from)) conflicts.push({ path: c.from as string, expected: c.base as Base, current: from?.entry ?? null });
      if (!matches(c.toBase as Base, to)) conflicts.push({ path: c.to as string, expected: c.toBase as Base, current: to?.entry ?? null });
    } else fail(422, "invalid_request", { field: "op" });
  }
  if (conflicts.length) fail(409, "conflict", { conflicts }, `${conflicts[0]!.path} changed`);

  ns.seq += 1;
  const seq = ns.seq;
  const results: unknown[] = [];
  for (const c of changes) {
    if (c.op === "put") {
      const path = c.path as string;
      if (options.autoParents !== false) ensureParents(ns, path, seq, w);
      const prev = ns.files.get(path)?.entry ?? null;
      const entry = makeEntry(path, "file", seq, w, {
        size: c.size as number,
        mtimeMs: (c.mtimeMs as number) ?? Date.now(),
        exec: c.exec === true,
        chunks: c.chunks as Entry["chunks"],
        crc32: c.crc32 as string,
        contentId: c.contentId as string,
        etag: `"${c.contentId as string}"`,
        conflictOf: (c.conflictOf as Entry["conflictOf"]) ?? null,
      });
      setFile(ns, { entry, bytes: null });
      results.push({ op: "put", path, entry, previous: prev, affected: 1 });
      if (entry.conflictOf) viewers.filesConflict({ namespace: nsId, path, originalPath: entry.conflictOf.path, deviceName: w.name, at: entry.conflictOf.at });
    } else if (c.op === "mkdir") {
      const path = c.path as string;
      ensureParents(ns, path, seq, w);
      const entry = makeEntry(path, "dir", seq, w);
      setFile(ns, { entry, bytes: null });
      results.push({ op: "mkdir", path, entry, previous: null, affected: 1 });
    } else if (c.op === "delete") {
      const path = c.path as string;
      const prev = ns.files.get(path)!.entry;
      const affected = removePath(ns, path, seq, w);
      results.push({ op: "delete", path, entry: null, previous: prev, affected });
    } else if (c.op === "move") {
      const from = c.from as string;
      const to = c.to as string;
      const rec = ns.files.get(from)!;
      const prev = ns.files.get(to)?.entry ?? null;
      if (options.autoParents !== false) ensureParents(ns, to, seq, w);
      for (const [p, r] of [...ns.files]) {
        if (p !== from && !p.startsWith(`${from}/`)) continue;
        ns.files.delete(p);
        const np = to + p.slice(from.length);
        setFile(ns, { entry: { ...r.entry, path: np, version: seq, deviceId: w.id, deviceName: w.name, committedAt: Date.now(), conflictOf: null } as Entry, bytes: r.bytes });
      }
      results.push({ op: "move", path: to, entry: ns.files.get(to)!.entry, previous: prev ?? rec.entry, affected: 1 });
    }
  }
  const response = { seq, committedAt: Date.now(), results, conflictCopy: null };
  st.commits.set(`${nsId}:${key}`, { body: raw, response });
  viewers.filesChanged(nsId, seq);
  return ok(response);
}

/** A write by another device (for conflict tests). */
export function remoteWrite(st: State, nsId: string, path: string, text: string | null, viewers: Viewers): void {
  const bytes = text === null ? null : Buffer.from(text, "utf8");
  const ns = getNs(st, nsId);
  const { home } = devicesOf(st);
  if (bytes) {
    const h = hashContent(bytes);
    let off = 0;
    for (const c of h.chunks) {
      st.blobs.set(c.sha256, bytes.subarray(off, off + c.size));
      off += c.size;
    }
    const cur = ns.files.get(path);
    const change = { op: "put", path, base: cur ? { version: cur.entry.version } : { absent: true }, kind: "file", size: bytes.length, chunks: h.chunks, crc32: h.crc32, contentId: h.contentId, exec: false, mtimeMs: Date.now() };
    applyCommit(st, nsId, { idempotencyKey: ulid(), changes: [change], options: { autoParents: true } }, null, viewers, { id: home.deviceId, name: home.name });
  } else {
    const cur = ns.files.get(path);
    if (cur) applyCommit(st, nsId, { idempotencyKey: ulid(), changes: [{ op: "delete", path, base: { version: cur.entry.version } }] }, null, viewers, { id: home.deviceId, name: home.name });
  }
}

/** PKZIP, every entry stored (files-api.md §9.2). */
function zip(files: Array<{ name: string; data: Buffer }>): Buffer {
  const parts: Buffer[] = [];
  const central: Buffer[] = [];
  let offset = 0;
  for (const f of files) {
    const name = Buffer.from(f.name, "utf8");
    const crc = crc32(f.data);
    const local = Buffer.alloc(30);
    local.writeUInt32LE(0x04034b50, 0);
    local.writeUInt16LE(20, 4);
    local.writeUInt16LE(0x0800, 6);
    local.writeUInt32LE(crc, 14);
    local.writeUInt32LE(f.data.length, 18);
    local.writeUInt32LE(f.data.length, 22);
    local.writeUInt16LE(name.length, 26);
    parts.push(local, name, f.data);
    const cen = Buffer.alloc(46);
    cen.writeUInt32LE(0x02014b50, 0);
    cen.writeUInt16LE(20, 4);
    cen.writeUInt16LE(20, 6);
    cen.writeUInt16LE(0x0800, 8);
    cen.writeUInt32LE(crc, 16);
    cen.writeUInt32LE(f.data.length, 20);
    cen.writeUInt32LE(f.data.length, 24);
    cen.writeUInt16LE(name.length, 28);
    cen.writeUInt32LE(offset, 42);
    central.push(cen, name);
    offset += 30 + name.length + f.data.length;
  }
  const cd = Buffer.concat(central);
  const end = Buffer.alloc(22);
  end.writeUInt32LE(0x06054b50, 0);
  end.writeUInt16LE(files.length, 8);
  end.writeUInt16LE(files.length, 10);
  end.writeUInt32LE(cd.length, 12);
  end.writeUInt32LE(offset, 16);
  return Buffer.concat([...parts, cd, end]);
}

export function filesRoutes(st: State, r: ApiReq, ws: WebSessionRec | null, viewers: Viewers): Out | null {
  if (r.method === "POST" && r.path === "/v1/blobs/missing") {
    const list = ((r.body ?? {}) as { sha256s?: unknown }).sha256s;
    if (!Array.isArray(list) || list.length > 1000) fail(422, "invalid_request", { field: "sha256s" });
    return ok({ missing: (list as string[]).filter((h) => !st.blobs.has(h)) });
  }
  let m = /^\/v1\/blobs\/([0-9a-f]{64})$/.exec(r.path);
  if (m && r.method === "PUT") {
    if (sha256Hex(r.raw) !== m[1]) fail(422, "digest_mismatch");
    const existed = st.blobs.has(m[1]!);
    st.blobs.set(m[1]!, r.raw);
    return ok({ sha256: m[1], size: r.raw.length, existed });
  }
  if (m && r.method === "GET") {
    // A browser gets a blob only as a part of a session that names it: a picture (files-api.md §8.1, stream.md §8.7).
    const [bytes, id] = [st.blobs.get(m[1]!), r.query.get("sessionId") ?? ""];
    const named = `lunafold-blob:${m[1]}`;
    if (!bytes || ![st.events.get(id), st.sessions.get(id)?.queue].some((part) => part && JSON.stringify(part).includes(named))) return fail(404, "not_found");
    return { status: 200, headers: { "Content-Type": "application/octet-stream", ETag: `"${m[1]}"`, "Cache-Control": "private, max-age=31536000, immutable", "Content-Security-Policy": "sandbox", "X-Content-Type-Options": "nosniff" }, bytes };
  }
  m = /^\/v1\/ns\/([^/]+)\/([a-z]+)$/.exec(r.path);
  if (!m) {
    m = /^\/v1\/ns\/([^/]+)\/locks\/([^/]+)(\/refresh)?$/.exec(r.path);
    if (!m) return null;
    const ns = getNs(st, decodeURIComponent(m[1]!));
    const lock = ns.locks.find((l) => l.lockId === decodeURIComponent(m![2]!));
    if (!lock) fail(404, "not_found");
    if (m[3] && r.method === "POST") {
      lock!.expiresAt = Date.now() + lock!.timeoutS * 1000;
      return ok(lock);
    }
    if (r.method === "DELETE") {
      ns.locks = ns.locks.filter((l) => l !== lock);
      return noContent();
    }
    return null;
  }
  const nsId = decodeURIComponent(m[1]!);
  const ns = getNs(st, nsId);
  const path = r.query.get("path") ?? "";
  switch (`${r.method} ${m[2]}`) {
    case "GET entries": {
      const dir = ns.files.get(path);
      if (path && (!dir || dir.entry.kind !== "dir")) fail(404, "not_found");
      const entries = [...ns.files.values()].filter((f) => parentOf(f.entry.path) === path && f.entry.path !== path).map((f) => f.entry);
      // The hub's order is by code point, not by any language's rules.
      entries.sort((a, b) => (a.path < b.path ? -1 : 1));
      const locks = ns.locks.filter((l) => parentOf(l.path) === path || l.path === path);
      return ok({ dir: dir?.entry ?? makeEntry("", "dir", 0, { id: "router", name: "Lunafold" }), entries, locks, nextCursor: null });
    }
    case "GET entry": {
      const f = ns.files.get(path);
      if (!f) fail(404, "not_found");
      return ok(f!.entry);
    }
    case "GET file": {
      const f = ns.files.get(path);
      if (!f) fail(404, "not_found");
      if (f!.entry.kind !== "file") fail(422, "invalid_request", { field: "path", reason: "not_a_file" });
      const etag = f!.entry.etag!;
      if (r.headers["if-none-match"] === etag) return { status: 304, headers: { ETag: etag } };
      const ext = extOf(path);
      const name = path.slice(path.lastIndexOf("/") + 1);
      const text = TEXT.includes(ext);
      // auth.md §9 (SEC-18): text types always go out as text/plain, attachments included.
      const type = text ? "text/plain; charset=utf-8" : (INLINE[ext] ?? TYPES[ext] ?? "application/octet-stream");
      const inline = r.query.get("disposition") === "inline" && (text ? !NEVER_INLINE.has(ext) : INLINE[ext] !== undefined);
      const headers: Record<string, string> = {
        "Content-Type": type,
        ETag: etag,
        "Cache-Control": "private, no-cache",
        "Accept-Ranges": "bytes",
        "Content-Disposition": disposition(inline ? "inline" : "attachment", name),
        "X-Content-Type-Options": "nosniff",
        "Content-Security-Policy": inline && ext === "pdf" ? "sandbox; frame-ancestors 'self'" : "sandbox",
      };
      if (inline && ext === "pdf") headers["X-Frame-Options"] = "";
      return { status: 200, headers, bytes: bytesOf(st, f!.entry) };
    }
    case "GET zip": {
      const name = r.query.get("name") ?? "files";
      if ([...ns.hugeDirs].some((d) => path === d || path.startsWith(`${d}/`))) fail(413, "zip_too_large", { limitName: "zipMaxEntries", limit: 10000 });
      const files = [...ns.files.values()]
        .filter((f) => f.entry.kind === "file" && (path === "" || f.entry.path.startsWith(`${path}/`)))
        .map((f) => ({ name: path ? f.entry.path.slice(path.length + 1) : f.entry.path, data: bytesOf(st, f.entry) }));
      return { status: 200, headers: { "Content-Type": "application/zip", "Content-Disposition": disposition("attachment", `${name}.zip`), "Content-Security-Policy": "sandbox" }, bytes: zip(files) };
    }
    case "POST commit":
      return applyCommit(st, nsId, (r.body ?? {}) as Record<string, unknown>, ws, viewers);
    case "GET history": {
      const versions = [...(ns.history.get(path) ?? [])].reverse();
      if (versions.length === 0) fail(404, "not_found");
      return ok({
        versions: versions.map((v) => ({ seq: v.entry.version, op: v.entry.kind === "dir" ? "mkdir" : "put", entry: v.entry, deviceId: v.entry.deviceId, deviceName: v.entry.deviceName, committedAt: v.entry.committedAt, message: null })),
        nextBeforeSeq: null,
      });
    }
    case "POST restore": {
      // One commit that puts the path as it was after `seq`; its `results` say what came back (files-api.md §8.4).
      const body = (r.body ?? {}) as { path?: string; seq?: number; idempotencyKey?: string; base?: Base; recursive?: boolean };
      const at = validPath(body.path);
      const entries = restoredState(ns, at, typeof body.seq === "number" ? body.seq : -1, body.recursive === true);
      if (!entries) fail(404, "not_found", { path: at }, "the path did not exist at that seq");
      const ci = foldsCase(st, nsId);
      if (entries!.some((e) => isProtectedIn(e.path, ci))) requireStepUp(ws);
      const cur = ns.files.get(at);
      const changes = entries!
        // Below the path, an entry made again since the delete stays as it is.
        .filter((e) => e.path === at || !ns.files.has(e.path))
        .map((e) => {
          const base = e.path === at ? (body.base ?? (cur ? { version: cur.entry.version } : { absent: true })) : { absent: true };
          return e.kind === "dir"
            ? { op: "mkdir", path: e.path, base, mtimeMs: e.mtimeMs }
            : { op: "put", path: e.path, base, kind: "file", size: e.size, chunks: e.chunks, crc32: e.crc32, contentId: e.contentId, exec: e.exec, mtimeMs: e.mtimeMs };
        });
      return applyCommit(st, nsId, { idempotencyKey: body.idempotencyKey ?? ulid(), changes, options: { autoParents: true, allowProtected: true } }, ws, viewers);
    }
    case "GET deleted": {
      // Newest delete first; a folder and each entry deleted with it are rows of their own (files-api.md §8.5).
      const prefix = r.query.get("prefix") ?? "";
      const items = [...ns.deleted.entries()]
        .filter(([p]) => prefix === "" || p.startsWith(`${prefix}/`))
        .map(([p, d]) => ({ path: p, ...d }))
        .sort((a, b) => b.deletedSeq - a.deletedSeq || a.path.localeCompare(b.path));
      return ok({ items, nextCursor: null });
    }
    case "POST purge": {
      requireStepUp(ws);
      const paths = ((r.body ?? {}) as { paths?: string[] }).paths ?? [];
      let purged = 0;
      for (const p of paths) {
        purged += ns.history.get(p)?.length ?? 0;
        ns.history.delete(p);
        ns.deleted.delete(p);
      }
      ns.seq += 1;
      return ok({ purgedVersions: purged, seq: ns.seq });
    }
    case "GET conflicts":
      return ok({ items: [...ns.files.values()].filter((f) => f.entry.conflictOf).map((f) => f.entry), nextCursor: null });
    case "GET locks": {
      const prefix = r.query.get("prefix") ?? "";
      return ok({ locks: ns.locks.filter((l) => prefix === "" || l.path === prefix || l.path.startsWith(`${prefix}/`)) });
    }
    case "POST locks": {
      const body = (r.body ?? {}) as { path?: string; reason?: string; informational?: boolean; timeoutS?: number };
      const now = Date.now();
      const lock = {
        lockId: `lck_${ulid(now)}`,
        token: null,
        namespace: nsId,
        path: validPath(body.path),
        depth: 0,
        scope: "exclusive",
        kind: "advisory",
        reason: body.reason ?? "user",
        informational: body.informational === true,
        holder: { kind: "web_session", id: ws?.webSessionId ?? "", name: "Web" },
        owner: null,
        timeoutS: body.timeoutS ?? 600,
        createdAt: now,
        expiresAt: now + (body.timeoutS ?? 600) * 1000,
        lockNull: false,
        baseEtag: ns.files.get(body.path ?? "")?.entry.etag ?? null,
      };
      ns.locks.push(lock as never);
      return ok(lock, 201);
    }
    default:
      return null;
  }
}
