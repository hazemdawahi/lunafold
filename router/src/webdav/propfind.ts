// PROPFIND (webdav.md §4.1, §5): Depth 0 and 1 only, all `list` pages, lock-null members as empty files, no symlinks.
import { DEFAULTS, type Lock } from "../../../contracts/ts/src/index.ts";
import { DavError, badRequest, notFound } from "./errors.ts";
import { xmlResponse } from "./http.ts";
import { parentOf } from "./paths.ts";
import { multistatus, needsDeadProps, needsLocks, propfindResponse, type DavResource, type PropfindQuery, type PropName } from "./props.ts";
import { covers, type DavRequest } from "./resource.ts";
import { entryResource, lockNullResource, visibleTarget } from "./resources.ts";
import { DAV_NS, childElements, is, parseXml, readBody, type XmlElement } from "./xml.ts";

/** `Depth` of a PROPFIND: `infinity` or missing → `403 propfind-finite-depth`. */
export function propfindDepth(value: string | null): 0 | 1 {
  const v = value?.trim().toLowerCase();
  if (v === "0") return 0;
  if (v === "1") return 1;
  if (v === undefined || v === "infinity") {
    throw new DavError(403, "PROPFIND needs Depth 0 or 1.", { condition: "<D:propfind-finite-depth/>" });
  }
  throw badRequest("The Depth header must be 0, 1 or infinity.");
}

const names = (el: XmlElement): PropName[] => childElements(el).map((c) => ({ ns: c.uri, name: c.local }));

/** The request body: empty = `allprop`; unknown elements are ignored (RFC 4918 §17). */
export async function parsePropfind(request: Request): Promise<PropfindQuery> {
  const bytes = await readBody(request, DEFAULTS.webdavXmlBodyMaxBytes);
  if (bytes.byteLength === 0) return { kind: "allprop", include: [] };
  const root = parseXml(bytes);
  if (!is(root, DAV_NS, "propfind")) throw badRequest("The body must be a DAV:propfind element.");
  let query: PropfindQuery | null = null;
  let include: PropName[] = [];
  for (const el of childElements(root)) {
    if (el.uri !== DAV_NS) continue;
    if (el.local === "include") {
      include = names(el);
      continue;
    }
    if (el.local !== "allprop" && el.local !== "propname" && el.local !== "prop") continue;
    if (query !== null) throw badRequest("A propfind names only one of allprop, propname and prop.");
    query = el.local === "allprop" ? { kind: "allprop", include: [] } : el.local === "propname" ? { kind: "propname" } : { kind: "prop", props: names(el) };
  }
  if (query === null) throw badRequest("A propfind names one of allprop, propname and prop.");
  if (query.kind === "allprop") query.include = include;
  return query;
}

export async function propfind(r: DavRequest): Promise<Response> {
  const depth = propfindDepth(r.header("Depth"));
  const query = await parsePropfind(r.request);
  const target = await visibleTarget(r);
  if (target === null) throw notFound();
  await r.checkIf();
  const self = target.entry ? entryResource(r, target.entry) : lockNullResource(r, target.lockNull);
  const resources: DavResource[] = [self];
  let locks: Lock[] = [];
  if (depth === 1 && self.collection) {
    for (const e of await r.members(r.path, DEFAULTS.webdavPropfindMaxEntries)) resources.push(entryResource(r, e));
    locks = await r.files.locks.list(r.principal, r.ns, { path: r.path, includeAncestors: true, includeDescendants: true });
    const mapped = new Set(resources.map((res) => res.path));
    for (const lock of locks) {
      if (!lock.lockNull || parentOf(lock.path) !== r.path || lock.path === r.path || mapped.has(lock.path)) continue;
      mapped.add(lock.path);
      resources.push(lockNullResource(r, lock));
    }
    if (resources.length - 1 > DEFAULTS.webdavPropfindMaxEntries) throw new DavError(403, "This folder has too many entries for WebDAV.");
  } else if (needsLocks(query)) {
    locks = await r.coveringLocks(r.path);
  }
  const dead = needsDeadProps(query) ? await r.files.props.get(r.principal, r.ns, resources.map((res) => res.path)) : new Map();
  const now = r.ctx.now();
  const render = { now, href: (p: string, c: boolean) => r.href(p, c) };
  const body = resources.map((res) =>
    propfindResponse(
      res,
      query,
      dead.get(res.path) ?? [],
      locks.filter((l) => !l.informational && covers(l, res.path)),
      render,
    ),
  );
  return xmlResponse(207, multistatus(body));
}
