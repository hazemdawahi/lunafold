import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { D, type CommitRequest, type DeletedItem, type DeploymentStatus, type Entry, type PutChange } from "../src/contract.ts";
import { completeStepUp, stepUpState } from "../src/auth/stepUp.ts";
import { serverClock } from "../src/lib/clock.ts";
import { isUlid } from "../src/lib/ulid.ts";
import { app } from "../src/state/app.ts";
import { hashBytes } from "../src/files/chunker.ts";
import { EditingLock, saveDoc, saveDocAsCopy, type OpenDoc } from "../src/files/editorSave.ts";
import { commitOne, deleteChange, moveChange } from "../src/files/fileOps.ts";
import { commit, prepareFile, putChange } from "../src/files/upload.ts";
import { uploadAll, uploadProblem, type ConflictChoice, type ItemState, type UploadFlowDeps, type UploadItem } from "../src/files/uploadFlow.ts";
import { restoreDeleted } from "../src/files/versions.ts";
import { apiError, FakeFilesRouter, json } from "./helpers/fakeRouter.ts";
import { flush } from "./helpers/timers.ts";

// Web uploads, conflicts, protected paths and editor saves against an in-memory router (files-api.md §8, §11).

const NS = "spc_01m4ct3ve8hmpcbsmmqz5y9jyz";
const file = (text: string, path: string): UploadItem => ({ blob: new Blob([text]), path });

/** The page reads the space's `caseInsensitive` flag from the status it holds (files-api.md §6, §14.1). */
const setSpace = (caseInsensitive: boolean) => app.set({ status: { spaces: [{ spaceId: NS, caseInsensitive }] } as unknown as DeploymentStatus });

let router: FakeFilesRouter;
beforeEach(() => {
  router = new FakeFilesRouter().install();
  app.set({ stepUpAt: serverClock.now() });
  setSpace(true);
});
afterEach(() => {
  completeStepUp(false);
  app.set({ stepUpAt: null, status: null });
});

function deps(over: Partial<UploadFlowDeps> = {}) {
  const states = new Map<number, ItemState>();
  const asked: string[] = [];
  const d: UploadFlowDeps = {
    resolveConflict: async (path) => {
      asked.push(path);
      return "skip";
    },
    allowProtected: async () => true,
    onItem: (i, s) => states.set(i, s),
    deviceName: "iPhone",
    ...over,
  };
  return { d, states, asked };
}

