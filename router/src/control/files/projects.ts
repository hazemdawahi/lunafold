// The projects of a space (state.md §17): which folders are projects, their ids, and which one a session belongs to. The
// router works all of it out from what it gets anyway: the paths of commits, each `.git` file once, and the folders that
// sessions were started in. The list of a space is one row, written once by a commit that changes it.
import { DEFAULTS, type Entry, type Project, type ProjectKind } from "../../../../contracts/ts/src/index.ts";
import { FilesError, foldPath } from "../../../../contracts/ts/src/files-service.ts";
import { newId } from "../../lib/ids.ts";
import { utf8Bytes } from "../../lib/json.ts";
import type { Db } from "../db.ts";
import { homeOf, type Placed, type SessionRec, type Started } from "../sessions/model.ts";
import type { Warnings } from "../warnings.ts";
import type { FilesEngine } from "./engine.ts";
import type { LogItem } from "./log.ts";
import { cmpCodePoints, inSubtree, joinPath, nameOf, parentOf } from "./tree.ts";
import { holds } from "./within.ts";

/** A project as it is stored. */
interface ProjectRec {
  id: string;
  root: string;
  kind: ProjectKind;
  /** The name the owner gave it. */
  name?: string | undefined;
  /** Since when its folder, or its `.git`, is not there. */
  gone?: number;
  /** A worktree: the path in its `.git` file, and the id of the repository found by it. */
  gitdir?: string | undefined;
  main?: string;
  /** Where it was before, the newest place first, and when it left. */
  former?: { root: string; until: number }[];
}

interface StoredList {
  list: ProjectRec[];
  /** Folders whose `.git` file is still to be read. */
  unread: string[];
}

/** A session of the space: where it was started, and what the list shows of it. */
export interface Home extends Started {
  archived: boolean;
  lastActivityAt: number;
}

/** The folder that was at `from` is at `to` now (state.md §17.2), on the disk of `by`, which had applied the space up to `seen`. */
export interface Move {
  from: string;
  to: string;
  seen?: number | undefined;
  by?: string;
}

/**
 * Which of a commit's moves takes the folder `root` along (state.md §17.2): the one whose `from` is the longest at or above
 * it. None when it stays: also when another writer put it there, unseen by the one that moved the folder around it, whose
 * disk does not have it. `index` reads the space as it was before the commit.
 */
export function moverOf(moves: readonly Move[], fold: (path: string) => string, index: Get): (root: string) => Move | undefined {
  const byFrom = new Map<string, Move>();
  for (const m of moves) if (!byFrom.has(fold(m.from))) byFrom.set(fold(m.from), m);
  return (root) => {
    let d = fold(root);
    while (d !== "" && !byFrom.has(d)) d = parentOf(d);
    const m = byFrom.get(d);
    return m === undefined || (d !== fold(root) && unseen(m, index(root))) ? undefined : m;
  };
}

/** Whether another writer wrote this entry after what the one that moved a folder had seen. */
export const unseen = (m: Move, e: Entry | null): boolean => m.seen !== undefined && e !== null && e.version > m.seen && e.deviceId !== m.by;

/** What a `.git` file held when it was read, by the folder it is in. */
export type GitTexts = ReadonlyMap<string, { contentId: string; text: string }>;

/** What a project is called by: its folder, and the name its owner gave it. */
export type Named = Pick<ProjectRec, "root" | "kind" | "name">;

type Get = (path: string) => Entry | null;
type LimitName = "projectsPerSpaceMax" | "projectListMaxBytes";
type Left = { p: ProjectRec; until: number };

/** Whether a repository or a worktree is there. */
const hasGit = (p: ProjectRec | undefined): p is ProjectRec => p !== undefined && p.gone === undefined && (p.kind === "repository" || p.kind === "worktree");

/** What a `.git` file says (state.md §17.1): no kind for a submodule, nor without a `gitdir:` line. */
function readGitFile(text: string): { kind: "repository" | "worktree" | null; gitdir?: string } {
  const dir = (/^gitdir: *(.*?)\s*$/m.exec(text)?.[1] ?? "").replaceAll("\\", "/").normalize("NFC");
  if (/\/worktrees\/[^/]+$/.test(dir)) return { kind: "worktree", gitdir: dir };
  return { kind: dir === "" || dir.includes("/modules/") ? null : "repository" };
}

