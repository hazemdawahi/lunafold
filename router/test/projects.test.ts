// state.md §17 with §4.1 ("Folders that moved"): the projects of a linked folder, their ids and the project of each
// session, as the real object works them out from commits, `.git` files and registrations; the list, its routes, pushes,
// limits and cost; and the rules alone on random folders.
import { evictDurableObject, runDurableObjectAlarm, runInDurableObject } from "cloudflare:test";
import { env, exports } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it, vi } from "vitest";
import { DEFAULTS, type Entry, type Project } from "../../contracts/ts/src/index.ts";
import { contentIdOf, crc32, crc32Hex, FilesError, foldPath } from "../../contracts/ts/src/files-service.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { ProjectList, type Home } from "../src/control/files/projects.ts";
import { joinPath, nameOf, parentOf } from "../src/control/files/tree.ts";
import { DAY_MS, HOUR_MS, setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { blobStore, setBlobStoreForTests } from "../src/lib/store.ts";
import { bootstrap, call, device, fails, key, ok, runOn, sleep, stepUp, viewer, webLogin, type Deployment, type Json, type Peer, type Web, type Who } from "./helpers/client.ts";
import { Computer, type Op } from "./helpers/computer.ts";

const clock = { t: Date.now() };
const enc = new TextEncoder();
let dep: Deployment;
let web: Web;
let laptop: Who;
let peer: Peer;
let k = 0;
let sessions = 0;

const stub = () => env.CONTROL.getByName("control");
const withApp = <T>(fn: (app: App) => T | Promise<T>): Promise<T> => runInDurableObject(stub(), async (c: Control) => fn((c as unknown as { app: App }).app));

async function until(cond: () => Promise<boolean>, what: string): Promise<void> {
  for (let i = 0; i < 400; i++) {
    if (await cond()) return;
    await sleep(5);
  }
  throw new Error(`timed out: ${what}`);
}

const blobs = new Map<string, Json>();
async function change({ op, path, text, ...moved }: Op): Promise<Json> {
  const base = { any: true };
  if (op === "delete") return { op, path, base };
  if (op === "mkdir") return { op, path, base, mtimeMs: clock.t, ...moved };
  if (!blobs.has(text!)) {
    const bytes = enc.encode(text!);
    const sha256 = await sha256Hex(bytes);
    await (await call("PUT", `/v1/blobs/${sha256}`, laptop, bytes)).text();
    const chunks = [{ sha256, size: bytes.byteLength }];
    blobs.set(text!, { kind: "file", size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), contentId: await contentIdOf(chunks) });
  }
  return { op, path, base, mtimeMs: clock.t, ...blobs.get(text!) };
}

/** A linked folder of its own, the computer that syncs it, the sessions in it, and what the owner sees. */
class Linked {
  readonly c = new Computer();
  readonly started: { sessionId: string; cwd: string }[] = [];
  private readonly labels = new Map<string, string>();

  constructor(readonly ns: string) {}

  static async open(caseInsensitive = true): Promise<Linked> {
    return new Linked((await ok(call("POST", "/v1/spaces", { cookie: web.cookie }, { name: `dev ${++k}`, caseInsensitive }), 201)).spaceId);
  }

  /** Unless it says otherwise, a `movedFrom` is from a computer that heard of everything. */
  async commit(ops: Op[], status = 200): Promise<void> {
    clock.t += 1000;
    const known = await withApp((app) => {
      const seenSeq = app.files.nsRow(this.ns)!.head_seq;
      return ops.map(({ movedFrom }) => (movedFrom === undefined ? {} : { movedFromVersion: app.files.tree.get(this.ns, movedFrom)?.version ?? 1, seenSeq }));
    });
    const changes = await Promise.all(ops.map((op, i) => change({ ...known[i], ...op })));
    await ok(call("POST", `/v1/ns/${this.ns}/commit`, laptop, { idempotencyKey: key(++k), changes, options: { autoParents: true } }), status);
  }

  async sync(deletes: "first" | "last" = "first"): Promise<void> {
    for (const ops of this.c.sync(undefined, deletes)) await this.commit(ops);
    await this.read();
  }

  /** Until no `.git` file is left to read. */
  read(): Promise<void> {
    return until(() => withApp((app) => app.projects.toRead(this.ns, clock.t).length === 0), "the .git files");
  }

  async register(sessionId: string, cwd: string, startCwd?: string, answer = "ack"): Promise<void> {
    clock.t += 1000;
    const session = { sessionId, agent: "claude", spaceId: this.ns, cwd, title: null, kind: "tui", stateSync: "metadata", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null, startCwd };
    expect((await peer.request({ type: "session.register", session })).type).toBe(answer);
  }

  async claude(cwd: string, startCwd?: string): Promise<string> {
    const sessionId = `session-${++sessions}`;
    await this.register(sessionId, cwd, startCwd);
    this.started.push({ sessionId, cwd });
    return sessionId;
  }

  async list(): Promise<Json[]> {
    clock.t += 1000;
    return (await ok(call("GET", `/v1/projects?spaceId=${this.ns}`, laptop))).projects;
  }

  /**
   * The list in one line: `<folder>[ <kind>][ of <repository>][ in <project around it>][ = <folder its id came from>]
   * [ gone]`, where a second id that began in a folder has a `'`; then each session with the folder of its project, and
   * `moved` when a prompt would be told so. A repository is the kind that is not named, `top` the linked folder itself.
   */
  async seen(): Promise<string> {
    const list = await this.list();
    const roots = new Map(list.map((p) => [p.projectId, p.root || "top"]));
    const lines = list.map((p) => {
      if (!this.labels.has(p.projectId)) {
        let label = p.root || "top";
        while ([...this.labels.values()].includes(label)) label += "'";
        this.labels.set(p.projectId, label);
      }
      const root = p.root || "top";
      const from = this.labels.get(p.projectId)!;
      return [
        root,
        ...(p.kind === "repository" ? [] : [p.kind]),
        ...(p.mainProjectId === null ? [] : ["of", roots.get(p.mainProjectId)]),
        ...(p.parentProjectId === null ? [] : ["in", roots.get(p.parentProjectId)]),
        ...(from === root ? [] : ["=", from]),
        ...(p.state === "present" ? [] : ["gone"]),
      ].join(" ");
    });
    const of = await Promise.all(
      this.started.map(async ({ sessionId, cwd }) => {
        const { projectId } = await ok(call("GET", `/v1/sessions/${sessionId}`, laptop));
        const moved = await withApp((app) => app.projects.moved(app.sessions.get(sessionId)!, clock.t));
        return `${cwd || "top"} -> ${roots.get(projectId)}${moved === null ? "" : " moved"}`;
      }),
    );
    return [lines.filter((l) => l !== "top workspace").join(", "), ...(of.length > 0 ? [of.join(", ")] : [])].join(" | ");
  }

  /** The id of the project at a folder. */
  async id(root: string): Promise<string> {
    return (await this.list()).find((p) => p.root === root)!.projectId;
  }
}

const prompt = (sessionId: string, idempotencyKey = key(++k)) => call("POST", `/v1/sessions/${sessionId}/prompt`, { cookie: web.cookie }, { idempotencyKey, content: [{ type: "text", text: "go on" }] });
const warnings = async (): Promise<Json[]> => (await ok(call("GET", "/v1/status", laptop))).warnings.filter((w: Json) => w.code === "projects_too_many");
/** The folders of the stored projects of a space, those that are gone too. */
const stored = (ns: string): Promise<string[]> => withApp((app) => JSON.parse(app.db.one<{ data: string }>("SELECT data FROM proj WHERE ns = ?", ns)!.data).list.map((p: Json) => p.root));
/** What the hourly maintenance does to projects that are gone, once `historyRetentionDays` are over. */
const forget = () => withApp((app) => app.projects.prune(clock.t, clock.t + 1));
/** How often `fn` writes to and reads from the table of the lists. */
async function rows(fn: () => Promise<unknown>): Promise<{ written: number; read: number }> {
  const [run, one] = await withApp((app) => [vi.spyOn(app.db, "run"), vi.spyOn(app.db, "one")] as const);
  await fn();
  const out = { written: run.mock.calls.filter(([q]) => q.includes("INTO proj")).length, read: one.mock.calls.filter(([q]) => q.includes("FROM proj")).length };
  run.mockRestore();
  one.mockRestore();
  return out;
}

beforeAll(async () => {
  setClock(() => clock.t);
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
  laptop = { token: dep.laptop.token };
  ({ peer } = await device(dep.laptop.token, "laptop"));
});

afterAll(() => {
  setClock(null);
  setBlobStoreForTests(null);
});