describe("uploadAll", () => {
  it("hashes, sends only missing chunks and commits new files with base absent", async () => {
    const same = "same bytes";
    router.blobs.set((await hashBytes(new TextEncoder().encode(same))).chunks[0]!.sha256, new TextEncoder().encode(same));
    const { d, states } = deps();
    const summary = await uploadAll(NS, [file("hello world\n", "docs/hello.txt"), file(same, "docs/same.txt")], d);
    expect(summary).toEqual({ done: 2, copied: 0, skipped: 0, failed: 0 });
    expect(router.of("PUT", "/v1/blobs/")).toHaveLength(1);
    const [req] = router.commits();
    expect(req!.changes.map((c) => [c.op, (c as PutChange).path, (c as PutChange).base])).toEqual([
      ["put", "docs/hello.txt", { absent: true }],
      ["put", "docs/same.txt", { absent: true }],
    ]);
    expect(req!.options).toEqual({ autoParents: true });
    expect(isUlid(req!.idempotencyKey)).toBe(true);
    expect((req!.changes[0] as PutChange).contentId).toBe("975a5942c66d362ee6e0203f053b726fb268a9fb800ab9f236a1467a0a2a0075");
    expect([...states.values()].map((s) => s.status)).toEqual(["done", "done"]);
    for (const r of router.requests) if (r.method !== "GET") expect(r.headers["Lunafold-Request"]).toBe("1");
  });

  it("refuses invalid names, never-synced paths and files above maxFileBytes without a request", async () => {
    const big = { size: D.maxFileBytes + 1 } as Blob;
    const { d, states } = deps();
    const summary = await uploadAll(NS, [file("x", "a//b"), file("SECRET=1", "app/.env"), { blob: big, path: "huge.iso" }], d);
    expect(summary).toEqual({ done: 0, copied: 0, skipped: 0, failed: 3 });
    expect(router.requests).toHaveLength(0);
    expect([...states.values()].map((s) => s.detail)).toEqual([
      "Not a valid path: it has two / in a row.",
      "It never syncs: secrets stay on their own machine.",
      "It is larger than 5 GB, the most a browser can send.",
    ]);
    // Each fails for what it is: nothing is gained by sending it again.
    expect([...states.values()].map((s) => s.never)).toEqual([true, true, true]);
    expect(uploadProblem(".env.example", 1, true)).toBeNull();
    // A case-insensitive space folds the never-synced list (state.md §10.3): `.ENV` is `.env` there.
    expect(uploadProblem("app/.ENV", 1, true)).toBe("It never syncs: secrets stay on their own machine.");
    expect(uploadProblem("app/.ENV", 1, false)).toBeNull();
  });

  it("queries missing chunks in batches of caps.blobMissingQueryMax", async () => {
    const { d } = deps({ missingQueryMax: 1 });
    await uploadAll(NS, [file("one", "1.txt"), file("two", "2.txt")], d);
    expect(router.of("POST", "/v1/blobs/missing").map((r) => (r.body as { sha256s: string[] }).sha256s.length)).toEqual([1, 1]);
  });

  it("splits large uploads into commits of at most commitMaxChanges", async () => {
    const items = Array.from({ length: D.commitMaxChanges + 1 }, (_, i) => file("same", `bulk/f${i}.txt`));
    const { d } = deps();
    const summary = await uploadAll(NS, items, d);
    expect(summary.done).toBe(D.commitMaxChanges + 1);
    expect(router.commits().map((c) => c.changes.length)).toEqual([D.commitMaxChanges, 1]);
    expect(router.of("PUT", "/v1/blobs/")).toHaveLength(1);
  });

  it("on 409 asks per file: overwrite uses the current version as base", async () => {
    router.seed("docs/a.txt", 41);
    const asked: Array<[string, number | null]> = [];
    const { d } = deps({
      resolveConflict: async (path, current) => {
        asked.push([path, current?.version ?? null]);
        return "overwrite";
      },
    });
    const summary = await uploadAll(NS, [file("new a", "docs/a.txt"), file("b", "docs/b.txt")], d);
    expect(asked).toEqual([["docs/a.txt", 41]]);
    expect(summary.done).toBe(2);
    const second = router.commits()[1]!;
    expect(second.changes.map((c) => (c as PutChange).base)).toEqual([{ version: 41 }, { absent: true }]);
    expect(second.idempotencyKey).not.toBe(router.commits()[0]!.idempotencyKey);
  });

  it("does not ask about a file the router already has with the same bytes", async () => {
    const same = await hashBytes(new TextEncoder().encode("already there"));
    router.entries.set("docs/dup.txt", { path: "docs/dup.txt", kind: "file", version: 60, contentId: same.contentId, etag: `"${same.contentId}"` } as unknown as Entry);
    router.seed("docs/other.txt", 61, "changed-by-laptop");
    const { d, states, asked } = deps({
      resolveConflict: async (path) => {
        asked.push(path);
        return "skip";
      },
    });
    const summary = await uploadAll(NS, [file("already there", "docs/dup.txt"), file("mine", "docs/other.txt")], d);
    expect(asked).toEqual(["docs/other.txt"]);
    expect(summary).toEqual({ done: 1, copied: 0, skipped: 1, failed: 0 });
    expect(states.get(0)).toMatchObject({ status: "done", detail: "already up to date" });
    expect(router.entries.get("docs/dup.txt")!.version).toBe(60);
  });

  it("skip keeps the existing file and commits the rest", async () => {
    router.seed("docs/a.txt", 41);
    const { d, states } = deps({ resolveConflict: async () => "skip" });
    const summary = await uploadAll(NS, [file("new a", "docs/a.txt"), file("b", "docs/b.txt")], d);
    expect(summary).toEqual({ done: 1, copied: 0, skipped: 1, failed: 0 });
    expect(states.get(0)).toMatchObject({ status: "skipped", detail: "kept the existing file" });
    expect(router.entries.get("docs/a.txt")!.version).toBe(41);
  });

  it("keep both commits a conflict copy with conflictOf and base absent", async () => {
    router.seed("docs/plan.md", 41);
    const { d, states } = deps({ resolveConflict: async (): Promise<ConflictChoice> => "keep_both" });
    const summary = await uploadAll(NS, [file("mine", "docs/plan.md")], d);
    expect(summary.copied).toBe(1);
    const copy = router.commits()[1]!.changes[0] as PutChange;
    expect(copy.path).toMatch(/^docs\/plan \(conflict from iPhone \d{4}-\d{2}-\d{2} \d{6}\)\.md$/);
    expect(copy.base).toEqual({ absent: true });
    expect(copy.conflictOf).toMatchObject({ path: "docs/plan.md", deviceName: "iPhone" });
    expect(states.get(0)).toMatchObject({ status: "copied", detail: copy.path });
    expect(router.entries.get("docs/plan.md")!.version).toBe(41);
  });

  it("overwrite of a file deleted meanwhile (current: null) uses base absent", async () => {
    router.intercept = (r) => {
      if (r.path.endsWith("/commit") && router.commits().length === 1) {
        return apiError(409, "conflict", { details: { conflicts: [{ path: "docs/gone.txt", expected: { version: 3 }, current: null }] } });
      }
      return null;
    };
    const { d } = deps({ resolveConflict: async () => "overwrite" });
    await uploadAll(NS, [{ ...file("x", "docs/gone.txt"), base: { version: 3 } }], d);
    expect((router.commits()[1]!.changes[0] as PutChange).base).toEqual({ absent: true });
  });

  it("asks once about protected paths, then commits with allowProtected", async () => {
    let asks = 0;
    const { d } = deps({
      allowProtected: async () => {
        asks++;
        return true;
      },
    });
    const summary = await uploadAll(NS, [file("{}", ".claude/settings.json"), file("x", ".git/config"), file("y", "notes.md")], d);
    expect(asks).toBe(1);
    expect(summary.done).toBe(3);
    expect(router.commits()[0]!.options).toEqual({ autoParents: true, allowProtected: true });
  });

  it("says of a file that it waits for the owner's answer, as long as it does", async () => {
    router.seed("docs/a.txt", 41);
    const seen: Array<[string, boolean, boolean]> = [];
    const look = (question: string) => void seen.push([question, states.get(0)?.asks === true, states.get(1)?.asks === true]);
    const { d, states } = deps({
      allowProtected: async () => {
        look("protected");
        return true;
      },
      resolveConflict: async () => {
        look("there already");
        return "overwrite";
      },
    });
    const summary = await uploadAll(NS, [file("new a", "docs/a.txt"), file("{}", ".claude/settings.json")], d);
    expect(seen).toEqual([
      ["protected", false, true],
      ["there already", true, false],
    ]);
    expect(summary.done).toBe(2);
    expect([...states.values()].map((s) => s.asks)).toEqual([false, false]);
  });

  it("skips protected paths when the owner says no", async () => {
    const { d, states } = deps({ allowProtected: async () => false });
    const summary = await uploadAll(NS, [file("{}", ".claude/settings.json"), file("y", "notes.md")], d);
    expect(summary).toEqual({ done: 1, copied: 0, skipped: 1, failed: 0 });
    expect(states.get(0)).toMatchObject({ status: "skipped", detail: "protected path" });
    expect(router.commits()[0]!.options).toEqual({ autoParents: true });
  });

  it("asks for a passkey when the step-up is stale and retries once on step_up_required", async () => {
    app.set({ stepUpAt: null });
    router.stepUpFresh = false;
    const { d } = deps();
    const run = uploadAll(NS, [file("{}", ".claude/settings.json")], d);
    // Precheck: the step-up sheet opens before the first commit.
    for (let i = 0; i < 20 && !stepUpState.get().request; i++) await flush();
    expect(stepUpState.get().request?.reason).toBe("Write to a protected path");
    expect(router.commits()).toHaveLength(0);
    completeStepUp(true);
    // The router still says stale: the sheet opens once more, then the commit goes through.
    for (let i = 0; i < 20 && !stepUpState.get().request; i++) await flush();
    expect(router.commits()).toHaveLength(1);
    router.stepUpFresh = true;
    completeStepUp(true);
    expect(await run).toMatchObject({ done: 1 });
    expect(router.commits()).toHaveLength(2);
  });

  it("fails the batch when the step-up is cancelled", async () => {
    app.set({ stepUpAt: null });
    const { d, states } = deps();
    const run = uploadAll(NS, [file("{}", ".claude/settings.json")], d);
    for (let i = 0; i < 20 && !stepUpState.get().request; i++) await flush();
    completeStepUp(false);
    expect(await run).toMatchObject({ failed: 1 });
    expect(states.get(0)!.detail).toMatch(/cancelled/i);
    expect(router.commits()).toHaveLength(0);
  });

  it("says that a change the mass-delete guard holds waits on Home", async () => {
    router.intercept = (r) => (r.path.endsWith("/commit") ? apiError(409, "mass_delete_guard", { details: { guardId: "grd_1" } }) : null);
    const { d, states } = deps();
    const summary = await uploadAll(NS, [file("a", "a.txt")], d);
    expect(summary.failed).toBe(1);
    expect(states.get(0)!.detail).toBe("Held until you decide on Home: this would delete or change many files.");
  });

  it("gives up after a few rounds when the file keeps changing", async () => {
    router.intercept = (r) =>
      r.path.endsWith("/commit") ? apiError(409, "conflict", { details: { conflicts: [{ path: "a.txt", expected: { absent: true }, current: { version: 9 } }] } }) : null;
    const { d, states } = deps({ resolveConflict: async () => "overwrite" });
    const summary = await uploadAll(NS, [file("a", "a.txt")], d);
    expect(summary.failed).toBe(1);
    expect(states.get(0)!.detail).toBe("It kept changing on another machine. Try again.");
    expect(router.commits()).toHaveLength(4);
  });
});

