// Signed changes at the real hub (state.md §18.2, §18.6, §18.8, files-api.md §8.10): what it keeps and gives out as it
// came, and each thing that it refuses. Two computers and a server.
import { env, exports } from "cloudflare:workers";
import { beforeAll, beforeEach, describe, expect, it } from "vitest";
import { changeBytes, DEFAULTS, type ChangeSigned, type MachineList } from "../../contracts/ts/src/index.ts";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import type { Control } from "../src/control/control.ts";
import type { App } from "../src/control/app.ts";
import { takeUnsigned } from "../src/control/files/signed.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { fromBase64url } from "../src/lib/crypto.ts";
import { runInDurableObject } from "cloudflare:test";
import { bootstrap, call, fails, key, ok, ORIGIN, stepUp, webLogin, type Json, type Web, type Who } from "./helpers/client.ts";
import { joinComputer } from "./helpers/join.ts";
import { deleteOf, fileOf, folderOf, linkOf, listOf, machine, Signer } from "./helpers/signed-changes.ts";

declare global {
  interface ImportMeta {
    glob<T>(pattern: string, options: { eager: true; query: "?raw"; import: "default" }): Record<string, T>;
  }
}

const withApp = <T>(fn: (app: App) => T | Promise<T>): Promise<T> => runInDurableObject(env.CONTROL.getByName("control"), (c: Control) => fn((c as unknown as { app: App }).app)) as Promise<T>;

let workspace = "";
let space = "";
let web: Web;
let list: MachineList;
let admin = "";
let n = 0;
const who: Record<"mac" | "air" | "gpu", Who> = { mac: {}, air: {}, gpu: {} };
const by = {} as Record<"mac" | "air" | "gpu", Signer>;

/** The list, but the server has no files on it. */
const noFiles = (): MachineList => ({ ...list, n: 2, machines: list.machines.map((m) => (m.id === by.gpu.id ? machine(by.gpu, "server") : m)) });
const use = (l: MachineList | null) => withApp((app) => void (app.trustList = () => l));
const commit = (w: Who, changes: Json[], more: Json = {}) => call("POST", `/v1/ns/${space}/commit`, w, { idempotencyKey: key(++n), changes, ...more });
const get = (path: string, w: Who = who.air) => ok(call("GET", `/v1/ns/${space}/${path}`, w));
const entry = (path: string): Promise<Json> => get(`entry?chunks=1&path=${encodeURIComponent(path)}`);
const head = () => withApp((app) => app.files.nsRow(space)!.head_seq);
const index = (query: string) => get(`index?${query}`);
const feed = (since: number) => get(`changes?since=${since}`);

type Name = keyof typeof by;
/** Signs and sends one change; what the hub answers of it. */
async function send(name: Name, c: Json, before = 0, stamp?: number, there?: Json | null): Promise<Json> {
  const change = await by[name].change(space, c, before, stamp, there);
  const { seq, results } = await ok(commit(who[name], [change]));
  return { seq, signed: change.signed, entry: results[0].entry };
}
const file = async (path: string, text = path, base?: Json, more?: Json) => fileOf(who.mac, path, text, base, more);

/** What each machine does with it: over the workspace and the place that it knows itself. */
async function good(s: ChangeSigned, path: string, e: Json | null): Promise<boolean> {
  const day = Object.values(by).find((m) => m.id === s.by)!.day;
  const k = await crypto.subtle.importKey("raw", fromBase64url(day) as Uint8Array<ArrayBuffer>, { name: "Ed25519" }, false, ["verify"]);
  const parts = { namespace: space, path, kind: e?.kind ?? "gone", before: s.before, stamp: s.stamp, content: e?.contentId ?? "", exec: e?.exec ?? false, mtimeMs: e?.mtimeMs ?? 0, bytesFrom: e?.bytesFrom ?? "", override: e?.neverSyncOverride === true, result: e?.result === true, cut: e?.cut === true, wal: e?.wal === true };
  return crypto.subtle.verify({ name: "Ed25519" }, k, fromBase64url(s.sig) as Uint8Array<ArrayBuffer>, changeBytes(workspace, s, parts));
}

/** Refused, and the hub is as it was. */
async function refused(answer: () => Promise<Response>, status: number, code: string, details?: Json): Promise<Json> {
  const was = await head();
  const e = await fails(answer(), status, code);
  if (details !== undefined) expect(e.details).toMatchObject(details);
  expect(await head()).toBe(was);
  return e;
}

beforeAll(async () => {
  setProviderFactory(() => new FakeMachineProvider("fly", "paid"));
  const dep = await bootstrap("fly");
  [workspace, space, admin] = [dep.deploymentId, dep.space.spaceId, dep.admin.token];
  web = await webLogin(dep.admin.token);
  const air = await joinComputer(web, "Air");
  const { code } = await ok(call("POST", "/v1/enrollment-codes", { token: dep.admin.token }, { kind: "machine", name: "gpu" }), 201);
  const gpu = await ok(call("POST", "/v1/enroll", {}, { code, appVersion: "0.1.3", os: "linux", arch: "amd64" }), 201);
  const devices = { mac: { device: dep.laptop.device, token: dep.laptop.token }, air, gpu };
  for (const [name, d] of Object.entries(devices) as [Name, Json][]) {
    who[name] = { token: d.token };
    by[name] = await Signer.make(d.device.deviceId, workspace);
  }
  list = listOf(1, space, [machine(by.mac, "computer"), machine(by.air, "computer"), machine(by.gpu, "server", "all")]);
});
beforeEach(() => use(list));

