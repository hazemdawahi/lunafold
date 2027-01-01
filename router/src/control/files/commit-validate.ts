// Shape checks of a CommitRequest (state.md §4.1); `422 invalid_request {field, reason}` and `400 invalid_path`.
import { DEFAULTS, type Base, type Change, type CommitRequest } from "../../../../contracts/ts/src/index.ts";
import { contentIdOf, FilesError, symlinkContentIdOf, validatePath } from "../../../../contracts/ts/src/files-service.ts";
import { isRecord, utf8Bytes } from "../../lib/json.ts";
import { parseSigned } from "./signed.ts";
import { isAncestor } from "./tree.ts";

const HEX64 = /^[0-9a-f]{64}$/;
const HEX8 = /^[0-9a-f]{8}$/;
const WRITER_ID = /^((dev|apw|wss)_[0-7][0-9a-hjkmnp-tv-z]{25}|router)$/;
const bad = (field: string, reason: string) => new FilesError("invalid_request", `invalid commit: ${field} ${reason}`, { field, reason });

function base(v: unknown, field: string, optional: boolean): Base | undefined {
  if (v === undefined && optional) return undefined;
  if (!isRecord(v)) throw bad(field, "required");
  const keys = Object.keys(v);
  if (keys.length !== 1) throw bad(field, "exactly_one_key");
  if (v["version"] !== undefined) {
    if (!Number.isSafeInteger(v["version"]) || (v["version"] as number) < 0) throw bad(field, "version");
    return { version: v["version"] as number };
  }
  if (v["etag"] !== undefined) {
    if (typeof v["etag"] !== "string" || v["etag"].length > 80) throw bad(field, "etag");
    return { etag: v["etag"] };
  }
  if (v["absent"] === true) return { absent: true };
  if (v["any"] === true) return { any: true };
  throw bad(field, "unknown_base");
}

/** A required Base (restore bodies); same rules and errors as in commits. */
export function parseBase(v: unknown, field: string): Base {
  return base(v, field, false)!;
}

function int(v: unknown, field: string, min = 0, max = Number.MAX_SAFE_INTEGER): number {
  if (typeof v !== "number" || !Number.isSafeInteger(v) || v < min || v > max) throw bad(field, "integer");
  return v;
}

function path(v: unknown, field: string): string {
  if (typeof v !== "string") throw bad(field, "required");
  validatePath(v);
  return v;
}

