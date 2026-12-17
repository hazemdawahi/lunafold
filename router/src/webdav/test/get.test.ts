// webdav.md §5: GET and HEAD on files, collections, lock-null resources; the seen record only GET writes (IM-24).
import { describe, expect, it } from "vitest";
import { FilesError, type FilesService } from "../../../../contracts/ts/src/files-service.ts";
import { capsFor } from "../../../../contracts/ts/src/index.ts";
import { handleWebDav } from "../index.ts";
import { Bed, PRINCIPALS, SPACE } from "./bed.ts";

const TEXT = "0123456789abcdefghij";

describe("GET and HEAD on files", () => {
  it("serves the bytes with the headers of files-api.md §9.1 and the /dav security headers", async () => {
    const bed = new Bed();
    const entry = await bed.seed("dir/My File.txt", TEXT, undefined, { mtimeMs: Date.UTC(2025, 0, 1, 12) });
    const res = await bed.dav("GET", "/dav/docs/dir/My%20File.txt");
    expect(res.status).toBe(200);
    expect(await res.text()).toBe(TEXT);
    expect(res.headers.get("Content-Length")).toBe("20");
    expect(res.headers.get("ETag")).toBe(entry.etag);
    expect(res.headers.get("Last-Modified")).toBe("Wed, 01 Jan 2025 12:00:00 GMT");
    expect(res.headers.get("Accept-Ranges")).toBe("bytes");
    expect(res.headers.get("Content-Type")).toBe("text/plain; charset=utf-8");
    expect(res.headers.get("Content-Disposition")).toBe(`attachment; filename="My File.txt"; filename*=UTF-8''My%20File.txt`);
    expect(res.headers.get("Content-Security-Policy")).toBe("sandbox");
    expect(res.headers.get("X-Content-Type-Options")).toBe("nosniff");
  });

  it("answers a single Range with 206 and ignores multi-range or malformed ones", async () => {
    const bed = new Bed();
    await bed.seed("a.bin", TEXT);
    const part = await bed.dav("GET", "/dav/docs/a.bin", { headers: { Range: "bytes=2-5" } });
    expect(part.status).toBe(206);
    expect(part.headers.get("Content-Range")).toBe("bytes 2-5/20");
    expect(part.headers.get("Content-Length")).toBe("4");
    expect(await part.text()).toBe("2345");
    const suffix = await bed.dav("GET", "/dav/docs/a.bin", { headers: { Range: "bytes=-3" } });
    expect(await suffix.text()).toBe("hij");
    const open = await bed.dav("GET", "/dav/docs/a.bin", { headers: { Range: "bytes=18-" } });
    expect(open.headers.get("Content-Range")).toBe("bytes 18-19/20");
    for (const range of ["bytes=0-1,3-4", "bytes=x-y", "bytes=5-2"]) {
      const full = await bed.dav("GET", "/dav/docs/a.bin", { headers: { Range: range } });
      expect(full.status, range).toBe(200);
      expect(await full.text()).toBe(TEXT);
    }
    const unsat = await bed.dav("GET", "/dav/docs/a.bin", { headers: { Range: "bytes=50-60" } });
    expect(unsat.status).toBe(416);
    expect(unsat.headers.get("Content-Range")).toBe("bytes */20");
  });

  it("honours If-Range only when it names the current version", async () => {
    const bed = new Bed();
    const entry = await bed.seed("a.bin", TEXT);
    const same = await bed.dav("GET", "/dav/docs/a.bin", { headers: { Range: "bytes=0-0", "If-Range": entry.etag! } });
    expect(same.status).toBe(206);
    const stale = await bed.dav("GET", "/dav/docs/a.bin", { headers: { Range: "bytes=0-0", "If-Range": '"old"' } });
    expect(stale.status).toBe(200);
  });

  it("applies If-Match (412), If-None-Match and If-Modified-Since (304)", async () => {
    const bed = new Bed();
    const entry = await bed.seed("a.txt", TEXT, undefined, { mtimeMs: Date.UTC(2025, 0, 1) });
    expect((await bed.dav("GET", "/dav/docs/a.txt", { headers: { "If-Match": '"nope"' } })).status).toBe(412);
    expect((await bed.dav("GET", "/dav/docs/a.txt", { headers: { "If-Match": `"x", ${entry.etag}` } })).status).toBe(200);
    expect((await bed.dav("GET", "/dav/docs/a.txt", { headers: { "If-Match": "*" } })).status).toBe(200);
    const nm = await bed.dav("GET", "/dav/docs/a.txt", { headers: { "If-None-Match": `W/${entry.etag}` } });
    expect(nm.status).toBe(304);
    expect(nm.headers.get("ETag")).toBe(entry.etag);
    expect(await nm.text()).toBe("");
    expect((await bed.dav("GET", "/dav/docs/a.txt", { headers: { "If-Modified-Since": "Wed, 01 Jan 2025 00:00:00 GMT" } })).status).toBe(304);
    expect((await bed.dav("GET", "/dav/docs/a.txt", { headers: { "If-Modified-Since": "Tue, 31 Dec 2024 00:00:00 GMT" } })).status).toBe(200);
    expect((await bed.dav("GET", "/dav/docs/a.txt", { headers: { "If-Unmodified-Since": "Tue, 31 Dec 2024 00:00:00 GMT" } })).status).toBe(412);
  });

  it("GET records the implied base; HEAD does not", async () => {
    const bed = new Bed();
    const entry = await bed.seed("a.txt", TEXT);
    const head = await bed.dav("HEAD", "/dav/docs/a.txt");
    expect(head.status).toBe(200);
    expect(head.headers.get("Content-Length")).toBe("20");
    expect(head.headers.get("ETag")).toBe(entry.etag);
    expect(await head.text()).toBe("");
    expect(await bed.files.seen.get(PRINCIPALS.a, SPACE, "a.txt")).toBeNull();
    await bed.dav("GET", "/dav/docs/a.txt");
    expect(await bed.files.seen.get(PRINCIPALS.a, SPACE, "a.txt")).toBe(entry.etag);
    expect(await bed.files.seen.get(PRINCIPALS.b, SPACE, "a.txt")).toBeNull();
    // A 304 tells the client its cached copy is current: that copy is what it saw.
    expect((await bed.dav("GET", "/dav/docs/a.txt", { user: "b", headers: { "If-None-Match": entry.etag! } })).status).toBe(304);
    expect(await bed.files.seen.get(PRINCIPALS.b, SPACE, "a.txt")).toBe(entry.etag);
  });

  it("answers 403 with a text body above downloadMaxChunkReads, for GET and HEAD", async () => {
    const bed = new Bed({ caps: { ...capsFor("free"), downloadMaxChunkReads: 2 }, ingestChunkBytes: 4 });
    await bed.seed("big.bin", TEXT);
    for (const method of ["GET", "HEAD"]) {
      const res = await bed.dav(method, "/dav/docs/big.bin");
      expect(res.status, method).toBe(403);
      expect(res.headers.get("Content-Type")).toBe("text/plain; charset=utf-8");
      if (method === "GET") expect(await res.text()).toContain("laptop");
    }
  });

  it("serves an empty file", async () => {
    const bed = new Bed();
    await bed.seed("empty.txt", "");
    const res = await bed.dav("GET", "/dav/docs/empty.txt");
    expect(res.status).toBe(200);
    expect(res.headers.get("Content-Length")).toBe("0");
    expect(await res.text()).toBe("");
  });

  it("retries once when the file changes between the check and the read", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", TEXT);
    let failures = 1;
    const files = new Proxy(bed.files, {
      get(target, prop, receiver) {
        if (prop === "openRead") {
          return async (...args: Parameters<FilesService["openRead"]>) => {
            if (failures-- > 0) throw new FilesError("precondition_failed", "changed");
            return target.openRead(...args);
          };
        }
        const value = Reflect.get(target, prop, receiver);
        return typeof value === "function" ? value.bind(target) : value;
      },
    });
    const res = await handleWebDav(bed.request("GET", "/dav/docs/a.txt"), { ...bed.ctx, files });
    expect(res.status).toBe(200);
    expect(await res.text()).toBe(TEXT);
  });
});

