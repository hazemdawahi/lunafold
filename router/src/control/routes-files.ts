// Files API routes (files-api.md §5–§9): spaces, index, commits, feed, history, restore, deleted, locks, conflicts,
// guards, purge, and the plans the Worker executes for blob, download and zip bytes.
import { DEFAULTS, capsFor, type Base, type Change, type CommitRequest, type Entry } from "../../../contracts/ts/src/index.ts";
import { FilesError, validatePath, type FilesPrincipal, type LockRequest } from "../../../contracts/ts/src/files-service.ts";
import { chunkReads } from "../lib/caps.ts";
import { canonicalJson, isRecord } from "../lib/json.ts";
import { sha256Hex } from "../lib/crypto.ts";
import type { App } from "./app.ts";
import { guardsWhileOff } from "./background.ts";
import { parseBase, parseCommitRequest } from "./files/commit-validate.ts";
import { hides, shownTo, withoutChunks, type NsRow } from "./files/engine.ts";
import { checkReads, unsigned } from "./files/signed.ts";
import { cmpCodePoints, inSubtree, isAncestor, nameOf, parentOf } from "./files/tree.ts";
import { readWithin } from "./files/within.ts";
import { idemLookup, idemStore } from "./idem.ts";
import {
  bodyOf,
  DISPLAY_NAME,
  forbid,
  idemKey,
  int,
  invalid,
  isDevice,
  isWeb,
  notFound,
  optBool,
  optStr,
  pageLimit,
  queryBool,
  queryInt,
  reply,
  requireStepUp,
  route,
  str,
  type Req,
  type Route,
} from "./http.ts";
import type { Principal, ZipItem } from "./types.ts";

const SHA = /^[0-9a-f]{64}$/;

export function filesPrincipal(p: Principal | null): FilesPrincipal & { deviceKind?: "laptop" | "machine"; stepUpAt?: number } {
  if (p === null) throw new FilesError("unauthorized", "a credential is required", { reason: "missing" });
  switch (p.kind) {
    case "device":
      return { kind: "device", id: p.id, name: p.name, deviceKind: p.deviceKind };
    case "web_session":
      return p.stepUpAt === undefined ? { kind: "web_session", id: p.id, name: p.name } : { kind: "web_session", id: p.id, name: p.name, stepUpAt: p.stepUpAt };
    case "app_password":
      return { kind: "app_password", id: p.id, name: p.name, spaces: p.spaces, readOnly: p.readOnly };
    default:
      return { kind: "admin", id: "admin", name: p.name };
  }
}

function nsOf(req: Req, write = false): NsRow {
  const p = filesPrincipal(req.principal);
  const n = req.app.files.access(p, req.params["ns"]!, write);
  checkReads(req.app.trustList(), p);
  return n;
}
/** A route for pieces. */
const pieces = (serve: (req: Req) => ReturnType<typeof reply>) => (req: Req) => {
  if (isDevice(req.principal)) checkReads(req.app.trustList(), filesPrincipal(req.principal));
  return serve(req);
};
/** The hub has no key: what it would write or delete by itself no machine takes (files-api.md §8.10). */
const signedOnly = (app: App): void => {
  if (app.trustList() !== null) throw unsigned();
};
const pathParam = (req: Req, name = "path", allowRoot = false): string => {
  const p = req.query[name] ?? "";
  validatePath(p, allowRoot);
  return p;
};

// -- spaces -----------------------------------------------------------------------------------

function listSpaces(req: Req) {
  return reply(200, { spaces: req.app.files.spaces().map((s) => req.app.keep.sums(req.principal, s.spaceId, s)) });
}

function createSpace(req: Req) {
  const b = bodyOf(req);
  const name = str(b, "name", DISPLAY_NAME);
  const davName = optStr(b, "davName", { max: 64 });
  const caseInsensitive = optBool(b, "caseInsensitive") ?? true;
  const input: { name: string; davName?: string; caseInsensitive: boolean } = { name, caseInsensitive };
  if (davName !== undefined) input.davName = davName;
  const space = req.app.files.createSpace(input, req.at);
  req.app.projects.renamed(space.spaceId);
  req.app.statusChanged();
  return reply(201, space);
}

