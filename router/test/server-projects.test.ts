// A server gets only the projects that are used on it (contracts/server-projects.md): what the hub leaves out of the index
// and the feed, what it keeps of a server's list, and which servers a project names. The rule alone is in within.test.ts.
import { evictDurableObject, reset, runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeEach, describe, expect, it } from "vitest";
import example from "../../contracts/examples/stream/DeviceStatusMsg.server-projects.json";
import { contentIdOf, crc32, crc32Hex } from "../../contracts/ts/src/files-service.ts";
import { DEFAULTS, type ChangeRecord, type Entry } from "../../contracts/ts/src/index.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { within } from "../src/control/files/within.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, device, fails, key, ok, received, viewer, webLogin, type Deployment, type Json, type Peer, type Web, type Who } from "./helpers/client.ts";
import { expectFits } from "./helpers/schema.ts";

const clock = { t: 0 };
let dep: Deployment;
let web: Web;
let laptop: Who;
let ns = "";
let k = 70_000;

beforeEach(async () => {
  await reset();
  clock.t = Date.now() + 365 * 86_400_000;
  setClock(() => clock.t);
  dep = await bootstrap("own");
  web = await webLogin(dep.admin.token);
  laptop = { token: dep.laptop.token };
  ns = dep.space.spaceId;
});
afterAll(() => setClock(null));

const stub = () => env.CONTROL.getByName("control");
const inside = <T>(fn: (app: App) => T | Promise<T>): Promise<T> => runInDurableObject(stub(), async (c: Control) => fn((c as unknown as { app: App }).app));

const mkdir = (path: string, more: Json = {}): Json => ({ op: "mkdir", path, base: { any: true }, mtimeMs: 1, ...more });
const remove = (path: string): Json => ({ op: "delete", path, base: { any: true }, recursive: true });
/** Files, all with the same few bytes. */
const files = (...paths: string[]): Promise<Json[]> => filesOf("same\n", ...paths);
async function filesOf(text: string, ...paths: string[]): Promise<Json[]> {
  const bytes = new TextEncoder().encode(text);
  const sha256 = await sha256Hex(bytes);
  await (await call("PUT", `/v1/blobs/${sha256}`, laptop, bytes)).text();
  const chunks = [{ sha256, size: bytes.byteLength }];
  const body = { kind: "file", size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), contentId: await contentIdOf(chunks) };
  return paths.map((path) => ({ op: "put", path, base: { any: true }, mtimeMs: 1, ...body }));
}
const commit = async (changes: Json[], more: Json = {}, who: Who = laptop): Promise<number> =>
  (await ok(call("POST", `/v1/ns/${ns}/commit`, who, { idempotencyKey: key(++k), changes, options: { autoParents: true }, ...more }))).seq;

const query = (list: string[] | null, more: Record<string, string | number> = {}): string =>
  new URLSearchParams({ ...Object.fromEntries(Object.entries(more).map(([n, v]) => [n, String(v)])), ...(list !== null && { within: JSON.stringify(list) }) }).toString();
const index = (list: string[] | null, more = {}, who = laptop): Promise<Json> => ok(call("GET", `/v1/ns/${ns}/index?${query(list, more)}`, who));
const feed = (list: string[] | null, more = {}, who = laptop): Promise<Json> => ok(call("GET", `/v1/ns/${ns}/changes?${query(list, { since: 0, ...more })}`, who));
/** The items of a page of the feed, each as `op path < movedFrom`. */
const said = (page: Json): string[][] =>
  page.changes.map((c: ChangeRecord) => c.items.map((it) => `${it.op} ${it.path}${it.movedFrom === null ? "" : ` < ${it.movedFrom}`}`));

/** A server in the hub, as an add leaves it: the routes let in only one. */
const addServer = (name: string): Promise<Json> =>
  inside((app) =>
    app.run(() => {
      const { deviceId } = app.devices.create("machine", name, clock.t++, { wholeFolder: { at: clock.t, by: "" } }); // the hub names the oldest first
      return { device: { deviceId, name }, token: app.adds.newToken(deviceId, clock.t) };
    }),
  );
