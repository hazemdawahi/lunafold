// A small test of the in-memory FilesService fake (webdav.md §12.4).
import { describe, expect, it } from "vitest";
import {
  conflictCopyPath,
  FilesError,
  type FilesPrincipal,
  InMemoryFilesService,
  isNeverSyncedIn,
  isProtectedIn,
  type LockRequest,
} from "../src/files-service.ts";
import type { Change, CommitRequest, PutChange } from "../src/index.ts";

const SPACE = "spc_01m4ct3ve8hmpcbsmmqz5y9jyz";
const OTHER_SPACE = "spc_01m5aksdy83s8z8vrksxg7ecky";
const T0 = 1797431405000; // 2026-12-16T14:30:05Z

const laptop: FilesPrincipal = { kind: "device", id: "dev_01m2h6rpe8nq3q1hhw4qwhkr9d", name: "Studio MacBook", deviceKind: "laptop" };
const filesApp: FilesPrincipal = { kind: "app_password", id: "apw_01m68df0e8wmmej243f9qjr5mt", name: "Files app", spaces: [SPACE], readOnly: false };
const readOnly: FilesPrincipal = { ...filesApp, id: "apw_01m68df0e8wmmej243f9qjr5ma", readOnly: true };
const owner: FilesPrincipal = { kind: "web_session", id: "wss_01m840t5e8v7egcs3fjs3mmhp5", name: "Safari on iPhone" };

function setup(opts: { massDeleteMinFiles?: number } = {}) {
  let now = T0;
  const fs = new InMemoryFilesService({
    now: () => now,
    spaces: [
      { spaceId: SPACE, name: "Projects" },
      { spaceId: OTHER_SPACE, name: "Notes" },
    ],
    agentNamespaces: ["agt_claude"],
    ingestChunkBytes: 8,
    ...opts,
  });
  return { fs, advance: (ms: number) => (now += ms) };
}

const stream = (text: string) =>
  new ReadableStream<Uint8Array>({
    start(c) {
      c.enqueue(new TextEncoder().encode(text));
      c.close();
    },
  });
const readAll = async (body: ReadableStream<Uint8Array>) => new Response(body).text();
let keySeq = 0;
const key = () => `test-key-${String(++keySeq).padStart(8, "0")}`;

async function putText(fs: InMemoryFilesService, p: FilesPrincipal, path: string, text: string, base: PutChange["base"] = { absent: true }, extra: Partial<CommitRequest> = {}) {
  const ing = await fs.ingest(p, stream(text), { declaredLength: null, maxBytes: 1 << 20 });
  const change: PutChange = { op: "put", path, base, kind: "file", size: ing.size, chunks: ing.chunks, crc32: ing.crc32, contentId: ing.contentId, mtimeMs: T0 };
  return fs.commit(p, SPACE, { idempotencyKey: key(), changes: [change], options: { autoParents: true }, ...extra });
}

const code = async (promise: Promise<unknown>) => {
  try {
    await promise;
  } catch (e) {
    if (e instanceof FilesError) return e.code;
    throw e;
  }
  return "ok";
};