/** The rules of state.md §17 for one space, over its index and the folders of its sessions. */
export class ProjectList {
  /** By folded root. */
  private readonly byRoot = new Map<string, ProjectRec>();
  private readonly byId = new Map<string, ProjectRec>();
  /** Folded root → root. */
  private readonly unread = new Map<string, string>();
  /** Folded former root → who left it; made when it is needed. */
  private leavers: Map<string, Left[]> | null = null;
  /** The index, until `save` the one after the change in progress; the time of that change, the sessions' folders. */
  private get: Get;
  private now = 0;
  private homes: Home[] = [];
  /** Since the last `save`: whether something changed, and the new projects. */
  private changed: boolean;
  private added: ProjectRec[] = [];
  private saved = { list: "", unread: "" };

  constructor(
    private readonly spaceId: string,
    private readonly fold: (path: string) => string,
    private readonly index: Get,
    private readonly sessions: () => Home[],
    stored: StoredList | null,
    private readonly max: Record<LimitName, number> = DEFAULTS,
    private readonly sessionsOn = true,
  ) {
    this.get = index;
    for (const p of stored?.list ?? [{ id: `prj_${spaceId.slice(4)}`, root: "", kind: "workspace" as const }]) this.put(p);
    for (const root of stored?.unread ?? []) this.unread.set(fold(root), root);
    this.changed = stored === null;
    if (stored !== null) this.saved = this.json();
  }

  private at(root: string): ProjectRec | undefined {
    return this.byRoot.get(this.fold(root));
  }

  private put(p: ProjectRec): void {
    this.byRoot.set(this.fold(p.root), p);
    this.byId.set(p.id, p);
  }

  private drop(p: ProjectRec): void {
    if (this.at(p.root) === p) this.byRoot.delete(this.fold(p.root));
    this.byId.delete(p.id);
    this.leavers = null;
    this.changed = true;
  }

  // -- which project (state.md §17.4) -----------------------------------------------------------

  /** Whether `path` is the folder `dir` or in it. */
  within(dir: string, path: string): boolean {
    return dir === "" || inSubtree(this.fold(dir), this.fold(path));
  }

  /**
   * The project at the first folder, from `h.cwd` upwards, that is the place of one or was since the session was started:
   * the one that is there; then the last that left; then the one whose folder is gone. What left before the session's own
   * folder was written is no longer around it: another folder is there, and the session would work in that one.
   */
  private find(h: Started): ProjectRec | undefined {
    for (let d = this.fold(h.cwd); d !== ""; d = parentOf(d)) {
      const here = this.byRoot.get(d);
      if (here !== undefined && here.gone === undefined) return here;
      const [last] = this.leftFrom(d).filter((x) => x.until >= h.at && !this.writtenSince(h.cwd, x.until)).sort((a, b) => b.until - a.until);
      if (last !== undefined || here !== undefined) return last?.p ?? here;
    }
    return undefined;
  }

  /** Whether there is a folder at `path` whose entry is from `at` or later. */
  private writtenSince(path: string, at: number): boolean {
    const e = this.get(path);
    return e?.kind === "dir" && e.committedAt >= at && !this.ruin(path);
  }

  /**
   * Whether the `.git` of a folder has nothing of a repository in it. A computer from before `movedFrom` makes a folder
   * that went elsewhere again like that, for the hooks it keeps there itself.
   */
  private ruin(root: string): boolean {
    return this.get(joinPath(root, ".git"))?.kind === "dir" && !["HEAD", "objects"].some((name) => this.get(joinPath(root, `.git/${name}`)) !== null);
  }

  private leftFrom(folded: string): Left[] {
    if (this.leavers === null) {
      this.leavers = new Map();
      for (const p of this.byRoot.values()) {
        for (const { root, until } of p.former ?? []) {
          const key = this.fold(root);
          this.leavers.set(key, [...(this.leavers.get(key) ?? []), { p, until }]);
        }
      }
    }
    return this.leavers.get(folded) ?? [];
  }

  /** The nearest repository or worktree above a folder: a folder in it is no project of its own (D-383). */
  private repositoryAbove(root: string): ProjectRec | undefined {
    for (let d = this.fold(root); d !== ""; ) {
      d = parentOf(d);
      const p = this.byRoot.get(d);
      if (hasGit(p)) return p;
    }
    return undefined;
  }

  of(h: Started): ProjectRec {
    const p = this.find(h);
    if (p === undefined) return this.byRoot.get("")!;
    // The sessions of a worktree that is gone are its repository's.
    if (p.gone !== undefined && p.main !== undefined) return this.byId.get(p.main) ?? p;
    return p.kind === "folder" ? (this.repositoryAbove(p.root) ?? p) : p;
  }

