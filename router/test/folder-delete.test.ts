// Folder deletes (state.md §4.1, §4.2, §4.3, §9; D-327, D-328). A device that is behind the feed, or that holds a
// folder with an entry it does not keep on disk, sends the folder's entries and then the folder itself as plain
// deletes in one commit: that is a valid commit. A recursive delete with `seenSeq` removes what its writer saw and
// leaves what was written after it, also when a held delete is confirmed. The directory listing names the seq the
// web page sends as `seenSeq`.
import { beforeAll, describe, expect, it } from "vitest";
import { contentIdOf, crc32, crc32Hex, sha256Hex } from "../../contracts/ts/src/files-service.ts";
import { bootstrap, call, fails, key, ok, stepUp, webLogin, type Deployment, type Json, type Web, type Who } from "./helpers/client.ts";

let dep: Deployment;
let web: Web;
let laptop: Who;
let machine: Who;
let ns: string;
let n = 0;
const enc = new TextEncoder();
const nextKey = () => key(++n);
const parents = { options: { autoParents: true } };

async function fileChange(who: Who, path: string, text: string, base: Json = { absent: true }): Promise<Json> {
  const bytes = enc.encode(text);
  const sha = await sha256Hex(bytes);
  const res = await call("PUT", `/v1/blobs/${sha}`, who, bytes, { "Content-Type": "application/octet-stream" });
  expect([200, 201]).toContain(res.status);
  await res.text();
  const chunks = [{ sha256: sha, size: bytes.byteLength }];
  return { op: "put", path, base, kind: "file", mtimeMs: 1_765_000_000_000, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks) };
}

const commit = (who: Who, changes: Json[], extra: Json = {}) => call("POST", `/v1/ns/${ns}/commit`, who, { idempotencyKey: nextKey(), changes, ...extra });
const entry = (path: string) => call("GET", `/v1/ns/${ns}/entry?path=${encodeURIComponent(path)}`, laptop);
const version = async (path: string): Promise<number> => (await ok(entry(path))).version as number;
const gone = (path: string) => fails(entry(path), 404, "not_found");

/** Seeds `dir` with the files (name → text) as the machine and returns the commit's seq. */
async function seed(dir: string, files: Record<string, string>): Promise<number> {
  const changes: Json[] = [];
  for (const [name, text] of Object.entries(files)) changes.push(await fileChange(machine, `${dir}/${name}`, text));
  return (await ok(commit(machine, changes, parents))).seq as number;
}

beforeAll(async () => {
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
  laptop = { token: dep.laptop.token };
  machine = { token: dep.machine.token };
  ns = dep.space.spaceId;
});

describe("a folder's entries and the folder itself as separate deletes (state.md §4.1)", () => {
  it("takes the entries and then the directory as plain deletes in one commit", async () => {
    await seed("pkg", { "a.txt": "a", "sub/b.txt": "b" });
    const dels = [
      { op: "delete", path: "pkg/sub/b.txt", base: { version: await version("pkg/sub/b.txt") } },
      { op: "delete", path: "pkg/a.txt", base: { version: await version("pkg/a.txt") } },
      { op: "delete", path: "pkg/sub", base: { version: await version("pkg/sub") } },
      { op: "delete", path: "pkg", base: { version: await version("pkg") } },
    ];
    const res = await ok(commit(laptop, dels));
    expect((res.results as Json[]).map((r) => [r.path, r.entry, r.affected])).toEqual([
      ["pkg/sub/b.txt", null, 1],
      ["pkg/a.txt", null, 1],
      ["pkg/sub", null, 1],
      ["pkg", null, 1],
    ]);
    await gone("pkg");

    // The rest of the overlap rule holds as before: nothing below a recursive delete, and a path once.
    await seed("pkg3", { "a.txt": "a" });
    const below = await fails(
      commit(laptop, [
        { op: "delete", path: "pkg3", base: { any: true }, recursive: true },
        { op: "delete", path: "pkg3/a.txt", base: { any: true } },
      ]),
      422,
      "invalid_request",
    );
    expect(below.details).toEqual({ field: "changes", reason: "overlapping_changes" });
    const twice = await fails(
      commit(laptop, [
        { op: "delete", path: "pkg3/a.txt", base: { any: true } },
        { op: "delete", path: "pkg3/a.txt", base: { any: true } },
      ]),
      422,
      "invalid_request",
    );
    expect(twice.details).toEqual({ field: "changes", reason: "overlapping_changes" });
    await ok(entry("pkg3/a.txt"));
  });

  it("answers dir_not_empty for the directory when an entry the writer did not name is inside, and applies nothing", async () => {
    await seed("pkg2", { "a.txt": "a", "dist/app.js": "built" });
    const dels = [
      { op: "delete", path: "pkg2/a.txt", base: { version: await version("pkg2/a.txt") } },
      { op: "delete", path: "pkg2", base: { version: await version("pkg2") } },
    ];
    const e = await fails(commit(laptop, dels), 409, "dir_not_empty");
    expect(e.details.path).toBe("pkg2");
    await ok(entry("pkg2/a.txt"));
    // What the device does next (app/internal/sync): the same commit without the directory.
    await ok(commit(laptop, dels.slice(0, 1)));
    await gone("pkg2/a.txt");
    await ok(entry("pkg2/dist/app.js"));
  });

});