describe("what was signed goes to the readers as it came", () => {
  it("a file, a link, a folder and two results, in the index, the feed, one entry and the history", async () => {
    const from = await head();
    // A time after the hub's own, and a writer who names itself: the hub changed both before there were signatures.
    const f = await send("mac", await file("a.txt", "a", undefined, { mtimeMs: Date.now() + 10 * 86_400_000, bytesFrom: by.mac.id, exec: true }));
    const l = await send("mac", await linkOf("a-link", "a.txt"));
    const d = await send("gpu", folderOf("a-dir"));
    const r = await send("gpu", await file("a-result.pt", "r", undefined, { result: true }));
    const half = await send("gpu", await file("half-a-result.pt", "h", undefined, { result: true, cut: true })); // DECISIONS.md D-1600
    const { entries, gone } = await index("prefix=");
    expect(gone).toBeUndefined();
    const items = (await feed(from)).changes.flatMap((c: Json) => c.items);
    for (const [path, { signed }] of [["a.txt", f], ["a-link", l], ["a-dir", d], ["a-result.pt", r], ["half-a-result.pt", half]] as [string, Json][]) {
      const e = entries.find((x: Json) => x.path === path);
      expect(e.signed).toEqual(signed);
      expect(await good(e.signed, path, e)).toBe(true);
      expect((await entry(path)).signed).toEqual(signed);
      expect(items.find((x: Json) => x.path === path).entry).toEqual(e);
      expect((await get(`history?path=${path}`)).versions[0].entry.signed).toEqual(signed);
    }
  });

  it("the newest signed delete of a path, in the feed, the index and the history", async () => {
    const made = await send("mac", await file("b.txt"));
    const from = await head();
    const gone = await send("air", deleteOf("b.txt", made.seq), made.signed.stamp);
    const item = (await feed(from)).changes[0].items[0];
    expect(item).toEqual({ path: "b.txt", op: "delete", entry: null, movedFrom: null, signed: gone.signed });
    expect(await good(item.signed, "b.txt", null)).toBe(true);
    expect((await index("prefix=b.txt")).gone).toEqual([{ path: "b.txt", signed: gone.signed }]);
    expect((await get("history?path=b.txt")).versions[0]).toMatchObject({ op: "delete", signed: gone.signed });
    expect((await get("deleted?prefix=b.txt")).items[0].signed).toEqual(gone.signed);
    // Something is there again: no delete of it goes out, and the next one takes the place of the first.
    const again = await send("mac", await file("b.txt", "again"), gone.signed.stamp);
    expect((await index("prefix=b.txt")).gone).toBeUndefined();
    const last = await send("mac", deleteOf("b.txt", again.seq), again.signed.stamp);
    expect((await index("prefix=b.txt")).gone).toEqual([{ path: "b.txt", signed: last.signed }]);
    // For good: also when the log is over.
    await withApp((app) => (app.files.log.prune(space, Number.MAX_SAFE_INTEGER), app.files.gone.forget()));
    expect((await index("prefix=b.txt")).gone).toEqual([{ path: "b.txt", signed: last.signed }]);
  });

  it("the delete below an entry of a machine that left, and below no other one", async () => {
    const made = await send("mac", await file("left.txt"));
    const gone = await send("air", deleteOf("left.txt", made.seq), made.signed.stamp);
    const again = await send("gpu", await file("left.txt", "of the server"), gone.signed.stamp);
    const shows = async () => {
      const { entries, gone } = await index("prefix=left.txt");
      return [entries.map((e: Json) => e.signed), gone];
    };
    expect(await shows()).toEqual([[again.signed], undefined]);
    await use({ ...list, n: 2, machines: list.machines.filter((m) => m.id !== by.gpu.id) });
    expect(await shows()).toEqual([[again.signed], [{ path: "left.txt", signed: gone.signed }]]);
    await use(list);
  });

  it("deletes and entries of the index in one order, page by page, also below a folder that is gone", async () => {
    const paths = ["c", "c/a", "c/a/1", "c/a/2", "c/a.txt", "c/b", "c/b/3", "c/z"];
    const isDir = (p: string) => ["c", "c/a", "c/b"].includes(p);
    const signed: Json = {};
    for (const p of paths) signed[p] = await send("mac", isDir(p) ? folderOf(p) : await file(p));
    for (const p of ["c/a/2", "c/a/1", "c/a", "c/z"]) signed[p] = await send("mac", deleteOf(p, signed[p].seq), signed[p].signed.stamp);
    for (const limit of [1, 2, 3, 50]) {
      const [entries, gone, pages]: [string[], string[], string[][]] = [[], [], []];
      let cursor: string | null = "";
      do {
        const page: Json = await index(`prefix=c&limit=${limit}&cursor=${encodeURIComponent(cursor!)}`);
        const both = [...page.entries, ...(page.gone ?? [])].map((x: Json) => x.path);
        expect(both.length).toBeLessThanOrEqual(limit);
        entries.push(...page.entries.map((x: Json) => x.path));
        gone.push(...(page.gone ?? []).map((x: Json) => x.path));
        pages.push(both);
        cursor = page.nextCursor;
      } while (cursor !== null);
      expect(entries).toEqual(["c", "c/a.txt", "c/b", "c/b/3"]);
      expect(gone).toEqual(["c/a", "c/a/1", "c/a/2", "c/z"].sort());
      expect(pages.flat().toSorted()).toEqual([...paths].toSorted());
      for (let i = 1; i < pages.length; i++) expect(pages[i - 1]!.toSorted().at(-1)! < pages[i]!.toSorted()[0]!).toBe(true);
    }
  });

  it("no delete of git's objects is kept", async () => {
    const sub = "g/.git/modules/lib";
    const dirs = ["g", "g/.git", "g/.git/objects", "g/.git/objects/ab", "g/.git/modules", sub, `${sub}/objects`, `${sub}/objects/pack`];
    const kept = ["g/.git/index", `${sub}/HEAD`, `${sub}/objects/pack/multi-pack-index`];
    for (const d of dirs) await send("mac", folderOf(d));
    for (const p of [`g/.git/objects/ab/${"c".repeat(38)}`, `${sub}/objects/pack/pack-${"d".repeat(40)}.idx`, ...kept]) {
      const f = await send("mac", await file(p));
      const from = await head();
      const { signed } = await send("mac", deleteOf(p, f.seq), f.signed.stamp);
      expect((await feed(from)).changes[0].items[0].signed).toEqual(signed);
    }
    expect((await index("prefix=g")).gone.map((x: Json) => x.path)).toEqual(kept);
  });

  it("git's objects have no stamp that a writer could know: over one and its delete go with none", async () => {
    const path = `o/.git/objects/ab/${"c".repeat(38)}`;
    for (const p of ["o", "o/.git", "o/.git/objects", "o/.git/objects/ab"]) await send("mac", folderOf(p));
    const made = await send("mac", await file(path, "one"));
    const over = await send("air", await file(path, "two", { version: made.seq }));
    await send("mac", deleteOf(path, over.seq));
    expect((await index(`prefix=${path}`)).entries).toEqual([]);
  });

  it("a hub from before gets the place for them", async () => {
    await withApp((app) => {
      app.db.run("DROP TABLE gone");
      app.db.run("ALTER TABLE log DROP COLUMN signs");
      app.db.migrate();
      app.files.gone.forget();
    });
    const f = await send("mac", await file("old.txt"));
    const { signed } = await send("mac", deleteOf("old.txt", f.seq), f.signed.stamp);
    expect((await index("prefix=old.txt")).gone).toEqual([{ path: "old.txt", signed }]);
  });
});

