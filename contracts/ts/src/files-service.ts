// FilesService seam (contracts/webdav.md §12): B1 implements it inside the router; the HTTP files API and the
// WebDAV server (B3) call it. This file holds the interface, FilesError, the content-id/CRC/conflict-name helpers of
// state.md §2.3 and §8, and InMemoryFilesService, the in-memory fake for B3 tests (webdav.md §12.4).
import type {
  AppPasswordId,
  Caps,
  Change,
  Chunk,
  CommitRequest,
  CommitResult,
  CommitResultItem,
  ChangeItem,
  ChangeRecord,
  Crc32,
  DeviceId,
  DeviceKind,
  Entry,
  ErrorBody,
  ErrorCode,
  Etag,
  GuardConfirmation,
  JsonObject,
  Lock,
  LockDepth,
  LockKind,
  LockReason,
  LockScope,
  LockToken,
  NamespaceId,
  RelPath,
  RelPathOrRoot,
  Sha256,
  Space,
  SpaceId,
  TimestampMs,
  WebSessionId,
} from "./index.ts";
import { capsFor, DEFAULTS, ERROR_CODES, isNeverSynced, isProtected, PATH_RULES, ROUTER_PROTECTED } from "./index.ts";

// ---------------------------------------------------------------------------------------------
// Types (webdav.md §12.1)
// ---------------------------------------------------------------------------------------------

/** The caller of a FilesService method. Named FilesPrincipal to keep it apart from the wire `Principal`. */
export type FilesPrincipal =
  | { kind: "app_password"; id: AppPasswordId; name: string; spaces: SpaceId[] | null; readOnly: boolean }
  /** `stepUpAt`: the session's last passkey step-up (auth.md §4.4), needed for protected paths (state.md §10.4). */
  | { kind: "web_session"; id: WebSessionId; name: string; stepUpAt?: TimestampMs }
  | { kind: "device"; id: DeviceId; name: string; deviceKind: DeviceKind }
  | { kind: "admin"; id: "admin"; name: string };

export class FilesError extends Error {
  readonly code: ErrorCode;
  /** HTTP status of the code (files-api.md §3.2). */
  readonly status: number;
  readonly retryable: boolean;
  readonly details?: JsonObject;

  constructor(code: ErrorCode, message?: string, details?: JsonObject) {
    super(message ?? code);
    this.name = "FilesError";
    this.code = code;
    this.status = ERROR_CODES[code].status ?? 500;
    this.retryable = ERROR_CODES[code].retryable;
    if (details !== undefined) this.details = details;
  }

  toBody(): ErrorBody {
    const body: ErrorBody = { code: this.code, message: this.message, retryable: this.retryable };
    if (this.details !== undefined) body.details = this.details;
    return body;
  }
}

export type SpaceInfo = Space;
export type ReadRange = { offset: number; length?: number } | { suffix: number };
export interface ReadResult {
  entry: Entry;
  status: 200 | 206;
  range: { offset: number; length: number } | null;
  size: number;
  body: ReadableStream<Uint8Array>;
}
export interface IngestResult {
  size: number;
  chunks: Chunk[];
  crc32: Crc32;
  contentId: Sha256;
}
export interface LockRequest {
  path: RelPathOrRoot;
  depth: LockDepth;
  scope: LockScope;
  kind: LockKind;
  reason: LockReason;
  informational: boolean;
  timeoutS: number;
  owner: string | null;
}
export interface DeadProp {
  /** Namespace URI; "" = none. */
  ns: string;
  name: string;
  /** Raw inner XML, ≤ webdavDeadPropValueMaxBytes. */
  valueXml: string;
}
export type PropPatchOp = { op: "set"; prop: DeadProp } | { op: "remove"; ns: string; name: string };
export interface PropPatchResult {
  ok: boolean;
  results: { ns: string; name: string; status: 200 | 403 | 409 | 424 | 507 }[];
}
export interface ListOptions {
  cursor?: string | null;
  limit?: number;
}
export interface ListResult {
  entries: Entry[];
  nextCursor: string | null;
}
export interface OpenReadOptions {
  range?: ReadRange;
  ifMatch?: Etag;
  atSeq?: number;
}
export interface IngestOptions {
  declaredLength: number | null;
  maxBytes: number;
  signal?: AbortSignal;
}
export interface LockListOptions {
  path: RelPathOrRoot;
  includeAncestors: boolean;
  includeDescendants: boolean;
}

// ---------------------------------------------------------------------------------------------
// Interface (webdav.md §12.2). Every method is async, takes the principal first, enforces its scope and
// throws FilesError. Paths are relative, NFC and validated (state.md §5).
// ---------------------------------------------------------------------------------------------

export interface FilesService {
  /** Effective plan caps (config.md §9). */
  caps(): Promise<Caps>;
  /** Spaces the principal may access. */
  listSpaces(p: FilesPrincipal): Promise<SpaceInfo[]>;
  /** Case-insensitive davName match, scope-checked (`space_not_allowed`); null when no space has that name. */
  resolveSpace(p: FilesPrincipal, davName: string): Promise<SpaceInfo | null>;
  /** Current (or historical) entry with chunks; "" → the synthetic root directory. */
  stat(p: FilesPrincipal, ns: NamespaceId, path: RelPathOrRoot, opts?: { atSeq?: number }): Promise<Entry | null>;
  /** Direct children, directories first then by name in code point order, without chunks (`not_found`). */
  list(p: FilesPrincipal, ns: NamespaceId, dir: RelPathOrRoot, opts?: ListOptions): Promise<ListResult>;
  /** Streams a file (`not_found`, `precondition_failed`, `range_not_satisfiable`, `too_large`, `invalid_request`). */
  openRead(p: FilesPrincipal, ns: NamespaceId, path: RelPath, opts?: OpenReadOptions): Promise<ReadResult>;
  /** Chunks and stores a body (webdav.md §8); the blobs exist when it returns (`too_large`, `read_only`). */
  ingest(p: FilesPrincipal, body: ReadableStream<Uint8Array>, opts: IngestOptions): Promise<IngestResult>;
  /** state.md §4; app-password principals always get `force: false`. */
  commit(p: FilesPrincipal, ns: NamespaceId, req: CommitRequest): Promise<CommitResult>;
  readonly locks: {
    /** Active locks covering or inside `path`; `token` only for the principal's own locks. */
    list(p: FilesPrincipal, ns: NamespaceId, opts: LockListOptions): Promise<Lock[]>;
    /** state.md §11.2 compatibility (`locked`, `parent_missing`); sets baseEtag; lock-null on unmapped paths. */
    acquire(p: FilesPrincipal, ns: NamespaceId, req: LockRequest): Promise<Lock>;
    /** Holder only (`not_found`, `forbidden`). */
    refresh(p: FilesPrincipal, ns: NamespaceId, token: LockToken, timeoutS: number): Promise<Lock>;
    /** Holder only; the owner's web sessions may pass `force` (`not_found`, `forbidden`). A tombstoned token of the
     * caller succeeds (webdav.md §7.3). */
    release(p: FilesPrincipal, ns: NamespaceId, token: LockToken, opts?: { force?: boolean }): Promise<void>;
    /** The tombstone an expired webdav lock of this principal on `path` left, within `webdavSeenTtlMs`, else null
     * (webdav.md §7.3, CR-17). */
    tombstone(p: FilesPrincipal, ns: NamespaceId, path: RelPath, token: LockToken): Promise<{ baseEtag: Etag | null } | null>;
  };
  readonly props: {
    get(p: FilesPrincipal, ns: NamespaceId, paths: RelPathOrRoot[]): Promise<Map<RelPathOrRoot, DeadProp[]>>;
    /** All or nothing (webdav.md §4.2); respects locks (`locked`, `not_found`). */
    patch(
      p: FilesPrincipal,
      ns: NamespaceId,
      path: RelPathOrRoot,
      ops: PropPatchOp[],
      opts: { lockTokens: LockToken[] },
    ): Promise<PropPatchResult>;
  };
  readonly seen: {
    /** Implied-base record for app-password principals (no-op for others), TTL `webdavSeenTtlMs`. */
    record(p: FilesPrincipal, ns: NamespaceId, path: RelPath, etag: Etag): Promise<void>;
    /** The last recorded etag within the TTL, else null. */
    get(p: FilesPrincipal, ns: NamespaceId, path: RelPath): Promise<Etag | null>;
  };
}

