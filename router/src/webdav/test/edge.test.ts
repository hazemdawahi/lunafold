// Edge cases added by the verification (B3-verify): writes that race the checks, a MOVE split that fails part way,
// concurrent clients, tombstone expiry, case variants of protected names, malformed and oversized input.
import { describe, expect, it } from "vitest";
import { FilesError, type FilesService } from "../../../../contracts/ts/src/files-service.ts";
import { capsFor, DEFAULTS } from "../../../../contracts/ts/src/index.ts";
import { handleWebDav } from "../index.ts";
import { Bed, PRINCIPALS, SPACE, type DavInit } from "./bed.ts";

/** The fake with `before` run ahead of every call of `method`. */
function around(bed: Bed, method: keyof FilesService, before: () => Promise<void> | void): FilesService {
  return new Proxy(bed.files, {
    get(target, prop, receiver) {
      const value = Reflect.get(target, prop, receiver);
      if (prop === method && typeof value === "function") {
        return async (...args: unknown[]) => {
          await before();
          return (value as (...a: unknown[]) => unknown).apply(target, args);
        };
      }
      return typeof value === "function" ? value.bind(target) : value;
    },
  });
}

async function send(bed: Bed, files: FilesService, method: string, path: string, init: DavInit = {}): Promise<Response> {
  await bed.dav("OPTIONS", "/dav/", { user: null }); // the bed hashes its passwords asynchronously
  return handleWebDav(bed.request(method, path, init), { ...bed.ctx, files });
}

/** Runs `write` once, before the first call of `method`. */
const once = (write: () => Promise<unknown>) => {
  let done = false;
  return async () => {
    if (done) return;
    done = true;
    await write();
  };
};

const conflictCopies = (bed: Bed) => bed.files.changeLog(SPACE).flatMap((c) => c.items.map((i) => i.path)).filter((p) => p.includes("(conflict from"));

describe("a write that lands while a PUT body is being ingested", () => {
  it("If-Match: 412 and no conflict copy", async () => {
    const bed = new Bed();
    const v1 = await bed.seed("a.txt", "v1");
    const files = around(bed, "ingest", once(() => bed.seed("a.txt", "laptop v2")));
    const res = await send(bed, files, "PUT", "/dav/docs/a.txt", { body: "phone", headers: { "If-Match": v1.etag! } });
    expect(res.status).toBe(412);
    expect(await bed.content("a.txt")).toBe("laptop v2");
    expect(conflictCopies(bed)).toEqual([]);
  });

  it("seen base: the phone's save becomes a conflict copy", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "v1");
    await bed.dav("GET", "/dav/docs/a.txt");
    const files = around(bed, "ingest", once(() => bed.seed("a.txt", "laptop v2")));
    const res = await send(bed, files, "PUT", "/dav/docs/a.txt", { body: "phone" });
    expect(res.status).toBe(201);
    expect(res.headers.get("Location")).toContain("conflict%20from%20Phone%20A");
    expect(await bed.content("a.txt")).toBe("laptop v2");
  });

  it("own version (base 6): the other writer's version is kept, the save becomes a conflict copy", async () => {
    const bed = new Bed();
    await bed.seed("mine.txt", "v1", PRINCIPALS.a);
    const files = around(bed, "ingest", once(() => bed.seed("mine.txt", "laptop v2")));
    const res = await send(bed, files, "PUT", "/dav/docs/mine.txt", { body: "phone v2" });
    expect(res.status).toBe(201);
    const copy = decodeURIComponent(res.headers.get("Location")!.replace("/dav/docs/", ""));
    expect(await bed.content("mine.txt")).toBe("laptop v2");
    expect(await bed.content(copy)).toBe("phone v2");
  });

  it("absent path (base 6): a file another writer created meanwhile is not replaced", async () => {
    const bed = new Bed();
    const files = around(bed, "ingest", once(() => bed.seed("new.txt", "laptop")));
    const res = await send(bed, files, "PUT", "/dav/docs/new.txt", { body: "phone" });
    expect(res.status).toBe(201);
    expect(res.headers.get("Location")).toMatch(/^\/dav\/docs\/new%20%28conflict%20from%20Phone%20A%20/);
    expect(await bed.content("new.txt")).toBe("laptop");
  });

  it("two app passwords creating the same file at once: one creates it, the other gets a conflict copy", async () => {
    const bed = new Bed();
    let arrived = 0;
    let open!: () => void;
    const gate = new Promise<void>((resolve) => (open = resolve));
    const files = around(bed, "ingest", async () => {
      if (++arrived === 2) open();
      await gate;
    });
    const [a, b] = await Promise.all([
      send(bed, files, "PUT", "/dav/docs/same.txt", { body: "from a" }),
      send(bed, files, "PUT", "/dav/docs/same.txt", { body: "from b", user: "b" }),
    ]);
    expect([a.status, b.status]).toEqual([201, 201]);
    const located = [a, b].filter((r) => r.headers.get("Location") !== null);
    expect(located).toHaveLength(1);
    const copy = decodeURIComponent(located[0]!.headers.get("Location")!.replace("/dav/docs/", ""));
    expect([await bed.content("same.txt"), await bed.content(copy)].sort()).toEqual(["from a", "from b"]);
  });
});