type Step = [what: (c: Computer) => void, started: string[], seen: string];
const nothing = () => undefined;
const CASES: [string, ...Step[]][] = [
  ["a repository cloned twice, or a fork", [(c) => (c.repo("app"), c.repo("app-2")), ["app"], "app, app-2 | app -> app"]],
  [
    "a rename, and a new clone at the old place later",
    [(c) => (c.repo("app"), c.mkdir("app/src")), ["app", "app/src"], "app | app -> app, app/src -> app"],
    [(c) => c.mv("app", "app2"), [], "app2 = app | app -> app2 moved, app/src -> app2 moved"],
    [nothing, ["app2"], "app2 = app | app -> app2 moved, app/src -> app2 moved, app2 -> app2"],
    [(c) => c.repo("app"), [], "app = app', app2 = app | app -> app, app/src -> app, app2 -> app2"],
  ],
  ["a rename and a commit before the next sync", [(c) => c.repo("app"), [], "app"], [(c) => (c.mv("app", "app2"), c.write("app2/.git/index", "1")), [], "app2 = app"]],
  [
    "seven renames, and a repository that was at its first place for a while",
    [(c) => c.repo("n0"), ["n0"], "n0 | n0 -> n0"],
    [(c) => c.mv("n0", "n1"), [], "n1 = n0 | n0 -> n1 moved"],
    [(c) => c.repo("n0"), [], "n0 = n0', n1 = n0 | n0 -> n0"],
    [(c) => c.rm("n0"), [], "n1 = n0 | n0 -> n1 moved"],
    ...[2, 3, 4, 5, 6, 7].map((n): Step => [(c) => c.mv(`n${n - 1}`, `n${n}`), [], `n${n} = n0 | n0 -> n${n} moved`]),
  ],
  [
    "a session goes with the folder that was at its place last",
    [(c) => c.repo("app"), ["app"], "app | app -> app"],
    [(c) => (c.mv("app", "app-old"), c.repo("app")), [], "app = app', app-old = app | app -> app"],
    [(c) => c.mv("app", "app-new"), [], "app-new = app', app-old = app | app -> app-new moved"],
    [(c) => c.rm("app-new"), [], "app-new = app' gone, app-old = app | app -> app-new moved"],
  ],
  [
    "a move into another folder, then that folder is renamed",
    [(c) => c.repo("app"), ["app"], "app | app -> app"],
    [(c) => c.mv("app", "work/app"), [], "work/app = app | app -> work/app moved"],
    [(c) => c.mv("work", "jobs"), [], "jobs/app = app | app -> jobs/app moved"],
  ],
  [
    "moved aside and cloned again in its place",
    [(c) => c.repo("app"), ["app"], "app | app -> app"],
    [(c) => (c.mv("app", "app-old"), c.repo("app")), [], "app = app', app-old = app | app -> app"],
  ],
  [
    "a new version takes the old one's place",
    [(c) => (c.repo("app"), c.repo("app-new")), ["app", "app-new"], "app, app-new | app -> app, app-new -> app-new"],
    [(c) => (c.mv("app", "app-old"), c.mv("app-new", "app")), [], "app = app-new, app-old = app | app -> app, app-new -> app moved"],
  ],
  [
    "two folders swap names",
    [(c) => (c.repo("a"), c.repo("b")), ["a"], "a, b | a -> a"],
    [(c) => (c.mv("a", "t"), c.mv("b", "a"), c.mv("t", "b")), [], "a = b, b = a | a -> a"],
  ],
  [
    "a folder comes to the place of one that was deleted",
    [(c) => (c.repo("app"), c.repo("app-new")), ["app"], "app, app-new | app -> app"],
    [(c) => (c.rm("app"), c.mv("app-new", "app")), [], "app = app-new | app -> app"],
  ],
  [
    "the folder around it moves away and it is moved back in",
    [(c) => c.repo("b/a"), ["b/a"], "b/a | b/a -> b/a"],
    [(c) => (c.mv("b", "a"), c.mkdir("b"), c.mv("a/a", "b/a")), [], "b/a | b/a -> b/a"],
  ],
  [
    "a new repository where one was, in a folder that swapped names",
    [(c) => (c.repo("a/x"), c.mkdir("b")), [], "a/x"],
    [(c) => (c.mv("a", "t"), c.mv("b", "a"), c.mv("t", "b"), c.repo("a/x")), [], "a/x = a/x', b/x = a/x"],
  ],
  [
    "deleted, cloned again at the same place, and then elsewhere",
    [(c) => c.repo("app"), ["app"], "app | app -> app"],
    [(c) => c.rm("app"), [], "app gone | app -> app"],
    [(c) => c.repo("app"), [], "app | app -> app"],
    [(c) => (c.rm("app"), c.repo("work/app")), [], "app gone, work/app | app -> app"],
  ],
  ["two repositories without a commit are renamed at once", [(c) => (c.repo("n1"), c.repo("n2")), [], "n1, n2"], [(c) => (c.mv("n1", "m1"), c.mv("n2", "m2")), [], "m1 = n1, m2 = n2"]],
  [
    "worktrees beside, inside and with relative links",
    [
      (c) => (c.repo("app"), c.worktree("app-feature", "app"), c.worktree("app/.claude/worktrees/x", "app"), c.worktree("app-rel", "app", "../app")),
      ["app-feature", "app/.claude/worktrees/x"],
      "app, app-feature worktree of app, app-rel worktree of app, app/.claude/worktrees/x worktree of app in app | app-feature -> app-feature, app/.claude/worktrees/x -> app/.claude/worktrees/x",
    ],
    // git writes the new path into the worktrees only at `git worktree repair`.
    [
      (c) => c.mv("app", "app2"),
      [],
      "app-feature worktree of app2, app-rel worktree of app2, app2 = app, app2/.claude/worktrees/x worktree of app2 in app2 = app/.claude/worktrees/x | app-feature -> app-feature, app/.claude/worktrees/x -> app2/.claude/worktrees/x moved",
    ],
    // A new clone there whose worktree has the same name does not take the old one's.
    [
      (c) => (c.repo("app"), c.worktree("app/.claude/worktrees/x", "app")),
      [],
      "app = app', app-feature worktree of app2, app-rel worktree of app2, app/.claude/worktrees/x worktree of app in app = app/.claude/worktrees/x', app2 = app, app2/.claude/worktrees/x worktree of app2 in app2 = app/.claude/worktrees/x | app-feature -> app-feature, app/.claude/worktrees/x -> app/.claude/worktrees/x",
    ],
    [(c) => (c.rm("app"), c.rm("app-rel"), c.rm("app2/.claude"), c.worktree("app-feature", "app2")), [], "app-feature worktree of app2, app2 = app | app-feature -> app-feature, app/.claude/worktrees/x -> app2 moved"],
    [(c) => c.mv("app-feature", "feature"), [], "app2 = app, feature worktree of app2 = app-feature | app-feature -> feature moved, app/.claude/worktrees/x -> app2 moved"],
    [(c) => (c.rm("feature"), c.rm("app2/.git/worktrees")), [], "app2 = app | app-feature -> app2, app/.claude/worktrees/x -> app2 moved"],
  ],
  [
    "two worktrees swap names after their repository was renamed",
    [(c) => (c.repo("app"), c.worktree("w1", "app"), c.worktree("w2", "app")), [], "app, w1 worktree of app, w2 worktree of app"],
    [(c) => c.mv("app", "shop"), [], "shop = app, w1 worktree of shop, w2 worktree of shop"],
    // What the hub holds at each place is the other one's `.git` file until both are uploaded.
    [(c) => (c.mv("w1", "t"), c.mv("w2", "w1"), c.mv("t", "w2")), [], "shop = app, w1 worktree of shop = w2, w2 worktree of shop = w1"],
  ],
  [
    "a worktree and its repository swap names",
    [(c) => (c.repo("app"), c.worktree("fix", "app")), ["fix"], "app, fix worktree of app | fix -> fix"],
    [(c) => (c.mv("app", "t"), c.mv("fix", "app"), c.mv("t", "fix")), [], "app worktree of fix = fix, fix = app | fix -> fix"],
  ],
  [
    "a worktree whose repository is not in the linked folder, or arrives later",
    [(c) => (c.repo("app"), c.write("fix/.git", "gitdir: /home/me/elsewhere/shop/.git/worktrees/fix\n")), [], "app, fix worktree"],
    [(c) => (c.repo("shop"), c.mkdir("shop/.git/worktrees/fix")), [], "app, fix worktree of shop, shop"],
  ],
  [
    "worktrees of a bare repository",
    [
      (c) => (c.write("app/.git", "gitdir: ./.bare\n"), c.mkdir("app/.bare/worktrees/main"), c.write("app/main/.git", "gitdir: /home/me/dev/app/.bare/worktrees/main\n")),
      [],
      "app, app/main worktree of app in app",
    ],
    // A bare folder without `.git` is no project.
    [(c) => (c.mkdir("api.git/worktrees/api-main"), c.write("api-main/.git", "gitdir: /home/me/dev/api.git/worktrees/api-main\n")), [], "api-main worktree, app, app/main worktree of app in app"],
  ],
  [
    "a submodule, and a worktree of it",
    [(c) => (c.repo("app"), c.mkdir("app/.git/modules/ext/ui"), c.write("app/ext/ui/.git", "gitdir: ../../.git/modules/ext/ui\n")), ["app/ext/ui"], "app | app/ext/ui -> app"],
    [
      (c) => (c.mkdir("app/.git/modules/ext/ui/worktrees/ui-fix"), c.write("ui-fix/.git", "gitdir: /home/me/dev/app/.git/modules/ext/ui/worktrees/ui-fix\n")),
      [],
      "app, ui-fix worktree of app | app/ext/ui -> app",
    ],
  ],
  [
    "a repository in another one",
    [(c) => (c.repo("app"), c.repo("app/vendor/lib")), ["app/vendor/lib/src", "app/vendor"], "app, app/vendor/lib in app | app/vendor/lib/src -> app/vendor/lib, app/vendor -> app"],
    [(c) => c.mv("app", "shop"), [], "shop = app, shop/vendor/lib in shop = app/vendor/lib | app/vendor/lib/src -> shop/vendor/lib moved, app/vendor -> shop moved"],
    [(c) => c.mv("shop/vendor/lib", "lib"), [], "lib = app/vendor/lib, shop = app | app/vendor/lib/src -> lib moved, app/vendor -> shop moved"],
  ],
  [
    "a folder without git, `git init`, its `.git` removed, deleted",
    [(c) => c.mkdir("notes"), [], ""],
    [nothing, ["notes"], "notes folder | notes -> notes"],
    [(c) => c.repo("notes"), [], "notes | notes -> notes"],
    [(c) => c.rm("notes/.git"), [], "notes folder | notes -> notes"],
    [(c) => c.mv("notes", "journal"), [], "journal folder = notes | notes -> journal moved"],
    [(c) => c.rm("journal"), [], "journal folder = notes gone | notes -> journal moved"],
  ],
  [
    "a folder without git inside another one, and a session in a folder that arrives later",
    [(c) => c.mkdir("notes/2026"), ["notes/2026"], "notes/2026 folder | notes/2026 -> notes/2026"],
    [nothing, ["notes", "", "ideas/ui"], "notes folder, notes/2026 folder in notes | notes/2026 -> notes/2026, notes -> notes, top -> top, ideas/ui -> top"],
    [(c) => c.mkdir("ideas/ui"), [], "ideas/ui folder, notes folder, notes/2026 folder in notes | notes/2026 -> notes/2026, notes -> notes, top -> top, ideas/ui -> ideas/ui"],
  ],
  [
    "a stray `git init` in the linked folder",
    [(c) => (c.mkdir("notes"), c.repo("app")), ["notes"], "app, notes folder | notes -> notes"],
    [(c) => c.repo(""), [], "top, app | notes -> top"],
    [(c) => c.rm(".git"), [], "app, notes folder | notes -> notes"],
  ],
  ["a repository that lost its `.git`, then a session in it", [(c) => c.repo("app"), [], "app"], [(c) => c.rm("app/.git"), [], ""], [(c) => c.mkdir("app/src"), ["app/src"], "app folder | app/src -> app"]],
  [
    "a `.git` file with the data elsewhere, one that says nothing, an empty one",
    [(c) => (c.write("sep/.git", "gitdir: /home/me/git-data/sep\n"), c.write("odd/.git", "hello\n"), c.write("odd2/.git", "gitdir: \n")), [], "sep"],
  ],
  [
    "names with spaces, other scripts and another case",
    [(c) => (c.repo("my app"), c.repo("заметки"), c.repo("カフェ"), c.repo("🚀 go")), ["my app"], "my app, заметки, カフェ, 🚀 go | my app -> my app"],
    [(c) => (c.mv("my app", "My App"), c.mv("🚀 go", "Go")), [], "Go = 🚀 go, My App = my app, заметки, カフェ | my app -> My App"],
  ],
];

