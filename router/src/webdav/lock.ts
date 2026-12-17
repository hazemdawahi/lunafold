// LOCK and UNLOCK (webdav.md §7.3) over the shared lock records of state.md §11: new locks, refreshes, lock-null
// resources, the per-principal cap, Depth-infinity limits and expired-lock tombstones.
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { DEFAULTS, type Lock, type LockDepth, type LockScope } from "../../../contracts/ts/src/index.ts";
import { DavError, badRequest, forbidden, notFound } from "./errors.ts";
import { escapeText } from "./escape.ts";
import { recordSeen } from "./get.ts";
import { refuseNeverSynced, refuseProtected } from "./guards.ts";
import { emptyResponse, retryAfterSeconds, xmlResponse } from "./http.ts";
import { submittedTokens } from "./ifheader.ts";
import { isAncestor } from "./paths.ts";
import { activeLock } from "./props.ts";
import { requireParent } from "./put.ts";
import { covers, type DavRequest } from "./resource.ts";
import { DAV_NS, childElements, is, parseXml, readBody, serializeInner } from "./xml.ts";

/** webdav.md §7.3: the `owner` XML is kept raw up to 4 KiB. */
const OWNER_MAX_BYTES = 4096;

export interface LockInfo {
  scope: LockScope;
  owner: string | null;
}

export function parseLockInfo(bytes: Uint8Array): LockInfo {
  const root = parseXml(bytes);
  if (!is(root, DAV_NS, "lockinfo")) throw badRequest("The body must be a DAV:lockinfo element.");
  let scope: LockScope | null = null;
  let write = false;
  let owner: string | null = null;
  for (const el of childElements(root)) {
    if (el.uri !== DAV_NS) continue;
    if (el.local === "lockscope") {
      const kind = childElements(el).find((c) => c.uri === DAV_NS)?.local;
      if (kind !== "exclusive" && kind !== "shared") throw badRequest("The lockscope must be exclusive or shared.");
      scope = kind;
    } else if (el.local === "locktype") {
      write = childElements(el).some((c) => is(c, DAV_NS, "write"));
    } else if (el.local === "owner") {
      owner = serializeInner(el.children);
    }
  }
  if (scope === null) throw badRequest("The lockinfo needs a lockscope.");
  if (!write) throw badRequest("Only write locks exist.");
  if (owner !== null && new TextEncoder().encode(owner).byteLength > OWNER_MAX_BYTES) {
    throw badRequest(`The lock owner is longer than ${OWNER_MAX_BYTES} bytes.`);
  }
  return { scope, owner: owner === "" ? null : owner };
}

function lockDepth(value: string | null): LockDepth {
  const v = value?.trim().toLowerCase();
  if (v === undefined || v === "infinity") return "infinity";
  if (v === "0") return 0;
  throw badRequest("LOCK takes Depth 0 or infinity.");
}

/** The first valid `Timeout` value (RFC 4918 §10.7), clamped to `webdavLockTimeoutMaxS`; null when none. */
export function requestedTimeout(value: string | null): number | null {
  if (value === null) return null;
  for (const part of value.split(",")) {
    const t = part.trim();
    if (/^infinite$/i.test(t)) return DEFAULTS.webdavLockTimeoutMaxS;
    const m = /^second-(\d{1,15})$/i.exec(t);
    if (m) return Math.min(Math.max(Number(m[1]), 1), DEFAULTS.webdavLockTimeoutMaxS);
  }
  return null;
}

async function timeoutFor(r: DavRequest): Promise<number> {
  const asked = requestedTimeout(r.header("Timeout"));
  if (asked !== null) return asked;
  const fallback = (await r.ctx.settings()).webdavLockTimeoutDefaultS;
  return Math.min(Math.max(fallback, 1), DEFAULTS.webdavLockTimeoutMaxS);
}

/** Whether the subtree under `dir` holds more than `max` entries (breadth first, stops early). */
async function subtreeExceeds(r: DavRequest, dir: string, max: number): Promise<boolean> {
  let count = 0;
  const queue = [dir];
  for (let next = queue.shift(); next !== undefined; next = queue.shift()) {
    let cursor: string | null = null;
    do {
      const page = await r.files.list(r.principal, r.ns, next, { cursor, limit: DEFAULTS.pageMax });
      for (const e of page.entries) {
        if (++count > max) return true;
        if (e.kind === "dir") queue.push(e.path);
      }
      cursor = page.nextCursor;
    } while (cursor !== null);
  }
  return false;
}

/** `locksPerPrincipalMax` live locks and lock-null records per app password, over all its spaces (`429`). */
async function enforcePrincipalCap(r: DavRequest): Promise<void> {
  const spaces = await r.files.listSpaces(r.principal);
  const lists = await Promise.all(
    spaces.map((s) => r.files.locks.list(r.principal, s.spaceId, { path: "", includeAncestors: false, includeDescendants: true })),
  );
  const own = lists.flat().filter((l) => l.holder.kind === "app_password" && l.holder.id === r.principal.id);
  if (own.length < DEFAULTS.locksPerPrincipalMax) return;
  const soonest = Math.min(...own.map((l) => l.expiresAt));
  throw new DavError(429, `This app password holds ${own.length} locks, the most Lunafold allows. Unlock some files first.`, {
    headers: { "Retry-After": retryAfterSeconds(soonest - r.ctx.now()) },
  });
}

