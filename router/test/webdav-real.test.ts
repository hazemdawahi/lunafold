// Integration phase 2 (docs/integration/router.md, worklist-router R11; harness need R2): B3's WebDAV client scenarios
// through the whole Worker (`/dav` routing, davContext, the real FilesService on the Durable Object, SQLite and R2), with
// the app password made by the API, so its hash also proves parity between router/src/lib/crypto.ts and the WebDAV
// normalization.
import { exports } from "cloudflare:workers";
import { beforeAll, describe, expect, it } from "vitest";
import { contentIdOf, crc32, crc32Hex } from "../../contracts/ts/src/files-service.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { lockTokenOf, multistatus, propText } from "../src/webdav/test/bed.ts";
import { bootstrap, call, key, ok, type Deployment, type Json } from "./helpers/client.ts";

const BASE = "https://router.test";
const FINDER = { "User-Agent": "WebDAVFS/3.0.0 (03008000) Darwin/24.0.0 (arm64)" };
const RCLONE = { "User-Agent": "rclone/v1.69.1" };
const enc = new TextEncoder();
let dep: Deployment;
let password: string;
let dav: string;
let k = 95_000;

function request(method: string, path: string, init: { headers?: Record<string, string>; body?: BodyInit | null; password?: string | null } = {}): Promise<Response> {
  const headers = new Headers(init.headers);
  const pw = init.password === undefined ? password : init.password;
  if (pw !== null) headers.set("Authorization", `Basic ${btoa(`lunafold:${pw}`)}`);
  return exports.default.fetch(new Request(BASE + path, { method, headers, body: init.body ?? null }));
}

const chunked = (text: string) =>
  new ReadableStream<Uint8Array>({
    start(c) {
      const bytes = enc.encode(text);
      for (let i = 0; i < bytes.length; i += 3) c.enqueue(bytes.slice(i, i + 3));
      c.close();
    },
  });

async function lock(path: string, headers: Record<string, string> = {}): Promise<string> {
  const body = '<?xml version="1.0" encoding="utf-8"?><D:lockinfo xmlns:D="DAV:"><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype><D:owner>test</D:owner></D:lockinfo>';
  const res = await request("LOCK", path, { headers: { Depth: "0", Timeout: "Second-600", ...headers }, body });
  expect(res.status).toBe(200);
  return lockTokenOf(res);
}

/** A laptop commit of `path` (another writer than the app password). */
async function laptopPut(path: string, text: string, base: Json = { any: true }): Promise<Json> {
  const bytes = enc.encode(text);
  const sha = await sha256Hex(bytes);
  expect([200, 201]).toContain((await call("PUT", `/v1/blobs/${sha}`, { token: dep.laptop.token }, bytes)).status);
  const chunks = [{ sha256: sha, size: bytes.byteLength }];
  const change = { op: "put", path, base, kind: "file", mtimeMs: 1_765_000_000_000, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks) };
  return ok(call("POST", `/v1/ns/${dep.space.spaceId}/commit`, { token: dep.laptop.token }, { idempotencyKey: key(++k), changes: [change], options: { autoParents: true } }));
}

beforeAll(async () => {
  dep = await bootstrap("none");
  const created = await ok(call("POST", "/v1/app-passwords", { token: dep.admin.token }, { name: "Finder", spaces: null }), 201);
  password = created.password;
  expect(typeof dep.space.davName).toBe("string");
  dav = `/dav/${dep.space.davName}`;
});