describe("what is a project, its id, and the project of a session (state.md §17.1, §17.2, §17.4)", () => {
  describe.each(["first", "last"] as const)("with the deletes %s", (deletes) => {
    it.each(CASES)("%s", { timeout: 60_000 }, async (_name, ...steps) => {
      const dev = await Linked.open();
      for (const [what, started, seen] of steps) {
        what(dev.c);
        await dev.sync(deletes);
        for (const cwd of started) await dev.claude(cwd);
        expect(await dev.seen()).toBe(seen);
      }
    });
  });

  it("two computers: the rename that comes first keeps the id, and what the other one wrote is listed where it is", async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    await dev.sync();
    await dev.claude("app");
    expect(await dev.seen()).toBe("app | app -> app");
    // Both renamed it before they heard of each other: the second one's deletes find nothing left.
    const other = dev.c.twin();
    dev.c.mv("app", "app-mac");
    await dev.sync();
    other.mv("app", "app-pc");
    for (const ops of other.sync()) await dev.commit(ops.filter((o) => o.op !== "delete").length > 0 ? ops.filter((o) => o.op !== "delete") : [{ op: "mkdir", path: "x" }]);
    expect(await dev.seen()).toBe("app-mac = app, app-pc | app -> app-mac moved");
    // One renames a folder in which the other one just wrote: its new files stay behind, in a repository by itself.
    await dev.commit([{ op: "mkdir", path: "app-2", movedFrom: "app-mac" }, { op: "mkdir", path: "app-2/.git" }]);
    expect(await dev.seen()).toBe("app-2 = app, app-pc | app -> app-2 moved");
    await dev.commit([{ op: "put", path: "app-mac/.git/index", text: "1" }]);
    expect(await dev.seen()).toBe("app-2 = app, app-mac, app-pc | app -> app-2 moved");
  });

  it("a computer from before `movedFrom`: a renamed folder is a new project, the old one is gone with its sessions", async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    await dev.sync();
    await dev.claude("app");
    expect(await dev.seen()).toBe("app | app -> app");
    dev.c.mv("app", "app2");
    for (const ops of dev.c.sync()) await dev.commit(ops.map(({ movedFrom: _m, ...op }) => op));
    expect(await dev.seen()).toBe("app gone, app2 | app -> app");
    // The same folder under another case is the same place.
    dev.c.mv("app2", "App2");
    for (const ops of dev.c.sync()) await dev.commit(ops.map(({ movedFrom: _m, ...op }) => op));
    expect(await dev.seen()).toBe("App2 = app2, app gone | app -> app");
  });

  it("keeps folders that differ in case apart in a case-sensitive space", async () => {
    const dev = await Linked.open(false);
    dev.c.repo("app");
    dev.c.repo("App");
    await dev.sync();
    await dev.claude("App");
    expect(await dev.seen()).toBe("App, app | App -> App");
  });

  it("a `move` commit, a move in parts and a restore keep the id; a copy is another project", async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    dev.c.repo("app/lib");
    await dev.sync();
    await dev.claude("app");
    expect(await dev.seen()).toBe("app, app/lib in app | app -> app");
    await stepUp(web);
    const send = (changes: Json[]) => ok(call("POST", `/v1/ns/${dev.ns}/commit`, { cookie: web.cookie }, { idempotencyKey: key(++k), changes, options: { autoParents: true, allowProtected: true } }));
    const any = { any: true };
    clock.t += 1000;
    await send([{ op: "move", from: "app", to: "work/app", base: any }]);
    expect(await dev.seen()).toBe("work/app = app, work/app/lib in work/app = app/lib | app -> work/app moved");
    // As WebDAV moves a big folder (webdav.md §7.2): the new folder first, then what is in it, then the empty one goes.
    await send([{ op: "mkdir", path: "shop", base: { absent: true }, mtimeMs: 1, movedFrom: "work/app" }]);
    expect(await dev.seen()).toBe("shop folder = app | app -> shop moved");
    await send([{ op: "move", from: "work/app/.git", to: "shop/.git", base: any }]);
    await send([{ op: "move", from: "work/app/lib", to: "shop/lib", base: any }]);
    await send([{ op: "delete", path: "work/app", base: any }]);
    expect(await dev.seen()).toBe("shop = app, shop/lib in shop = app/lib | app -> shop moved");
    await send([{ op: "copy", from: "shop", to: "shop-2" }]);
    expect(await dev.seen()).toBe("shop = app, shop-2, shop-2/lib in shop-2, shop/lib in shop = app/lib | app -> shop moved");
    const { version } = await ok(call("GET", `/v1/ns/${dev.ns}/entry?path=shop`, laptop));
    await send([{ op: "delete", path: "shop", base: any, recursive: true }]);
    expect(await dev.seen()).toBe("shop = app gone, shop-2, shop-2/lib in shop-2 | app -> shop moved");
    await ok(call("POST", `/v1/ns/${dev.ns}/restore`, { cookie: web.cookie }, { idempotencyKey: key(++k), path: "shop", seq: version, recursive: true }));
    expect(await dev.seen()).toBe("shop = app, shop-2, shop-2/lib in shop-2, shop/lib in shop = app/lib | app -> shop moved");
    await ok(call("POST", `/v1/ns/${dev.ns}/purge`, { cookie: web.cookie }, { idempotencyKey: key(++k), paths: ["shop-2"] }));
    expect(await dev.seen()).toBe("shop = app, shop/lib in shop = app/lib | app -> shop moved");
    // A file that is renamed takes no project along, also not one that is gone.
    await send([{ op: "delete", path: "shop", base: any, recursive: true }]);
    await dev.commit([{ op: "put", path: "shop", text: "a file" }]);
    await send([{ op: "move", from: "shop", to: "shop.txt", base: any }]);
    await dev.commit([{ op: "mkdir", path: "shop" }, { op: "mkdir", path: "shop/.git" }, { op: "mkdir", path: "shop/.git/objects" }]);
    expect(await dev.seen()).toBe("shop = app | app -> shop moved");
  });

  it("is followed from the place where its computer knew it, not from another folder that is there by now", async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    await dev.sync();
    expect(await dev.seen()).toBe("app");
    const mine = { movedFrom: "app", movedFromVersion: await withApp((app) => app.files.tree.get(dev.ns, "app")!.version) };
    dev.c.mv("app", "app-old");
    dev.c.repo("app");
    await dev.sync("last");
    expect(await dev.seen()).toBe("app = app', app-old = app");
    // A computer that did not hear of it renamed the first one too.
    const git = (path: string): Op[] => [{ op: "mkdir", path: `${path}/.git` }, { op: "mkdir", path: `${path}/.git/objects` }];
    await dev.commit([{ op: "mkdir", path: "app-mine", ...mine }, ...git("app-mine")]);
    expect(await dev.seen()).toBe("app = app', app-mine, app-old = app");
    // When that commit gives the place to a third one, the project there has nowhere else to go.
    await dev.commit([{ op: "mkdir", path: "app-mine-2", ...mine }, { op: "mkdir", path: "app", movedFrom: "app-mine" }, ...git("app-mine-2")]);
    expect(await dev.seen()).toBe("app = app-mine, app-mine-2 = app', app-old = app");
    // But when it says where the one that is there went, that is where its project goes.
    await dev.commit([{ op: "mkdir", path: "app-mine-3", ...mine }, { op: "mkdir", path: "app", movedFrom: "app-mine-2" }, { op: "mkdir", path: "app-new", movedFrom: "app" }, ...["app-mine-3", "app-new"].flatMap(git)]);
    expect(await dev.seen()).toBe("app = app', app-mine-3, app-new = app-mine, app-old = app");
  });

  it("stays where another writer put it in a folder that moved, when the computer that moved it had not seen that", async () => {
    const dev = await Linked.open();
    for (const path of ["app", "work", "work/lib"]) dev.c.repo(path);
    await dev.sync();
    expect(await dev.seen()).toBe("app, work, work/lib in work");
    const seenSeq = await withApp((app) => app.files.nsRow(dev.ns)!.head_seq);
    await stepUp(web);
    const git = (path: string): Op[] => [{ op: "mkdir", path: `${path}/.git` }, { op: "mkdir", path: `${path}/.git/objects` }];
    const theirs: Op[] = [{ op: "mkdir", path: "work/app", movedFrom: "app" }, ...git("work/app"), { op: "mkdir", path: "lib-old", movedFrom: "work/lib" }, ...git("lib-old"), { op: "mkdir", path: "work/lib" }];
    await ok(call("POST", `/v1/ns/${dev.ns}/commit`, { cookie: web.cookie }, { idempotencyKey: key(++k), changes: await Promise.all(theirs.map(change)), options: { autoParents: true, allowProtected: true } }));
    expect(await dev.seen()).toBe("lib-old = work/lib, work, work/app in work = app, work/lib in work = work/lib'");
    await dev.commit([{ op: "mkdir", path: "jobs", movedFrom: "work", seenSeq }, ...git("jobs"), { op: "mkdir", path: "jobs/lib" }, ...git("jobs/lib")]);
    expect(await dev.seen()).toBe("jobs = work, jobs/lib in jobs, lib-old = work/lib, work/app = app, work/lib = work/lib'");
    // What it had seen, or wrote itself, goes along.
    await dev.commit([{ op: "mkdir", path: "jobs/own" }, ...git("jobs/own")]);
    expect(await dev.seen()).toContain("jobs/own in jobs");
    await dev.commit([{ op: "mkdir", path: "done", movedFrom: "jobs", seenSeq: seenSeq + 2 }, { op: "mkdir", path: "all", movedFrom: "work" }, ...["done", "done/lib", "done/own", "all/app", "all/lib"].flatMap(git)]);
    expect(await dev.seen()).toBe("all/app = app, all/lib = work/lib', done = work, done/lib in done = jobs/lib, done/own in done = jobs/own, lib-old = work/lib");
  });

  it("a folder that moved and has no `.git` is not taken for the repository that was there", async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    dev.c.mkdir("notes");
    dev.c.worktree("fix", "app");
    dev.c.mkdir("drafts");
    await dev.sync();
    await dev.claude("drafts");
    expect(await dev.seen()).toBe("app, drafts folder, fix worktree of app | drafts -> drafts");
    dev.c.mv("app", "app2");
    dev.c.mv("notes", "app");
    dev.c.rm("fix");
    dev.c.mv("drafts", "fix");
    // After the first commit the `.git` of those before them are still in the index, and the one of `app2` is on its way.
    const [moves, ...rest] = dev.c.sync(undefined, "last");
    await dev.commit(moves!);
    await dev.read();
    expect(await dev.seen()).toBe("fix folder = drafts | drafts -> fix");
    for (const ops of rest) await dev.commit(ops);
    await dev.read();
    expect(await dev.seen()).toBe("app2 = app, fix folder = drafts | drafts -> fix moved");
    expect((await stored(dev.ns)).sort()).toEqual(["", "app2", "fix"]);
  });

  it("an empty `.git` makes no repository: a computer from before `movedFrom` makes one again where a folder went, for the hooks it keeps there", async () => {
    const dev = await Linked.open();
    for (const path of ["app", "lib", "web"]) dev.c.repo(path);
    await dev.sync();
    await dev.claude("lib");
    expect(await dev.seen()).toBe("app, lib, web | lib -> lib");
    dev.c.mv("app", "app2");
    dev.c.rm("lib");
    dev.c.rm("web");
    await dev.sync("last");
    const again: Op[] = ["app", "lib", "web"].flatMap((path) => [{ op: "mkdir", path }, { op: "mkdir", path: `${path}/.git` }]);
    await dev.commit(again);
    await dev.commit(again.slice(3));
    expect(await dev.seen()).toBe("app2 = app, lib folder | lib -> lib");
    // A router that has no list yet finds such folders from before too.
    await withApp((app) => (app.db.run("DELETE FROM proj WHERE ns = ?", dev.ns), app.resetCaches()));
    expect((await dev.list()).map((p) => `${p.root} ${p.kind}`)).toEqual([" workspace", "app2 repository", "lib folder"]);
    await dev.commit([{ op: "put", path: "app/.git/HEAD", text: "ref: refs/heads/main\n" }, { op: "mkdir", path: "lib/.git/objects" }]);
    expect((await dev.list()).map((p) => `${p.root} ${p.kind}`)).toEqual([" workspace", "app repository", "app2 repository", "lib repository"]);
    // One that is there stays while its `.git` does, whatever is in it.
    await dev.commit([{ op: "delete", path: "app2/.git/HEAD" }, { op: "mkdir", path: "app2/.git" }]);
    expect((await dev.list()).map((p) => p.root)).toContain("app2");
  });

  it("a held commit changes nothing until the owner confirms it", async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    for (let i = 0; i < 60; i++) dev.c.write(`app/f${i}.txt`, "x");
    await dev.sync();
    await dev.claude("app");
    expect(await dev.seen()).toBe("app | app -> app");
    clock.t += HOUR_MS;
    const changes = [
      { op: "delete", path: "app", base: { any: true }, recursive: true },
      { op: "mkdir", path: "app2", base: { any: true }, mtimeMs: 1, movedFrom: "app" },
      { op: "mkdir", path: "app2/.git", base: { any: true }, mtimeMs: 1 },
    ];
    const held = await fails(call("POST", `/v1/ns/${dev.ns}/commit`, laptop, { idempotencyKey: key(++k), changes }), 409, "mass_delete_guard");
    expect(await dev.seen()).toBe("app | app -> app");
    await stepUp(web);
    await ok(call("POST", `/v1/guards/${held.details.confirmationId}/confirm`, { cookie: web.cookie }, {}));
    expect(await dev.seen()).toBe("app2 = app | app -> app2 moved");
  });

  it("a commit that fails changes nothing, also not what the object holds in memory", async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    await dev.sync();
    expect(await dev.seen()).toBe("app");
    const write = await withApp((app) => vi.spyOn(app.files.tree, "write").mockImplementationOnce(() => expect.fail("the disk is full")));
    await dev.commit([{ op: "delete", path: "app/.git/HEAD" }, { op: "delete", path: "app/.git" }, { op: "delete", path: "app" }, { op: "mkdir", path: "app2", movedFrom: "app" }], 500);
    write.mockRestore();
    expect(await dev.seen()).toBe("app");
  });

  it("refuses a `movedFrom` that is no path, and a version that is none or says it of no place", async () => {
    const dev = await Linked.open();
    const mkdir = (movedFrom: unknown, movedFromVersion?: unknown, seenSeq?: unknown) => call("POST", `/v1/ns/${dev.ns}/commit`, laptop, { idempotencyKey: key(++k), changes: [{ op: "mkdir", path: "a", base: { any: true }, mtimeMs: 1, movedFrom, movedFromVersion, seenSeq }] });
    await fails(mkdir("../a"), 400, "invalid_path");
    await fails(mkdir(""), 400, "invalid_path");
    await fails(mkdir(null), 422, "invalid_request");
    for (const version of [0, 1.5, "1", null]) await fails(mkdir("b", version), 422, "invalid_request");
    await fails(mkdir("b", 1, -1), 422, "invalid_request");
    await fails(mkdir(undefined, 1), 422, "invalid_request");
    await fails(mkdir(undefined, undefined, 1), 422, "invalid_request");
  });
});

