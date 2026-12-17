// Per-request state for a request inside a space: the principal, the target path, memoized index and lock lookups,
// the parsed `If` header and its evaluation (webdav.md §9), and the commit helper.
import { FilesError, type SpaceInfo } from "../../../contracts/ts/src/files-service.ts";
import { DEFAULTS, type Base, type Change, type CommitOptions, type CommitResult, type Entry, type Lock } from "../../../contracts/ts/src/index.ts";
import { parseEtagList, strongMatch, weakMatch } from "./conditions.ts";
import { lockedError, preconditionFailed, type MapContext } from "./errors.ts";
import { evaluateIf, parseIfHeader, submittedTokens, type ConditionState, type IfList } from "./ifheader.ts";
import type { AppPasswordPrincipal, WebDavContext } from "./index.ts";
import { hrefOf, isAncestor, resolveRef } from "./paths.ts";
import { newUlid } from "./ulid.ts";

/** Whether `lock` covers `path`: its root, or a depth-infinity lock on an ancestor (state.md §11.2). */
export const covers = (lock: Lock, path: string) => lock.path === path || (lock.depth === "infinity" && isAncestor(lock.path, path));

const NO_STATE: ConditionState = { etag: null, hasToken: async () => false };

export class DavRequest {
  readonly ns: string;
  private readonly stats = new Map<string, Promise<Entry | null>>();
  private readonly locksAt = new Map<string, Promise<Lock[]>>();
  private readonly tombstones = new Map<string, Promise<{ baseEtag: string | null } | null>>();
  private ifLists: IfList[] | null | undefined;
  private ifResult: Promise<IfList | null> | undefined;
  /** Set once the request names its own base version: `conflict` then answers `412` (webdav.md §10). */
  explicit = false;

  constructor(
    readonly request: Request,
    readonly ctx: WebDavContext,
    readonly principal: AppPasswordPrincipal,
    readonly space: SpaceInfo,
    /** The space name as the request spelled it (hrefs echo it, so clients recognise their own URLs). */
    readonly davName: string,
    readonly path: string,
    /** Origins that count as this server (request origin, `LUNAFOLD_ORIGIN`). */
    readonly origins: readonly string[],
  ) {
    this.ns = space.spaceId;
  }

  get files() {
    return this.ctx.files;
  }

  get method(): string {
    return this.request.method.toUpperCase();
  }

  header(name: string): string | null {
    return this.request.headers.get(name);
  }

  href(path: string, collection: boolean): string {
    return hrefOf(this.davName, path, collection);
  }

  mapContext(): MapContext {
    return { method: this.method, explicitBase: this.explicit, href: (p) => this.href(p, false), now: () => this.ctx.now() };
  }

  stat(path: string): Promise<Entry | null> {
    let hit = this.stats.get(path);
    if (!hit) {
      hit = this.files.stat(this.principal, this.ns, path);
      this.stats.set(path, hit);
    }
    return hit;
  }

  /** Active locks on `path` or on an ancestor with depth infinity (tokens only for the caller's own locks). */
  coveringLocks(path: string): Promise<Lock[]> {
    let hit = this.locksAt.get(path);
    if (!hit) {
      hit = this.files.locks.list(this.principal, this.ns, { path, includeAncestors: true, includeDescendants: false });
      this.locksAt.set(path, hit);
    }
    return hit;
  }

  async lockNullAt(path: string): Promise<Lock | null> {
    return (await this.coveringLocks(path)).find((l) => l.lockNull && l.path === path) ?? null;
  }

  /**
   * Members of `dir` from all `list` pages; symlinks are left out (IM-25) unless `withSymlinks`.
   * `403 too_many_entries` above `max`.
   */
  async members(dir: string, max: number, withSymlinks = false): Promise<Entry[]> {
    const out: Entry[] = [];
    let cursor: string | null = null;
    do {
      const page = await this.files.list(this.principal, this.ns, dir, { cursor, limit: DEFAULTS.pageMax });
      for (const e of page.entries) {
        if (e.kind === "symlink" && !withSymlinks) continue;
        out.push(e);
        if (out.length > max) {
          throw new FilesError("too_many_entries", `This folder has more than ${max} entries, more than WebDAV lists; use the web page or a laptop`);
        }
      }
      cursor = page.nextCursor;
    } while (cursor !== null);
    return out;
  }

  /** Forget memoized lookups after a write. */
  invalidate(): void {
    this.stats.clear();
    this.locksAt.clear();
    this.tombstones.clear();
  }

  /** The parsed `If` header, or null when absent (`400` when malformed). */
  ifHeader(): IfList[] | null {
    if (this.ifLists === undefined) {
      const raw = this.header("If");
      this.ifLists = raw === null || raw.trim() === "" ? null : parseIfHeader(raw);
    }
    return this.ifLists;
  }

