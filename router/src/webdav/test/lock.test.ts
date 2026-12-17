// webdav.md §7.3: LOCK, refresh, lock-null resources, limits, tombstones and UNLOCK.
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../../../contracts/ts/src/index.ts";
import { requestedTimeout } from "../lock.ts";
import { Bed, lockTokenOf, multistatus, OTHER_SPACE, OWNER, PRINCIPALS, SPACE } from "./bed.ts";

const lockOf = async (bed: Bed, path: string) => (await bed.files.locks.list(OWNER, SPACE, { path, includeAncestors: false, includeDescendants: false }))[0];

describe("LOCK (webdav.md §7.3)", () => {
  it("locks an existing file: 200, Lock-Token, lockdiscovery with the activelock, and a seen record", async () => {
    const bed = new Bed();
    const entry = await bed.seed("doc.docx", "v1");
    const res = await bed.lockResponse("/dav/docs/doc.docx", { depth: "0", owner: "litmus test suite", timeout: "Second-600" });
    expect(res.status).toBe(200);
    const token = lockTokenOf(res);
    expect(token).toMatch(/^urn:uuid:[0-9a-f-]{36}$/);
    const body = await res.text();
    expect(body).toContain('<D:prop xmlns:D="DAV:"><D:lockdiscovery><D:activelock>');
    expect(body).toContain("<D:locktype><D:write/></D:locktype><D:lockscope><D:exclusive/></D:lockscope><D:depth>0</D:depth>");
    expect(body).toContain("<D:owner>litmus test suite</D:owner><D:timeout>Second-600</D:timeout>");
    expect(body).toContain(`<D:locktoken><D:href>${token}</D:href></D:locktoken><D:lockroot><D:href>/dav/docs/doc.docx</D:href></D:lockroot>`);
    expect(await lockOf(bed, "doc.docx")).toMatchObject({ kind: "webdav", reason: "webdav", informational: false, timeoutS: 600, lockNull: false, baseEtag: entry.etag });
    expect(await bed.files.seen.get(PRINCIPALS.a, SPACE, "doc.docx")).toBe(entry.etag);
  });

  it("locks an unmapped URL as a lock-null resource (201) that a PUT with the token creates", async () => {
    const bed = new Bed();
    const res = await bed.lockResponse("/dav/docs/unmapped_url", { depth: "0" });
    expect(res.status).toBe(201);
    const token = lockTokenOf(res);
    expect(await bed.stat("unmapped_url")).toBeNull();
    expect(bed.files.head(SPACE)).toBe(0);
    expect((await bed.put("/dav/docs/unmapped_url", "x", { headers: { If: `(<${token}>)` } })).status).toBe(201);
    expect(await lockOf(bed, "unmapped_url")).toMatchObject({ lockNull: false });
    expect((await bed.dav("UNLOCK", "/dav/docs/unmapped_url", { headers: { "Lock-Token": `<${token}>` } })).status).toBe(204);
  });

  it("leaves nothing behind when a lock-null resource is unlocked without a PUT", async () => {
    const bed = new Bed();
    const token = await bed.lock("/dav/docs/tmp.txt", { depth: "0" });
    expect((await bed.dav("UNLOCK", "/dav/docs/tmp.txt", { headers: { "Lock-Token": `<${token}>` } })).status).toBe(204);
    expect((await bed.dav("PROPFIND", "/dav/docs/tmp.txt", { headers: { Depth: "0" } })).status).toBe(404);
  });

  it("answers 409 for a missing parent and 423 with no-conflicting-lock for a conflict", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    expect((await bed.lockResponse("/dav/docs/nope/x.txt", { depth: "0" })).status).toBe(409);
    await bed.lock("/dav/docs/a.txt", { depth: "0" });
    const res = await bed.lockResponse("/dav/docs/a.txt", { depth: "0", user: "b" });
    expect(res.status).toBe(423);
    expect(await res.text()).toContain("<D:no-conflicting-lock><D:href>/dav/docs/a.txt</D:href></D:no-conflicting-lock>");
    // The same principal without the token is refused too (litmus notowner_lock uses the same credentials).
    expect((await bed.lockResponse("/dav/docs/a.txt", { depth: "0" })).status).toBe(423);
  });

  it("allows shared locks together but no exclusive one over them (litmus double_sharedlock)", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    await bed.lock("/dav/docs/a.txt", { depth: "0", scope: "shared" });
    const second = await bed.lock("/dav/docs/a.txt", { depth: "0", scope: "shared", user: "b" });
    expect((await bed.lockResponse("/dav/docs/a.txt", { depth: "0" })).status).toBe(423);
    expect((await bed.dav("UNLOCK", "/dav/docs/a.txt", { user: "b", headers: { "Lock-Token": `<${second}>` } })).status).toBe(204);
  });

  it("checks Depth: 1 is 400, infinity on the space root is 403, depth 0 on it is fine", async () => {
    const bed = new Bed();
    await bed.seedDir("d");
    expect((await bed.lockResponse("/dav/docs/d/", { depth: "1" })).status).toBe(400);
    expect((await bed.lockResponse("/dav/docs/", { depth: "infinity" })).status).toBe(403);
    expect((await bed.lockResponse("/dav/docs/")).status).toBe(403);
    expect((await bed.lockResponse("/dav/docs/", { depth: "0" })).status).toBe(200);
    const res = await bed.lockResponse("/dav/docs/d/");
    expect(res.status).toBe(200);
    expect(await res.text()).toContain("<D:depth>infinity</D:depth>");
  });

  it("clamps Timeout to webdavLockTimeoutMaxS and falls back to the owner's setting", async () => {
    expect(requestedTimeout("Second-100")).toBe(100);
    expect(requestedTimeout("Infinite, Second-4100000000")).toBe(DEFAULTS.webdavLockTimeoutMaxS);
    expect(requestedTimeout("Second-99999")).toBe(DEFAULTS.webdavLockTimeoutMaxS);
    expect(requestedTimeout("Second-0")).toBe(1);
    expect(requestedTimeout("bogus, Second-30")).toBe(30);
    expect(requestedTimeout("bogus")).toBeNull();
    const bed = new Bed();
    bed.settings = { ...bed.settings, webdavLockTimeoutDefaultS: 300 };
    await bed.seed("a.txt", "x");
    await bed.lock("/dav/docs/a.txt", { depth: "0" });
    expect((await lockOf(bed, "a.txt"))!.timeoutS).toBe(300);
    await bed.seed("b.txt", "x");
    await bed.lock("/dav/docs/b.txt", { depth: "0", timeout: "Infinite" });
    expect((await lockOf(bed, "b.txt"))!.timeoutS).toBe(DEFAULTS.webdavLockTimeoutMaxS);
  });

  it("caps live locks and lock-null records per app password over all its spaces (429)", { timeout: 60_000 }, async () => {
    const bed = new Bed();
    for (let i = 0; i < DEFAULTS.locksPerPrincipalMax - 1; i++) await bed.lock(`/dav/docs/n${i}`, { depth: "0", timeout: "Second-1000" });
    await bed.lock("/dav/other/last", { depth: "0", timeout: "Second-2000" });
    const res = await bed.lockResponse("/dav/docs/one-more", { depth: "0" });
    expect(res.status).toBe(429);
    expect(res.headers.get("Retry-After")).toBe("1000");
    expect((await bed.lockResponse("/dav/docs/one-more", { depth: "0", user: "b" })).status).toBe(201);
    expect(await bed.files.locks.list(OWNER, OTHER_SPACE, { path: "", includeAncestors: false, includeDescendants: true })).toHaveLength(1);
  });

  it("refuses bad lockinfo bodies, oversized owners, protected paths and symlinks", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    const lock = (body: string, path = "/dav/docs/a.txt") => bed.dav("LOCK", path, { body, headers: { Depth: "0" } });
    expect((await lock('<D:lockinfo xmlns:D="DAV:"><D:locktype><D:write/></D:locktype></D:lockinfo>')).status).toBe(400);
    expect((await lock('<D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope></D:lockinfo>')).status).toBe(400);
    expect((await lock('<D:propfind xmlns:D="DAV:"/>')).status).toBe(400);
    expect((await bed.lockResponse("/dav/docs/a.txt", { depth: "0", owner: "o".repeat(4097) })).status).toBe(400);
    await bed.seed(".vscode/settings.json", "{}");
    expect((await bed.lockResponse("/dav/docs/.vscode/settings.json", { depth: "0" })).status).toBe(403);
    expect((await bed.lockResponse("/dav/docs/.env", { depth: "0" })).status).toBe(403);
    await bed.seedSymlink("link", "a.txt");
    expect((await bed.lockResponse("/dav/docs/link", { depth: "0" })).status).toBe(404);
  });
});