describe("refused", () => {
  it("without a signature, whoever sends it", async () => {
    const change = await file("u.txt");
    await refused(() => commit({ cookie: web.cookie }, [change]), 403, "forbidden", { reason: "unsigned" });
    await refused(() => commit(who.mac, [change]), 422, "invalid_request", { field: "changes", reason: "unsigned" });
    await refused(async () => commit(who.mac, [await by.mac.change(space, await file("u1.txt")), change]), 422, "invalid_request", { field: "changes", reason: "unsigned" });
    // A signature that a page has from somewhere does not help it.
    await refused(async () => commit({ cookie: web.cookie }, [await by.mac.change(space, change)]), 403, "forbidden", { reason: "unsigned" });
    const ap = await ok(call("POST", "/v1/app-passwords", { cookie: (await stepUp(web), web.cookie) }, { name: "Finder" }), 201);
    const dav = (await ok(call("GET", "/v1/spaces", who.mac))).spaces[0].davName;
    const was = await head();
    const file1 = `/dav/${encodeURIComponent(dav)}/dav.txt`;
    const put = await exports.default.fetch(new Request(`${ORIGIN}${file1}`, { method: "PUT", body: "x", headers: { Authorization: `Basic ${btoa(`${ap.username ?? "lunafold"}:${ap.password}`)}`, "Content-Length": "1", "CF-Connecting-IP": "192.0.2.10" } }));
    expect(put.status).toBe(404);
    await put.text();
    // The file apps are asleep: no challenge either (webdav.md §13).
    for (const method of ["GET", "PROPFIND", "OPTIONS"]) {
      const res = await exports.default.fetch(new Request(`${ORIGIN}${file1}`, { method, headers: { "CF-Connecting-IP": "192.0.2.10" } }));
      expect([res.status, res.headers.get("WWW-Authenticate"), res.headers.get("DAV"), await res.text()]).toEqual([404, null, null, ""]);
    }
    expect(await head()).toBe(was);
  });

  it("the hub's own restore and purge", async () => {
    const f = await send("mac", await file("r.txt"));
    await send("mac", deleteOf("r.txt", f.seq), f.signed.stamp);
    const restore = (w: Who) => call("POST", `/v1/ns/${space}/restore`, w, { idempotencyKey: key(++n), path: "r.txt", seq: f.seq });
    const purge = (w: Who) => call("POST", `/v1/ns/${space}/purge`, w, { idempotencyKey: key(++n), paths: ["r.txt"] });
    // The list of this file is made up, and the hub's door asks for the one that the hub keeps (auth.md §13.2).
    const door = (l: MachineList | null) => withApp((app) => void Object.assign(app.lists, l === null ? { newest: Object.getPrototypeOf(app.lists).newest } : { newest: () => l }));
    await stepUp(web);
    await door(list);
    try {
      for (const w of [who.mac, who.gpu, { token: admin }]) for (const change of [restore, purge]) await refused(() => change(w), 403, "forbidden", { reason: "list" });
      // A page has `501` where its files sleep (doors.test.ts). Here they are awake, and the wall behind the door says no.
      for (const change of [restore, purge]) await refused(() => change({ cookie: web.cookie }), 403, "forbidden", { reason: "unsigned" });
    } finally {
      await door(null);
    }
    await refused(() => restore(who.mac), 403, "forbidden", { reason: "unsigned" }); // the same wall, without a door
    expect((await get("history?path=r.txt")).versions).toHaveLength(2);
  });

  it("a signature that names another machine", async () => {
    await refused(async () => commit(who.gpu, [await by.mac.change(space, await file("w.txt"))]), 403, "forbidden", { reason: "writer" });
  });

  it("a machine without the right", async () => {
    await use(noFiles());
    await refused(async () => commit(who.gpu, [await by.gpu.change(space, await file("x.txt"))]), 403, "forbidden", { reason: "rights" });
    await use(list);
    await refused(async () => commit(who.gpu, [await by.gpu.change(space, await file(".env", "A=1", undefined, { neverSyncOverride: true }))]), 403, "forbidden", { reason: "rights" });
    const f = await send("mac", await file("x1.txt"));
    await refused(async () => commit(who.gpu, [await by.gpu.change(space, { op: "sign", path: "x1.txt", base: { version: f.seq } }, f.signed.stamp, undefined, f.entry)]), 403, "forbidden", { reason: "rights" });
    // One that was taken off the list, with its token still good.
    await use(listOf(2, space, list.machines.filter((m) => m.id !== by.air.id)));
    await refused(async () => commit(who.air, [await by.air.change(space, await file("x2.txt"))]), 403, "forbidden", { reason: "rights" });
  });

  it("a server's stamp that hardly anybody gets above; a computer may have one", async () => {
    const most = 2 * DEFAULTS.stampClockMaxMs;
    await refused(async () => commit(who.gpu, [await by.gpu.change(space, await file("far.txt"), 0, most + 1)]), 422, "invalid_request", { field: "signed", reason: "stamp" });
    const f = await send("gpu", await file("far.txt"), 0, most);
    await send("mac", await file("far.txt", "two", { version: f.seq }), most, most + 1);
  });

  it("the result of a command stays with its entry as it was signed, and is never beside the yes to a path that never syncs", async () => {
    const f = await send("gpu", await file("model.bin", "m", undefined, { result: true }));
    const e = await entry("model.bin");
    expect(e.result).toBe(true);
    expect(await good(f.signed, "model.bin", e)).toBe(true);
    expect(await good(f.signed, "model.bin", { ...e, result: undefined })).toBe(false);
    const half = await send("gpu", await file("half.bin", "h", undefined, { result: true, cut: true })); // its command was cut off: nobody can take the word away, or add it
    const h = await entry("half.bin");
    expect(h).toMatchObject({ result: true, cut: true });
    expect(await good(half.signed, "half.bin", h)).toBe(true);
    expect(await good(half.signed, "half.bin", { ...h, cut: undefined })).toBe(false);
    expect(await good(f.signed, "model.bin", { ...e, cut: true })).toBe(false);
    const pair = await send("mac", await file("app.db", "d", undefined, { wal: true })); // a database that went up with its -wal
    const d = await entry("app.db");
    expect(d.wal).toBe(true);
    expect(await good(pair.signed, "app.db", d)).toBe(true);
    expect(await good(pair.signed, "app.db", { ...d, wal: undefined })).toBe(false);
    await refused(async () => commit(who.mac, [await by.mac.change(space, await file("x.db", "x", undefined, { wal: false }))]), 422, "invalid_request", { reason: "only_true" });
    for (const more of [{ result: false }, { result: true, neverSyncOverride: true }]) await refused(async () => commit(who.mac, [await by.mac.change(space, await file("x.bin", "x", undefined, more))]), 422, "invalid_request", { reason: "only_true" });
  });

  it("a path that never syncs, when the change itself does not say so", async () => {
    const f = await send("mac", await file("id_rsa", "x", undefined, { neverSyncOverride: true }));
    await refused(async () => commit(who.gpu, [await by.gpu.change(space, await file("id_rsa", "y", { version: f.seq }), f.signed.stamp)]), 422, "never_synced_path");
  });

  it("a change that names more than one path", async () => {
    const d = await send("mac", folderOf("m"));
    const f = await send("mac", await file("m/1.txt"));
    for (const c of [{ op: "move", from: "m", to: "m2", base: { version: d.seq } }, { op: "copy", from: "m", to: "m2", base: { version: d.seq } }]) {
      await refused(() => commit(who.mac, [c]), 422, "invalid_request", { field: "changes", reason: "unsigned" });
    }
    await refused(async () => commit(who.mac, [await by.mac.change(space, { ...deleteOf("m", d.seq), recursive: true }, d.signed.stamp)]), 422, "invalid_request", { field: "changes", reason: "unsigned" });
    await refused(async () => commit(who.mac, [await by.mac.change(space, deleteOf("m", d.seq), d.signed.stamp)]), 409, "dir_not_empty");
    expect((await entry("m/1.txt")).version).toBe(f.seq);
  });

  it("a format or a key number that this hub does not know, and one that is none", async () => {
    const c = await by.mac.change(space, await file("f.txt"));
    for (const more of [{ format: 2 }, { key: 1 }]) await refused(() => commit(who.mac, [{ ...c, signed: { ...c.signed, ...more } }]), 501, "not_supported", { capability: "signed" });
    for (const more of [{ sig: "x" }, { stamp: 1.5 }, { list: -1 }, { chain: undefined }, { chain: "7" }, { by: "recovery" }]) await refused(() => commit(who.mac, [{ ...c, signed: { ...c.signed, ...more } }]), 422, "invalid_request", { reason: "shape" });
  });

  it("a stamp that is not above the one before it", async () => {
    await refused(async () => commit(who.mac, [await by.mac.change(space, await file("s.txt"), 50, 50)]), 422, "invalid_request", { field: "signed", reason: "stamp" });
  });

  it("git's objects have no stamp of before: only the exact state counts for them", async () => {
    const path = `repo/.git/objects/ab/${"c".repeat(38)}`;
    for (const dir of ["repo", "repo/.git", "repo/.git/objects", "repo/.git/objects/ab"]) await send("mac", folderOf(dir));
    const f = await send("mac", await file(path, "one"));
    await send("air", await file(path, "one", { version: f.seq }));
    await refused(async () => commit(who.air, [await by.air.change(space, await file(path, "one", { version: f.seq }))]), 409, "conflict");
  });

  it("a writer that has not seen what is there, with the entry or the delete in the answer", async () => {
    const f = await send("mac", await file("k.txt", "one"));
    const next = await file("k.txt", "two", { version: f.seq });
    const no = await refused(async () => commit(who.air, [await by.air.change(space, next, f.signed.stamp - 1)]), 409, "conflict");
    expect(no.details.conflicts).toHaveLength(1);
    expect(no.details.conflicts[0].current.signed).toEqual(f.signed);
    expect(no.details.conflicts[0].gone).toBeUndefined();
    // At least that one: a machine can know a newer one than a hub whose storage went back.
    const g = await send("air", next, f.signed.stamp + 5);
    const gone = await send("mac", deleteOf("k.txt", g.seq), g.signed.stamp);
    const back = await file("k.txt", "three");
    const late = await refused(async () => commit(who.air, [await by.air.change(space, back, g.signed.stamp)]), 409, "conflict");
    expect(late.details.conflicts[0]).toMatchObject({ path: "k.txt", current: null, gone: { path: "k.txt", signed: gone.signed } });
    await refused(async () => commit(who.air, [await by.air.change(space, { ...back, base: { any: true } }, g.signed.stamp)]), 409, "conflict");
    await send("air", back, gone.signed.stamp);
  });

  it("the exact state too: two that write at one time", async () => {
    const f = await send("mac", await file("t.txt", "one"));
    await send("mac", await file("t.txt", "two", { version: f.seq }), f.signed.stamp);
    const far = f.signed.stamp + 1_000_000;
    await refused(async () => commit(who.air, [await by.air.change(space, await file("t.txt", "three", { version: f.seq }), far)]), 409, "conflict");
  });

  it("a copy beside a conflict, which would have a signature for another path", async () => {
    const f = await send("mac", await file("o.txt", "one"));
    await refused(async () => commit(who.air, [await by.air.change(space, await file("o.txt", "two"), f.signed.stamp)], { options: { onConflict: "conflict_copy" } }), 409, "conflict");
  });

  it("what a server without the files asks for", async () => {
    const f = await send("mac", await file("q.txt"));
    const { sha256 } = (await entry("q.txt")).chunks[0];
    for (const path of ["index?prefix=", "changes?since=" + f.seq, "entry?path=q.txt", "entries?path=", "history?path=q.txt", "deleted", "file?path=q.txt"]) {
      await use(list);
      const has = await call("GET", `/v1/ns/${space}/${path}`, who.gpu);
      expect([path, has.status, (await has.text()).length > 0]).toEqual([path, 200, true]);
      await use(noFiles());
      await refused(() => call("GET", `/v1/ns/${space}/${path}`, who.gpu), 403, "forbidden", { reason: "rights" });
    }
    await refused(() => call("GET", `/v1/blobs/${sha256}`, who.gpu), 403, "forbidden", { reason: "rights" });
    await refused(() => call("POST", "/v1/blobs/batch-get", who.gpu, { sha256s: [sha256] }), 403, "forbidden", { reason: "rights" });
    await refused(() => call("POST", "/v1/blobs/missing", who.gpu, { sha256s: [sha256] }), 403, "forbidden", { reason: "rights" });
    // A computer that waits for its yes may read (trust.md §15.1), and the page shows what the hub has.
    await use(listOf(2, space, list.machines.filter((m) => m.id !== by.air.id)));
    expect((await get("entry?path=q.txt")).version).toBe(f.seq);
    expect((await get("entry?path=q.txt", { cookie: web.cookie })).version).toBe(f.seq);
  });
});