const connect = async (server: Json): Promise<Peer> => (await device(server.token, "machine")).peer;
const level = (more: Json = {}, space = ns): Json => ({ namespace: space, appliedSeq: 0, pendingUploads: 0, pendingDownloads: 0, lastError: null, state: "idle", lastSyncAt: 1, ...more });
/** Sends a report, and waits until the hub has read it. */
const report = async (peer: Peer, ...namespaces: Json[]): Promise<void> => {
  clock.t += DEFAULTS.deviceStatusMinIntervalMs;
  peer.send({ type: "device.status", status: { sync: { state: "idle", namespaces, guards: [] }, agents: [], diskFreeBytes: null, uptimeS: 5, warnings: [] } });
  await peer.request({ type: "from.a.newer.version" });
};
/** Which servers each project of the space names, by the project's folder. */
const servers = async (who: Who = { cookie: web.cookie }): Promise<Json> => {
  const { projects } = await ok(call("GET", `/v1/projects?spaceId=${ns}`, who));
  return Object.fromEntries(projects.map((p: Json) => [p.root, p.servers]));
};
/** What the hub keeps of a device's report on its space: in memory, in its row, and with its connection. */
const kept = (id: string): Promise<{ list: unknown; row: unknown; socket: Json }> =>
  inside((app) => {
    const of = (sync: Json): Json => sync?.namespaces.find((n: Json) => n.ns === ns);
    const row = JSON.parse(app.db.one<{ data: string }>("SELECT data FROM device WHERE id = ?", id)!.data);
    return { list: of(app.devices.get(id)!.sync)?.projects, row: of(row.sync)?.projects, socket: app.hub.infoOf(id) as Json };
  });

describe("the index of a server's projects", () => {
  it("reads only the folders of the list, not one for each project", async () => {
    // 300 projects with 20,000 entries, two of them on the server.
    const roots = Array.from({ length: 300 }, (_, i) => (i % 3 === 0 ? `work/p${i}` : `p${i}`));
    const paths = roots.flatMap((root) => [`${root}/.git/HEAD`, ...Array.from({ length: 62 }, (_, i) => `${root}/src/f${i}.ts`)]);
    const all = await files(...paths);
    for (let i = 0; i < all.length; i += 1000) await commit(all.slice(i, i + 1000));
    const list = ["p7", "work/p9"];
    const read = await inside((app) => {
      const n = app.files.nsRow(ns)!;
      const { db, tree } = app.files;
      const dirs: unknown[] = [];
      const real = db.all.bind(db);
      db.all = ((q: string, ...args: unknown[]) => (q.includes("FROM dirent") && dirs.push(args[1]), real(q, ...(args as never[])))) as typeof db.all;
      try {
        tree.forget();
        const page = app.files.indexPage(n, "", null, 1000, list);
        return { dirs: dirs.sort(), tracked: n.tracked_files, paths: page.entries.map((e) => e.path), next: page.nextCursor };
      } finally {
        db.all = real as typeof db.all;
      }
    });
    expect(read.tracked).toBe(paths.length);
    expect(read.dirs).toEqual(["", "p7", "p7/.git", "p7/src", "work", "work/p9", "work/p9/.git", "work/p9/src"]);
    expect(read.next).toBeNull();
    expect(read.paths.filter((p) => p.endsWith(".ts") || p.endsWith("HEAD"))).toEqual(paths.filter((p) => p.startsWith("p7/") || p.startsWith("work/p9/")).sort());
    expect(read.paths).toHaveLength(126 + 7);
  }, 120_000);

  it("is the whole index without the rest, from every position, with and without a prefix", async () => {
    await commit([
      ...(await files(".gitignore", "notes.txt", "a/x", "a-b/y", "a.b", "work/.lunafoldignore", "work/api/src/m.ts", "work/api/.gitignore", "work/api2/z", "work/todo.md", "zoo/deep/er/f", "Work2/.gitignore")),
      mkdir("empty"),
      mkdir("work/api/empty"),
    ]);
    const lists = [[], [""], ["a"], ["WORK/API"], ["a", "work/api/src"], ["zoo/deep", "a.b"], ["gone", "work/gone"], ["notes.txt", "work/api2/z"]];
    const wrong = await inside((app) => {
      const n = app.files.nsRow(ns)!;
      const all = app.files.indexPage(n, "", null, 1000).entries.map((e) => [e.path, e.kind] as const);
      const out: string[] = [];
      for (const list of [null, ...lists]) {
        const has = within(list, true);
        const left = all.filter(([p, kind]) => has(p, kind === "dir")).map(([p]) => p);
        for (const prefix of ["", "work", "work/api", "work/todo.md", "a", "zoo", "nothing"]) {
          const under = left.filter((p) => prefix === "" || p === prefix || p.startsWith(`${prefix}/`));
          for (const cursor of [null, ...all.map(([p]) => p), "zzz"]) {
            // The order of the index is that of the whole one: what stands behind the cursor there.
            const from = cursor === null ? 0 : all.findIndex(([p]) => p === cursor) + 1 || all.length;
            const rest = under.filter((p) => all.findIndex(([q]) => q === p) >= from);
            for (const limit of [1, 2, 1000]) {
              const page = app.files.indexPage(n, prefix, cursor, limit, list);
              const is = JSON.stringify([page.entries.map((e) => e.path), page.nextCursor]);
              const must = JSON.stringify([rest.slice(0, limit), rest.length > limit ? rest[limit - 1] : null]);
              if (is !== must) out.push(`${JSON.stringify(list)} ${prefix} ${cursor} ${limit}: ${is}, not ${must}`);
            }
          }
        }
      }
      return { out, all: all.length };
    });
    expect(wrong.out).toEqual([]);
    expect(wrong.all).toBe(24);

    // The same over the route, page by page.
    const pages = async (list: string[] | null, prefix = ""): Promise<string[]> => {
      const got: string[] = [];
      for (let cursor = ""; ; ) {
        const page = await index(list, { limit: 2, cursor, prefix });
        got.push(...page.entries.map((e: Entry) => e.path));
        if (page.nextCursor === null) return got;
        cursor = page.nextCursor;
      }
    };
    expect(await pages([])).toEqual([".gitignore"]);
    expect(await pages(["work/api"])).toEqual([".gitignore", "work", "work/.lunafoldignore", "work/api", "work/api/.gitignore", "work/api/empty", "work/api/src", "work/api/src/m.ts"]);
    expect(await pages(["work/api"], "work/api2")).toEqual([]);
    expect(await pages([""])).toEqual(await pages(null));
    expect(await index(null), "a question without a list has the answer of before").toEqual(await index([""]));
  });

  it("a name with a blank, a quote or another script fits as the server counts it", async () => {
    // Go's url.QueryEscape writes a blank as one character and `(` as three.
    const list = Array.from({ length: 100 }, (_, i) => `a (b)! 'c' ~ ${i} ` + "x ".repeat(12) + "é");
    await commit([mkdir(list[0]!)]);
    expect((await index(list)).entries.map((e: Entry) => e.path)).toEqual([list[0]]);
  });
});

