// COPY and MOVE (webdav.md §7.2): one commit each, atomic for the whole subtree. A MOVE above
// `commitMaxAffectedEntries` is split into moves of child subtrees in consecutive commits (CR-35, state.md §9).
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { DEFAULTS, type Base, type Change, type Entry } from "../../../contracts/ts/src/index.ts";
import { DavError, badRequest, forbidden, notFound, preconditionFailed } from "./errors.ts";
import { refuseNeverSynced, refuseProtected } from "./guards.ts";
import { emptyResponse } from "./http.ts";
import { baseName, isAncestor, joinPath, resolveRef } from "./paths.ts";
import { requireParent } from "./put.ts";
import type { DavRequest } from "./resource.ts";

/** The destination path inside this space (`400` unparsable, `502` elsewhere, `403` the root or a space root). */
function destinationOf(r: DavRequest): string {
  const raw = r.header("Destination")?.trim();
  if (raw === undefined || raw === "") throw badRequest("COPY and MOVE need a Destination header.");
  const target = resolveRef(raw, r.origins);
  if (target === "foreign" || target.kind === "outside") throw new DavError(502, "The Destination is not on this server.");
  if (target.kind === "root") throw forbidden("The /dav root is read-only.");
  if (target.davName.toLowerCase() !== r.space.davName.toLowerCase()) {
    throw new DavError(502, "COPY and MOVE work inside one space; the Destination names another one.");
  }
  if (target.path === "") throw forbidden("A space root cannot be replaced.");
  return target.path;
}

function overwriteOf(value: string | null): boolean {
  const v = value?.trim().toUpperCase();
  if (v === undefined || v === "T") return true;
  if (v === "F") return false;
  throw badRequest("Overwrite must be T or F.");
}

/** COPY: `0` or `infinity` (default). MOVE: collections always move with their subtree (`infinity`). */
function depthOf(value: string | null, move: boolean, collection: boolean): 0 | "infinity" {
  const v = value?.trim().toLowerCase();
  if (v === undefined || v === "infinity") return "infinity";
  if (v === "0" && !move) return collection ? 0 : "infinity";
  if (!collection && (v === "0" || v === "1")) return "infinity";
  throw badRequest(move ? "MOVE of a collection needs Depth: infinity." : "COPY takes Depth 0 or infinity.");
}

const affectedTooLarge = (err: unknown) =>
  err instanceof FilesError && err.code === "too_large" && err.details?.["limitName"] === "commitMaxAffectedEntries";

async function copyDeadProps(r: DavRequest, from: string, to: string): Promise<void> {
  const props = (await r.files.props.get(r.principal, r.ns, [from])).get(from) ?? [];
  if (props.length === 0) return;
  await r.files.props.patch(r.principal, r.ns, to, props.map((prop) => ({ op: "set" as const, prop })), { lockTokens: r.tokens() });
}

/**
 * Moves `from` to the new path `to` in parts: `mkdir` (with the dead properties, and with `movedFrom`, by which the
 * projects in it keep their ids, state.md §4.1), files in batches of at most `commitMaxChanges`, sub-collections one
 * commit each (split again when still too large), then the empty source. Parts already moved stay moved when a later
 * commit fails.
 */
async function moveInParts(r: DavRequest, from: string, to: string, mtimeMs: number): Promise<void> {
  const options = { lockTokens: r.tokens() };
  const message = "WebDAV MOVE";
  await r.commit([{ op: "mkdir", path: to, base: { absent: true }, mtimeMs, movedFrom: from }], options, message);
  await copyDeadProps(r, from, to);
  const children = await r.members(from, Number.MAX_SAFE_INTEGER, true);
  const moveOf = (c: Entry): Change => ({ op: "move", from: c.path, to: joinPath(to, baseName(c.path)), base: { any: true }, toBase: { absent: true } });
  const leaves = children.filter((c) => c.kind !== "dir");
  for (let i = 0; i < leaves.length; i += DEFAULTS.commitMaxChanges) {
    await r.commit(leaves.slice(i, i + DEFAULTS.commitMaxChanges).map(moveOf), options, message);
  }
  for (const dir of children.filter((c) => c.kind === "dir")) {
    try {
      await r.commit([moveOf(dir)], options, message);
    } catch (err) {
      if (!affectedTooLarge(err)) throw err;
      await moveInParts(r, dir.path, joinPath(to, baseName(dir.path)), dir.mtimeMs);
    }
  }
  await r.commit([{ op: "delete", path: from, base: { any: true } }], options, message);
}

export async function copyMove(r: DavRequest): Promise<Response> {
  const move = r.method === "MOVE";
  if (r.path === "") throw forbidden("A space root cannot be copied or moved.");
  const dest = destinationOf(r);
  if (dest === r.path) throw forbidden("The source and the destination are the same.");
  if (isAncestor(r.path, dest)) throw forbidden("A collection cannot be copied or moved into itself.");
  if (isAncestor(dest, r.path)) throw forbidden("The destination contains the source.");
  const overwrite = overwriteOf(r.header("Overwrite"));
  const source = await r.stat(r.path);
  if (source === null || source.kind === "symlink") throw notFound();
  const collection = source.kind === "dir";
  const depth = depthOf(r.header("Depth"), move, collection);
  if (move) refuseProtected(r.space, r.path, dest);
  else refuseProtected(r.space, dest);
  refuseNeverSynced(r.space, dest);

  const ifHit = await r.checkIf();
  r.checkIfNoneMatch(source);
  const base: Base = r.explicitBase(source, ifHit) ?? { any: true };
  const existing = await r.stat(dest);
  if (!overwrite) r.explicit = true;
  if (existing !== null && !overwrite) throw preconditionFailed("The destination exists and Overwrite is F.");
  if (existing === null) await requireParent(r, dest);
  if (move) await r.requireLockTokens(r.path, true);
  await r.requireLockTokens(dest, true);

  const toBase: Base = overwrite ? { any: true } : { absent: true };
  const options = { lockTokens: r.tokens() };
  const status = existing === null ? 201 : 204;
  if (!move && depth === 0) {
    // Depth 0 on a collection: the destination collection with the source's dead properties, no members.
    if (existing !== null) await r.commit([{ op: "delete", path: dest, base: { any: true }, ...(existing.kind === "dir" ? { recursive: true } : {}) }], options, "WebDAV COPY");
    await r.commit([{ op: "mkdir", path: dest, base: { absent: true }, mtimeMs: source.mtimeMs }], options, "WebDAV COPY");
    await copyDeadProps(r, r.path, dest);
    return emptyResponse(status);
  }
  const change: Change = move ? { op: "move", from: r.path, to: dest, base, toBase } : { op: "copy", from: r.path, to: dest, base, toBase };
  try {
    const result = await r.commit([change], options, move ? "WebDAV MOVE" : "WebDAV COPY");
    return emptyResponse(result.results[0]?.previous ? 204 : 201);
  } catch (err) {
    if (!move || !collection || !affectedTooLarge(err)) throw err;
  }
  if (existing !== null) {
    await r.commit([{ op: "delete", path: dest, base: { any: true }, ...(existing.kind === "dir" ? { recursive: true } : {}) }], options, "WebDAV MOVE");
  }
  await moveInParts(r, r.path, dest, source.mtimeMs);
  return emptyResponse(status);
}
