// webdav.md §10: FilesError code → WebDAV status, through the mapping and through the handler.
import { describe, expect, it } from "vitest";
import { FilesError, type FilesService } from "../../../../contracts/ts/src/files-service.ts";
import type { ErrorCode } from "../../../../contracts/ts/src/index.ts";
import { mapFilesError } from "../errors.ts";
import { handleWebDav } from "../index.ts";
import { Bed } from "./bed.ts";

const map = (code: ErrorCode, method = "GET", details?: Record<string, unknown>, explicitBase = false) =>
  mapFilesError(new FilesError(code, code, details as never), { method, explicitBase, now: () => 0, href: (p) => `/dav/docs/${p}` });

describe("status mapping table (webdav.md §10)", () => {
  const table: [ErrorCode, number][] = [
    ["invalid_path", 400],
    ["bad_request", 400],
    ["unauthorized", 401],
    ["forbidden", 403],
    ["read_only", 403],
    ["space_not_allowed", 403],
    ["too_many_entries", 403],
    ["not_found", 404],
    ["already_exists", 405],
    ["parent_missing", 409],
    ["parent_not_dir", 409],
    ["case_conflict", 409],
    ["not_git_authority", 409],
    ["precondition_failed", 412],
    ["locked", 423],
    ["mass_delete_guard", 403],
    ["never_synced_path", 403],
    ["protected_path", 403],
    ["invalid_request", 403],
    ["unsupported_media_type", 415],
    ["range_not_satisfiable", 416],
    ["rate_limited", 429],
    ["insufficient_storage", 507],
    ["upload_budget_exceeded", 507],
    ["platform_quota_exceeded", 503],
    ["unavailable", 503],
    ["internal", 500],
  ];
  it.each(table)("%s → %i", (code, status) => {
    expect(map(code).status).toBe(status);
  });

  it("adds the challenge to 401, Retry-After to 429 and 503, and the href to 423", () => {
    expect(map("unauthorized").toResponse().headers.get("WWW-Authenticate")).toBe('Basic realm="Lunafold", charset="UTF-8"');
    expect(map("rate_limited", "PUT", { retryAfterMs: 1500 }).toResponse().headers.get("Retry-After")).toBe("2");
    expect(map("unavailable").toResponse().headers.get("Retry-After")).toBe("1");
    expect(map("locked", "PUT", { path: "a.txt", lock: { path: "dir" } }).text).toBe("The resource is locked.");
    expect(map("locked", "PUT", { lock: { path: "dir" } }).options.condition).toBe("<D:lock-token-submitted><D:href>/dav/docs/dir</D:href></D:lock-token-submitted>");
  });

  it("maps conflict to 412 only with an explicit base", () => {
    expect(map("conflict", "PUT", undefined, true).status).toBe(412);
    expect(map("conflict", "PUT", undefined, false).status).toBe(409);
  });

  it("maps too_large to 413 for PUT and 403 with a text body otherwise", () => {
    expect(map("too_large", "PUT", { limitName: "webdavPutMaxBytes", limit: 8388608 }).status).toBe(413);
    const get = map("too_large", "GET", { limitName: "downloadMaxChunkReads", limit: 900 });
    expect(get.status).toBe(403);
    expect(get.text).toContain("900");
  });

  it("explains each guard reason (state.md §9)", () => {
    expect(map("mass_delete_guard", "DELETE", { reason: "server_threshold", deleteCount: 70 }).text).toContain("held this delete of 70 files");
    expect(map("mass_delete_guard", "MOVE", { reason: "recent_other_writer", deleteCount: 1 }).text).toContain("someone else changed files here");
    expect(map("mass_delete_guard", "PUT", { reason: "mass_change", changeCount: 80 }).text).toContain("overwrite of 80 files");
  });
});

/** The fake with one method replaced by a thrower. */
function failing(bed: Bed, method: keyof FilesService, err: FilesError): FilesService {
  return new Proxy(bed.files, {
    get(target, prop, receiver) {
      if (prop === method) return async () => Promise.reject(err);
      const value = Reflect.get(target, prop, receiver);
      return typeof value === "function" ? value.bind(target) : value;
    },
  });
}

describe("errors from FilesService through the handler", () => {
  it("storage budget and upload budget → 507 with a text body", async () => {
    const bed = new Bed();
    for (const code of ["insufficient_storage", "upload_budget_exceeded"] as const) {
      const files = failing(bed, "commit", new FilesError(code));
      const res = await handleWebDav(bed.request("PUT", "/dav/docs/a.txt", { body: "x" }), { ...bed.ctx, files });
      expect(res.status, code).toBe(507);
      expect(res.headers.get("Content-Type")).toBe("text/plain; charset=utf-8");
    }
  });

  it("platform quota and unavailability → 503 with Retry-After; rate limits → 429", async () => {
    const bed = new Bed();
    const quota = await handleWebDav(bed.request("PROPFIND", "/dav/docs/", { headers: { Depth: "0" } }), {
      ...bed.ctx,
      files: failing(bed, "stat", new FilesError("platform_quota_exceeded", "quota", { resetAt: bed.now + 30_000 })),
    });
    expect(quota.status).toBe(503);
    expect(quota.headers.get("Retry-After")).toBe("30");
    const limited = await handleWebDav(bed.request("PUT", "/dav/docs/a.txt", { body: "x" }), {
      ...bed.ctx,
      files: failing(bed, "ingest", new FilesError("rate_limited", "slow down", { retryAfterMs: 5000 })),
    });
    expect(limited.status).toBe(429);
    expect(limited.headers.get("Retry-After")).toBe("5");
  });

  it("an unexpected exception is a 500 that does not leak its message", async () => {
    const bed = new Bed();
    const files = new Proxy(bed.files, {
      get(target, prop, receiver) {
        if (prop === "stat") return async () => Promise.reject(new Error("secret internals"));
        const value = Reflect.get(target, prop, receiver);
        return typeof value === "function" ? value.bind(target) : value;
      },
    });
    const res = await handleWebDav(bed.request("GET", "/dav/docs/a.txt"), { ...bed.ctx, files });
    expect(res.status).toBe(500);
    expect(await res.text()).not.toContain("secret");
  });

  it("a name differing only in case in a case-insensitive space → 409", async () => {
    const bed = new Bed({ caseInsensitive: true });
    await bed.put("/dav/docs/Report.txt", "x");
    expect((await bed.put("/dav/docs/report.txt", "y")).status).toBe(409);
  });
});