describe("the feed of a server's projects", () => {
  it("goes on over records that are not for the server, and keeps the rest in its order", async () => {
    // 1,000 commits beside its project, then some that are mixed.
    await inside(async (app) => {
      const { principal, one } = { principal: { kind: "device", id: dep.laptop.device.deviceId as string, name: "mac", deviceKind: "laptop" } as const, one: mkdir("other") };
      for (let i = 0; i < 1000; i++) await app.commit(principal, ns, { idempotencyKey: key(++k), changes: [{ ...one, path: `other/d${i}` }], options: { autoParents: true } }, "test");
    });
    await commit([mkdir("app"), mkdir("other/new")], { message: "both" });
    await commit([mkdir("other/last")], { message: "other" });
    await commit([mkdir("app/src")], { message: "mine" });

    const first = await feed(["app"]);
    expect(first).toEqual({ head: 1003, changes: [], nextSince: 1000, hasMore: true });
    const next = await feed(["app"], { since: first.nextSince });
    expect(next).toMatchObject({ head: 1003, nextSince: 1003, hasMore: false });
    expect(said(next)).toEqual([["mkdir app"], ["mkdir app/src"]]);
    expect(next.changes.map((c: Json) => [c.seq, c.message]), "a message can speak of what was left out").toEqual([[1001, null], [1003, "mine"]]);
    expect(await feed([], { since: 1000 })).toEqual({ head: 1003, changes: [], nextSince: 1003, hasMore: false });
    // One record at a time: each step moves on.
    const steps: number[] = [];
    for (let since = 999; since < 1003; ) {
      const page = await feed(["app"], { since, limit: 1 });
      steps.push((since = page.nextSince));
      expect(page.hasMore).toBe(since < 1003);
    }
    expect(steps).toEqual([1000, 1001, 1002, 1003]);
    expect(await feed(null, { since: 1000 }), "a question without a list has the answer of before").toEqual(await feed([""], { since: 1000 }));
    expect(said(await feed(null, { since: 1000 }))).toEqual([["mkdir app", "mkdir other/new"], ["mkdir other/last"], ["mkdir app/src"]]);
  }, 60_000);

  it("a move into a project does not say where it came from, and one out of it is only deletes", async () => {
    await commit([...(await files("used/f", "secret/plans/a", "secret/plans/b")), mkdir("used/own")]);
    const move = (from: string, to: string): Promise<number> => commit([{ op: "move", from, to, base: { any: true }, toBase: { absent: true } }], {}, { cookie: web.cookie });
    const items = async (since: number): Promise<string[]> => said(await feed(["used"], { since })).flat().sort();

    let since = await move("secret/plans", "used/plans");
    expect(said(await feed(null, { since: since - 1 })).flat()).toContain("mkdir used/plans < secret/plans");
    expect(await items(since - 1)).toEqual(["mkdir used/plans", "put used/plans/a", "put used/plans/b"]);
    since = await move("used/plans", "secret/back");
    expect(await items(since - 1)).toEqual(["delete used/plans", "delete used/plans/a", "delete used/plans/b"]);
    since = await move("used/own", "used/mine");
    expect(await items(since - 1), "inside the project the origin is said").toEqual(["delete used/own", "mkdir used/mine < used/own"]);
  });

  it("a conflict copy that comes into a project does not say of which file it is one, in the feed and in the index", async () => {
    await commit([...(await files("used/f", "secret/plan", "secret/deep/plan")), mkdir("used/sub")]);
    const copyOf = async (path: string): Promise<string> => {
      const changes = (await filesOf("another\n", path)).map((f) => ({ ...f, base: { version: 999 } }));
      return (await ok(call("POST", `/v1/ns/${ns}/commit`, laptop, { idempotencyKey: key(++k), changes, options: { onConflict: "conflict_copy" } }))).conflictCopy.path;
    };
    const move = (from: string, to: string, who: Who): Promise<number> => commit([{ op: "move", from, to, base: { any: true }, toBase: { absent: true } }], {}, who);
    const own = await copyOf("used/f");
    const since = await move(await copyOf("secret/plan"), "used/mine", { cookie: web.cookie });
    await copyOf("secret/deep/plan");
    await move("secret/deep", "used/sub/deep", laptop); // a folder with one in it
    /** Of which file each copy is one, in the index and in the feed. */
    const origins = async (list: string[] | null): Promise<Json[]> => {
      const [all, page] = [await index(list), await feed(list, { since: since - 1 })];
      if (list !== null) expect(JSON.stringify([all, page])).not.toContain("secret");
      const of = (entries: (Entry | null)[]): Json => Object.fromEntries(entries.flatMap((e) => (e?.path.startsWith("used/") && e.conflictOf ? [[e.path, e.conflictOf.path]] : [])));
      return [of(all.entries), of(page.changes.flatMap((c: ChangeRecord) => c.items.map((it) => it.entry)))];
    };
    expect(await origins(["used"]), "inside the project it is said").toEqual([{ [own]: "used/f" }, {}]);
    const [all, page] = await origins(null);
    expect(Object.values(all!).sort(), "a computer hears it").toEqual(["secret/deep/plan", "secret/plan", "used/f"]);
    expect(Object.values(page!).sort()).toEqual(["secret/deep/plan", "secret/plan"]);
  });

  it("each delete of a folder above a project comes, and no other one beside it", async () => {
    await commit([mkdir("work/api"), mkdir("work/other"), ...(await files(".gitignore"))]);
    const since = await commit([mkdir("top")]);
    await commit([remove("work/other")]);
    await commit([remove("work")]);
    await commit([remove("top")]);
    expect(said(await feed(["work/api"], { since })).map((c) => c.sort())).toEqual([["delete work", "delete work/api"]]);
    // Something else in the place of the folder above: its deletes come, and the file itself does not.
    const again = await commit([mkdir("work/api")]);
    await commit([remove("work")]);
    await commit(await files("work"));
    expect(said(await feed(["work/api"], { since: again })).flat().sort()).toEqual(["delete work", "delete work/api"]);
  });

  it("a page ends with the delete of a project's folder: what takes its place is asked for with the list as it is then", async () => {
    const move = (from: string, to: string): Json => ({ op: "move", from, to, base: { any: true }, toBase: { absent: true } });
    for (const [list, change, ends] of [
      [["app"], remove("app"), true],
      [["app"], move("app", "store"), true],
      [["App"], remove("app"), true],
      [["work/api"], remove("work"), true],
      [["loose"], remove("loose"), true],
      [["app"], remove("app/src"), false],
      [["work/api"], remove("work/.gitignore"), false],
      [["other"], remove("app"), false],
      [[""], remove("app"), false],
      [null, remove("app"), false],
    ] as [string[] | null, Json, boolean][]) {
      const what = JSON.stringify([list, change]);
      const since = await commit(await files("app/src/f", "work/.gitignore", "work/api/f", "loose", "other/f"));
      const at = await commit([change]);
      const end = await commit(await filesOf("new\n", "app/new", "work/api/new", "loose", "other/new"));
      const puts = (p: Json): boolean => said(p).flat().some((c) => c.startsWith("put"));
      const page = await feed(list, { since });
      expect([page.head, page.nextSince, page.hasMore, puts(page)], what).toEqual(ends ? [end, at, true, false] : [end, end, false, true]);
      if (!ends) continue;
      expect(said(page).flat(), what).toContain(`delete ${change.path ?? change.from}`);
      expect(await feed([], { since: at }), "the list is without it").toEqual({ head: end, changes: [], nextSince: end, hasMore: false });
      expect(puts(await feed(list, { since: at })), "it is still on the list").toBe(true);
    }
  });

  it("compact counts only what is for the server", async () => {
    const put = async (...paths: string[]) => commit(await files(...paths), { message: paths.join() });
    await put("used/f", "other/f");
    await commit([remove("used/f")]);
    await commit([remove("other/f")]);
    await put("used/f");
    await put("other/f");
    const page = await feed(["used"], { compact: 1 });
    expect(page).toMatchObject({ nextSince: 5, hasMore: false });
    expect(page.changes.map((c: Json) => c.seq)).toEqual([1, 4]);
    expect(said(page)).toEqual([["mkdir used"], ["put used/f"]]);
  });

  it("the names of a project that is not used are in no answer, page by page", async () => {
    const mark = "zebra-orchid";
    await commit([...(await files(`${mark}/src/a`, `plain/${mark}.txt`, "plain/.git/HEAD", `plain/.git/refs/heads/${mark}`, `${mark}.md`, "work/api/f", `work/${mark}/f`)), mkdir(`work/${mark}/deep`)], { message: `add ${mark}` });
    await commit([mkdir("work/api/x"), mkdir(`${mark}/y`)], { message: mark });
    await commit([{ op: "move", from: `work/${mark}`, to: "work/api/in", base: { any: true }, toBase: { absent: true } }], {}, { cookie: web.cookie });
    await commit([remove(mark), remove("plain")]);
    const answers = async (list: string[] | null): Promise<string> => {
      let text = "";
      for (let cursor: string | null = ""; cursor !== null; ) {
        const page = await index(list, { limit: 1, cursor });
        text += JSON.stringify(page);
        cursor = page.nextCursor;
      }
      for (const compact of [0, 1]) {
        for (let since = 0, more = true; more; ) {
          const page = await feed(list, { since, limit: 1, compact });
          text += JSON.stringify(page);
          ({ nextSince: since, hasMore: more } = page);
        }
      }
      return text;
    };
    expect(await answers(["work/api"])).not.toContain(mark);
    expect(await answers(["work/api"])).toContain("work/api/in/deep");
    expect(await answers(null), "the same search finds it in the whole").toContain(mark);
  });
});