  /** Where a project is now; null when its folder is gone. A folder in a repository is no project of its own. */
  rootOf(id: string): string | null {
    const p = this.byId.get(id);
    return p === undefined || p.gone !== undefined ? null : ((p.kind === "folder" ? this.repositoryAbove(p.root) : undefined) ?? p).root;
  }

  /** Where the projects are whose folder is there. */
  roots(): string[] {
    return [...new Set([...this.byId.keys()].map((id) => this.rootOf(id)).filter((root) => root !== null))];
  }

  /** The repository of a worktree. */
  mainOf(p: ProjectRec): ProjectRec | undefined {
    return p.main === undefined ? undefined : this.byId.get(p.main);
  }

  /** D-387: where the project of a session went, when it left the session's folder since the session was started. */
  moved(h: Started): { projectId: string; from: string; to: string } | null {
    const [own, of] = [this.find(h), this.of(h)];
    const p = own !== undefined && own.gone === undefined ? own : of; // a folder that is in a repository now went there itself
    for (let d = this.fold(h.cwd); d !== "" && d !== this.fold(p.root); d = parentOf(d)) {
      const from = p.former?.findLast((f) => f.until >= h.at && this.fold(f.root) === d);
      if (from !== undefined) return { projectId: of.id, from: from.root, to: p.root };
    }
    return null;
  }

  // -- what changes the list (state.md §17.2, §17.3) ----------------------------------------------

  /** `get` reads the index as it is after the change. */
  private begin(get: Get, at: number): void {
    this.get = get;
    this.now = at;
    this.homes = this.sessions();
  }

  /** The list from the index, which has a `.git` in the folders `roots`: the first one of a space, or what it holds put right. */
  make(at: number, roots: string[]): void {
    this.begin(this.index, at);
    for (const root of new Set([...roots, ...[...this.byRoot.values()].map((p) => p.root)])) this.settle(root);
    this.link();
    this.adopt();
  }

  /** One commit: its moves are read against the places before it, then the router looks at every path that matters. */
  commit(get: Get, at: number, items: readonly Pick<LogItem, "p" | "o" | "e" | "v">[], moves: readonly Move[]): void {
    this.begin(get, at);
    const written = new Set(items.filter((it) => it.o !== "delete" && nameOf(it.p) === ".git").map((it) => parentOf(it.p)));
    for (const p of this.follow(moves)) {
      const git = get(joinPath(p.root, ".git"));
      const known = git?.kind === "file" ? p.gone === undefined || p.gitdir !== undefined : p.gone === undefined && p.kind !== "folder";
      if (git === null || written.has(p.root) || !known) this.settle(p.root);
      else {
        // This `.git` can still be the one of the folder that was here before. What came stays what it was: its own
        // `.git` is in a later commit when it is another one.
        if (p.gitdir !== undefined) p.kind = "worktree";
        delete p.gone;
        this.unread.delete(this.fold(p.root));
      }
    }
    const came = new Set(moves.map((m) => this.fold(m.to)));
    let started: Set<string> | undefined;
    let arrived = false;
    let linked = false;
    for (const it of items) {
      const segs = it.p.split("/");
      const git = segs.indexOf(".git");
      linked ||= segs.includes("worktrees");
      if (git >= 0) {
        const root = segs.slice(0, git).join("/");
        if (git === segs.length - 1 || (it.o !== "delete" && !hasGit(this.at(root)))) this.settle(root);
      } else if (it.o === "delete" || it.e?.kind === "dir") {
        const p = this.at(it.p);
        if (p !== undefined) {
          if (it.o === "delete" || p.gone !== undefined) this.settle(it.p);
        } else if (it.o !== "delete") {
          // A folder that was there already can hold a `.git`: the project of this place left it to another folder. One that
          // moved here and was no project has none: this can be the one of the folder before it, and its own would be written.
          if (it.v !== null && !came.has(this.fold(it.p))) this.settle(it.p);
          started ??= new Set(this.homes.map((h) => this.fold(h.cwd)));
          arrived ||= started.has(this.fold(it.p));
        }
      }
    }
    if (this.changed || linked) this.link();
    if (this.changed || arrived) this.adopt();
  }

  /** `.git` files were read. One that is missing in `texts`, or changed since, stays to be read. */
  read(at: number, texts: GitTexts): void {
    this.begin(this.index, at);
    for (const root of [...this.unread.values()]) {
      const e = this.get(joinPath(root, ".git"));
      const t = texts.get(root);
      if (e?.kind !== "file") this.settle(root);
      else if (t !== undefined && t.contentId === e.contentId) this.settle(root, readGitFile(t.text));
    }
    this.link();
    this.adopt();
  }

  /** A session has another folder. */
  session(at: number): void {
    this.begin(this.index, at);
    this.adopt();
  }