describe("the folder of a session (state.md §17.4)", () => {
  it("is the one it was started in, through every `cd`, until a cwd outside of it", async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    dev.c.repo("app/lib");
    dev.c.repo("shop");
    await dev.sync();
    const s = await dev.claude("app");
    const top = await dev.claude("");
    await dev.register(s, "app/lib/src");
    await dev.register(top, "shop/src");
    expect(await dev.seen()).toBe("app, app/lib in app, shop | app -> app, top -> top");
    // `/cd` out of the folder: from then on it is that one's, also when it goes back into a folder of the first.
    await dev.register(s, "shop");
    await dev.register(s, "shop/web");
    expect(await dev.seen()).toBe("app, app/lib in app, shop | app -> shop, top -> top");
    dev.c.mv("shop", "store");
    await dev.sync();
    expect(await dev.seen()).toBe("app, app/lib in app, store = shop | app -> store moved, top -> top");
    // Resumed where the folder is now.
    await dev.register(s, "store");
    expect(await dev.seen()).toBe("app, app/lib in app, store = shop | app -> store, top -> top");
  });

  it("is the one its computer names, for a session from before Lunafold in which Claude went on somewhere else", async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    dev.c.mkdir("notes/2026");
    await dev.sync();
    const old = await dev.claude("notes/2026"); // from a computer that does not name it
    await dev.claude("notes/2026", "notes");
    await dev.claude("app/src", "");
    const moved = await dev.claude("app", "notes"); // by `/cd`
    expect(await dev.seen()).toBe("app, notes folder, notes/2026 folder in notes | notes/2026 -> notes/2026, notes/2026 -> notes, app/src -> top, app -> app");
    // Named later, or with Claude back in its folder, it counts as well, from when the session was started.
    dev.c.mv("notes", "journal");
    await dev.sync();
    await dev.register(old, "notes/2026", "notes");
    await dev.register(moved, "notes/2026", "notes");
    expect(await dev.seen()).toBe("app, journal folder = notes, journal/2026 folder in journal = notes/2026 | notes/2026 -> journal moved, notes/2026 -> journal moved, app/src -> top, app -> journal moved");
    await dev.register(old, "notes/2026", "../notes", "error");
  });

  it("has the project that is there, also when the session is older than what the router heard of it", async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    dev.c.mkdir("notes");
    await dev.sync();
    await dev.claude("notes");
    expect(await dev.seen()).toBe("app, notes folder | notes -> notes");
    // Renamed and made again while the router is out of reach, and a session is started in each.
    for (const path of ["app", "notes"]) dev.c.mv(path, `${path}-old`);
    dev.c.repo("app");
    dev.c.mkdir("notes/2026");
    for (const path of ["app", "notes"]) await dev.claude(path);
    await dev.sync("last");
    const there = "app-old = app, notes folder = notes', notes-old folder = notes";
    expect(await dev.seen()).toBe(`app = app', ${there} | notes -> notes, app -> app, notes -> notes`);
    dev.c.mv("app", "app-new");
    await dev.sync("last");
    expect(await dev.seen()).toBe(`app-new = app', ${there} | notes -> notes, app -> app-new moved, notes -> notes`);
  });

  it("refuses a prompt once its project moved away, with where to, and only then (D-387)", async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    dev.c.mkdir("app/src");
    await dev.sync();
    const s = await dev.claude("app/src");
    const never = await dev.claude("app/node_modules/x"); // a folder that never syncs is no reason
    const later = await dev.claude("new-folder"); // nor is one that is not there yet
    const projectId = await dev.id("app");
    const sent = key(++k);
    await ok(prompt(s, sent), 202);
    for (const id of [never, later]) await ok(prompt(id), 202);
    dev.c.mv("app", "app2");
    await dev.sync();
    for (const id of [s, never]) expect((await fails(prompt(id), 409, "folder_moved")).details).toEqual({ projectId, from: "app", to: "app2" });
    await ok(prompt(s, sent), 202); // the same prompt again is answered as the first time
    await ok(prompt(later), 202);
    // Its folder is there again.
    dev.c.repo("app");
    dev.c.mkdir("app/src");
    await dev.sync();
    await ok(prompt(s), 202);
  });

  it("refuses to take a session to another device once its project moved away, and changes nothing (D-452)", async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    await dev.sync();
    const [here, there] = [await dev.claude("app"), await dev.claude("app")];
    const projectId = await dev.id("app");
    const first = dep.laptop.device.deviceId;
    const [other, token] = await withApp(async (app) => {
      const { deviceId } = app.devices.create("laptop", "Studio PC", clock.t);
      return [deviceId, await app.auth.issueDeviceToken(deviceId, clock.t)];
    });
    const { peer: studio } = await device(token!, "laptop");
    await withApp((app) => {
      for (const id of [here, there]) {
        const s = app.sessions.get(id)!;
        s.stateSync = "full";
        s.lastHolderDeviceId = other!; // it ran there, and the first one registered it: each can go on on both (D-605)
        app.sessions.put(s, app.devices.get(id === there ? other! : first)!);
        app.sessions.touch(s, clock.t);
      }
    });
    const placed = () => withApp((app) => [here, there].map((id) => app.sessions.place(app.sessions.get(id)!)?.deviceId));
    dev.c.mv("app", "app2");
    await dev.sync();
    for (const [id, deviceId] of [[here, other!], [there, first]] as const) {
      expect((await fails(runOn(web, id, deviceId), 409, "folder_moved")).details).toEqual({ projectId, from: "app", to: "app2" });
    }
    // Where it is, it may stay: that is no other folder for its agent.
    expect(await ok(call("POST", `/v1/sessions/${here}/bring-back`, { cookie: web.cookie }, {}))).toEqual({ changed: false });
    expect(await ok(runOn(web, there, other!))).toEqual({ changed: false });
    expect(await placed()).toEqual([first, other]);
    dev.c.repo("app");
    await dev.sync();
    await ok(runOn(web, there, first), 202);
    expect(await placed()).toEqual([first, first]);
    studio.close();
  });

  it("keeps a project that is gone in the list while a session that is not archived belongs to it", async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    dev.c.repo("app/lib");
    await dev.sync();
    const s = await dev.claude("app");
    dev.c.rm("app");
    await dev.sync();
    expect(await dev.seen()).toBe("app gone | app -> app");
    const id = await dev.id("app");
    const archive = (archived: boolean) => ok(call("PATCH", `/v1/sessions/${s}`, { cookie: web.cookie }, { archived }));
    await archive(true);
    expect(await dev.list()).toHaveLength(1);
    await archive(false);
    expect(await dev.id("app")).toBe(id);
    // The one that has no session is forgotten in the end, this one is not.
    expect(await stored(dev.ns)).toEqual(["", "app", "app/lib"]);
    await forget();
    expect(await stored(dev.ns)).toEqual(["", "app"]);
    dev.c.repo("app");
    await dev.sync();
    expect(await dev.id("app")).toBe(id);
    dev.c.rm("app");
    await dev.sync();
    await stepUp(web);
    await ok(call("DELETE", `/v1/sessions/${s}?purge=1`, { cookie: web.cookie }), 204);
    expect(await dev.list()).toHaveLength(1);
  });

  it("has a name for a push, and in a worktree the one of its repository too (push.md §5)", async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    dev.c.worktree("app/.claude/worktrees/fix-cart", "app");
    await dev.sync();
    const s = await dev.claude("app/.claude/worktrees/fix-cart/src");
    await ok(call("PATCH", `/v1/projects/${await dev.id("app")}`, { cookie: web.cookie }, { name: "Web shop" }));
    const of = await withApp((app) => app.projects.projectOf(app.sessions.get(s)!, clock.t));
    expect(of).toMatchObject({ root: "app/.claude/worktrees/fix-cart", kind: "worktree", name: undefined, main: { root: "app", name: "Web shop" } });
  });

  it("keeps the sessions of a removed worktree with its repository for good", async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    dev.c.worktree("app-fix", "app");
    await dev.sync();
    await dev.claude("app-fix");
    expect(await dev.seen()).toBe("app, app-fix worktree of app | app-fix -> app-fix");
    // Its `.git` file can go first.
    await dev.commit([{ op: "delete", path: "app-fix/.git" }]);
    expect(await dev.seen()).toBe("app, app-fix folder | app-fix -> app-fix");
    await dev.commit([{ op: "delete", path: "app-fix" }]);
    await forget();
    expect(await dev.seen()).toBe("app | app-fix -> app");
  });
});