/** Parses an untrusted body into a CommitRequest; contentIds are recomputed and must match. */
export async function parseCommitRequest(body: unknown): Promise<CommitRequest> {
  if (!isRecord(body)) throw bad("body", "not_an_object");
  const key = body["idempotencyKey"];
  if (typeof key !== "string" || !/^[A-Za-z0-9_-]{16,128}$/.test(key)) throw bad("idempotencyKey", "format");
  const raw = body["changes"];
  if (!Array.isArray(raw) || raw.length < 1 || raw.length > DEFAULTS.commitMaxChanges) throw bad("changes", "change_count");
  const changes: Change[] = [];
  for (const [i, c] of raw.entries()) {
    const f = `changes[${i}]`;
    if (!isRecord(c)) throw bad(f, "not_an_object");
    const signed = c["signed"] === undefined ? {} : { signed: parseSigned(c["signed"], (reason) => bad(`${f}.signed`, reason)) };
    switch (c["op"]) {
      case "put": {
        const p = path(c["path"], `${f}.path`);
        const kind = c["kind"];
        const mtimeMs = int(c["mtimeMs"], `${f}.mtimeMs`, -8.64e15);
        const contentId = c["contentId"];
        if (typeof contentId !== "string" || !HEX64.test(contentId)) throw bad(`${f}.contentId`, "format");
        const change: Record<string, unknown> = { op: "put", path: p, base: base(c["base"], `${f}.base`, false), kind, mtimeMs, contentId, ...signed };
        if (c["conflictOf"] !== undefined && c["conflictOf"] !== null) {
          const co = c["conflictOf"];
          if (!isRecord(co) || typeof co["path"] !== "string" || typeof co["deviceName"] !== "string" || !Number.isSafeInteger(co["at"])) {
            throw bad(`${f}.conflictOf`, "shape");
          }
          change["conflictOf"] = { path: co["path"], deviceName: co["deviceName"], at: co["at"] };
        }
        if (c["neverSyncOverride"] !== undefined) {
          if (c["neverSyncOverride"] !== true) throw bad(`${f}.neverSyncOverride`, "only_true");
          change["neverSyncOverride"] = true;
        }
        if (c["result"] !== undefined) {
          if (c["result"] !== true || change["neverSyncOverride"] === true) throw bad(`${f}.result`, "only_true");
          change["result"] = true;
        }
        if (c["cut"] !== undefined) {
          if (c["cut"] !== true || change["result"] !== true) throw bad(`${f}.cut`, "only_true");
          change["cut"] = true;
        }
        if (c["wal"] !== undefined) {
          if (c["wal"] !== true || kind !== "file") throw bad(`${f}.wal`, "only_true");
          change["wal"] = true;
        }
        if (c["fromData"] !== undefined) change["fromData"] = int(c["fromData"], `${f}.fromData`, 1);
        if (c["bytesFrom"] !== undefined) {
          if (typeof c["bytesFrom"] !== "string" || !WRITER_ID.test(c["bytesFrom"])) throw bad(`${f}.bytesFrom`, "format");
          change["bytesFrom"] = c["bytesFrom"];
        }
        if (kind === "file") {
          const size = int(c["size"], `${f}.size`, 0, DEFAULTS.maxFileBytes);
          const chunks = c["chunks"];
          if (!Array.isArray(chunks)) throw bad(`${f}.chunks`, "required");
          let total = 0;
          const list = chunks.map((ch, k) => {
            if (!isRecord(ch) || typeof ch["sha256"] !== "string" || !HEX64.test(ch["sha256"])) throw bad(`${f}.chunks[${k}]`, "sha256");
            const s = int(ch["size"], `${f}.chunks[${k}].size`, 1, DEFAULTS.chunkMaxBytes);
            total += s;
            return { sha256: ch["sha256"], size: s };
          });
          if (total !== size) throw bad(`${f}.size`, "chunk_sum");
          const crc = c["crc32"];
          if (typeof crc !== "string" || !HEX8.test(crc)) throw bad(`${f}.crc32`, "format");
          if (c["exec"] !== undefined && typeof c["exec"] !== "boolean") throw bad(`${f}.exec`, "type");
          if ((await contentIdOf(list)) !== contentId) throw bad(`${f}.contentId`, "mismatch");
          Object.assign(change, { size, chunks: list, crc32: crc, exec: c["exec"] === true });
        } else if (kind === "symlink") {
          const target = c["target"];
          if (typeof target !== "string" || target.length === 0 || utf8Bytes(target) > 4096 || target.includes("\u0000")) throw bad(`${f}.target`, "format");
          if ((await symlinkContentIdOf(target)) !== contentId) throw bad(`${f}.contentId`, "mismatch");
          Object.assign(change, { size: utf8Bytes(target), target, exec: false });
        } else {
          throw bad(`${f}.kind`, "enum");
        }
        changes.push(change as unknown as Change);
        break;
      }
      case "mkdir": {
        const change: Change = { op: "mkdir", path: path(c["path"], `${f}.path`), base: base(c["base"], `${f}.base`, false)!, mtimeMs: int(c["mtimeMs"], `${f}.mtimeMs`, -8.64e15), ...signed };
        if (c["fromData"] !== undefined) change.fromData = int(c["fromData"], `${f}.fromData`, 1);
        if (c["movedFrom"] !== undefined) change.movedFrom = path(c["movedFrom"], `${f}.movedFrom`);
        else if (c["movedFromVersion"] !== undefined || c["seenSeq"] !== undefined) throw bad(`${f}.movedFrom`, "required");
        if (c["movedFromVersion"] !== undefined) change.movedFromVersion = int(c["movedFromVersion"], `${f}.movedFromVersion`, 1);
        if (c["seenSeq"] !== undefined) change.seenSeq = int(c["seenSeq"], `${f}.seenSeq`);
        changes.push(change);
        break;
      }
      case "delete": {
        if (c["recursive"] !== undefined && typeof c["recursive"] !== "boolean") throw bad(`${f}.recursive`, "type");
        const change: Change = { op: "delete", path: path(c["path"], `${f}.path`), base: base(c["base"], `${f}.base`, false)!, recursive: c["recursive"] === true, ...signed };
        // seenSeq counts for a recursive delete only (state.md §4.1); a plain delete has its base and dir_not_empty.
        if (c["seenSeq"] !== undefined) {
          const seen = int(c["seenSeq"], `${f}.seenSeq`);
          if (change.recursive === true) change.seenSeq = seen;
        }
        changes.push(change);
        break;
      }
      case "sign": {
        if (signed.signed === undefined) throw bad(`${f}.signed`, "required");
        changes.push({ op: "sign", path: path(c["path"], `${f}.path`), base: base(c["base"], `${f}.base`, false)!, ...signed } as unknown as Change);
        break;
      }
      case "move":
      case "copy": {
        const from = path(c["from"], `${f}.from`);
        const to = path(c["to"], `${f}.to`);
        const change: Record<string, unknown> = {
          op: c["op"],
          from,
          to,
          base: base(c["base"], `${f}.base`, c["op"] === "copy"),
          toBase: base(c["toBase"], `${f}.toBase`, true),
        };
        if (c["op"] === "move" && c["mtimeMs"] !== undefined) change["mtimeMs"] = int(c["mtimeMs"], `${f}.mtimeMs`, -8.64e15);
        if (change["base"] === undefined) delete change["base"];
        if (change["toBase"] === undefined) delete change["toBase"];
        changes.push(change as unknown as Change);
        break;
      }
      default:
        throw bad(`${f}.op`, "enum");
    }
  }
  const req: CommitRequest = { idempotencyKey: key, changes };
  if (body["message"] !== undefined && body["message"] !== null) {
    if (typeof body["message"] !== "string" || Array.from(body["message"]).length > 200) throw bad("message", "length");
    req.message = body["message"];
  }
  if (body["epochs"] !== undefined) {
    const e = body["epochs"];
    if (!isRecord(e)) throw bad("epochs", "type");
    const epochs: Record<string, number> = {};
    for (const [sid, v] of Object.entries(e)) epochs[sid] = int(v, `epochs.${sid}`);
    req.epochs = epochs;
  }
  if (body["seen"] !== undefined) {
    const e = body["seen"];
    if (!isRecord(e)) throw bad("seen", "type");
    const list = Object.entries(e);
    if (list.length > changes.length) throw bad("seen", "count");
    req.seen = Object.fromEntries(list.map(([sid, v]) => [sid, int(v, `seen.${sid}`)]));
  }
  if (body["options"] !== undefined) {
    const o = body["options"];
    if (!isRecord(o)) throw bad("options", "type");
    const options: NonNullable<CommitRequest["options"]> = {};
    for (const b of ["autoParents", "force"] as const) {
      if (o[b] !== undefined) {
        if (typeof o[b] !== "boolean") throw bad(`options.${b}`, "type");
        options[b] = o[b];
      }
    }
    if (o["lockTokens"] !== undefined) {
      if (!Array.isArray(o["lockTokens"]) || o["lockTokens"].some((t) => typeof t !== "string")) throw bad("options.lockTokens", "type");
      options.lockTokens = o["lockTokens"] as string[];
    }
    if (o["clientGuard"] !== undefined && o["clientGuard"] !== null) {
      if (!isRecord(o["clientGuard"]) || o["clientGuard"]["reason"] !== "batch_threshold") throw bad("options.clientGuard", "shape");
      options.clientGuard = { reason: "batch_threshold" };
    }
    if (o["onConflict"] !== undefined) {
      if (o["onConflict"] !== "fail" && o["onConflict"] !== "conflict_copy") throw bad("options.onConflict", "enum");
      options.onConflict = o["onConflict"];
    }
    if (o["allowProtected"] !== undefined) {
      if (o["allowProtected"] !== true) throw bad("options.allowProtected", "only_true");
      options.allowProtected = true;
    }
    req.options = options;
  }
  checkOverlaps(req);
  return req;
}