describe("LOCK refresh", () => {
  it("refreshes with the If token: 200 with lockdiscovery, no Lock-Token header, new expiry", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    const token = await bed.lock("/dav/docs/a.txt", { depth: "0", timeout: "Second-600" });
    bed.now += 300_000;
    const res = await bed.dav("LOCK", "/dav/docs/a.txt", { headers: { If: `(<${token}>)`, Timeout: "Second-600" } });
    expect(res.status).toBe(200);
    expect(res.headers.get("Lock-Token")).toBeNull();
    expect(await res.text()).toContain("<D:timeout>Second-600</D:timeout>");
    expect((await lockOf(bed, "a.txt"))!.expiresAt).toBe(bed.now + 600_000);
  });

  it("refreshes a collection lock through a member URL (litmus indirect_refresh)", async () => {
    const bed = new Bed();
    await bed.seed("coll/lockme.txt", "x");
    const token = await bed.lock("/dav/docs/coll/", { depth: "infinity" });
    const res = await bed.dav("LOCK", "/dav/docs/coll/lockme.txt", { headers: { If: `(<${token}>)` } });
    expect(res.status).toBe(200);
    expect(await res.text()).toContain("<D:lockroot><D:href>/dav/docs/coll/</D:href></D:lockroot>");
  });

  it("answers 412 lock-token-matches-request-uri for unknown, foreign or expired tokens and 400 without exactly one token", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    await bed.seed("b.txt", "x");
    const token = await bed.lock("/dav/docs/a.txt", { depth: "0", timeout: "Second-60" });
    const other = await bed.dav("LOCK", "/dav/docs/b.txt", { headers: { If: `(<${token}>)` } });
    expect(other.status).toBe(412);
    expect(await other.text()).toContain("<D:lock-token-matches-request-uri/>");
    expect((await bed.dav("LOCK", "/dav/docs/a.txt", { user: "b", headers: { If: `(<${token}>)` } })).status).toBe(412);
    expect((await bed.dav("LOCK", "/dav/docs/a.txt")).status).toBe(400);
    expect((await bed.dav("LOCK", "/dav/docs/a.txt", { headers: { If: `(<${token}>) (<urn:uuid:other>)` } })).status).toBe(400);
    bed.now += 61_000;
    expect((await bed.dav("LOCK", "/dav/docs/a.txt", { headers: { If: `(<${token}>)` } })).status).toBe(412);
  });
});