describe("`.git` files (state.md §17.3)", () => {
  /** Counts the bucket reads of `.git` files; they fail while it is `down` and take as long as it is `slow`. */
  const bucket = { down: false, slow: false, reads: 0 };
  beforeAll(() => {
    const real = blobStore(env);
    setBlobStoreForTests({
      head: (key) => real.head(key),
      getText: (key) => real.getText(key),
      putBlob: (sha, bytes) => real.putBlob(sha, bytes),
      put: (key, body) => real.put(key, body),
      list: (prefix, cursor, limit) => real.list(prefix, cursor, limit),
      delete: (keys) => real.delete(keys),
      get: async (key, range) => {
        bucket.reads += 1;
        if (bucket.down) throw new Error("the bucket answered 500");
        while (bucket.slow) await sleep(5);
        expect(range!.length).toBeLessThanOrEqual(DEFAULTS.gitFileMaxBytes);
        return real.get(key, range);
      },
    });
  });
  afterAll(() => setBlobStoreForTests(null));

  it("are read once each; one that fails is tried again at the next commit and at the hourly maintenance", async () => {
    const dev = await Linked.open();
    bucket.down = true;
    dev.c.repo("app");
    dev.c.worktree("app-1", "app");
    dev.c.mkdir("app-1/src");
    dev.c.worktree("app-2", "app");
    for (const ops of dev.c.sync()) await dev.commit(ops);
    await until(async () => bucket.reads === 2, "the first tries");
    // Until it is read there is no worktree, and no folder project for a session in it either.
    await dev.claude("app-1/src");
    expect(await dev.seen()).toBe("app | app-1/src -> top");
    bucket.reads = 0;
    await dev.commit([{ op: "put", path: "notes.txt", text: "hello" }]);
    await until(async () => bucket.reads === 2, "the tries of the next commit");
    bucket.down = false;
    // The first alarm of an object only plans the hourly run.
    for (let i = 0; i < 2; i++) {
      clock.t += HOUR_MS + 1;
      await runDurableObjectAlarm(stub());
    }
    await dev.read();
    expect(await dev.seen()).toBe("app, app-1 worktree of app, app-2 worktree of app | app-1/src -> app-1");
    bucket.reads = 0;
    await dev.commit([{ op: "put", path: "notes.txt", text: "hello again" }]);
    await dev.claude("app-2");
    expect(bucket.reads).toBe(0);
  });

  it("count as they are when the read ends, and only their first bytes", async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    dev.c.worktree("w", "app");
    await dev.sync();
    expect(await dev.seen()).toBe("app, w worktree of app");
    // The first of two commits is no longer what is there when its read ends.
    Object.assign(bucket, { slow: true, reads: 0 });
    await dev.commit([{ op: "put", path: "w/.git", text: "gitdir: /home/me/elsewhere/x/.git/worktrees/w\n" }]);
    await dev.commit([{ op: "put", path: "w/.git", text: "gitdir: /home/me/git-data/w\n" }]);
    await dev.commit([{ op: "put", path: "notes.txt", text: "hello" }]);
    bucket.slow = false;
    await dev.read();
    expect([await dev.seen(), bucket.reads]).toEqual(["app, w", 2]);
    // A path that does not end within the limit says nothing.
    await dev.commit([{ op: "put", path: "w/.git", text: `gitdir: /${"x".repeat(DEFAULTS.gitFileMaxBytes)}/.git/worktrees/w\n` }]);
    await dev.read();
    expect(await dev.seen()).toBe("app");
  });
});