describe("what no machine would use locks no path", () => {
  /** `there` stands at a path with a far stamp, and a computer that knows nothing of it writes over it. */
  const free = async (path: string) => {
    const { version } = await entry(path);
    const next = await send("mac", await file(path, "mine", { version }), 0, 1000);
    expect((await get(`history?path=${path}`)).versions).toHaveLength(2);
    return next;
  };

  it("a change of a machine that left the list, or lost the files", async () => {
    const far = Date.now() + 1_000_000;
    await send("gpu", await file("l1.txt"), 0, far);
    await send("gpu", await file("l2.txt"), 0, far);
    const f = await send("mac", await file("l3.txt"));
    await send("gpu", deleteOf("l3.txt", f.seq), f.signed.stamp, far);
    await refused(async () => commit(who.mac, [await by.mac.change(space, await file("l3.txt"), f.signed.stamp)]), 409, "conflict");
    await use({ ...list, machines: list.machines.filter((m) => m.id !== by.gpu.id) });
    await free("l1.txt");
    await send("mac", await file("l3.txt"), f.signed.stamp);
    await use(noFiles());
    await free("l2.txt");
  });

  it("a stamp of a removed computer that nobody gets above", async () => {
    const most = Number.MAX_SAFE_INTEGER;
    const f = await send("air", await file("l6.txt"), 0, most);
    const other = await file("l6.txt", "mine", { version: f.seq });
    await refused(async () => commit(who.mac, [await by.mac.change(space, other, 0, 1000)]), 409, "conflict");
    await use({ ...list, machines: list.machines.filter((m) => m.id !== by.air.id) });
    await send("mac", other, 0, 1000);
  });

  it("one with a signature that is not good, and one without", async () => {
    const far = Date.now() + 1_000_000;
    const c = await by.air.change(space, await file("l4.txt"), 0, far);
    await ok(commit(who.air, [{ ...c, mtimeMs: 9 }]));
    await free("l4.txt");
    await use(null);
    await ok(commit(who.air, [await file("l5.txt")]));
    await use(list);
    await free("l5.txt");
  });
});

