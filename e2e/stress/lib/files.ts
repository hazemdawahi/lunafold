// The files of a storm: a person who edits them on a computer, another computer that saves some, both on the same few
// files, and the question at the end where each of their last texts is.
import { createHash } from "node:crypto";
import { existsSync, mkdirSync, readFileSync, renameSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { contentIdOf } from "../../../contracts/ts/src/files-service.ts";
import type { Elsewhere } from "../../src/elsewhere.ts";
import type { Entry, Phone } from "../../src/phone.ts";
import { localTree, sameTree, sha256 } from "../../src/scenario.ts";
import { sleep } from "../../src/wait.ts";
import { between, pick, type Finds, type Stream } from "./storm.ts";

/** The id of a file this small. An empty one has no chunk (state.md §2.3): a program that is killed while it writes leaves such files. */
export const idOf = (text: string | Buffer): Promise<string> => {
  const size = Buffer.byteLength(text);
  return contentIdOf(size === 0 ? [] : [{ sha256: createHash("sha256").update(text).digest("hex"), size }]);
};

export interface Person {
  /** One word: whose text of a shared file it is. */
  name: string;
  /** The linked folder of this person's computer. */
  space: string;
  /** Folders whose files only this person touches. */
  dirs: string[];
  r: Stream;
  /** Nobody types at a computer that sleeps. */
  awake: () => boolean;
}

export class Written {
  /** The last text of each file that only one writer touches (null: deleted), and of each writer of the shared ones. */
  readonly own = new Map<string, string | null>();
  readonly shared = new Map<string, string>();
  private n = 0;

  constructor(
    private readonly finds: Finds,
    private readonly on: () => boolean,
  ) {}

  /** Writes, renames and deletes files, five times a second. */
  async person(p: Person): Promise<void> {
    const { r, space } = p;
    const { round } = this.finds;
    while (this.on()) {
      await sleep(200);
      if (!p.awake()) continue;
      const dir = pick(r, p.dirs);
      const path = `${dir}/r${round}-f${Math.floor(r() * 12)}.txt`;
      const file = join(space, path);
      const does = r();
      mkdirSync(join(space, dir), { recursive: true });
      if (does < 0.12 && existsSync(file)) {
        rmSync(file);
        this.own.set(path, null);
      } else if (does < 0.2 && existsSync(file)) {
        const to = `${dir}/r${round}-m${this.n++}.txt`;
        renameSync(file, join(space, to));
        this.own.set(to, this.own.get(path) ?? readFileSync(join(space, to), "utf8"));
        this.own.set(path, null);
      } else {
        const text = `${path} ${this.n++} ${"x".repeat(Math.floor(r() * 3000))}\n`;
        writeFileSync(file, text);
        this.own.set(path, text);
      }
      if (r() < 0.15) this.sharedBy(p.name, space, `shared/r${round}-s${Math.floor(r() * 5)}.txt`);
    }
  }

  private sharedBy(who: string, space: string, path: string): void {
    const text = `${who} ${path} ${this.n++}\n`;
    mkdirSync(join(space, "shared"), { recursive: true });
    writeFileSync(join(space, path), text);
    this.shared.set(`${who} ${path}`, text);
  }

  /** Renames whole folders, deletes one now and then, and deletes a shared file that others may be writing. */
  async folders(p: Person): Promise<void> {
    const { r, space } = p;
    const { round } = this.finds;
    let folder: string | null = null;
    while (this.on()) {
      await sleep(between(r, 1_500, 5_000));
      if (!p.awake()) continue;
      const does = r();
      const at = `${p.dirs[0] as string}/r${round}-folder${this.n++}`;
      if (folder === null) {
        for (let i = 0; i < 4; i++) {
          const path = `${at}/${i % 2 === 0 ? "" : "deep/"}r${round}-in${i}.txt`;
          mkdirSync(join(space, at, "deep"), { recursive: true });
          writeFileSync(join(space, path), `${path} at first\n`);
          this.own.set(path, `${path} at first\n`);
        }
        folder = at;
      } else {
        const inside = [...this.own].filter(([path, text]) => text !== null && path.startsWith(`${folder as string}/`));
        const deletes = does < 0.25;
        if (deletes) rmSync(join(space, folder), { recursive: true });
        else renameSync(join(space, folder), join(space, at));
        for (const [path, text] of inside) {
          this.own.set(path, null);
          if (!deletes) this.own.set(at + path.slice(folder.length), text);
        }
        folder = deletes ? null : at;
      }
      const both = `shared/r${round}-s${Math.floor(r() * 5)}.txt`;
      if (r() < 0.2 && existsSync(join(space, both))) {
        rmSync(join(space, both));
        this.shared.delete(`${p.name} ${both}`); // its own text went on purpose; everybody else's still counts
      }
    }
  }

  /** Another computer saves files, own ones and shared ones. */
  async elsewhere(other: Elsewhere, r: Stream): Promise<void> {
    const { round } = this.finds;
    while (this.on()) {
      await sleep(between(r, 800, 3_000));
      const dir = r() < 0.6 ? "phone" : "shared";
      const path = `${dir}/r${round}-${dir === "phone" ? `p${Math.floor(r() * 8)}` : `s${Math.floor(r() * 5)}`}.txt`;
      const text = `phone ${path} ${this.n++}\n`;
      const saved = await this.finds.attempt("a save", () => other.saves(path, text));
      if (saved && dir === "shared") this.shared.set(`phone ${path}`, text);
      else if (saved) this.own.set(path, text);
      else this.own.delete(path); // nobody was told that it is saved
    }
  }
}

export interface Sides {
  /** What the hub has. */
  hub: Map<string, Entry>;
  /** The first differences; empty when all sides are equal. */
  differs: string;
}

/** The parts of a repository that stay on their computer: its hooks, and what a computer keeps when another one's git won (state.md §10.3, §12). */
const GIT_STAYS = /(^|\/)\.git\/(hooks|lunafold-conflicts)\//;
const synced = (root: string): Map<string, string> => new Map([...localTree(root)].filter(([path]) => !GIT_STAYS.test(path)));

/**
 * The files of a side, with the branches that git there only packed. From 16 branches on a `git commit` moves them all into packed-refs by
 * itself, and the hub keeps their files (state.md §12.3). Such a branch counts as its file while packed-refs names the very commit that the hub has.
 */
async function withPacked(root: string, hub: Map<string, Entry>): Promise<Map<string, string>> {
  const files = synced(root);
  for (const path of [...files.keys()].filter((p) => p.endsWith("/.git/packed-refs"))) {
    for (const [, id, ref] of readFileSync(join(root, path), "utf8").matchAll(/^([0-9a-f]{40,64}) (refs\/.+)$/gm)) {
      const file = path.slice(0, -"packed-refs".length) + (ref as string);
      const text = `${id as string}\n`;
      if (!files.has(file) && hub.get(file)?.contentId === (await idOf(text))) files.set(file, sha256(text));
    }
  }
  return files;
}

/**
 * Waits until the hub has the names of `first`, and the two folders have the same files with the same bytes.
 */
export async function equalSides(phone: Phone, ns: string, first: { name: string; root: string }, second: { name: string; root: string }, maxMs: number): Promise<Sides> {
  let hub = new Map<string, Entry>();
  let differs = "";
  const names = (x: Iterable<string>) => [...x].sort().join("\n");
  for (const end = Date.now() + maxMs; ; await sleep(2_000)) {
    try {
      hub = await phone.tree(ns);
      const [l, m] = [await withPacked(first.root, hub), await withPacked(second.root, hub)];
      const few = (from: Iterable<string>, not: { has(k: string): boolean }) => {
        const all = [...from].filter((k) => !not.has(k));
        return all.length > 4 ? [...all.slice(0, 4), `and ${all.length - 4} more`] : all;
      };
      differs = sameTree(l, m) && names(hub.keys()) === names(l.keys()) ? "" : JSON.stringify({
        [`${first.name}NotHub`]: few(l.keys(), hub), [`hubNot${first.name}`]: few(hub.keys(), l), [`${second.name}NotHub`]: few(m.keys(), hub), [`hubNot${second.name}`]: few(hub.keys(), m),
        otherBytes: [...l].filter(([k, v]) => m.has(k) && m.get(k) !== v).map(([k]) => k).slice(0, 4),
      });
    } catch (e) {
      differs = String(e).slice(0, 200); // a file went away under the walk
    }
    if (differs === "" || Date.now() > end) return { hub, differs };
  }
}

/** Says where each text that somebody wrote is: at its path, in a copy, or in the file's history. */
export class Kept {
  readonly contents: Map<string, string>;
  private readonly anywhere: Set<string>;

  constructor(
    private readonly phone: Phone,
    private readonly ns: string,
    hub: Map<string, Entry>,
    private readonly finds: Finds,
  ) {
    this.contents = new Map([...hub].flatMap(([p, e]) => (typeof e.contentId === "string" ? [[p, e.contentId] as const] : [])));
    this.anywhere = new Set(this.contents.values());
  }

  private async inHistory(path: string, id: string): Promise<boolean> {
    for (let before = ""; ; ) {
      const r = await this.phone.web<{ versions: { entry: { contentId?: string } | null }[]; nextBeforeSeq?: number | null }>("GET", `/v1/ns/${this.ns}/history?path=${encodeURIComponent(path)}&limit=100${before}`, undefined, [404]);
      if (r.status === 404) return false;
      if (r.body.versions.some((v) => v.entry?.contentId === id)) return true;
      if (r.body.nextBeforeSeq == null) return false;
      before = `&beforeSeq=${r.body.nextBeforeSeq}`;
    }
  }

  /** `alone`: nobody else writes this file, so nothing may take the place of this text, and the history is not enough. */
  async one(path: string, text: string, who: string, alone = false): Promise<void> {
    const id = await idOf(text);
    if (this.contents.get(path) === id) return;
    if (this.anywhere.has(id)) this.finds.noted("in a copy", path);
    else {
      const old = await this.inHistory(path, id);
      if (old && !alone) this.finds.noted("in the history", path);
      else this.finds.find(`${path}: the last text of ${who} is ${old ? "only in the history" : "nowhere"} (${text.slice(0, 40).trim()})`);
    }
  }

  /** The texts of one round. */
  async all(w: Written, round: number): Promise<void> {
    for (const [path, text] of w.own) {
      if (!path.includes(`/r${round}-`)) continue;
      if (text !== null) await this.one(path, text, "its only writer", true);
      else if (this.contents.has(path)) this.finds.noted("a delete undone", path);
    }
    for (const [key, text] of w.shared) {
      const [who = "", path = ""] = key.split(" ");
      if (path.startsWith(`shared/r${round}-`)) await this.one(path, text, `the ${who}`);
    }
  }
}