  /** Lock tokens submitted in the `If` header. */
  tokens(): string[] {
    const lists = this.ifHeader();
    return lists ? submittedTokens(lists) : [];
  }

  /** The caller's tombstone for `token` on `path` (an expired webdav lock, webdav.md §7.3), or null. */
  tombstone(path: string, token: string): Promise<{ baseEtag: string | null } | null> {
    const key = `${path}\n${token}`;
    let hit = this.tombstones.get(key);
    if (!hit) {
      hit = path === "" ? Promise.resolve(null) : this.files.locks.tombstone(this.principal, this.ns, path, token);
      this.tombstones.set(key, hit);
    }
    return hit;
  }

  /** The namespace path a tag names, or null when it is outside this space. */
  tagPath(tag: string | null): string | null {
    if (tag === null) return this.path;
    const target = resolveRef(tag, this.origins);
    if (target === "foreign" || target.kind !== "space") return null;
    return target.davName.toLowerCase() === this.space.davName.toLowerCase() ? target.path : null;
  }

  private async conditionState(tag: string | null): Promise<ConditionState> {
    const path = this.tagPath(tag);
    if (path === null) return NO_STATE;
    const entry = await this.stat(path);
    return {
      etag: entry?.kind === "file" ? entry.etag : null,
      hasToken: async (token) =>
        (await this.coveringLocks(path)).some((l) => l.token === token && covers(l, path)) || (await this.tombstone(path, token)) !== null,
    };
  }

  /**
   * Evaluates the `If` header (412 when every list is false). Returns the first true list, or null when the request has
   * no `If` header.
   */
  checkIf(): Promise<IfList | null> {
    this.ifResult ??= this.evaluate();
    return this.ifResult;
  }

  private async evaluate(): Promise<IfList | null> {
    const lists = this.ifHeader();
    if (lists === null) return null;
    const hit = await evaluateIf(lists, (tag) => this.conditionState(tag));
    if (hit === null) throw preconditionFailed("The If header is false for the current state.");
    return hit;
  }

  /**
   * The base an explicit precondition gives for the Request-URI: `If-Match` (single strong tag, `*` = exists), or an
   * ETag the true `If` list vouches for. Null when the request names no version.
   */
  explicitBase(entry: Entry | null, ifHit: IfList | null): Base | null {
    const base = this.namedBase(entry, ifHit);
    if (base !== null) this.explicit = true;
    return base;
  }

  private namedBase(entry: Entry | null, ifHit: IfList | null): Base | null {
    const ifMatch = this.header("If-Match");
    if (ifMatch !== null) {
      if (entry === null) throw preconditionFailed();
      const list = parseEtagList(ifMatch);
      if (list === "*") return { any: true };
      if (entry.etag === null) throw preconditionFailed("Collections have no ETag.");
      if (!strongMatch(list, entry.etag)) throw preconditionFailed();
      return { etag: entry.etag };
    }
    if (ifHit !== null && this.tagPath(ifHit.resource) === this.path) {
      const named = ifHit.conditions.some((c) => !c.not && c.etag !== undefined);
      if (named && entry?.etag) return { etag: entry.etag };
    }
    return null;
  }

  /** `If-None-Match` on a write: `*` or a matching tag → `412`. */
  checkIfNoneMatch(entry: Entry | null): void {
    const value = this.header("If-None-Match");
    if (value === null || entry === null) return;
    const list = parseEtagList(value);
    if (list === "*" || weakMatch(list, entry.etag)) throw preconditionFailed();
  }

  commit(changes: Change[], options: CommitOptions, message: string): Promise<CommitResult> {
    return this.files.commit(this.principal, this.ns, {
      idempotencyKey: newUlid(this.ctx.now()),
      changes,
      options: { autoParents: false, ...options },
      message,
    });
  }

  /**
   * `423` unless every enforced lock on `path` (state.md §11.3: its root, a depth-infinity ancestor, and for `recursive`
   * operations any lock inside the subtree) has its token submitted. Only the holder sees a token, so another
   * principal's lock always blocks, as RFC 4918 §6.4 requires.
   */
  async requireLockTokens(path: string, recursive = false): Promise<void> {
    const submitted = this.tokens();
    const locks = recursive
      ? await this.files.locks.list(this.principal, this.ns, { path, includeAncestors: true, includeDescendants: true })
      : await this.coveringLocks(path);
    for (const lock of locks) {
      if (lock.informational || !(covers(lock, path) || (recursive && isAncestor(path, lock.path)))) continue;
      if (lock.token === null || !submitted.includes(lock.token)) throw lockedError([this.href(lock.path, isAncestor(lock.path, path))]);
    }
  }
}