// ---------------------------------------------------------------------------------------------
// Content helpers (state.md §2.3, §5, §8)
// ---------------------------------------------------------------------------------------------

const encoder = new TextEncoder();

export async function sha256Hex(bytes: Uint8Array<ArrayBuffer>): Promise<Sha256> {
  const digest = new Uint8Array(await crypto.subtle.digest("SHA-256", bytes));
  let hex = "";
  for (const b of digest) hex += b.toString(16).padStart(2, "0");
  return hex;
}

/** SHA-256 of `"lf1\n"` + `"<sha256> <size>\n"` per chunk; an empty file has no chunks. */
export function contentIdOf(chunks: readonly Chunk[]): Promise<Sha256> {
  return sha256Hex(encoder.encode("lf1\n" + chunks.map((c) => `${c.sha256} ${c.size}\n`).join("")));
}

/** SHA-256 of `"lf1-link\n" + target`. */
export function symlinkContentIdOf(target: string): Promise<Sha256> {
  return sha256Hex(encoder.encode("lf1-link\n" + target));
}

export const etagOf = (contentId: Sha256): Etag => `"${contentId}"`;

const CRC_TABLE = (() => {
  const table = new Uint32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    table[n] = c >>> 0;
  }
  return table;
})();

/** CRC-32 (IEEE, as zlib `crc32(bytes, previous)`); pass the previous result to continue. */
export function crc32(bytes: Uint8Array, previous = 0): number {
  let c = (previous ^ 0xffffffff) >>> 0;
  for (const b of bytes) c = CRC_TABLE[(c ^ b) & 0xff]! ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
}

export const crc32Hex = (crc: number): Crc32 => crc.toString(16).padStart(8, "0");

const utf8Length = (s: string) => encoder.encode(s).byteLength;

/** state.md §5.1; throws `invalid_path`. */
export function validatePath(path: string, allowRoot = false): void {
  const bad = (rule: string) => new FilesError("invalid_path", `invalid path: ${rule}`, { path, rule });
  if (path === "") {
    if (allowRoot) return;
    throw bad("empty");
  }
  if (path.normalize("NFC") !== path) throw bad("nfc");
  if (utf8Length(path) > DEFAULTS.pathMaxBytes) throw bad("too_long");
  if (/[\u0000-\u001f\u007f\\]/.test(path)) throw bad("character");
  for (const seg of path.split("/")) {
    if (seg === "" || seg === "." || seg === "..") throw bad("segment");
    if (utf8Length(seg) > DEFAULTS.segmentMaxBytes) throw bad("segment_too_long");
  }
}

/** Case fold used for case-insensitive namespaces (state.md §5.3). */
export const foldPath = (path: string) => path.replaceAll("İ", "i").toLowerCase();

/** A rule split into segments: "**" or a segment glob, compiled once from the folded pattern. */
type FoldedRule = (RegExp | "**")[];
const foldRules = (patterns: string[]): FoldedRule[] =>
  patterns.map((p) =>
    foldPath(p)
      .replace(/\/$/, "")
      .split("/")
      .map((s) => (s === "**" ? "**" : new RegExp(`^${s.replace(/[.+^${}()|[\]\\?]/g, "\\$&").replaceAll("*", "[^/]*")}$`))),
  );
const FOLDED_RULES = {
  neverSynced: foldRules(PATH_RULES.neverSynced),
  neverSyncedExceptions: foldRules(PATH_RULES.neverSyncedExceptions),
  protected: foldRules(ROUTER_PROTECTED),
  protectedExceptions: foldRules(PATH_RULES.protectedExceptions),
};
const ruleMatchesAt = (rule: FoldedRule, k: number, segs: string[], i: number): boolean => {
  if (k === rule.length) return true;
  const s = rule[k]!;
  if (s === "**") {
    for (let j = i; j <= segs.length; j++) if (ruleMatchesAt(rule, k + 1, segs, j)) return true;
    return false;
  }
  return i < segs.length && s.test(segs[i]!) && ruleMatchesAt(rule, k + 1, segs, i + 1);
};
const matchFolded = (path: RelPath, rules: FoldedRule[], exceptions: FoldedRule[]) => {
  const segs = foldPath(path).split("/");
  const at = (list: FoldedRule[], i: number) => list.some((r) => ruleMatchesAt(r, 0, segs, i));
  return segs.some((_, i) => at(rules, i) && !at(exceptions, i));
};

/**
 * state.md §10.3 in a namespace with the given caseInsensitive flag: a case-insensitive space compares fold(path)
 * with the folded list, so `.ENV` is `.env` (webdav.md §1; Go contract.IsNeverSyncedIn).
 */
export const isNeverSyncedIn = (path: RelPath, caseInsensitive: boolean) =>
  caseInsensitive ? matchFolded(path, FOLDED_RULES.neverSynced, FOLDED_RULES.neverSyncedExceptions) : isNeverSynced(path);
/** state.md §10.4 folded like isNeverSyncedIn: `.VSCODE/tasks.json` is protected and `.git/head` is not. */
export const isProtectedIn = (path: RelPath, caseInsensitive: boolean) =>
  caseInsensitive ? matchFolded(path, FOLDED_RULES.protected, FOLDED_RULES.protectedExceptions) : isProtected(path);

const parentOf = (path: RelPathOrRoot): RelPathOrRoot => {
  const i = path.lastIndexOf("/");
  return i < 0 ? "" : path.slice(0, i);
};
const isAncestor = (a: RelPathOrRoot, b: RelPathOrRoot) => (a === "" ? b !== "" : b.startsWith(a + "/"));
const inSubtree = (root: RelPathOrRoot, p: RelPathOrRoot) => p === root || isAncestor(root, p);

/** `KeptEntries.paths` lists at most this many paths, as a guard's `samplePaths` does (state.md §4.3). */
export const KEPT_PATHS_MAX = 20;

/**
 * What a recursive delete of `root` with `seenSeq` leaves in place (state.md §4.1), null when the writer had seen every
 * entry of `tree` (`root` and everything below it). `stay` are the entries written after `seenSeq` and every directory
 * above them up to `root`; `kept` are those of them with nothing that stays below, in the order of `tree`: what
 * `KeptEntries` counts and lists.
 */