describe("InMemoryFilesService", () => {
  it("ingests in chunks with the state.md §2.3 content id, CRC-32 and etag", async () => {
    const { fs } = setup();
    const single = await fs.ingest(laptop, stream("hello world\n"), { declaredLength: 12, maxBytes: 100 });
    expect(single.crc32).toBe("af083b2d");
    expect(single.chunks.map((c) => c.size)).toEqual([8, 4]);
    const res = await putText(fs, laptop, "docs/hello.txt", "hello world\n");
    const entry = res.results[0]!.entry!;
    expect(entry.etag).toBe(`"${entry.contentId}"`);
    expect(entry.chunks).toBeUndefined();
    expect((await fs.stat(laptop, SPACE, "docs/hello.txt"))!.chunks).toHaveLength(2);
    expect(await code(fs.ingest(laptop, stream("x".repeat(20)), { declaredLength: 20, maxBytes: 10 }))).toBe("too_large");
    expect(await code(fs.ingest(laptop, stream("x".repeat(20)), { declaredLength: null, maxBytes: 10 }))).toBe("too_large");
  });

  it("reads whole files and ranges", async () => {
    const { fs } = setup();
    await putText(fs, laptop, "a.txt", "hello world\n");
    const whole = await fs.openRead(laptop, SPACE, "a.txt");
    expect([whole.status, await readAll(whole.body)]).toEqual([200, "hello world\n"]);
    const part = await fs.openRead(laptop, SPACE, "a.txt", { range: { offset: 6, length: 5 } });
    expect([part.status, part.range, await readAll(part.body)]).toEqual([206, { offset: 6, length: 5 }, "world"]);
    const tail = await fs.openRead(laptop, SPACE, "a.txt", { range: { suffix: 3 } });
    expect(await readAll(tail.body)).toBe("ld\n");
    expect(await code(fs.openRead(laptop, SPACE, "a.txt", { range: { offset: 50 } }))).toBe("range_not_satisfiable");
    expect(await code(fs.openRead(laptop, SPACE, "a.txt", { ifMatch: '"0"' }))).toBe("precondition_failed");
    expect(await code(fs.openRead(laptop, SPACE, "missing.txt"))).toBe("not_found");
  });

  it("enforces CAS bases and writes conflict copies on request", async () => {
    const { fs } = setup();
    const v1 = await putText(fs, laptop, "docs/plan.md", "v1");
    expect(await code(putText(fs, laptop, "docs/plan.md", "v2", { version: v1.seq + 5 }))).toBe("conflict");
    const copy = await putText(fs, filesApp, "docs/plan.md", "v2", { etag: '"stale"' }, { options: { onConflict: "conflict_copy" } });
    expect(copy.conflictCopy).toEqual({
      requestedPath: "docs/plan.md",
      path: "docs/plan (conflict from Files app 2026-12-16 143005).md",
    });
    expect(copy.results[0]!.entry!.conflictOf).toEqual({ path: "docs/plan.md", deviceName: "Files app", at: T0 });
    expect(copy.results[0]!.entry!.deviceId).toBe(filesApp.id);
  });

  it("names conflict copies like state.md §8", () => {
    const taken = new Set(["report (conflict from MacBook 2026-12-16 143005).xlsx"]);
    expect(conflictCopyPath("report.xlsx", "MacBook", T0, (p) => taken.has(p))).toBe("report (conflict from MacBook 2026-12-16 143005 2).xlsx");
    expect(conflictCopyPath("cfg/.env", "Sam's Mac!", T0, () => false)).toBe("cfg/.env (conflict from Sams Mac 2026-12-16 143005)");
  });

  it("is idempotent per key and rejects a reused key with another body", async () => {
    const { fs } = setup();
    const req: CommitRequest = { idempotencyKey: "same-key-0000000001", changes: [{ op: "mkdir", path: "docs", base: { absent: true }, mtimeMs: T0 }] };
    const first = await fs.commit(laptop, SPACE, req);
    expect(await fs.commit(laptop, SPACE, req)).toEqual(first);
    expect(fs.head(SPACE)).toBe(1);
    expect(await code(fs.commit(laptop, SPACE, { ...req, message: "other" }))).toBe("idempotency_mismatch");
  });

  it("checks structure: parents, case collisions, non-empty directories", async () => {
    const { fs } = setup();
    const mk = (path: string) => fs.commit(laptop, SPACE, { idempotencyKey: key(), changes: [{ op: "mkdir", path, base: { absent: true }, mtimeMs: T0 }] });
    expect(await code(mk("a/b"))).toBe("parent_missing");
    await mk("Docs");
    expect(await code(mk("docs"))).toBe("case_conflict");
    await putText(fs, laptop, "Docs/x.txt", "x");
    expect(await code(fs.commit(laptop, SPACE, { idempotencyKey: key(), changes: [{ op: "delete", path: "Docs", base: { any: true } }] }))).toBe("dir_not_empty");
  });

  it("moves, copies and deletes subtrees with their dead properties", async () => {
    const { fs } = setup();
    await putText(fs, laptop, "src/a.txt", "a");
    await putText(fs, laptop, "src/sub/b.txt", "b");
    await fs.props.patch(owner, SPACE, "src/a.txt", [{ op: "set", prop: { ns: "urn:x", name: "color", valueXml: "red" } }], { lockTokens: [] });
    const moved = await fs.commit(laptop, SPACE, { idempotencyKey: key(), changes: [{ op: "move", from: "src", to: "dst", base: { any: true } }] });
    expect(moved.results[0]).toMatchObject({ op: "move", path: "dst", affected: 4 });
    const feed = fs.changeLog(SPACE).at(-1)!;
    expect(feed.items.filter((i) => i.movedFrom !== null).map((i) => [i.movedFrom, i.path])).toContainEqual(["src/sub/b.txt", "dst/sub/b.txt"]);
    expect((await fs.props.get(owner, SPACE, ["dst/a.txt"])).get("dst/a.txt")).toEqual([{ ns: "urn:x", name: "color", valueXml: "red" }]);
    await fs.commit(laptop, SPACE, { idempotencyKey: key(), changes: [{ op: "copy", from: "dst", to: "copy" }] });
    expect((await fs.list(laptop, SPACE, "")).entries.map((e) => e.path)).toEqual(["copy", "dst"]);
    const beforeDelete = fs.head(SPACE);
    const del = await fs.commit(laptop, SPACE, { idempotencyKey: key(), changes: [{ op: "delete", path: "dst", base: { any: true }, recursive: true }] });
    expect(del.results[0]!.affected).toBe(4);
    expect(await fs.stat(laptop, SPACE, "dst/a.txt")).toBeNull();
    expect(await fs.stat(laptop, SPACE, "dst/a.txt", { atSeq: beforeDelete })).not.toBeNull();
    expect(await fs.stat(laptop, SPACE, "dst/a.txt", { atSeq: moved.seq - 1 })).toBeNull();
  });

  it("takes a directory's entries and then the directory as plain deletes in one commit (state.md §4.1)", async () => {
    const { fs } = setup();
    await putText(fs, laptop, "pkg/a.txt", "a");
    await putText(fs, laptop, "pkg/dist/app.js", "built");
    const del = (path: string, recursive?: true): Change => ({ op: "delete", path, base: { any: true }, ...(recursive ? { recursive } : {}) });
    const commit = (changes: Change[]) => fs.commit(laptop, SPACE, { idempotencyKey: key(), changes });
    // Something the writer did not name is inside: the directory answers dir_not_empty, not invalid_request.
    expect(await code(commit([del("pkg/a.txt"), del("pkg")]))).toBe("dir_not_empty");
    expect(await fs.stat(laptop, SPACE, "pkg/a.txt")).not.toBeNull();
    const res = await commit([del("pkg/dist/app.js"), del("pkg/a.txt"), del("pkg/dist"), del("pkg")]);
    expect(res.results.map((r) => r.affected)).toEqual([1, 1, 1, 1]);
    expect(await fs.stat(laptop, SPACE, "pkg")).toBeNull();
    // A recursive subtree still may not overlap another change, and a path appears once.
    await putText(fs, laptop, "pkg/a.txt", "a");
    expect(await code(commit([del("pkg", true), del("pkg/a.txt")]))).toBe("invalid_request");
    expect(await code(commit([del("pkg/a.txt"), del("pkg/a.txt")]))).toBe("invalid_request");
  });

  it("a recursive delete with seenSeq leaves what was written after it, and names it (state.md §4.1, §4.3)", async () => {
    const { fs } = setup();
    await putText(fs, laptop, "d/a.txt", "a0");
    await putText(fs, laptop, "d/b.txt", "b0");
    const seen = (await putText(fs, laptop, "d/sub/c.txt", "c0")).seq;
    const base = { version: (await fs.stat(laptop, SPACE, "d"))!.version };
    await putText(fs, filesApp, "d/new.txt", "new");
    const edit = await putText(fs, filesApp, "d/a.txt", "a1", { any: true });
    const del = (seenSeq?: number): CommitRequest => ({ idempotencyKey: key(), changes: [{ op: "delete", path: "d", base, recursive: true, ...(seenSeq === undefined ? {} : { seenSeq }) }] });
    const res = await fs.commit(laptop, SPACE, del(seen));
    expect(res.results[0]).toMatchObject({ op: "delete", path: "d", affected: 3, kept: { count: 2, paths: ["d/a.txt", "d/new.txt"] } });
    expect(res.results[0]!.entry).toMatchObject({ path: "d", version: base.version });
    expect(fs.changeLog(SPACE).at(-1)!.items.map((i) => [i.op, i.path])).toEqual([
      ["delete", "d/b.txt"],
      ["delete", "d/sub"],
      ["delete", "d/sub/c.txt"],
    ]);
    expect((await fs.stat(laptop, SPACE, "d/a.txt"))!.version).toBe(edit.seq);
    expect(await fs.stat(laptop, SPACE, "d/new.txt")).not.toBeNull();
    expect(await fs.stat(laptop, SPACE, "d/sub")).toBeNull();
    // Without seenSeq, or once the writer has seen everything, the whole subtree goes.
    const all = await fs.commit(laptop, SPACE, del(res.seq));
    expect(all.results[0]).toMatchObject({ entry: null, affected: 3 });
    expect(all.results[0]!.kept).toBeUndefined();
    expect(await fs.stat(laptop, SPACE, "d")).toBeNull();
  });

  it("lists directories first, then by code point", async () => {
    const { fs } = setup();
    for (const path of ["b.txt", "A.txt", "z/x.txt", "é.txt"]) await putText(fs, laptop, path, path);
    expect((await fs.list(laptop, SPACE, "")).entries.map((e) => e.path)).toEqual(["z", "A.txt", "b.txt", "é.txt"]);
    expect(await code(fs.list(laptop, SPACE, "b.txt"))).toBe("not_found");
  });

  it("enforces locks with compatibility, tokens, lock-null and expiry", async () => {
    const { fs, advance } = setup();
    await putText(fs, laptop, "docs/budget.xlsx", "numbers");
    const req: LockRequest = { path: "docs/budget.xlsx", depth: 0, scope: "exclusive", kind: "webdav", reason: "webdav", informational: false, timeoutS: 600, owner: null };
    const lock = await fs.locks.acquire(filesApp, SPACE, req);
    expect(lock.baseEtag).toMatch(/^"[0-9a-f]{64}"$/);
    expect(await code(fs.locks.acquire(owner, SPACE, { ...req, kind: "advisory", reason: "user", scope: "shared" }))).toBe("locked");
    expect(await code(putText(fs, laptop, "docs/budget.xlsx", "mine", { any: true }))).toBe("locked");
    const withToken = await putText(fs, filesApp, "docs/budget.xlsx", "theirs", { etag: lock.baseEtag! }, { options: { lockTokens: [lock.token!] } });
    const [listed] = await fs.locks.list(laptop, SPACE, { path: "docs/budget.xlsx", includeAncestors: true, includeDescendants: false });
    expect(listed!.token).toBeNull();
    const [own] = await fs.locks.list(filesApp, SPACE, { path: "docs", includeAncestors: false, includeDescendants: true });
    expect(own!.baseEtag).toBe(withToken.results[0]!.entry!.etag);
    expect(await code(fs.locks.release(laptop, SPACE, lock.token!))).toBe("forbidden");
    const lockNull = await fs.locks.acquire(filesApp, SPACE, { ...req, path: "docs/new.docx" });
    expect([lockNull.lockNull, lockNull.baseEtag]).toEqual([true, null]);
    expect(await code(fs.locks.acquire(filesApp, SPACE, { ...req, path: "nowhere/new.docx" }))).toBe("parent_missing");
    advance(600_000);
    expect(await fs.locks.list(filesApp, SPACE, { path: "docs", includeAncestors: false, includeDescendants: true })).toEqual([]);
    await putText(fs, laptop, "docs/budget.xlsx", "mine", { any: true });
  });

  it("patches dead properties all or nothing within the limits", async () => {
    const { fs } = setup();
    await putText(fs, laptop, "a.txt", "a");
    const set = (name: string, valueXml = "v") => ({ op: "set" as const, prop: { ns: "urn:x", name, valueXml } });
    const protectedProp = await fs.props.patch(filesApp, SPACE, "a.txt", [set("one"), { op: "set", prop: { ns: "DAV:", name: "getetag", valueXml: "x" } }], { lockTokens: [] });
    expect(protectedProp).toEqual({ ok: false, results: [{ ns: "urn:x", name: "one", status: 424 }, { ns: "DAV:", name: "getetag", status: 403 }] });
    const tooBig = await fs.props.patch(filesApp, SPACE, "a.txt", [set("big", "x".repeat(5000))], { lockTokens: [] });
    expect(tooBig.results[0]!.status).toBe(507);
    const many = Array.from({ length: 33 }, (_, i) => set(`p${i}`));
    expect((await fs.props.patch(filesApp, SPACE, "a.txt", many, { lockTokens: [] })).ok).toBe(false);
    expect((await fs.props.get(filesApp, SPACE, ["a.txt"])).get("a.txt")).toEqual([]);
    expect((await fs.props.patch(filesApp, SPACE, "a.txt", [set("one"), { op: "remove", ns: "urn:x", name: "two" }], { lockTokens: [] })).ok).toBe(true);
  });

  it("keeps seen records for app passwords only, within webdavSeenTtlMs", async () => {
    const { fs, advance } = setup();
    await fs.seen.record(filesApp, SPACE, "a.txt", '"e1"');
    await fs.seen.record(owner, SPACE, "a.txt", '"e2"');
    expect(await fs.seen.get(filesApp, SPACE, "a.txt")).toBe('"e1"');
    expect(await fs.seen.get(owner, SPACE, "a.txt")).toBeNull();
    advance(86_400_000);
    expect(await fs.seen.get(filesApp, SPACE, "a.txt")).toBeNull();
  });

  it("stores mass deletes as guard confirmations", async () => {
    const { fs } = setup({ massDeleteMinFiles: 3 });
    for (let i = 0; i < 6; i++) await putText(fs, laptop, `photos/${i}.jpg`, `p${i}`);
    const req: CommitRequest = { idempotencyKey: key(), changes: [{ op: "delete", path: "photos", base: { any: true }, recursive: true }] };
    const err = await fs.commit(laptop, SPACE, req).catch((e: FilesError) => e);
    expect(err).toBeInstanceOf(FilesError);
    expect(err).toMatchObject({ code: "mass_delete_guard", status: 409, details: { deleteCount: 6, trackedCount: 6, threshold: 3, state: "pending" } });
    const again = await fs.commit(laptop, SPACE, req).catch((e: FilesError) => e);
    expect((again as FilesError).details!.confirmationId).toBe((err as FilesError).details!.confirmationId);
    expect(await fs.stat(laptop, SPACE, "photos/0.jpg")).not.toBeNull();
  });

  it("applies never-synced and protected paths and parent_not_dir (state.md §5.4, §10.3, §10.4)", async () => {
    const { fs, advance } = setup();
    expect(await code(putText(fs, filesApp, "app/.env", "SECRET=1"))).toBe("never_synced_path");
    expect(await code(putText(fs, filesApp, ".env.example", "SECRET="))).toBe("ok");
    expect(await code(putText(fs, filesApp, ".claude/settings.json", "{}"))).toBe("protected_path");
    expect(await code(putText(fs, filesApp, ".claude/memory/notes.md", "x"))).toBe("protected_path");
    expect(await code(putText(fs, owner, ".vscode/tasks.json", "{}"))).toBe("protected_path");
    for (const who of [filesApp, owner]) expect(await code(putText(fs, who, "shop/.lunafold/setup.sh", "x"))).toBe("protected_path");
    expect(await code(putText(fs, laptop, "shop/.lunafold/setup.sh", "x"))).toBe("ok");
    const stepped: FilesPrincipal = { kind: "web_session", id: "wss_01m840t5e8v7egcs3fjs3mmhp5", name: "Safari on iPhone", stepUpAt: T0 };
    const allow = { options: { autoParents: true, allowProtected: true as const } };
    expect(await code(putText(fs, stepped, ".vscode/tasks.json", "{}", { absent: true }, allow))).toBe("ok");
    advance(301000);
    expect(await code(putText(fs, stepped, ".mcp.json", "{}", { absent: true }, allow))).toBe("step_up_required");
    expect(await code(putText(fs, laptop, ".git/config", "[core]"))).toBe("ok");
    await putText(fs, laptop, "notes.txt", "x");
    expect(await code(putText(fs, laptop, "notes.txt/inner.txt", "x"))).toBe("parent_not_dir");
  });

  it("checks the directories autoParents would create, and protects all of .claude but agent memory (state.md §4.2, §10.4)", async () => {
    const { fs } = setup();
    const err = await putText(fs, filesApp, ".claude/agent-memory/reviewer/MEMORY.md", "x").catch((e: FilesError) => e);
    expect(err).toMatchObject({ code: "protected_path", details: { path: ".claude" } });
    expect(await fs.stat(owner, SPACE, ".claude")).toBeNull();
    expect(await code(putText(fs, laptop, ".claude/agent-memory/reviewer/MEMORY.md", "x"))).toBe("ok");
    expect(await code(putText(fs, filesApp, ".claude/agent-memory/reviewer/notes.md", "x"))).toBe("ok");
    expect(await code(putText(fs, laptop, ".claude/skills/memory/notes.md", "x"))).toBe("ok");
    expect(await code(putText(fs, filesApp, ".claude/skills/memory/SKILL.md", "---\n"))).toBe("protected_path");
  });

  it("folds the path rules in case-insensitive namespaces (webdav.md §1; Go TestPathRulesIn)", () => {
    // path, never synced and protected as spelled, then folded
    const cases: [string, boolean, boolean, boolean, boolean][] = [
      [".ENV", false, false, true, false],
      ["app/.Env.Local", false, false, true, false],
      [".ENV.Example", false, false, false, false],
      ["x/.GIT/HOOKS/pre-commit", false, false, true, true],
      [".VSCODE/tasks.json", false, false, false, true],
      ["proj/.Claude/settings.json", false, false, false, true],
      [".claude/AGENT-MEMORY/x/m.md", false, true, false, false],
      [".claude/agents/x/MEMORY/m.md", false, true, false, true],
      ["shop/.Lunafold/Setup.sh", false, false, false, true],
      [".git/head", false, true, false, false],
      [".git/Objects/ab/cdef", false, true, false, false],
      ["Keys/Server.PEM", false, false, true, false],
      ["Notes/README.md", false, false, false, false],
      [".env", true, false, true, false],
      [".git/config", false, true, false, true],
    ];
    for (const [path, ...want] of cases) {
      expect([isNeverSyncedIn(path, false), isProtectedIn(path, false), isNeverSyncedIn(path, true), isProtectedIn(path, true)], path).toEqual(want);
    }
  });

  it("checks every protected entry a subtree change removes or creates, folded in case-insensitive spaces", async () => {
    const { fs } = setup();
    await putText(fs, laptop, "proj/.mcp.json", "{}");
    await putText(fs, laptop, "proj/src/a.txt", "a");
    await putText(fs, laptop, "other/b.txt", "b");
    const one = async (p: FilesPrincipal, change: Change, options: CommitRequest["options"] = {}) => {
      try {
        await fs.commit(p, SPACE, { idempotencyKey: key(), changes: [change], options });
        return "ok";
      } catch (e) {
        if (e instanceof FilesError) return `${e.code} ${String(e.details?.path ?? "")}`.trim();
        throw e;
      }
    };
    const delProj: Change = { op: "delete", path: "proj", base: { any: true }, recursive: true };
    expect(await one(filesApp, delProj)).toBe("protected_path proj/.mcp.json");
    expect(await one(filesApp, { op: "move", from: "proj", to: "moved", base: { any: true } })).toBe("protected_path proj/.mcp.json");
    expect(await one(filesApp, { op: "copy", from: "proj", to: "copied" })).toBe("protected_path copied/.mcp.json");
    expect(await one(filesApp, { op: "move", from: "other", to: "proj", base: { any: true }, toBase: { any: true } })).toBe("protected_path proj/.mcp.json");
    expect(await one(filesApp, { op: "move", from: "proj/src", to: "src2", base: { any: true } })).toBe("ok");
    expect(await one(owner, delProj)).toBe("protected_path proj/.mcp.json");
    expect(await one({ ...owner, stepUpAt: T0 }, delProj, { allowProtected: true })).toBe("ok");
    expect(await code(putText(fs, filesApp, ".VSCODE/tasks.json", "{}"))).toBe("protected_path");
    expect(await code(putText(fs, filesApp, "app/.ENV", "SECRET=1"))).toBe("never_synced_path");

    const linux = new InMemoryFilesService({ now: () => T0, spaces: [{ spaceId: SPACE, name: "Linux", caseInsensitive: false }], ingestChunkBytes: 8 });
    expect(await code(putText(linux, filesApp, ".VSCODE/tasks.json", "{}"))).toBe("ok");
    expect(await code(putText(linux, filesApp, "app/.ENV", "SECRET=1"))).toBe("ok");
  });

  it("refuses never-synced paths in agent namespaces, without overrides (state.md §4.2)", async () => {
    const { fs } = setup();
    const ing = await fs.ingest(laptop, stream("key"), { declaredLength: null, maxBytes: 1 << 20 });
    const put: PutChange = { op: "put", path: "config/skills/deploy/id_rsa", base: { absent: true }, kind: "file", size: ing.size, chunks: ing.chunks, crc32: ing.crc32, contentId: ing.contentId, mtimeMs: T0 };
    const commit = (change: PutChange) => fs.commit(laptop, "agt_claude", { idempotencyKey: key(), changes: [change], options: { autoParents: true } });
    expect(await code(commit(put))).toBe("never_synced_path");
    expect(await code(commit({ ...put, neverSyncOverride: true }))).toBe("never_synced_path");
    expect(await code(commit({ ...put, path: "config/skills/deploy/SKILL.md" }))).toBe("ok");
  });

  it("leaves a tombstone when a webdav lock expires (webdav.md §7.3)", async () => {
    const { fs, advance } = setup();
    await putText(fs, filesApp, "docs/budget.xlsx", "v1");
    const req: LockRequest = { path: "docs/budget.xlsx", depth: 0, scope: "exclusive", kind: "webdav", reason: "webdav", informational: false, timeoutS: 600, owner: null };
    const lock = await fs.locks.acquire(filesApp, SPACE, req);
    advance(601000);
    expect(await fs.locks.tombstone(filesApp, SPACE, "docs/budget.xlsx", lock.token!)).toEqual({ baseEtag: lock.baseEtag });
    expect(await fs.locks.tombstone(filesApp, SPACE, "docs/other.xlsx", lock.token!)).toBeNull();
    expect(await code(fs.locks.release(filesApp, SPACE, lock.token!))).toBe("ok");
    advance(86400000);
    expect(await fs.locks.tombstone(filesApp, SPACE, "docs/budget.xlsx", lock.token!)).toBeNull();
  });

  it("enforces principal scope", async () => {
    const { fs } = setup();
    expect((await fs.listSpaces(filesApp)).map((s) => s.spaceId)).toEqual([SPACE]);
    expect(await fs.resolveSpace(filesApp, "projects")).toMatchObject({ spaceId: SPACE });
    expect(await code(fs.resolveSpace(filesApp, "Notes"))).toBe("space_not_allowed");
    expect(await code(fs.stat(filesApp, "agt_claude", "sessions"))).toBe("forbidden");
    expect(await code(putText(fs, readOnly, "a.txt", "a"))).toBe("read_only");
    const admin: FilesPrincipal = { kind: "admin", id: "admin", name: "CLI" };
    expect(await code(putText(fs, admin, "a.txt", "a"))).toBe("forbidden");
    expect(await code(fs.stat(admin, SPACE, ""))).toBe("forbidden");
    expect(await code(fs.stat(owner, "agt_claude", ""))).toBe("forbidden");
    expect(await fs.stat(laptop, "agt_claude", "")).toMatchObject({ kind: "dir" });
    expect(await code(putText(fs, laptop, "a.txt", "a", { absent: true }, { options: { force: true } }))).toBe("forbidden");
    expect(await code(fs.stat(laptop, SPACE, "../etc"))).toBe("invalid_path");
    expect(await code(fs.stat(laptop, SPACE, "café"))).toBe("invalid_path");
  });
});
