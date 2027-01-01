// Commit evaluation in the order of state.md §4.2, applied in one SQLite transaction.
import {
  DEFAULTS,
  type Base,
  type Change,
  type ChangeSigned,
  type CommitRequest,
  type CommitResult,
  type CommitResultItem,
  type Entry,
  type JsonObject,
  type MachineList,
  type Settings,
  type SignAgainChange,
  type SignedGone,
} from "../../../../contracts/ts/src/index.ts";
import {
  conflictCopyPath,
  etagOf,
  FilesError,
  foldPath,
  isNeverSyncedIn,
  isProtectedIn,
  KEPT_PATHS_MAX,
  unseenBy,
  type FilesPrincipal,
} from "../../../../contracts/ts/src/files-service.ts";
import { DAY_MS } from "../../lib/clock.ts";
import type { Db, RowQuota } from "../db.ts";
import { idemLookup, idemStore, type IdemScope } from "../idem.ts";
import { classifyAgentPath } from "./agent-layout.ts";
import { gitPath, guardedFiles, withoutChunks, type FilesEngine, type NsRow } from "./engine.ts";
import type { DataHandOver, DataPut, DataTreeOp } from "../data-seams.ts";
import { deletesIn, type GuardDraft, type WindowRecord } from "./guards.ts";
import type { HistoryOp, LogItem, LogSign } from "./log.ts";
import type { LockTarget } from "./locks.ts";
import type { Move } from "./projects.ts";
import { checksOut, checkSigned, gitObject } from "./signed.ts";
import { cmpCodePoints, inSubtree, isAncestor, nameOf, parentOf, type Tree } from "./tree.ts";

export interface FenceInfo {
  epoch: number;
  holderDeviceId: string | null;
  granted: boolean; // not acked yet: this lease admits no session-state writes (modes.md §5.3 rule a)
  lastHolderDeviceId: string | null;
}

export interface CommitEnv {
  engine: FilesEngine;
  db: Db;
  quota: RowQuota;
  settings(): Settings;
  /** The newest list of machines (trust.md §3); null while the workspace has none. */
  list(): MachineList | null;
  /** The deploymentId, which every signature names. */
  workspace(): string;
  /** Lunafold's own sessions are switched on (config.md §3). While they are off a server gets this far with no agent's namespace. */
  sessionsOn: boolean;
  /** Throws `423 locked` for a change in a folder that is kept on one computer, or of one around it (keep-here.md §5). */
  closed(ns: string, targets: readonly LockTarget[], at: number): void;
  fence(sessionId: string): FenceInfo;
  gitAuthority(spaceId: string, repoRoot: string): string | null;
  /** True when the stored bytes reached storageBudgetBytes (files-api.md §3.3). */
  storageFull(): boolean;
  /** True when GC deleted this blob and nobody stored it again (state.md §2.2). */
  blobGone(sha256: string): boolean;
  /** Pending guard of the same (namespace, request hash), if any. */
  pendingGuard(ns: string, hash: string, at: number): JsonObject | null;
  /** Guard window records of (ns, principal) since `since`. */
  guardWindow(ns: string, principal: string, since: number): WindowRecord[];
  /** The records of big files, which are in the same database (data-moves.md §4.5). */
  big: Pick<DataHandOver, "refused" | "committed" | "handedBack">;
  /** What a device deleted of big files, the id under which more of it waits alone, and how many files those have. */
  losses(ns: string, deviceId: string, since: number): { count: number; held: string | null; files: number };
  /** One SQLite transaction; what the router holds in memory is dropped when it fails. */
  run<T>(fn: () => T): T;
  /** The projects of a space (state.md §17.3), before the index is written; `get` reads it as it is after the commit. */
  projects(ns: string, items: readonly LogItem[], moves: readonly Move[], get: (path: string) => Entry | null, at: number): void;
  committed(ev: Committed): void;
}

export interface Committed {
  ns: string;
  seq: number;
  at: number;
  /** The changes that it made. */
  items: number;
  principal: FilesPrincipal;
  result: CommitResult;
  conflicts: { path: string; originalPath: string; deviceName: string; at: number }[];
}

export interface CommitCall {
  p: FilesPrincipal & { deviceKind?: "laptop" | "machine"; stepUpAt?: number };
  ns: string;
  req: CommitRequest;
  route: string;
  hash: string;
  at: number;
  historyOp?: HistoryOp;
  /** Applying a confirmed guard: no idempotency lookup, no guards. */
  confirmed?: boolean;
  /** Owner restores (files-api.md §8.4) bring files back; they are not checked by the mass-change guards. */
  skipGuards?: boolean;
}

export type Outcome = { kind: "done"; result: CommitResult } | { kind: "guard"; draft: GuardDraft };

const principalKey = (p: FilesPrincipal) => `${p.kind}:${p.id}`;

/** The working copy of a namespace during evaluation: committed index + staged changes. */
class Working {
  readonly staged = new Map<string, Entry | null>();
  readonly orig = new Map<string, Entry | null>();
  private folds = new Map<string, Map<string, Set<string>>>();

  constructor(
    private readonly engine: FilesEngine,
    private readonly ns: string,
    private readonly caseInsensitive: boolean,
  ) {}

  get(path: string): Entry | null {
    if (path === "") return null;
    if (this.staged.has(path)) return this.staged.get(path) ?? null;
    return this.engine.tree.get(this.ns, path);
  }