export function unseenBy(tree: readonly Entry[], root: RelPath, seenSeq: number): { kept: RelPath[]; stay: Set<RelPath> } | null {
  const stay = new Set<RelPath>();
  const above = new Set<RelPath>();
  for (const e of tree) {
    if (e.version <= seenSeq) continue;
    for (let a = e.path; !stay.has(a); a = parentOf(a)) {
      stay.add(a);
      if (a === root) break;
      above.add(parentOf(a));
    }
  }
  if (stay.size === 0) return null;
  return { kept: tree.map((e) => e.path).filter((p) => stay.has(p) && !above.has(p)), stay };
}

/** Code point order (not UTF-16 unit order). */
function compareCodePoints(a: string, b: string): number {
  const x = Array.from(a);
  const y = Array.from(b);
  for (let i = 0; i < Math.min(x.length, y.length); i++) {
    const d = x[i]!.codePointAt(0)! - y[i]!.codePointAt(0)!;
    if (d !== 0) return d;
  }
  return x.length - y.length;
}

/**
 * Conflict-copy path (state.md §8): `<stem> (conflict from <deviceName> <YYYY-MM-DD> <HHMMSS>)<ext>` in the same
 * directory, UTC time, device name reduced to `[A-Za-z0-9 _-]` and cut to deviceNameMaxChars, ` 2`, ` 3`, … before
 * the closing parenthesis while `exists` says the name is taken; the stem is cut to fit segmentMaxBytes.
 */
export function conflictCopyPath(path: RelPath, deviceName: string, at: TimestampMs, exists: (p: RelPath) => boolean): RelPath {
  const dir = parentOf(path);
  const base = path.slice(dir === "" ? 0 : dir.length + 1);
  const dot = base.lastIndexOf(".");
  const ext = dot > 0 ? base.slice(dot) : "";
  let stem = dot > 0 ? base.slice(0, dot) : base;
  const name = deviceName.replace(/[^A-Za-z0-9 _-]/g, "").slice(0, DEFAULTS.deviceNameMaxChars);
  const iso = new Date(at).toISOString();
  const stamp = `${iso.slice(0, 10)} ${iso.slice(11, 13)}${iso.slice(14, 16)}${iso.slice(17, 19)}`;
  for (let n = 1; ; n++) {
    const suffix = ` (conflict from ${name} ${stamp}${n > 1 ? ` ${n}` : ""})${ext}`;
    while (utf8Length(stem + suffix) > DEFAULTS.segmentMaxBytes && stem.length > 0) stem = Array.from(stem).slice(0, -1).join("");
    const candidate = (dir === "" ? "" : dir + "/") + stem + suffix;
    if (!exists(candidate)) return candidate;
  }
}

// ---------------------------------------------------------------------------------------------
// In-memory fake (webdav.md §12.4)
// ---------------------------------------------------------------------------------------------

export interface InMemoryFilesServiceOptions {
  caps?: Caps;
  /** Injectable clock (ms). */
  now?: () => TimestampMs;
  spaces?: { spaceId: SpaceId; name: string; davName?: string; caseInsensitive?: boolean; createdAt?: TimestampMs }[];
  /** Agent namespaces, e.g. `agt_claude` (case-sensitive, no guard). */
  agentNamespaces?: NamespaceId[];
  massDeleteMinFiles?: number;
  massDeletePercent?: number;
  /** Ingest buffer size; default workerChunkBytes (4 MiB). Tests may lower it. */
  ingestChunkBytes?: number;
}

interface NsState {
  id: NamespaceId;
  space: Space | null;
  caseInsensitive: boolean;
  createdAt: TimestampMs;
  head: number;
  entries: Map<RelPath, Entry>;
  history: Map<RelPath, { seq: number; entry: Entry | null }[]>;
  log: ChangeRecord[];
  props: Map<RelPathOrRoot, DeadProp[]>;
}

type StoredLock = Lock & { token: LockToken };
const CROCKFORD = "0123456789abcdefghjkmnpqrstvwxyz";
const clone = <T>(v: T): T => structuredClone(v);
const withoutChunks = (e: Entry): Entry => {
  const { chunks: _chunks, ...rest } = e;
  return rest;
};

export class InMemoryFilesService implements FilesService {
  /** Blobs by SHA-256. */
  readonly blobs = new Map<Sha256, Uint8Array<ArrayBuffer>>();
  private readonly capsValue: Caps;
  private readonly now: () => TimestampMs;
  private readonly namespaces = new Map<NamespaceId, NsState>();
  private readonly lockStore = new Map<LockToken, StoredLock>();
  private readonly tombstones = new Map<LockToken, { lock: StoredLock; at: TimestampMs }>();
  private readonly seenStore = new Map<string, { etag: Etag; at: TimestampMs }>();
  private readonly idempotency = new Map<string, { hash: string; result: CommitResult; at: TimestampMs }>();
  private readonly guardStore = new Map<string, GuardConfirmation>();
  private readonly massDeleteMinFiles: number;
  private readonly massDeletePercent: number;
  private readonly ingestChunkBytes: number;

  constructor(opts: InMemoryFilesServiceOptions = {}) {
    this.capsValue = opts.caps ?? capsFor("paid");
    this.now = opts.now ?? Date.now;
    this.massDeleteMinFiles = opts.massDeleteMinFiles ?? DEFAULTS.massDeleteMinFiles;
    this.massDeletePercent = opts.massDeletePercent ?? DEFAULTS.massDeletePercent;
    this.ingestChunkBytes = opts.ingestChunkBytes ?? DEFAULTS.workerChunkBytes;
    for (const s of opts.spaces ?? []) {
      const createdAt = s.createdAt ?? this.now();
      const space: Space = {
        spaceId: s.spaceId,
        name: s.name,
        davName: s.davName ?? s.name,
        caseInsensitive: s.caseInsensitive ?? true,
        createdAt,
        headSeq: 0,
        trackedFiles: 0,
        totalBytes: 0,
      };
      this.namespaces.set(s.spaceId, this.newNs(s.spaceId, space, space.caseInsensitive, createdAt));
    }
    for (const id of opts.agentNamespaces ?? []) this.namespaces.set(id, this.newNs(id, null, false, this.now()));
  }

  // -- test helpers -------------------------------------------------------------------------

  /** Current head seq of a namespace. */
  head(ns: NamespaceId): number {
    return this.ns(ns).head;
  }
  /** The change feed of a namespace (state.md §6). */
  changeLog(ns: NamespaceId): ChangeRecord[] {
    return clone(this.ns(ns).log);
  }
  /** Pending and resolved guard confirmations. */
  guards(): GuardConfirmation[] {
    return clone([...this.guardStore.values()]);
  }
  /** Drops the `seen` records of a deleted app password (webdav.md §12.3). */
  forgetPrincipal(principalId: string): void {
    for (const key of [...this.seenStore.keys()]) if (key.startsWith(principalId + "\n")) this.seenStore.delete(key);
  }

  // -- FilesService -------------------------------------------------------------------------

  async caps(): Promise<Caps> {
    return clone(this.capsValue);
  }

  async listSpaces(p: FilesPrincipal): Promise<SpaceInfo[]> {
    return [...this.namespaces.values()]
      .filter((n) => n.space !== null && this.spaceAllowed(p, n.id))
      .map((n) => clone(n.space!));
  }