function updateSpace(req: Req) {
  const b = bodyOf(req);
  const patch: { name?: string; davName?: string } = {};
  const name = optStr(b, "name", DISPLAY_NAME);
  const davName = optStr(b, "davName", { max: 64 });
  if (name !== undefined) patch.name = name;
  if (davName !== undefined) patch.davName = davName;
  const space = req.app.files.updateSpace(req.params["spaceId"]!, patch);
  if (name !== undefined) req.app.projects.renamed(space.spaceId);
  req.app.statusChanged();
  return reply(200, space);
}

// -- projects (state.md §17; files-api.md §6.1) -----------------------------------------------------

function listProjects(req: Req) {
  const only = req.query["spaceId"] ?? "";
  const spaces = req.app.files.spaces().filter((s) => only === "" || s.spaceId === only);
  const projects = spaces.flatMap((s) => req.app.projects.view(s.spaceId, req.at));
  // A server does not hear what others have (server-projects.md §6).
  const own = isDevice(req.principal) && req.principal.deviceKind === "machine";
  const kept = req.app.keep.shown(spaces.map((s) => s.spaceId));
  return reply(200, { projects: own ? projects.map(({ servers: _servers, ...p }) => p) : projects, ...kept });
}

function updateProject(req: Req) {
  const b = bodyOf(req);
  const name = b["name"] === null ? null : optStr(b, "name", DISPLAY_NAME);
  return reply(200, req.app.projects.rename(req.params["projectId"]!, name, req.at));
}

// -- index and entries --------------------------------------------------------------------------

function indexPage(req: Req) {
  const n = nsOf(req);
  const list = req.app.trustList();
  const left = (e: Entry) => list !== null && e.signed != null && !list.machines.some((m) => m.id === e.signed!.by);
  const page = req.app.files.indexPage(n, pathParam(req, "prefix", true), req.query["cursor"] || null, pageLimit(req.query), readWithin(req.query["within"]), left);
  return reply(200, { ...page, entries: req.app.data.marks(n.id, page.entries) });
}

function entries(req: Req) {
  const n = nsOf(req);
  const dir = pathParam(req, "path", true);
  const page = req.app.files.listDir(n, dir, req.query["cursor"] || null, pageLimit(req.query));
  return reply(200, { ...page, entries: req.app.data.marks(n.id, page.entries), locks: req.app.files.dirLocks(n, dir, filesPrincipal(req.principal), req.at) });
}

function entry(req: Req) {
  const n = nsOf(req);
  const path = pathParam(req, "path", true);
  const atSeq = queryInt(req.query, "atSeq", { min: 0 });
  const found = req.app.files.stat(n, path, atSeq);
  if (found === null) notFound("no such entry", { path });
  const e = atSeq === undefined ? req.app.data.marks(n.id, [found])[0]! : found;
  return reply(200, queryBool(req.query, "chunks") ? e : withoutChunks(e));
}

// -- commits ----------------------------------------------------------------------------------

async function commit(req: Req) {
  const p = filesPrincipal(req.principal);
  req.app.files.access(p, req.params["ns"]!, true);
  const commitReq = await parseCommitRequest(bodyOf(req));
  const result = await req.app.commit(p, req.params["ns"]!, commitReq, `POST /v1/ns/${req.params["ns"]}/commit`);
  return reply(200, result);
}

function changes(req: Req) {
  const n = nsOf(req);
  const since = queryInt(req.query, "since", { min: 0 }) ?? 0;
  const page = req.app.files.changes(n, since, pageLimit(req.query), queryBool(req.query, "compact"), readWithin(req.query["within"]));
  const { data } = req.app;
  const changes = page.changes.map((c) => ({ ...c, items: c.items.map((it) => (it.entry === null ? data.after(n.id, it.path, c.seq, it) : { ...it, entry: data.marks(n.id, [it.entry])[0]! })) }));
  return reply(200, { ...page, changes });
}