describe("a recursive delete removes what its writer saw (state.md §4.1 seenSeq)", () => {
  it("leaves the entries written after seenSeq and the directories above them, and names them in the result", async () => {
    await seed("away", { "m.txt": "m" });
    const seen = await seed("d", { "a.txt": "a0", "b.txt": "b0", "sub/c.txt": "c0", "deep/x/y.txt": "y0" });
    const base = { version: await version("d") };
    // Another device adds a file, edits one, adds one two levels down and one in a new folder, and moves a file into
    // the folder, after the laptop's last pull.
    const later = await ok(
      commit(
        machine,
        [
          await fileChange(machine, "d/new.txt", "new"),
          await fileChange(machine, "d/a.txt", "a1", { any: true }),
          await fileChange(machine, "d/deep/x/z.txt", "z"),
          await fileChange(machine, "d/fresh/w.txt", "w"),
          { op: "move", from: "away/m.txt", to: "d/moved.txt", base: { version: await version("away/m.txt") } },
        ],
        parents,
      ),
    );
    const res = await ok(commit(laptop, [{ op: "delete", path: "d", base, recursive: true, seenSeq: seen }]));
    const r = res.results[0] as Json;
    expect([r.op, r.path, r.affected]).toEqual(["delete", "d", 4]); // b.txt, sub/c.txt, sub, deep/x/y.txt
    expect(r.entry.path).toBe("d");
    expect(r.entry.version).toBe(base.version);
    // What stayed, without the directories above it (d, d/deep, d/deep/x and the new d/fresh).
    expect(r.kept).toEqual({ count: 5, paths: ["d/a.txt", "d/deep/x/z.txt", "d/fresh/w.txt", "d/moved.txt", "d/new.txt"] });
    for (const p of ["d", "d/a.txt", "d/new.txt", "d/moved.txt", "d/deep", "d/deep/x", "d/deep/x/z.txt", "d/fresh", "d/fresh/w.txt"]) await ok(entry(p));
    expect((await ok(entry("d/a.txt"))).version).toBe(later.seq);
    for (const p of ["d/b.txt", "d/sub", "d/sub/c.txt", "d/deep/x/y.txt"]) await gone(p);
    // The feed lists the removed entries only.
    const feed = await ok(call("GET", `/v1/ns/${ns}/changes?since=${res.seq - 1}`, laptop));
    expect((feed.changes[0].items as Json[]).map((i) => [i.op, i.path]).sort()).toEqual(
      [
        ["delete", "d/b.txt"],
        ["delete", "d/deep/x/y.txt"],
        ["delete", "d/sub"],
        ["delete", "d/sub/c.txt"],
      ].sort(),
    );
    // Once the writer has seen them, the same delete takes the rest.
    const all = await ok(commit(laptop, [{ op: "delete", path: "d", base, recursive: true, seenSeq: res.seq }]));
    expect(all.results[0].entry).toBeNull();
    expect(all.results[0].kept).toBeUndefined();
    await gone("d");

    // A folder deleted and made again after seenSeq is another folder: the delete's base no longer holds, nothing goes.
    const old = await seed("again", { "a.txt": "a0" });
    const oldBase = { version: await version("again") };
    await ok(commit(machine, [{ op: "delete", path: "again", base: oldBase, recursive: true }]));
    await seed("again", { "a.txt": "a1" });
    const moved = await fails(commit(laptop, [{ op: "delete", path: "again", base: oldBase, recursive: true, seenSeq: old }]), 409, "conflict");
    expect(moved.details.conflicts.map((c: Json) => c.path)).toEqual(["again"]);
    expect((await ok(entry("again/a.txt"))).version).toBeGreaterThan(old);

    // A recursive delete without seenSeq (WebDAV, a laptop's reject, older clients) takes the whole subtree, as before.
    await seed("plain", { "a.txt": "a" });
    await ok(commit(machine, [await fileChange(machine, "plain/new.txt", "new")]));
    const plain = await ok(commit(laptop, [{ op: "delete", path: "plain", base: { any: true }, recursive: true }]));
    expect([plain.results[0].entry, plain.results[0].affected, plain.results[0].kept]).toEqual([null, 3, undefined]);
    await gone("plain");
  });

  it("applies a delete that removes nothing when every entry was written after seenSeq", async () => {
    // A device whose answer was lost sends the same delete again from the feed position it had: the commit before
    // it removed what it had seen, and another writer's entries are all that is left.
    const before = await seed("fresh", { "a.txt": "a" });
    const later = await seed("fresh", { "b.txt": "b", "sub/c.txt": "c" });
    const res = await ok(commit(laptop, [{ op: "delete", path: "fresh", base: { version: await version("fresh") }, recursive: true, seenSeq: before - 1 }]));
    expect(res.seq).toBe(later + 1);
    expect([res.results[0].affected, res.results[0].entry.path]).toEqual([0, "fresh"]);
    expect(res.results[0].kept).toEqual({ count: 3, paths: ["fresh/a.txt", "fresh/b.txt", "fresh/sub/c.txt"] });
    for (const p of ["fresh", "fresh/a.txt", "fresh/b.txt", "fresh/sub", "fresh/sub/c.txt"]) await ok(entry(p));
    // The commit is in the feed without items, so a device that pulls moves past it.
    const feed = await ok(call("GET", `/v1/ns/${ns}/changes?since=${later}`, laptop));
    expect((feed.changes as Json[]).map((c) => [c.seq, c.items])).toEqual([[res.seq, []]]);
    expect(feed.head).toBe(res.seq);
  });

  it("checks the type of seenSeq and reads it for a recursive delete only", async () => {
    await seed("shape", { "a.txt": "a" });
    const e = await fails(commit(laptop, [{ op: "delete", path: "shape", base: { any: true }, recursive: true, seenSeq: "1" }]), 422, "invalid_request");
    expect(e.details).toEqual({ field: "changes[0].seenSeq", reason: "integer" });
    // A plain delete has its base and dir_not_empty: seenSeq 0 does not keep the file.
    const res = await ok(commit(laptop, [{ op: "delete", path: "shape/a.txt", base: { any: true }, seenSeq: 0 }]));
    expect([res.results[0].entry, res.results[0].affected, res.results[0].kept]).toEqual([null, 1, undefined]);
    await gone("shape/a.txt");
  });

  it("a confirmed mass delete leaves entries written after it was held", async () => {
    const files: Record<string, string> = {};
    for (let i = 0; i < 60; i++) files[`f${i}.txt`] = `held ${i}`;
    const seen = await seed("held", files);
    const held = await fails(commit(laptop, [{ op: "delete", path: "held", base: { version: await version("held") }, recursive: true, seenSeq: seen }]), 409, "mass_delete_guard");
    // The count is the laptop's deletes within massDeleteWindowMs: the 60 files and the few deleted above.
    expect(held.details.deleteCount).toBeGreaterThanOrEqual(60);
    // The next day a server writes one more file into that folder.
    await ok(commit(machine, [await fileChange(machine, "held/late.txt", "late")]));
    await stepUp(web);
    const confirmed = await ok(call("POST", `/v1/guards/${held.details.confirmationId}/confirm`, { cookie: web.cookie }, {}));
    expect(confirmed.guard.state).toBe("confirmed");
    expect(confirmed.result.results[0].affected).toBe(60);
    expect(confirmed.result.results[0].kept).toEqual({ count: 1, paths: ["held/late.txt"] });
    await ok(entry("held/late.txt"));
    await ok(entry("held"));
    await gone("held/f0.txt");
    await gone("held/f59.txt");
  });
});

