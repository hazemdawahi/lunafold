// webdav.md §12: the router's FilesService (Worker side + DO RPC) for B3's handler, driven with app-password
// principals that came from the real verification path, and the /dav mount in the Worker entry.
import { env, exports } from "cloudflare:workers";
import { beforeAll, describe, expect, it } from "vitest";
import { FilesError, crc32, crc32Hex, type FilesPrincipal } from "../../contracts/ts/src/files-service.ts";
import { normalizeAppPassword, sha256Hex } from "../src/lib/crypto.ts";
import { RouterFilesService } from "../src/worker/files-service.ts";
import { bootstrap, call, key, ok, type Deployment } from "./helpers/client.ts";

let dep: Deployment;
let rw: FilesPrincipal;
let ro: FilesPrincipal;
let rwId: string;
let ns: string;
let k = 9000;
const svc = new RouterFilesService(env, () => undefined);
const enc = new TextEncoder();

async function principal(name: string, readOnly: boolean): Promise<{ p: FilesPrincipal; id: string; password: string }> {
  const r = await ok(call("POST", "/v1/app-passwords", { token: dep.admin.token }, { name, spaces: null, readOnly }), 201);
  const v = await env.CONTROL.getByName("control").verifyAppPassword(await sha256Hex(normalizeAppPassword(r.password)!), "192.0.2.5");
  if (!v.ok || v.value === null) throw new Error("verification failed");
  return { p: v.value, id: r.appPassword.appPasswordId, password: r.password };
}

const body = (s: string) =>
  new ReadableStream<Uint8Array>({
    start(c) {
      c.enqueue(enc.encode(s));
      c.close();
    },
  });

async function rejects(p: Promise<unknown>, code: string): Promise<FilesError> {
  try {
    await p;
  } catch (err) {
    expect(err).toBeInstanceOf(FilesError);
    expect((err as FilesError).code).toBe(code);
    return err as FilesError;
  }
  throw new Error(`expected ${code}`);
}

beforeAll(async () => {
  dep = await bootstrap("none");
  ns = dep.space.spaceId;
  const a = await principal("Finder", false);
  rw = a.p;
  rwId = a.id;
  ro = (await principal("Reader", true)).p;
});

