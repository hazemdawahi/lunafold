// Verification edge cases of state.md §1, §4.2, §7, §9 and files-api.md §8, webdav.md §4.2, §12 (B1-verify), under a
// fake clock: guard expiry (guard.resolved, 410, the bucket copy of a held body is deleted), a confirmed guard whose
// bases moved on, concurrent commits with one idempotency key, the future-mtime clamp of modes.md §2, restore base
// validation, recently deleted, the per-path history cap, locksPerPrincipalMax, dead-property limits and the scope
// check of a restricted app password before the namespace lookup.
import { runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { FilesError, contentIdOf, crc32, crc32Hex, sha256Hex, type FilesPrincipal } from "../../contracts/ts/src/files-service.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { DAY_MS, setClock } from "../src/lib/clock.ts";
import { normalizeAppPassword, sha256Hex as sha256Text } from "../src/lib/crypto.ts";
import { RouterFilesService } from "../src/worker/files-service.ts";
import { bootstrap, call, cookieOf, device, fails, key, ok, sleep, stepUp, webLogin, type Deployment, type Json, type Web, type Who } from "./helpers/client.ts";
import { inStore } from "./helpers/store.ts";

const clock = { t: Date.now() + 3_600_000 };
const enc = new TextEncoder();
const svc = new RouterFilesService(env, () => undefined);
let dep: Deployment;
let web: Web;
let laptop: Who;
let machine: Who;
let ns: string;
let rw: FilesPrincipal;
let restricted: FilesPrincipal;
let k = 30_000;
const nextKey = () => key(++k);

async function withApp<T>(fn: (app: App) => T | Promise<T>): Promise<T> {
  return runInDurableObject(env.CONTROL.getByName("control"), async (instance: Control) => fn((instance as unknown as { app: App }).app));
}

async function fileChange(who: Who, path: string, text: string, base: Json = { absent: true }, extra: Json = {}): Promise<Json> {
  const bytes = enc.encode(text);
  const sha = await sha256Hex(bytes);
  const res = await call("PUT", `/v1/blobs/${sha}`, who, bytes, { "Content-Type": "application/octet-stream" });
  expect([200, 201]).toContain(res.status);
  await res.text();
  const chunks = [{ sha256: sha, size: bytes.byteLength }];
  return { op: "put", path, base, kind: "file", mtimeMs: 1_765_000_000_000, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks), ...extra };
}

const commit = (who: Who, changes: Json[], extra: Json = {}) => call("POST", `/v1/ns/${ns}/commit`, who, { idempotencyKey: nextKey(), changes, ...extra });
const parents = { options: { autoParents: true } };

async function files(who: Who, dir: string, n: number): Promise<Json[]> {
  const out: Json[] = [];
  for (let i = 0; i < n; i++) out.push(await fileChange(who, `${dir}/f${i}.txt`, `${dir} ${i}`));
  return out;
}

/** A fresh web session through the registered passkey, stepped up (the bootstrap one idles out after big clock jumps). */
async function owner(): Promise<Who> {
  const o = await ok(call("POST", "/v1/auth/login/options", {}, {}));
  const res = await call("POST", "/v1/auth/login/verify", {}, { ceremonyId: o.ceremonyId, response: await web.auth.assert(o.optionsJSON) });
  const cookie = cookieOf(res);
  await ok(res);
  const session: Web = { cookie: cookie!, auth: web.auth };
  await stepUp(session);
  return { cookie: session.cookie };
}

async function appPassword(spaces: string[] | null): Promise<FilesPrincipal> {
  const r = await ok(call("POST", "/v1/app-passwords", { token: dep.admin.token }, { name: "Finder", spaces }), 201);
  const v = await env.CONTROL.getByName("control").verifyAppPassword(await sha256Text(normalizeAppPassword(r.password)!), "192.0.2.5");
  if (!v.ok || v.value === null) throw new Error("verification failed");
  return v.value;
}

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
  setClock(() => clock.t);
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
  laptop = { token: dep.laptop.token };
  machine = { token: dep.machine.token };
  ns = dep.space.spaceId;
  // Made now: the bootstrap admin token expires before the clock jumps below are over.
  rw = await appPassword(null);
  restricted = await appPassword([ns]);
});