function history(req: Req) {
  const n = nsOf(req);
  const path = pathParam(req);
  const before = queryInt(req.query, "beforeSeq", { min: 1 }) ?? Number.MAX_SAFE_INTEGER;
  const limit = pageLimit(req.query, DEFAULTS.historyPageMax);
  if (hides(n, path)) return reply(200, { versions: [], nextBeforeSeq: null });
  const { files } = req.app;
  const page = files.log.history(n.id, path, before, limit);
  if (n.sight === undefined) return reply(200, page);
  const versions = page.versions
    .filter((v) => v.entry === null || !files.wasHidden(n, v.entry))
    .map((v) => ({ ...v, entry: v.entry && shownTo(n, v.entry), message: v.message !== null && files.log.touches(n.id, v.seq, (p) => hides(n, p)) ? null : v.message }));
  return reply(200, { ...page, versions });
}

async function restore(req: Req) {
  const { app, at } = req;
  signedOnly(app);
  const p = filesPrincipal(req.principal);
  const n = nsOf(req, true);
  const b = bodyOf(req);
  const key = idemKey(b);
  const path = str(b, "path", { max: 4096 });
  validatePath(path);
  const seq = int(b, "seq", { min: 1 });
  const to = optStr(b, "to", { max: 4096 }) ?? path;
  validatePath(to);
  const recursive = optBool(b, "recursive") ?? false;
  const base: Base = b["base"] === undefined ? { any: true } : parseBase(b["base"], "base");
  if (seq > n.head_seq) throw new FilesError("not_found", "no such commit", { path });
  const routeKey = `POST /v1/ns/${n.id}/restore`;
  const hash = await sha256Hex(canonicalJson(b));
  const prior = idemLookup(app.db, { principalKind: p.kind, principalId: p.id, route: routeKey, key }, hash, at);
  if (prior !== null) return reply(prior.status, prior.body);
  const oldest = app.files.log.oldestSeq(n.id, n.head_seq);
  // What of these versions GC deleted (state.md §7.2). The page cannot check chunks, so the router looks for it here: one
  // that is stored after all leaves the list, and the commit takes it.
  const goneOf = async (entries: Entry[]) => new Set(await app.maintenance.gone(entries.flatMap((e) => (e.chunks ?? []).map((c) => c.sha256))));
  const changesOut: Change[] = [];
  if (!recursive) {
    const e = hides(n, path) ? null : app.files.log.stateAt(n.id, path, seq, app.files.tree.get(n.id, path), oldest);
    if (e === undefined || e === null || app.files.log.hidden(n.id, n.head_seq, e) || app.files.wasHidden(n, e)) {
      throw new FilesError("not_found", "the path did not exist at that seq (or it is outside retained history)", { path });
    }
    await goneOf([e]);
    changesOut.push(restoreChange(e, to, base));
  } else {
    if (hides(n, path)) throw new FilesError("not_found", "the path did not exist at that seq", { path });
    // state.md §7.3 (D-332): a path that is gone comes back as the delete that removed it found it. `seq` names the
    // entry that stood there, at any commit from the one that wrote it to the one before that delete. A folder's own
    // entry is written once, when the folder is made, so "as it was right after `seq`" would bring back the folder of
    // that day: without the files added later and with the old content of the ones changed since.
    const removed = app.files.tree.get(n.id, path) === null ? app.files.log.removedAt(n.id, path, seq, oldest) : null;
    const asOf = removed === null ? seq : removed - 1;
    if (asOf + 1 < oldest) throw new FilesError("not_found", "that seq is outside retained history", { path });
    const current = app.files.subtree(n, path, DEFAULTS.commitMaxAffectedEntries, (actual) => {
      throw new FilesError("too_large", "the subtree is too large to restore at once", { limitName: "commitMaxAffectedEntries", limit: DEFAULTS.commitMaxAffectedEntries, actual });
    });
    // Versions beyond the newest ones that are kept are gone (state.md §7.2): those paths keep their current entry.
    const state = [...app.files.log.subtreeAt(n.id, path, asOf, current).values()]
      .filter((e) => !hides(n, e.path) && !app.files.wasHidden(n, e) && !app.files.log.beyond(n.id, n.head_seq, e))
      .sort((x, y) => cmpCodePoints(x.path, y.path));
    if (state.length === 0) throw new FilesError("not_found", "the path did not exist at that seq", { path });
    const gone = await goneOf(state);
    for (const e of state) {
      // One file of a folder whose chunk is gone keeps its current entry too: the others come back without it.
      if (e.path !== path && e.chunks?.some((c) => gone.has(c.sha256))) continue;
      const dest = to + e.path.slice(path.length);
      const cur = app.files.tree.get(n.id, dest);
      const same = cur !== null && cur.kind === e.kind && (e.kind === "dir" || (cur.contentId === e.contentId && cur.exec === e.exec));
      if (same && e.path !== path) continue;
      changesOut.push(restoreChange(e, dest, e.path === path ? base : { any: true }));
    }
  }
  const commitReq: CommitRequest = { idempotencyKey: key, changes: changesOut, options: { autoParents: true }, message: "restore" };
  const result = await app.commit(p, n.id, commitReq, routeKey, { hash, historyOp: "restore", skipGuards: true });
  return reply(200, result);
}