describe("signed again", () => {
  it("the entry keeps its version, its text and its history, and the feed says it", async () => {
    const f = await send("gpu", await file("again.txt", "one", undefined, { exec: true }));
    const from = await head();
    const was = await entry("again.txt");
    const files = await withApp((app) => app.files.nsRow(space)!.tracked_files);
    // No lock is about it.
    const lock = await ok(call("POST", `/v1/ns/${space}/locks`, who.air, { path: "again.txt", reason: "user" }), 201);
    const s = await send("mac", { op: "sign", path: "again.txt", base: { version: f.seq } }, f.signed.stamp, undefined, was);
    await ok(call("DELETE", `/v1/ns/${space}/locks/${lock.lockId}`, who.air), 204);
    const now = await entry("again.txt");
    expect(now).toEqual({ ...was, signed: s.signed });
    expect(await good(now.signed, "again.txt", now)).toBe(true);
    const { changes } = await feed(from);
    expect(changes).toHaveLength(1);
    expect(changes[0].items).toEqual([{ path: "again.txt", op: "put", entry: now, movedFrom: null }]);
    expect(changes[0].seq).toBeGreaterThan(now.version);
    expect((await get("history?path=again.txt")).versions).toHaveLength(1);
    expect(await withApp((app) => app.files.nsRow(space)!.tracked_files)).toBe(files);
    // The next change goes by the new stamp.
    const next = await file("again.txt", "two", { version: f.seq });
    await refused(async () => commit(who.air, [await by.air.change(space, next, f.signed.stamp)]), 409, "conflict");
    await send("air", next, s.signed.stamp);
    expect((await get("history?path=again.txt")).versions).toHaveLength(2);
  });

  it("a delete, and nothing where nothing was", async () => {
    const f = await send("gpu", await file("again2.txt"));
    const d = await send("gpu", deleteOf("again2.txt", f.seq), f.signed.stamp);
    const from = await head();
    const s = await send("mac", { op: "sign", path: "again2.txt", base: { absent: true } }, d.signed.stamp, undefined, null);
    expect((await index("prefix=again2.txt")).gone).toEqual([{ path: "again2.txt", signed: s.signed }]);
    expect((await feed(from)).changes[0].items).toEqual([{ path: "again2.txt", op: "delete", entry: null, movedFrom: null, signed: s.signed }]);
    await refused(async () => commit(who.mac, [await by.mac.change(space, { op: "sign", path: "never.txt", base: { absent: true } }, 0, undefined, null)]), 404, "not_found");
    await refused(async () => commit(who.mac, [await by.mac.change(space, { op: "sign", path: "again2.txt", base: { version: f.seq } }, s.signed.stamp, undefined, null)]), 409, "conflict");
  });

  it("many versions stay when a path is signed again and again", async () => {
    const f = await send("mac", await file("again3.txt"));
    let last = f;
    const before = await withApp((app) => app.files.log.history(space, "again3.txt", Number.MAX_SAFE_INTEGER, 50));
    for (let i = 0; i < 5; i++) last = await send("mac", { op: "sign", path: "again3.txt", base: { version: f.seq } }, last.signed.stamp, undefined, f.entry);
    expect(await withApp((app) => app.files.log.history(space, "again3.txt", Number.MAX_SAFE_INTEGER, 50))).toEqual(before);
  });

  it("it waits when only the reserve of the day is left", async () => {
    const f = await send("mac", await file("again4.txt"));
    const spent = await withApp((app) => app.quota.spent);
    const left = DEFAULTS.doWaitReservePercent;
    await withApp((app) => void (app.quota.spent = () => ({ percent: 100 - left, quota: "doRowsWrittenPerDay" })));
    try {
      await refused(async () => commit(who.mac, [await by.mac.change(space, { op: "sign", path: "again4.txt", base: { version: f.seq } }, f.signed.stamp, undefined, f.entry)]), 503, "platform_quota_exceeded");
      await send("mac", await file("again5.txt"));
    } finally {
      await withApp((app) => void (app.quota.spent = spent));
    }
  });
});