describe("the list (state.md §17.5; files-api.md §6.1; stream.md §6)", () => {
  it("has a route for the owner and the devices, and a name the owner can give", async () => {
    const dev = await Linked.open();
    dev.c.repo("work/app");
    await dev.sync();
    const s = await dev.claude("work/app");
    const [top, app] = await dev.list();
    const { name } = (await ok(call("GET", "/v1/spaces", laptop))).spaces.find((x: Json) => x.spaceId === dev.ns);
    expect(top).toEqual({ projectId: `prj_${dev.ns.slice(4)}`, spaceId: dev.ns, root: "", kind: "workspace", name, mainProjectId: null, parentProjectId: null, state: "present", lastActivityAt: null, servers: [] });
    const lastActivityAt = (await ok(call("GET", `/v1/sessions/${s}`, laptop))).lastActivityAt;
    expect(app).toEqual({ projectId: expect.stringMatching(/^prj_[0-7][0-9a-hjkmnp-tv-z]{25}$/), spaceId: dev.ns, root: "work/app", kind: "repository", name: "app", mainProjectId: null, parentProjectId: null, state: "present", lastActivityAt, servers: [] });
    const all = (await ok(call("GET", "/v1/projects", { cookie: web.cookie }))).projects as Json[];
    expect(all.filter((p) => p.spaceId === dev.ns)).toEqual([top, app]);
    expect(new Set(all.map((p) => p.spaceId)).size).toBeGreaterThan(1);
    expect(await ok(call("GET", "/v1/projects?spaceId=spc_none", laptop))).toEqual({ projects: [] });

    const patch = (id: string, body: Json, who: Who = { cookie: web.cookie }) => call("PATCH", `/v1/projects/${id}`, who, body);
    expect(await ok(patch(app!.projectId, { name: "Shop" }))).toEqual({ ...app, name: "Shop" });
    dev.c.mv("work/app", "store");
    await dev.sync();
    expect((await dev.list())[1]).toMatchObject({ projectId: app!.projectId, root: "store", name: "Shop" });
    expect((await ok(patch(app!.projectId, {}))).name).toBe("Shop");
    expect((await ok(patch(app!.projectId, { name: null }))).name).toBe("store");
    await fails(patch(app!.projectId, { name: "" }), 422, "invalid_request");
    await fails(patch(app!.projectId, { name: "x" }, laptop), 403, "forbidden");
    await fails(patch("prj_00000000000000000000000000", { name: "x" }), 404, "not_found");
    dev.c.rm("store");
    await dev.sync();
    await ok(call("PATCH", `/v1/sessions/${s}`, { cookie: web.cookie }, { archived: true }));
    await fails(patch(app!.projectId, { name: "x" }), 404, "not_found");
  });

  it("goes to viewers ahead of the sessions, and again when it changed", async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    await dev.sync();
    const s = await dev.claude("app");
    const id = await dev.id("app");
    const v = await viewer(web.cookie, ["sessions"]);
    await v.peer.wait((m) => m.type === "sessions.changed" && m.snapshot.done, "the snapshot");
    const spaces = (await ok(call("GET", "/v1/spaces", laptop))).spaces.map((x: Json) => x.spaceId);
    const first = v.peer.messages.splice(0);
    const lists = first.filter((m) => m.type === "projects.changed");
    expect(lists.map((m) => m.spaceId)).toEqual(spaces);
    expect(first.slice(0, lists.length)).toEqual(lists);
    expect(lists.find((m) => m.spaceId === dev.ns)).toEqual({ v: 1, ts: expect.any(Number), type: "projects.changed", spaceId: dev.ns, projects: await dev.list() });

    /** What viewers were sent, in order, by the time that a later message has come. */
    const sent = async () => {
      await ok(call("PATCH", `/v1/sessions/${s}`, { cookie: web.cookie }, { pinned: true }));
      const out: string[] = [];
      for (;;) {
        const m = await v.peer.wait((x) => x.type === "projects.changed" || x.type === "sessions.changed");
        if (m.type === "sessions.changed" && m.sessions.some((x: Json) => x.sessionId === s && x.pinned)) break;
        out.push(m.type === "projects.changed" ? `projects ${m.projects.map((p: Json) => p.root || "top").join(" ")}` : `sessions ${m.sessions.map((x: Json) => `${x.cwd} ${x.projectId === id ? "app" : "other"}`).join(" ")}`);
      }
      await ok(call("PATCH", `/v1/sessions/${s}`, { cookie: web.cookie }, { pinned: false }));
      await v.peer.wait((x) => x.type === "sessions.changed");
      return out;
    };
    expect(await sent()).toEqual([]);
    /** All of one sync in one commit. */
    const once = () => dev.commit(dev.c.sync().flat());
    // Files and activity in a project are no change of the list.
    dev.c.write("app/a.txt", "x");
    dev.c.write("app/.git/index", "1");
    await once();
    await dev.register(s, "app/src");
    expect(await sent()).toEqual(["sessions app/src app"]);
    // A project that moved, then another one in its place, which the session is in from then on.
    dev.c.mv("app", "app2");
    await once();
    expect(await sent()).toEqual(["projects top app2"]);
    dev.c.repo("app");
    await once();
    expect(await sent()).toEqual(["projects top app app2", "sessions app/src other"]);
    dev.c.rm("app");
    await once();
    expect(await sent()).toEqual(["projects top app2", "sessions app/src app"]);
    // One that is gone is in the list by its session.
    dev.c.rm("app2");
    await once();
    expect(await sent()).toEqual(["projects top app2"]);
    const archive = (archived: boolean) => ok(call("PATCH", `/v1/sessions/${s}`, { cookie: web.cookie }, { archived }));
    await archive(true);
    expect(await sent()).toEqual(["projects top", "sessions app/src app"]);
    await archive(false);
    expect(await sent()).toEqual(["projects top app2", "sessions app/src app"]);
    await ok(call("PATCH", `/v1/projects/${id}`, { cookie: web.cookie }, { name: "Shop" }));
    expect(await sent()).toEqual(["projects top app2"]);
    await ok(call("PATCH", `/v1/spaces/${dev.ns}`, { cookie: web.cookie }, { name: "Work" }));
    expect(await sent()).toEqual(["projects top app2"]);
    const next = await Linked.open();
    expect(await sent()).toEqual(["projects top"]);
    expect((await next.list())[0]!.root).toBe("");
    v.peer.close();
  });

  it("costs a row per commit that changes it, and is read when it is first needed after a wake", { timeout: 60_000 }, async () => {
    const dev = await Linked.open();
    await dev.commit([{ op: "put", path: "a.txt", text: "x" }]);
    const written = async (commits: Op[][]) => {
      const each = commits.map((ops) => () => dev.commit(ops));
      return (await rows(() => each.reduce((done, send) => done.then(send), Promise.resolve()))).written;
    };
    // Repositories without a file, which would be 300 uploads.
    for (let i = 0; i < 300; i++) dev.c.mkdir(`r${i}/.git/objects`);
    const all = dev.c.sync();
    expect([all.length, await written(all)]).toEqual([1, 1]);
    expect(await dev.list()).toHaveLength(301);
    const id = await dev.id("r7");
    dev.c.write("r1/src/a.txt", "x");
    dev.c.write("r1/.git/index", "1");
    expect(await written(dev.c.sync())).toBe(0);
    // The folders that moved, what is in them, and the deletes at the old places.
    for (let i = 0; i < 300; i++) dev.c.mv(`r${i}`, `all/r${i}`);
    const moves = dev.c.sync(undefined, "last");
    expect([moves.length, await written(moves)]).toEqual([3, 2]);
    expect(await dev.id("all/r7")).toBe(id);

    peer.close();
    await evictDurableObject(stub(), { webSockets: "close" });
    expect((await rows(() => ok(call("GET", "/v1/settings", laptop)))).read).toBe(0);
    expect((await rows(() => dev.list())).read).toBe(1);
    expect((await rows(() => dev.list())).read).toBe(0);
    expect(await dev.id("all/r7")).toBe(id);
    ({ peer } = await device(dep.laptop.token, "laptop"));
  });

  it("is made from the index and the sessions by a router that has none, with the same ids from then on", { timeout: 60_000 }, async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    dev.c.repo("app/lib");
    dev.c.worktree("fix", "app");
    dev.c.mkdir("notes/2026");
    dev.c.write("ext/.git", "gitdir: ../.git/modules/ext\n");
    await dev.sync();
    for (const cwd of ["app/src", "fix/src", "notes/2026", "notes/2025", "elsewhere"]) await dev.claude(cwd);
    // As the router before projects left it: no list, and sessions that only have a cwd.
    await withApp((app) => {
      app.db.run("DELETE FROM proj");
      for (const s of app.sessions.sessions()) {
        delete s.home;
        delete s.derived?.projectId;
        app.sessions.store.save(s);
      }
      app.resetCaches();
    });
    expect((await dev.list()).map((p) => p.root)).not.toContain("fix"); // its `.git` file is still to be read
    await dev.read();
    // The folder that Claude was in last makes no project: it is seldom the one the session was started in.
    expect(await dev.seen()).toBe("app, app/lib in app, fix worktree of app | app/src -> app, fix/src -> fix, notes/2026 -> top, notes/2025 -> top, elsewhere -> top");
    // That one comes with the next registration.
    for (const { sessionId, cwd } of dev.started.slice(2, 4)) await dev.register(sessionId, cwd, "notes");
    const seen = "app, app/lib in app, fix worktree of app, notes folder | app/src -> app, fix/src -> fix, notes/2026 -> notes, notes/2025 -> notes, elsewhere -> top";
    expect(await dev.seen()).toBe(seen);
    peer.close();
    await evictDurableObject(stub(), { webSockets: "close" });
    ({ peer } = await device(dep.laptop.token, "laptop"));
    expect(await dev.seen()).toBe(seen);
    dev.c.mv("notes", "journal");
    await dev.sync();
    expect(await dev.seen()).toBe("app, app/lib in app, fix worktree of app, journal folder = notes | app/src -> app, fix/src -> fix, notes/2026 -> journal moved, notes/2025 -> journal moved, elsewhere -> top");
    await dev.register(dev.started[3]!.sessionId, "journal");
    expect(await dev.seen()).toContain("notes/2025 -> journal, elsewhere");
  });

  it("is put right after commits that it did not see, by a router from before projects", async () => {
    const dev = await Linked.open();
    for (const path of ["app", "lib", "shop"]) dev.c.repo(path);
    await dev.sync();
    await dev.claude("lib");
    expect(await dev.seen()).toBe("app, lib, shop | lib -> lib");
    // The owner goes back to that router for a while: its commits are in the index, and not in the list.
    const [older, seq] = await withApp((app) => [vi.spyOn(app.projects, "commit").mockReturnValue(), app.files.nsRow(dev.ns)!.head_seq] as const);
    dev.c.mv("app", "app2");
    dev.c.rm("lib");
    dev.c.repo("new");
    for (const ops of dev.c.sync()) await dev.commit(ops);
    older.mockRestore();
    await withApp((app) => (app.db.run("UPDATE ns SET proj_seq = ? WHERE id = ?", seq, dev.ns), app.resetCaches()));
    expect(await dev.seen()).toBe("app2, lib gone, new, shop | lib -> lib");
    // Once: the next wake has nothing to put right.
    await withApp((app) => app.resetCaches());
    expect(await rows(() => dev.list())).toEqual({ written: 0, read: 1 });
  });

  it("is not kept while it cannot be stored, so its ids are the ones that stay", async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    await dev.sync();
    const s = await dev.claude("app");
    const quiet = vi.spyOn(console, "error").mockReturnValue();
    const run = await withApp((app) => {
      app.db.run("DELETE FROM proj WHERE ns = ?", dev.ns);
      app.resetCaches();
      const real = app.db.run.bind(app.db);
      return vi.spyOn(app.db, "run").mockImplementation((q, ...args) => {
        if (q.includes("INTO proj")) throw new FilesError("platform_quota_exceeded", "the rows of the day are used up");
        return real(q, ...args);
      });
    });
    await fails(call("GET", `/v1/projects?spaceId=${dev.ns}`, laptop), 503, "platform_quota_exceeded");
    // A viewer has the sessions all the same.
    const v = await viewer(web.cookie, ["sessions"]);
    const shown = await v.peer.wait((m) => m.type === "sessions.changed" && m.sessions.some((x: Json) => x.sessionId === s), "the session");
    expect(shown.sessions.find((x: Json) => x.sessionId === s).projectId).toMatch(/^prj_/);
    expect(v.peer.messages.filter((m) => m.type === "projects.changed" && m.spaceId === dev.ns)).toEqual([]);
    v.peer.close();
    run.mockRestore();
    quiet.mockRestore();
    const id = await dev.id("app");
    await withApp((app) => app.resetCaches());
    expect(await dev.id("app")).toBe(id);
  });

  it("is full at projectsPerSpaceMax: the commit passes, the status says so, and it ends when one is added", { timeout: 60_000 }, async () => {
    const dev = await Linked.open();
    await dev.commit(Array.from({ length: DEFAULTS.projectsPerSpaceMax - 1 }, (_, i): Op => ({ op: "mkdir", path: `r${i}/.git/objects` })));
    expect(await dev.list()).toHaveLength(DEFAULTS.projectsPerSpaceMax);
    expect(await warnings()).toEqual([]);
    await dev.commit([{ op: "mkdir", path: "one-more/.git/objects" }]);
    expect(await dev.list()).toHaveLength(DEFAULTS.projectsPerSpaceMax);
    expect((await warnings()).map((w) => w.details)).toEqual([{ spaceId: dev.ns, limitName: "projectsPerSpaceMax" }]);
    const s = await dev.claude("one-more");
    expect((await ok(call("GET", `/v1/sessions/${s}`, laptop))).projectId).toBe(await dev.id(""));
    // Nothing else in it changes the list or writes the warning again.
    const writes = await withApp((app) => vi.spyOn(app.db, "run"));
    await dev.commit([{ op: "put", path: "one-more/.git/HEAD", text: "x" }]);
    expect(writes.mock.calls.filter(([q, arg]) => q.includes("INTO proj") || arg === "warnings")).toEqual([]);
    writes.mockRestore();
    // One that is gone and has no session makes room.
    await dev.commit(["r5/.git/objects", "r5/.git", "r5"].map((path): Op => ({ op: "delete", path })));
    await dev.commit([{ op: "put", path: "one-more/.git/HEAD", text: "y" }]);
    expect(await dev.id("one-more")).toBe((await ok(call("GET", `/v1/sessions/${s}`, laptop))).projectId);
    expect(await warnings()).toEqual([]);
  });

  it("follows a WebDAV MOVE, also one in parts, and stays where it is when that is refused", { timeout: 60_000 }, async () => {
    const dev = await Linked.open();
    dev.c.mkdir("notes");
    await dev.sync();
    await dev.claude("notes");
    expect(await dev.seen()).toBe("notes folder | notes -> notes");
    await stepUp(web);
    const { password } = await ok(call("POST", "/v1/app-passwords", { cookie: web.cookie }, { name: "Finder", spaces: null }), 201);
    const { davName } = (await ok(call("GET", "/v1/spaces", laptop))).spaces.find((x: Json) => x.spaceId === dev.ns);
    const url = (path: string) => `https://router.test/dav/${encodeURIComponent(davName)}/${path}`;
    const move = async (from: string, to: string) => {
      const res = await exports.default.fetch(new Request(url(from), { method: "MOVE", headers: { Authorization: `Basic ${btoa(`lunafold:${password}`)}`, Destination: url(to) } }));
      await res.text();
      return res.status;
    };
    expect(await move("notes", "journal")).toBe(201);
    expect(await dev.seen()).toBe("journal folder = notes | notes -> journal moved");
    // Above commitMaxAffectedEntries it goes in parts, the new folder first.
    for (let i = 0; i <= 10; i++) await dev.commit(Array.from({ length: 1000 }, (_, j): Op => ({ op: "mkdir", path: `journal/d${i}/e${j}` })));
    expect(await move("journal", "log")).toBe(201);
    expect(await dev.seen()).toBe("log folder = notes | notes -> log moved");
    // An app password cannot move a repository, whatever its size (state.md §10.4).
    await dev.commit([{ op: "put", path: "log/.git/config", text: "[core]\n" }, { op: "put", path: "log/.git/HEAD", text: "ref: refs/heads/main\n" }]);
    expect(await move("log", "elsewhere")).toBe(403);
    expect(await dev.seen()).toBe("log = notes | notes -> log moved");
    await fails(call("GET", `/v1/ns/${dev.ns}/entry?path=elsewhere`, laptop), 404, "not_found");
  });

  // The last one with the owner: his sign-in does not outlive this.
  it("forgets a project that is gone once historyRetentionDays are over", async () => {
    const dev = await Linked.open();
    dev.c.repo("app");
    dev.c.repo("old");
    await dev.sync();
    dev.c.rm("old");
    await dev.sync();
    for (const [days, roots] of [[DEFAULTS.historyRetentionDays - 1, ["", "app", "old"]], [2, ["", "app"]]] as const) {
      clock.t += days * DAY_MS;
      await withApp((app) => app.maintenance.prune(clock.t));
      expect(await stored(dev.ns)).toEqual(roots);
    }
  });
});