afterAll(() => setClock(null));

describe("guards (state.md §9, files-api.md §8.8)", () => {
  it("expires an unanswered guard after guardConfirmationTtlDays: guard.resolved {expired}, 410 afterwards, bucket copy deleted", async () => {
    await ok(commit(machine, await files(machine, "exp", 60), parents));
    const held = await fails(commit(laptop, [{ op: "delete", path: "exp", base: { any: true }, recursive: true }]), 409, "mass_delete_guard");
    const id = held.details.confirmationId as string;
    // A held body over 1 MiB is kept in the bucket as guards/<id>.json (state.md §1); stored here through Guards.hold.
    const bigId = await withApp(async (app) => {
      const g = await app.guards.hold({
        existing: null,
        ns,
        principal: { kind: "device", id: dep.laptop.device.deviceId, name: "Test MacBook", deviceKind: "laptop" },
        route: `POST /v1/ns/${ns}/commit`,
        hash: "f".repeat(64),
        req: { idempotencyKey: nextKey(), changes: [], message: "m".repeat(1_100_000) },
        reason: "server_threshold",
        deleteCount: 60,
        trackedCount: 60,
        threshold: 50,
        samplePaths: [],
        at: clock.t,
      });
      return g.confirmationId;
    });
    expect(await inStore.head(`guards/${bigId}.json`)).not.toBeNull();

    clock.t += DEFAULTS.guardConfirmationTtlDays * DAY_MS;
    const all = await ok(call("GET", "/v1/guards?state=all", laptop));
    const states = Object.fromEntries((all.guards as Json[]).map((g) => [g.confirmationId, g.state]));
    expect([states[id], states[bigId]]).toEqual(["expired", "expired"]);
    expect((await ok(call("GET", "/v1/guards", laptop))).guards).toEqual([]);
    await fails(call("POST", `/v1/guards/${id}/confirm`, await owner(), {}), 410, "expired");
    await fails(call("POST", `/v1/guards/${id}/reject`, laptop, {}), 410, "expired");
    await ok(call("GET", `/v1/ns/${ns}/entry?path=exp/f0.txt`, laptop));

    const { peer } = await device(dep.laptop.token, "laptop");
    const told = [await peer.next("guard.resolved"), await peer.next("guard.resolved")].map((m) => [m.confirmationId, m.decision, m.seq]);
    expect(told.sort()).toEqual(
      [
        [id, "expired", null],
        [bigId, "expired", null],
      ].sort(),
    );
    for (let i = 0; i < 200 && (await inStore.head(`guards/${bigId}.json`)) !== null; i++) await sleep(5);
    expect(await inStore.head(`guards/${bigId}.json`)).toBeNull();
    peer.close();
  });

  it("marks a confirmed guard failed with 409 conflict when its bases no longer hold, and applies nothing", async () => {
    const created = await ok(commit(machine, await files(machine, "fb", 60), parents));
    const dels = (created.results as Json[]).map((r) => ({ op: "delete", path: r.path, base: { version: r.entry.version } }));
    const held = await fails(commit(laptop, dels), 409, "mass_delete_guard");
    await ok(commit(machine, [await fileChange(machine, "fb/f0.txt", "changed meanwhile", { any: true })]));
    const e = await fails(call("POST", `/v1/guards/${held.details.confirmationId}/confirm`, await owner(), {}), 409, "conflict");
    expect((e.details.conflicts as Json[]).map((c) => c.path)).toEqual(["fb/f0.txt"]);
    const g = ((await ok(call("GET", "/v1/guards?state=all", laptop))).guards as Json[]).find((x) => x.confirmationId === held.details.confirmationId);
    expect(g.state).toBe("failed");
    await ok(call("GET", `/v1/ns/${ns}/entry?path=fb/f1.txt`, laptop));
  });
});