describe("many deletes", () => {
  it("those of a computer go through, since it asked before it signed; those of a server wait, and go as they came", async () => {
    const count = DEFAULTS.massDeleteMinFiles + 30;
    const all = async (dir: string) => {
      await send("mac", folderOf(dir));
      const puts = await Promise.all(Array.from({ length: count }, async (_, i) => by.mac.change(space, await fileOf(who.mac, `${dir}/${i}`, "same"))));
      const { seq } = await ok(commit(who.mac, puts));
      return { seq, stamp: Math.max(...puts.map((p) => p.signed.stamp)) };
    };
    const deletes = (name: Name, dir: string, d: { seq: number; stamp: number }) => Promise.all(Array.from({ length: count }, (_, i) => by[name].change(space, deleteOf(`${dir}/${i}`, d.seq), d.stamp)));
    const one = await all("many1");
    await ok(commit(who.mac, await deletes("mac", "many1", one)));
    const two = await all("many2");
    const asked = await deletes("gpu", "many2", two);
    const { details } = await refused(() => commit(who.gpu, asked), 409, "mass_delete_guard");
    await stepUp(web);
    await ok(call("POST", `/v1/guards/${details.confirmationId}/confirm`, { cookie: web.cookie }, {}));
    const { gone } = await index("prefix=many2&limit=1000");
    expect(gone.map((g: Json) => g.signed.sig).toSorted()).toEqual(asked.map((c) => c.signed.sig).toSorted());
  });
});

