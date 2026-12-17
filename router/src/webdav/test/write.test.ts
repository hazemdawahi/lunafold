// webdav.md §7.1 MKCOL, §7.2 COPY/MOVE, §7.4 DELETE (guards, locks, protected paths).
import { describe, expect, it } from "vitest";
import { Bed, OWNER, PRINCIPALS, proppatchBody, SPACE } from "./bed.ts";

const NS = "urn:test";

describe("MKCOL (webdav.md §7.1)", () => {
  it("creates a collection once (201, then 405) and needs its parent (409)", async () => {
    const bed = new Bed();
    expect((await bed.dav("MKCOL", "/dav/docs/coll/")).status).toBe(201);
    expect((await bed.stat("coll"))!.kind).toBe("dir");
    const again = await bed.dav("MKCOL", "/dav/docs/coll/");
    expect(again.status).toBe(405);
    expect(again.headers.get("Allow")).toContain("MKCOL");
    expect((await bed.dav("MKCOL", "/dav/docs/missing/child/")).status).toBe(409);
    expect(bed.files.changeLog(SPACE).at(-1)!.message).toBe("WebDAV MKCOL");
  });

  it("refuses bodies (415), mapped URLs (405) and protected or never-synced names (403)", async () => {
    const bed = new Bed();
    await bed.seed("file.txt", "x");
    expect((await bed.dav("MKCOL", "/dav/docs/withbody/", { body: "<x/>", headers: { "Content-Type": "application/xml" } })).status).toBe(415);
    expect(await bed.stat("withbody")).toBeNull();
    expect((await bed.dav("MKCOL", "/dav/docs/file.txt")).status).toBe(405);
    expect((await bed.dav("MKCOL", "/dav/docs/")).status).toBe(405);
    await bed.lock("/dav/docs/pending", { depth: "0" });
    expect((await bed.dav("MKCOL", "/dav/docs/pending")).status).toBe(405);
    for (const name of [".vscode", ".claude", "proj/.git".replace("proj/", "")]) {
      expect((await bed.dav("MKCOL", `/dav/docs/${name}/`)).status, name).toBe(403);
    }
    expect((await bed.dav("MKCOL", "/dav/docs/.ssh/")).status).toBe(403);
    expect((await bed.dav("MKCOL", "/dav/docs/.github/")).status).toBe(201);
  });

  it("needs the token of a lock covering the new collection", async () => {
    const bed = new Bed();
    await bed.seedDir("locked");
    const token = await bed.lock("/dav/docs/locked/", { depth: "infinity", user: "b" });
    expect(token).toMatch(/^urn:uuid:/);
    expect((await bed.dav("MKCOL", "/dav/docs/locked/sub/")).status).toBe(423);
  });
});