  async resolveSpace(p: FilesPrincipal, davName: string): Promise<SpaceInfo | null> {
    const wanted = davName.toLowerCase();
    const hit = [...this.namespaces.values()].find((n) => n.space?.davName.toLowerCase() === wanted);
    if (!hit) return null;
    if (!this.spaceAllowed(p, hit.id)) throw new FilesError("space_not_allowed", "this app password cannot access the space", { spaceId: hit.id });
    return clone(hit.space!);
  }

  async stat(p: FilesPrincipal, ns: NamespaceId, path: RelPathOrRoot, opts: { atSeq?: number } = {}): Promise<Entry | null> {
    const n = this.access(p, ns, false);
    validatePath(path, true);
    const e = this.entryAt(n, path, opts.atSeq);
    return e ? clone(e) : null;
  }

  async list(p: FilesPrincipal, ns: NamespaceId, dir: RelPathOrRoot, opts: ListOptions = {}): Promise<ListResult> {
    const n = this.access(p, ns, false);
    validatePath(dir, true);
    const d = this.entryAt(n, dir);
    if (!d || d.kind !== "dir") throw new FilesError("not_found", "no such directory", { path: dir });
    const children = [...n.entries.values()]
      .filter((e) => parentOf(e.path) === dir)
      .sort((a, b) => (a.kind === "dir") !== (b.kind === "dir") ? (a.kind === "dir" ? -1 : 1) : compareCodePoints(a.path, b.path));
    const start = opts.cursor ? children.findIndex((e) => compareCodePoints(e.path, opts.cursor!) === 0) + 1 : 0;
    const limit = Math.min(opts.limit ?? DEFAULTS.pageMax, DEFAULTS.pageMax);
    const page = children.slice(start, start + limit);
    const more = start + limit < children.length;
    return { entries: page.map((e) => clone(withoutChunks(e))), nextCursor: more ? page[page.length - 1]!.path : null };
  }

  async openRead(p: FilesPrincipal, ns: NamespaceId, path: RelPath, opts: OpenReadOptions = {}): Promise<ReadResult> {
    const n = this.access(p, ns, false);
    validatePath(path);
    const entry = this.entryAt(n, path, opts.atSeq);
    if (!entry) throw new FilesError("not_found", "no such file", { path });
    if (entry.kind !== "file") throw new FilesError("invalid_request", "not a file", { field: "path", reason: "not_a_file" });
    if (opts.ifMatch !== undefined && opts.ifMatch !== entry.etag) throw new FilesError("precondition_failed", "etag does not match");
    const chunks = entry.chunks ?? [];
    if (chunks.length > this.capsValue.downloadMaxChunkReads) {
      throw new FilesError("too_large", "too many chunks for one download", {
        limitName: "downloadMaxChunkReads",
        limit: this.capsValue.downloadMaxChunkReads,
        actual: chunks.length,
      });
    }
    let offset = 0;
    let length = entry.size;
    if (opts.range) {
      if ("suffix" in opts.range) {
        length = Math.min(opts.range.suffix, entry.size);
        offset = entry.size - length;
        if (length <= 0) throw new FilesError("range_not_satisfiable", "empty range", { size: entry.size });
      } else {
        offset = opts.range.offset;
        if (offset >= entry.size) throw new FilesError("range_not_satisfiable", "range starts after the end", { size: entry.size });
        length = Math.min(opts.range.length ?? entry.size - offset, entry.size - offset);
      }
    }
    const pieces: Uint8Array<ArrayBuffer>[] = [];
    let pos = 0;
    for (const c of chunks) {
      const blob = this.blobs.get(c.sha256);
      if (!blob) throw new FilesError("blob_missing", "an entry references a blob that is not stored", { sha256: c.sha256 });
      const from = Math.max(offset, pos);
      const to = Math.min(offset + length, pos + c.size);
      if (from < to) pieces.push(blob.slice(from - pos, to - pos));
      pos += c.size;
    }
    const body = new ReadableStream<Uint8Array>({
      start(controller) {
        for (const piece of pieces) controller.enqueue(piece);
        controller.close();
      },
    });
    return { entry: clone(entry), status: opts.range ? 206 : 200, range: opts.range ? { offset, length } : null, size: entry.size, body };
  }

  async ingest(p: FilesPrincipal, body: ReadableStream<Uint8Array>, opts: IngestOptions): Promise<IngestResult> {
    if (p.kind === "admin") throw new FilesError("forbidden", "admin tokens do not upload blobs (auth.md §12)");
    if (p.kind === "app_password" && p.readOnly) throw new FilesError("read_only", "read-only app password");
    const tooLarge = (actual: number | null) =>
      new FilesError("too_large", `the body is larger than ${opts.maxBytes} bytes`, {
        limitName: "webdavPutMaxBytes",
        limit: opts.maxBytes,
        ...(actual === null ? {} : { actual }),
      });
    if (opts.declaredLength !== null && opts.declaredLength > opts.maxBytes) throw tooLarge(opts.declaredLength);
    const reader = body.getReader();
    const chunks: Chunk[] = [];
    const buf = new Uint8Array(this.ingestChunkBytes);
    let fill = 0;
    let size = 0;
    let crc = 0;
    const flush = async () => {
      if (fill === 0) return;
      const bytes = buf.slice(0, fill);
      const sha256 = await sha256Hex(bytes);
      if (!this.blobs.has(sha256)) this.blobs.set(sha256, bytes);
      chunks.push({ sha256, size: fill });
      crc = crc32(bytes, crc);
      fill = 0;
    };
    try {
      for (;;) {
        if (opts.signal?.aborted) throw opts.signal.reason ?? new FilesError("bad_request", "ingest aborted");
        const { done, value } = await reader.read();
        if (done) break;
        size += value.byteLength;
        if (size > opts.maxBytes) throw tooLarge(null);
        for (let off = 0; off < value.byteLength; ) {
          const n = Math.min(buf.byteLength - fill, value.byteLength - off);
          buf.set(value.subarray(off, off + n), fill);
          fill += n;
          off += n;
          if (fill === buf.byteLength) await flush();
        }
      }
      await flush();
    } catch (err) {
      await reader.cancel(err).catch(() => undefined);
      throw err;
    }
    return { size, chunks, crc32: crc32Hex(crc), contentId: await contentIdOf(chunks) };
  }