describe("retries and races of other methods", () => {
  it("a retried PUT whose first answer was lost overwrites its own version, also when seen.record failed", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "v1");
    await bed.dav("GET", "/dav/docs/a.txt");
    const files = new Proxy(bed.files, {
      get(target, prop, receiver) {
        const value = Reflect.get(target, prop, receiver);
        if (prop === "seen") return { ...target.seen, record: async () => Promise.reject(new FilesError("unavailable", "busy")) };
        return typeof value === "function" ? value.bind(target) : value;
      },
    });
    expect((await send(bed, files, "PUT", "/dav/docs/a.txt", { body: "v2" })).status).toBe(204);
    const retry = await bed.put("/dav/docs/a.txt", "v2");
    expect(retry.status).toBe(204);
    expect(conflictCopies(bed)).toEqual([]);
    expect(await bed.content("a.txt")).toBe("v2");
  });

  it("MKCOL that loses the race to another writer answers 405", async () => {
    const bed = new Bed();
    const files = around(bed, "commit", once(() => bed.seedDir("coll")));
    const res = await send(bed, files, "MKCOL", "/dav/docs/coll/");
    expect(res.status).toBe(405);
    expect(res.headers.get("Allow")).toContain("MKCOL");
  });

  it("two app passwords locking the same file at once: exactly one gets the lock", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    const results = await Promise.all([bed.lockResponse("/dav/docs/a.txt", { depth: "0" }), bed.lockResponse("/dav/docs/a.txt", { depth: "0", user: "b" })]);
    expect(results.map((r) => r.status).sort()).toEqual([200, 423]);
  });

  it("a MOVE split that fails part way keeps the parts already moved and returns the error (CR-35)", async () => {
    const bed = new Bed();
    await bed.seed("big/x.txt", "x");
    await bed.seed("big/y.txt", "y");
    await bed.seed("big/sub/z.txt", "z");
    let first = true;
    const messages: string[] = [];
    const files = new Proxy(bed.files, {
      get(target, prop, receiver) {
        if (prop === "commit") {
          return async (...args: Parameters<FilesService["commit"]>) => {
            const req = args[2];
            messages.push(req.message ?? "");
            if (first) {
              first = false;
              const limit = DEFAULTS.commitMaxAffectedEntries;
              throw new FilesError("too_large", "too many entries", { limitName: "commitMaxAffectedEntries", limit, actual: limit + 1 });
            }
            if (req.changes.some((c) => c.op === "move" && c.from === "big/sub")) throw new FilesError("unavailable", "busy");
            return target.commit(...args);
          };
        }
        const value = Reflect.get(target, prop, receiver);
        return typeof value === "function" ? value.bind(target) : value;
      },
    });
    const res = await send(bed, files, "MOVE", "/dav/docs/big/", { headers: { Destination: "/dav/docs/moved/" } });
    expect(res.status).toBe(503);
    expect(res.headers.get("Retry-After")).toBe("1");
    expect(await bed.content("moved/x.txt")).toBe("x");
    expect(await bed.content("moved/y.txt")).toBe("y");
    expect(await bed.stat("big/x.txt")).toBeNull();
    expect(await bed.content("big/sub/z.txt")).toBe("z");
    expect(await bed.stat("moved/sub")).toBeNull();
    expect(new Set(messages)).toEqual(new Set(["WebDAV MOVE"]));
  });
});