  rename(id: string, name: string | null): void {
    const p = this.byId.get(id);
    if (p === undefined || (p.name ?? null) === name) return;
    p.name = name ?? undefined;
    this.changed = true;
  }

  /**
   * Lets go of what is gone since before `cutoff` and has no session. A worktree stays while a session that was started
   * in it is there: by it the router knows the repository that session belongs to.
   */
  prune(cutoff: number): void {
    const homes = new Set(this.sessions().map((h) => this.find(h)));
    for (const p of this.idle()) if (p.gone! < cutoff && !homes.has(p)) this.drop(p);
  }

  /** Where the projects were before whose place now is one of `there`, and until when. */
  before(there: (root: string) => boolean): { root: string; until: number }[] {
    return [...this.byRoot.values()].flatMap((p) => (p.former !== undefined && there(p.root) ? p.former : []));
  }

  /** Every project at or below a folder that moved goes with it. Returns those that have another place now. */
  private follow(moves: readonly Move[]): ProjectRec[] {
    if (moves.length === 0) return [];
    const mover = moverOf(moves, this.fold, this.index);
    const going: { p: ProjectRec; m: Move; to: string }[] = [];
    for (const p of this.byRoot.values()) {
      const m = mover(p.root);
      if (m !== undefined) going.push({ p, m, to: [m.to, ...p.root.split("/").slice(m.from.split("/").length)].join("/") });
    }
    // Where two come to one folder, the one whose `to` is the longest has it.
    going.sort((a, b) => a.m.to.length - b.m.to.length);
    for (const { p } of going) this.byRoot.delete(this.fold(p.root));
    const went = going.filter(({ p, to }) => p.root !== to).map(({ p }) => p);
    if (went.length > 0) this.changed = true;
    for (const { p, to } of going) {
      const before = this.at(to);
      if (before !== undefined) this.drop(before); // it gives up the place
      if (this.fold(p.root) !== this.fold(to)) {
        // Beyond the last few, those are kept in which a session was started.
        p.former = [{ root: p.root, until: this.now }, ...(p.former ?? [])].filter(
          (f, i) => i < DEFAULTS.projectFormerRootsMax || this.homes.some((h) => f.until >= h.at && this.within(f.root, h.cwd)),
        );
        this.leavers = null;
      }
      p.root = to;
      this.put(p);
    }
    return went.filter((p) => this.byId.has(p.id));
  }

  /** Makes the project at `root` what the index and the sessions say. `file`: what its `.git` file says, once it was read. */
  private settle(root: string, file?: ReturnType<typeof readGitFile>): void {
    const isDir = (r: string) => r === "" || this.get(r)?.kind === "dir";
    let p = this.at(root);
    if (p !== undefined && !isDir(root)) root = p.root; // the same folder can have another spelling by now
    const there = isDir(root);
    const key = this.fold(root);
    // An empty `.git` makes no repository, and one that is there stays while its `.git` does.
    const git = there && (hasGit(p) || !this.ruin(root)) ? this.get(joinPath(root, ".git")) : null;
    if (git?.kind === "file" && file === undefined) {
      if (this.unread.get(key) !== root) this.changed = true;
      this.unread.set(key, root);
      return; // until it is read, a project here stays as it was
    }
    if (this.unread.delete(key)) this.changed = true;
    let kind: ProjectKind | null = git === null ? null : git.kind === "file" ? file!.kind : "repository";
    if (kind === null && root === "") kind = "workspace";
    if (kind === null && there && this.ran(root, p)) kind = "folder";
    if (kind === null) {
      if (p !== undefined && p.gone === undefined) {
        p.gone = this.now;
        this.changed = true;
      }
      return;
    }
    // A folder keeps what its `.git` file said: when a worktree is removed or moved, that file can be the first to go.
    const gitdir = kind === "folder" ? p?.gitdir : file?.gitdir;
    if (p === undefined) {
      p = { id: newId("prj_", this.now), root, kind };
      this.put(p);
      this.added.push(p);
    } else if (p.root === root && p.kind === kind && p.gone === undefined && p.gitdir === gitdir) return;
    p.root = root;
    p.kind = kind;
    delete p.gone;
    if (p.gitdir !== gitdir) {
      p.gitdir = gitdir;
      delete p.main;
    }
    this.changed = true;
  }