  async commit(p: FilesPrincipal, ns: NamespaceId, req: CommitRequest): Promise<CommitResult> {
    const n = this.access(p, ns, true);
    const options = { autoParents: false, force: false, lockTokens: [] as string[], clientGuard: null, onConflict: "fail", ...req.options };
    if (p.kind === "app_password") options.force = false;
    if (options.force && p.kind !== "web_session") throw new FilesError("forbidden", "force needs the owner (a web session)");
    this.validateCommit(req);
    const now = this.now();
    this.checkPathRules(n, p, req, now);
    const hash = JSON.stringify(req);

    const idemKey = `${ns}\n${req.idempotencyKey}`;
    const prior = this.idempotency.get(idemKey);
    if (prior && now - prior.at < DEFAULTS.idempotencyTtlMs) {
      if (prior.hash !== hash) throw new FilesError("idempotency_mismatch", "idempotency key reused with another body");
      return clone(prior.result);
    }

    this.checkLocks(n, p, req.changes, options.lockTokens, options.force);

    let changes = req.changes;
    let conflictCopy: CommitResult["conflictCopy"] = null;
    const conflicts = this.baseConflicts(n, changes);
    if (conflicts.length > 0) {
      const only = changes[0]!;
      if (options.onConflict === "conflict_copy" && changes.length === 1 && only.op === "put") {
        const path = conflictCopyPath(only.path, p.name, now, (c) => this.exists(n, c));
        changes = [{ ...only, path, base: { absent: true }, conflictOf: { path: only.path, deviceName: p.name, at: now } }];
        conflictCopy = { requestedPath: only.path, path };
      } else {
        throw new FilesError("conflict", "base preconditions failed", { conflicts });
      }
    }

    const seq = n.head + 1;
    const writer = { deviceId: p.id, deviceName: p.name };
    const plan = this.applyChanges(n, changes, seq, now, writer, options.autoParents);

    if (n.space !== null && (options.clientGuard || plan.deletedFiles.length > 0)) {
      const tracked = [...n.entries.values()].filter((e) => e.kind !== "dir").length;
      const threshold = Math.max(this.massDeleteMinFiles, Math.ceil((this.massDeletePercent / 100) * tracked));
      if (options.clientGuard || plan.deletedFiles.length > threshold) {
        const guard = this.guardFor(n, p, hash, options.clientGuard !== null, plan.deletedFiles, tracked, threshold, now);
        throw new FilesError("mass_delete_guard", "the commit deletes too many files and waits for confirmation", { ...guard });
      }
    }

    // Apply.
    n.entries = plan.entries;
    n.head = seq;
    for (const item of plan.items) {
      const versions = n.history.get(item.path) ?? [];
      versions.push({ seq, entry: item.entry });
      n.history.set(item.path, versions);
    }
    n.log.push({ seq, committedAt: now, deviceId: writer.deviceId, deviceName: writer.deviceName, message: req.message ?? null, items: plan.items });
    for (const [path, props] of plan.propMoves) {
      if (props === null) n.props.delete(path);
      else n.props.set(path, props);
    }
    for (const lock of this.lockStore.values()) {
      if (lock.namespace !== ns) continue;
      if (plan.droppedLockRoots.some((root) => inSubtree(root, lock.path))) {
        this.lockStore.delete(lock.token);
        continue;
      }
      const entry = n.entries.get(lock.path);
      if (entry && options.lockTokens.includes(lock.token) && plan.items.some((i) => i.path === lock.path && i.entry)) {
        lock.baseEtag = entry.kind === "dir" ? null : entry.etag;
        lock.lockNull = false;
      }
    }
    if (n.space) {
      const files = [...n.entries.values()].filter((e) => e.kind !== "dir");
      n.space.headSeq = seq;
      n.space.trackedFiles = files.length;
      n.space.totalBytes = files.reduce((sum, e) => sum + e.size, 0);
    }
    const result: CommitResult = { seq, committedAt: now, results: plan.results, conflictCopy };
    this.idempotency.set(idemKey, { hash, result: clone(result), at: now });
    return result;
  }

  readonly locks = {
    list: async (p: FilesPrincipal, ns: NamespaceId, opts: LockListOptions): Promise<Lock[]> => {
      this.access(p, ns, false);
      validatePath(opts.path, true);
      return this.activeLocks(ns)
        .filter(
          (l) =>
            l.path === opts.path ||
            (opts.includeAncestors && isAncestor(l.path, opts.path) && l.depth === "infinity") ||
            (opts.includeDescendants && isAncestor(opts.path, l.path)),
        )
        .map((l) => this.view(l, p));
    },

    acquire: async (p: FilesPrincipal, ns: NamespaceId, req: LockRequest): Promise<Lock> => {
      const n = this.access(p, ns, true);
      validatePath(req.path, true);
      if (req.kind === "webdav" && (req.reason !== "webdav" || req.informational)) {
        throw new FilesError("invalid_request", "webdav locks have reason webdav and are enforced", { field: "reason", reason: "kind_mismatch" });
      }
      if (req.reason === "editing" && !req.informational) {
        throw new FilesError("invalid_request", "editing locks are informational", { field: "informational", reason: "editing" });
      }
      const entry = this.entryAt(n, req.path);
      if (!entry) {
        const parent = this.entryAt(n, parentOf(req.path));
        if (!parent || parent.kind !== "dir") throw new FilesError("parent_missing", "the parent directory does not exist", { path: req.path });
      }
      if (!req.informational) {
        for (const l of this.activeLocks(ns)) {
          if (l.informational || !overlaps(l, req)) continue;
          if (l.scope === "exclusive" || req.scope === "exclusive") {
            throw new FilesError("locked", "an overlapping lock exists", { path: req.path, lock: this.view(l, p) });
          }
        }
      }
      const max = req.kind === "webdav" ? DEFAULTS.webdavLockTimeoutMaxS : DEFAULTS.fileLockMaxTtlS;
      const timeoutS = Math.max(1, Math.min(req.timeoutS, max));
      const now = this.now();
      const lock: StoredLock = {
        lockId: newId("lck_", now),
        token: `urn:uuid:${crypto.randomUUID()}`,
        namespace: ns,
        path: req.path,
        depth: req.depth,
        scope: req.scope,
        kind: req.kind,
        reason: req.reason,
        informational: req.informational,
        holder: { kind: p.kind, id: p.id, name: p.name },
        owner: req.owner,
        timeoutS,
        createdAt: now,
        expiresAt: now + timeoutS * 1000,
        lockNull: !entry,
        baseEtag: entry && entry.kind !== "dir" ? entry.etag : null,
      };
      this.lockStore.set(lock.token, lock);
      return clone(lock);
    },

    refresh: async (p: FilesPrincipal, ns: NamespaceId, token: LockToken, timeoutS: number): Promise<Lock> => {
      this.access(p, ns, false);
      const lock = this.activeLocks(ns).find((l) => l.token === token);
      if (!lock) throw new FilesError("not_found", "no such lock");
      if (!holds(lock, p)) throw new FilesError("forbidden", "only the holder can refresh a lock");
      const max = lock.kind === "webdav" ? DEFAULTS.webdavLockTimeoutMaxS : DEFAULTS.fileLockMaxTtlS;
      lock.timeoutS = Math.max(1, Math.min(timeoutS, max));
      lock.expiresAt = this.now() + lock.timeoutS * 1000;
      return clone(lock);
    },

    release: async (p: FilesPrincipal, ns: NamespaceId, token: LockToken, opts: { force?: boolean } = {}): Promise<void> => {
      this.access(p, ns, false);
      const lock = this.activeLocks(ns).find((l) => l.token === token);
      const dead = this.tombstones.get(token);
      if (!lock && dead && dead.lock.namespace === ns && holds(dead.lock, p)) return;
      if (!lock) throw new FilesError("not_found", "no such lock");
      const ownerForce = opts.force === true && p.kind === "web_session";
      if (!holds(lock, p) && !ownerForce) throw new FilesError("forbidden", "only the holder can release a lock");
      this.lockStore.delete(token);
    },

    tombstone: async (p: FilesPrincipal, ns: NamespaceId, path: RelPath, token: LockToken) => {
      this.access(p, ns, false);
      this.activeLocks(ns);
      const dead = this.tombstones.get(token);
      if (!dead || dead.lock.namespace !== ns || dead.lock.path !== path || !holds(dead.lock, p)) return null;
      if (this.now() - dead.at >= DEFAULTS.webdavSeenTtlMs) return null;
      return { baseEtag: dead.lock.baseEtag };
    },
  };

