// The environment files of an owner's projects (contracts/values.md §10), as he has them after months of work, and what a
// test asks of another computer that gets them. Every value and every name in them is marked, so that a search through a
// whole run finds one that stands where none may.
import { existsSync, lstatSync, readdirSync, readFileSync, statSync } from "node:fs";
import { join } from "node:path";
import type { MachineList, Signed, ValuesScope } from "../../contracts/ts/src/index.ts";
import type { ValuesComputer, ValuesView } from "../../contracts/ts/src/values.ts";
import { holding, steady } from "./holding.ts";
import type { Laptop } from "./instances.ts";
import type { NewComputer, JoinRun } from "./new-computer.ts";
import { git, put } from "./old-laptop.ts";
import type { Stack } from "./stack.ts";
import { waitFor } from "./wait.ts";

/** Stands in each marked value, and in each marked name. Neither is a word of anything else. */
export const VALUE_MARK = "q7Zk4vCanary";
export const NAME_MARK = "LFCANARY";

const value = (project: string, n: number): string => `${VALUE_MARK}${n}${Buffer.from(`${project}-${n}`).toString("hex")}`;
const name = (project: string, n: number, what = "TOKEN"): string => `${NAME_MARK}_${project.toUpperCase()}_${n}_${what}`;

/** path below the linked folder → text. Six projects have values: in the root, in packages, for one stage, in each form that dotenv files have. */
export function environmentFiles(): Record<string, string> {
  const [v, n] = [value, name];
  return {
    "shop/.env": `# shop\n${n("shop", 1)}=${v("shop", 1)}\nexport ${n("shop", 2)}='${v("shop", 2)} two words'\n${n("shop", 3, "PRIVATE_KEY")}="-----BEGIN KEY-----\n${v("shop", 3)}\n-----END KEY-----"\n${n("shop", 4)}=\nPORT=3000\n`,
    "blog/.env": `${n("blog", 1)}=${v("blog", 1)}\n`,
    "blog/.env.local": `${n("blog", 2, "DATABASE_URL")}=postgres://blog:${v("blog", 2)}@127.0.0.1:5432/blog\n`,
    "api/packages/server/.env": `${n("api", 1)}=${v("api", 1)} # the key of the test account\n`,
    "api/packages/worker/.dev.vars": `${n("api", 2)}="${v("api", 2)}"\n`,
    // Written on a PC, and without an end of its last line.
    "web/.env.production": `${n("web", 1)}=${v("web", 1)}\r\n${n("web", 2)}=${v("web", 2)}`,
    "lab/.env": `${n("lab", 1)}=${v("lab", 1)}\n${n("lab", 2, "SECRET")}=${v("lab", 2)}${"0123456789abcdef".repeat(512)}\n`,
    "notes/.env": `# Schlüssel für die Größe 🐳\n${n("notes", 1)}=${v("notes", 1)}\n`,
  };
}
export const VALUE_PROJECTS = 6;

/** The projects with their files, all committed but the environment files, and one project that has none. */
export function makeValueProjects(c: Laptop, files = environmentFiles()): void {
  for (const project of new Set([...Object.keys(files).map((p) => p.split("/")[0] as string), "plain"])) {
    const dir = join(c.spacePath, project);
    if (existsSync(dir)) continue;
    put(dir, "README.md", `# ${project}\n`);
    put(dir, ".gitignore", ".env\n.env.*\n.dev.vars\n");
    for (const path of Object.keys(files).filter((p) => p.startsWith(`${project}/`))) put(c.spacePath, join(path, "..", "main.ts"), `export const at = "${path}";\n`);
    git(c.home, dir, "init", "--quiet", "--template=", "--initial-branch=main");
    git(c.home, dir, "add", ".");
    git(c.home, dir, "commit", "--quiet", "-m", `Start ${project}`);
  }
  for (const [path, text] of Object.entries(files)) put(c.spacePath, path, text, 0o600);
}