function restoreChange(e: Entry, path: string, base: Base): Change {
  if (e.kind === "dir") return { op: "mkdir", path, base, mtimeMs: e.mtimeMs };
  // A result stays one (state.md §10.5): without the mark every device would leave it at the router.
  const of = { bytesFrom: e.bytesFrom ?? e.deviceId, ...(e.result === true && { result: true as const }) };
  if (e.kind === "symlink") return { op: "put", path, base, kind: "symlink", size: e.size, mtimeMs: e.mtimeMs, contentId: e.contentId!, target: e.target!, ...of } as Change;
  return { op: "put", path, base, kind: "file", size: e.size, mtimeMs: e.mtimeMs, exec: e.exec, chunks: e.chunks ?? [], crc32: e.crc32!, contentId: e.contentId!, ...of } as Change;
}

function deleted(req: Req) {
  const n = nsOf(req);
  const prefix = pathParam(req, "prefix", true);
  const files = req.app.files;
  const leftOut = (p: string, last: Entry) => hides(n, p) || files.tree.get(n.id, p) !== null || files.wasHidden(n, last);
  const page = files.log.deleted(n.id, prefix, leftOut, req.query["cursor"] || null, pageLimit(req.query), queryBool(req.query, "chunks"));
  return reply(200, { ...page, items: page.items.map((i) => ({ ...i, lastEntry: shownTo(n, i.lastEntry) })) });
}

function conflicts(req: Req) {
  const n = nsOf(req);
  const page = req.app.files.conflicts(n, req.query["cursor"] || null, pageLimit(req.query));
  return reply(200, { ...page, items: req.app.data.marks(n.id, page.items) });
}

// -- locks ------------------------------------------------------------------------------------

function listLocks(req: Req) {
  const n = nsOf(req);
  return reply(200, { locks: req.app.files.locksUnder(n, pathParam(req, "prefix", true), filesPrincipal(req.principal), req.at) });
}

function createLock(req: Req) {
  const p = filesPrincipal(req.principal);
  const n = nsOf(req, true);
  const b = bodyOf(req);
  const path = str(b, "path", { min: 0, max: 4096 });
  validatePath(path, true);
  const depth = b["depth"] === undefined ? 0 : b["depth"];
  if (depth !== 0 && depth !== "infinity") throw invalid("depth", "enum");
  const scope = b["scope"] === undefined ? "exclusive" : b["scope"];
  if (scope !== "exclusive" && scope !== "shared") throw invalid("scope", "enum");
  const reason = str(b, "reason", { pattern: /^(open_in_app|uploading|agent_writing|user|editing)$/ });
  const informational = reason === "editing" ? true : (optBool(b, "informational") ?? false);
  const timeoutS = b["timeoutS"] === undefined ? DEFAULTS.fileLockDefaultTtlS : int(b, "timeoutS", { min: 1 });
  const entryNow = req.app.files.stat(n, path);
  if (entryNow === null) {
    const parent = parentOf(path);
    const pe = req.app.files.stat(n, parent);
    if (pe === null || pe.kind !== "dir") throw new FilesError("parent_missing", "the parent directory does not exist", { path });
  }
  const lockReq: LockRequest = { path, depth, scope, kind: "advisory", reason: reason as LockRequest["reason"], informational, timeoutS, owner: null };
  const lock = req.app.files.locks.acquire(p, n.id, lockReq, entryNow, req.at);
  return reply(201, lock);
}