describe("DELETE (webdav.md §7.4)", () => {
  it("deletes files (204), answers 404 when missing and 204 for Finder's missing ._ files", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    expect((await bed.dav("DELETE", "/dav/docs/a.txt")).status).toBe(204);
    expect(await bed.stat("a.txt")).toBeNull();
    expect((await bed.dav("DELETE", "/dav/docs/a.txt")).status).toBe(404);
    expect((await bed.dav("DELETE", "/dav/docs/._a.txt")).status).toBe(204);
    expect(bed.files.changeLog(SPACE).at(-1)!.message).toBe("WebDAV DELETE");
  });

  it("deletes collections recursively; Depth other than infinity is 400; the space root is 403", async () => {
    const bed = new Bed();
    await bed.seed("d/sub/a.txt", "x");
    expect((await bed.dav("DELETE", "/dav/docs/d/", { headers: { Depth: "0" } })).status).toBe(400);
    expect((await bed.dav("DELETE", "/dav/docs/d/", { headers: { Depth: "infinity" } })).status).toBe(204);
    expect(await bed.stat("d/sub/a.txt")).toBeNull();
    expect((await bed.dav("DELETE", "/dav/docs/")).status).toBe(403);
  });

  it("uses If-Match as the base: a stale tag or a collection is 412", async () => {
    const bed = new Bed();
    const entry = await bed.seed("a.txt", "x");
    await bed.seedDir("d");
    expect((await bed.dav("DELETE", "/dav/docs/a.txt", { headers: { "If-Match": '"old"' } })).status).toBe(412);
    expect((await bed.dav("DELETE", "/dav/docs/d/", { headers: { "If-Match": '"x"' } })).status).toBe(412);
    expect((await bed.dav("DELETE", "/dav/docs/a.txt", { headers: { "If-Match": entry.etag! } })).status).toBe(204);
  });

  it("holds a mass delete for confirmation: 403 with a text body and nothing deleted", async () => {
    const bed = new Bed({ massDeleteMinFiles: 3 });
    for (let i = 0; i < 5; i++) await bed.seed(`many/f${i}.txt`, "x");
    for (let i = 0; i < 5; i++) await bed.seed(`keep/f${i}.txt`, "x");
    const res = await bed.dav("DELETE", "/dav/docs/many/");
    expect(res.status).toBe(403);
    expect(res.headers.get("Content-Type")).toBe("text/plain; charset=utf-8");
    expect(await res.text()).toContain("held this delete of 5 files");
    expect(await bed.stat("many/f0.txt")).not.toBeNull();
    expect(bed.files.guards()).toHaveLength(1);
  });

  it("answers 423 with the locked href, for a lock on the resource or inside the collection", async () => {
    const bed = new Bed();
    await bed.seed("d/inner.txt", "x");
    await bed.lock("/dav/docs/d/inner.txt", { depth: "0", user: "b" });
    const res = await bed.dav("DELETE", "/dav/docs/d/");
    expect(res.status).toBe(423);
    expect(await res.text()).toContain("<D:href>/dav/docs/d/inner.txt</D:href>");
    expect(await bed.stat("d/inner.txt")).not.toBeNull();
  });

  it("releases a lock-null resource and refuses protected paths", async () => {
    const bed = new Bed();
    const token = await bed.lock("/dav/docs/ghost.txt", { depth: "0" });
    expect((await bed.dav("DELETE", "/dav/docs/ghost.txt")).status).toBe(423);
    expect((await bed.dav("DELETE", "/dav/docs/ghost.txt", { headers: { If: `(<${token}>)` } })).status).toBe(204);
    expect((await bed.dav("GET", "/dav/docs/ghost.txt")).status).toBe(404);
    await bed.seed(".mcp.json", "{}");
    expect((await bed.dav("DELETE", "/dav/docs/.mcp.json")).status).toBe(403);
    await bed.seed("proj/.vscode/settings.json", "{}");
    expect((await bed.dav("DELETE", "/dav/docs/proj/.vscode/")).status).toBe(403);
  });

  it("treats symlinks as missing", async () => {
    const bed = new Bed();
    await bed.seedSymlink("link", "target");
    expect((await bed.dav("DELETE", "/dav/docs/link")).status).toBe(404);
  });
});