  readonly props = {
    get: async (p: FilesPrincipal, ns: NamespaceId, paths: RelPathOrRoot[]): Promise<Map<RelPathOrRoot, DeadProp[]>> => {
      const n = this.access(p, ns, false);
      return new Map(paths.map((path) => [path, clone(n.props.get(path) ?? [])]));
    },

    patch: async (
      p: FilesPrincipal,
      ns: NamespaceId,
      path: RelPathOrRoot,
      ops: PropPatchOp[],
      opts: { lockTokens: LockToken[] },
    ): Promise<PropPatchResult> => {
      const n = this.access(p, ns, true);
      validatePath(path, true);
      const lockNull = this.activeLocks(ns).some((l) => l.lockNull && l.path === path);
      if (!this.entryAt(n, path) && !lockNull) throw new FilesError("not_found", "no such resource", { path });
      this.checkLocks(n, p, [{ op: "mkdir", path, base: { any: true }, mtimeMs: 0 }], opts.lockTokens, false);
      const working = clone(n.props.get(path) ?? []);
      const names = ops.map((o) => (o.op === "set" ? { ns: o.prop.ns, name: o.prop.name } : { ns: o.ns, name: o.name }));
      let failed: { index: number; status: 403 | 507 } | null = null;
      for (const [index, op] of ops.entries()) {
        const id = names[index]!;
        if (id.ns === "DAV:") {
          failed = { index, status: 403 };
          break;
        }
        const at = working.findIndex((d) => d.ns === id.ns && d.name === id.name);
        if (op.op === "remove") {
          if (at >= 0) working.splice(at, 1);
          continue;
        }
        if (at >= 0) working[at] = clone(op.prop);
        else working.push(clone(op.prop));
        const total = working.reduce((sum, d) => sum + utf8Length(d.ns) + utf8Length(d.name) + utf8Length(d.valueXml), 0);
        if (
          working.length > DEFAULTS.webdavDeadPropsMax ||
          utf8Length(op.prop.valueXml) > DEFAULTS.webdavDeadPropValueMaxBytes ||
          total > DEFAULTS.webdavDeadPropsTotalMaxBytes
        ) {
          failed = { index, status: 507 };
          break;
        }
      }
      if (failed) {
        const results = names.map((id, i) => ({ ...id, status: i === failed!.index ? failed!.status : (424 as const) }));
        return { ok: false, results };
      }
      if (working.length === 0) n.props.delete(path);
      else n.props.set(path, working);
      return { ok: true, results: names.map((id) => ({ ...id, status: 200 as const })) };
    },
  };

  readonly seen = {
    record: async (p: FilesPrincipal, ns: NamespaceId, path: RelPath, etag: Etag): Promise<void> => {
      this.access(p, ns, false);
      if (p.kind !== "app_password") return;
      this.seenStore.set(`${p.id}\n${ns}\n${path}`, { etag, at: this.now() });
    },
    get: async (p: FilesPrincipal, ns: NamespaceId, path: RelPath): Promise<Etag | null> => {
      this.access(p, ns, false);
      if (p.kind !== "app_password") return null;
      const hit = this.seenStore.get(`${p.id}\n${ns}\n${path}`);
      return hit && this.now() - hit.at < DEFAULTS.webdavSeenTtlMs ? hit.etag : null;
    },
  };

  // -- internals ----------------------------------------------------------------------------

  private newNs(id: NamespaceId, space: Space | null, caseInsensitive: boolean, createdAt: TimestampMs): NsState {
    return { id, space, caseInsensitive, createdAt, head: 0, entries: new Map(), history: new Map(), log: [], props: new Map() };
  }

  private ns(id: NamespaceId): NsState {
    const n = this.namespaces.get(id);
    if (!n) throw new FilesError("not_found", "no such namespace", { namespace: id });
    return n;
  }

  private spaceAllowed(p: FilesPrincipal, ns: NamespaceId): boolean {
    return p.kind !== "app_password" || p.spaces === null || p.spaces.includes(ns);
  }

  private access(p: FilesPrincipal, ns: NamespaceId, write: boolean): NsState {
    const n = this.ns(ns);
    // auth.md §12: admin tokens reach no namespace; only devices reach agent namespaces.
    if (p.kind === "admin") throw new FilesError("forbidden", "admin tokens do not reach space files (auth.md §12)");
    if (n.space === null && p.kind !== "device") throw new FilesError("forbidden", "only devices reach agent namespaces");
    if (p.kind === "app_password") {
      if (!this.spaceAllowed(p, ns)) throw new FilesError("space_not_allowed", "this app password cannot access the space", { spaceId: ns });
      if (write && p.readOnly) throw new FilesError("read_only", "read-only app password");
    }
    return n;
  }

  private rootEntry(n: NsState): Entry {
    return {
      path: "",
      kind: "dir",
      version: 0,
      size: 0,
      mtimeMs: n.createdAt,
      exec: false,
      etag: null,
      deviceId: "router",
      deviceName: "Lunafold",
      committedAt: n.createdAt,
      conflictOf: null,
    };
  }

  private entryAt(n: NsState, path: RelPathOrRoot, atSeq?: number): Entry | null {
    if (path === "") return this.rootEntry(n);
    if (atSeq === undefined) return n.entries.get(path) ?? null;
    const versions = n.history.get(path) ?? [];
    let found: Entry | null = null;
    for (const v of versions) if (v.seq <= atSeq) found = v.entry;
    return found;
  }

  private exists(n: NsState, path: RelPath): boolean {
    if (n.entries.has(path)) return true;
    if (!n.caseInsensitive) return false;
    const fold = foldPath(path);
    return [...n.entries.keys()].some((k) => foldPath(k) === fold);
  }

  /**
   * state.md §4.2 step 2: never-synced paths (§10.3, every namespace; overrides only in spaces) and protected paths
   * (§10.4, spaces). A case-insensitive space compares folded; a recursive delete, move or copy is checked on every
   * entry it removes or creates (webdav.md §1).
   */
  private checkPathRules(n: NsState, p: FilesPrincipal, req: CommitRequest, now: TimestampMs): void {
    const ci = n.caseInsensitive;
    const members = (root: RelPath) => [...n.entries.keys()].filter((k) => inSubtree(root, k)).sort(compareCodePoints);
    for (const c of req.changes) {
      const twoPaths = c.op === "move" || c.op === "copy";
      const written = twoPaths ? c.to : c.path;
      const laptopOverride =
        n.space !== null && c.op === "put" && c.neverSyncOverride === true && p.kind === "device" && p.deviceKind === "laptop";
      if (c.op !== "delete" && isNeverSyncedIn(written, ci) && !laptopOverride)
        throw new FilesError("never_synced_path", "this path is never synced", { path: written });
      if (n.space === null || p.kind === "device") continue;
      let touched: RelPath[];
      if (c.op === "delete") touched = [c.path, ...members(c.path)];
      else if (c.op === "move" || c.op === "copy") {
        const source = members(c.from);
        const caseOnly = c.op === "move" && ci && foldPath(c.from) === foldPath(c.to);
        touched = [c.from, c.to, ...(c.op === "move" ? source : []), ...source.map((k) => c.to + k.slice(c.from.length)), ...(caseOnly ? [] : members(c.to))];
      } else touched = [c.path];
      if (req.options?.autoParents === true) {
        const created: RelPath[] = [];
        for (let a = parentOf(written); a !== "" && !this.exists(n, a); a = parentOf(a)) created.unshift(a);
        touched.push(...created);
      }
      const hit = touched.find((t) => isProtectedIn(t, ci));
      if (hit === undefined) continue;
      if (p.kind !== "web_session" || req.options?.allowProtected !== true)
        throw new FilesError("protected_path", "this path is protected", { path: hit });
      if (p.stepUpAt === undefined || now - p.stepUpAt > DEFAULTS.stepUpMaxAgeMs)
        throw new FilesError("step_up_required", "changing a protected path needs a fresh passkey step-up");
    }
  }

