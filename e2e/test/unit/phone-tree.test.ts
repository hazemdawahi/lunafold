// Phone.tree walks a namespace one folder listing at a time (files-api.md §7.2), so it is no snapshot: a folder that a
// device deletes after its parent was listed answers 404 not_found. The walk skips such a folder once its own entry
// (§7.3) shows it is gone, and still throws when the router says a live folder is missing. Served by a fake router.
import { createServer, type Server } from "node:http";
import { afterEach, describe, expect, it } from "vitest";
import { HttpError } from "../../src/http.ts";
import { harnessEnv, port } from "../../src/paths.ts";
import { Phone, type Entry } from "../../src/phone.ts";

const routerPort = port(harnessEnv().portBase, "testRouter");
const NS = "spc_tree";

interface Fake {
  /** Listing pages per folder (a folder missing here answers 404). */
  pages: Record<string, Entry[][]>;
  /** What GET /entry answers per path (missing: 404). */
  entries: Record<string, Entry>;
  /** Folder → listing calls after which it is deleted (its listing and entry then answer 404). */
  deleteAfter?: Record<string, number>;
}

let server: Server | null = null;

afterEach(async () => {
  const s = server;
  server = null;
  if (s !== null) await new Promise<void>((resolve) => s.close(() => resolve()));
});

async function serve(fake: Fake): Promise<Phone> {
  let listings = 0;
  const gone = new Set<string>();
  const notFound = (path: string): string => JSON.stringify({ error: { code: "not_found", message: "no such directory", retryable: false, details: { path } } });
  server = createServer((req, res) => {
    const url = new URL(req.url ?? "/", "http://localhost");
    const path = url.searchParams.get("path") ?? "";
    const send = (status: number, body: string): void => {
      // No keep-alive: each test serves a new fake on the same port, and a pooled connection to the last one is reset.
      res.writeHead(status, { "content-type": "application/json", connection: "close" });
      res.end(body);
    };
    if (url.pathname === `/v1/ns/${NS}/entries`) {
      listings++;
      for (const [dir, n] of Object.entries(fake.deleteAfter ?? {})) if (listings > n) gone.add(dir);
      const pages = gone.has(path) ? undefined : fake.pages[path];
      const at = Number(url.searchParams.get("cursor") ?? "0");
      const page = pages?.[at];
      if (page === undefined) return send(404, notFound(path));
      return send(200, JSON.stringify({ dir: { path, kind: "dir" }, entries: page, locks: [], nextCursor: at + 1 < (pages?.length ?? 0) ? String(at + 1) : null }));
    }
    if (url.pathname === `/v1/ns/${NS}/entry`) {
      const e = gone.has(path) ? undefined : fake.entries[path];
      return e === undefined ? send(404, notFound(path)) : send(200, JSON.stringify(e));
    }
    send(404, notFound(url.pathname));
  });
  const s = server;
  await new Promise<void>((resolve, reject) => {
    s.once("error", reject);
    s.listen(routerPort, "127.0.0.1", () => resolve());
  });
  return new Phone(`http://127.0.0.1:${routerPort}`, `http://127.0.0.1:${routerPort}`);
}

const dir = (path: string): Entry => ({ path, kind: "dir" });
const file = (path: string): Entry => ({ path, kind: "file", contentId: `id-${path}` });

describe("Phone.tree", () => {
  it("skips a folder deleted after its parent was listed (404 not_found, its entry gone too)", async () => {
    // m/b is listed by m, then deleted before the walk lists it: the D6 race of CI run 50180244913.
    const phone = await serve({
      pages: { "": [[dir("m"), file("top.txt")]], m: [[dir("m/a"), dir("m/b"), file("m/c.txt")]], "m/a": [[file("m/a/1.txt")]], "m/b": [[file("m/b/1.txt")]] },
      entries: { m: dir("m"), "m/a": dir("m/a"), "m/b": dir("m/b") },
      deleteAfter: { "m/b": 3 },
    });
    expect([...(await phone.tree(NS)).keys()].sort()).toEqual(["m/a/1.txt", "m/c.txt", "top.txt"]);
  });

  it("drops what it took from a folder deleted between two of its pages", async () => {
    const phone = await serve({
      pages: { "": [[dir("big"), file("top.txt")]], big: [[file("big/1.txt"), file("big/2.txt")], [file("big/3.txt")]] },
      entries: { big: dir("big") },
      deleteAfter: { big: 2 },
    });
    expect([...(await phone.tree(NS)).keys()].sort()).toEqual(["top.txt"]);
  });

  it("throws when the router answers 404 for a folder that its entry shows live", async () => {
    const phone = await serve({ pages: { "": [[dir("lost"), file("top.txt")]] }, entries: { lost: dir("lost") } });
    const err = await phone.tree(NS).then(() => null, (e: unknown) => e);
    expect(err).toBeInstanceOf(HttpError);
    expect((err as HttpError).status).toBe(404);
  });

  it("throws when the root listing fails", async () => {
    const phone = await serve({ pages: {}, entries: {} });
    expect(((await phone.tree(NS).then(() => null, (e: unknown) => e)) as HttpError).status).toBe(404);
  });
});