describe("the directory listing (files-api.md §7.2)", () => {
  it("names the seq it was read at, which the web page sends as seenSeq", async () => {
    const seq = await seed("listed", { "a.txt": "a" });
    const page = await ok(call("GET", `/v1/ns/${ns}/entries?path=listed`, { cookie: web.cookie }));
    expect(page.asOfSeq).toBe(seq);
    const root = await ok(call("GET", `/v1/ns/${ns}/entries?path=`, { cookie: web.cookie }));
    expect(root.asOfSeq).toBe(root.dir.version);
  });

  it("the web page deletes a folder from a listing: what was written after the listing loaded stays", async () => {
    await seed("page", { "a.txt": "a" });
    const owner = { cookie: web.cookie };
    const listing = await ok(call("GET", `/v1/ns/${ns}/entries?path=`, owner));
    const row = (listing.entries as Json[]).find((e) => e.path === "page");
    // The owner looks at the listing while a device adds a file to the folder.
    await ok(commit(machine, [await fileChange(machine, "page/new.txt", "new")]));
    const res = await ok(commit(owner, [{ op: "delete", path: "page", base: { version: row.version }, recursive: true, seenSeq: listing.asOfSeq }], parents));
    expect(res.results[0].kept).toEqual({ count: 1, paths: ["page/new.txt"] });
    await ok(entry("page/new.txt"));
    await gone("page/a.txt");
  });
});