  /** Whether a folder without git is a project: it was one, a session belongs to it, or began in it and in no other one. */
  private ran(root: string, p: ProjectRec | undefined): boolean {
    if (p?.kind === "folder") return true;
    if (p !== undefined) return this.homes.some((h) => this.find(h) === p);
    const key = this.fold(root);
    // A `.git` file above that is still to be read can make this folder a part of a worktree.
    for (let d = key; d !== ""; d = parentOf(d)) if (this.unread.has(d)) return false;
    return this.homes.some((h) => h.guessed !== true && this.fold(h.cwd) === key && this.find(h) === undefined);
  }

  /**
   * Sessions make projects: of the folder they were started in when it is in no other one than the linked folder, and
   * again of a former repository that they belong to.
   */
  private adopt(): void {
    const roots = new Set<string>();
    for (const h of this.homes) {
      const p = this.find(h);
      if (p === undefined ? h.cwd !== "" && h.guessed !== true : p.gone !== undefined) roots.add(p?.root ?? h.cwd);
    }
    for (const root of [...roots].sort((a, b) => a.length - b.length)) this.settle(root);
  }

  /** Finds the repository of each worktree that has none; it keeps the one it found until its `.git` file changes. */
  private link(): void {
    for (const p of this.byRoot.values()) {
      if (p.kind !== "worktree" || p.gone !== undefined || p.gitdir === undefined || (p.main !== undefined && this.byId.has(p.main))) continue;
      const main = this.repositoryOf(p.root, p.gitdir);
      if (main === undefined || main === p) continue;
      p.main = main.id;
      this.changed = true;
    }
  }

  /**
   * `gitdir` is `<repository>/.git/…/worktrees/<name>`, or `<folder>/<bare repository>/worktrees/<name>`: the repository
   * is the project at the longest end of the first part that has the rest of the path in the index. An absolute path is
   * one of the device that made the worktree; a relative one starts at the worktree's folder.
   */
  private repositoryOf(root: string, gitdir: string): ProjectRec | undefined {
    const absolute = /^(?:\/|[A-Za-z]:)/.test(gitdir);
    const segs = absolute || root === "" ? [] : root.split("/");
    for (const s of gitdir.split("/")) {
      if (s === "..") {
        if (segs.pop() === undefined) return undefined; // outside of the linked folder
      } else if (s !== "" && s !== ".") segs.push(s);
    }
    const git = segs.indexOf(".git");
    const end = git < 0 ? segs.length - 3 : git;
    if (end < 0) return undefined;
    const rest = segs.slice(end).join("/");
    for (let i = 0; i <= (absolute ? end : 0); i++) {
      const p = this.at(segs.slice(i, end).join("/"));
      if (p !== undefined && (p.kind === "repository" || p.kind === "worktree") && this.get(joinPath(p.root, rest)) !== null) return p;
    }
    return undefined;
  }

  // -- the list (state.md §17.5) ------------------------------------------------------------------

  /** The projects that are gone and have no session, the one that went first ahead. */
  private idle(): ProjectRec[] {
    const used = new Set(this.sessions().map((h) => this.of(h)));
    return [...this.byRoot.values()].filter((p) => p.gone !== undefined && !used.has(p)).sort((a, b) => a.gone! - b.gone!);
  }

  /** The limits, which never stop a commit (D-389). Returns the one that kept a project out of the list. */
  private fit(): LimitName | null {
    const sizeOf = (p: ProjectRec) => utf8Bytes(JSON.stringify(p)) + 1;
    const kept = new Map([...this.byRoot.values()].map((p) => [p, sizeOf(p)]));
    let bytes = [...kept.values()].reduce((sum, n) => sum + n, 0);
    const over = (): LimitName | null => (kept.size > this.max.projectsPerSpaceMax ? "projectsPerSpaceMax" : bytes > this.max.projectListMaxBytes ? "projectListMaxBytes" : null);
    const drop = (p: ProjectRec) => {
      bytes -= kept.get(p)!;
      kept.delete(p);
      this.drop(p);
    };
    if (over() === null) return null;
    let refused: LimitName | null = null;
    const refuse = (p: ProjectRec) => {
      if (over() === null || !kept.has(p)) return;
      refused = over();
      drop(p);
    };
    for (const p of this.idle()) if (over() !== null) drop(p);
    for (const p of this.added.reverse()) refuse(p);
    // Moves alone made it too large: the former places go, and no project does.
    for (const p of kept.keys()) {
      if (over() === null) break;
      delete p.former;
      this.leavers = null;
      bytes += sizeOf(p) - kept.get(p)!;
      kept.set(p, sizeOf(p));
    }
    return refused;
  }

  private json(): { list: string; unread: string } {
    return { list: JSON.stringify([...this.byRoot.values()]), unread: JSON.stringify([...this.unread.values()]) };
  }

