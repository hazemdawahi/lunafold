// webdav.md §6: PUT checks, caps, the implied base (bases 1–6), conflict copies and seen records; §8 ingest.
import { describe, expect, it } from "vitest";
import { capsFor, DEFAULTS } from "../../../../contracts/ts/src/index.ts";
import { Bed, LAPTOP, OWNER, PRINCIPALS, SPACE } from "./bed.ts";

const conflictPath = (res: Response) => decodeURIComponent(res.headers.get("Location")!.replace("/dav/docs/", ""));

describe("PUT basics", () => {
  it("creates with 201 and replaces with 204, returning the ETag and recording seen", async () => {
    const bed = new Bed();
    const created = await bed.put("/dav/docs/a.txt", "one");
    expect(created.status).toBe(201);
    const entry = await bed.stat("a.txt");
    expect(created.headers.get("ETag")).toBe(entry!.etag);
    expect(entry).toMatchObject({ deviceId: PRINCIPALS.a.id, deviceName: PRINCIPALS.a.name, size: 3, mtimeMs: bed.now, exec: false });
    expect(await bed.files.seen.get(PRINCIPALS.a, SPACE, "a.txt")).toBe(entry!.etag);
    const replaced = await bed.put("/dav/docs/a.txt", "two");
    expect(replaced.status).toBe(204);
    expect(await bed.content("a.txt")).toBe("two");
    expect(bed.files.changeLog(SPACE).at(-1)!.message).toBe("WebDAV PUT");
  });

  it("stores an empty body and a chunked body without a length (DAVx⁵)", async () => {
    const bed = new Bed();
    expect((await bed.dav("PUT", "/dav/docs/empty.txt")).status).toBe(201);
    expect((await bed.stat("empty.txt"))!.size).toBe(0);
    const stream = new ReadableStream<Uint8Array>({
      start(c) {
        c.enqueue(new TextEncoder().encode("chunk-1 "));
        c.enqueue(new TextEncoder().encode("chunk-2"));
        c.close();
      },
    });
    const res = await bed.dav("PUT", "/dav/docs/stream.txt", { body: stream });
    expect(res.status).toBe(201);
    expect(await bed.content("stream.txt")).toBe("chunk-1 chunk-2");
  });

  it("honours X-OC-Mtime (Unix seconds) and says so", async () => {
    const bed = new Bed();
    const res = await bed.put("/dav/docs/a.txt", "x", { headers: { "X-OC-Mtime": "1700000000.5" } });
    expect(res.headers.get("X-OC-Mtime")).toBe("accepted");
    expect((await bed.stat("a.txt"))!.mtimeMs).toBe(1_700_000_000_500);
    const ignored = await bed.put("/dav/docs/b.txt", "x", { headers: { "X-OC-Mtime": "soon" } });
    expect(ignored.headers.get("X-OC-Mtime")).toBeNull();
    expect((await bed.stat("b.txt"))!.mtimeMs).toBe(bed.now);
  });

  it("keeps the exec bit of the entry it replaces", async () => {
    const bed = new Bed();
    await bed.seed("run.sh", "echo 1", PRINCIPALS.a, { exec: true });
    expect((await bed.put("/dav/docs/run.sh", "echo 2")).status).toBe(204);
    expect((await bed.stat("run.sh"))!.exec).toBe(true);
  });

  it("refuses Content-Range (400), collections and the space root (405), and missing or file parents (409)", async () => {
    const bed = new Bed();
    await bed.seed("dir/f.txt", "x");
    expect((await bed.put("/dav/docs/a.txt", "x", { headers: { "Content-Range": "bytes 0-0/1" } })).status).toBe(400);
    const coll = await bed.put("/dav/docs/dir", "x");
    expect(coll.status).toBe(405);
    expect(coll.headers.get("Allow")).toContain("PUT");
    expect((await bed.put("/dav/docs/", "x")).status).toBe(405);
    expect((await bed.put("/dav/docs/409me/noparent.txt", "x")).status).toBe(409);
    expect((await bed.put("/dav/docs/dir/f.txt/child", "x")).status).toBe(409);
  });

  it("refuses protected and never-synced paths with a text body (state.md §10.3, §10.4)", async () => {
    const bed = new Bed();
    for (const path of [".claude/settings.json", "proj/.git/config", ".mcp.json", "proj/.vscode/tasks.json", ".envrc", "proj/.lunafold/setup.sh"]) {
      const res = await bed.put(`/dav/docs/${path}`, "x");
      expect(res.status, path).toBe(403);
      expect(await res.text()).toContain("protected");
    }
    for (const path of [".env", "keys/server.pem", "id_ed25519", "x/.ssh/config"]) {
      const res = await bed.put(`/dav/docs/${path}`, "x");
      expect(res.status, path).toBe(403);
      expect(await res.text()).toContain("never syncs");
    }
    expect((await bed.put("/dav/docs/.env.example", "x")).status).toBe(201);
    expect((await bed.put("/dav/docs/.claude-notes.md", "x")).status).toBe(201);
  });
});

