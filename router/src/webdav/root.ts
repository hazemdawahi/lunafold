// The read-only `/dav` root (webdav.md §2): its members are the spaces the app password may access.
import type { SpaceInfo } from "../../../contracts/ts/src/files-service.ts";
import { DEFAULTS, type Lock } from "../../../contracts/ts/src/index.ts";
import type { AppPasswordPrincipal, WebDavContext } from "./index.ts";
import { forbidden } from "./errors.ts";
import { davHeaders, TEXT_CONTENT_TYPE, xmlResponse } from "./http.ts";
import { COLLECTION_CONTENT_TYPE } from "./mime.ts";
import { hrefOf, ROOT_HREF } from "./paths.ts";
import { multistatus, needsDeadProps, needsLocks, propfindResponse, type DavResource } from "./props.ts";
import { parsePropfind, propfindDepth } from "./propfind.ts";

const READ_ONLY_TEXT = "The /dav root only lists your spaces. Create, rename or delete spaces in the Lunafold web page.";

function spaceResource(space: SpaceInfo, mtimeMs: number): DavResource {
  return {
    path: "",
    href: hrefOf(space.davName, "", true),
    collection: true,
    size: 0,
    mtimeMs,
    etag: null,
    displayName: space.name,
    contentType: COLLECTION_CONTENT_TYPE,
    quotaUsedBytes: space.totalBytes,
  };
}

export async function handleRoot(request: Request, ctx: WebDavContext, principal: AppPasswordPrincipal, method: string): Promise<Response> {
  if (method === "PROPFIND") return propfindRoot(request, ctx, principal);
  if (method === "GET" || method === "HEAD") {
    const spaces = await ctx.files.listSpaces(principal);
    const body = spaces.map((s) => `${s.davName}\n`).join("");
    const headers = davHeaders({ "Content-Type": TEXT_CONTENT_TYPE, "Content-Disposition": "attachment", "Cache-Control": "private, no-cache" });
    headers.set("Content-Length", String(new TextEncoder().encode(body).byteLength));
    return new Response(method === "HEAD" ? null : body, { status: 200, headers });
  }
  throw forbidden(READ_ONLY_TEXT);
}

async function propfindRoot(request: Request, ctx: WebDavContext, principal: AppPasswordPrincipal): Promise<Response> {
  const depth = propfindDepth(request.headers.get("Depth"));
  const query = await parsePropfind(request);
  const spaces = await ctx.files.listSpaces(principal);
  const root: DavResource = {
    path: "",
    href: ROOT_HREF,
    collection: true,
    size: 0,
    mtimeMs: spaces.reduce((max, s) => Math.max(max, s.createdAt), 0),
    etag: null,
    displayName: "Lunafold",
    contentType: COLLECTION_CONTENT_TYPE,
    quotaUsedBytes: spaces.reduce((sum, s) => sum + s.totalBytes, 0),
    root: true,
  };
  const now = ctx.now();
  const out = [propfindResponse(root, query, [], [], { now, href: () => ROOT_HREF })];
  if (depth === 1) {
    const parts = await Promise.all(
      spaces.map(async (space) => {
        const ns = space.spaceId;
        const [top, dead, locks] = await Promise.all([
          ctx.files.stat(principal, ns, ""),
          needsDeadProps(query) ? ctx.files.props.get(principal, ns, [""]) : Promise.resolve(new Map()),
          needsLocks(query)
            ? ctx.files.locks.list(principal, ns, { path: "", includeAncestors: false, includeDescendants: false })
            : Promise.resolve([] as Lock[]),
        ]);
        const resource = spaceResource(space, top?.mtimeMs ?? space.createdAt);
        const render = { now, href: (p: string, c: boolean) => hrefOf(space.davName, p, c) };
        return propfindResponse(resource, query, dead.get("") ?? [], locks.filter((l) => !l.informational && l.path === ""), render);
      }),
    );
    out.push(...parts.slice(0, DEFAULTS.webdavPropfindMaxEntries));
  }
  return xmlResponse(207, multistatus(out));
}