function refreshLock(req: Req) {
  const p = filesPrincipal(req.principal);
  const n = nsOf(req);
  const b = bodyOf(req);
  const lock = req.app.files.locks.findById(n.id, req.params["lockId"]!, req.at) ?? notFound("no such lock");
  const timeoutS = b["timeoutS"] === undefined ? lock.timeoutS : int(b, "timeoutS", { min: 1 });
  return reply(200, req.app.files.locks.refresh(p, lock, timeoutS, req.at));
}

function deleteLock(req: Req) {
  const p = filesPrincipal(req.principal);
  const n = nsOf(req);
  const lock = req.app.files.locks.findById(n.id, req.params["lockId"]!, req.at) ?? notFound("no such lock");
  req.app.files.locks.release(p, lock, queryBool(req.query, "force"));
  return reply(204);
}

// -- guards -----------------------------------------------------------------------------------

function listGuards(req: Req) {
  const state = req.query["state"] === "all" ? "all" : "pending";
  const guards = req.app.guardsShown(state, req.at, req.principal);
  return reply(200, { guards: req.app.sessionsOn ? guards : guardsWhileOff(guards, req.principal) });
}

async function confirmGuard(req: Req) {
  requireStepUp(req);
  const out = await req.app.confirmGuard(req.params["id"]!, req.at);
  req.app.warnings.security("guard_confirmed", { confirmationId: req.params["id"]! }, req.at);
  return reply(200, out);
}

async function rejectGuard(req: Req) {
  const p = req.principal;
  // With a list only computers come here, and each answers for every server (auth.md §13.2).
  return reply(200, { guard: await req.app.rejectGuard(req.params["id"]!, req.at, isDevice(p) && req.app.trustList() === null ? p.id : null) });
}

// -- purge (files-api.md §8.9) ------------------------------------------------------------------

async function purge(req: Req) {
  signedOnly(req.app);
  requireStepUp(req);
  const p = filesPrincipal(req.principal);
  const n = nsOf(req, true);
  const b = bodyOf(req);
  const key = idemKey(b);
  const raw = b["paths"];
  if (!Array.isArray(raw) || raw.length < 1 || raw.length > 1000 || raw.some((x) => typeof x !== "string")) throw invalid("paths", "count");
  const paths = [...new Set(raw as string[])];
  for (const x of paths) validatePath(x);
  const out = await req.app.purge(p, n.id, paths, key, await sha256Hex(canonicalJson(b)));
  req.app.warnings.security("purge", { namespace: n.id, paths: paths.slice(0, 20) }, req.at);
  return reply(200, out);
}

// -- bytes: blobs, downloads, zip (the Worker moves the bytes) ----------------------------------------

function blobsMissing(req: Req) {
  const b = bodyOf(req);
  const list = b["sha256s"];
  const max = capsFor(req.app.plan).blobMissingQueryMax;
  if (!Array.isArray(list) || list.length < 1 || list.length > max) throw invalid("sha256s", "count");
  if (list.some((s) => typeof s !== "string" || !SHA.test(s))) throw invalid("sha256s", "format");
  // Web sessions get every hash as missing without probing the bucket (files-api.md §5).
  const sha256s = list as string[];
  const { app } = req;
  return reply(200, undefined, {
    plan: isDevice(req.principal) ? { kind: "blob_missing", sha256s, probe: true, room: app.room(false), roomNow: app.room(true), roomBig: app.roomBig() } : { kind: "blob_missing", sha256s, probe: false },
  });
}

function blobPut(req: Req) {
  const sha = req.params["sha256"]!;
  if (!SHA.test(sha)) throw invalid("sha256", "format");
  const length = req.call.contentLength;
  if (length === null || length === undefined) throw new FilesError("bad_request", "Content-Length is required", { field: "Content-Length" });
  if (length < 1 || length > DEFAULTS.chunkMaxBytes) {
    throw new FilesError("too_large", "a blob is 1..chunkMaxBytes bytes", { limitName: "chunkMaxBytes", limit: DEFAULTS.chunkMaxBytes, actual: length });
  }
  const uploader = req.app.checkUploadBudget(req.principal!, length, req.at, req.call.canWait !== true);
  return reply(200, undefined, { plan: { kind: "blob_put", sha256: sha, uploader } });
}