function lockBody(r: DavRequest, lock: Lock, collection: boolean): string {
  const render = { now: r.ctx.now(), href: (p: string, c: boolean) => r.href(p, c) };
  return `<D:prop xmlns:D="DAV:"><D:lockdiscovery>${activeLock(lock, { path: r.path, collection }, render)}</D:lockdiscovery></D:prop>`;
}

const tokenMismatch = (status: 409 | 412) =>
  new DavError(status, "The lock token does not belong to a lock on this resource.", { condition: "<D:lock-token-matches-request-uri/>" });

function conflictingLock(r: DavRequest, err: FilesError): DavError {
  const lock = err.details?.["lock"] as { path?: unknown } | undefined;
  const root = typeof lock?.path === "string" ? lock.path : r.path;
  const href = escapeText(r.href(root, isAncestor(root, r.path)));
  return new DavError(423, "The resource is locked.", { condition: `<D:no-conflicting-lock><D:href>${href}</D:href></D:no-conflicting-lock>` });
}

async function createLock(r: DavRequest, info: LockInfo): Promise<Response> {
  const depth = lockDepth(r.header("Depth"));
  if (r.path === "" && depth === "infinity") throw forbidden("A whole space cannot be locked; lock a file or a folder in it.");
  const entry = await r.stat(r.path);
  if (entry?.kind === "symlink") throw notFound();
  refuseProtected(r.space, r.path);
  if (entry === null) {
    refuseNeverSynced(r.space, r.path);
    await requireParent(r, r.path);
  }
  await r.checkIf();
  if (entry?.kind === "dir" && depth === "infinity" && (await subtreeExceeds(r, r.path, DEFAULTS.webdavLockInfinityMaxEntries))) {
    throw forbidden(`This folder holds more than ${DEFAULTS.webdavLockInfinityMaxEntries} entries, too many to lock at once. Lock single files instead.`);
  }
  await enforcePrincipalCap(r);
  const timeoutS = await timeoutFor(r);
  let lock: Lock;
  try {
    lock = await r.files.locks.acquire(r.principal, r.ns, {
      path: r.path,
      depth,
      scope: info.scope,
      kind: "webdav",
      reason: "webdav",
      informational: false,
      timeoutS,
      owner: info.owner,
    });
  } catch (err) {
    if (err instanceof FilesError && err.code === "locked") throw conflictingLock(r, err);
    throw err;
  }
  if (entry?.kind === "file") await recordSeen(r, r.path, lock.baseEtag ?? entry.etag);
  return xmlResponse(lock.lockNull ? 201 : 200, lockBody(r, lock, entry?.kind === "dir" || r.path === ""), { "Lock-Token": `<${lock.token}>` });
}

/** A LOCK without a body refreshes the lock whose token the `If` header names. */
async function refreshLock(r: DavRequest): Promise<Response> {
  const lists = r.ifHeader();
  const tokens = lists === null ? [] : submittedTokens(lists);
  if (tokens.length !== 1) throw badRequest("A lock refresh needs an If header with exactly one lock token.");
  const token = tokens[0]!;
  const held = (await r.coveringLocks(r.path)).find((l) => l.token === token && covers(l, r.path));
  if (!held) throw tokenMismatch(412);
  const timeoutS = await timeoutFor(r);
  let lock: Lock;
  try {
    lock = await r.files.locks.refresh(r.principal, r.ns, token, timeoutS);
  } catch (err) {
    if (err instanceof FilesError && err.code === "not_found") throw tokenMismatch(412);
    throw err;
  }
  const entry = await r.stat(r.path);
  return xmlResponse(200, lockBody(r, lock, entry?.kind === "dir" || r.path === ""));
}

export async function lock(r: DavRequest): Promise<Response> {
  const body = await readBody(r.request, DEFAULTS.webdavXmlBodyMaxBytes);
  return body.byteLength === 0 ? refreshLock(r) : createLock(r, parseLockInfo(body));
}

/** `Lock-Token: <urn:uuid:…>`, or without the angle brackets (Windows). */
function lockTokenHeader(value: string | null): string {
  const raw = value?.trim() ?? "";
  const token = raw.startsWith("<") && raw.endsWith(">") ? raw.slice(1, -1).trim() : raw;
  if (token === "") throw badRequest("UNLOCK needs a Lock-Token header.");
  return token;
}

export async function unlock(r: DavRequest): Promise<Response> {
  const token = lockTokenHeader(r.header("Lock-Token"));
  const release = async () => {
    await r.files.locks.release(r.principal, r.ns, token);
    return emptyResponse(204);
  };
  if ((await r.coveringLocks(r.path)).some((l) => l.token === token && covers(l, r.path))) return release();
  if ((await r.tombstone(r.path, token)) !== null) return release();
  const all = await r.files.locks.list(r.principal, r.ns, { path: "", includeAncestors: false, includeDescendants: true });
  if (all.some((l) => l.token === token)) throw tokenMismatch(409);
  try {
    return await release();
  } catch (err) {
    if (err instanceof FilesError && err.code === "not_found") throw tokenMismatch(409);
    if (err instanceof FilesError && err.code === "forbidden") throw forbidden("Another app or device holds this lock.");
    throw err;
  }
}