describe("commit", () => {
  it("reuses one idempotency key across HTTP retries", async () => {
    let n = 0;
    router.intercept = (r) => (r.path.endsWith("/commit") && n++ === 0 ? apiError(503, "unavailable", { retryable: true }) : null);
    const p = await prepareFile(new Blob(["x"]), "x.txt");
    await commit(NS, [putChange(p, { absent: true })], { message: "web upload" });
    const [a, b] = router.commits();
    expect(a!.idempotencyKey).toBe(b!.idempotencyKey);
  });

  it("after idempotency_expired drops changes that are already current and resends the rest under a new key", async () => {
    const pa = await prepareFile(new Blob(["already"]), "a.txt");
    const pb = await prepareFile(new Blob(["pending"]), "b.txt");
    router.entries.set("a.txt", { path: "a.txt", version: 50, contentId: pa.hashed.contentId, etag: `"${pa.hashed.contentId}"` } as unknown as Entry);
    let n = 0;
    router.intercept = (r) => (r.path.endsWith("/commit") && n++ === 0 ? apiError(422, "idempotency_expired") : null);
    await commit(NS, [putChange(pa, { absent: true }), putChange(pb, { absent: true })], { message: "web upload" });
    const [first, second] = router.commits();
    expect(second!.changes.map((c) => (c as PutChange).path)).toEqual(["b.txt"]);
    expect(second!.idempotencyKey).not.toBe(first!.idempotencyKey);
  });

  it("a 409 whose conflicting changes are already current counts them as done and commits the rest under a new key (CR-39)", async () => {
    const pa = await prepareFile(new Blob(["same bytes"]), "a.txt");
    const pb = await prepareFile(new Blob(["new bytes"]), "b.txt");
    router.entries.set("a.txt", { path: "a.txt", kind: "file", version: 50, contentId: pa.hashed.contentId, etag: `"${pa.hashed.contentId}"` } as unknown as Entry);
    const res = await commit(NS, [putChange(pa, { absent: true }), putChange(pb, { absent: true })], { message: "web upload" });
    const [first, second] = router.commits();
    expect(first!.changes).toHaveLength(2);
    expect(second!.changes.map((c) => (c as PutChange).path)).toEqual(["b.txt"]);
    expect(second!.idempotencyKey).not.toBe(first!.idempotencyKey);
    expect(res?.results.map((r) => r.path)).toEqual(["b.txt"]);
    expect(router.entries.get("a.txt")!.version).toBe(50);
  });

  it("a retry that finds its own first attempt applied resolves without a second commit", async () => {
    const p = await prepareFile(new Blob(["sent twice"]), "twice.txt");
    let n = 0;
    router.intercept = (r) => {
      if (!r.path.endsWith("/commit") || n++ > 0) return null;
      // The first attempt lands, but its response is lost: the page retries with the same key and gets 409.
      router.entries.set("twice.txt", { path: "twice.txt", kind: "file", version: 101, contentId: p.hashed.contentId, etag: `"${p.hashed.contentId}"` } as unknown as Entry);
      throw new TypeError("network connection lost");
    };
    expect(await commit(NS, [putChange(p, { absent: true })], { message: "web upload" })).toBeNull();
    const sent = router.commits();
    expect(sent).toHaveLength(2);
    expect(sent[1]!.idempotencyKey).toBe(sent[0]!.idempotencyKey);
  });

  it("a 409 with other content, or a mix, is still a conflict for the caller", async () => {
    const p = await prepareFile(new Blob(["mine"]), "c.txt");
    router.seed("c.txt", 7, "someone-else");
    await expect(commit(NS, [putChange(p, { absent: true })], { message: "web upload" })).rejects.toMatchObject({ code: "conflict" });
    const q = await prepareFile(new Blob(["dup"]), "d.txt");
    router.entries.set("d.txt", { path: "d.txt", kind: "file", version: 8, contentId: q.hashed.contentId, etag: `"${q.hashed.contentId}"` } as unknown as Entry);
    await expect(commit(NS, [putChange(p, { absent: true }), putChange(q, { absent: true })], { message: "web upload" })).rejects.toMatchObject({ code: "conflict" });
    expect(router.commits()).toHaveLength(2);
  });

  it("commitOne asks for a step-up for moves that touch a protected path", async () => {
    app.set({ stepUpAt: null });
    router.seed("notes.md", 4);
    router.intercept = (r) => (r.path.endsWith("/commit") ? json(200, { seq: 101, committedAt: 1, results: [], conflictCopy: null }) : null);
    const run = commitOne(NS, moveChange(router.entries.get("notes.md")!, ".claude/notes.md"), "web move");
    for (let i = 0; i < 20 && !stepUpState.get().request; i++) await flush();
    expect(stepUpState.get().request).not.toBeNull();
    completeStepUp(true);
    await run;
    expect((router.commits()[0] as CommitRequest).options).toMatchObject({ allowProtected: true });
  });

  it("protected rules fold in a case-insensitive space: .VSCODE/tasks.json needs a step-up there, not elsewhere", async () => {
    app.set({ stepUpAt: null });
    const entry = router.seed(".VSCODE/tasks.json", 5);
    router.intercept = (r) => (r.path.endsWith("/commit") ? json(200, { seq: 101, committedAt: 1, results: [], conflictCopy: null }) : null);
    const run = commitOne(NS, deleteChange(entry), "web delete");
    for (let i = 0; i < 20 && !stepUpState.get().request; i++) await flush();
    expect(stepUpState.get().request?.reason).toBe("Change a protected file");
    completeStepUp(true);
    await run;
    expect(router.commits()[0]!.options).toMatchObject({ allowProtected: true });

    setSpace(false);
    await commitOne(NS, deleteChange(entry), "web delete");
    expect(stepUpState.get().request).toBeNull();
    expect(router.commits()[1]!.options).toEqual({ autoParents: true });
    // Upload and editor pre-checks use the same folded rule.
    setSpace(true);
    const doc: OpenDoc = { ns: NS, path: ".VSCODE/tasks.json", etag: '"c5"', exec: false, meta: { bom: false, eol: "\n", mixedEol: false } };
    router.intercept = null;
    app.set({ stepUpAt: serverClock.now() });
    await saveDoc(doc, "{}");
    expect(router.commits()[2]!.options).toMatchObject({ allowProtected: true });
    setSpace(false);
    await saveDoc({ ...doc, etag: router.entries.get(".VSCODE/tasks.json")!.etag! }, "{ }");
    expect(router.commits()[3]!.options).toEqual({ autoParents: true });
  });

  it("restoring a deleted protected path asks for the passkey first, folded in a case-insensitive space", async () => {
    app.set({ stepUpAt: null });
    const item = { path: ".CLAUDE/settings.json", deletedSeq: 9, deletedAt: 1, deviceName: "iPhone", lastEntry: { path: ".CLAUDE/settings.json", kind: "file", version: 8 } } as unknown as DeletedItem;
    router.intercept = (r) => (r.path.endsWith("/restore") ? json(200, { seq: 103, committedAt: 1, results: [], conflictCopy: null }) : null);
    const run = restoreDeleted(NS, item);
    for (let i = 0; i < 20 && !stepUpState.get().request; i++) await flush();
    expect(stepUpState.get().request?.reason).toBe("Restore a protected file");
    expect(router.of("POST", "/restore")).toHaveLength(0);
    completeStepUp(true);
    await run;
    expect(router.of("POST", "/restore")).toHaveLength(1);
    app.set({ stepUpAt: null });
    setSpace(false);
    await restoreDeleted(NS, item);
    expect(stepUpState.get().request).toBeNull();
    expect(router.of("POST", "/restore")).toHaveLength(2);
  });

  it("restoring a folder with protected members asks for the passkey on step_up_required and restores again", async () => {
    app.set({ stepUpAt: null });
    const item = { path: "proj", deletedSeq: 9, deletedAt: 1, deviceName: "iPhone", lastEntry: { path: "proj", kind: "dir", version: 8 } } as unknown as DeletedItem;
    let refused = 0;
    router.intercept = (r) => {
      if (!r.path.endsWith("/restore")) return null;
      if (refused++ === 0) return apiError(403, "step_up_required");
      return json(200, { seq: 104, committedAt: 1, results: [], conflictCopy: null });
    };
    const run = restoreDeleted(NS, item);
    for (let i = 0; i < 20 && !stepUpState.get().request; i++) await flush();
    expect(stepUpState.get().request?.reason).toBe("Restore protected files inside this folder");
    expect(router.of("POST", "/restore")).toHaveLength(1);
    completeStepUp(true);
    await run;
    const [first, second] = router.of("POST", "/restore");
    expect(second!.body).toMatchObject({ path: "proj", seq: 8, recursive: true, base: { absent: true } });
    expect((second!.body as { idempotencyKey: string }).idempotencyKey).not.toBe((first!.body as { idempotencyKey: string }).idempotencyKey);
  });

  it("a protected file inside a folder: step-up once, then the same change again with allowProtected", async () => {
    app.set({ stepUpAt: null });
    const folder = { path: "proj", kind: "dir", version: 7 } as unknown as Entry;
    router.intercept = (r) => {
      if (!r.path.endsWith("/commit")) return null;
      const req = r.body as CommitRequest;
      if (!req.options?.allowProtected) return apiError(403, "protected_path", { details: { path: "proj/.mcp.json" } });
      return json(200, { seq: 102, committedAt: 1, results: [], conflictCopy: null });
    };
    const run = commitOne(NS, deleteChange(folder), "web delete");
    for (let i = 0; i < 20 && !stepUpState.get().request; i++) await flush();
    expect(stepUpState.get().request?.reason).toBe("Change protected files inside this folder (proj/.mcp.json)");
    expect(router.commits()).toHaveLength(1);
    completeStepUp(true);
    await expect(run).resolves.toMatchObject({ seq: 102 });
    const [first, second] = router.commits();
    expect(first!.options).toEqual({ autoParents: true });
    expect(second!.options).toEqual({ autoParents: true, allowProtected: true });
    expect(second!.changes).toEqual(first!.changes);
    expect(second!.idempotencyKey).not.toBe(first!.idempotencyKey);
  });

  it("a protected_path refusal is not retried when the owner cancels the passkey", async () => {
    app.set({ stepUpAt: null });
    router.intercept = (r) => (r.path.endsWith("/commit") ? apiError(403, "protected_path", { details: { path: "x/.git/config" } }) : null);
    const run = commitOne(NS, moveChange({ path: "x", kind: "dir", version: 2 } as unknown as Entry, "y"), "web move");
    for (let i = 0; i < 20 && !stepUpState.get().request; i++) await flush();
    completeStepUp(false);
    await expect(run).rejects.toThrow(/cancelled/i);
    expect(router.commits()).toHaveLength(1);
  });
});