function blobBatch(req: Req) {
  const length = req.call.contentLength;
  if (length === null || length === undefined) throw new FilesError("bad_request", "Content-Length is required", { field: "Content-Length" });
  if (length > DEFAULTS.blobBatchMaxBytes) {
    throw new FilesError("too_large", "the batch is too large", { limitName: "blobBatchMaxBytes", limit: DEFAULTS.blobBatchMaxBytes, actual: length });
  }
  const uploader = req.app.checkUploadBudget(req.principal!, length, req.at, req.call.canWait !== true);
  return reply(200, undefined, { plan: { kind: "blob_batch", uploader } });
}

function blobGet(req: Req) {
  const sha = req.params["sha256"]!;
  if (!SHA.test(sha)) throw invalid("sha256", "format");
  if (isWeb(req.principal)) {
    const sid = req.query["sessionId"];
    if (sid === undefined || !req.app.sessions.referencesBlob(sid, sha)) notFound("no such blob");
  }
  return reply(200, undefined, { plan: { kind: "blob_get", sha256: sha } });
}

function blobBatchGet(req: Req) {
  const list = bodyOf(req)["sha256s"];
  if (!Array.isArray(list) || list.length < 1 || list.length > DEFAULTS.blobBatchMaxCount) throw invalid("sha256s", "count");
  if (list.some((s) => typeof s !== "string" || !SHA.test(s))) throw invalid("sha256s", "format");
  return reply(200, undefined, { plan: { kind: "blob_batch_get", sha256s: list as string[] } });
}

function file(req: Req) {
  const n = nsOf(req);
  const path = pathParam(req);
  const atSeq = queryInt(req.query, "atSeq", { min: 0 });
  const e = req.app.files.stat(n, path, atSeq);
  if (e === null) notFound("no such file", { path });
  if (e.kind !== "file") throw invalid("path", "not_a_file");
  const { caps } = req.app;
  const chunks = e.chunks?.length ?? 0;
  if (chunks > caps.downloadMaxChunkReads) {
    throw new FilesError("too_large", "too many chunks for one download", { limitName: "downloadMaxChunkReads", limit: caps.downloadMaxChunkReads, actual: chunks });
  }
  const disposition = req.query["disposition"] === "inline" ? "inline" : "attachment";
  return reply(200, undefined, { plan: { kind: "file", entry: e, disposition } });
}

function zip(req: Req) {
  const n = nsOf(req);
  const root = pathParam(req, "path", true);
  const top = req.app.files.stat(n, root);
  if (top === null || top.kind !== "dir") notFound("no such directory", { path: root });
  const { caps } = req.app;
  const tooBig = (limitName: string, limit: number, actual: number): never => {
    throw new FilesError("zip_too_large", "the folder is too large to zip", { limitName, limit, actual });
  };
  const all = req.app.files.tree.descendants(n.id, root, DEFAULTS.zipMaxEntries * 4, (a) => tooBig("zipMaxEntries", DEFAULTS.zipMaxEntries, a));
  const rel = (p: string) => (root === "" ? p : p.slice(root.length + 1));
  // Names inside the zipped folder only: a folder that is itself called `._x` still zips.
  const skipped = (p: string) => rel(p).split("/").some((s) => s === ".DS_Store" || s.startsWith("._"));
  const kept = all.filter((e) => !skipped(e.path) && !hides(n, e.path)).sort((a, b) => cmpCodePoints(a.path, b.path));
  if (kept.length > DEFAULTS.zipMaxEntries) tooBig("zipMaxEntries", DEFAULTS.zipMaxEntries, kept.length);
  const reads = kept.reduce((s, e) => s + chunkReads(e.chunks ?? [], req.app.env, req.app.moving), 0);
  if (reads > caps.zipMaxChunkReads) tooBig("zipMaxChunkReads", caps.zipMaxChunkReads, reads);
  const withSymlinks = queryBool(req.query, "symlinks");
  const items: ZipItem[] = [];
  const listed: { path: string; target: string }[] = [];
  for (const e of kept) {
    if (e.kind === "symlink") {
      if (withSymlinks && symlinkStaysInside(rel(e.path), e.target ?? "")) {
        items.push({ name: rel(e.path), kind: "symlink", size: e.size, mtimeMs: e.mtimeMs, exec: false, crc32: "", chunks: [], target: e.target! });
      } else {
        listed.push({ path: rel(e.path), target: e.target ?? "" });
      }
      continue;
    }
    items.push({
      name: e.kind === "dir" ? `${rel(e.path)}/` : rel(e.path),
      kind: e.kind,
      size: e.kind === "dir" ? 0 : e.size,
      mtimeMs: e.mtimeMs,
      exec: e.exec,
      crc32: e.crc32 ?? "00000000",
      chunks: e.chunks ?? [],
    });
  }
  const fallback = root === "" ? (req.app.files.spaces().find((s) => s.spaceId === n.id)?.name ?? "files") : nameOf(root);
  const name = (req.query["name"] ?? "").trim() || fallback;
  return reply(200, undefined, { plan: { kind: "zip", name, root, items, symlinksListed: listed } });
}

