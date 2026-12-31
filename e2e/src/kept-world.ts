// Projects that a person keeps on one computer (keep-here.md), for test/keep-here.test.ts and chaos/keep-here.test.ts: a
// project with a word of its own in each kind of thing that Lunafold syncs, the two clicks, and what each folder holds.
import { execFileSync } from "node:child_process";
import { existsSync, lstatSync, mkdirSync, readdirSync, readFileSync, readlinkSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import type { JobsResponse, KeepAnswer, KeptFolder, ProjectsResponse, Signed } from "../../contracts/ts/src/index.ts";
import type { Laptop } from "./instances.ts";
import { sha256 } from "./markers.ts";
import { brings } from "./server-holds.ts";
import type { Stack } from "./stack.ts";
import { waitFor } from "./wait.ts";

export const SYNC_MS = 120_000;
/** The marks of a kept folder (keep-here.md §3): the only change that a click may make in it. The one beside no `.git` is a folder, which git leaves out. */
export const MARKS = [".git/lunafold-keep-here", ".lunafold-keep-here"] as const;

export function put(root: string, path: string, text: string): void {
  mkdirSync(dirname(join(root, path)), { recursive: true });
  writeFileSync(join(root, path), text);
}

/** `git` in that folder, with nothing of the person who runs the tests. */
export const git = (l: Laptop, dir: string, ...args: string[]): string =>
  execFileSync("git", args, {
    cwd: dir,
    encoding: "utf8",
    env: { PATH: process.env.PATH ?? "/usr/bin:/bin", HOME: l.home, GIT_CONFIG_NOSYSTEM: "1", GIT_AUTHOR_NAME: "Ada", GIT_AUTHOR_EMAIL: "ada@example.com", GIT_COMMITTER_NAME: "Ada", GIT_COMMITTER_EMAIL: "ada@example.com" },
  });

/** The things of a project that `makeProject` marks, each as `<word>_<kind>`. */
export const KINDS = ["folder", "text", "name", "branch", "commit"] as const;

/** A git repository `<word>_folder` with a commit; its folder below the linked one. */
export function makeProject(l: Laptop, word: string): string {
  const path = makeRepository(l, word);
  makeValues(l, word);
  return path;
}
function makeRepository(l: Laptop, word: string): string {
  const path = `${word}_folder`;
  const dir = join(l.spacePath, path);
  put(dir, "README.md", `# ${word}_text\n`);
  put(dir, `src/${word}_name.ts`, "export const n = 1;\n");
  put(dir, ".gitignore", ".env\n");
  git(l, dir, "init", "-q", "-b", `${word}_branch`);
  git(l, dir, "add", ".");
  git(l, dir, "commit", "-q", "-m", `${word}_commit`);
  return path;
}
const makeValues = (l: Laptop, word: string): void => put(l.spacePath, `${word}_folder/.env`, `${word.toUpperCase()}_KEY=${word}_env\n`);

/** What a folder holds: path → the hash of its bytes, without the marks and what a program has not finished. */
export function tree(dir: string): Record<string, string> {
  const out: Record<string, string> = {};
  const walk = (below: string): void => {
    for (const name of readdirSync(join(dir, below)).sort()) {
      const path = join(below, name);
      if (MARKS.some((m) => m === path) || name.startsWith(".lunafold-tmp-")) continue;
      const it = lstatSync(join(dir, path), { throwIfNoEntry: false });
      if (it === undefined) continue;
      if (it.isDirectory()) walk(path);
      else out[path] = it.isSymbolicLink() ? `link to ${readlinkSync(join(dir, path))}` : sha256(readFileSync(join(dir, path)));
    }
  };
  if (existsSync(dir)) walk("");
  return out;
}
/** The same without what never leaves a computer by the file sync. */
export const synced = (dir: string): Record<string, string> => Object.fromEntries(Object.entries(tree(dir)).filter(([p]) => !/(^|\/)\.env$|^\.git\/hooks\//.test(p)));

/** A line of the computer's own list (config.md §3). */
export interface LocalProject {
  path: string;
  place: "all" | "coming" | "here" | "elsewhere";
  stopping?: boolean;
  reason?: string;
  deviceName?: string;
  hubCopy?: boolean;
}

/** The folder in which the devices say that they are level (`Keeping.level`). */
const LEVEL = "level";

export class Keeping {
  constructor(private readonly stack: () => Stack) {}

  /** The server gets the folder of `level`: like every folder, by a first command there (server-projects.md). */
  async serverLevels(l: Laptop): Promise<void> {
    put(l.spacePath, `${LEVEL}/README.md`, "the devices are level\n");
    await this.brought(l, LEVEL);
  }

  /** `brings`, and the hub knows that the command is over and that its results are home: until then no click takes the folder out (keep-here.md §5). */
  async brought(l: Laptop, path: string): Promise<void> {
    await brings(l, path);
    await waitFor(`the hub hears of the end of the command in ${path}`, async (seen) => {
      const { jobs } = (await this.stack().phone.web<JobsResponse>("GET", "/v1/jobs")).body;
      const here = jobs.filter((j) => j.cwd === path);
      seen.value = here;
      return here.length > 0 && here.every((j) => j.endedAt !== null && j.endSeq !== undefined) ? true : undefined;
    }, { timeoutMs: SYNC_MS });
  }

  /**
   * `makeProject`, with more files, and the server has it too. It has files of the projects that are kept already, so it can be a copy of
   * one, and that first command waits until nobody writes in it (keep-here.md §3). Its `.env` comes last: the command would wait for a yes.
   */
  async makeShared(l: Laptop, word: string, more: Record<string, string>): Promise<string> {
    const path = makeRepository(l, word);
    for (const [name, text] of Object.entries(more)) put(l.spacePath, `${path}/${name}`, text);
    await this.brought(l, path);
    makeValues(l, word);
    return path;
  }

  async line(l: Laptop, path: string): Promise<LocalProject | undefined> {
    return (await l.control.call<{ projects: LocalProject[] }>("GET", "/v1/projects")).projects.find((p) => p.path === path);
  }

  /** Waits until the computer says so of the project, with nothing of a click left to do. */
  placed(l: Laptop, path: string, place: LocalProject["place"]): Promise<LocalProject> {
    return waitFor(`${l.o.deviceName} says ${place} of ${path}`, async (seen) => {
      const p = await this.line(l, path).catch((err: unknown) => void (seen.value = String(err)));
      if (p !== undefined) seen.value = p;
      return p?.place === place && p.stopping !== true ? p : undefined;
    }, { timeoutMs: SYNC_MS });
  }

  /** "Keep on this computer only": what the person reads. It is at its end with `kept`. */
  async click(l: Laptop, path: string): Promise<KeepAnswer> {
    const a = await l.control.call<KeepAnswer>("POST", "/v1/projects/keep", { spaceId: this.stack().spaceNs, path }, 60_000);
    if (a.state === "refused") throw new Error(`${path} was not kept: ${JSON.stringify(a)}`);
    return a;
  }

  /** The same, and then to its end. */
  async keep(l: Laptop, path: string): Promise<KeepAnswer> {
    const a = await this.click(l, path);
    await this.placed(l, path, "here");
    return a;
  }

  /** The same click from a page: with a list of machines the hub does not ask the computer (auth.md §13.2), and nothing is closed. */
  async refusedToPage(l: Laptop, path: string): Promise<void> {
    const { phone } = this.stack();
    const { projects } = (await phone.web<ProjectsResponse>("GET", "/v1/projects")).body;
    const id = projects.find((p) => p.root === path)!.projectId;
    const no = await phone.web<{ error: { details?: object } }>("POST", `/v1/projects/${id}/keep`, { deviceId: l.o.boot.laptop.device.deviceId }, [403]);
    if (JSON.stringify(no.body.error.details) !== '{"reason":"list"}') throw new Error(`a page was refused for something else: ${JSON.stringify(no.body)}`);
  }

  /** "Sync again" on that computer, by its person with his yes. */
  syncAgain(l: Laptop, path: string): Promise<unknown> {
    return l.yesTo(/It goes to your hub and to all your machines/, "projects", "--sync-again", join(l.spacePath, path));
  }

  /** His yes to "Sync again" there. The program made the text, and takes it once. */
  async yesToSync(l: Laptop, path: string): Promise<Signed> {
    const { text } = await l.control.call<{ text: string }>("POST", "/v1/here", { kind: "sync-again", spaceId: this.stack().spaceNs, path });
    return this.stack().list!.saysYes(l.stateDir, "here", text);
  }

  /** What the command sends after that yes: the moment at which a test cuts it. */
  clickSyncAgain(l: Laptop, path: string, yes: Signed): Promise<unknown> {
    return l.control.call("POST", "/v1/projects/sync-again", { spaceId: this.stack().spaceNs, path, yes }, 60_000);
  }

  /** The folders that the hub has closed. */
  async closed(): Promise<KeptFolder[]> {
    return (await this.stack().phone.web<ProjectsResponse>("GET", "/v1/projects")).body.kept ?? [];
  }

  /** What the hub has at or below `path`: path → its version and what it holds. */
  async hub(path: string): Promise<Record<string, string>> {
    const all = await this.stack().phone.tree(this.stack().spaceNs);
    return Object.fromEntries([...all].filter(([p]) => p === path || p.startsWith(`${path}/`)).map(([p, e]) => [p.slice(path.length + 1), `${e.version} ${e.contentId}`]));
  }

  /** The same as hashes, from the bytes that it gives out. */
  async hubBytes(path: string): Promise<Record<string, string>> {
    const { phone, spaceNs } = this.stack();
    const out: Record<string, string> = {};
    for (const p of Object.keys(await this.hub(path)).sort()) out[p] = sha256(await phone.download(spaceNs, `${path}/${p}`));
    return out;
  }

  /** Waits until these folders hold the same, and answers it. */
  same(dirs: string[], ok: (files: Record<string, string>) => boolean = () => true): Promise<Record<string, string>> {
    return waitFor(`${dirs.join(" and ")} hold the same`, (seen) => {
      const [first, ...others] = dirs.map(synced) as [Record<string, string>, ...Record<string, string>[]];
      const text = JSON.stringify(first);
      seen.value = others.flatMap((o) => [...new Set([...Object.keys(first), ...Object.keys(o)])].filter((p) => o[p] !== first[p]));
      return others.every((o) => JSON.stringify(o) === text) && Object.keys(first).length > 0 && ok(first) ? first : undefined;
    }, { timeoutMs: SYNC_MS });
  }

  private n = 0;
  /**
   * Each of these linked folders gets a file in a folder of its own, and all have all of them: what a device sent before its
   * file has arrived, and what the hub had before them as well. A server needs `serverLevels` once.
   */
  async level(roots: string[]): Promise<void> {
    const names = roots.map((_, i) => `${LEVEL}/${++this.n}-${i}.txt`);
    roots.forEach((root, i) => put(root, names[i]!, names[i]!));
    await waitFor("every device has what the others wrote", (seen) => {
      const missing = roots.flatMap((root) => names.filter((name) => !existsSync(join(root, name))).map((name) => join(root, name)));
      seen.value = missing;
      return missing.length === 0 ? true : undefined;
    }, { timeoutMs: SYNC_MS });
  }
}