describe("tombstones (webdav.md §7.3)", () => {
  it("vouch for the If header only within webdavSeenTtlMs of the lock's expiry", async () => {
    const bed = new Bed();
    await bed.seed("doc.txt", "v1");
    const token = await bed.lock("/dav/docs/doc.txt", { depth: "0", timeout: "Second-60" });
    bed.now += 60_000 + DEFAULTS.webdavSeenTtlMs;
    const res = await bed.put("/dav/docs/doc.txt", "late", { headers: { If: `(<${token}>)` } });
    expect(res.status).toBe(412);
    expect(await bed.content("doc.txt")).toBe("v1");
  });
});

describe("case variants of protected and never-synced names (state.md §10.3, §10.4)", () => {
  it("are refused in a case-insensitive space, where the laptop's disk treats them as the same file", async () => {
    const bed = new Bed({ caseInsensitive: true });
    for (const path of [".VSCODE/tasks.json", ".Claude/settings.json", "proj/.MCP.json", ".Git/config", ".IDEA/x.xml", ".EnvRC"]) {
      const res = await bed.put(`/dav/docs/${path}`, "x");
      expect(res.status, path).toBe(403);
      expect(await res.text(), path).toContain("protected");
    }
    for (const path of [".ENV", "KEY.PEM", "Id_Rsa", ".Env.Local", "x/.SSH/config"]) {
      const res = await bed.put(`/dav/docs/${path}`, "x");
      expect(res.status, path).toBe(403);
      expect(await res.text(), path).toContain("never syncs");
    }
    expect((await bed.dav("MKCOL", "/dav/docs/.VSCODE/")).status).toBe(403);
    expect((await bed.lockResponse("/dav/docs/.Vscode", { depth: "0" })).status).toBe(403);
    await bed.seed("tasks.json", "{}");
    expect((await bed.dav("COPY", "/dav/docs/tasks.json", { headers: { Destination: "/dav/docs/.Husky" } })).status).toBe(403);
    expect((await bed.put("/dav/docs/.Env.Example", "x")).status).toBe(201);
    expect((await bed.put("/dav/docs/Notes.md", "x")).status).toBe(201);
    expect(await bed.stat(".VSCODE")).toBeNull();
  });

  it("allow case variants of exception paths, as FilesService does (R14, webdav.md §1)", async () => {
    const bed = new Bed({ caseInsensitive: true });
    await bed.seedDir(".git/Objects/ab");
    expect((await bed.put("/dav/docs/.git/Objects/ab/cd", "blob")).status).toBe(201);
    expect((await bed.put("/dav/docs/.git/Config", "x")).status).toBe(403);
  });

  it("are ordinary names in a case-sensitive space", async () => {
    const bed = new Bed({ caseInsensitive: false });
    expect((await bed.dav("MKCOL", "/dav/docs/.VSCODE/")).status).toBe(201);
    expect((await bed.put("/dav/docs/.VSCODE/tasks.json", "x")).status).toBe(201);
    expect((await bed.put("/dav/docs/.vscode", "x")).status).toBe(403);
  });
});

describe("the 413 text of webdav.md §8", () => {
  it("names the cap, suggests sync, and suggests Paid only on Free", async () => {
    const free = await new Bed({ caps: capsFor("free") }).dav("PUT", "/dav/docs/big.bin", { headers: { "X-Expected-Entity-Length": "8388609" } });
    expect(free.status).toBe(413);
    const freeText = await free.text();
    expect(freeText).toContain("8388608 bytes");
    expect(freeText).toContain("laptop");
    expect(freeText).toContain("Paid");
    const paid = await new Bed({ caps: capsFor("paid") }).dav("PUT", "/dav/docs/big.bin", { headers: { "X-Expected-Entity-Length": "100000001" } });
    expect(paid.status).toBe(413);
    const paidText = await paid.text();
    expect(paidText).toContain("100000000 bytes");
    expect(paidText).not.toContain("Paid");
  });
});