  private foldMap(dir: string): Map<string, Set<string>> {
    let m = this.folds.get(dir);
    if (m === undefined) {
      m = new Map();
      for (const e of this.engine.tree.children(this.ns, dir)) {
        const name = nameOf(e.path);
        const f = foldPath(name);
        let s = m.get(f);
        if (s === undefined) m.set(f, (s = new Set()));
        s.add(name);
      }
      this.folds.set(dir, m);
    }
    return m;
  }

  set(path: string, e: Entry | null): void {
    if (!this.orig.has(path)) this.orig.set(path, this.engine.tree.get(this.ns, path));
    const before = this.get(path);
    this.staged.set(path, e);
    if (this.caseInsensitive && (before === null) !== (e === null)) {
      const m = this.foldMap(parentOf(path));
      const f = foldPath(nameOf(path));
      let s = m.get(f);
      if (s === undefined) m.set(f, (s = new Set()));
      if (e === null) s.delete(nameOf(path));
      else s.add(nameOf(path));
    }
  }

  /** An existing path that differs from `path` only in case (state.md §5.3), outside `ignoreRoot`. */
  foldClash(path: string, ignoreRoot?: string): string | null {
    if (!this.caseInsensitive) return null;
    const dir = parentOf(path);
    const name = nameOf(path);
    for (const other of this.foldMap(dir).get(foldPath(name)) ?? []) {
      if (other === name) continue;
      const full = dir === "" ? other : `${dir}/${other}`;
      if (ignoreRoot !== undefined && inSubtree(ignoreRoot, full)) continue;
      return full;
    }
    return null;
  }

  /** `root` and everything below it, in code point order. */
  subtree(root: string): Entry[] {
    const map = new Map<string, Entry>();
    const top = this.engine.tree.get(this.ns, root);
    if (top !== null) map.set(root, top);
    if (top === null || top.kind === "dir") {
      for (const e of this.engine.tree.descendants(this.ns, root, DEFAULTS.commitMaxAffectedEntries, tooMany)) map.set(e.path, e);
    }
    for (const [p, e] of this.staged) {
      if (!inSubtree(root, p)) continue;
      if (e === null) map.delete(p);
      else map.set(p, e);
    }
    return [...map.values()].sort((a, b) => cmpCodePoints(a.path, b.path));
  }
}

function tooMany(actual: number): never {
  throw new FilesError("too_large", "the commit touches too many entries", {
    limitName: "commitMaxAffectedEntries",
    limit: DEFAULTS.commitMaxAffectedEntries,
    actual,
  });
}

/** modes.md §2 (CR-31): an entry `mtimeMs` more than 24 h in the future is clamped to router time at commit. */
function clampMtime(mtimeMs: number, at: number): number {
  return mtimeMs > at + DAY_MS ? at : mtimeMs;
}

function baseHolds(base: Base, current: Entry | null): boolean {
  if ("any" in base) return true;
  if ("absent" in base) return current === null;
  if ("version" in base) return current !== null && current.version === base.version;
  return current !== null && current.etag === base.etag;
}

const neverSynced = (path: string) => new FilesError("never_synced_path", "this path is never synced", { path, pattern: "never-synced list (state.md §10.3)" });

/**
 * state.md §4.2 step 2 for space namespaces: never-synced (§10.3) and protected (§10.4) paths, compared folded in a
 * case-insensitive space. Devices are exempt from the protected check; for other principals it covers every entry a
 * change removes or creates: the members of a recursive delete, of a move's source, the copies a copy creates, a
 * replaced destination's members, and the directories `autoParents` would create.
 */
function checkSpaceRules(call: CommitCall, changes: readonly Change[], w: Working, tree: Tree, ci: boolean): void {
  const { p, req, at } = call;
  const laptop = p.kind === "device" && p.deviceKind === "laptop";
  const members = (root: string) => {
    try {
      return w.subtree(root).map((e) => e.path);
    } catch (err) {
      // A protected member comes before the size here too, else WebDAV splits the MOVE and that stops halfway.
      const hit = p.kind === "app_password" ? tree.find(call.ns, root, (path) => isProtectedIn(path, ci)) : null;
      if (hit !== null) throw new FilesError("protected_path", "this path is protected", { path: hit });
      throw err;
    }
  };
  for (const c of changes) {
    const two = c.op === "move" || c.op === "copy";
    const written = two ? c.to : c.path;
    if (c.op !== "delete" && isNeverSyncedIn(written, ci)) {
      const override =
        (c.op === "put" && c.neverSyncOverride === true && laptop) ||
        (p.kind === "device" && c.op === "put" && c.signed === undefined && c.result !== true && w.get(written)?.neverSyncOverride === true) ||
        (p.kind === "device" && two && w.get(c.from)?.neverSyncOverride === true);
      if (!override) throw neverSynced(written);
    }
    if (c.op === "put" && c.neverSyncOverride === true && !laptop) {
      throw new FilesError("forbidden", "only laptops set neverSyncOverride", { required: ["laptop"] });
    }
    if (p.kind === "device") continue;
    if (c.op === "put" && c.result !== undefined && call.historyOp !== "restore") throw new FilesError("forbidden", "only devices send results", { required: ["laptop", "machine"] });
    if ((c.op === "put" || c.op === "mkdir") && c.fromData !== undefined) throw new FilesError("forbidden", "only devices send fromData", { required: ["laptop", "machine"] });
    // Checked in the contract fake's order (InMemoryFilesService.checkPathRules): the change's own paths, then the
    // source members, their copies, and the replaced destination's members, each in code point order.
    let touched: string[];
    if (c.op === "delete") touched = [c.path, ...members(c.path)];
    else if (two) {
      const source = members(c.from);
      const caseOnly = c.op === "move" && ci && foldPath(c.from) === foldPath(c.to);
      touched = [c.from, c.to, ...(c.op === "move" ? source : []), ...source.map((m) => c.to + m.slice(c.from.length)), ...(caseOnly ? [] : members(c.to))];
    } else touched = [c.path];
    if (req.options?.autoParents === true) {
      const created: string[] = [];
      for (let a = parentOf(written); a !== "" && w.get(a) === null; a = parentOf(a)) created.unshift(a);
      touched.push(...created);
    }
    const hit = touched.find((t) => isProtectedIn(t, ci));
    if (hit === undefined) continue;
    if (p.kind !== "web_session" || (req.options?.allowProtected !== true && call.historyOp !== "restore")) {
      throw new FilesError("protected_path", "this path is protected", { path: hit });
    }
    if (p.stepUpAt === undefined || at - p.stepUpAt > DEFAULTS.stepUpMaxAgeMs) {
      throw new FilesError("step_up_required", "changing a protected path needs a fresh passkey step-up");
    }
  }
}

