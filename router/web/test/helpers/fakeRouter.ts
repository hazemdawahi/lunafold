import { isNeverSynced, isProtected, type Base, type Change, type CommitRequest, type Entry, type PutChange } from "../../src/contract.ts";
import { setFetch, setSleep } from "../../src/api/http.ts";
import { sha256Hex } from "../../src/lib/format.ts";

// An in-memory files router for one namespace (files-api.md §5, §7, §8; state.md §4.2), behind the page's fetch seam.

export interface Recorded {
  method: string;
  path: string;
  query: URLSearchParams;
  headers: Record<string, string>;
  body: unknown;
  raw: Uint8Array | null;
}

export const json = (status: number, body: unknown, headers: Record<string, string> = {}) =>
  new Response(body === undefined ? null : JSON.stringify(body), { status, headers: { "Content-Type": "application/json", ...headers } });

export const apiError = (status: number, code: string, extra: Record<string, unknown> = {}) =>
  json(status, { error: { code, message: code, retryable: false, ...extra } });

export class FakeFilesRouter {
  readonly blobs = new Map<string, Uint8Array>();
  readonly entries = new Map<string, Entry>();
  readonly requests: Recorded[] = [];
  readonly sleeps: number[] = [];
  seq = 100;
  /** Router time of the last step-up; protected commits need one. */
  stepUpFresh = true;
  /** Return a Response to answer a request yourself (null: normal handling). */
  intercept: ((r: Recorded) => Response | null | Promise<Response | null>) | null = null;

  install(): this {
    setFetch((input, init) => this.handle(input, init));
    setSleep(async (ms) => {
      this.sleeps.push(ms);
    });
    return this;
  }

  of(method: string, pathPart: string): Recorded[] {
    return this.requests.filter((r) => r.method === method && r.path.includes(pathPart));
  }

  commits(): CommitRequest[] {
    return this.of("POST", "/commit").map((r) => r.body as CommitRequest);
  }

  seed(path: string, version: number, contentId = `c${version}`): Entry {
    const e = { path, kind: "file", version, size: 1, mtimeMs: 1, exec: false, contentId, etag: `"${contentId}"`, chunks: [], crc32: "00000000", deviceId: "dev_x", deviceName: "Laptop", committedAt: 1, conflictOf: null } as unknown as Entry;
    this.entries.set(path, e);
    return e;
  }

  async handle(input: string, init: RequestInit): Promise<Response> {
    const u = new URL(input, "https://router.test");
    let body: unknown = undefined;
    let raw: Uint8Array | null = null;
    if (typeof init.body === "string") body = JSON.parse(init.body);
    else if (init.body instanceof Blob) raw = new Uint8Array(await init.body.arrayBuffer());
    else if (init.body instanceof Uint8Array) raw = init.body;
    const r: Recorded = { method: init.method ?? "GET", path: u.pathname, query: u.searchParams, headers: { ...(init.headers as Record<string, string>) }, body, raw };
    this.requests.push(r);
    const own = await this.intercept?.(r);
    if (own) return own;
    return this.route(r);
  }

  private async route(r: Recorded): Promise<Response> {
    if (r.method === "POST" && r.path === "/v1/blobs/missing") {
      const list = (r.body as { sha256s: string[] }).sha256s;
      return json(200, { missing: list.filter((h) => !this.blobs.has(h)) });
    }
    if (r.method === "PUT" && r.path.startsWith("/v1/blobs/")) {
      const sha = decodeURIComponent(r.path.slice("/v1/blobs/".length));
      const bytes = new Uint8Array(r.raw ?? new Uint8Array(0));
      if ((await sha256Hex(bytes)) !== sha) return apiError(422, "digest_mismatch");
      const existed = this.blobs.has(sha);
      this.blobs.set(sha, bytes);
      return json(200, { sha256: sha, size: bytes.length, existed });
    }
    if (r.method === "GET" && /^\/v1\/ns\/[^/]+\/entry$/.test(r.path)) {
      const e = this.entries.get(r.query.get("path") ?? "");
      return e ? json(200, e) : apiError(404, "not_found");
    }
    if (r.method === "POST" && /^\/v1\/ns\/[^/]+\/commit$/.test(r.path)) return this.commit(r.body as CommitRequest);
    if (r.method === "POST" && /^\/v1\/ns\/[^/]+\/locks$/.test(r.path)) {
      return json(201, { lockId: "lck_01m9zm3skrkayfyj9eq37z4wr3", path: (r.body as { path: string }).path, informational: true, timeoutS: 120 });
    }
    if (r.method === "DELETE" && r.path.includes("/locks/")) return new Response(null, { status: 204 });
    return apiError(404, "not_found");
  }

  private matches(base: Base, cur: Entry | undefined): boolean {
    if ("absent" in base) return !cur;
    if ("version" in base) return !!cur && cur.version === base.version;
    if ("etag" in base) return !!cur && cur.etag === base.etag;
    return false;
  }

  private commit(req: CommitRequest): Response {
    const conflicts: Array<{ path: string; expected: Base; current: Entry | null }> = [];
    for (const c of req.changes as Change[]) {
      if (c.op !== "put") continue;
      if (isNeverSynced(c.path)) return apiError(422, "never_synced_path", { details: { path: c.path } });
      if (isProtected(c.path)) {
        if (!req.options?.allowProtected) return apiError(403, "protected_path", { details: { path: c.path } });
        if (!this.stepUpFresh) return apiError(403, "step_up_required");
      }
      for (const ch of (c as PutChange).chunks ?? []) if (!this.blobs.has(ch.sha256)) return apiError(400, "bad_request", { message: "chunk not stored" });
      const cur = this.entries.get(c.path);
      if (!this.matches(c.base, cur)) conflicts.push({ path: c.path, expected: c.base, current: cur ?? null });
    }
    if (conflicts.length) return apiError(409, "conflict", { details: { conflicts } });
    this.seq += 1;
    const results = (req.changes as PutChange[]).map((c) => {
      const prev = this.entries.get(c.path) ?? null;
      const entry = {
        path: c.path,
        kind: "file",
        version: this.seq,
        size: c.size,
        mtimeMs: c.mtimeMs,
        exec: c.exec,
        chunks: c.chunks,
        crc32: c.crc32,
        contentId: c.contentId,
        etag: `"${c.contentId}"`,
        deviceId: "wss_test",
        deviceName: "Safari on iPhone",
        committedAt: 1,
        conflictOf: c.conflictOf ?? null,
      } as unknown as Entry;
      this.entries.set(c.path, entry);
      return { op: "put", path: c.path, entry, previous: prev, affected: 1 };
    });
    return json(200, { seq: this.seq, committedAt: 1, results, conflictCopy: null });
  }
}
