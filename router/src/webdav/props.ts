// Properties (webdav.md §4): live properties of files and collections, dead properties stored by FilesService.props,
// and the multistatus XML that PROPFIND, PROPPATCH and LOCK answer with.
import type { DeadProp } from "../../../contracts/ts/src/files-service.ts";
import { DEFAULTS, type Lock } from "../../../contracts/ts/src/index.ts";
import { httpDate, isoDate } from "./dates.ts";
import { escapeAttr, escapeText } from "./escape.ts";

export interface PropName {
  ns: string;
  name: string;
}

/** What a PROPFIND response describes. */
export interface DavResource {
  /** Namespace path ("" = space root; also "" for the `/dav` root). */
  path: string;
  href: string;
  collection: boolean;
  size: number;
  mtimeMs: number;
  etag: string | null;
  displayName: string;
  contentType: string;
  /** Collections: `quota-used-bytes` (Space.totalBytes, or the sum over spaces for `/dav`). */
  quotaUsedBytes: number | null;
  /** The read-only `/dav` root: no locks. */
  root?: boolean;
}

export const DAV = "DAV:";
const LIVE = ["creationdate", "displayname", "getcontentlength", "getcontenttype", "getetag", "getlastmodified", "lockdiscovery", "resourcetype", "supportedlock"];
const QUOTA = ["quota-available-bytes", "quota-used-bytes"];
/** Live properties nobody may set or remove (all of them; RFC 4331 quota ones too). */
export const isProtectedProp = (p: PropName) => p.ns === DAV;

const STATUS_TEXT: Record<number, string> = {
  200: "OK",
  403: "Forbidden",
  404: "Not Found",
  409: "Conflict",
  423: "Locked",
  424: "Failed Dependency",
  507: "Insufficient Storage",
};
export const statusLine = (status: number) => `HTTP/1.1 ${status} ${STATUS_TEXT[status] ?? ""}`.trimEnd();

/** `<D:name>inner</D:name>` or a dead property element that declares its own namespace. */
export function propElement(p: PropName, inner: string | null): string {
  const body = inner === null || inner === "" ? null : inner;
  if (p.ns === DAV) return body === null ? `<D:${p.name}/>` : `<D:${p.name}>${body}</D:${p.name}>`;
  const qname = p.ns === "" ? p.name : `x:${p.name}`;
  const decl = p.ns === "" ? ' xmlns=""' : ` xmlns:x="${escapeAttr(p.ns)}"`;
  return body === null ? `<${qname}${decl}/>` : `<${qname}${decl}>${body}</${qname}>`;
}

export interface LockRenderContext {
  now: number;
  /** Href of a lock root (`collection` true for ancestors and collections). */
  href: (path: string, collection: boolean) => string;
}

/** One `<D:activelock>`; the token only appears for the caller's own locks (it is null otherwise). */
export function activeLock(lock: Lock, resource: { path: string; collection: boolean }, ctx: LockRenderContext): string {
  const remaining = Math.max(0, Math.ceil((lock.expiresAt - ctx.now) / 1000));
  const rootIsCollection = lock.path === resource.path ? resource.collection : true;
  return (
    "<D:activelock><D:locktype><D:write/></D:locktype>" +
    `<D:lockscope><D:${lock.scope === "shared" ? "shared" : "exclusive"}/></D:lockscope>` +
    `<D:depth>${lock.depth === 0 ? "0" : "infinity"}</D:depth>` +
    (lock.owner !== null && lock.owner !== "" ? `<D:owner>${lock.owner}</D:owner>` : "") +
    `<D:timeout>Second-${remaining}</D:timeout>` +
    (lock.token !== null ? `<D:locktoken><D:href>${escapeText(lock.token)}</D:href></D:locktoken>` : "") +
    `<D:lockroot><D:href>${escapeText(ctx.href(lock.path, rootIsCollection))}</D:href></D:lockroot>` +
    "</D:activelock>"
  );
}

