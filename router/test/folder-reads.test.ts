// A folder is read by itself (D-1127): what is below it is found with two searches of the primary key, in the order of
// one, and a commit reads a folder that it deletes once.
import { env } from "cloudflare:workers";
import { reset, runInDurableObject } from "cloudflare:test";
import { afterEach, beforeEach, expect, it } from "vitest";
import { DEFAULTS, type Change, type CommitResult, type Entry } from "../../contracts/ts/src/index.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { evaluateCommit, type CommitEnv } from "../src/control/files/commit.ts";
import { parentOf } from "../src/control/files/tree.ts";
import { bootstrap, key, type Deployment } from "./helpers/client.ts";

const AT = 1_800_000_000_000;
let dep: Deployment;
let n = 0;
beforeEach(async () => {
  dep = await bootstrap("none");
});
afterEach(() => reset());

const inApp = <T>(fn: (app: App, ns: string) => T): Promise<T> =>
  runInDurableObject(env.CONTROL.getByName("control"), (c: Control) => fn((c as unknown as { app: App }).app, dep.space.spaceId));

/** Puts these paths into the index, a path that ends with `/` as a folder, with every folder above them. */
function index(app: App, ns: string, paths: string[]): void {
  const staged = new Map<string, Entry | null>();
  const by = { mtimeMs: AT, exec: false, version: 1, committedAt: AT, deviceId: "dev_x", deviceName: "Mac", conflictOf: null };
  const folder = (path: string): void => {
    if (path === "" || staged.has(path)) return;
    folder(parentOf(path));
    staged.set(path, { ...by, path, kind: "dir", size: 0, etag: null });
  };
  for (const path of paths) {
    if (path.endsWith("/")) folder(path.slice(0, -1));
    else {
      folder(parentOf(path));
      staged.set(path, { ...by, path, kind: "file", size: 1, chunks: [], crc32: "00000000", contentId: "c", etag: '"c"' });
    }
  }
  app.run(() => app.files.tree.write(ns, staged))();
}

/** Commits as the computer does, past the question about many deletes. */
function commit(app: App, ns: string, changes: Change[]): CommitResult {
  const out = evaluateCommit((app as unknown as { commitEnv: CommitEnv }).commitEnv, {
    p: { kind: "device", id: dep.laptop.device.deviceId, name: "Mac", deviceKind: "laptop" } as never,
    ns,
    req: { idempotencyKey: key(++n), changes },
    route: "test",
    hash: String(n),
    at: AT,
    skipGuards: true,
  });
  if (out.kind !== "done") throw new Error("a guard holds the commit");
  return out.result;
}

/** The rows that the statements of `fn` read, as Cloudflare counts them. */
function rowsRead(app: App, fn: () => void): number {
  const db = app.db as { sql: SqlStorage };
  const real = db.sql;
  const cursors: { rowsRead: number }[] = [];
  db.sql = {
    exec: (query: string, ...args: SqlStorageValue[]) => {
      const cursor = real.exec(query, ...args);
      cursors.push(cursor);
      return cursor;
    },
  } as unknown as SqlStorage;
  try {
    fn();
  } finally {
    db.sql = real;
  }
  return cursors.reduce((sum, c) => sum + c.rowsRead, 0);
}

const remove = (path: string): Change => ({ op: "delete", path, base: { any: true }, recursive: true });
const range = <T>(count: number, make: (i: number) => T): T[] => Array.from({ length: count }, (_, i) => make(i));

it("deletes a hundred folders of a hundred entries for the rows of those folders, whatever else the workspace has", async () => {
  await inApp((app, ns) => {
    index(app, ns, [...range(100, (i) => range(99, (f) => `big/d${i}/f${f}`)).flat(), ...range(700, (i) => `other/o${i}/f`)]);
    const rows = rowsRead(app, () => commit(app, ns, range(100, (i) => remove(`big/d${i}`))));
    expect(rows).toBeLessThanOrEqual(2127); // 1,418 and half of it as room. With OR, and with each folder read twice, it is 161,618.
    expect(app.files.tree.descendants(ns, "big")).toEqual([]);
    expect(app.files.tree.descendants(ns, "other")).toHaveLength(1400);
  });
});