  private activeLocks(ns: NamespaceId): StoredLock[] {
    const now = this.now();
    const out: StoredLock[] = [];
    for (const l of this.lockStore.values()) {
      if (l.expiresAt <= now) {
        this.lockStore.delete(l.token);
        if (l.kind === "webdav") this.tombstones.set(l.token, { lock: l, at: l.expiresAt });
      } else if (l.namespace === ns) out.push(l);
    }
    return out;
  }

  private view(lock: StoredLock, p: FilesPrincipal): Lock {
    const copy: Lock = clone(lock);
    if (!holds(lock, p)) copy.token = null;
    return copy;
  }

  private validateCommit(req: CommitRequest): void {
    const invalid = (reason: string, field = "changes") => new FilesError("invalid_request", `invalid commit: ${reason}`, { field, reason });
    if (req.changes.length < 1 || req.changes.length > DEFAULTS.commitMaxChanges) throw invalid("change_count");
    if (req.options?.onConflict === "conflict_copy" && (req.changes.length !== 1 || req.changes[0]!.op !== "put")) {
      throw invalid("conflict_copy_needs_one_put", "options.onConflict");
    }
    const touched: { path: string; recursive: boolean }[] = [];
    for (const c of req.changes) {
      for (const path of changePaths(c)) validatePath(path);
      if (c.op === "move" || c.op === "copy") {
        if (c.from === c.to || isAncestor(c.from, c.to)) throw invalid("target_inside_source");
        touched.push({ path: c.to, recursive: true });
        if (c.op === "move") touched.push({ path: c.from, recursive: true });
      } else {
        // A delete covers its subtree only when it says so: a directory's entries and then the directory are one commit.
        touched.push({ path: c.path, recursive: c.op === "delete" && c.recursive === true });
      }
    }
    for (let i = 0; i < touched.length; i++) {
      for (let j = i + 1; j < touched.length; j++) {
        const a = touched[i]!;
        const b = touched[j]!;
        const clash = a.path === b.path || (a.recursive && isAncestor(a.path, b.path)) || (b.recursive && isAncestor(b.path, a.path));
        if (clash) throw invalid("overlapping_changes");
      }
    }
  }

  private checkLocks(n: NsState, p: FilesPrincipal, changes: readonly Change[], lockTokens: readonly string[], force: boolean): void {
    const targets: { path: string; recursive: boolean }[] = [];
    for (const c of changes) {
      if (c.op === "move") targets.push({ path: c.from, recursive: true }, { path: c.to, recursive: true });
      else if (c.op === "copy") targets.push({ path: c.to, recursive: true });
      else targets.push({ path: c.path, recursive: c.op === "delete" });
    }
    for (const lock of this.activeLocks(n.id)) {
      if (lock.informational) continue;
      const exempt = (holds(lock, p) && (p.kind === "device" || p.kind === "web_session")) || lockTokens.includes(lock.token) || force;
      if (exempt) continue;
      for (const t of targets) {
        const covers =
          lock.path === t.path || (lock.depth === "infinity" && isAncestor(lock.path, t.path)) || (t.recursive && isAncestor(t.path, lock.path));
        if (covers) throw new FilesError("locked", "an enforced lock covers the path", { path: t.path, lock: this.view(lock, p) });
      }
    }
  }

  private baseConflicts(n: NsState, changes: readonly Change[]): JsonObject[] {
    const conflicts: JsonObject[] = [];
    const check = (path: string, base: Change["base"] | undefined) => {
      if (!base) return;
      const current = n.entries.get(path) ?? null;
      const ok =
        "any" in base ||
        ("absent" in base && current === null) ||
        ("version" in base && current?.version === base.version) ||
        ("etag" in base && current?.etag === base.etag);
      if (!ok) conflicts.push({ path, expected: base, current: current ? withoutChunks(current) : null });
    };
    for (const c of changes) {
      if (c.op === "move") {
        check(c.from, c.base);
        check(c.to, c.toBase ?? { absent: true });
      } else if (c.op === "copy") {
        check(c.from, c.base ?? { any: true });
        check(c.to, c.toBase ?? { absent: true });
      } else {
        check(c.path, c.base);
      }
    }
    return conflicts;
  }