  /** What is new since the last call: the row, null when it is as it was, and what the limits did. */
  save(): { row: string | null; listed: boolean; full: LimitName | null; added: boolean } {
    const full = this.changed ? this.fit() : null;
    this.get = this.index;
    if (!this.changed) return { row: null, listed: false, full, added: false };
    const added = this.added.some((p) => this.byId.has(p.id));
    const now = this.json();
    const listed = now.list !== this.saved.list;
    const row = listed || now.unread !== this.saved.unread ? `{"list":${now.list},"unread":${now.unread}}` : null;
    this.saved = now;
    this.changed = false;
    this.added = [];
    return { row, listed, full, added };
  }

  /** The folders whose `.git` file is still to be read. */
  toRead(): string[] {
    return [...this.unread.values()];
  }

  /**
   * What `GET /v1/projects` and `projects.changed` carry, ordered by root. `servers`: which of them has a folder. `closed`: kept on
   * one computer (state.md §17.5).
   */
  view(spaceName: string, servers: readonly { deviceId: string; has: (root: string) => boolean }[] = [], closed: (path: string) => boolean = () => false): Project[] {
    const last = new Map<ProjectRec, number>();
    const live = new Set<ProjectRec>();
    for (const h of this.sessions()) {
      const p = this.of(h);
      last.set(p, Math.max(last.get(p) ?? 0, h.lastActivityAt));
      if (this.sessionsOn && !h.archived) live.add(p); // while they are off nobody can archive one (files-api.md §6.1)
    }
    const shown = new Map<string, ProjectRec>();
    for (const [key, p] of this.byRoot) {
      if (closed(p.root)) continue;
      if (p.gone === undefined ? p.kind !== "folder" || this.repositoryAbove(p.root) === undefined : live.has(p)) shown.set(key, p);
    }
    const ids = new Set([...shown.values()].map((p) => p.id));
    const around = (key: string): string | null => {
      for (let d = parentOf(key); d !== ""; d = parentOf(d)) if (shown.has(d)) return shown.get(d)!.id;
      return null;
    };
    return [...shown]
      .map(
        ([key, p]): Project => ({
          projectId: p.id,
          spaceId: this.spaceId,
          root: p.root,
          kind: p.kind,
          name: p.name ?? (p.root === "" ? spaceName : nameOf(p.root)),
          mainProjectId: p.kind === "worktree" && p.main !== undefined && ids.has(p.main) ? p.main : null,
          parentProjectId: around(key),
          state: p.gone === undefined ? "present" : "missing",
          lastActivityAt: last.get(p) ?? null,
          servers: servers.filter((s) => s.has(p.root)).map((s) => s.deviceId),
        }),
      )
      .sort((a, b) => cmpCodePoints(a.root, b.root));
  }
}

/** The lists of all spaces: a row each, read when it is first needed after a wake. */
export class Projects {
  private readonly lists = new Map<string, ProjectList>();
  /** The spaces whose list could not be stored, and in which entry: nothing is tried again before the next one. */
  private readonly refused = new Map<string, number>();
  /** What the end of this entry has to do. Kept through `reset`: a list that is sent once too often does no harm. */
  private readonly changed = new Set<string>();
  private readonly waiting = new Set<string>();
  /** Whether a list has a new project: the computers look there for environment files (values.md §4.3). */
  private added = false;

  constructor(
    private readonly db: Db,
    private readonly files: FilesEngine,
    private readonly warnings: Warnings,
    private readonly sessions: () => SessionRec[],
    private readonly servers: (ns: string) => { deviceId: string; projects: string[] | null }[],
    private readonly sessionsOn = true,
    private readonly closed: (ns: string, path: string) => boolean = () => false,
  ) {}

  reset(): void {
    this.lists.clear();
  }

  private index(ns: string): Get {
    return (path) => this.files.tree.get(ns, path);
  }

  private list(ns: string, at: number): ProjectList {
    const known = this.lists.get(ns);
    if (known !== undefined) return known;
    const n = this.files.nsRow(ns);
    const fold = n?.case_insensitive === 0 ? (p: string) => p : foldPath;
    const homes = () => this.sessions().filter((s) => s.spaceId === ns).map((s): Home => ({ ...homeOf(s), archived: s.archived, lastActivityAt: s.lastActivityAt }));
    const row = this.db.one<{ data: string }>("SELECT data FROM proj WHERE ns = ?", ns);
    const list = new ProjectList(ns, fold, this.index(ns), homes, row === null ? null : (JSON.parse(row.data) as StoredList), undefined, this.sessionsOn);
    const missed = n !== null && n.proj_seq !== n.head_seq;
    if (row === null || missed) {
      // state.md §17.3: a space without a list gets it from the index (one query) and the sessions, and one that is there
      // is put right after commits it did not see: a router from before projects took them, to which the owner went back.
      const found = this.db.all<{ dir: string }>(`SELECT DISTINCT dir FROM dirent WHERE ns = ? AND instr(data, '".git":{') > 0`, ns);
      list.make(at, found.map((r) => r.dir));
      // Whoever needs the first one gets it whole, so no viewer is told of it.
      if (this.store(ns, list, at) && row !== null) this.changed.add(ns);
      if (missed) this.db.run("UPDATE ns SET proj_seq = head_seq WHERE id = ?", ns);
      this.wait(ns, list);
    }
    this.lists.set(ns, list); // not before it is stored: made again after the next wake it would have other ids
    return list;
  }