it("a list that is none is refused", async () => {
  const wrong = ["", "work", "{}", "null", '"a"', "[1]", '["a", null]', '["/a"]', '["a/"]', '["../a"]', '["a//b"]', '["a\\\\b"]', '["a"', JSON.stringify(["x".repeat(300)]), JSON.stringify(Array.from({ length: 1000 }, (_, i) => `p${i}`))];
  const long = JSON.stringify(Array.from({ length: 45 }, (_, i) => `${i}`.padEnd(194, "x")));
  expect(encodeURIComponent(long).length).toBeGreaterThan(9000);
  for (const text of [...wrong, long]) {
    for (const path of ["index?", "changes?since=0&"]) {
      const { details } = await fails(call("GET", `/v1/ns/${ns}/${path}within=${encodeURIComponent(text)}`, laptop), 422, "invalid_request");
      expect(details.field, text.slice(0, 40)).toBe("within");
    }
  }
  // As long as it may be, it comes through the Worker with a prefix and a cursor.
  const list = Array.from({ length: 40 }, (_, i) => `${i}`.padEnd(190, "x"));
  expect((await index(list, { prefix: "é".repeat(120), cursor: "é".repeat(120) })).entries).toEqual([]);
});

describe("the list in a server's report", () => {
  const long = Array.from({ length: 200 }, (_, i) => `team/project-${String(i).padStart(3, "0")}`);

  it("is checked, sorted, kept in the row and never with the connection; a computer has none", async () => {
    const box = await addServer("gpu-box");
    const id = box.device.deviceId;
    const peer = await connect(box);
    const list = async (projects: unknown): Promise<unknown> => {
      await report(peer, level({ projects }));
      const { list, row, socket } = await kept(id);
      expect(row).toEqual(list);
      expect(socket.sync[0].ns).toBe(ns);
      expect(JSON.stringify(socket)).not.toContain("projects");
      return list;
    };
    expect(await list(["work/b", "é", "a", "work/b"])).toEqual(["a", "work/b", "é"]);
    expect(await list([])).toEqual([]);
    expect(await list([5, null, "/a", "a/../b", "ok"])).toEqual(["ok"]);
    expect(await list("a"), "a wrong field is left out").toBeUndefined();
    expect(await list([""])).toEqual([""]);
    const cut = (await list(Array.from({ length: 3000 }, (_, i) => `p${10_000 + i}`))) as string[];
    expect(encodeURIComponent(JSON.stringify(cut)).length).toBeLessThanOrEqual(DEFAULTS.serverProjectsMaxChars);
    expect(encodeURIComponent(JSON.stringify([...cut, "p10000"])).length).toBeGreaterThan(DEFAULTS.serverProjectsMaxChars);
    // A new device says it as the contract's example does, and nobody reads it from the device.
    await report(peer, ...example.status.sync.namespaces.map((n, i) => (i === 0 ? { ...n, namespace: ns } : n)));
    expect((await kept(id)).list).toEqual(["lunafold", "work/api", "work/runs"]);
    for (const path of ["/v1/devices", "/v1/status"]) expect(await (await call("GET", path, { cookie: web.cookie })).text()).not.toContain("work/runs");

    const mac = (await device(dep.laptop.token, "laptop")).peer;
    await report(mac, level({ projects: ["a"] }));
    expect((await kept(dep.laptop.device.deviceId)).list).toBeUndefined();
  });

  it("another list is stored at once and told to the pages, the same one costs no row and no word", async () => {
    const box = await addServer("gpu-box");
    const id = box.device.deviceId;
    const peer = await connect(box);
    await commit([...(await files("team/project-007/.git/HEAD", "team/project-300/.git/HEAD"))]);
    const page = (await viewer(web.cookie, ["sessions"])).peer;
    await received(page, "projects.changed");
    const rows = await inside((app) => {
      const count = { device: 0 };
      const run = app.db.run.bind(app.db);
      app.db.run = ((q: string, ...args: never[]) => (q.includes("INTO device ") && count.device++, run(q, ...args))) as typeof app.db.run;
      return count;
    });
    /** The rows of devices that a report cost, and what a page then hears of the two projects. */
    const after = async (...namespaces: Json[]): Promise<unknown[]> => {
      const before = rows.device;
      await report(peer, ...namespaces);
      const told = (await received(page, "projects.changed")).map((m) => {
        expectFits(m.projects[0], "Project", "files-api.json");
        return Object.fromEntries(m.projects.map((p: Json) => [p.root, p.servers.length]));
      });
      return [rows.device - before, ...told];
    };
    expect(await after(level({ projects: [] })), "it says something for the first time").toEqual([1, { "": 0, "team/project-007": 0, "team/project-300": 0 }]);
    expect(await after(level({ projects: long }))).toEqual([1, { "": 0, "team/project-007": 1, "team/project-300": 0 }]);
    expect(await after(level({ projects: long }))).toEqual([0]);
    expect(await after(level({ projects: [...long].reverse() })), "the order is no news").toEqual([0]);
    expect(await after(level({ projects: [...long, "team/project-300"] }))).toEqual([1, { "": 0, "team/project-007": 1, "team/project-300": 1 }]);
    // Another space, and one that the hub does not have, change nothing here.
    const list = [...long, "team/project-300"];
    expect(await after(level({ projects: list }), level({ projects: ["x"] }, "spc_01m5aksdy83s8z8vrksxg7ecky"))).toEqual([1]);
    expect(await inside((app) => app.db.all("SELECT ns FROM proj"))).toHaveLength(1);
    // A server that starts says nothing of the space before its file sync has begun: what it had there is still there.
    expect(await after(), "another state, and no word of the projects").toEqual([1]);
    expect(await after()).toEqual([0]);
    expect(await after(level({ projects: list }))).toEqual([1]);
    // A server that is removed goes from the list of the pages too.
    await after(level({ projects: long }));
    await ok(call("DELETE", `/v1/devices/${id}`, { token: dep.admin.token }), 204);
    const gone = await received(page, "projects.changed");
    expect(gone.map((m) => m.projects.flatMap((p: Json) => p.servers))).toEqual([[]]);
  });

  it("the hub sleeps after it, with room at the connection and without: the list is the same", async () => {
    const box = await addServer("gpu-box");
    const id = box.device.deviceId;
    const peer = await connect(box);
    await commit(await files("team/project-007/.git/HEAD", "other/.git/HEAD"));
    const many = Array.from({ length: 150 }, (_, i) => level({}, `agt_a${String(i).padStart(28, "b")}`));
    for (const [room, more] of [[true, []], [false, many]] as const) {
      await report(peer, level({ projects: long }), ...more);
      await report(peer, level({ projects: long, pendingUploads: 3, oldestPendingAt: 5, state: "syncing" }), ...more); // counts alone: only the connection has them
      const before = await servers();
      expect(before).toEqual({ "": [], "team/project-007": [id], other: [] });
      await evictDurableObject(stub());
      const { list, socket } = await kept(id);
      expect(socket.sync !== undefined, "there is room").toBe(room);
      expect(list).toEqual(long);
      expect(await servers()).toEqual(before);
      expect(await inside((app) => app.devices.get(id)!.sync!.namespaces[0]!.up)).toBe(room ? 3 : 0);
    }
    // The next report says the same: a page hears nothing of it.
    const page = (await viewer(web.cookie, ["sessions"])).peer;
    await received(page, "projects.changed");
    await report(peer, level({ projects: long }));
    expect(await received(page, "projects.changed")).toEqual([]);
    // It is off, and the hub sleeps again: it keeps its projects.
    peer.close();
    await expect.poll(() => inside((app) => app.hub.connected(id)), { timeout: 10_000 }).toBe(false);
    await evictDurableObject(stub());
    expect(await servers()).toEqual({ "": [], "team/project-007": [id], other: [] });
  });
});