/** state.md §4.2 step 2 for agent namespaces: layout (§13.2) and class rules (§13.1). */
function checkAgentRules(call: CommitCall, changes: readonly Change[]): Set<string> {
  const sessions = new Set<string>();
  for (const c of changes) {
    const paths = c.op === "move" || c.op === "copy" ? [c.from, c.to] : [c.path];
    for (const path of paths) {
      const info = classifyAgentPath(call.ns, path);
      if (info === null) throw new FilesError("invalid_agent_path", "the path is outside the agent layout", { path });
      if (c.op === "put" && !info.fileOk) throw new FilesError("invalid_agent_path", "files are not allowed here", { path });
      if (c.op === "mkdir" && !info.dirOk) throw new FilesError("invalid_agent_path", "directories are not allowed here", { path });
      if (info.cls === "config" && call.p.kind === "device" && call.p.deviceKind === "machine") {
        throw new FilesError("forbidden", "machines may not write the config class (state.md §13.1)", { required: ["laptop"] });
      }
      // state.md §13.7 (D-880): the lists of a computer are its own, also where a folder around them would go.
      const around = (c.op === "delete" || c.op === "move") && (path === "config" || path === "config/devices");
      if (around || (info.deviceId !== undefined && info.deviceId !== call.p.id)) {
        throw new FilesError("forbidden", "only that computer writes its lists (state.md §13.7)", { path });
      }
      if (info.sessionId !== null) sessions.add(info.sessionId);
    }
  }
  return sessions;
}

/** Repository root of a `.git` path: the directory that contains the `.git` segment. */
function repoRootOf(path: string): string | null {
  const segs = path.split("/");
  const i = segs.indexOf(".git");
  if (i < 0) return null;
  return segs.slice(0, i).join("/");
}