describe("commits", () => {
  it("applies one of two concurrent commits with the same key and replays it for the other; a different body gets idempotency_mismatch", async () => {
    const path = `/v1/ns/${ns}/commit`;
    const body = { idempotencyKey: nextKey(), changes: [await fileChange(laptop, "race/one.txt", "one")], options: { autoParents: true } };
    const [a, b] = await Promise.all([call("POST", path, laptop, body), call("POST", path, laptop, body)]);
    const ra = await ok(a);
    expect(await ok(b)).toEqual(ra);
    const entry = await ok(call("GET", `/v1/ns/${ns}/entry?path=race/one.txt`, laptop));
    expect(entry.version).toBe(ra.seq);

    const key2 = nextKey();
    const c1 = { idempotencyKey: key2, changes: [await fileChange(laptop, "race/two.txt", "two")], options: { autoParents: true } };
    const [c, d] = await Promise.all([call("POST", path, laptop, c1), call("POST", path, laptop, { ...c1, message: "other" })]);
    const answers = await Promise.all([c, d].map(async (r) => [r.status, ((await r.json()) as Json).error?.code ?? null]));
    expect(answers.sort()).toEqual([
      [200, null],
      [422, "idempotency_mismatch"],
    ]);
  });

  it("clamps an entry mtimeMs more than 24 h in the future to router time (modes.md §2)", async () => {
    const far = clock.t + 2 * DAY_MS;
    const near = clock.t + DAY_MS - 1000;
    const r = await ok(
      commit(
        laptop,
        [
          await fileChange(laptop, "clock/far.txt", "far", { absent: true }, { mtimeMs: far }),
          await fileChange(laptop, "clock/near.txt", "near", { absent: true }, { mtimeMs: near }),
          { op: "mkdir", path: "clock/dir", base: { absent: true }, mtimeMs: far },
        ],
        parents,
      ),
    );
    expect(Object.fromEntries((r.results as Json[]).map((x) => [x.path, x.entry.mtimeMs]))).toEqual({ "clock/far.txt": clock.t, "clock/near.txt": near, "clock/dir": clock.t });
    const moved = await ok(commit(laptop, [{ op: "move", from: "clock/near.txt", to: "clock/moved.txt", base: { any: true }, mtimeMs: far }]));
    expect(moved.results[0].entry.mtimeMs).toBe(clock.t);
    expect((await ok(call("GET", `/v1/ns/${ns}/entry?path=clock/far.txt`, laptop))).mtimeMs).toBe(clock.t);
  });
});

describe("spaces and editor saves (files-api.md §6, §11.2)", () => {
  it("derives davName from the name, keeps it unique case-insensitively, and renames", async () => {
    // The bootstrap web session and admin token idled out during the guard-expiry clock jump.
    const o = await owner();
    const created = await ok(call("POST", "/v1/spaces", o, { name: "Work Stuff!" }), 201);
    expect(created).toMatchObject({ name: "Work Stuff!", davName: "Work Stuff-", caseInsensitive: true, headSeq: 0 });
    expect(created.spaceId).toMatch(/^spc_/);
    expect((await fails(call("POST", "/v1/spaces", o, { name: "Other", davName: "work stuff-" }), 409, "already_exists")).details).toEqual({ path: "work stuff-" });
    expect((await fails(call("POST", "/v1/spaces", o, { name: "Bad", davName: "-bad" }), 422, "invalid_request")).details).toEqual({ field: "davName", reason: "format" });
    await fails(call("PATCH", `/v1/spaces/${created.spaceId}`, o, { davName: dep.space.davName.toUpperCase() }), 409, "already_exists");
    expect((await ok(call("PATCH", `/v1/spaces/${created.spaceId}`, o, { name: "Work" }))).name).toBe("Work");
    expect(((await ok(call("GET", "/v1/spaces", laptop))).spaces as Json[]).map((s) => s.spaceId).sort()).toEqual([ns, created.spaceId].sort());
    // "Other characters replaced by -": one `-` per character, also outside the BMP.
    expect((await ok(call("POST", "/v1/spaces", o, { name: "Café 🚀" }), 201)).davName).toBe("Caf- -");
  });

  it("checks an etag base against the current content and reports current: null once the file is gone", async () => {
    const o = await owner();
    const put = await ok(commit(laptop, [await fileChange(laptop, "edit/doc.txt", "v1")], parents));
    const etag = put.results[0].entry.etag as string;
    const stale = await fails(commit(o, [await fileChange(laptop, "edit/doc.txt", "v2", { etag: '"' + "0".repeat(64) + '"' })]), 409, "conflict");
    expect(stale.details.conflicts[0]).toMatchObject({ path: "edit/doc.txt", current: { etag } });
    const saved = await ok(commit(o, [await fileChange(laptop, "edit/doc.txt", "v2", { etag })]));
    await ok(commit(laptop, [{ op: "delete", path: "edit/doc.txt", base: { any: true } }]));
    const gone = await fails(commit(o, [await fileChange(laptop, "edit/doc.txt", "v3", { etag: saved.results[0].entry.etag })]), 409, "conflict");
    expect(gone.details.conflicts[0]).toMatchObject({ path: "edit/doc.txt", current: null });
  });
});