/** The text of a file, or null; also while a program changes it. */
export const textOf = (path: string): string | null => steady(() => (existsSync(path) ? readFileSync(path, "utf8") : null));

/** Without the name of the computer that sent the names below such a line: any that has them can. */
const fromAny = (text: string | null | undefined) => text?.replaceAll(/^# From .+ \(Lunafold\)/gm, "# From one (Lunafold)");

/** Those of `files` that are not on this computer with the same text. */
export const missing = (c: Laptop, files: Record<string, string>): string[] =>
  Object.keys(files).filter((p) => fromAny(textOf(join(c.spacePath, p))) !== fromAny(files[p]));

/** The projects of which this computer has every one of `files`. */
export function complete(c: Laptop, files: Record<string, string>): number {
  const not = new Set(missing(c, files).map((p) => p.split("/")[0]));
  return new Set(Object.keys(files).map((p) => p.split("/")[0]).filter((p) => !not.has(p))).size;
}

/** All of `files` are here, whole, for nobody else to read; and git has nothing to say in any project. */
function wrongHere(c: Laptop, files: Record<string, string>): string[] {
  const wrong = missing(c, files).map((p) => `${p} is not as on the other computer`);
  for (const p of Object.keys(files)) {
    const at = join(c.spacePath, p);
    if (existsSync(at) && (statSync(at).mode & 0o777) !== 0o600) wrong.push(`${p} has the mode ${(statSync(at).mode & 0o777).toString(8)}`);
  }
  for (const project of new Set(Object.keys(files).map((p) => p.split("/")[0] as string))) {
    if (!existsSync(join(c.spacePath, project, ".git", "HEAD"))) {
      wrong.push(`${project} has no .git yet`);
      continue;
    }
    const said = git(c.home, join(c.spacePath, project), "status", "--porcelain");
    if (said !== "") wrong.push(`git status in ${project}: ${said}`);
  }
  return [...wrong, ...halfFiles(c)];
}

/** Waits until nothing is wrong there: a project's values can come before the last of its other files, such as its `.git`. */
export async function allRight(c: Laptop, files: Record<string, string>, timeoutMs = 120_000): Promise<void> {
  await waitFor(`${c.o.deviceName} has each project with its values`, (seen) => {
    const wrong = wrongHere(c, files);
    seen.value = wrong;
    return wrong.length === 0 ? true : undefined;
  }, { timeoutMs, intervalMs: 500 });
}

/** What a write that was cut has left. */
export function halfFiles(c: Laptop): string[] {
  return steady(() => readdirSync(c.spacePath, { recursive: true }).map(String)).filter((p) => /\.lunafold-tmp-/.test(p)).map((p) => `half a file: ${p}`);
}

/** Which file each one is, and when it was written: a second write shows, also one of the same bytes. */
export function written(c: Laptop, files: Record<string, string>): Record<string, string> {
  return Object.fromEntries(Object.keys(files).filter((p) => existsSync(join(c.spacePath, p))).map((p) => {
    const it = lstatSync(join(c.spacePath, p));
    return [p, `${it.ino} ${it.mtimeMs} ${it.mode} ${it.size}`];
  }));
}

/** What `lunafold back` says of the values: "4 of 6 projects have their values". Null while it says nothing of the kind. */
export function countIn(text: string): { here: number; of: number } | null {
  const m = /(\d+) of (\d+) projects? (?:have their|has its) values/.exec(text);
  return m === null ? null : { here: Number(m[1]), of: Number(m[2]) };
}

/** The page's list. It only reads, so a connection that a busy hub closed just then is asked once more. */
const view = (s: Stack): Promise<ValuesView> =>
  s.phone.values().catch((e: unknown) => {
    if (e instanceof TypeError) return s.phone.values();
    throw e;
  });

/** What the page knows of the values on that computer. */
export async function computerView(s: Stack, deviceId: string | null): Promise<ValuesComputer | undefined> {
  return (await view(s)).computers?.find((c) => c.deviceId === deviceId);
}

/** Which projects' values a machine gets, as the newest signed list says it (values.md §12.4). */
export async function valuesInList(s: Stack, deviceId: string | null): Promise<ValuesScope | undefined> {
  const { lists } = (await s.phone.web<{ lists: Signed[] }>("GET", "/v1/trust")).body;
  return (JSON.parse(lists.at(-1)!.text) as MachineList).machines.find((m) => m.id === deviceId)?.values;
}

/** The hub has the names of all of `files`. */
export function namesAtHub(s: Stack, files: Record<string, string>, timeoutMs = 90_000): Promise<true> {
  return waitFor("the hub knows every environment file by its names", async (seen) => {
    const known = new Set((await view(s)).files.filter((f) => f.names.length > 0).map((f) => `${f.root}/${f.name}`));
    const not = Object.keys(files).filter((p) => !known.has(p));
    seen.value = not;
    return not.length === 0 ? true : undefined;
  }, { timeoutMs, intervalMs: 500 });
}

/** The hub has a copy of each of `files` for the recovery code; of those in `edited`, one that is no older than `since`. */
export function forTheCode(s: Stack, files: string[], since = 0, edited: string[] = files): Promise<true> {
  return waitFor("a copy of every environment file for the recovery code", async (seen) => {
    const known = (await view(s)).files;
    const not = files.filter((p) => !known.some((f) => `${f.root}/${f.name}` === p && f.copies.some((c) => c.to === "recovery" && c.sealKey !== null && (!edited.includes(p) || c.at >= since))));
    seen.value = not;
    return not.length === 0 ? true : undefined;
  }, { timeoutMs: 120_000 });
}

/** All of `files` are on this computer. */
export function arrive(c: Laptop, files: Record<string, string>, timeoutMs = 120_000): Promise<true> {
  return waitFor(`the values on ${c.o.deviceName}`, (seen) => {
    const not = missing(c, files);
    seen.value = not;
    return not.length === 0 ? true : undefined;
  }, { timeoutMs });
}

/** `npx lunafold join` on that computer, with the yes of the first one, or the recovery code while that is off (contracts/trust.md §15, §16). */
export async function joinPlain(s: Stack, c: NewComputer, old: Laptop = s.laptop!): Promise<{ run: JoinRun }> {
  const run = c.join();
  await run.letIn(old, s.list);
  return { run };
}

/**
 * Where in the whole run a marked value or a marked name stands: the hub's storage and every log hold no value, and no
 * log, event or page a name. The hub knows the names (values.md §1), so they are not looked for in its storage.
 * `more` is what else was seen, by what it is. `mayHold` names a file that has them by right, such as the conversation on the
 * computer where an agent read them.
 */
export function leaks(s: Stack, computers: Laptop[], more: Record<string, string> = {}, mayHold: (path: string) => boolean = () => false): string[] {
  const hub = join(s.runDir, "router");
  const found = [join(hub, "state"), join(hub, "wrangler-logs"), s.logsDir].flatMap((d) => holding(d, [VALUE_MARK]));
  // The log of a join is what stood on its screen, and a terminal may name a value that differs (§10.5).
  found.push(...[join(hub, "wrangler-logs"), s.logsDir].flatMap((d) => holding(d, [NAME_MARK])).filter((p) => !/\/join-\d+\.log$/.test(p)));
  for (const c of computers) {
    // Its own state, its tools, the agent's folder and its temp files: a value stands in an environment file alone.
    for (const d of [join(c.home, ".lunafold"), c.claudeConfigDir, c.tmpDir, c.secretsDir]) if (existsSync(d)) found.push(...holding(d, [VALUE_MARK]));
    found.push(...holding(c.spacePath, [VALUE_MARK]).filter((p) => !/\/\.(env|env\..+|dev\.vars)$/.test(p)));
  }
  for (const [what, text] of Object.entries(more)) for (const mark of [VALUE_MARK, NAME_MARK]) if (text.includes(mark)) found.push(`${what} has ${mark}`);
  return found.filter((p) => !mayHold(p));
}