  private applyChanges(
    n: NsState,
    changes: readonly Change[],
    seq: number,
    now: TimestampMs,
    writer: { deviceId: string; deviceName: string },
    autoParents: boolean,
  ) {
    const w = new Map(n.entries);
    const items: ChangeItem[] = [];
    const results: CommitResultItem[] = [];
    const deletedFiles: RelPath[] = [];
    const propMoves = new Map<RelPathOrRoot, DeadProp[] | null>();
    const droppedLockRoots: RelPath[] = [];
    const props = (path: string) => (propMoves.has(path) ? propMoves.get(path) ?? null : n.props.get(path) ?? null);
    let affectedTotal = 0;
    const stamp = (e: Omit<Entry, "version" | "committedAt" | "deviceId" | "deviceName">): Entry => ({
      ...e,
      version: seq,
      committedAt: now,
      deviceId: writer.deviceId,
      deviceName: writer.deviceName,
    });
    const subtree = (root: string) => [...w.values()].filter((e) => inSubtree(root, e.path)).sort((a, b) => compareCodePoints(a.path, b.path));
    const caseCheck = (path: string, ignoreRoot?: string) => {
      if (!n.caseInsensitive) return;
      const fold = foldPath(path);
      for (const k of w.keys()) {
        if (k !== path && foldPath(k) === fold && !(ignoreRoot !== undefined && inSubtree(ignoreRoot, k))) {
          throw new FilesError("case_conflict", "a path differing only in case exists", { path, existingPath: k });
        }
      }
    };
    const ensureParent = (path: string) => {
      const parent = parentOf(path);
      if (parent === "") return;
      const e = w.get(parent);
      if (e?.kind === "dir") return;
      if (e) throw new FilesError("parent_not_dir", "an ancestor is a file or symlink", { path, blockingPath: parent });
      if (!autoParents) throw new FilesError("parent_missing", "the parent directory does not exist", { path });
      ensureParent(parent);
      caseCheck(parent);
      const dir = stamp({ path: parent, kind: "dir", size: 0, mtimeMs: now, exec: false, etag: null, conflictOf: null });
      w.set(parent, dir);
      items.push({ path: parent, op: "mkdir", entry: dir, movedFrom: null });
    };
    const remove = (root: string) => {
      for (const e of subtree(root)) {
        w.delete(e.path);
        if (props(e.path)) propMoves.set(e.path, null);
        items.push({ path: e.path, op: "delete", entry: null, movedFrom: null });
      }
    };

    for (const c of changes) {
      if (c.op === "put" || c.op === "mkdir") {
        const previous = w.get(c.path) ?? null;
        if (c.op === "put" && previous?.kind === "dir") {
          throw new FilesError("conflict", "a directory cannot be replaced by a file", { conflicts: [{ path: c.path, expected: c.base, current: withoutChunks(previous) }] });
        }
        if (c.op === "mkdir" && previous && previous.kind !== "dir") {
          throw new FilesError("conflict", "a file cannot be replaced by a directory", { conflicts: [{ path: c.path, expected: c.base, current: withoutChunks(previous) }] });
        }
        ensureParent(c.path);
        caseCheck(c.path);
        const entry =
          c.op === "mkdir"
            ? stamp({ path: c.path, kind: "dir", size: 0, mtimeMs: c.mtimeMs, exec: false, etag: null, conflictOf: null })
            : c.kind === "file"
              ? stamp({
                  path: c.path,
                  kind: "file",
                  size: c.size,
                  mtimeMs: c.mtimeMs,
                  exec: c.exec ?? false,
                  chunks: clone(c.chunks ?? []),
                  crc32: c.crc32!,
                  contentId: c.contentId,
                  etag: etagOf(c.contentId),
                  conflictOf: c.conflictOf ?? null,
                })
              : stamp({
                  path: c.path,
                  kind: "symlink",
                  size: c.size,
                  mtimeMs: c.mtimeMs,
                  exec: false,
                  contentId: c.contentId,
                  etag: etagOf(c.contentId),
                  target: c.target!,
                  conflictOf: c.conflictOf ?? null,
                });
        w.set(c.path, entry);
        items.push({ path: c.path, op: c.op, entry, movedFrom: null });
        results.push({ op: c.op, path: c.path, entry: withoutChunks(entry), previous: previous && withoutChunks(previous), affected: 1 });
        affectedTotal += 1;
      } else if (c.op === "delete") {
        const previous = w.get(c.path);
        if (!previous) throw new FilesError("not_found", "nothing to delete", { path: c.path });
        const tree = subtree(c.path);
        if (previous.kind === "dir" && tree.length > 1 && !c.recursive) throw new FilesError("dir_not_empty", "the directory is not empty", { path: c.path });
        const kept = c.recursive === true && c.seenSeq !== undefined ? unseenBy(tree, c.path, c.seenSeq) : null;
        if (kept === null) {
          for (const e of tree) if (e.kind !== "dir") deletedFiles.push(e.path);
          remove(c.path);
          droppedLockRoots.push(c.path);
          results.push({ op: "delete", path: c.path, entry: null, previous: withoutChunks(previous), affected: tree.length });
          affectedTotal += tree.length;
        } else {
          // state.md §4.1: what the writer had not seen stays, with the directories above it.
          const gone = tree.filter((e) => !kept.stay.has(e.path));
          for (const e of gone) {
            if (e.kind !== "dir") deletedFiles.push(e.path);
            w.delete(e.path);
            if (props(e.path)) propMoves.set(e.path, null);
            items.push({ path: e.path, op: "delete", entry: null, movedFrom: null });
            if (kept.stay.has(parentOf(e.path))) droppedLockRoots.push(e.path);
          }
          const stays = withoutChunks(previous);
          results.push({ op: "delete", path: c.path, entry: stays, previous: stays, affected: gone.length, kept: { count: kept.kept.length, paths: kept.kept.slice(0, KEPT_PATHS_MAX) } });
          affectedTotal += gone.length;
        }
      } else {
        const source = w.get(c.from);
        if (!source) throw new FilesError("not_found", "the source does not exist", { path: c.from });
        const replaced = w.get(c.to) ?? null;
        const caseOnly = c.op === "move" && n.caseInsensitive && foldPath(c.from) === foldPath(c.to);
        if (replaced && !caseOnly) remove(c.to);
        ensureParent(c.to);
        caseCheck(c.to, caseOnly ? c.from : undefined);
        const tree = subtree(c.from);
        if (c.op === "move") {
          remove(c.from);
          droppedLockRoots.push(c.from);
        }
        let top: Entry | null = null;
        for (const e of tree) {
          const path = c.to + e.path.slice(c.from.length);
          const mtimeMs = c.op === "move" && e.path === c.from && c.mtimeMs !== undefined ? c.mtimeMs : e.mtimeMs;
          const { version: _v, committedAt: _c, deviceId: _d, deviceName: _n, ...body } = e;
          const moved = stamp({ ...body, path, mtimeMs });
          w.set(path, moved);
          const p = props(e.path) ?? n.props.get(e.path) ?? null;
          if (p) propMoves.set(path, clone(p));
          items.push({ path, op: e.kind === "dir" ? "mkdir" : "put", entry: moved, movedFrom: c.op === "move" ? e.path : null });
          if (e.path === c.from) top = moved;
        }
        results.push({ op: c.op, path: c.to, entry: withoutChunks(top!), previous: replaced && withoutChunks(replaced), affected: tree.length });
        affectedTotal += tree.length;
      }
    }
    if (affectedTotal > DEFAULTS.commitMaxAffectedEntries) {
      throw new FilesError("too_large", "the commit touches too many entries", {
        limitName: "commitMaxAffectedEntries",
        limit: DEFAULTS.commitMaxAffectedEntries,
        actual: affectedTotal,
      });
    }
    return { entries: w, items, results, deletedFiles, propMoves, droppedLockRoots };
  }

  private guardFor(
    n: NsState,
    p: FilesPrincipal,
    hash: string,
    client: boolean,
    deleted: RelPath[],
    tracked: number,
    threshold: number,
    now: TimestampMs,
  ): GuardConfirmation {
    const key = `${n.id}\n${hash}`;
    const existing = this.guardStore.get(key);
    if (existing && existing.state === "pending" && existing.expiresAt > now) return clone(existing);
    const guard: GuardConfirmation = {
      confirmationId: newId("cnf_", now),
      namespace: n.id,
      principal: { kind: p.kind, id: p.id, name: p.name },
      reason: client ? "client_batch_threshold" : "server_threshold",
      deleteCount: deleted.length,
      trackedCount: tracked,
      threshold,
      samplePaths: deleted.slice(0, 20),
      state: "pending",
      createdAt: now,
      expiresAt: now + DEFAULTS.guardConfirmationTtlDays * 86400000,
      resolvedSeq: null,
    };
    this.guardStore.set(key, guard);
    return clone(guard);
  }
}

function changePaths(c: Change): string[] {
  return c.op === "move" || c.op === "copy" ? [c.from, c.to] : [c.path];
}

function overlaps(a: { path: string; depth: LockDepth }, b: { path: string; depth: LockDepth }): boolean {
  return a.path === b.path || (a.depth === "infinity" && isAncestor(a.path, b.path)) || (b.depth === "infinity" && isAncestor(b.path, a.path));
}

function holds(lock: Lock, p: FilesPrincipal): boolean {
  return lock.holder.kind === p.kind && lock.holder.id === p.id;
}

/** `<prefix><ulid>` with a lowercase Crockford ULID. */
function newId(prefix: string, now: TimestampMs): string {
  let time = "";
  let t = now;
  for (let i = 0; i < 10; i++) {
    time = CROCKFORD[t % 32] + time;
    t = Math.floor(t / 32);
  }
  const random = crypto.getRandomValues(new Uint8Array(16));
  let rand = "";
  for (const b of random) rand += CROCKFORD[b % 32];
  return prefix + time + rand;
}