// -- the rules alone -----------------------------------------------------------------------------------------------

/** The rules over an index in memory, as the router runs them for a space. */
class Rules {
  readonly index = new Map<string, Entry>();
  readonly homes: Home[] = [];
  now = 0;
  list: ProjectList;
  private row = "";

  constructor(private readonly max?: ConstructorParameters<typeof ProjectList>[5]) {
    this.list = this.load(null);
    this.save();
  }

  private load(stored: ConstructorParameters<typeof ProjectList>[4]): ProjectList {
    return new ProjectList("spc_00000000000000000000000000", foldPath, this.get, () => this.homes, stored, this.max);
  }

  private readonly get = (path: string) => this.index.get(path) ?? null;

  save() {
    const out = this.list.save();
    this.row = out.row ?? this.row;
    return out;
  }

  /** The object slept: what is stored is all there is. */
  sleep(): void {
    this.list = this.load(JSON.parse(this.row));
  }

  commit(ops: Op[]) {
    const committedAt = ++this.now;
    const items = ops.map(({ op, path, text }) => {
      const v = this.get(path);
      const e = op === "delete" ? null : ({ path, kind: text === undefined ? "dir" : "file", contentId: text, committedAt } as Entry);
      if (e === null) this.index.delete(path);
      else this.index.set(path, e);
      return { p: path, o: op, e, v };
    });
    this.list.commit(this.get, committedAt, items, ops.flatMap((o) => (o.movedFrom === undefined ? [] : [{ from: o.movedFrom, to: o.path }])));
    return this.save();
  }

  read(): void {
    this.list.read(++this.now, this.texts(this.list));
    this.save();
  }

  /** The `.git` files that a list has to read; the text of a file is its contentId here. */
  private texts(list: ProjectList) {
    return new Map(list.toRead().map((root) => [root, this.get(`${root}/.git`)!.contentId!] as const).map(([root, text]) => [root, { contentId: text, text }]));
  }

  claude(cwd: string): Home {
    const h: Home = { cwd, at: ++this.now, archived: false, lastActivityAt: 0 };
    this.homes.push(h);
    this.list.session(this.now);
    this.save();
    return h;
  }

  /** The list that a router without one would make, or one that did not see the last commits. */
  made(from: ProjectList | null = null): ProjectList {
    const list = from ?? this.load(null);
    list.make(this.now, [...this.index.keys()].filter((p) => p.endsWith("/.git")).map((p) => p.slice(0, -5)));
    list.read(this.now, this.texts(list));
    return list;
  }

  /** The list as it is stored now, to go on without what comes next. */
  copy(): ProjectList {
    return this.load(JSON.parse(this.row));
  }
}