// Most files of a folder with repositories lie in a .git (state.md §9). A server in the wrong hands signs its deletes without a question.
describe("a big delete beside a repository", () => {
  const FILES = 200;
  const filled = async (dir: string) => {
    for (const d of [dir, `${dir}/.git`, `${dir}/.git/logs`]) await send("mac", folderOf(d));
    const paths = [...Array.from({ length: FILES }, (_, i) => `${dir}/${i}`), ...Array.from({ length: 3 * FILES }, (_, i) => `${dir}/.git/logs/${i}`)];
    const puts = await Promise.all(paths.map(async (p) => by.mac.change(space, await fileOf(who.mac, p, "same"))));
    const { seq } = await ok(commit(who.mac, puts));
    const stamp = Math.max(...puts.map((p) => p.signed.stamp));
    return (paths: string[]) => Promise.all(paths.map((p) => by.gpu.change(space, deleteOf(p, seq), stamp)));
  };
  const row = () => withApp((app) => app.files.nsRow(space)!);
  const limit = (files: number) => Math.max(DEFAULTS.massDeleteMinFiles, Math.ceil((DEFAULTS.massDeletePercent / 100) * files));

  it("asks by the share of the files outside .git, and says how many lie in one", async () => {
    const before = await row();
    const gone = await filled("beside");
    const now = await row();
    expect([now.tracked_files - before.tracked_files, now.git_files! - before.git_files!]).toEqual([4 * FILES, 3 * FILES]);
    const outside = now.tracked_files - now.git_files!;
    const asked = Array.from({ length: limit(outside) + 1 }, (_, i) => `beside/${i}`);
    expect(asked.length).toBeLessThan(limit(now.tracked_files));
    const { details } = await refused(async () => commit(who.gpu, await gone(asked)), 409, "mass_delete_guard");
    expect(details).toMatchObject({ reason: "server_threshold", trackedCount: outside, threshold: limit(outside) });
    await ok(commit(who.gpu, await gone(Array.from({ length: 3 * FILES }, (_, i) => `beside/.git/logs/${i}`))));
    expect([(await row()).tracked_files, (await row()).git_files]).toEqual([now.tracked_files - 3 * FILES, before.git_files]);
  });

  it("ZZ a server that empties all files outside .git is asked", async () => {
    await filled("emptied");
    const now = await row();
    const outside = now.tracked_files - now.git_files!;
    const paths = Array.from({ length: FILES }, (_, i) => `emptied/${i}`);
    const { entries } = await index("prefix=emptied&limit=1000");
    const at = new Map<string, Json>(entries.map((e: Json) => [e.path, e]));
    const puts = await Promise.all(paths.map(async (p) => by.gpu.change(space, { ...(await fileOf(who.gpu, p, "\n")), base: { version: at.get(p)!.version } }, at.get(p)!.signed.stamp)));
    console.log("ZZ outside", outside, "limit", limit(outside), "all", now.tracked_files, "limit", limit(now.tracked_files), "emptied", puts.length);
    const { details } = await refused(async () => commit(who.gpu, puts), 409, "mass_delete_guard");
    expect(details).toMatchObject({ reason: "mass_change" });
  });

  it("in a workspace from before the hub counted them, the share is of all files, and stays so", async () => {
    await withApp((app) => void app.db.run("UPDATE ns SET git_files = NULL WHERE id = ?", space));
    const gone = await filled("older");
    const now = await row();
    expect(now.git_files).toBeNull();
    expect([FILES > limit(now.tracked_files - 3 * FILES), FILES < limit(now.tracked_files)]).toEqual([true, true]);
    await ok(commit(who.gpu, await gone(Array.from({ length: FILES }, (_, i) => `older/${i}`))));
    await withApp((app) => void app.db.run("UPDATE ns SET git_files = 0 WHERE id = ?", space));
  });
});