describe("PUT caps (webdav.md §6 step 2–3, §8)", () => {
  it("answers 413 before reading the body when Content-Length or X-Expected-Entity-Length is over the cap", async () => {
    const bed = new Bed({ caps: { ...capsFor("free"), webdavPutMaxBytes: 10 } });
    let pulled = 0;
    const body = new ReadableStream<Uint8Array>({
      pull(c) {
        pulled++;
        c.enqueue(new Uint8Array(4));
      },
    });
    const finder = await bed.dav("PUT", "/dav/docs/big.bin", { body, headers: { "X-Expected-Entity-Length": "11" } });
    expect(finder.status).toBe(413);
    expect(await finder.text()).toContain("10 bytes");
    expect(pulled).toBeLessThanOrEqual(1);
    const declared = await bed.dav("PUT", "/dav/docs/big.bin", { body: "x".repeat(11) });
    expect(declared.status).toBe(413);
    expect(await bed.stat("big.bin")).toBeNull();
  });

  it("aborts a chunked body that grows over the cap with 413", async () => {
    const bed = new Bed({ caps: { ...capsFor("free"), webdavPutMaxBytes: 10 } });
    const body = new ReadableStream<Uint8Array>({
      start(c) {
        c.enqueue(new Uint8Array(6));
        c.enqueue(new Uint8Array(6));
        c.close();
      },
    });
    expect((await bed.dav("PUT", "/dav/docs/big.bin", { body })).status).toBe(413);
    expect(await bed.stat("big.bin")).toBeNull();
    expect((await bed.put("/dav/docs/ok.bin", "x".repeat(10))).status).toBe(201);
  });
});