describe("restore, recently deleted and history (files-api.md §8.3–§8.5)", () => {
  it("validates a restore base like a commit base", async () => {
    const restore = (base: Json) => call("POST", `/v1/ns/${ns}/restore`, laptop, { idempotencyKey: nextKey(), path: "clock/far.txt", seq: 1, base });
    expect((await fails(restore({ version: "x" }), 422, "invalid_request")).details).toEqual({ field: "base", reason: "version" });
    expect((await fails(restore({ bogus: true }), 422, "invalid_request")).details).toEqual({ field: "base", reason: "unknown_base" });
    expect((await fails(restore({ any: true, absent: true }), 422, "invalid_request")).details).toEqual({ field: "base", reason: "exactly_one_key" });
  });

  it("lists deleted paths newest first with paging, and drops paths that exist again", async () => {
    await ok(commit(laptop, await files(laptop, "gone", 3), parents));
    const first = await ok(commit(laptop, [{ op: "delete", path: "gone/f0.txt", base: { any: true } }, { op: "delete", path: "gone/f1.txt", base: { any: true } }]));
    const second = await ok(commit(laptop, [{ op: "delete", path: "gone/f2.txt", base: { any: true } }]));
    const list = (q = "") => ok(call("GET", `/v1/ns/${ns}/deleted?prefix=gone${q}`, laptop));
    const all = await list();
    expect((all.items as Json[]).map((i) => [i.path, i.deletedSeq])).toEqual([
      ["gone/f2.txt", second.seq],
      ["gone/f0.txt", first.seq],
      ["gone/f1.txt", first.seq],
    ]);
    expect(all.items[0]).toMatchObject({ deviceName: "Test MacBook", lastEntry: { path: "gone/f2.txt", kind: "file" } });
    expect(all.items[0].lastEntry.chunks).toBeUndefined();
    const f2 = (await ok(call("GET", `/v1/ns/${ns}/entry?path=gone/f2.txt&chunks=1&atSeq=${second.seq - 1}`, laptop))) as Json;
    expect(f2.chunks).toHaveLength(1);
    expect((await list("&chunks=1")).items[0].lastEntry).toEqual(f2); // what a computer needs to bring it back (§8.10)
    const p1 = await list("&limit=2");
    expect(p1.items.length).toBe(2);
    const p2 = await list(`&limit=2&cursor=${encodeURIComponent(p1.nextCursor)}`);
    expect([(p2.items as Json[]).map((i) => i.path), p2.nextCursor]).toEqual([["gone/f1.txt"], null]);
    await ok(commit(laptop, [await fileChange(laptop, "gone/f0.txt", "back")]));
    expect(((await list()).items as Json[]).map((i) => i.path)).toEqual(["gone/f2.txt", "gone/f1.txt"]);
  });

  it("lists at most historyMaxVersionsPerPath versions of one path", async () => {
    const a = await fileChange(laptop, "hist/one.txt", "version a");
    const b = await fileChange(laptop, "hist/one.txt", "version b");
    const total = DEFAULTS.historyMaxVersionsPerPath + 2;
    for (let i = 0; i < total; i++) {
      const change = { ...(i % 2 === 0 ? a : b), base: i === 0 ? { absent: true } : { any: true } };
      await ok(commit(laptop, [change], i === 0 ? parents : {}));
    }
    let listed = 0;
    let before: number | null = null;
    for (let pages = 0; pages < 20; pages++) {
      const q: string = before === null ? "" : `&beforeSeq=${before}`;
      const page = await ok(call("GET", `/v1/ns/${ns}/history?path=hist/one.txt&limit=${DEFAULTS.historyPageMax}${q}`, laptop));
      listed += page.versions.length;
      before = page.nextBeforeSeq;
      if (before === null) break;
    }
    expect(before).toBeNull();
    expect(listed).toBe(DEFAULTS.historyMaxVersionsPerPath);
  }, 120_000);
});