describe("a server that starts again", () => {
  it("names no space at first: the hub keeps its projects, and takes nothing there for in sync", async () => {
    const box = await addServer("gpu-box");
    const id = box.device.deviceId;
    await commit(await files("app/.git/HEAD", "other/.git/HEAD"));
    const inSync = async (): Promise<string> => (await ok(call("GET", "/v1/devices", { cookie: web.cookie }))).devices.find((d: Json) => d.deviceId === id).fileSync.state;
    const off = async (peer: Peer): Promise<void> => {
      peer.close();
      await expect.poll(() => inside((app) => app.hub.connected(id)), { timeout: 10_000 }).toBe(false);
    };
    const has = { "": [], app: [id], other: [] };
    let peer = await connect(box);
    await report(peer, level({ appliedSeq: 1, projects: ["app"] }));
    expect([await servers(), await inSync()]).toEqual([has, "in_sync"]);

    await off(peer);
    peer = await connect(box);
    await received(peer, "sync.head");
    await report(peer);
    expect([await servers(), await inSync()]).toEqual([has, "unknown"]);
    await commit([mkdir("app/new")]);
    expect(await received(peer, "sync.head")).toHaveLength(1);
    await report(peer);
    expect(await received(peer, "sync.head"), "it said nothing that one could answer").toEqual([]);
    // It dies there, and the hub sleeps.
    await off(peer);
    await evictDurableObject(stub());
    expect(await servers()).toEqual(has);

    // What it says of the space counts: no project, and no list, which is everything.
    peer = await connect(box);
    await report(peer, level({ projects: [] }));
    expect(await servers()).toEqual({ "": [], app: [], other: [] });
    await report(peer, level());
    expect(await servers()).toEqual({ "": [id], app: [id], other: [id] });
  });
});