describe("UNLOCK", () => {
  it("accepts the token with or without angle brackets (Windows)", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    const t1 = await bed.lock("/dav/docs/a.txt", { depth: "0" });
    expect((await bed.dav("UNLOCK", "/dav/docs/a.txt", { headers: { "Lock-Token": `<${t1}>` } })).status).toBe(204);
    const t2 = await bed.lock("/dav/docs/a.txt", { depth: "0" });
    expect((await bed.dav("UNLOCK", "/dav/docs/a.txt", { headers: { "Lock-Token": t2 } })).status).toBe(204);
    expect(await lockOf(bed, "a.txt")).toBeUndefined();
  });

  it("answers 400 without a token, 409 for a token of no lock here, 403 for another principal's lock", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    await bed.seed("b.txt", "x");
    const token = await bed.lock("/dav/docs/a.txt", { depth: "0" });
    expect((await bed.dav("UNLOCK", "/dav/docs/a.txt")).status).toBe(400);
    const bogus = await bed.dav("UNLOCK", "/dav/docs/a.txt", { user: "b", headers: { "Lock-Token": "<opaquelocktoken:foobar>" } });
    expect(bogus.status).toBe(409);
    expect(await bogus.text()).toContain("lock-token-matches-request-uri");
    expect((await bed.dav("UNLOCK", "/dav/docs/b.txt", { headers: { "Lock-Token": `<${token}>` } })).status).toBe(409);
    expect((await bed.dav("UNLOCK", "/dav/docs/a.txt", { user: "b", headers: { "Lock-Token": `<${token}>` } })).status).toBe(403);
    expect(await lockOf(bed, "a.txt")).toBeDefined();
  });

  it("unlocks a member through its collection's depth-infinity lock", async () => {
    const bed = new Bed();
    await bed.seed("coll/x.txt", "x");
    const token = await bed.lock("/dav/docs/coll/", { depth: "infinity" });
    expect((await bed.dav("UNLOCK", "/dav/docs/coll/x.txt", { headers: { "Lock-Token": `<${token}>` } })).status).toBe(204);
  });
});

describe("locks across principals and the web page", () => {
  it("another principal's lock blocks DELETE, MOVE, COPY onto, PROPPATCH and PUT (litmus notowner_modify)", async () => {
    const bed = new Bed();
    await bed.seed("lockme", "x");
    await bed.seed("notlocked", "y");
    await bed.lock("/dav/docs/lockme", { depth: "0" });
    const b = { user: "b" as const };
    expect((await bed.dav("DELETE", "/dav/docs/lockme", b)).status).toBe(423);
    expect((await bed.dav("MOVE", "/dav/docs/lockme", { ...b, headers: { Destination: "/dav/docs/whocares" } })).status).toBe(423);
    expect((await bed.dav("COPY", "/dav/docs/notlocked", { ...b, headers: { Destination: "/dav/docs/lockme" } })).status).toBe(423);
    expect(
      (await bed.dav("PROPPATCH", "/dav/docs/lockme", { ...b, body: '<D:propertyupdate xmlns:D="DAV:"><D:set><D:prop><x xmlns="urn:x">1</x></D:prop></D:set></D:propertyupdate>' })).status,
    ).toBe(423);
    expect((await bed.put("/dav/docs/lockme", "z", b)).status).toBe(423);
    const listing = await multistatus(await bed.dav("PROPFIND", "/dav/docs/lockme", { ...b, headers: { Depth: "0" } }));
    expect(listing[0]!.props.get("{DAV:}lockdiscovery")!.status).toBe(200);
  });

  it("the owner's forced release from the web page frees the path for others", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    const token = await bed.lock("/dav/docs/a.txt", { depth: "0" });
    await bed.files.locks.release(OWNER, SPACE, token, { force: true });
    expect((await bed.put("/dav/docs/a.txt", "b's", { user: "b" })).status).toBe(201);
  });
});