describe("GET on collections, lock-null resources and symlinks", () => {
  it("lists member names as plain text, without symlinks", async () => {
    const bed = new Bed();
    await bed.seed("d/b.txt", "x");
    await bed.seed("d/a.txt", "x");
    await bed.seedDir("d/sub");
    await bed.seedSymlink("d/link", "a.txt");
    const res = await bed.dav("GET", "/dav/docs/d/");
    expect(res.status).toBe(200);
    expect(res.headers.get("Content-Type")).toBe("text/plain; charset=utf-8");
    expect(await res.text()).toBe("sub\na.txt\nb.txt\n");
    expect((await bed.dav("GET", "/dav/docs/d/", { headers: { "If-Match": '"x"' } })).status).toBe(412);
    expect((await bed.dav("GET", "/dav/docs/d/link")).status).toBe(404);
    expect((await bed.dav("HEAD", "/dav/docs/")).status).toBe(200);
  });

  it("serves a lock-null resource as an empty file and a missing one as 404", async () => {
    const bed = new Bed();
    await bed.lock("/dav/docs/new.docx", { depth: "0" });
    const res = await bed.dav("GET", "/dav/docs/new.docx");
    expect(res.status).toBe(200);
    expect(await res.text()).toBe("");
    expect((await bed.dav("GET", "/dav/docs/none.docx")).status).toBe(404);
  });
});