describe("editor saves (files-api.md §11.2)", () => {
  const meta = { bom: false, eol: "\r\n" as const, mixedEol: false };

  it("saves against the loaded ETag and keeps the line endings", async () => {
    const cur = router.seed("docs/plan.md", 41, "c41");
    const doc: OpenDoc = { ns: NS, path: "docs/plan.md", etag: cur.etag!, exec: false, meta };
    const res = await saveDoc(doc, "a\nb\n");
    expect(res.kind).toBe("saved");
    const change = router.commits()[0]!.changes[0] as PutChange;
    expect(change.base).toEqual({ etag: '"c41"' });
    const put = router.of("PUT", "/v1/blobs/")[0]!;
    expect(new TextDecoder().decode(put.raw!)).toBe("a\r\nb\r\n");
    if (res.kind === "saved") expect(res.etag).toBe(`"${change.contentId}"`);
  });

  it("returns the current entry on 409 and saves as a new file when it is gone", async () => {
    router.seed("docs/plan.md", 42, "c42");
    const doc: OpenDoc = { ns: NS, path: "docs/plan.md", etag: '"c41"', exec: false, meta };
    const res = await saveDoc(doc, "mine");
    expect(res).toMatchObject({ kind: "conflict", current: { version: 42 } });

    router.entries.delete("docs/plan.md");
    const gone = await saveDoc(doc, "mine");
    expect(gone).toEqual({ kind: "conflict", current: null });
    const asNew = await saveDoc(doc, "mine", { absent: true });
    expect(asNew.kind).toBe("saved");
    expect((router.commits().at(-1)!.changes[0] as PutChange).base).toEqual({ absent: true });
  });

  it("saves a merge against the other side's ETag and can keep both", async () => {
    router.seed("docs/plan.md", 42, "c42");
    const doc: OpenDoc = { ns: NS, path: "docs/plan.md", etag: '"c41"', exec: false, meta };
    expect((await saveDoc(doc, "merged", { etag: '"c42"' })).kind).toBe("saved");
    const copy = await saveDocAsCopy({ ...doc, etag: '"c42"' }, "mine", "iPhone");
    expect(copy.kind).toBe("copy");
    if (copy.kind === "copy") expect(copy.path).toMatch(/^docs\/plan \(conflict from iPhone /);
  });

  it("a save of the bytes the router already has (someone saved the same text) is saved, not a conflict", async () => {
    const same = await hashBytes(new TextEncoder().encode("x\r\ny\r\n"));
    router.entries.set("docs/plan.md", { path: "docs/plan.md", kind: "file", version: 43, contentId: same.contentId, etag: `"${same.contentId}"` } as unknown as Entry);
    const doc: OpenDoc = { ns: NS, path: "docs/plan.md", etag: '"c41"', exec: false, meta };
    const res = await saveDoc(doc, "x\ny\n");
    expect(res).toEqual({ kind: "saved", etag: `"${same.contentId}"`, version: null });
    expect(router.commits()).toHaveLength(1);
  });

  it("sends allowProtected for protected files", async () => {
    router.seed(".claude/settings.json", 3, "c3");
    const doc: OpenDoc = { ns: NS, path: ".claude/settings.json", etag: '"c3"', exec: false, meta: { bom: false, eol: "\n", mixedEol: false } };
    await saveDoc(doc, "{}");
    expect(router.commits()[0]!.options).toMatchObject({ allowProtected: true });
  });

  it("takes an informational editing lock and releases it", async () => {
    const lock = new EditingLock(NS, "docs/plan.md");
    await lock.acquire();
    expect(router.of("POST", "/locks")[0]!.body).toEqual({ path: "docs/plan.md", reason: "editing", informational: true, timeoutS: D.editingLockTtlS });
    lock.release(true);
    await flush();
    expect(router.of("DELETE", "/locks/")).toHaveLength(1);
    expect(lock.current).toBeNull();
  });

  it("gives back a lock that the hub grants after the editor has closed", async () => {
    let grant = () => undefined as void;
    const asked = new Promise<void>((resolve) => (grant = resolve));
    router.intercept = async (r) => {
      if (r.method === "POST" && r.path.endsWith("/locks")) await asked;
      return null;
    };
    const lock = new EditingLock(NS, "docs/plan.md");
    const taken = lock.acquire();
    lock.release(true);
    expect(router.of("DELETE", "/locks/")).toHaveLength(0);
    grant();
    await taken;
    await flush();
    expect(router.of("DELETE", "/locks/")).toHaveLength(1);
    expect(lock.current).toBeNull();
  });

  it("never blocks editing when the lock cannot be taken", async () => {
    router.intercept = (r) => (r.path.endsWith("/locks") ? apiError(423, "locked", { retryable: false }) : null);
    const lock = new EditingLock(NS, "docs/plan.md");
    await expect(lock.acquire()).resolves.toBeUndefined();
    expect(lock.current).toBeNull();
  });
});