  /** The list, or null in an entry that cannot store it (the rows of the day are used up). */
  private stored(ns: string, at: number): ProjectList | null {
    if (this.refused.get(ns) === at) return null;
    try {
      return this.list(ns, at);
    } catch (err) {
      console.error("the projects of a space were not stored", err);
      this.refused.set(ns, at);
      return null;
    }
  }

  /** Stores the list when it changed; returns whether its projects did. */
  private store(ns: string, list: ProjectList, at: number): boolean {
    const { row, listed, full, added } = list.save();
    this.added ||= added;
    if (row !== null) this.db.run("INSERT INTO proj (ns, data) VALUES (?, ?) ON CONFLICT (ns) DO UPDATE SET data = excluded.data", ns, row);
    const key = `projects_too_many:${ns}`;
    if (full === null) {
      if (added) this.warnings.clear("projects_too_many", key);
    } else if (!this.warnings.has("projects_too_many", at, key)) {
      this.warnings.raise("projects_too_many", "A linked folder has more projects than the router keeps, so new ones are not listed", { spaceId: ns, limitName: full }, at, { key });
    }
    return listed;
  }

  /** Has the `.git` files read that are left to read, at the end of this entry. */
  private wait(ns: string, list: ProjectList): void {
    if (list.toRead().length > 0) this.waiting.add(ns);
  }

  /** Step 9 of a commit (state.md §4.2), in its transaction and before the index is written; `get` reads the index after it. */
  commit(ns: string, items: readonly LogItem[], moves: readonly Move[], get: Get, at: number): void {
    const list = this.list(ns, at);
    list.commit(get, at, items, moves);
    if (this.store(ns, list, at)) this.changed.add(ns);
    this.wait(ns, list);
  }

  before(ns: string, there: (root: string) => boolean, at: number): { root: string; until: number }[] {
    return this.stored(ns, at)?.before(there) ?? [];
  }

  // -- sessions (state.md §17.4) --------------------------------------------------------------------

  /** `projectId` of a session's summary: the one it had when the list is not to be had. */
  idOf(s: SessionRec, at: number): string | undefined {
    return this.stored(s.spaceId, at)?.of(homeOf(s)).id ?? s.derived?.projectId;
  }

  /** The project of `s`, and the repository of a worktree, for whoever names it; undefined when the list is not to be had. */
  projectOf(s: Placed, at: number): (Named & { main?: Named | undefined }) | undefined {
    const list = this.stored(s.spaceId, at);
    const p = list?.of(homeOf(s));
    return p && { root: p.root, kind: p.kind, name: p.name, main: list!.mainOf(p) };
  }

  /**
   * What the big files of a session's project are known by (data-moves.md §4.1): the id of the project and its folder, or the
   * session's own folder where the project is the whole workspace.
   */
  folderOf(s: Placed, at: number): { projectId: string; root: string } {
    const { cwd } = homeOf(s);
    const p = this.stored(s.spaceId, at)?.of(homeOf(s));
    return p === undefined || p.root === "" ? { projectId: "", root: cwd } : { projectId: p.id, root: p.root };
  }

  /** The folder of a project now; null: it is gone, or is no project of the workspace. */
  rootOf(ns: string, projectId: string, at: number): string | null {
    return this.stored(ns, at)?.rootOf(projectId) ?? null;
  }

  roots(ns: string, at: number): string[] {
    return this.stored(ns, at)?.roots() ?? [];
  }

  /** `s` comes, goes, or is archived or not: a project whose folder is gone is in the list by its sessions. */
  touch(s: SessionRec, at: number): void {
    if (this.list(s.spaceId, at).of(homeOf(s)).gone !== undefined) this.changed.add(s.spaceId);
  }

