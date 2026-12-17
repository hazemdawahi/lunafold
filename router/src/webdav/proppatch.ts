// PROPPATCH (webdav.md §4.2): set/remove in document order, all or nothing, `207`. Live (`DAV:`) properties are
// protected; values over the per-property cap are refused here, the per-resource and per-space caps by FilesService.
import type { PropPatchOp } from "../../../contracts/ts/src/files-service.ts";
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import { badRequest, notFound } from "./errors.ts";
import { escapeText } from "./escape.ts";
import { refuseProtected } from "./guards.ts";
import { xmlResponse } from "./http.ts";
import { DAV, multistatus, propElement, statusLine, type PropName } from "./props.ts";
import type { DavRequest } from "./resource.ts";
import { visibleTarget } from "./resources.ts";
import { DAV_NS, childElements, is, parseXml, readBody, serializeInner } from "./xml.ts";

type Status = 200 | 403 | 409 | 424 | 507;

export function parsePropertyUpdate(bytes: Uint8Array): PropPatchOp[] {
  if (bytes.byteLength === 0) throw badRequest("PROPPATCH needs a DAV:propertyupdate body.");
  const root = parseXml(bytes);
  if (!is(root, DAV_NS, "propertyupdate")) throw badRequest("The body must be a DAV:propertyupdate element.");
  const ops: PropPatchOp[] = [];
  for (const action of childElements(root)) {
    if (action.uri !== DAV_NS || (action.local !== "set" && action.local !== "remove")) continue;
    for (const prop of childElements(action)) {
      if (!is(prop, DAV_NS, "prop")) continue;
      for (const el of childElements(prop)) {
        if (action.local === "set") ops.push({ op: "set", prop: { ns: el.uri, name: el.local, valueXml: serializeInner(el.children) } });
        else ops.push({ op: "remove", ns: el.uri, name: el.local });
      }
    }
  }
  if (ops.length === 0) throw badRequest("The propertyupdate names no property.");
  return ops;
}

const nameOf = (op: PropPatchOp): PropName => (op.op === "set" ? { ns: op.prop.ns, name: op.prop.name } : { ns: op.ns, name: op.name });
const utf8Length = (s: string) => new TextEncoder().encode(s).byteLength;

/** The first operation the protocol layer refuses, with its status; the rest of the batch fails with `424`. */
function precheck(ops: readonly PropPatchOp[]): { index: number; status: 403 | 507 } | null {
  for (const [index, op] of ops.entries()) {
    if (nameOf(op).ns === DAV) return { index, status: 403 };
    if (op.op === "set" && utf8Length(op.prop.valueXml) > DEFAULTS.webdavDeadPropValueMaxBytes) return { index, status: 507 };
  }
  return null;
}

function render(href: string, ops: readonly PropPatchOp[], statuses: readonly Status[]): Response {
  const groups = new Map<Status, string[]>();
  for (const [i, op] of ops.entries()) {
    const status = statuses[i] ?? 424;
    const list = groups.get(status) ?? [];
    list.push(propElement(nameOf(op), null));
    groups.set(status, list);
  }
  let xml = `<D:response><D:href>${escapeText(href)}</D:href>`;
  for (const [status, props] of groups) {
    xml += `<D:propstat><D:prop>${props.join("")}</D:prop><D:status>${statusLine(status)}</D:status>`;
    if (status === 403) xml += "<D:error><D:cannot-modify-protected-property/></D:error>";
    if (status === 507) xml += `<D:responsedescription>A property value is larger than Lunafold stores (${DEFAULTS.webdavDeadPropValueMaxBytes} bytes each, ${DEFAULTS.webdavDeadPropsMax} per resource).</D:responsedescription>`;
    xml += "</D:propstat>";
  }
  return xmlResponse(207, multistatus([xml + "</D:response>"]));
}

export async function proppatch(r: DavRequest): Promise<Response> {
  refuseProtected(r.space, r.path);
  const target = await visibleTarget(r);
  if (target === null) throw notFound();
  await r.checkIf();
  const ops = parsePropertyUpdate(await readBody(r.request, DEFAULTS.webdavXmlBodyMaxBytes));
  const href = r.href(r.path, target.entry?.kind === "dir");
  const refused = precheck(ops);
  if (refused !== null) return render(href, ops, ops.map((_, i) => (i === refused.index ? refused.status : 424)));
  await r.requireLockTokens(r.path);
  const result = await r.files.props.patch(r.principal, r.ns, r.path, ops, { lockTokens: r.tokens() });
  const statuses = ops.map((op, i) => {
    const n = nameOf(op);
    const own = result.results.length === ops.length ? result.results[i] : result.results.find((x) => x.ns === n.ns && x.name === n.name);
    return own?.status ?? (result.ok ? 200 : 424);
  });
  return render(href, ops, statuses);
}