describe("the servers of a project", () => {
  it("are those that have it, a part of it or all around it; one that said nothing is not named, and no server hears it", async () => {
    await commit([
      ...(await files("app/.git/HEAD", "app/lib/.git/HEAD", "app/.git/worktrees/fix/HEAD", "group/one/.git/HEAD", "group/two/.git/HEAD", "Shop/.git/HEAD", "app2/.git/HEAD")),
    ]);
    const [all, some, none, silent] = [await addServer("all"), await addServer("some"), await addServer("none"), await addServer("silent")];
    const name = new Map([all, some, none, silent].map((s) => [s.device.deviceId, s.device.name]));
    const named = async (who?: Who): Promise<Json> => Object.fromEntries(Object.entries<string[]>(await servers(who)).map(([root, ids]) => [root, ids.map((x) => name.get(x)).join()]));
    const empty = { "": "", app: "", "app/lib": "", app2: "", "group/one": "", "group/two": "", Shop: "" };
    expect(await named()).toEqual(empty);
    const peers = { all: await connect(all), some: await connect(some), none: await connect(none), silent: await connect(silent) };
    expect(await named(), "a connection alone says nothing").toEqual(empty);
    await report(peers.all, level());
    await report(peers.none, level({ projects: [] }));
    await report(peers.silent); // it does not name this space

    // `app` with the project in it; a folder with two projects; a name in another case.
    await report(peers.some, level({ projects: ["app", "group", "shop"] }));
    const both = "all,some";
    expect(await named()).toEqual({ "": "all", app: both, "app/lib": both, app2: "all", "group/one": both, "group/two": both, Shop: both });
    // A part of a project: the inner one alone, and a folder of another one.
    await report(peers.some, level({ projects: ["app/lib", "group/two/data"] }));
    expect(await named()).toEqual({ "": "all", app: both, "app/lib": both, app2: "all", "group/one": "all", "group/two": both, Shop: "all" });
    // The linked folder itself is one of the projects, with the files that lie loose in it: a server has it only whole.
    await report(peers.some, level({ projects: ["result.txt"] }));
    expect(await named()).toEqual(Object.fromEntries(Object.keys(empty).map((root) => [root, "all"])));
    await report(peers.some, level({ projects: [""] }));
    expect(await named()).toEqual(Object.fromEntries(Object.keys(empty).map((root) => [root, both])));
    await report(peers.some, level({ projects: ["app/lib", "group/two/data"] }));

    const { projects } = await ok(call("GET", "/v1/projects", { token: all.token }));
    expect(projects).toHaveLength(7);
    for (const p of projects) expect(p).not.toHaveProperty("servers");
    expect(await named(laptop)).toEqual(await named());
    expect(await named({ token: dep.admin.token })).toEqual(await named());

    await ok(call("DELETE", `/v1/devices/${all.device.deviceId}`, { token: dep.admin.token }), 204);
    expect(await named()).toEqual({ ...empty, app: "some", "app/lib": "some", "group/two": "some" });
  });

  it("a worktree and a folder where a session ran have their own", async () => {
    await commit([...(await files("app/.git/HEAD", "app/.git/worktrees/fix/HEAD")), ...(await filesOf("gitdir: /home/me/dev/app/.git/worktrees/fix\n", "fix/.git"))]);
    const box = await addServer("gpu-box");
    const peer = await connect(box);
    const id = box.device.deviceId;
    await expect.poll(async () => Object.keys(await servers()).sort(), { timeout: 10_000 }).toEqual(["", "app", "fix"]);
    await report(peer, level({ projects: ["app"] }));
    expect(await servers()).toEqual({ "": [], app: [id], fix: [] });
    await report(peer, level({ projects: ["app", "fix"] }));
    expect(await servers()).toEqual({ "": [], app: [id], fix: [id] });
  });
});