describe("malformed and oversized input", () => {
  it("answers 400 for malformed If, Destination and Lock-Token headers", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    expect((await bed.put("/dav/docs/a.txt", "y", { headers: { If: "garbage" } })).status).toBe(400);
    expect((await bed.dav("COPY", "/dav/docs/a.txt", { headers: { Destination: "https://router.test/dav/docs/b.txt#frag" } })).status).toBe(400);
    expect((await bed.dav("COPY", "/dav/docs/a.txt", { headers: { Destination: "/dav/docs/b%ZZ" } })).status).toBe(400);
    expect((await bed.dav("UNLOCK", "/dav/docs/a.txt", { headers: { "Lock-Token": "<>" } })).status).toBe(400);
    expect((await bed.dav("PROPFIND", "/dav/docs/", { headers: { Depth: "1, 1" } })).status).toBe(400);
    expect((await bed.dav("GET", "/dav/docs/a.txt", { headers: { Authorization: "Basic %%%" } })).status).toBe(401);
    expect(await bed.content("a.txt")).toBe("x");
  });

  it("refuses XML bodies above webdavXmlBodyMaxBytes for PROPPATCH and LOCK, declared or streamed (413)", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    const big = "x".repeat(DEFAULTS.webdavXmlBodyMaxBytes + 1);
    expect((await bed.dav("PROPPATCH", "/dav/docs/a.txt", { body: big })).status).toBe(413);
    const stream = new ReadableStream<Uint8Array>({
      start(c) {
        for (let i = 0; i <= DEFAULTS.webdavXmlBodyMaxBytes / 4096; i++) c.enqueue(new Uint8Array(4096).fill(0x20));
        c.close();
      },
    });
    expect((await bed.dav("LOCK", "/dav/docs/a.txt", { body: stream, headers: { Depth: "0" } })).status).toBe(413);
    expect(await bed.files.locks.list(PRINCIPALS.a, SPACE, { path: "a.txt", includeAncestors: false, includeDescendants: false })).toEqual([]);
  });

  it("If-None-Match is a precondition of DELETE, COPY and MOVE too (webdav.md §9)", async () => {
    const bed = new Bed();
    const entry = await bed.seed("a.txt", "x");
    expect((await bed.dav("DELETE", "/dav/docs/a.txt", { headers: { "If-None-Match": "*" } })).status).toBe(412);
    expect((await bed.dav("DELETE", "/dav/docs/a.txt", { headers: { "If-None-Match": entry.etag! } })).status).toBe(412);
    expect((await bed.dav("COPY", "/dav/docs/a.txt", { headers: { Destination: "/dav/docs/b.txt", "If-None-Match": entry.etag! } })).status).toBe(412);
    expect((await bed.dav("MOVE", "/dav/docs/a.txt", { headers: { Destination: "/dav/docs/b.txt", "If-None-Match": "*" } })).status).toBe(412);
    expect(await bed.stat("b.txt")).toBeNull();
    expect((await bed.dav("MOVE", "/dav/docs/a.txt", { headers: { Destination: "/dav/docs/b.txt", "If-None-Match": '"other"' } })).status).toBe(201);
    expect((await bed.dav("DELETE", "/dav/docs/b.txt", { headers: { "If-None-Match": '"other"' } })).status).toBe(204);
  });

  it("an If list tagged with a resource of another space is false (412)", async () => {
    const bed = new Bed();
    await bed.seed("a.txt", "x");
    const token = await bed.lock("/dav/docs/a.txt", { depth: "0" });
    expect((await bed.put("/dav/docs/a.txt", "y", { headers: { If: `<https://router.test/dav/other/a.txt> (<${token}>)` } })).status).toBe(412);
    expect((await bed.put("/dav/docs/a.txt", "y", { headers: { If: `</dav/docs/a.txt> (<${token}>)` } })).status).toBe(204);
  });
});