describe("the rules on folders at random", () => {
  /** Bursts of what people and agents do to folders between two syncs, cut into commits at random. */
  function run(seed: number): { checked: number; sessions: number } {
    let x = seed;
    const rnd = (n: number) => ((x = (Math.imul(x, 1103515245) + 12345) >>> 0) >>> 8) % n;
    const c = new Computer();
    const hub = new Rules();
    const log: string[] = [];
    const idOf = new Map<number, string>();
    const mainOf = new Map<number, number>();
    const inside = (path: string, root: string) => `${path}/`.startsWith(`${root}/`);
    /** What the last sync found: the folder at each path, and the path of each folder. */
    let synced = new Map<string, number>();
    let place = new Map<number, string>();
    /** The projects by id: the folder of each, and its place or the last one. */
    const known = new Map<string, { ino: number; root: string }>();
    /** `left`: the projects that left a place at or around its folder since it was started, one after the other. */
    const homes: { h: Home; left: { id: string; from: string }[] }[] = [];
    const learn = (disk = synced) => {
      const old = synced;
      const before = new Map([...known].map(([id, { root }]) => [id, root]));
      synced = disk;
      place = new Map([...synced].map(([p, ino]) => [ino, p]));
      // One that is gone keeps its place, in the folder around it.
      const now = (path: string): string => (path === "" ? "" : (place.get(old.get(path) ?? 0) ?? joinPath(now(parentOf(path)), nameOf(path))));
      for (const k of known.values()) k.root = now(k.root);
      for (const { projectId, root, state } of hub.list.view("dev")) {
        const present = state === "present";
        if (root !== "" && (present || !known.has(projectId))) known.set(projectId, { ino: present ? synced.get(root)! : 0, root });
      }
      for (const [id, from] of before) if (known.get(id)!.root !== from) for (const s of homes) if (inside(s.h.cwd, from)) s.left.push({ id, from });
      // It gives it up to one that comes there.
      for (const [id, k] of known) if (!place.has(k.ino) && [...known].some(([other, o]) => other !== id && o.root === k.root && (place.has(o.ino) || before.get(other) !== o.root))) known.delete(id);
    };
    const folders = () => [...c.disk].filter(([p, n]) => n.text === undefined && !p.includes(".git")).map(([p]) => p);
    const isRepo = (p: string) => c.disk.has(`${p}/.git`);
    const apart = (a: string, b: string) => !inside(a, b) && !inside(b, a);
    const cut = (ops: Op[]) => {
      const out: Op[][] = [];
      for (let rest = ops; rest.length > 0; ) {
        const n = rnd(3) > 0 ? rest.length : 1 + rnd(rest.length);
        out.push(rest.slice(0, n));
        rest = rest.slice(n);
      }
      return out;
    };
    let checked = 0;
    let sessions = 0;
    for (let burst = 0; burst < 12; burst++) {
      log.push("|");
      const before = hub.copy();
      const wanted = new Map<string, string>();
      for (let n = 0; n <= rnd(4); n++) {
        const all = folders();
        const pick = () => all[rnd(all.length)] ?? "a";
        const [a, b] = [pick(), pick()];
        const spot = [...(rnd(3) === 0 && all.length > 0 && a.split("/").length < 3 ? [a] : []), "abcd"[rnd(4)]!].join("/");
        const free = !c.disk.has(spot);
        const op = rnd(12);
        const say = (text: string, fn: () => void) => (log.push(text), fn());
        if ((op < 3 || all.length === 0) && free) say(`new ${spot}`, () => (rnd(4) > 0 ? c.repo(spot) : c.mkdir(spot)));
        else if (op < 6 && free && c.disk.has(a) && !inside(spot, a)) say(`mv ${a} ${spot}`, () => c.mv(a, spot));
        else if (op === 6 && all.length > 1 && apart(a, b)) say(`swap ${a} ${b}`, () => (c.mv(a, "t"), c.mv(b, a), c.mv("t", b)));
        else if (op === 7 && all.length > 1 && apart(a, b)) say(`rm -rf ${b}; mv ${a} ${b}`, () => (c.rm(b), c.mv(a, b)));
        else if (op === 8 && c.disk.has(a)) say(`rm -rf ${a}`, () => c.rm(a));
        else if (op === 9 && isRepo(a)) say(`rm -rf ${a}/.git`, () => c.rm(`${a}/.git`));
        else if (op === 10 && free && c.disk.get(`${a}/.git`)?.text === undefined && isRepo(a)) say(`worktree ${spot} of ${a}`, () => (c.worktree(spot, a), wanted.set(spot, a)));
        else if (op === 11 && c.disk.has(a)) {
          // The hub may not know yet which folder is there now.
          log.push(`claude in ${a}${synced.get(a) === c.disk.get(a)!.ino ? "" : ", not synced"}`);
          homes.push({ h: hub.claude(a), left: [] });
          learn();
        }
      }
      const deletes = rnd(2) === 0 ? "first" : "last";
      for (const ops of c.sync(cut, deletes)) {
        hub.commit(ops);
        if (hub.list.toRead().length > 0 && rnd(2) === 0) hub.read();
        if (rnd(4) === 0) hub.sleep();
      }
      if (hub.list.toRead().length > 0) hub.read();
      learn(new Map(folders().map((p) => [p, c.disk.get(p)!.ino])));

      const list = hub.list.view("dev");
      const at = new Map(list.map((p) => [p.root, p]));
      const fault = (text: string) => expect.fail(`seed ${seed}: ${text}: ${log.join("; ")}`);
      expect(new Set(list.map((p) => p.projectId)).size).toBe(list.length);
      const git = [...c.disk].filter(([p]) => p.endsWith("/.git")).map(([p, n]) => ({ root: p.slice(0, -5), worktree: n.text !== undefined }));
      for (const { root, worktree } of git) {
        const p = at.get(root);
        const { ino } = c.disk.get(root)!;
        checked++;
        if (p?.state !== "present" || p.kind !== (worktree ? "worktree" : "repository")) fault(`${root} is ${p?.state} ${p?.kind}`);
        if ((idOf.get(ino) ?? p!.projectId) !== p!.projectId) fault(`the id of ${root} changed`);
        idOf.set(ino, p!.projectId);
      }
      // A worktree that found its repository stays with it, wherever both go.
      for (const [w, repo] of wanted) if (synced.has(w) && synced.has(repo) && at.get(w)?.mainProjectId === at.get(repo)?.projectId) mainOf.set(synced.get(w)!, synced.get(repo)!);
      for (const [w, repo] of mainOf) {
        const [from, to] = [place.get(w), place.get(repo)];
        if (from === undefined || to === undefined || !isRepo(from) || !isRepo(to)) continue;
        if (at.get(from)!.mainProjectId !== at.get(to)!.projectId) fault(`${from} is no worktree of ${to}`);
      }
      const repositoryAround = (root: string): Project | undefined => {
        const p = at.get(parentOf(root));
        return root === "" ? undefined : p?.state === "present" && p.root !== "" && p.kind !== "folder" ? p : repositoryAround(parentOf(root));
      };
      /** What is in the list for a project that is there: itself, or the repository that this folder without git lies in. */
      const shown = (id: string): Project | undefined => {
        const { ino, root } = known.get(id)!;
        return !place.has(ino) ? undefined : at.get(root)?.projectId === id ? at.get(root) : isRepo(root) ? undefined : repositoryAround(root);
      };
      // A session is of the project at the first folder, from its own upwards, that is the place of one or was since it was
      // started: the one there now; else, unless its own folder is there, the last that left; else the one that is gone.
      for (const { h, left } of homes) {
        const { cwd } = h;
        const is = hub.list.of(h);
        let id: string | undefined;
        for (let d = cwd; d !== "" && id === undefined; d = parentOf(d)) {
          const here = [...known].filter(([, { root }]) => root === d).map(([p]) => p);
          id = here.find((p) => shown(p) !== undefined) ?? (synced.has(cwd) ? undefined : (left.findLast((l) => l.from === d && known.has(l.id))?.id ?? here[0]));
        }
        if (id === undefined) {
          if (synced.has(cwd)) fault(`no project at ${cwd}, where a session was started`);
          continue;
        }
        sessions++;
        const { ino, root } = known.get(id)!;
        const p = shown(id) ?? repositoryAround(root);
        // Those of a worktree that is gone are its repository's.
        const main = hub.list["byId"].get(id)?.main;
        if (is.id !== p?.projectId && (shown(id) !== undefined || ![id, main].includes(is.id))) fault(`the session of ${cwd} is one of ${is.root}, not of ${p?.root ?? root}`);
        // A prompt to it is told where its project went when that left a place at or around its folder.
        const away = left.some((l) => l.id === id && l.from !== root && !(inside(cwd, root) && inside(root, l.from)));
        const to = hub.list.moved(h)?.to;
        if (place.has(ino) && !synced.has(cwd) && to !== (away ? root : undefined)) fault(`the session of ${cwd} moved to ${to}, not to ${root}`);
      }
      const found = (l: ProjectList) => l.view("dev").filter((p) => p.kind === "repository" || p.kind === "worktree").filter((p) => p.state === "present").map((p) => `${p.root} ${p.kind}`);
      for (const l of [hub.made(), hub.made(before)]) expect(found(l), log.join("; ")).toEqual(found(hub.list));
    }
    return { checked, sessions };
  }

  it("every folder keeps its id, every session its project, and the index alone gives the same list", { timeout: 60_000 }, () => {
    const total = { checked: 0, sessions: 0 };
    for (let seed = 1; seed <= 2000; seed++) {
      const out = run(seed);
      total.checked += out.checked;
      total.sessions += out.sessions;
    }
    expect(total.checked).toBeGreaterThan(30_000);
    expect(total.sessions).toBeGreaterThan(20_000);
  });

  it("the limits take what is gone and has no session first, then what is new, then former places", () => {
    const hub = new Rules({ projectsPerSpaceMax: 3, projectListMaxBytes: 1_000_000 }); // with the linked folder itself
    const git = (path: string): Op[] => [`${path}/.git`, `${path}/.git/objects`].map((p) => ({ op: "mkdir", path: p }));
    const mkdir = (path: string): Op[] => [{ op: "mkdir", path }, ...git(path)];
    const roots = () => hub.list.view("dev").map((p) => p.root).filter((r) => r !== "");
    const rm = (path: string): Op[] => [`${path}/.git/objects`, `${path}/.git`, path].map((p) => ({ op: "delete", path: p }));
    expect(hub.commit([...mkdir("a"), ...mkdir("b")])).toMatchObject({ full: null, added: true });
    const b = hub.claude("b");
    hub.commit(rm("b"));
    hub.commit(rm("a"));
    // `a` is gone the longest of those without a session, and makes room for `c`; `b` has one.
    expect(hub.commit([...mkdir("c"), ...mkdir("d")])).toMatchObject({ full: "projectsPerSpaceMax", added: true });
    expect(roots()).toEqual(["b", "c"]);
    expect(hub.list.of(b).root).toBe("b");
    // Deleted and made again in one commit it is the same project, though the list is full.
    const before = hub.list.view("dev").find((p) => p.root === "c")!.projectId;
    hub.commit([...rm("c"), ...mkdir("e"), ...mkdir("c")]);
    expect(hub.list.view("dev").find((p) => p.root === "c")!.projectId).toBe(before);
    expect(roots()).toEqual(["b", "c"]);

    // Bytes: names that grow by moves alone cost the former places, never a project.
    const small = new Rules({ projectsPerSpaceMax: 100, projectListMaxBytes: 700 });
    small.commit([...mkdir("a"), ...mkdir("b"), ...mkdir("c")]);
    const long = (n: number) => `${"x".repeat(60)}${n}`;
    for (let n = 0; n < 4; n++) {
      const [from, to] = [n === 0 ? "a" : long(n - 1), long(n)];
      expect(small.commit([...rm(from), { op: "mkdir", path: to, movedFrom: from }, ...git(to)])).toMatchObject({ full: null });
    }
    expect(small.list.view("dev").map((p) => p.root)).toEqual(["", "b", "c", long(3)]);
    expect(small.commit(Array.from({ length: 9 }, (_, i) => mkdir(`n${i}`)).flat())).toMatchObject({ full: "projectListMaxBytes" });
    expect(small.list.view("dev").map((p) => p.root)).toContain("n0");
  });
});