describe("locks (files-api.md §8.6)", () => {
  it("refuses a principal's lock beyond locksPerPrincipalMax with 429 rate_limited; other principals are not affected", async () => {
    await ok(commit(laptop, [await fileChange(laptop, "locks/l.txt", "x")], parents));
    const take = (who: Who) => call("POST", `/v1/ns/${ns}/locks`, who, { path: "locks/l.txt", reason: "editing", timeoutS: 600 });
    let last: Json = null;
    for (let i = 0; i < DEFAULTS.locksPerPrincipalMax; i++) last = await ok(take(laptop), 201);
    const e = await fails(take(laptop), 429, "rate_limited");
    expect(e.details).toMatchObject({ limitName: "locksPerPrincipalMax" });
    expect(e.retryAfterMs).toBeGreaterThan(0);
    await ok(take(machine), 201);
    await ok(call("DELETE", `/v1/ns/${ns}/locks/${last.lockId}`, laptop), 204);
    await ok(take(laptop), 201);
  }, 120_000);
});

describe("FilesService for B3 (webdav.md §4.2, §12)", () => {
  it("keeps dead-property patches all or nothing within the per-resource limits", async () => {
    await ok(commit(laptop, [await fileChange(laptop, "props/p.txt", "p"), await fileChange(laptop, "props/q.txt", "q")], parents));
    const prop = (name: string, size = 10) => ({ ns: "urn:x", name, valueXml: "v".repeat(size) });
    const set = (...props: Json[]) => props.map((p) => ({ op: "set", prop: p }));
    const patch = (path: string, ops: Json[]) => svc.props.patch(rw, ns, path, ops as never, { lockTokens: [] });

    const many = Array.from({ length: DEFAULTS.webdavDeadPropsMax }, (_, i) => prop(`p${i}`));
    expect((await patch("props/p.txt", set(...many))).ok).toBe(true);
    expect(await patch("props/p.txt", set(prop("one-more")))).toEqual({ ok: false, results: [{ ns: "urn:x", name: "one-more", status: 507 }] });
    expect((await svc.props.get(rw, ns, ["props/p.txt"])).get("props/p.txt")?.length).toBe(DEFAULTS.webdavDeadPropsMax);

    const big = prop("big", DEFAULTS.webdavDeadPropValueMaxBytes + 1);
    expect((await patch("props/q.txt", set(prop("small"), big))).results.map((r) => r.status)).toEqual([424, 507]);
    const total = Array.from({ length: 5 }, (_, i) => prop(`t${i}`, 4000));
    expect((await patch("props/q.txt", set(...total))).results.map((r) => r.status)).toEqual([424, 424, 424, 424, 507]);
    const live = await patch("props/q.txt", [...set(prop("fine")), { op: "set", prop: { ns: "DAV:", name: "getlastmodified", valueXml: "x" } }]);
    expect(live.results.map((r) => r.status)).toEqual([424, 403]);
    expect((await svc.props.get(rw, ns, ["props/q.txt"])).get("props/q.txt") ?? []).toEqual([]);
  });

  it("checks a restricted app password's scope before the namespace lookup (state.md §4.2 step 1 before step 2)", async () => {
    expect((await svc.listSpaces(restricted)).map((s) => s.spaceId)).toEqual([ns]);
    expect((await rejects(svc.stat(restricted, "spc_01JZZZZZZZZZZZZZZZZZZZZZZZ", "x.txt"), "space_not_allowed")).details).toEqual({ spaceId: "spc_01JZZZZZZZZZZZZZZZZZZZZZZZ" });
    expect(await svc.stat(restricted, ns, "missing.txt")).toBeNull();
    await rejects(svc.stat(rw, "spc_01JZZZZZZZZZZZZZZZZZZZZZZZ", "x.txt"), "not_found");
  });
});
