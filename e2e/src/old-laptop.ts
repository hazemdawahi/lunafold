// The work of somebody who has used a laptop for months: projects with uncommitted work, conversations from today back to
// last spring, Claude's setup and npm tools. It is written straight to the disk, as it was there before Lunafold came.
// And what must be the same on the next laptop, read back from a disk.
import { execFileSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { existsSync, lstatSync, mkdirSync, readdirSync, readFileSync, readlinkSync, realpathSync, utimesSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import type { Laptop } from "./instances.ts";
import { sha256 } from "./scenario.ts";

const DAY_MS = 24 * 60 * 60 * 1000;

/** What must be on no other machine. Put together here, so that nobody takes this file for a leak. */
export const SECRETS = {
  /** A value of a project's `.env`, whose name says that it is a secret (values.md §6.7). */
  env: "whale-orbit-7731-lantern-quartz",
  /** What an agent printed months ago: it has a maker's form. */
  printed: ["sk", "ant", "api03", "Zk3vQ8LmT1xWcB5nR7yHdJ2fGpS9uEaV4oKiNbMtXqCwDrYl"].join("-"),
  /** The key of an MCP server. */
  server: ["ghp", "R4kT9wLq2ZxV7mNc3BpY8sHd5JfGt1QaUeXo"].join("_"),
};

/** What stays on its computer, of the files that this world has, and what a daemon has not finished (state.md §10.2). */
const STAYS = /(^|\/)(\.lunafold-tmp-.*|\.env|node_modules|\.venv|\.DS_Store)(\/|$)|(^|\/)\.git\/hooks(\/|$)|(^|\/)\.git\/(.+\.lock|gc\.pid)$/;

export function put(root: string, path: string, data: string | Buffer, mode = 0o644): void {
  mkdirSync(dirname(join(root, path)), { recursive: true });
  writeFileSync(join(root, path), data, { mode });
}

/** Everything below `root` that goes to other computers: path → its bytes, whether it runs, where a link leads. */
export function work(root: string): Map<string, string> {
  const out = new Map<string, string>();
  const walk = (dir: string, below: string): void => {
    for (const name of readdirSync(dir)) {
      const [full, path] = [join(dir, name), `${below}${name}`];
      if (STAYS.test(path)) continue;
      try {
        const it = lstatSync(full);
        if (it.isSymbolicLink()) out.set(path, `link to ${readlinkSync(full)}`);
        else if (it.isDirectory()) walk(full, `${path}/`);
        else out.set(path, `${sha256(readFileSync(full))}${(it.mode & 0o100) === 0 ? "" : " runs"}`);
      } catch (err) {
        if ((err as NodeJS.ErrnoException).code !== "ENOENT") throw err; // renamed or deleted since the folder was read
      }
    }
  };
  if (existsSync(root)) walk(root, "");
  return out;
}

/**
 * Those of `files` that a computer takes whose folder is at another path. The link of a worktree names the folder of its
 * repository in full, and what git keeps about the worktree there names the worktree's, so both stay away (state.md 12.1),
 * and no view may wait for them.
 */
export function atAnotherPath(files: Map<string, string>): Map<string, string> {
  return new Map([...files].filter(([path]) => path !== `${WORKTREE}/.git` && !path.startsWith(`shop/.git/worktrees/${WORKTREE}/`)));
}

/** What is not the same on both sides, by path. */
export function differences(a: Map<string, string>, b: Map<string, string>): string[] {
  return [...new Set([...a.keys(), ...b.keys()])].filter((p) => a.get(p) !== b.get(p)).sort();
}

/** Which file each path is, and when it was written: a second write shows, also one of the same bytes. */
export function writes(root: string): Record<string, string> {
  const out: Record<string, string> = {};
  const walk = (dir: string, below: string): void => {
    for (const name of readdirSync(dir).sort()) {
      if (name.startsWith(".lunafold-tmp-")) continue; // the daemon's own, there for a moment
      const it = lstatSync(join(dir, name));
      if (it.isDirectory()) walk(join(dir, name), `${below}${name}/`);
      else out[`${below}${name}`] = `${it.ino} ${it.mtimeMs} ${it.mode} ${it.size}`;
    }
  };
  walk(root, "");
  return out;
}

// ---- Projects ----

export const PROJECTS = ["api", "lab", "notes", "shop", "site", "tools"];
/** A worktree of `shop`, beside it. */
export const WORKTREE = "shop-hotfix";
/** The files of a git repository, and the one of a worktree, are where git says so with the whole path. */
export const PROJECT_FOLDERS = [...PROJECTS, WORKTREE];

export function git(home: string, folder: string, ...args: string[]): string {
  return execFileSync("git", ["--no-optional-locks", "-c", "user.name=e2e", "-c", "user.email=e2e@example.com", "-c", "maintenance.auto=false", "-c", "gc.auto=0", "-C", folder, ...args], {
    env: { PATH: "/usr/bin:/bin", HOME: home, GIT_CONFIG_NOSYSTEM: "1" },
    encoding: "utf8",
    stdio: ["ignore", "pipe", "pipe"],
  });
}

/** What git says of each project's folder. */
export function gitSays(home: string, root: string): Record<string, Record<string, string>> {
  const asked = {
    status: ["status", "--porcelain"],
    branches: ["branch", "-vv", "--all"],
    stash: ["stash", "list"],
    remotes: ["remote", "-v"],
    log: ["log", "--all", "--format=%H %D %s"],
    worktrees: ["worktree", "list", "--porcelain"],
    fsck: ["fsck", "--connectivity-only"],
  };
  return Object.fromEntries(PROJECT_FOLDERS.map((p) => [p, Object.fromEntries(Object.entries(asked).map(([k, args]) => [k, git(home, join(root, p), ...args)]))]));
}

/** Six repositories, each with a remote and work that nobody committed. `shop` has the most, and a worktree beside it. */
export function makeProjects(home: string, root: string): void {
  for (const [i, name] of PROJECTS.entries()) {
    const dir = join(root, name);
    for (let f = 0; f < 12; f++) put(dir, `src/part-${f % 4}/file-${f}.ts`, `export const ${name}${f} = ${f};\n`.repeat(1 + f * 3));
    put(dir, ".gitignore", ".env\nnode_modules/\n");
    put(dir, "README.md", `# ${name}\n`);
    git(home, dir, "init", "--quiet", "--template=", "--initial-branch=main");
    git(home, dir, "remote", "add", "origin", `git@github.com:somebody/${name}.git`);
    git(home, dir, "add", ".");
    git(home, dir, "commit", "--quiet", "-m", `Start ${name}`);
    git(home, dir, "branch", `idea-${i}`);
    // One file changed, one staged, one new and one deleted.
    put(dir, "src/part-1/file-1.ts", `export const changed = "${name}";\n`);
    put(dir, "src/part-2/file-2.ts", `export const staged = "${name}";\n`);
    git(home, dir, "add", "src/part-2/file-2.ts");
    put(dir, "notes on this.md", `not committed in ${name}\n`);
    execFileSync("rm", [join(dir, "src/part-3/file-3.ts")]);
  }
  const shop = join(root, "shop");
  put(shop, "src/cart.ts", "export const total = () => 1;\n");
  git(home, shop, "add", "src/cart.ts");
  git(home, shop, "stash", "push", "--quiet", "-m", "half of the discount");
  put(shop, "src/part-0/file-0.ts", "export const after = 'the stash';\n");
  put(shop, "untracked.md", "only here\n");
  git(home, shop, "branch", "discount");
  git(home, shop, "worktree", "add", "--quiet", "-b", "hotfix", join(root, WORKTREE));
  put(join(root, WORKTREE), "src/fix.ts", "export const fixed = true;\n");
  put(shop, ".env", `STRIPE_SECRET=${SECRETS.env}\n`);
  put(shop, ".git/hooks/pre-commit", "#!/bin/sh\nexit 0\n", 0o755);
  put(shop, "node_modules/left-pad/index.js", "module.exports = 1;\n");
}

// ---- Conversations ----

export interface OldSession {
  id: string;
  project: string;
  title: string;
  days: number;
  at: number;
  /** It printed a key and a value of the `.env` file. */
  told: boolean;
  /** Its files below the session's folder: subagents and tool results. */
  more: string[];
}

export const AGES = [1, 2, 3, 5, 8, 13, 20, 28, 45, 90, 150, 200];

/** Claude's folder for conversations that were started in `cwd` (state.md §16). */
export function conversations(claudeDir: string, cwd: string): string {
  return join(claudeDir, "projects", realpathSync(cwd).normalize("NFC").replace(/[^A-Za-z0-9]/g, "-"));
}

/**
 * One conversation as Claude Code left it: `padding` more bytes in it, and `subagent` bytes of a subagent's own. `told`:
 * its agent printed a key and a value of the `.env` file. `cut`: the reply was cut in the middle.
 */
export function writeSession(claudeDir: string, root: string, o: { project: string; days: number; title: string; told?: boolean; cut?: boolean; padding?: number; subagent?: number }): OldSession {
  const [id, cwd] = [randomUUID(), realpathSync(join(root, o.project))];
  const at = Date.now() - o.days * DAY_MS - 60 * 60 * 1000;
  const dir = conversations(claudeDir, cwd);
  let parent: string | null = null;
  let n = 0;
  const lines: string[] = [];
  const record = (type: string, message: unknown, more: Record<string, unknown> = {}): void => {
    const uuid = randomUUID();
    lines.push(JSON.stringify({ parentUuid: parent, isSidechain: false, userType: "external", cwd, sessionId: id, version: "2.1.347", type, uuid, timestamp: new Date(at - 60_000 + n++ * 1000).toISOString(), message, ...more }));
    parent = uuid;
  };
  const reply = (content: unknown[], stop: string | null): void => record("assistant", { id: `msg_${randomUUID().replaceAll("-", "")}`, type: "message", role: "assistant", model: "fake", content, stop_reason: stop });
  record("user", { role: "user", content: `${o.title}, please` }, { permissionMode: "default" });
  if (o.told === true) reply([{ type: "text", text: `The file says STRIPE_SECRET=${SECRETS.env} and ANTHROPIC_API_KEY=${SECRETS.printed}` }], "end_turn");
  if (o.padding !== undefined) {
    // Text that packs badly, in lines of a size that Claude Code writes too.
    for (let left = o.padding; left > 0; left -= 32_000) reply([{ type: "text", text: words(Math.min(left, 32_000)) }], "end_turn");
  }
  if (o.told === true) record("user", { role: "user", content: "go on" }, { permissionMode: "default" });
  reply([{ type: "text", text: `Done: ${o.title}` }], o.cut === true ? null : "end_turn");
  lines.push(JSON.stringify({ type: "ai-title", sessionId: id, aiTitle: o.title }));
  const more: string[] = [];
  const beside = (path: string, text: string): void => {
    put(join(dir, id), path, text, 0o600);
    utimesSync(join(dir, id, path), at / 1000, at / 1000);
    more.push(path);
  };
  if (o.subagent !== undefined) {
    beside("subagents/agent-a1b2c3d4.jsonl", `${JSON.stringify({ type: "user", isSidechain: true, sessionId: id, cwd, uuid: randomUUID(), message: { role: "user", content: words(o.subagent) } })}\n`);
    beside("tool-results/toolu_01.txt", `the whole output of ${o.title}\n`);
  }
  put(dir, `${id}.jsonl`, `${lines.join("\n")}\n`, 0o600);
  utimesSync(join(dir, `${id}.jsonl`), at / 1000, at / 1000);
  return { id, project: o.project, title: o.title, days: o.days, at, told: o.told === true, more };
}

const LETTERS = "abcdefghijklmnopqrstuvwxyz";
/** Words that nobody chose. None looks like a key: they are short, and small letters only. */
function words(bytes: number): string {
  let out = "";
  while (out.length < bytes) {
    for (let i = 2 + Math.floor(Math.random() * 8); i > 0; i--) out += LETTERS[Math.floor(Math.random() * 26)];
    out += " ";
  }
  return out.slice(0, bytes);
}

/** Twelve conversations from yesterday back to more than half a year ago, in all projects. */
export function makeSessions(claudeDir: string, root: string): OldSession[] {
  return AGES.map((days, i) =>
    writeSession(claudeDir, root, {
      // Yesterday's is in the shop, and the one after it is in another project.
      project: i === 0 ? "shop" : (PROJECTS[i % PROJECTS.length] as string),
      days,
      title: `Work of ${days} days ago`,
      told: days === 20 || days === 200,
      cut: days === 3,
      ...(days % 2 === 0 ? { subagent: 4_000 } : {}),
    }));
}

/** Where the transcript of a session is on this disk, or null. */
export function transcriptAt(claudeDir: string, root: string, s: Pick<OldSession, "id" | "project">): string | null {
  if (!existsSync(join(root, s.project))) return null;
  const p = join(conversations(claudeDir, join(root, s.project)), `${s.id}.jsonl`);
  return existsSync(p) ? p : null;
}

// ---- Claude's setup ----

/** Claude keeps conversations for this many days here (`cleanupPeriodDays`); without the setting it is 30. */
export const KEPT_DAYS = 120;

/** Rules, skills, a hook with its script, and two MCP servers, one of them with a key. */
export function makeSetup(laptop: Laptop): void {
  const { home, claudeConfigDir: dir } = laptop;
  put(dir, "CLAUDE.md", "Be brief.\nRun the tests before you say that it works.\n");
  put(dir, "skills/pdf/SKILL.md", "---\nname: pdf\n---\nReads a PDF.\n");
  put(dir, "skills/pdf/scripts/read.py", "print('pdf')\n", 0o755);
  put(dir, "skills/release/SKILL.md", "---\nname: release\n---\nMakes a release.\n");
  put(dir, "commands/tidy.md", "Tidy up.\n");
  put(dir, "hooks/done.sh", "#!/bin/sh\nexit 0\n", 0o755);
  put(dir, "settings.json", `${JSON.stringify({ model: "opus", cleanupPeriodDays: KEPT_DAYS, permissions: { allow: ["Bash(npm test)"] }, hooks: { Stop: [{ hooks: [{ type: "command", command: `${join(dir, "hooks/done.sh")}` }] }] } }, null, 2)}\n`);
  const file = join(home, ".claude.json");
  const own = existsSync(file) ? (JSON.parse(readFileSync(file, "utf8")) as Record<string, unknown>) : {};
  own.mcpServers = {
    docs: { command: "npx", args: ["-y", "docs-server"] },
    issues: { command: "npx", args: ["-y", "issues-server"], env: { ISSUES_TOKEN: SECRETS.server, ISSUES_LANG: "en" } },
  };
  writeFileSync(file, `${JSON.stringify(own, null, 2)}\n`, { mode: 0o600 });
}

/** The files of the setup that go as they are. */
export const SETUP_FILES = ["CLAUDE.md", "skills/pdf/SKILL.md", "skills/pdf/scripts/read.py", "skills/release/SKILL.md", "commands/tidy.md", "hooks/done.sh"];
/** The stored entries of all of it, below `config/`. */
export const SETUP_ENTRIES = [...SETUP_FILES, "settings.json", "claude.json"];

type Json = Record<string, unknown>;
const json = (path: string): Json => (existsSync(path) ? (JSON.parse(readFileSync(path, "utf8")) as Json) : {});

/** What of the setup counts on this disk, with the home folder as `~`. */
export function setupOf(laptop: Laptop): Json {
  const { home, claudeConfigDir: dir } = laptop;
  const settings = json(join(dir, "settings.json")) as { model?: string; cleanupPeriodDays?: number; permissions?: { allow?: string[] }; hooks?: { Stop?: unknown[] } };
  const own = (settings.hooks?.Stop ?? []).filter((g) => JSON.stringify(g).includes("done.sh")); // Lunafold has hooks of its own there
  return JSON.parse(JSON.stringify({
    files: Object.fromEntries(SETUP_FILES.map((p) => [p, existsSync(join(dir, p)) ? readFileSync(join(dir, p), "utf8") : null])),
    runs: existsSync(join(dir, "hooks/done.sh")) && (lstatSync(join(dir, "hooks/done.sh")).mode & 0o100) !== 0,
    model: settings.model ?? null,
    keeps: settings.cleanupPeriodDays ?? null,
    allow: settings.permissions?.allow ?? null,
    hook: own,
    servers: json(join(home, ".claude.json")).mcpServers ?? null,
  }).replaceAll(home, "~")) as Json;
}
