// A computer with a linked folder, and the commits it sends (state.md §4.1): in one commit every folder that was renamed
// or moved since the last sync, known by its inode, with the deletes before it or after all the rest. It stands in for
// app/internal/sync.
import { foldPath } from "../../../contracts/ts/src/files-service.ts";
import { nameOf, parentOf } from "../../src/control/files/tree.ts";

/** A file has a text, a folder has none. */
interface Node {
  ino: number;
  text?: string;
}

export interface Op {
  op: "delete" | "mkdir" | "put";
  path: string;
  text?: string;
  movedFrom?: string;
  movedFromVersion?: number;
  seenSeq?: number;
}

const below = (root: string, path: string) => path === root || path.startsWith(`${root}/`);
const inGit = (path: string) => path.split("/").includes(".git");
const isDir = (n: Node | undefined) => n !== undefined && n.text === undefined;
/** Whether `path` or a folder above it is one that `match` takes. */
const under = (path: string, match: (p: string) => boolean): boolean => path !== "" && (match(path) || under(parentOf(path), match));

export class Computer {
  readonly disk = new Map<string, Node>();
  /** What it uploaded or downloaded last. */
  private synced = new Map<string, Node>();
  private static inodes = 0;

  mkdir(path: string): void {
    if (path === "" || this.disk.has(path)) return;
    this.mkdir(parentOf(path));
    this.disk.set(path, { ino: ++Computer.inodes });
  }

  write(path: string, text: string): void {
    this.mkdir(parentOf(path));
    this.disk.set(path, { ino: ++Computer.inodes, text });
  }

  rm(path: string): void {
    for (const p of [...this.disk.keys()]) if (below(path, p)) this.disk.delete(p);
  }

  mv(from: string, to: string): void {
    this.mkdir(parentOf(to));
    const tree = [...this.disk].filter(([p]) => below(from, p));
    for (const [p] of tree) this.disk.delete(p);
    for (const [p, n] of tree) this.disk.set(to + p.slice(from.length), n);
  }

  /** `git init` or `git clone`: the files in it say nothing about which repository it is. */
  repo(path: string): void {
    this.mkdir(path);
    this.write(path === "" ? ".git/HEAD" : `${path}/.git/HEAD`, "ref: refs/heads/main\n");
  }

  /** `git worktree add`: `gitdir` is what git writes, by default the absolute path on this computer. */
  worktree(path: string, repo: string, gitdir = `/home/me/dev/${repo}`): void {
    this.mkdir(`${repo}/.git/worktrees/${nameOf(path)}`);
    this.write(`${path}/.git`, `gitdir: ${gitdir}/.git/worktrees/${nameOf(path)}\n`);
  }

  /** Another computer that has the same files. */
  twin(): Computer {
    const c = new Computer();
    for (const [p, n] of this.disk) {
      const own = { ...n, ino: ++Computer.inodes };
      c.disk.set(p, own);
      c.synced.set(p, own);
    }
    return c;
  }

  /**
   * The commits of one sync; `cut` splits a list, as limits and phases do, but never the folders that moved. With
   * `deletes: "last"` only those go first that free a name: the guard then sees that nothing is lost (state.md §9).
   */
  sync(cut: (ops: Op[]) => Op[][] = (ops) => [ops], deletes: "first" | "last" = "first"): Op[][] {
    const { disk, synced } = this;
    const place = new Map([...synced].filter(([p, n]) => isDir(n) && !inGit(p)).map(([p, n]) => [n.ino, p]));
    const was = new Map<string, string>();
    for (const [p, n] of disk) {
      const from = place.get(n.ino);
      const up = parentOf(p);
      // A folder that stayed is named too when the folder around it is another one now.
      const around = synced.has(up) && synced.get(up)!.ino !== disk.get(up)?.ino;
      if (from !== undefined && (from !== p || around)) was.set(p, from);
    }
    const named = new Map([...was].filter(([p, from]) => `${was.get(parentOf(p))}/${nameOf(p)}` !== from));
    const early = new Set(named.keys());
    for (const to of named.keys()) for (let d = parentOf(to); d !== ""; d = parentOf(d)) if (!synced.has(d)) early.add(d);
    // Another folder in a place it knows is written again when it is a repository, and when the one before is somewhere
    // else now: the router has to look at it, and its files can be the same.
    const inodes = new Set([...disk.values()].map((n) => n.ino));
    const another = (p: string) => isDir(disk.get(p)) && !inGit(p) && isDir(synced.get(p)) && synced.get(p)!.ino !== disk.get(p)!.ino;
    const again = (p: string) => another(p) && (disk.has(`${p}/.git`) || inodes.has(synced.get(p)!.ino));
    const mkdir = (path: string): Op => ({ op: "mkdir", path, ...(named.has(path) ? { movedFrom: named.get(path)! } : {}) });
    const paths = [...disk.keys()].sort();
    const other = (p: string) => synced.has(p) && isDir(synced.get(p)) !== isDir(disk.get(p));
    const isNew = (p: string) => !synced.has(p) || other(p);
    const gone = [...synced.keys()].filter((p) => !disk.has(p) || other(p)).sort().reverse();
    // A name in another case, and a file or folder at the very place of an early one, are in the way.
    const names = new Map([...early].map((p) => [foldPath(p), p]));
    const inTheWay = (p: string) => {
      for (let d = p; d !== ""; d = parentOf(d)) if (names.has(foldPath(d)) && (names.get(foldPath(d)) !== d || d === p)) return true;
      return false;
    };
    const drop = (list: string[]) => list.map((path): Op => ({ op: "delete", path }));
    const make = (list: string[]) => [
      ...list.filter((p) => isDir(disk.get(p))).map(mkdir),
      ...list.filter((p) => !isDir(disk.get(p))).map((path): Op => ({ op: "put", path, text: disk.get(path)!.text! })),
    ];
    const first = make([...early].sort());
    const rest = paths.filter((p) => !early.has(p) && (isNew(p) || again(p) || synced.get(p)!.text !== disk.get(p)!.text));
    // With the deletes last, one without git comes after them: the `.git` of the folder before it is still there until then.
    const late = (p: string) => under(p, other) || (again(p) && !disk.has(`${p}/.git`));
    this.synced = new Map(disk);
    const commits =
      deletes === "first" || named.size === 0
        ? [...cut(drop(gone)), first, ...cut(make(rest))]
        : [[...drop(gone.filter(inTheWay)), ...first], ...cut(make(rest.filter((p) => !late(p)))), ...cut(drop(gone.filter((p) => !inTheWay(p)))), ...cut(make(rest.filter(late)))];
    return commits.filter((ops) => ops.length > 0);
  }
}