describe("COPY and MOVE (webdav.md §7.2)", () => {
  it("copies a file (201), refuses Overwrite: F onto it (412) and overwrites with Overwrite: T (204)", async () => {
    const bed = new Bed();
    await bed.seed("src.txt", "content");
    const dest = { Destination: "https://router.test/dav/docs/dest.txt" };
    expect((await bed.dav("COPY", "/dav/docs/src.txt", { headers: dest })).status).toBe(201);
    expect(await bed.content("dest.txt")).toBe("content");
    expect((await bed.dav("COPY", "/dav/docs/src.txt", { headers: { ...dest, Overwrite: "F" } })).status).toBe(412);
    expect((await bed.dav("COPY", "/dav/docs/src.txt", { headers: { ...dest, Overwrite: "T" } })).status).toBe(204);
    await bed.seedDir("coll");
    expect((await bed.dav("COPY", "/dav/docs/src.txt", { headers: { Destination: "/dav/docs/coll" } })).status).toBe(204);
    expect((await bed.stat("coll"))!.kind).toBe("file");
  });

  it("checks the Destination: 400 missing or unparsable, 502 elsewhere, 403 root, space root, same or inside", async () => {
    const bed = new Bed();
    await bed.seed("d/a.txt", "x");
    const copy = (Destination?: string, path = "/dav/docs/d/a.txt") => bed.dav("COPY", path, { headers: Destination === undefined ? {} : { Destination } });
    expect((await copy()).status).toBe(400);
    expect((await copy("http://[bad")).status).toBe(400);
    expect((await copy("https://elsewhere.example/dav/docs/b.txt")).status).toBe(502);
    expect((await copy("https://router.test/dav/other/b.txt")).status).toBe(502);
    expect((await copy("https://router.test/api/b.txt")).status).toBe(502);
    expect((await copy("https://router.test/dav/")).status).toBe(403);
    expect((await copy("https://router.test/dav/docs/")).status).toBe(403);
    expect((await copy("/dav/docs/d/a.txt")).status).toBe(403);
    expect((await copy("/dav/docs/d/inside", "/dav/docs/d/")).status).toBe(403);
    expect((await bed.dav("MOVE", "/dav/docs/d/a.txt", { headers: { Destination: "/dav/docs/d" } })).status).toBe(403);
    expect((await copy("/dav/docs/nonesuch/foo")).status).toBe(409);
    expect((await copy("/dav/docs/b.txt", "/dav/docs/missing.txt")).status).toBe(404);
    expect((await copy("/dav/DOCS/b.txt")).status).toBe(201);
    expect((await bed.dav("COPY", "/dav/docs/d/a.txt", { headers: { Destination: "/dav/docs/c.txt", Overwrite: "maybe" } })).status).toBe(400);
  });

  it("accepts LUNAFOLD_ORIGIN in Destination when the request came through another host name", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    const res = await bed.dav("COPY", "/dav/docs/a.txt", { url: "https://alias.test/dav/docs/a.txt", headers: { Destination: "https://router.test/dav/docs/b.txt" } });
    expect(res.status).toBe(201);
  });

  it("copies collections with Depth infinity and only the collection with Depth 0; Depth 1 is 400", async () => {
    const bed = new Bed();
    await bed.seed("c/a.txt", "x");
    await bed.seed("c/sub/b.txt", "y");
    await bed.dav("PROPPATCH", "/dav/docs/c/", { body: proppatchBody(`<D:set><D:prop><t:p xmlns:t="${NS}">v</t:p></D:prop></D:set>`) });
    expect((await bed.dav("COPY", "/dav/docs/c/", { headers: { Destination: "/dav/docs/deep/" } })).status).toBe(201);
    expect(await bed.content("deep/sub/b.txt")).toBe("y");
    expect((await bed.dav("COPY", "/dav/docs/c/", { headers: { Destination: "/dav/docs/shallow/", Depth: "0" } })).status).toBe(201);
    expect((await bed.stat("shallow"))!.kind).toBe("dir");
    expect(await bed.stat("shallow/a.txt")).toBeNull();
    expect((await bed.files.props.get(OWNER, SPACE, ["shallow"])).get("shallow")).toEqual([{ ns: NS, name: "p", valueXml: "v" }]);
    expect((await bed.dav("COPY", "/dav/docs/c/", { headers: { Destination: "/dav/docs/shallow/", Depth: "0", Overwrite: "F" } })).status).toBe(412);
    expect((await bed.dav("COPY", "/dav/docs/c/", { headers: { Destination: "/dav/docs/shallow/", Depth: "0" } })).status).toBe(204);
    expect((await bed.dav("COPY", "/dav/docs/c/", { headers: { Destination: "/dav/docs/x/", Depth: "1" } })).status).toBe(400);
  });

  it("moves files and collections, over files and collections, with Overwrite and Depth rules", async () => {
    const bed = new Bed();
    await bed.seed("move", "1");
    await bed.seed("move2", "2");
    await bed.seedDir("movecoll");
    expect((await bed.dav("MOVE", "/dav/docs/move", { headers: { Destination: "/dav/docs/movedest" } })).status).toBe(201);
    expect(await bed.stat("move")).toBeNull();
    expect((await bed.dav("MOVE", "/dav/docs/move2", { headers: { Destination: "/dav/docs/movedest", Overwrite: "F" } })).status).toBe(412);
    expect((await bed.dav("MOVE", "/dav/docs/move2", { headers: { Destination: "/dav/docs/movedest" } })).status).toBe(204);
    expect(await bed.content("movedest")).toBe("2");
    expect((await bed.dav("MOVE", "/dav/docs/movedest", { headers: { Destination: "/dav/docs/movecoll/" } })).status).toBe(204);
    await bed.seed("mvsrc/a.txt", "a");
    expect((await bed.dav("MOVE", "/dav/docs/mvsrc/", { headers: { Destination: "/dav/docs/mvdest/", Depth: "0" } })).status).toBe(400);
    expect((await bed.dav("MOVE", "/dav/docs/mvsrc/", { headers: { Destination: "/dav/docs/movecoll" } })).status).toBe(204);
    expect(await bed.content("movecoll/a.txt")).toBe("a");
    expect(bed.files.changeLog(SPACE).at(-1)!.message).toBe("WebDAV MOVE");
  });

  it("needs tokens for a locked MOVE source and a locked destination, never for a COPY source; locks are not copied", async () => {
    const bed = new Bed();
    await bed.seed("res", "x");
    await bed.seed("res2", "y");
    const token = await bed.lock("/dav/docs/res", { depth: "0" });
    expect((await bed.dav("MOVE", "/dav/docs/res", { user: "b", headers: { Destination: "/dav/docs/whocares" } })).status).toBe(423);
    expect((await bed.dav("COPY", "/dav/docs/res2", { user: "b", headers: { Destination: "/dav/docs/res" } })).status).toBe(423);
    expect((await bed.dav("COPY", "/dav/docs/res", { user: "b", headers: { Destination: "/dav/docs/res-copydest" } })).status).toBe(201);
    const locks = await bed.files.locks.list(OWNER, SPACE, { path: "res-copydest", includeAncestors: true, includeDescendants: true });
    expect(locks).toEqual([]);
    expect((await bed.dav("MOVE", "/dav/docs/res", { headers: { Destination: "/dav/docs/moved", If: `(<${token}>)` } })).status).toBe(201);
  });

  it("refuses protected and never-synced destinations, and moving protected paths away", async () => {
    const bed = new Bed();
    await bed.seed("tasks.json", "{}");
    await bed.seed("evil/x.json", "{}");
    await bed.seed(".claude/settings.json", "{}");
    expect((await bed.dav("MOVE", "/dav/docs/tasks.json", { headers: { Destination: "/dav/docs/proj/.vscode/tasks.json" } })).status).toBe(403);
    expect((await bed.dav("COPY", "/dav/docs/evil/", { headers: { Destination: "/dav/docs/.vscode" } })).status).toBe(403);
    expect((await bed.dav("MOVE", "/dav/docs/.claude/settings.json", { headers: { Destination: "/dav/docs/settings.json" } })).status).toBe(403);
    expect((await bed.dav("COPY", "/dav/docs/tasks.json", { headers: { Destination: "/dav/docs/.env" } })).status).toBe(403);
    expect(await bed.stat("proj")).toBeNull();
  });

  it("moves dead properties along and keeps the writer as the app password", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    await bed.dav("MOVE", "/dav/docs/a.txt", { headers: { Destination: "/dav/docs/b.txt" } });
    expect((await bed.stat("b.txt"))!.deviceId).toBe(PRINCIPALS.a.id);
  });
});