it("a workspace without a list goes on as before, and signs nothing again", async () => {
  await use(null);
  const { seq } = await ok(commit({ cookie: web.cookie }, [await file("before.txt")]));
  await refused(async () => commit(who.mac, [await by.mac.change(space, { op: "sign", path: "before.txt", base: { version: seq } }, 0, undefined, { kind: "file" })]), 403, "forbidden", { reason: "rights" });
  // A folder that moves takes no signature along: that one was for its old path.
  await use(list);
  await send("mac", folderOf("mv"));
  const f = await send("mac", await file("mv/1.txt"));
  await use(null);
  await ok(commit(who.mac, [{ op: "move", from: "mv", to: "mv2", base: { any: true } }]));
  expect((await entry("mv2/1.txt")).signed).toBeUndefined();
  expect((await entry("mv2/1.txt")).contentId).toBe(f.entry.contentId);
  expect(admin).not.toBe("");
});

// The last one here: nothing turns it off again.
it("the switch of the end to end tests takes changes without a signature, and those alone; no file of the hub calls it", async () => {
  await use(list);
  await refused(async () => commit(who.mac, [await file("sw1.txt")]), 422, "invalid_request", { field: "changes", reason: "unsigned" });
  const sources = import.meta.glob<string>("../src/**/*.ts", { eager: true, query: "?raw", import: "default" });
  expect(Object.entries(sources).flatMap(([path, text]) => (text.includes("takeUnsigned") ? [path] : []))).toEqual(["../src/control/files/signed.ts"]);
  // `agents`: what an agent keeps comes without one, a file of the workspace does not.
  const memory = (path: string) => call("POST", "/v1/ns/agt_claude/commit", who.mac, { idempotencyKey: key(++n), changes: [{ op: "mkdir", path, base: { absent: true }, mtimeMs: 1 }] });
  await fails(memory("plans"), 422, "invalid_request");
  takeUnsigned("agents");
  await ok(memory("plans"));
  await refused(async () => commit(who.mac, [await file("sw1.txt")]), 422, "invalid_request", { field: "changes", reason: "unsigned" });
  takeUnsigned();
  await ok(memory("plans/one"));
  await ok(commit(who.mac, [await file("sw1.txt")]));
  await ok(commit(who.gpu, [await file("sw2.txt")]));
  await refused(async () => commit(who.mac, [await by.mac.change(space, await file("sw3.txt")), await file("sw4.txt")]), 422, "invalid_request", { field: "changes", reason: "unsigned" });
  await refused(async () => commit({ cookie: web.cookie }, [await file("sw5.txt")]), 403, "forbidden", { reason: "unsigned" });
  await use(noFiles());
  await refused(async () => commit(who.gpu, [await file("sw6.txt")]), 403, "forbidden", { reason: "rights" });
});