export function evaluateCommit(env: CommitEnv, call: CommitCall): Outcome {
  const { p, ns, req, at } = call;
  const engine = env.engine;
  // Steps 1–2: scope, namespace, paths (shape and path syntax were checked by the parser).
  const n: NsRow = engine.access(p, ns, true);
  const isSpace = n.kind === "space";
  const list = env.list();
  checkSigned(list, p, req.changes, !isSpace);
  // What is only signed again touches no file, so no rule for files and no lock is about it (state.md §18.8).
  const signs = (req.changes as readonly (Change | SignAgainChange)[]).filter((c) => c.op === "sign");
  let changes: Change[] = signs.length === 0 ? req.changes : req.changes.filter((c) => (c as Change | SignAgainChange).op !== "sign");
  const options = { autoParents: false, force: false, lockTokens: [] as string[], clientGuard: null as unknown, onConflict: "fail", ...req.options };
  if (p.kind === "app_password") options.force = false;
  if (options.force && p.kind !== "web_session") throw new FilesError("forbidden", "force is for the owner's web session only", { required: ["web"] });
  const ci = n.case_insensitive === 1;
  const w = new Working(engine, ns, ci);
  let sessions = new Set<string>();
  if (isSpace) checkSpaceRules(call, changes, w, engine.tree, ci);
  else {
    // state.md §10.3: agent namespaces apply the never-synced list too, with no override.
    for (const c of changes) {
      const written = c.op === "move" || c.op === "copy" ? c.to : c.path;
      if (c.op !== "delete" && isNeverSyncedIn(written, false)) throw neverSynced(written);
    }
    sessions = checkAgentRules(call, changes);
  }

  // Step 3: idempotency.
  const scope: IdemScope = { principalKind: p.kind, principalId: p.id, route: call.route, key: req.idempotencyKey };
  if (call.confirmed !== true) {
    const hit = idemLookup(env.db, scope, call.hash, at);
    if (hit !== null) return { kind: "done", result: hit.body as CommitResult };
  }

  // Step 4: fencing (state.md §13.4).
  if (!isSpace) {
    for (const sid of Object.keys(req.epochs ?? {})) sessions.add(sid);
    for (const sid of sessions) {
      const f = env.fence(sid);
      const given = req.epochs?.[sid];
      // D-1095: a computer names the stored version that its copy goes on from, and that alone counts, whatever its epoch
      // says. Not while somebody holds the session; its own holder may leave the epoch out.
      const nobodys = f.holderDeviceId === null || (f.holderDeviceId === p.id && !f.granted && given === undefined);
      if (!env.sessionsOn && nobodys && Object.hasOwn(req.seen ?? {}, sid)) {
        const seen = req.seen![sid]!;
        const path = `sessions/${sid}/transcript.jsonl`;
        const stored = engine.tree.get(ns, path);
        if ((stored?.version ?? 0) === seen) continue;
        const item: JsonObject = { path, expected: seen === 0 ? { absent: true } : { version: seen }, current: stored === null ? null : (withoutChunks(stored) as unknown as JsonObject) };
        throw new FilesError("conflict", "the stored conversation is another version", { conflicts: [item] });
      }
      const mayWrite = f.holderDeviceId ?? f.lastHolderDeviceId ?? p.id;
      const holderOk = p.kind === "device" && !f.granted && mayWrite === p.id;
      if (given !== f.epoch || !holderOk) {
        throw new FilesError("stale_epoch", "the session lease moved on", { sessionId: sid, currentEpoch: f.epoch, holderDeviceId: f.holderDeviceId });
      }
    }
  }

  // Step 5: locks (state.md §11.3).
  const targets: LockTarget[] = [];
  for (const c of changes) {
    if (c.op === "move") targets.push({ path: c.from, recursive: true }, { path: c.to, recursive: true });
    else if (c.op === "copy") targets.push({ path: c.to, recursive: true }, ...(n.sight === undefined ? [] : [{ path: c.from, recursive: true }])); // a copy reads (keep-here.md §5)
    else targets.push({ path: c.path, recursive: c.op === "delete" });
  }
  env.closed(ns, targets, at);
  engine.locks.check(p, ns, targets, options.lockTokens, options.force, at);

  // Step 6: bases, all failures collected; git authority.
  let conflictCopy: CommitResult["conflictCopy"] = null;
  const conflicts: JsonObject[] = [];
  const authorities = new Map<string, string | null>();
  const authorityOf = (root: string) => {
    if (!authorities.has(root)) authorities.set(root, env.gitAuthority(ns, root));
    return authorities.get(root)!;
  };
  // state.md §12.3 (D-400): a device's conflict inside `.git`, objects apart, names the git authority. When there is
  // none, any device may replace what is stored: it is then the authority itself, and keeps what it replaces.
  const conflict = (path: string, base: Base | undefined, current: Entry | null): JsonObject => {
    const item: JsonObject = { path, expected: base as JsonObject, current: current === null ? null : (withoutChunks(current) as unknown as JsonObject) };
    if (isSpace && p.kind === "device" && /(^|\/)\.git\/(?!objects(\/|$))/.test(path)) item["authorityDeviceId"] = authorityOf(repoRootOf(path)!) ?? p.id;
    return item;
  };
  // A path whose file is a big one by now: this commit would replace, or move, what the index has of it from before.
  const by = p.kind === "device" ? p.id : null;
  const big = new Set(isSpace ? env.big.refused(by, ns, putsOf(changes, by), treeOf(changes)) : []);
  const named = new Set<string>();
  const check = (path: string, base: Base | undefined, signed?: ChangeSigned) => {
    if (base === undefined && !big.has(path)) return;
    const current = w.get(path);
    named.add(path);
    // state.md §18.2: the writer has to know what is there, or something newer. What does not check out does not count.
    const there = signed === undefined || gitObject(path) ? undefined : (current === null ? engine.gone.get(ns, path) : current)?.signed;
    const unseen = there !== undefined && signed!.before < there.stamp && checksOut(list, env.workspace(), ns, path, current, there);
    if (big.has(path)) conflicts.push({ ...conflict(path, base, current), data: true });
    else if (unseen || !baseHolds(base!, current)) {
      const gone: SignedGone | null = unseen && current === null ? { path, signed: there } : null;
      conflicts.push({ ...conflict(path, base, current), ...(gone && { gone: gone as unknown as JsonObject }) });
    }
  };
  for (const c of changes) {
    if (c.op === "move") {
      check(c.from, c.base);
      check(c.to, c.toBase ?? { absent: true });
    } else if (c.op === "copy") {
      check(c.from, c.base ?? { any: true });
      check(c.to, c.toBase ?? { absent: true });
    } else {
      check(c.path, c.base, c.signed);
    }
  }
  for (const c of signs) check(c.path, c.base, c.signed);
  // Those inside a folder that the page or a drive moves, copies or deletes.
  for (const path of [...big].filter((x) => !named.has(x)).slice(0, BIG_NAMES_MAX)) conflicts.push({ ...conflict(path, { any: true }, w.get(path)), data: true });
  if (isSpace && p.kind === "device") {
    for (const c of changes) {
      const path = c.op === "move" || c.op === "copy" ? c.to : c.path;
      const base = c.op === "move" || c.op === "copy" ? c.toBase : c.base;
      if (base === undefined || !("any" in base) || !gitPath(path) || /(^|\/)\.git\/objects\//.test(path) || isProtectedIn(path, ci)) continue;
      const root = repoRootOf(path);
      if (root === null) continue;
      const authority = authorityOf(root);
      if (authority !== null && authority !== p.id) {
        throw new FilesError("not_git_authority", "another device is this repository's git authority", { path, authorityDeviceId: authority });
      }
    }
  }
  if (conflicts.length > 0) {
    const only = req.changes[0]!;
    // A signature is for its path alone, so the hub makes no copy of a signed change: its writer does.
    if (options.onConflict === "conflict_copy" && req.changes.length === 1 && only.op === "put" && only.signed === undefined && big.size === 0) {
      const path = conflictCopyPath(only.path, p.name, at, (c) => w.get(c) !== null || w.foldClash(c) !== null);
      changes = [{ ...only, path, base: { absent: true }, conflictOf: { path: only.path, deviceName: p.name, at } }];
      conflictCopy = { requestedPath: only.path, path };
    } else {
      throw new FilesError("conflict", "base preconditions failed", { conflicts });
    }
  }

  // Step 7: structure, staged on the working copy.
  const seq = n.head_seq + 1;
  const plan = stage(w, changes, { seq, at, p, autoParents: options.autoParents, historyOp: call.historyOp, caseInsensitive: n.case_insensitive === 1, conflict });
  const again = signs.map((c): LogSign => {
    const e = w.get(c.path);
    if (e === null && engine.gone.get(ns, c.path) === null) throw new FilesError("not_found", "nothing to sign", { path: c.path });
    plan.results.push({ op: "sign" as CommitResultItem["op"], path: c.path, entry: e && withoutChunks({ ...e, signed: c.signed }), previous: e && withoutChunks(e), affected: 1 });
    return { p: c.path, e: e && { ...e, signed: c.signed }, s: c.signed };
  });
  // A copy and a move name what the index names already, and GC leaves that.
  for (const c of changes) {
    const gone = c.op === "put" ? c.chunks?.find((x) => env.blobGone(x.sha256)) : undefined;
    if (gone !== undefined) throw new FilesError("blob_missing", "a chunk of this commit is not stored any more: the router's cleanup removed it", { sha256: gone.sha256 });
  }

  // Step 8: guards (space namespaces), then the storage budget.
  // A computer's many deletes wait there, before it signs them (state.md §18.7).
  const held = options.clientGuard !== null && options.clientGuard !== undefined;
  const own = list?.machines.find((m) => m.id === p.id)?.kind === "computer" && !held;
  if (isSpace && call.confirmed !== true && call.skipGuards !== true && !own) {
    const draft = guardCheck(env, call, n, plan, held);
    if (draft !== null) return { kind: "guard", draft };
  }
  // A device names what is stored already. A refusal would only leave it there without a name (D-807).
  if (p.kind !== "device" && plan.bytesDelta > 0 && env.storageFull()) {
    throw new FilesError("insufficient_storage", "the storage budget is used up", { limitName: "storageBudgetBytes" });
  }

  // Step 9: apply.
  env.quota.checkReserve(at, changes.length === 0 ? DEFAULTS.doWaitReservePercent : 0); // signing again can wait
  const result: CommitResult = { seq, committedAt: at, results: plan.results, conflictCopy };
  const hook = env.run(() => {
    if (isSpace) env.projects(ns, plan.items, movesOf(changes, p.id, (path) => engine.tree.get(ns, path), ci), (path) => w.get(path), at);
    if (isSpace) {
      const from = new Map(putsOf(changes).map((c) => [c.path, c.fromData]));
      const written = [...w.staged].map(([path, e]) => ({ path, entry: e?.version ?? null, ...(from.get(path) !== undefined && { fromData: from.get(path)! }) }));
      env.big.committed(by, ns, written, treeOf(changes));
    }
    const kept = [...plan.items.map((i) => ({ p: i.p, e: i.e, s: i.s })), ...again].flatMap(({ p, e, s }): [string, SignedGone][] => (e === null && s !== undefined && !gitObject(p) ? [[p, { path: p, signed: s }]] : []));
    const hooks = [engine.tree.write(ns, new Map([...w.staged, ...again.flatMap(({ p, e }): [string, Entry][] => (e === null ? [] : [[p, e]]))])), engine.gone.write(ns, new Map(kept))];
    engine.log.append(ns, { seq, at, writer: p.id, writerName: p.name, message: req.message ?? null, items: plan.items, signs: again });
    env.db.run(
      "UPDATE ns SET head_seq = ?, proj_seq = ?, changes = changes + ?, tracked_files = tracked_files + ?, git_files = git_files + ?, total_bytes = total_bytes + ? WHERE id = ?",
      seq,
      seq,
      plan.items.length + again.length,
      plan.filesDelta,
      plan.gitDelta,
      plan.bytesDelta,
      ns,
    );
    engine.locks.afterCommit(ns, plan.droppedLockRoots, plan.written, options.lockTokens, at);
    for (const op of plan.propOps) {
      if (op.type === "drop") engine.props.dropSubtree(ns, op.from);
      else engine.props.moveOrCopy(ns, op.from, op.to, op.type === "move");
    }
    if (isSpace && call.confirmed !== true && (plan.deleted.length > 0 || plan.puts.length > 0 || plan.changeCount > 0)) {
      env.db.run(
        "INSERT INTO gwin (ns, principal, at, n, data) VALUES (?, ?, ?, ?, ?)",
        ns,
        principalKey(p),
        at,
        seq,
        JSON.stringify({ d: plan.deleted.map((d) => d.contentId), p: plan.puts, c: plan.changeCount, o: plan.ownChanges }),
      );
    }
    idemStore(env.db, scope, call.hash, 200, result, at);
    return hooks;
  });
  for (const done of hook) done();
  env.quota.record(at);
  env.big.handedBack();
  env.committed({ ns, seq, at, items: plan.items.length + again.length, principal: p, result, conflicts: plan.conflictEntries });
  return { kind: "done", result };
}

/** Big files that a refused folder names. */
const BIG_NAMES_MAX = 20;

/** The paths that changes write or move away from. `by` null: the big files that a page or a drive moves go along (treeOf). */
const putsOf = (changes: readonly Change[], by: string | null = null): DataPut[] =>
  changes.flatMap((c): DataPut[] => {
    if (c.op === "put" || c.op === "mkdir") return [{ path: c.path, ...(c.fromData !== undefined && { fromData: c.fromData }) }];
    if (c.op === "copy") return [{ path: c.to }];
    return c.op === "move" ? [...(by === null ? [] : [{ path: c.from }]), { path: c.to }] : [];
  });

/** What is done to whole folders. */
const treeOf = (changes: readonly Change[]): DataTreeOp[] =>
  changes.flatMap((c): DataTreeOp[] => (c.op === "move" || c.op === "copy" ? [{ op: c.op, from: c.from, to: c.to }] : c.op === "delete" ? [{ op: c.op, path: c.path }] : []));

/**
 * The folders that moved, as a `move` or as the `mkdir` of a writer that knows where the folder was (state.md §17.2);
 * `before` reads the index before the commit. When another folder is at that place by now, it is the one that has the
 * project, unless this commit gives the place to a third one and does not say where that other one went.
 */
function movesOf(changes: readonly Change[], by: string, before: (path: string) => Entry | null, ci: boolean): Move[] {
  const fold = (path: string) => (ci ? foldPath(path) : path);
  const moves: (Move & { stale: boolean })[] = [];
  for (const c of changes) {
    if (c.op === "move" && before(c.from)?.kind === "dir") moves.push({ from: c.from, to: c.to, stale: false });
    if (c.op !== "mkdir" || c.movedFrom === undefined) continue;
    const there = before(c.movedFrom);
    moves.push({ from: c.movedFrom, to: c.path, seen: c.seenSeq, by, stale: there !== null && c.movedFromVersion !== undefined && there.version !== c.movedFromVersion });
  }
  const sure = moves.filter((m) => !m.stale);
  const [left, taken] = [new Set(sure.map((m) => fold(m.from))), new Set(sure.map((m) => fold(m.to)))];
  return moves.filter((m) => !m.stale || (taken.has(fold(m.from)) && !left.has(fold(m.from))));
}

interface Plan {
  items: LogItem[];
  results: CommitResultItem[];
  /** Files and symlinks that stop existing (delete ops and replaced move/copy destinations), `.git` excluded. */
  deleted: { path: string; contentId: string }[];
  /** contentIds of files and symlinks this commit creates (pairs a delete into a move, CR-35). */
  puts: string[];
  /** Overwrites with a changed contentId (mass-change guard, SEC-27). */
  changeCount: number;
  /** Those of them outside a `.git`. */
  ownChanges: number;
  written: Map<string, { kind: string; etag: string | null }>;
  droppedLockRoots: string[];
  propOps: { type: "move" | "copy" | "drop"; from: string; to: string }[];
  filesDelta: number;
  /** The part of it in a `.git`. */
  gitDelta: number;
  bytesDelta: number;
  conflictEntries: { path: string; originalPath: string; deviceName: string; at: number }[];
  /** Subtree roots replaced or deleted recursively (recent-other-writer guard). */
  wideRoots: string[];
}

function stage(
  w: Working,
  changes: readonly Change[],
  ctx: {
    seq: number;
    at: number;
    p: FilesPrincipal;
    autoParents: boolean;
    historyOp: HistoryOp | undefined;
    caseInsensitive: boolean;
    conflict(path: string, base: Base | undefined, current: Entry): JsonObject;
  },
): Plan {
  const plan: Plan = {
    items: [],
    results: [],
    deleted: [],
    puts: [],
    changeCount: 0,
    ownChanges: 0,
    written: new Map(),
    droppedLockRoots: [],
    propOps: [],
    filesDelta: 0,
    gitDelta: 0,
    bytesDelta: 0,
    conflictEntries: [],
    wideRoots: [],
  };
  let affected = 0;
  const stamp = (e: Omit<Entry, "version" | "committedAt" | "deviceId" | "deviceName">): Entry => ({
    ...e,
    version: ctx.seq,
    committedAt: ctx.at,
    deviceId: ctx.p.id,
    deviceName: ctx.p.name,
  });
  const put = (path: string, e: Entry | null, op: LogItem["o"], h: HistoryOp, movedFrom: string | null, signed?: ChangeSigned) => {
    const prev = w.get(path);
    const inGit = gitPath(path) ? 1 : 0;
    if (prev !== null && prev.kind !== "dir") {
      plan.filesDelta -= 1;
      plan.gitDelta -= inGit;
      plan.bytesDelta -= prev.size;
    }
    if (e !== null && e.kind !== "dir") {
      plan.filesDelta += 1;
      plan.gitDelta += inGit;
      plan.bytesDelta += e.size;
    }
    w.set(path, e);
    plan.items.push({ p: path, o: op, e, m: movedFrom, h, v: prev, ...(e === null && signed && { s: signed }) });
    if (e !== null) plan.written.set(path, { kind: e.kind, etag: e.etag });
    if (e?.conflictOf) plan.conflictEntries.push({ path, originalPath: e.conflictOf.path, deviceName: e.conflictOf.deviceName, at: e.conflictOf.at });
  };
  const caseCheck = (path: string, ignoreRoot?: string) => {
    const clash = w.foldClash(path, ignoreRoot);
    if (clash !== null) throw new FilesError("case_conflict", "a path differing only in case exists", { path, existingPath: clash });
  };
  const ensureParent = (path: string) => {
    const parent = parentOf(path);
    if (parent === "") return;
    // SEC-9: every ancestor must be a directory, also with autoParents.
    for (let a = parent; a !== ""; a = parentOf(a)) {
      const e = w.get(a);
      if (e !== null && e.kind !== "dir") throw new FilesError("parent_not_dir", "an ancestor is a file or symlink", { path, blockingPath: a });
      if (e !== null) break;
    }
    if (w.get(parent) !== null) return;
    if (!ctx.autoParents) throw new FilesError("parent_missing", "the parent directory does not exist", { path });
    ensureParent(parent);
    caseCheck(parent);
    put(parent, stamp({ path: parent, kind: "dir", size: 0, mtimeMs: ctx.at, exec: false, etag: null, conflictOf: null }), "mkdir", "mkdir", null);
  };
  const counted = (e: Entry) => e.kind !== "dir" && !gitPath(e.path);
  /** `tree`: `root` and everything below it, as the caller has read it already. */
  const remove = (root: string, tree: Entry[], h: HistoryOp, countDeletes: boolean, signed?: ChangeSigned) => {
    for (const e of [...tree].reverse()) {
      if (countDeletes && counted(e)) plan.deleted.push({ path: e.path, contentId: e.contentId ?? "" });
      put(e.path, null, "delete", h, null, e.path === root ? signed : undefined);
    }
    plan.propOps.push({ type: "drop", from: root, to: root });
  };

  for (const c of changes) {
    if (c.op === "put" || c.op === "mkdir") {
      const previous = w.get(c.path);
      if (c.op === "put" && previous?.kind === "dir") {
        throw new FilesError("conflict", "a directory cannot be replaced by a file", { conflicts: [ctx.conflict(c.path, c.base, previous)] });
      }
      if (c.op === "mkdir" && previous !== null && previous.kind !== "dir") {
        throw new FilesError("conflict", "a file cannot be replaced by a directory", { conflicts: [ctx.conflict(c.path, c.base, previous)] });
      }
      ensureParent(c.path);
      caseCheck(c.path);
      let entry: Entry;
      // What is signed is stored as it came (state.md §18.2).
      const mtimeMs = c.signed === undefined ? clampMtime(c.mtimeMs, ctx.at) : c.mtimeMs;
      const signed = c.signed === undefined ? {} : { signed: c.signed };
      if (c.op === "mkdir") {
        entry = stamp({ path: c.path, kind: "dir", size: 0, mtimeMs, exec: false, etag: null, conflictOf: null, ...signed });
      } else {
        const keepOverride = c.neverSyncOverride === true || (ctx.p.kind === "device" && c.signed === undefined && previous?.neverSyncOverride === true);
        const body: Omit<Entry, "version" | "committedAt" | "deviceId" | "deviceName"> =
          c.kind === "file"
            ? { path: c.path, kind: "file", size: c.size, mtimeMs, exec: c.exec ?? false, chunks: c.chunks ?? [], crc32: c.crc32!, contentId: c.contentId, etag: etagOf(c.contentId), conflictOf: c.conflictOf ?? null }
            : { path: c.path, kind: "symlink", size: c.size, mtimeMs, exec: false, contentId: c.contentId, etag: etagOf(c.contentId), target: c.target!, conflictOf: c.conflictOf ?? null };
        Object.assign(body, signed);
        if (keepOverride) body.neverSyncOverride = true;
        if (c.result === true) body.result = true;
        if (c.cut === true) body.cut = true;
        if (c.wal === true) body.wal = true;
        if (c.bytesFrom !== undefined && (c.signed !== undefined || c.bytesFrom !== ctx.p.id)) body.bytesFrom = c.bytesFrom;
        entry = stamp(body);
        const own = !gitPath(c.path);
        if (own) plan.puts.push(c.contentId);
        if (previous !== null && previous.contentId !== c.contentId) {
          plan.changeCount += 1;
          if (own) plan.ownChanges += 1;
        }
      }
      put(c.path, entry, c.op, ctx.historyOp ?? c.op, null);
      plan.results.push({ op: c.op, path: c.path, entry: withoutChunks(entry), previous: previous && withoutChunks(previous), affected: 1 });
      affected += 1;
    } else if (c.op === "delete") {
      const previous = w.get(c.path);
      if (previous === null) throw new FilesError("not_found", "nothing to delete", { path: c.path });
      const tree = w.subtree(c.path);
      if (previous.kind === "dir" && tree.length > 1 && c.recursive !== true) throw new FilesError("dir_not_empty", "the directory is not empty", { path: c.path });
      if (tree.length > 1) plan.wideRoots.push(c.path);
      const kept = c.recursive === true && c.seenSeq !== undefined ? unseenBy(tree, c.path, c.seenSeq) : null;
      if (kept === null) {
        remove(c.path, tree, "delete", true, c.signed);
        plan.droppedLockRoots.push(c.path);
        plan.results.push({ op: "delete", path: c.path, entry: null, previous: withoutChunks(previous), affected: tree.length });
        affected += tree.length;
      } else {
        // state.md §4.1 (D-327): the writer had not seen these entries, so they stay, with the directories above
        // them. Locks and dead properties go with the removed subtrees only.
        const gone = tree.filter((e) => !kept.stay.has(e.path));
        for (const e of [...gone].reverse()) {
          if (counted(e)) plan.deleted.push({ path: e.path, contentId: e.contentId ?? "" });
          put(e.path, null, "delete", "delete", null);
        }
        for (const e of gone) {
          if (!kept.stay.has(parentOf(e.path))) continue;
          plan.propOps.push({ type: "drop", from: e.path, to: e.path });
          plan.droppedLockRoots.push(e.path);
        }
        const item: CommitResultItem = { op: "delete", path: c.path, entry: withoutChunks(previous), previous: withoutChunks(previous), affected: gone.length };
        item.kept = { count: kept.kept.length, paths: kept.kept.slice(0, KEPT_PATHS_MAX) };
        plan.results.push(item);
        affected += gone.length;
      }
    } else {
      const source = w.get(c.from);
      if (source === null) throw new FilesError("not_found", "the source does not exist", { path: c.from });
      const replaced = w.get(c.to);
      const caseOnly = c.op === "move" && ctx.caseInsensitive && foldPath(c.from) === foldPath(c.to);
      const tree = w.subtree(c.from);
      if (replaced !== null && !caseOnly) {
        const there = w.subtree(c.to);
        if (replaced.kind === "dir" && there.length > 1) plan.wideRoots.push(c.to);
        remove(c.to, there, "delete", true);
      }
      ensureParent(c.to);
      caseCheck(c.to, caseOnly ? c.from : undefined);
      if (c.op === "move") {
        for (const e of [...tree].reverse()) put(e.path, null, "delete", "move_out", null);
        plan.droppedLockRoots.push(c.from);
      }
      let top: Entry | null = null;
      for (const e of tree) {
        const path = c.to + e.path.slice(c.from.length);
        const mtimeMs = c.op === "move" && e.path === c.from && c.mtimeMs !== undefined ? clampMtime(c.mtimeMs, ctx.at) : e.mtimeMs;
        const { version: _v, committedAt: _c, deviceId: _d, deviceName: _n, signed: _s, ...body } = e; // a signature is for its path
        const moved = stamp({ ...body, path, mtimeMs });
        if (c.op === "copy" && counted(moved)) plan.puts.push(moved.contentId ?? "");
        put(path, moved, e.kind === "dir" ? "mkdir" : "put", c.op === "move" ? "move_in" : "copy_in", c.op === "move" ? e.path : null);
        if (e.path === c.from) top = moved;
      }
      plan.propOps.push({ type: c.op, from: c.from, to: c.to });
      plan.results.push({ op: c.op, path: c.to, entry: withoutChunks(top!), previous: replaced && withoutChunks(replaced), affected: tree.length });
      affected += tree.length;
    }
    if (affected > DEFAULTS.commitMaxAffectedEntries) tooMany(affected);
  }
  return plan;
}

/** state.md §9: mass delete (windowed), mass change, recent other writer; a client guard always holds. */
function guardCheck(env: CommitEnv, call: CommitCall, n: NsRow, plan: Plan, client: boolean): GuardDraft | null {
  const { p, at } = call;
  const s = env.settings();
  // The deletes of big files by the same device add up with these, and are one question with them (data-moves.md §4.3).
  const none = { count: 0, held: null, files: 0 };
  const big = p.kind === "device" && plan.deleted.length > 0 ? env.losses(n.id, p.id, at - DEFAULTS.massDeleteWindowMs) : none;
  const limitOf = (files: number) => Math.max(s.massDeleteMinFiles, Math.ceil((s.massDeletePercent / 100) * files));
  const tracked = guardedFiles(n) + big.files; // without what is in a `.git`, as the deletes are
  const key = principalKey(p);
  const draft = (reason: GuardDraft["reason"], deleteCount: number, changeCount?: number, of = tracked): GuardDraft => {
    const existing = env.pendingGuard(n.id, call.hash, at);
    return {
      existing,
      ns: n.id,
      principal: p,
      route: call.route,
      hash: call.hash,
      req: call.req,
      reason,
      deleteCount,
      trackedCount: of,
      threshold: limitOf(of),
      changeCount,
      samplePaths: (plan.deleted.length > 0 ? plan.deleted.map((d) => d.path) : plan.results.map((r) => r.path)).slice(0, 20),
      at,
      id: big.held ?? undefined,
    };
  };
  if (client) return draft("client_batch_threshold", plan.deleted.length);
  if (plan.deleted.length > 0) {
    const window = env.guardWindow(n.id, key, at - DEFAULTS.massDeleteWindowMs);
    const count = deletesIn([...window, { d: plan.deleted.map((x) => x.contentId), p: plan.puts }]) + big.count;
    if (count > limitOf(tracked) || big.held !== null) return draft("server_threshold", count);
  }
  const changer = p.kind === "web_session" || p.kind === "app_password" || (p.kind === "device" && (p as { deviceKind?: string }).deviceKind === "machine");
  if (changer && plan.changeCount > 0) {
    const window = env.guardWindow(n.id, key, at - DEFAULTS.massChangeWindowMs);
    const total = plan.changeCount + window.reduce((s2, r) => s2 + r.c, 0);
    const all = n.tracked_files + big.files; // changes in a `.git` count here, so its files do too
    if (total > limitOf(all)) return draft("mass_change", plan.deleted.length, total, all);
    // Most files can lie in a `.git`. So those outside have their own share too, as the deletes do.
    const own = plan.ownChanges + window.reduce((s2, r) => s2 + (r.o ?? r.c), 0);
    if (own > limitOf(tracked)) return draft("mass_change", plan.deleted.length, own);
  }
  if (p.kind === "app_password" && plan.wideRoots.length > 0) {
    for (const root of plan.wideRoots) {
      for (const [path, before] of plan.items.length > 0 ? collectOrig(plan, root) : []) {
        if (before === null || before.deviceId === p.id) continue;
        const seen = env.engine.props.seen(p.id, n.id, path, at);
        const recent = seen === null ? at - before.committedAt < DEFAULTS.webdavSeenTtlMs : seen !== before.etag;
        if (recent) return draft("recent_other_writer", plan.deleted.length);
      }
    }
  }
  return null;
}

function collectOrig(plan: Plan, root: string): [string, Entry | null][] {
  const out: [string, Entry | null][] = [];
  for (const i of plan.items) if (i.o === "delete" && (i.p === root || isAncestor(root, i.p))) out.push([i.p, i.v]);
  return out;
}

/** Re-sent commits after `idempotency_expired` (CR-39) are the client's business; nothing to do here. */
export const COMMIT_ROUTE = (ns: string) => `POST /v1/ns/${ns}/commit`;