  /**
   * `s` registers with `cwd`, and its record is still as it was before. The folder of a session is the one it was started
   * in (`start`, when its computer says so), until a `cwd` outside of it; returns whether the router learned it now.
   */
  rehome(s: SessionRec, created: boolean, spaceId: string, cwd: string, start: string | null, at: number): boolean {
    const home = homeOf(s);
    const known = !created && s.spaceId === spaceId;
    const to = [start, known ? home.cwd : null].find((dir) => dir !== null && this.list(spaceId, at).within(dir, cwd)) ?? cwd;
    const same = known && to === home.cwd;
    if (same && s.home !== undefined) return false;
    if (!created) this.touch(s, at);
    s.home = { cwd: to, at: same ? home.at : created || to === start ? Math.min(s.createdAt ?? at, at) : at };
    return true;
  }

  /** After `rehome` and the store of the record: the folder can be a project by this session. */
  adopt(s: SessionRec, at: number): void {
    const list = this.list(s.spaceId, at);
    list.session(at);
    if (this.store(s.spaceId, list, at)) this.changed.add(s.spaceId);
    this.wait(s.spaceId, list);
    this.touch(s, at);
  }

  /** D-387: set while the `cwd` of `s` is no folder of the index since its project moved away from there. */
  moved(s: SessionRec, at: number): { projectId: string; from: string; to: string } | null {
    if (s.cwd === "" || this.files.tree.get(s.spaceId, s.cwd)?.kind === "dir") return null;
    return this.list(s.spaceId, at).moved(homeOf(s));
  }

  // -- `.git` files (state.md §17.3) ------------------------------------------------------------------

  /** The spaces that have `.git` files to read since the last call. */
  takeWaiting(): string[] {
    const out = [...this.waiting];
    this.waiting.clear();
    return out;
  }

  /** What a pass has to read; one that fails waits for the next commit or the hourly run. */
  toRead(ns: string, at: number): { root: string; entry: Entry }[] {
    return this.list(ns, at).toRead().flatMap((root) => {
      const entry = this.files.tree.get(ns, joinPath(root, ".git"));
      return entry?.kind === "file" ? [{ root, entry }] : [];
    });
  }

  read(ns: string, texts: GitTexts, at: number): void {
    const list = this.list(ns, at);
    list.read(at, texts);
    if (this.store(ns, list, at)) this.changed.add(ns);
  }

  // -- the lists (state.md §17.5) ---------------------------------------------------------------------

  /** The spaces whose list changed since the last call. */
  takeChanged(): string[] {
    const out = [...this.changed];
    this.changed.clear();
    return out;
  }

  /** Whether a list got a new project since the last call. */
  takeAdded(): boolean {
    const out = this.added;
    this.added = false;
    return out;
  }

  /** The space is new, or has another name, which is the one of the linked folder itself. */
  renamed(ns: string): void {
    this.changed.add(ns);
  }

  /** A folder of the space is kept on one computer from now on, or no more. */
  shownAnew(ns: string): void {
    this.changed.add(ns);
  }

  /** A server has other projects of the space now, or is removed. */
  serversChanged(ns: string): void {
    this.changed.add(ns);
  }

  view(ns: string, at: number): Project[] {
    const n = this.files.nsRow(ns);
    const servers = this.servers(ns).map(({ deviceId, projects }) => ({ deviceId, has: holds(projects, n?.case_insensitive !== 0) }));
    return this.list(ns, at).view(n?.name ?? ns, servers, (path) => this.closed(ns, path));
  }

  /** What viewers are sent; null while the list is not to be had, which costs them nothing else. */
  pushed(ns: string, at: number): Project[] | null {
    return this.stored(ns, at) === null ? null : this.view(ns, at);
  }

  /** `PATCH /v1/projects/{projectId}`: null gives the folder's name back, undefined changes nothing. */
  rename(id: string, name: string | null | undefined, at: number): Project {
    for (const { spaceId } of this.files.spaces()) {
      const found = () => this.view(spaceId, at).find((p) => p.projectId === id);
      if (found() === undefined) continue;
      const list = this.list(spaceId, at);
      if (name !== undefined) list.rename(id, name);
      if (this.store(spaceId, list, at)) this.changed.add(spaceId);
      return found()!;
    }
    throw new FilesError("not_found", "no such project");
  }

  /** Hourly: lets go of projects that are gone since before `cutoff`, and has the `.git` files read that could not be. */
  prune(at: number, cutoff: number): void {
    for (const { ns } of this.db.all<{ ns: string }>("SELECT ns FROM proj")) {
      const list = this.list(ns, at);
      list.prune(cutoff);
      this.store(ns, list, at);
      this.wait(ns, list);
    }
  }
}