/** A relative target that resolves inside the zipped folder (SEC-9). */
export function symlinkStaysInside(relPath: string, target: string): boolean {
  if (target === "" || target.startsWith("/") || target.includes("\\") || /^[A-Za-z]:/.test(target)) return false;
  const stack = relPath.split("/").slice(0, -1);
  for (const seg of target.split("/")) {
    if (seg === "" || seg === ".") continue;
    if (seg === "..") {
      if (stack.length === 0) return false;
      stack.pop();
    } else {
      stack.push(seg);
    }
  }
  return true;
}

export function filesRoutes(): Route[] {
  const dev = ["laptop", "machine"] as const;
  const devWeb = ["laptop", "machine", "web"] as const;
  return [
    route("GET", "/v1/spaces", ["web", "admin", ...dev], listSpaces),
    route("POST", "/v1/spaces", ["web", "admin"], createSpace),
    route("PATCH", "/v1/spaces/{spaceId}", ["web", "admin"], updateSpace),
    route("GET", "/v1/projects", ["web", "admin", ...dev], listProjects),
    route("PATCH", "/v1/projects/{projectId}", ["web", "admin"], updateProject),
    route("GET", "/v1/ns/{ns}/index", [...dev], indexPage),
    route("GET", "/v1/ns/{ns}/entries", [...devWeb], entries),
    route("GET", "/v1/ns/{ns}/entry", [...devWeb], entry),
    route("POST", "/v1/ns/{ns}/commit", [...devWeb], commit),
    route("GET", "/v1/ns/{ns}/changes", [...devWeb], changes),
    route("GET", "/v1/ns/{ns}/history", [...devWeb], history),
    route("POST", "/v1/ns/{ns}/restore", [...devWeb], restore),
    route("GET", "/v1/ns/{ns}/deleted", [...devWeb], deleted),
    route("GET", "/v1/ns/{ns}/locks", [...devWeb], listLocks),
    route("POST", "/v1/ns/{ns}/locks", [...devWeb], createLock),
    route("POST", "/v1/ns/{ns}/locks/{lockId}/refresh", [...devWeb], refreshLock),
    route("DELETE", "/v1/ns/{ns}/locks/{lockId}", [...devWeb], deleteLock),
    route("GET", "/v1/ns/{ns}/conflicts", [...devWeb], conflicts),
    route("GET", "/v1/guards", ["web", "admin", ...dev], listGuards),
    route("POST", "/v1/guards/{id}/confirm", ["web", "admin"], confirmGuard),
    route("POST", "/v1/guards/{id}/reject", ["web", "admin", ...dev], rejectGuard),
    route("POST", "/v1/ns/{ns}/purge", ["web"], purge),
    route("POST", "/v1/blobs/missing", [...devWeb], pieces(blobsMissing)),
    route("PUT", "/v1/blobs/{sha256}", [...devWeb], pieces(blobPut)),
    route("POST", "/v1/blobs/batch", [...devWeb], pieces(blobBatch)),
    route("GET", "/v1/blobs/{sha256}", [...devWeb], pieces(blobGet)),
    route("POST", "/v1/blobs/batch-get", [...dev], pieces(blobBatchGet)),
    route("GET", "/v1/ns/{ns}/file", [...devWeb], file),
    route("GET", "/v1/ns/{ns}/zip", [...devWeb], zip),
  ];
}

export { inSubtree, isAncestor };