describe("WebDAV on the real FilesService (R11)", () => {
  it("Finder: mounts, saves under a lock with a refresh, writes AppleDouble files, and reads the file back (harness R2)", async () => {
    expect((await request("OPTIONS", "/dav/", { password: null, headers: FINDER })).headers.get("DAV")).toBe("1, 2");
    expect((await request("PROPFIND", "/dav/", { password: null, headers: { ...FINDER, Depth: "0" } })).status).toBe(401);
    expect((await request("PROPFIND", `${dav}/`, { headers: { ...FINDER, Depth: "1" } })).status).toBe(207);
    expect((await request("PUT", `${dav}/Report.docx`, { headers: { ...FINDER, "Content-Length": "0" }, body: "" })).status).toBe(201);
    const token = await lock(`${dav}/Report.docx`, FINDER);
    const put = await request("PUT", `${dav}/Report.docx`, { headers: { ...FINDER, "X-Expected-Entity-Length": "12", If: `(<${token}>)` }, body: chunked("docx content") });
    expect(put.status).toBe(204);
    expect((await request("LOCK", `${dav}/Report.docx`, { headers: { ...FINDER, If: `(<${token}>)`, Timeout: "Second-600" } })).status).toBe(200);
    expect((await request("PUT", `${dav}/._Report.docx`, { headers: FINDER, body: "appledouble" })).status).toBe(201);
    expect((await request("UNLOCK", `${dav}/Report.docx`, { headers: { ...FINDER, "Lock-Token": `<${token}>` } })).status).toBe(204);
    const get = await request("GET", `${dav}/Report.docx`, { headers: FINDER });
    expect([get.status, get.headers.get("Content-Length"), await get.text()]).toEqual([200, "12", "docx content"]);
    const range = await request("GET", `${dav}/Report.docx`, { headers: { ...FINDER, Range: "bytes=5-11" } });
    expect([range.status, await range.text()]).toEqual([206, "content"]);
    // The Worker keeps serving after the reads.
    // Bodies are always read: an unread download keeps its waitUntil writer blocked for the rest of the run.
    expect(await (await request("GET", `${dav}/._Report.docx`, { headers: FINDER })).text()).toBe("appledouble");
    expect((await request("DELETE", `${dav}/._Other.docx`, { headers: FINDER })).status).toBe(204);
  });

  it("rclone: MKCOL, PUT with X-OC-Mtime, listing, MOVE, DELETE", async () => {
    expect((await request("MKCOL", `${dav}/backup/`, { headers: RCLONE })).status).toBe(201);
    const put = await request("PUT", `${dav}/backup/photo.jpg`, { headers: { ...RCLONE, "X-OC-Mtime": "1735689600", "Content-Type": "image/jpeg" }, body: "jpeg" });
    expect([put.status, put.headers.get("X-OC-Mtime")]).toEqual([201, "accepted"]);
    const props = '<?xml version="1.0"?><d:propfind xmlns:d="DAV:"><d:prop><d:getlastmodified /><d:getcontentlength /><d:resourcetype /></d:prop></d:propfind>';
    const ms = await multistatus(await request("PROPFIND", `${dav}/backup/`, { headers: { ...RCLONE, Depth: "1" }, body: props }));
    expect(propText(ms.find((r) => r.href === `${dav}/backup/photo.jpg`)!, "{DAV:}getlastmodified")).toBe("Wed, 01 Jan 2025 00:00:00 GMT");
    expect((await request("MOVE", `${dav}/backup/photo.jpg`, { headers: { ...RCLONE, Destination: `${BASE}${dav}/backup/renamed.jpg`, Overwrite: "T" } })).status).toBe(201);
    expect((await request("DELETE", `${dav}/backup/renamed.jpg`, { headers: RCLONE })).status).toBe(204);
  });

  it("PUT bases: If-Match is strict, If-None-Match creates only, another writer's version gets a conflict copy", async () => {
    const first = await request("PUT", `${dav}/base.txt`, { body: "one" });
    expect(first.status).toBe(201);
    const etag = first.headers.get("ETag")!;
    expect((await request("PUT", `${dav}/base.txt`, { headers: { "If-Match": '"nope"' }, body: "x" })).status).toBe(412);
    expect((await request("PUT", `${dav}/base.txt`, { headers: { "If-None-Match": "*" }, body: "x" })).status).toBe(412);
    expect((await request("PUT", `${dav}/base.txt`, { headers: { "If-Match": etag }, body: "two" })).status).toBe(204);
    // The app password saw "two"; the laptop writes "three"; the app password's next blind save must not overwrite it.
    expect(await (await request("GET", `${dav}/base.txt`)).text()).toBe("two");
    await laptopPut("base.txt", "three");
    expect([201, 204]).toContain((await request("PUT", `${dav}/base.txt`, { body: "four" })).status);
    expect(await (await request("GET", `${dav}/base.txt`)).text()).toBe("three");
    expect((await request("PROPFIND", `${dav}/`, { headers: { Depth: "1" } })).status).toBe(207);
  });

  it("locks: another principal without the token gets 423, the holder writes and unlocks", async () => {
    await laptopPut("locked.txt", "v1", { absent: true });
    const token = await lock(`${dav}/locked.txt`);
    const other = await ok(call("POST", "/v1/app-passwords", { token: dep.admin.token }, { name: "Tablet", spaces: null }), 201);
    expect((await request("PUT", `${dav}/locked.txt`, { password: other.password, body: "x" })).status).toBe(423);
    expect((await request("PUT", `${dav}/locked.txt`, { headers: { If: `(<${token}>)` }, body: "v2" })).status).toBe(204);
    expect((await request("UNLOCK", `${dav}/locked.txt`, { headers: { "Lock-Token": `<${token}>` } })).status).toBe(204);
    // Unlocked: the other password's blind save of a version it never saw becomes a conflict copy (webdav.md §6 base 6).
    expect((await request("PUT", `${dav}/locked.txt`, { password: other.password, body: "v3" })).status).toBe(201);
    expect(await (await request("GET", `${dav}/locked.txt`)).text()).toBe("v2");
  });

  it("refuses recursive DELETE, MOVE and COPY of a folder holding protected members (F3)", async () => {
    await laptopPut("proj/.claude/settings.json", "{}", { absent: true });
    await laptopPut("proj/src/main.ts", "x", { absent: true });
    // Seen first, so no write below is held for confirmation (CR-16): the 403s are the protected rule's.
    expect(await (await request("GET", `${dav}/proj/src/main.ts`)).text()).toBe("x");
    for (const [method, headers] of [
      ["DELETE", {}],
      ["MOVE", { Destination: `${BASE}${dav}/proj-moved` }],
      ["COPY", { Destination: `${BASE}${dav}/proj-copy` }],
    ] as const) {
      const res = await request(method, `${dav}/proj`, { headers });
      expect([res.status, (await res.text()).includes("held this change")], method).toEqual([403, false]);
    }
    const del = await request("DELETE", `${dav}/proj/src/main.ts`);
    expect([del.status, await del.text()]).toEqual([204, ""]);
  });

  it("accepts the API's app password in every spelling the normalization allows (hash parity with B3)", async () => {
    const plain = password.replace(/^lfp-/, "");
    for (const pw of [password, password.toUpperCase(), plain, plain.replaceAll("-", ""), ` ${password} `]) {
      expect((await request("PROPFIND", `${dav}/`, { password: pw, headers: { Depth: "0" } })).status, pw.length.toString()).toBe(207);
    }
    expect((await request("PROPFIND", `${dav}/`, { password: password.slice(0, -1) + (password.endsWith("a") ? "b" : "a"), headers: { Depth: "0" } })).status).toBe(401);
  });
});