describe("PUT base (webdav.md §6 step 4)", () => {
  it("1: If-Match is strict — a mismatch is 412 without a conflict copy", async () => {
    const bed = new Bed();
    const entry = await bed.seed("a.txt", "laptop");
    expect((await bed.put("/dav/docs/a.txt", "phone", { headers: { "If-Match": '"stale"' } })).status).toBe(412);
    expect((await bed.put("/dav/docs/new.txt", "phone", { headers: { "If-Match": entry.etag! } })).status).toBe(412);
    expect((await bed.put("/dav/docs/a.txt", "phone", { headers: { "If-Match": entry.etag! } })).status).toBe(204);
    expect(bed.files.changeLog(SPACE).every((c) => c.items.every((i) => !i.path.includes("conflict")))).toBe(true);
  });

  it("2: If-None-Match: * creates only", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "laptop");
    expect((await bed.put("/dav/docs/a.txt", "phone", { headers: { "If-None-Match": "*" } })).status).toBe(412);
    expect((await bed.put("/dav/docs/b.txt", "phone", { headers: { "If-None-Match": "*" } })).status).toBe(201);
  });

  it("3: the holder's lock base — a write that overrode the lock meanwhile turns the save into a conflict copy", async () => {
    const bed = new Bed();
    await bed.seed("doc.docx", "v1");
    const token = await bed.lock("/dav/docs/doc.docx", { depth: "0" });
    // A save with the token moves the lock's base, so the next save is a plain overwrite.
    expect((await bed.put("/dav/docs/doc.docx", "v2", { headers: { If: `(<${token}>)` } })).status).toBe(204);
    expect((await bed.put("/dav/docs/doc.docx", "v3", { headers: { If: `(<${token}>)` } })).status).toBe(204);
    // webdavLockBlockMaxS (state.md §11.3): once the block time is over a device writes despite the lock; the owner's
    // forced web write stands in for it here, since the fake keeps WebDAV locks enforced against devices.
    await bed.seed("doc.docx", "laptop v4", OWNER);
    const res = await bed.put("/dav/docs/doc.docx", "phone v4", { headers: { If: `(<${token}>)` } });
    expect(res.status).toBe(201);
    const copy = conflictPath(res);
    expect(copy).toMatch(/^doc \(conflict .+\)\.docx$/);
    expect(await bed.content("doc.docx")).toBe("laptop v4");
    expect(await bed.content(copy)).toBe("phone v4");
  });

  it("3: a lock-null resource's base is absent", async () => {
    const bed = new Bed();
    const token = await bed.lock("/dav/docs/new.docx", { depth: "0" });
    await bed.seed("new.docx", "someone else", OWNER);
    const res = await bed.put("/dav/docs/new.docx", "mine", { headers: { If: `(<${token}>)` } });
    expect(res.status).toBe(201);
    expect(await bed.content(conflictPath(res))).toBe("mine");
    expect(await bed.content("new.docx")).toBe("someone else");
  });

  it("4: an expired lock's tombstone keeps the save safe (CR-17)", async () => {
    const bed = new Bed();
    await bed.seed("doc.txt", "v1");
    const token = await bed.lock("/dav/docs/doc.txt", { depth: "0", timeout: "Second-60" });
    bed.now += 61_000;
    // The phone slept past its lock; nobody wrote meanwhile: the save goes through.
    expect((await bed.put("/dav/docs/doc.txt", "phone v2", { headers: { If: `(<${token}>)` } })).status).toBe(204);
    const token2 = await bed.lock("/dav/docs/doc.txt", { depth: "0", timeout: "Second-60" });
    bed.now += 61_000;
    await bed.seed("doc.txt", "laptop v3");
    const res = await bed.put("/dav/docs/doc.txt", "phone v3", { headers: { If: `(<${token2}>)` } });
    expect(res.status).toBe(201);
    expect(await bed.content(conflictPath(res))).toBe("phone v3");
    expect(await bed.content("doc.txt")).toBe("laptop v3");
    // UNLOCK of the tombstoned token succeeds.
    expect((await bed.dav("UNLOCK", "/dav/docs/doc.txt", { headers: { "Lock-Token": `<${token2}>` } })).status).toBe(204);
  });

  it("5: the seen record — another writer's newer version is never overwritten silently (CR-16)", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "v1");
    await bed.dav("GET", "/dav/docs/a.txt");
    await bed.seed("a.txt", "laptop v2");
    const res = await bed.put("/dav/docs/a.txt", "phone v2");
    expect(res.status).toBe(201);
    expect(res.headers.get("ETag")).toBeNull();
    const copy = conflictPath(res);
    expect(await bed.content(copy)).toBe("phone v2");
    expect(await bed.content("a.txt")).toBe("laptop v2");
    // Only the copy's path got a seen record; the original keeps the old one.
    expect(await bed.files.seen.get(PRINCIPALS.a, SPACE, copy)).toBe((await bed.stat(copy))!.etag);
    expect(await bed.files.seen.get(PRINCIPALS.a, SPACE, "a.txt")).not.toBe((await bed.stat("a.txt"))!.etag);
    // After reading the current version the next save overwrites it.
    await bed.dav("GET", "/dav/docs/a.txt");
    expect((await bed.put("/dav/docs/a.txt", "phone v3")).status).toBe(204);
  });

  it("5: seen records expire after webdavSeenTtlMs", async () => {
    const bed = new Bed();
    await bed.put("/dav/docs/a.txt", "mine");
    bed.now += DEFAULTS.webdavSeenTtlMs + 1;
    expect(await bed.files.seen.get(PRINCIPALS.a, SPACE, "a.txt")).toBeNull();
    // Own version: plain overwrite (base 6).
    expect((await bed.put("/dav/docs/a.txt", "mine again")).status).toBe(204);
  });

  it("6: own versions are overwritten, other writers' versions get a conflict copy", async () => {
    const bed = new Bed();
    await bed.seed("laptop.txt", "laptop");
    const res = await bed.put("/dav/docs/laptop.txt", "phone");
    expect(res.status).toBe(201);
    expect(res.headers.get("Location")).toMatch(/^\/dav\/docs\/laptop%20%28conflict%20/);
    await bed.seed("mine.txt", "x", PRINCIPALS.a);
    expect((await bed.put("/dav/docs/mine.txt", "y")).status).toBe(204);
  });

  it("an If header that is false answers 412, before any lock check (litmus fail_cond_put)", async () => {
    const bed = new Bed();
    const entry = await bed.seed("a.txt", "x");
    const token = await bed.lock("/dav/docs/a.txt", { depth: "0" });
    expect((await bed.put("/dav/docs/a.txt", "y", { headers: { If: `(<DAV:no-lock> [${entry.etag}])` } })).status).toBe(412);
    // A list tagged with another origin's URL describes nothing here: false.
    expect((await bed.put("/dav/docs/a.txt", "y", { headers: { If: `<https://evil.example/dav/docs/a.txt> (<${token}>)` } })).status).toBe(412);
    expect((await bed.put("/dav/docs/a.txt", "y", { headers: { If: `<https://router.test/dav/docs/a.txt> (<${token}>)` } })).status).toBe(204);
  });

  it("an If header with the token and the current ETag is an explicit base (litmus cond_put, complex_cond_put)", async () => {
    const bed = new Bed();
    const entry = await bed.seed("a.txt", "x");
    const token = await bed.lock("/dav/docs/a.txt", { depth: "0" });
    const res = await bed.put("/dav/docs/a.txt", "y", { headers: { If: `(<${token}> [${entry.etag}]) (Not <DAV:no-lock> [${entry.etag}])` } });
    expect(res.status).toBe(204);
    const bad = await bed.put("/dav/docs/a.txt", "z", { headers: { If: `(<${token}> ["bogus"]) (Not <DAV:no-lock> ["bogus"])` } });
    expect(bad.status).toBe(412);
  });
});

