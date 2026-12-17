// DELETE (webdav.md §7.4): one `delete` commit (recursive for collections) under the mass-delete and
// recent-other-writer guards; Finder's missing `._*` files answer `204`; a lock-null resource is removed by unlocking it.
import { badRequest, forbidden, notFound } from "./errors.ts";
import { refuseProtected } from "./guards.ts";
import { emptyResponse } from "./http.ts";
import { baseName } from "./paths.ts";
import type { DavRequest } from "./resource.ts";

async function deleteLockNull(r: DavRequest): Promise<Response> {
  await r.checkIf();
  await r.requireLockTokens(r.path);
  const submitted = r.tokens();
  for (const lock of await r.coveringLocks(r.path)) {
    if (lock.lockNull && lock.path === r.path && lock.token !== null && submitted.includes(lock.token)) {
      await r.files.locks.release(r.principal, r.ns, lock.token);
    }
  }
  return emptyResponse(204);
}

export async function del(r: DavRequest): Promise<Response> {
  if (r.path === "") throw forbidden("Spaces are deleted in the Lunafold web page, not over WebDAV.");
  const entry = await r.stat(r.path);
  if (entry === null) {
    if ((await r.lockNullAt(r.path)) !== null) return deleteLockNull(r);
    if (baseName(r.path).startsWith("._")) return emptyResponse(204);
    throw notFound();
  }
  if (entry.kind === "symlink") throw notFound();
  refuseProtected(r.space, r.path);
  const collection = entry.kind === "dir";
  const depth = r.header("Depth")?.trim().toLowerCase();
  if (collection && depth !== undefined && depth !== "infinity") throw badRequest("DELETE of a collection needs Depth: infinity.");
  const ifHit = await r.checkIf();
  r.checkIfNoneMatch(entry);
  const base = r.explicitBase(entry, ifHit) ?? { any: true };
  await r.requireLockTokens(r.path, collection);
  await r.commit([{ op: "delete", path: r.path, base, ...(collection ? { recursive: true } : {}) }], { lockTokens: r.tokens() }, "WebDAV DELETE");
  return emptyResponse(204);
}
