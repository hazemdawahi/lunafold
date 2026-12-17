// MKCOL (webdav.md §7.1): no body, unmapped URL, existing parent; one `mkdir` commit with base absent.
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { DavError, methodNotAllowed } from "./errors.ts";
import { refuseNeverSynced, refuseProtected } from "./guards.ts";
import { emptyResponse } from "./http.ts";
import { requireParent } from "./put.ts";
import type { DavRequest } from "./resource.ts";

/** Whether the request carries a body (MKCOL bodies are an extension Lunafold does not support: `415`). */
async function hasBody(request: Request): Promise<boolean> {
  const length = request.headers.get("Content-Length")?.trim();
  if (length !== undefined && length !== "0") return true;
  if (request.body === null) return false;
  const reader = request.body.getReader();
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) return false;
      if (value.byteLength > 0) return true;
    }
  } finally {
    await reader.cancel().catch(() => undefined);
  }
}

export async function mkcol(r: DavRequest): Promise<Response> {
  if (await hasBody(r.request)) throw new DavError(415, "MKCOL does not take a body.");
  if (r.path === "" || (await r.stat(r.path)) !== null || (await r.lockNullAt(r.path)) !== null) {
    throw methodNotAllowed("Something already exists at this URL.");
  }
  refuseProtected(r.space, r.path);
  refuseNeverSynced(r.space, r.path);
  await requireParent(r, r.path);
  await r.checkIf();
  await r.requireLockTokens(r.path);
  try {
    await r.commit([{ op: "mkdir", path: r.path, base: { absent: true }, mtimeMs: r.ctx.now() }], { lockTokens: r.tokens() }, "WebDAV MKCOL");
  } catch (err) {
    // Created by someone else since the check above: the URL is mapped now.
    if (err instanceof FilesError && err.code === "conflict") throw methodNotAllowed("Something already exists at this URL.");
    throw err;
  }
  return emptyResponse(201);
}