describe("PUT and locks", () => {
  it("answers 423 before reading the body for another principal's lock or a missing token", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    const token = await bed.lock("/dav/docs/a.txt", { depth: "0" });
    let pulled = 0;
    const body = new ReadableStream<Uint8Array>({
      pull(c) {
        pulled++;
        c.enqueue(new Uint8Array(1));
        c.close();
      },
    });
    const other = await bed.dav("PUT", "/dav/docs/a.txt", { user: "b", body });
    expect(other.status).toBe(423);
    expect(await other.text()).toContain("<D:lock-token-submitted><D:href>/dav/docs/a.txt</D:href></D:lock-token-submitted>");
    expect(pulled).toBeLessThanOrEqual(1);
    expect((await bed.put("/dav/docs/a.txt", "y")).status).toBe(423);
    // A corrupted token with a true list still submits no valid token (litmus cond_put_corrupt_token).
    expect((await bed.put("/dav/docs/a.txt", "y", { headers: { If: `(<${token}x>) (Not <DAV:no-lock>)` } })).status).toBe(423);
    expect((await bed.put("/dav/docs/a.txt", "y", { headers: { If: `(<${token}>) (Not <DAV:no-lock>)` } })).status).toBe(204);
  });

  it("a depth-infinity collection lock covers new members (litmus lock_collection)", async () => {
    const bed = new Bed();
    await bed.seedDir("coll");
    const token = await bed.lock("/dav/docs/coll/", { depth: "infinity" });
    expect((await bed.put("/dav/docs/coll/new.txt", "x")).status).toBe(423);
    const res = await bed.put("/dav/docs/coll/new.txt", "x", { headers: { If: `<https://router.test/dav/docs/coll/> (<${token}>)` } });
    expect(res.status).toBe(201);
  });

  it("refuses read-only app passwords", async () => {
    const bed = new Bed();
    expect((await bed.put("/dav/docs/a.txt", "x", { user: "ro" })).status).toBe(403);
    expect(await bed.files.stat(LAPTOP, SPACE, "a.txt")).toBeNull();
  });
});