describe("RouterFilesService", () => {
  it("lists and resolves spaces and reports the caps", async () => {
    expect((await svc.listSpaces(rw)).map((s) => s.spaceId)).toEqual([ns]);
    expect((await svc.resolveSpace(rw, dep.space.davName.toLowerCase()))?.spaceId).toBe(ns);
    expect(await svc.resolveSpace(rw, "nope")).toBeNull();
    expect((await svc.caps()).webdavPutMaxBytes).toBe(100_000_000);
  });

  it("ingests a body into stored blobs and commits it", async () => {
    const text = "hello over webdav";
    const got = await svc.ingest(rw, body(text), { declaredLength: text.length, maxBytes: 1000 });
    expect(got.size).toBe(text.length);
    expect(got.crc32).toBe(crc32Hex(crc32(enc.encode(text))));
    expect(got.chunks).toEqual([{ sha256: await sha256Hex(text), size: text.length }]);
    const r = await svc.commit(rw, ns, {
      idempotencyKey: key(++k),
      changes: [{ op: "put", path: "dav.txt", base: { absent: true }, kind: "file", mtimeMs: 1_765_000_000_000, size: got.size, chunks: got.chunks, crc32: got.crc32, exec: false, contentId: got.contentId }],
    } as never);
    expect(r.seq).toBeGreaterThan(0);
    const e = await svc.stat(rw, ns, "dav.txt");
    expect(e?.etag).toBe(`"${got.contentId}"`);
    expect((await svc.list(rw, ns, "")).entries.map((x) => x.path)).toContain("dav.txt");
    const read = await svc.openRead(rw, ns, "dav.txt", { range: { offset: 6, length: 4 } });
    expect(read.status).toBe(206);
    expect(await new Response(read.body).text()).toBe("over");
    await rejects(svc.openRead(rw, ns, "dav.txt", { ifMatch: '"x"' }), "precondition_failed");
    await rejects(svc.openRead(rw, ns, "dav.txt", { range: { offset: 99 } }), "range_not_satisfiable");
  });

  it("enforces read-only passwords, size limits and the admin refusal", async () => {
    await rejects(svc.ingest(ro, body("x"), { declaredLength: 1, maxBytes: 10 }), "read_only");
    await rejects(svc.ingest(rw, body("too long"), { declaredLength: 8, maxBytes: 4 }), "too_large");
    await rejects(svc.ingest(rw, body("too long"), { declaredLength: null, maxBytes: 4 }), "too_large");
    await rejects(svc.locks.acquire(ro, ns, { path: "dav.txt", depth: 0, scope: "exclusive", kind: "webdav", reason: "webdav", informational: false, timeoutS: 60, owner: null }), "read_only");
    await rejects(svc.listSpaces({ kind: "admin", id: "admin", name: "admin" }), "unauthorized");
  });

  it("takes WebDAV locks, patches dead props under them and records implied bases", async () => {
    const lock = await svc.locks.acquire(rw, ns, { path: "dav.txt", depth: 0, scope: "exclusive", kind: "webdav", reason: "webdav", informational: false, timeoutS: 60, owner: "<D:href>me</D:href>" });
    expect(lock.token).toMatch(/^urn:uuid:/);
    expect(lock.baseEtag).toMatch(/^"[0-9a-f]{64}"$/);
    expect((await svc.locks.list(rw, ns, { path: "dav.txt", includeAncestors: true, includeDescendants: false })).length).toBe(1);
    const prop = { ns: "urn:x", name: "color", valueXml: "<x:color xmlns:x=\"urn:x\">red</x:color>" };
    await rejects(svc.props.patch(ro, ns, "dav.txt", [{ op: "set", prop }], { lockTokens: [] }), "read_only");
    const other = await principal("Other", false);
    await rejects(svc.props.patch(other.p, ns, "dav.txt", [{ op: "set", prop }], { lockTokens: [] }), "locked");
    expect((await svc.props.patch(rw, ns, "dav.txt", [{ op: "set", prop }], { lockTokens: [lock.token!] })).ok).toBe(true);
    expect((await svc.props.get(rw, ns, ["dav.txt"])).get("dav.txt")).toEqual([prop]);
    await rejects(svc.props.patch(rw, ns, "missing.txt", [{ op: "set", prop }], { lockTokens: [] }), "not_found");
    await svc.locks.release(rw, ns, lock.token!);
    await rejects(svc.locks.release(rw, ns, lock.token!), "not_found");
    await svc.seen.record(rw, ns, "dav.txt", lock.baseEtag!);
    expect(await svc.seen.get(rw, ns, "dav.txt")).toBe(lock.baseEtag);
  });

  it("drops a revoked password's access at once", async () => {
    await ok(call("DELETE", `/v1/app-passwords/${rwId}`, { token: dep.admin.token }), 204);
    await rejects(svc.stat(rw, ns, "dav.txt"), "unauthorized");
  });
});

describe("/dav mount", () => {
  it("routes /dav to the WebDAV handler before anything else", async () => {
    // B3 refuses plain http (SEC-23), so the mount is checked over https.
    const res = await exports.default.fetch(new Request("https://lunafold.example/dav/", { method: "OPTIONS" }));
    expect(res.status).toBe(200);
    expect(res.headers.get("DAV")).toContain("2");
    const unauth = await exports.default.fetch(new Request("https://lunafold.example/dav/", { method: "PROPFIND" }));
    expect(unauth.status).toBe(401);
    expect(unauth.headers.get("WWW-Authenticate")).toMatch(/^Basic/);
  });
});
