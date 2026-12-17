// What WebDAV shows for index entries and lock-null resources (webdav.md §4.1, §7.3).
import type { Entry, Lock } from "../../../contracts/ts/src/index.ts";
import { COLLECTION_CONTENT_TYPE, contentTypeFor } from "./mime.ts";
import { baseName } from "./paths.ts";
import type { DavResource } from "./props.ts";
import type { DavRequest } from "./resource.ts";

export function entryResource(r: DavRequest, e: Entry): DavResource {
  const collection = e.kind === "dir";
  const name = e.path === "" ? r.space.name : baseName(e.path);
  return {
    path: e.path,
    href: r.href(e.path, collection),
    collection,
    size: e.size,
    mtimeMs: e.mtimeMs,
    etag: e.etag,
    displayName: name,
    contentType: collection ? COLLECTION_CONTENT_TYPE : contentTypeFor(name),
    quotaUsedBytes: collection ? r.space.totalBytes : null,
  };
}

/** A lock-null resource shows as an empty file until a PUT creates it. */
export function lockNullResource(r: DavRequest, lock: Lock): DavResource {
  const name = baseName(lock.path);
  return {
    path: lock.path,
    href: r.href(lock.path, false),
    collection: false,
    size: 0,
    mtimeMs: lock.createdAt,
    etag: null,
    displayName: name,
    contentType: contentTypeFor(name),
    quotaUsedBytes: null,
  };
}

/** The visible resource at the request path: symlinks are invisible (IM-25); null when nothing is there. */
export async function visibleTarget(r: DavRequest): Promise<{ entry: Entry; lockNull: null } | { entry: null; lockNull: Lock } | null> {
  const entry = await r.stat(r.path);
  if (entry !== null) return entry.kind === "symlink" ? null : { entry, lockNull: null };
  const lockNull = await r.lockNullAt(r.path);
  return lockNull === null ? null : { entry: null, lockNull };
}