const SUPPORTED_LOCK =
  "<D:lockentry><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype></D:lockentry>" +
  "<D:lockentry><D:lockscope><D:shared/></D:lockscope><D:locktype><D:write/></D:locktype></D:lockentry>";

/** Inner XML of a live property of `r`, or null when `r` does not have it. */
function liveValue(name: string, r: DavResource, locks: readonly Lock[], ctx: LockRenderContext): string | null {
  switch (name) {
    case "creationdate":
      return isoDate(r.mtimeMs);
    case "displayname":
      return escapeText(r.displayName);
    case "getcontentlength":
      return r.collection ? null : String(r.size);
    case "getcontenttype":
      return escapeText(r.contentType);
    case "getetag":
      return r.collection || r.etag === null ? null : escapeText(r.etag);
    case "getlastmodified":
      return httpDate(r.mtimeMs);
    case "lockdiscovery":
      return locks.map((l) => activeLock(l, r, ctx)).join("");
    case "resourcetype":
      return r.collection ? "<D:collection/>" : "";
    case "supportedlock":
      return r.root ? "" : SUPPORTED_LOCK;
    case "quota-available-bytes":
      return r.collection ? String(DEFAULTS.webdavQuotaAvailableBytes) : null;
    case "quota-used-bytes":
      return r.collection && r.quotaUsedBytes !== null ? String(r.quotaUsedBytes) : null;
    default:
      return null;
  }
}

export type PropfindQuery = { kind: "allprop"; include: PropName[] } | { kind: "propname" } | { kind: "prop"; props: PropName[] };

/** Whether answering `query` needs the resources' dead properties. */
export const needsDeadProps = (q: PropfindQuery) => q.kind !== "prop" || q.props.some((p) => p.ns !== DAV);
/** Whether answering `query` needs lock records. */
export const needsLocks = (q: PropfindQuery) => q.kind === "allprop" || (q.kind === "prop" && q.props.some((p) => p.ns === DAV && p.name === "lockdiscovery"));

/** One `<D:response>` of a PROPFIND multistatus. `locks` are the enforced locks covering the resource. */
export function propfindResponse(r: DavResource, query: PropfindQuery, dead: readonly DeadProp[], locks: readonly Lock[], ctx: LockRenderContext): string {
  const found: string[] = [];
  const missing: string[] = [];
  if (query.kind === "propname") {
    for (const name of [...LIVE, ...QUOTA]) if (liveValue(name, r, [], ctx) !== null) found.push(propElement({ ns: DAV, name }, null));
    for (const d of dead) found.push(propElement(d, null));
  } else {
    const wanted: PropName[] =
      query.kind === "prop"
        ? query.props
        : [...LIVE.map((name) => ({ ns: DAV, name })), ...dead, ...query.include.filter((p) => !(p.ns === DAV && LIVE.includes(p.name)))];
    const seen = new Set<string>();
    for (const p of wanted) {
      const key = `${p.ns}\n${p.name}`;
      if (seen.has(key)) continue;
      seen.add(key);
      const value = p.ns === DAV ? liveValue(p.name, r, locks, ctx) : (dead.find((d) => d.ns === p.ns && d.name === p.name)?.valueXml ?? null);
      if (value !== null) found.push(propElement(p, value));
      else if (query.kind === "prop" || p.ns !== DAV || !LIVE.includes(p.name)) missing.push(propElement(p, null));
    }
  }
  let xml = `<D:response><D:href>${escapeText(r.href)}</D:href>`;
  if (found.length > 0) xml += `<D:propstat><D:prop>${found.join("")}</D:prop><D:status>${statusLine(200)}</D:status></D:propstat>`;
  if (missing.length > 0) xml += `<D:propstat><D:prop>${missing.join("")}</D:prop><D:status>${statusLine(404)}</D:status></D:propstat>`;
  return xml + "</D:response>";
}

export const multistatus = (responses: readonly string[]) => `<D:multistatus xmlns:D="DAV:">${responses.join("")}</D:multistatus>`;