it("finds the same entries in the same order as one search did", async () => {
  await inApp((app, ns) => {
    const names = ["a", "a-b", "a.b", "a0", "a b", "A", "ab", "日本", "é"];
    index(app, ns, [...names.flatMap((name) => ["x", "sub/y", "0", "日本/z", "-/w"].map((f) => `top/${name}/${f}`)), ...names.map((name) => `${name}/x`), "top/a/empty/", "top/void/", "top/file"]);
    for (const path of range(3, (i) => `top/a/p${i}`)) app.files.props.patch(ns, path, [{ op: "set", prop: { ns: "x:", name: "n", valueXml: "<v/>" } }]);
    for (const root of ["top", ...names, ...names.map((name) => `top/${name}`), "top/a/sub", "top/a/empty", "top/void", "top/file", "top/none", "none"]) {
      const rows = app.db.all<{ dir: string; data: string }>("SELECT dir, data FROM dirent WHERE ns = ? AND (dir = ? OR (dir >= ? AND dir < ?))", ns, root, root + "/", root + "0");
      const before = rows.flatMap((r) => Object.keys(JSON.parse(r.data) as object).map((name) => `${r.dir}/${name}`));
      expect(app.files.tree.descendants(ns, root).map((e) => e.path), root).toEqual(before);
      const seen: string[] = [];
      app.files.tree.find(ns, root, (path) => (seen.push(path), false));
      expect(seen, root).toEqual(before);
    }
    expect(app.files.tree.descendants(ns, "top/a").map((e) => e.path)).toContain("top/a/empty");
    expect(["top/a/empty", "top/void", "top/none"].map((root) => app.files.tree.descendants(ns, root))).toEqual([[], [], []]);
  });
});

it("carries the properties of a folder and of what is below it, and no others", async () => {
  await inApp((app, ns) => {
    const { props } = app.files;
    const all = ["a", "a/x", "a/sub/y", "a-b/x", "a.b", "a0", "a0/x", "日本/a"];
    for (const path of all) props.patch(ns, path, [{ op: "set", prop: { ns: "x:", name: "n", valueXml: `<v>${path}</v>` } }]);
    const having = () => app.db.all<{ path: string }>("SELECT path FROM prop WHERE ns = ? ORDER BY path", ns).map((r) => r.path);
    props.moveOrCopy(ns, "a", "b", true);
    expect(having()).toEqual(["a-b/x", "a.b", "a0", "a0/x", "b", "b/sub/y", "b/x", "日本/a"]);
    props.dropSubtree(ns, "b");
    expect(having()).toEqual(["a-b/x", "a.b", "a0", "a0/x", "日本/a"]);
  });
});

it("takes a folder with commitMaxAffectedEntries entries, and none with one more", async () => {
  const max = DEFAULTS.commitMaxAffectedEntries;
  await inApp((app, ns) => {
    index(app, ns, range(max - 1, (i) => `full/f${i}`)); // the folder is an entry too
    index(app, ns, range(max, (i) => `more/f${i}`));
    expect(commit(app, ns, [remove("full")]).results[0]).toMatchObject({ entry: null, affected: max });
    expect(() => commit(app, ns, [remove("more")])).toThrow(expect.objectContaining({ code: "too_large", details: { limitName: "commitMaxAffectedEntries", limit: max, actual: max + 1 } }));
    expect(app.files.tree.childCount(ns, "more")).toBe(max);
  });
});

it("sees what the same commit changed below the folder before", async () => {
  await inApp((app, ns) => {
    index(app, ns, ["a/x", "a/sub/y", "b/old", "c/z"]);
    const put = (path: string): Change => ({ op: "mkdir", path, base: { absent: true }, mtimeMs: AT });
    const moved: Change = { op: "move", from: "a/sub", to: "kept", base: { any: true } };
    const out = commit(app, ns, [put("a/new"), moved, remove("a")]);
    expect(out.results.at(-1)).toMatchObject({ path: "a", affected: 3 }); // itself, `x` and `new`
    const over: Change = { op: "move", from: "c", to: "b", base: { any: true }, toBase: { any: true } };
    commit(app, ns, [put("b/new"), over]);
    const left = ["a", "b", "c", "kept"].flatMap((root) => app.files.tree.descendants(ns, root).map((e) => e.path));
    expect(left).toEqual(["b/z", "kept/y"]);
  });
});
