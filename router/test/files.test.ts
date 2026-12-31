// files-api.md §5–§9 and state.md §4.2: blobs, commits in evaluation order, locks, guards, history, purge,
// downloads with Range and conditional requests, and zips (parsed back and checked byte for byte).
import { runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { contentIdOf, crc32, crc32Hex, sha256Hex, symlinkContentIdOf } from "../../contracts/ts/src/files-service.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { call, fails, key, ok, stepUp, webLogin, bootstrap, type Deployment, type Json, type Web, type Who } from "./helpers/client.ts";

let dep: Deployment;
let web: Web;
let laptop: Who;
let machine: Who;
let ns: string;
let n = 0;
const enc = new TextEncoder();
const nextKey = () => key(++n);

async function upload(who: Who, bytes: Uint8Array): Promise<string> {
  const sha = await sha256Hex(bytes as Uint8Array<ArrayBuffer>);
  const res = await call("PUT", `/v1/blobs/${sha}`, who, bytes, { "Content-Type": "application/octet-stream" });
  expect([200, 201]).toContain(res.status);
  return sha;
}

async function fileChange(who: Who, path: string, content: Uint8Array | string, base: Json = { absent: true }, extra: Json = {}): Promise<Json> {
  const bytes = typeof content === "string" ? enc.encode(content) : content;
  const chunks: { sha256: string; size: number }[] = [];
  for (let off = 0; off < bytes.byteLength; off += DEFAULTS.workerChunkBytes) {
    const piece = bytes.slice(off, off + DEFAULTS.workerChunkBytes);
    chunks.push({ sha256: await upload(who, piece), size: piece.byteLength });
  }
  return {
    op: "put",
    path,
    base,
    kind: "file",
    mtimeMs: 1_765_000_000_000,
    size: bytes.byteLength,
    chunks,
    crc32: crc32Hex(crc32(bytes)),
    exec: false,
    contentId: await contentIdOf(chunks),
    ...extra,
  };
}

async function symlinkChange(path: string, target: string): Promise<Json> {
  return { op: "put", path, base: { absent: true }, kind: "symlink", mtimeMs: 1_765_000_000_000, target, contentId: await symlinkContentIdOf(target) };
}

const commit = (who: Who, changes: Json[], extra: Json = {}, nsId = ns) => call("POST", `/v1/ns/${nsId}/commit`, who, { idempotencyKey: nextKey(), changes, ...extra });

async function withApp<T>(fn: (app: App) => T | Promise<T>): Promise<T> {
  return runInDurableObject(env.CONTROL.getByName("control"), async (instance: Control) => fn((instance as unknown as { app: App }).app));
}

beforeAll(async () => {
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
  laptop = { token: dep.laptop.token };
  machine = { token: dep.machine.token };
  ns = dep.space.spaceId;
});

describe("blobs (files-api.md §5)", () => {
  it("stores create-only with digest verification", async () => {
    const bytes = enc.encode("blob one");
    const sha = await sha256Hex(bytes);
    const first = await ok(call("PUT", `/v1/blobs/${sha}`, laptop, bytes), 201);
    expect(first).toEqual({ sha256: sha, size: bytes.byteLength, existed: false });
    expect(await ok(call("PUT", `/v1/blobs/${sha}`, laptop, bytes))).toEqual({ sha256: sha, size: bytes.byteLength, existed: true });
    await fails(call("PUT", `/v1/blobs/${"a".repeat(64)}`, laptop, enc.encode("other")), 422, "digest_mismatch");
    await fails(call("PUT", `/v1/blobs/nothex`, laptop, bytes), 422, "invalid_request");
    await fails(call("PUT", `/v1/blobs/${sha}`, { token: dep.admin.token }, bytes), 403, "forbidden");
  });

  it("answers missing by probing for devices and without probing for web sessions", async () => {
    const present = await upload(laptop, enc.encode("present"));
    const absent = "b".repeat(64);
    expect(await ok(call("POST", "/v1/blobs/missing", laptop, { sha256s: [absent, present] }))).toEqual({ missing: [absent], room: expect.any(Number), roomNow: expect.any(Number), roomBig: expect.any(Number) });
    expect(await ok(call("POST", "/v1/blobs/missing", { cookie: web.cookie }, { sha256s: [absent, present] }))).toEqual({ missing: [absent, present] });
    await fails(call("POST", "/v1/blobs/missing", laptop, { sha256s: [] }), 422, "invalid_request");
  });

  it("stores a framed batch item by item", async () => {
    const a = enc.encode("batch item a");
    const b = enc.encode("batch item b");
    const shaA = await sha256Hex(a);
    const shaB = await sha256Hex(b);
    await upload(laptop, b);
    const manifest = enc.encode(JSON.stringify({ items: [{ sha256: shaA, size: a.byteLength }, { sha256: shaB, size: b.byteLength }, { sha256: "c".repeat(64), size: 3 }] }));
    const body = new Uint8Array(4 + manifest.byteLength + a.byteLength + b.byteLength + 3);
    new DataView(body.buffer).setUint32(0, manifest.byteLength, false);
    body.set(manifest, 4);
    body.set(a, 4 + manifest.byteLength);
    body.set(b, 4 + manifest.byteLength + a.byteLength);
    body.set(enc.encode("xyz"), 4 + manifest.byteLength + a.byteLength + b.byteLength);
    const r = await ok(call("POST", "/v1/blobs/batch", laptop, body, { "Content-Type": "application/vnd.lunafold.blob-batch" }));
    expect(r.results).toEqual([
      { sha256: shaA, status: "stored" },
      { sha256: shaB, status: "existed" },
      { sha256: "c".repeat(64), status: "digest_mismatch" },
    ]);
    await fails(call("POST", "/v1/blobs/batch", laptop, body, { "Content-Type": "application/octet-stream" }), 415, "unsupported_media_type");
    await fails(call("POST", "/v1/blobs/batch", laptop, body.slice(0, body.byteLength - 1), { "Content-Type": "application/vnd.lunafold.blob-batch" }), 400, "bad_request");
  });

  it("reads blobs with Range and the immutable sandboxed headers; batch-get frames present blobs", async () => {
    const bytes = enc.encode("0123456789");
    const sha = await upload(laptop, bytes);
    const res = await call("GET", `/v1/blobs/${sha}`, laptop);
    expect(res.status).toBe(200);
    expect(res.headers.get("ETag")).toBe(`"${sha}"`);
    expect(res.headers.get("Cache-Control")).toBe("private, max-age=31536000, immutable");
    expect(res.headers.get("Content-Security-Policy")).toBe("sandbox");
    expect(res.headers.get("X-Content-Type-Options")).toBe("nosniff");
    expect(await res.text()).toBe("0123456789");
    const part = await call("GET", `/v1/blobs/${sha}`, laptop, undefined, { Range: "bytes=2-4" });
    expect(part.status).toBe(206);
    expect(part.headers.get("Content-Range")).toBe("bytes 2-4/10");
    expect(await part.text()).toBe("234");
    expect((await call("GET", `/v1/blobs/${sha}`, laptop, undefined, { "If-None-Match": `"${sha}"` })).status).toBe(304);
    await fails(call("GET", `/v1/blobs/${"d".repeat(64)}`, laptop), 404, "not_found");
    await fails(call("GET", `/v1/blobs/${sha}`, { cookie: web.cookie }), 404, "not_found");

    const got = await call("POST", "/v1/blobs/batch-get", laptop, { sha256s: [sha, "e".repeat(64)] });
    expect(got.headers.get("Content-Type")).toBe("application/vnd.lunafold.blob-batch");
    const buf = new Uint8Array(await got.arrayBuffer());
    const len = new DataView(buf.buffer).getUint32(0, false);
    const manifest = JSON.parse(new TextDecoder().decode(buf.subarray(4, 4 + len)));
    expect(manifest).toEqual({ items: [{ sha256: sha, size: 10 }] });
    expect(new TextDecoder().decode(buf.subarray(4 + len))).toBe("0123456789");
  });

  it("refuses web uploads over the storage budget and the daily web upload budget", async () => {
    const bytes = enc.encode("budget test");
    const sha = await sha256Hex(bytes);
    await withApp((app) => app.db.setMeta("storage_bytes", app.settings().storageBudgetBytes));
    await fails(call("PUT", `/v1/blobs/${sha}`, { cookie: web.cookie }, bytes), 507, "insufficient_storage");
    // The budget holds for a laptop too (files-api.md §3.3, D-807). In a bucket what cannot wait goes on a little longer; the
    // router's own storage ends there (D-503).
    await fails(call("PUT", `/v1/blobs/${sha}`, laptop, bytes, { "Lunafold-Upload": "wait" }), 507, "insufficient_storage");
    const now = call("PUT", `/v1/blobs/${sha}`, laptop, bytes);
    if (env.LUNAFOLD_STORAGE === "do") await fails(now, 507, "insufficient_storage");
    else await ok(now, 201);
    await withApp((app) => {
      app.db.setMeta("storage_bytes", 0);
      const day = new Date().toISOString().slice(0, 10);
      app.db.run("INSERT INTO upl (k, bytes) VALUES (?, ?) ON CONFLICT (k) DO UPDATE SET bytes = excluded.bytes", `${day}\nweb`, DEFAULTS.webDailyUploadBytes);
    });
    const e = await fails(call("PUT", `/v1/blobs/${sha}`, { cookie: web.cookie }, bytes), 429, "upload_budget_exceeded");
    expect(e.details.limitName).toBe("webDailyUploadBytes");
    await withApp((app) => app.db.run("DELETE FROM upl"));
  });
});

describe("commits in the order of state.md §4.2", () => {
  it("applies a put and replays it idempotently", async () => {
    const change = await fileChange(laptop, "notes/a.txt", "hello");
    await fails(commit(laptop, [change]), 409, "parent_missing");
    const body = { idempotencyKey: nextKey(), changes: [change], options: { autoParents: true } };
    const r1 = await ok(call("POST", `/v1/ns/${ns}/commit`, laptop, body));
    expect(r1.results[0].entry.path).toBe("notes/a.txt");
    const r2 = await ok(call("POST", `/v1/ns/${ns}/commit`, laptop, body));
    expect(r2).toEqual(r1);
    await fails(call("POST", `/v1/ns/${ns}/commit`, laptop, { ...body, message: "different" }), 422, "idempotency_mismatch");
    await fails(call("POST", `/v1/ns/${ns}/commit`, laptop, { idempotencyKey: "01AAAAAAAAAAAAAAAAAAAAAAAA", changes: [change] }), 422, "idempotency_expired");
  });

  it("refuses never-synced paths before anything else, and protected paths for web without step-up", async () => {
    await fails(commit(laptop, [await fileChange(laptop, ".env", "SECRET=fake")]), 422, "never_synced_path");
    await ok(commit(laptop, [await fileChange(laptop, ".env", "SECRET=fake", { absent: true }, { neverSyncOverride: true })]));
    await fails(commit({ cookie: web.cookie }, [await fileChange(laptop, ".claude/settings.json", "{}")]), 403, "protected_path");
    await ok(commit(laptop, [await fileChange(laptop, ".claude/settings.json", "{}")], { options: { autoParents: true } }));
    await stepUp(web);
    await ok(commit({ cookie: web.cookie }, [await fileChange(laptop, ".claude/other.json", "{}")], { options: { allowProtected: true } }));
  });

  it("keeps the mark of a result with its version alone, and takes it from devices only", async () => {
    const result = { result: true };
    const put = async (data: string, base: Record<string, unknown>, more = {}) => fileChange(laptop, "model.pt", data, base, more);
    const first = await ok(commit(laptop, [await put("model one", { absent: true }, result)]));
    expect(first.results[0].entry.result).toBe(true);
    const feed = await ok(call("GET", `/v1/ns/${ns}/changes?since=0`, laptop));
    expect(feed.changes.at(-1).items[0].entry.result).toBe(true);
    const second = await ok(commit(laptop, [await put("model two", { version: first.results[0].entry.version })]));
    expect(second.results[0].entry).not.toHaveProperty("result");
    const base = { version: second.results[0].entry.version };
    await fails(commit(laptop, [await put("model three", base, { result: false })]), 422, "invalid_request");
    await fails(commit(laptop, [await put("model three", base, { cut: true })]), 422, "invalid_request");
    await fails(commit(laptop, [await put("model three", base, { ...result, cut: false })]), 422, "invalid_request");
    await fails(commit(laptop, [await fileChange(laptop, ".env", "A=1", { absent: true }, { ...result, neverSyncOverride: true })]), 422, "invalid_request");
    await fails(commit(laptop, [await fileChange(laptop, ".env", "A=1", { absent: true }, result)]), 422, "never_synced_path");
    await fails(commit({ cookie: web.cookie }, [await put("model three", base, result)]), 403, "forbidden");
    const half = await ok(commit(laptop, [await put("mod", base, { ...result, cut: true })]));
    expect(half.results[0].entry).toMatchObject({ result: true, cut: true });
    // The whole one comes back as the result that it was, so that the devices write it; the mark of the half one goes.
    const back = await ok(call("POST", `/v1/ns/${ns}/restore`, { cookie: web.cookie }, { idempotencyKey: nextKey(), path: "model.pt", seq: first.seq }));
    expect(back.results[0].entry).toMatchObject({ result: true, contentId: first.results[0].entry.contentId });
    expect(back.results[0].entry).not.toHaveProperty("cut");
    const plain = await ok(call("POST", `/v1/ns/${ns}/restore`, { cookie: web.cookie }, { idempotencyKey: nextKey(), path: "model.pt", seq: second.seq }));
    expect(plain.results[0].entry).not.toHaveProperty("result");
  });

  it("reports parent_not_dir and parent_missing", async () => {
    await ok(commit(laptop, [await fileChange(laptop, "plain.txt", "x")]));
    await fails(commit(laptop, [await fileChange(laptop, "plain.txt/child.txt", "y")], { options: { autoParents: true } }), 409, "parent_not_dir");
    await fails(commit(laptop, [await fileChange(laptop, "nodir/child.txt", "y")]), 409, "parent_missing");
    await ok(commit(laptop, [await fileChange(laptop, "nodir/child.txt", "y")], { options: { autoParents: true } }));
  });

  it("collects every failed base into one conflict, or writes a conflict copy", async () => {
    const e = await fails(
      commit(laptop, [await fileChange(laptop, "notes/a.txt", "v2", { version: 999 }), await fileChange(laptop, "plain.txt", "v2", { absent: true })]),
      409,
      "conflict",
    );
    expect(e.details.conflicts.map((c: Json) => c.path)).toEqual(["notes/a.txt", "plain.txt"]);
    const r = await ok(commit(laptop, [await fileChange(laptop, "notes/a.txt", "v3", { version: 999 })], { options: { onConflict: "conflict_copy" } }));
    expect(r.conflictCopy.requestedPath).toBe("notes/a.txt");
    expect(r.conflictCopy.path).toMatch(/^notes\/a \(conflict from Test MacBook \d{4}-\d{2}-\d{2} \d{6}\)\.txt$/);
  });

  it("gives git authority to the primary laptop when no lease names one", async () => {
    await ok(commit(laptop, [await fileChange(laptop, "repo/.git/HEAD", "ref: main", { any: true })], { options: { autoParents: true } }));
    const e = await fails(commit(machine, [await fileChange(machine, "repo/.git/HEAD", "ref: other", { any: true })]), 409, "not_git_authority");
    expect(e.details.authorityDeviceId).toBe(dep.laptop.device.deviceId);
  });

  it("blocks writes under another principal's enforced lock unless its token or the owner's force is given", async () => {
    await ok(commit(laptop, [await fileChange(laptop, "locked.txt", "v1")]));
    const lock = await ok(call("POST", `/v1/ns/${ns}/locks`, laptop, { path: "locked.txt", reason: "user", timeoutS: 60 }), 201);
    expect(lock.token).toMatch(/^urn:uuid:/);
    const listed = await ok(call("GET", `/v1/ns/${ns}/locks`, { cookie: web.cookie }));
    expect(listed.locks[0].token).toBeNull();
    expect((await fails(commit(machine, [await fileChange(machine, "locked.txt", "v2", { any: true })]), 423, "locked")).retryable).toBe(true); // it ends by itself
    await fails(commit(machine, [await fileChange(machine, "locked.txt", "v2", { any: true })], { options: { force: true } }), 403, "forbidden");
    await ok(commit({ cookie: web.cookie }, [await fileChange(laptop, "locked.txt", "v2", { any: true })], { options: { force: true } }));
    await ok(call("DELETE", `/v1/ns/${ns}/locks/${lock.lockId}`, laptop), 204);
  });

  it("holds a mass delete for the owner's confirmation and applies it on confirm", async () => {
    const puts: Json[] = [];
    // Created by another principal: the guard window nets out a principal's own recent puts (moves).
    for (let i = 0; i < 60; i++) puts.push(await fileChange(machine, `bulk/f${i}.txt`, `file ${i}`));
    await ok(commit(machine, puts, { options: { autoParents: true } }));
    const del = [{ op: "delete", path: "bulk", base: { any: true }, recursive: true }];
    const e = await fails(commit(laptop, del), 409, "mass_delete_guard");
    const id = e.details.confirmationId;
    expect(id).toMatch(/^grd_|^gcf_|^[A-Za-z0-9_]+$/);
    const pending = await ok(call("GET", "/v1/guards", laptop));
    expect(pending.guards.map((g: Json) => g.confirmationId)).toContain(id);
    await fails(call("POST", `/v1/guards/${id}/confirm`, machine, {}), 403, "forbidden");
    const confirmed = await ok(call("POST", `/v1/guards/${id}/confirm`, { cookie: web.cookie }, {}));
    expect(confirmed.guard.state).toBe("confirmed");
    expect(confirmed.result.seq).toBeGreaterThan(0);
    await fails(call("POST", `/v1/guards/${id}/confirm`, { cookie: web.cookie }, {}), 409, "already_resolved");
    await fails(call("GET", `/v1/ns/${ns}/entry?path=bulk`, laptop), 404, "not_found");
  });

  it("lets the writing device reject its own guard", async () => {
    const puts: Json[] = [];
    for (let i = 0; i < 60; i++) puts.push(await fileChange(machine, `bulk2/f${i}.txt`, `other ${i}`));
    await ok(commit(machine, puts, { options: { autoParents: true } }));
    const e = await fails(commit(laptop, [{ op: "delete", path: "bulk2", base: { any: true }, recursive: true }]), 409, "mass_delete_guard");
    const id = e.details.confirmationId;
    await fails(call("POST", `/v1/guards/${id}/reject`, machine, {}), 403, "forbidden");
    expect((await ok(call("POST", `/v1/guards/${id}/reject`, laptop, {}))).guard.state).toBe("rejected");
    await ok(call("GET", `/v1/ns/${ns}/entry?path=bulk2`, laptop));
  });

  it("fences agent-namespace session writes by epoch", async () => {
    const sid = "0b0e6c3e-4c1d-4b6e-9b1a-2d3c4e5f6a7b";
    const path = `sessions/${sid}/transcript.jsonl`;
    await fails(commit(laptop, [await fileChange(laptop, "sessions/not-a-uuid/transcript.jsonl", "{}\n")], {}, "agt_claude"), 422, "invalid_agent_path");
    const e = await fails(commit(laptop, [await fileChange(laptop, path, "{}\n")], { epochs: { [sid]: 3 }, options: { autoParents: true } }, "agt_claude"), 409, "stale_epoch");
    expect(e.details.currentEpoch).toBe(0);
    await fails(commit({ cookie: web.cookie }, [await fileChange(laptop, path, "{}\n")], {}, "agt_claude"), 403, "forbidden");
  });

  it("accepts config/skipped.json in the agent namespace and no other new config file (state.md §13.5, D-139)", async () => {
    const opts = { options: { autoParents: true } };
    const skipped = JSON.stringify({ generatedAt: 1, items: [{ path: "config/skills/pdf/.git", reason: "git_dir" }] });
    await ok(commit(laptop, [await fileChange(laptop, "config/skipped.json", skipped)], opts, "agt_claude"));
    await fails(commit(laptop, [await fileChange(laptop, "config/skipped.json/x", "{}")], opts, "agt_claude"), 422, "invalid_agent_path");
    await fails(commit(laptop, [await fileChange(laptop, "config/other.json", "{}")], opts, "agt_claude"), 422, "invalid_agent_path");
  });

  // What app/internal/agentstate/config_upload_test.go counts a day of setup changes with (state.md §13.7, D-390).
  it("spends 3 rows and one for each folder on a setup commit, and none on a refused one", async () => {
    const opts = { options: { autoParents: true } };
    const agent = "/v1/ns/agt_claude";
    const used = { requests: 0, rows: 0 };
    await withApp((app) => {
      const [run, api, report] = [app.db.run.bind(app.db), app.api.bind(app), app.blobsReported.bind(app)];
      app.db.run = (...a) => {
        const rows = run(...a);
        used.rows += rows;
        return rows;
      };
      app.api = (...a) => (used.requests++, api(...a));
      app.blobsReported = (...a) => (used.requests++, report(...a));
    });
    const cost = async (what: () => Promise<unknown>) => {
      const before = { ...used };
      await what();
      return { requests: used.requests - before.requests, rows: used.rows - before.rows };
    };
    const skill = "config/skills/cost/SKILL.md";
    const v1 = (await ok(commit(laptop, [await fileChange(laptop, skill, "one")], opts, "agt_claude"))).seq;
    const missing = async (text: string) => ok(call("POST", "/v1/blobs/missing", laptop, { sha256s: [await sha256Hex(enc.encode(text))] }));
    expect(await cost(() => missing("two"))).toEqual({ requests: 1, rows: 0 });
    expect(await cost(() => upload(laptop, enc.encode("two")))).toEqual({ requests: 2, rows: 1 });
    // The first look at a stored piece notes that a writer needs it, so that the cleanup keeps it (state.md §2.2). The next look writes nothing.
    expect(await cost(() => missing("two"))).toEqual({ requests: 2, rows: 1 });
    expect(await cost(() => missing("two"))).toEqual({ requests: 2, rows: 0 });
    const change = await fileChange(laptop, skill, "two", { version: v1 });
    expect(await cost(() => ok(commit(laptop, [change], opts, "agt_claude")))).toEqual({ requests: 1, rows: 4 });
    expect(await cost(() => fails(commit(laptop, [change], opts, "agt_claude"), 409, "conflict"))).toEqual({ requests: 1, rows: 0 });
    const more = [await fileChange(laptop, "config/skills/cost2/SKILL.md", "a"), await fileChange(laptop, "config/skills/cost2/lib/x.md", "b")];
    // config/skills gets cost2, cost2 gets SKILL.md and lib, lib gets x.md
    expect(await cost(() => ok(commit(laptop, more, opts, "agt_claude")))).toEqual({ requests: 1, rows: 6 });
    const last = (await ok(call("GET", `${agent}/entry?path=${encodeURIComponent(skill)}`, laptop))).version;
    expect(await cost(() => ok(commit(laptop, [{ op: "delete", path: skill, base: { version: last } }], {}, "agt_claude")))).toEqual({ requests: 1, rows: 4 });
    expect(await cost(() => ok(call("GET", `${agent}/changes?since=${v1}`, laptop)))).toEqual({ requests: 1, rows: 0 });
    await withApp((app) => {
      for (const [o, k] of [[app.db, "run"], [app, "api"], [app, "blobsReported"]] as const) Reflect.deleteProperty(o, k);
    });
  });
});

describe("feed, history, restore, purge (files-api.md §8)", () => {
  it("lists changes, history versions and restores an old version", async () => {
    await ok(commit(laptop, [await fileChange(laptop, "hist.txt", "one")]));
    const e1 = await ok(call("GET", `/v1/ns/${ns}/entry?path=hist.txt`, laptop));
    await ok(commit(laptop, [await fileChange(laptop, "hist.txt", "two", { version: e1.entry?.version ?? e1.version })]));
    const feed = await ok(call("GET", `/v1/ns/${ns}/changes?since=0`, laptop));
    expect(feed.changes.length).toBeGreaterThan(0);
    const hist = await ok(call("GET", `/v1/ns/${ns}/history?path=hist.txt`, laptop));
    expect(hist.versions.length).toBeGreaterThanOrEqual(2);
    const oldest = hist.versions[hist.versions.length - 1];
    const restored = await ok(call("POST", `/v1/ns/${ns}/restore`, { cookie: web.cookie }, { idempotencyKey: nextKey(), path: "hist.txt", seq: oldest.seq }));
    expect(restored.seq ?? restored.result?.seq).toBeGreaterThan(0);
    const file = await call("GET", `/v1/ns/${ns}/file?path=hist.txt`, laptop);
    expect(await file.text()).toBe("one");
  });

  // state.md §4.1: a laptop that renames a file of a server says so, and a version that is brought back says it too.
  it("keeps whose bytes a version has", async () => {
    const entry = async (path: string) => {
      const e = await ok(call("GET", `/v1/ns/${ns}/entry?path=${path}`, laptop));
      return e.entry ?? e;
    };
    await ok(commit(machine, [await fileChange(machine, "made.js", "by a server")]));
    const made = await entry("made.js");
    expect(made).toMatchObject({ deviceId: dep.machine.device.deviceId });
    expect(made.bytesFrom).toBeUndefined();
    await ok(commit(laptop, [await fileChange(laptop, "renamed.js", "by a server", { absent: true }, { bytesFrom: dep.machine.device.deviceId })]));
    expect(await entry("renamed.js")).toMatchObject({ deviceId: dep.laptop.device.deviceId, bytesFrom: dep.machine.device.deviceId });
    // The writer itself is not named, and the next version is of who writes it.
    await ok(commit(laptop, [await fileChange(laptop, "own.js", "x", { absent: true }, { bytesFrom: dep.laptop.device.deviceId })]));
    expect((await entry("own.js")).bytesFrom).toBeUndefined();
    const renamed = await entry("renamed.js");
    await ok(commit(laptop, [await fileChange(laptop, "renamed.js", "by a laptop", { version: renamed.version })]));
    expect((await entry("renamed.js")).bytesFrom).toBeUndefined();
    for (const [path, seq] of [["renamed.js", renamed.version], ["made.js", made.version]] as const) {
      if (path === "made.js") await ok(commit(laptop, [await fileChange(laptop, path, "changed", { version: seq })]));
      await ok(call("POST", `/v1/ns/${ns}/restore`, { cookie: web.cookie }, { idempotencyKey: nextKey(), path, seq }));
      expect((await entry(path)).bytesFrom).toBe(dep.machine.device.deviceId);
    }
    await fails(commit(laptop, [await fileChange(laptop, "bad.js", "x", { absent: true }, { bytesFrom: "somebody" })]), 422, "invalid_request");
  });

  it("purges paths with their history (step-up web only)", async () => {
    await ok(commit(laptop, [await fileChange(laptop, "secret/leak.txt", "oops")], { options: { autoParents: true } }));
    await fails(call("POST", `/v1/ns/${ns}/purge`, laptop, { idempotencyKey: nextKey(), paths: ["secret"] }), 403, "forbidden");
    await stepUp(web);
    const r = await ok(call("POST", `/v1/ns/${ns}/purge`, { cookie: web.cookie }, { idempotencyKey: nextKey(), paths: ["secret"] }));
    expect(r.purgedVersions).toBeGreaterThanOrEqual(1);
    await fails(call("GET", `/v1/ns/${ns}/entry?path=secret/leak.txt`, laptop), 404, "not_found");
    const hist = await call("GET", `/v1/ns/${ns}/history?path=secret/leak.txt`, laptop);
    const body = (await hist.json()) as Json;
    expect(hist.status === 404 || body.versions.every((v: Json) => v.entry === null || v.entry === undefined)).toBe(true);
  });
});

describe("downloads (files-api.md §9.1)", () => {
  beforeAll(async () => {
    await ok(
      commit(
        laptop,
        [
          await fileChange(laptop, "dl/hello.txt", "hello world"),
          await fileChange(laptop, "dl/page.html", "<script>alert(1)</script>"),
          await fileChange(laptop, "dl/img.png", "PNGDATA"),
          { op: "mkdir", path: "dl/sub", base: { absent: true }, mtimeMs: 1_765_000_000_000 },
        ],
        { options: { autoParents: true } },
      ),
    );
  });

  it("serves a file with the download headers", async () => {
    const res = await call("GET", `/v1/ns/${ns}/file?path=dl/hello.txt`, laptop);
    expect(res.status).toBe(200);
    expect(await res.text()).toBe("hello world");
    expect(res.headers.get("Content-Type")).toBe("text/plain; charset=utf-8");
    expect(res.headers.get("Content-Disposition")).toBe(`attachment; filename="hello.txt"; filename*=UTF-8''hello.txt`);
    expect(res.headers.get("Content-Security-Policy")).toBe("sandbox");
    expect(res.headers.get("Accept-Ranges")).toBe("bytes");
    expect(res.headers.get("Cache-Control")).toBe("private, no-cache");
    expect(res.headers.get("ETag")).toMatch(/^"[0-9a-f]{64}"$/);
  });

  it("honours inline only for safe types", async () => {
    const txt = await call("GET", `/v1/ns/${ns}/file?path=dl/hello.txt&disposition=inline`, { cookie: web.cookie });
    expect(txt.headers.get("Content-Disposition")).toMatch(/^inline;/);
    expect(txt.headers.get("Content-Type")).toBe("text/plain; charset=utf-8");
    const html = await call("GET", `/v1/ns/${ns}/file?path=dl/page.html&disposition=inline`, { cookie: web.cookie });
    expect(html.headers.get("Content-Disposition")).toMatch(/^attachment;/);
    expect(html.headers.get("Content-Type")).toBe("text/plain; charset=utf-8");
    const png = await call("GET", `/v1/ns/${ns}/file?path=dl/img.png&disposition=inline`, { cookie: web.cookie });
    expect(png.headers.get("Content-Disposition")).toMatch(/^inline;/);
    expect(png.headers.get("Content-Type")).toBe("image/png");
  });

  it("answers one Range, ignores several, refuses unsatisfiable ones, and checks entity tags", async () => {
    const part = await call("GET", `/v1/ns/${ns}/file?path=dl/hello.txt`, laptop, undefined, { Range: "bytes=6-" });
    expect(part.status).toBe(206);
    expect(part.headers.get("Content-Range")).toBe("bytes 6-10/11");
    expect(await part.text()).toBe("world");
    const suffix = await call("GET", `/v1/ns/${ns}/file?path=dl/hello.txt`, laptop, undefined, { Range: "bytes=-3" });
    expect(await suffix.text()).toBe("rld");
    const multi = await call("GET", `/v1/ns/${ns}/file?path=dl/hello.txt`, laptop, undefined, { Range: "bytes=0-1,3-4" });
    expect(multi.status).toBe(200);
    expect(await multi.text()).toBe("hello world");
    const bad = await call("GET", `/v1/ns/${ns}/file?path=dl/hello.txt`, laptop, undefined, { Range: "bytes=50-" });
    expect(bad.status).toBe(416);
    expect(bad.headers.get("Content-Range")).toBe("bytes */11");
    const full = await call("GET", `/v1/ns/${ns}/file?path=dl/hello.txt`, laptop);
    const etag = full.headers.get("ETag")!;
    await full.arrayBuffer();
    expect((await call("GET", `/v1/ns/${ns}/file?path=dl/hello.txt`, laptop, undefined, { "If-None-Match": etag })).status).toBe(304);
    await fails(call("GET", `/v1/ns/${ns}/file?path=dl/hello.txt`, laptop, undefined, { "If-Match": '"nope"' }), 412, "precondition_failed");
    const ifRange = await call("GET", `/v1/ns/${ns}/file?path=dl/hello.txt`, laptop, undefined, { Range: "bytes=0-4", "If-Range": '"stale"' });
    expect(ifRange.status).toBe(200);
    await ifRange.arrayBuffer();
  });

  it("streams multi-chunk files across chunk boundaries", async () => {
    const big = new Uint8Array(DEFAULTS.workerChunkBytes + 1000);
    for (let i = 0; i < big.byteLength; i++) big[i] = i % 251;
    await ok(commit(laptop, [await fileChange(laptop, "dl/big.bin", big)]));
    const from = DEFAULTS.workerChunkBytes - 10;
    const res = await call("GET", `/v1/ns/${ns}/file?path=dl/big.bin`, laptop, undefined, { Range: `bytes=${from}-${from + 19}` });
    expect(res.status).toBe(206);
    expect([...new Uint8Array(await res.arrayBuffer())]).toEqual([...big.slice(from, from + 20)]);
    const whole = new Uint8Array(await (await call("GET", `/v1/ns/${ns}/file?path=dl/big.bin`, laptop)).arrayBuffer());
    expect(whole.byteLength).toBe(big.byteLength);
    expect(await sha256Hex(whole)).toBe(await sha256Hex(big));
  });

  it("refuses directories and missing files", async () => {
    const e = await fails(call("GET", `/v1/ns/${ns}/file?path=dl/sub`, laptop), 422, "invalid_request");
    expect(e.details).toEqual({ field: "path", reason: "not_a_file" });
    await fails(call("GET", `/v1/ns/${ns}/file?path=dl/none.txt`, laptop), 404, "not_found");
    await fails(call("GET", `/v1/ns/${ns}/file?path=dl/hello.txt`, { token: dep.admin.token }), 403, "forbidden");
  });
});

interface ZipEntryRead {
  name: string;
  data: Uint8Array;
  crc: number;
  mode: number;
}

/** Reads a stored zip through its central directory and checks every local header against it. */
function readZip(buf: Uint8Array): ZipEntryRead[] {
  const dv = new DataView(buf.buffer, buf.byteOffset, buf.byteLength);
  const eocd = buf.byteLength - 22;
  expect(dv.getUint32(eocd, true)).toBe(0x06054b50);
  const count = dv.getUint16(eocd + 10, true);
  let p = dv.getUint32(eocd + 16, true);
  const out: ZipEntryRead[] = [];
  for (let i = 0; i < count; i++) {
    expect(dv.getUint32(p, true)).toBe(0x02014b50);
    expect(dv.getUint16(p + 8, true) & 0x0800).toBe(0x0800);
    expect(dv.getUint16(p + 10, true)).toBe(0);
    const crc = dv.getUint32(p + 16, true);
    const size = dv.getUint32(p + 24, true);
    const nameLen = dv.getUint16(p + 28, true);
    const extraLen = dv.getUint16(p + 30, true);
    const commentLen = dv.getUint16(p + 32, true);
    const mode = dv.getUint32(p + 38, true) >>> 16;
    const local = dv.getUint32(p + 42, true);
    const name = new TextDecoder().decode(buf.subarray(p + 46, p + 46 + nameLen));
    expect(dv.getUint32(local, true)).toBe(0x04034b50);
    const lNameLen = dv.getUint16(local + 26, true);
    const lExtraLen = dv.getUint16(local + 28, true);
    expect(dv.getUint32(local + 14, true)).toBe(crc);
    const dataAt = local + 30 + lNameLen + lExtraLen;
    out.push({ name, data: buf.subarray(dataAt, dataAt + size), crc, mode });
    p += 46 + nameLen + extraLen + commentLen;
  }
  return out;
}

describe("zip (files-api.md §9.2)", () => {
  beforeAll(async () => {
    await ok(
      commit(
        laptop,
        [
          await fileChange(laptop, "z/a.txt", "alpha"),
          await fileChange(laptop, "z/deep/b.txt", "beta"),
          await fileChange(laptop, "z/.DS_Store", "junk"),
          await fileChange(laptop, "z/._a.txt", "junk"),
          await symlinkChange("z/inside", "deep/b.txt"),
          await symlinkChange("z/outside", "../../etc/passwd"),
        ],
        { options: { autoParents: true } },
      ),
    );
  });

  it("writes stored entries with Entry.crc32, Unix modes and the symlink listing", async () => {
    const res = await call("GET", `/v1/ns/${ns}/zip?path=z&name=Zipped`, laptop);
    expect(res.status).toBe(200);
    expect(res.headers.get("Content-Type")).toBe("application/zip");
    expect(res.headers.get("Content-Disposition")).toBe(`attachment; filename="Zipped.zip"; filename*=UTF-8''Zipped.zip`);
    expect(res.headers.get("Accept-Ranges")).toBe("none");
    const buf = new Uint8Array(await res.arrayBuffer());
    const entries = readZip(buf);
    const names = entries.map((e) => e.name);
    expect(names).toEqual(["LUNAFOLD-SYMLINKS.txt", "a.txt", "deep/", "deep/b.txt"]);
    for (const e of entries) if (!e.name.endsWith("/")) expect(crc32(e.data)).toBe(e.crc);
    expect(new TextDecoder().decode(entries[1]!.data)).toBe("alpha");
    expect(entries[1]!.mode).toBe(0o100644);
    expect(entries[2]!.mode).toBe(0o40755);
    expect(new TextDecoder().decode(entries[0]!.data)).toBe("inside -> deep/b.txt\noutside -> ../../etc/passwd\n");
  });

  it("includes symlinks that stay inside with symlinks=1", async () => {
    const buf = new Uint8Array(await (await call("GET", `/v1/ns/${ns}/zip?path=z&symlinks=1`, laptop)).arrayBuffer());
    const entries = readZip(buf);
    const link = entries.find((e) => e.name === "inside")!;
    expect(link.mode).toBe(0o120777);
    expect(new TextDecoder().decode(link.data)).toBe("deep/b.txt");
    expect(new TextDecoder().decode(entries.find((e) => e.name === "LUNAFOLD-SYMLINKS.txt")!.data)).toBe("outside -> ../../etc/passwd\n");
  });

  it("skips .DS_Store and ._* names only inside the zipped folder", async () => {
    await ok(commit(laptop, [await fileChange(laptop, "z/._kept/in.txt", "inside"), await fileChange(laptop, "z/._kept/.DS_Store", "junk")], { options: { autoParents: true } }));
    const entries = readZip(new Uint8Array(await (await call("GET", `/v1/ns/${ns}/zip?path=z/._kept`, laptop)).arrayBuffer()));
    expect(entries.map((e) => e.name)).toEqual(["in.txt"]);
    expect(new TextDecoder().decode(entries[0]!.data)).toBe("inside");
  });

  it("refuses folders over zipMaxEntries before any byte", async () => {
    // zipMaxEntries + 1 directories, committed in pages of commitMaxChanges.
    const total = DEFAULTS.zipMaxEntries + 1;
    for (let start = 0; start < total; start += DEFAULTS.commitMaxChanges) {
      const changes: Json[] = [];
      for (let i = start; i < Math.min(total, start + DEFAULTS.commitMaxChanges); i++) {
        changes.push({ op: "mkdir", path: `zbig/d${i}`, base: { absent: true }, mtimeMs: 1_765_000_000_000 });
      }
      await ok(commit(laptop, changes, { options: { autoParents: true } }));
    }
    const e = await fails(call("GET", `/v1/ns/${ns}/zip?path=zbig`, laptop), 413, "zip_too_large");
    expect(e.details).toEqual({ limitName: "zipMaxEntries", limit: DEFAULTS.zipMaxEntries, actual: total });
    await fails(call("GET", `/v1/ns/${ns}/zip?path=missing`, laptop), 404, "not_found");
  }, 180_000);
});