/**
 * Each path appears in at most one change; recursive subtrees do not overlap other changes (state.md §4.1). A delete
 * covers its subtree only when it says `recursive: true`: a commit may delete a directory's entries and then the
 * directory itself, which is what a device sends when it does not fold a folder into one recursive delete.
 */
export function checkOverlaps(req: CommitRequest): void {
  if (req.options?.onConflict === "conflict_copy" && (req.changes.length !== 1 || req.changes[0]!.op !== "put")) {
    throw bad("options.onConflict", "conflict_copy_needs_one_put");
  }
  const touched: { path: string; recursive: boolean }[] = [];
  for (const c of req.changes) {
    if (c.op === "move" || c.op === "copy") {
      if (c.from === c.to || isAncestor(c.from, c.to) || isAncestor(c.to, c.from)) throw bad("changes", "target_inside_source");
      touched.push({ path: c.to, recursive: true });
      touched.push({ path: c.from, recursive: c.op === "move" });
    } else {
      touched.push({ path: c.path, recursive: c.op === "delete" && c.recursive === true });
    }
  }
  const sorted = [...touched].sort((a, b) => (a.path < b.path ? -1 : a.path > b.path ? 1 : 0));
  for (let i = 1; i < sorted.length; i++) if (sorted[i]!.path === sorted[i - 1]!.path) throw bad("changes", "overlapping_changes");
  const recursive = touched.filter((t) => t.recursive);
  if (recursive.length > 0) {
    for (const r of recursive) for (const t of touched) if (t !== r && isAncestor(r.path, t.path)) throw bad("changes", "overlapping_changes");
  }
}
