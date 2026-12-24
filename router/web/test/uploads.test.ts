import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { D, type DeploymentStatus } from "../src/contract.ts";
import type { UploadItem } from "../src/files/uploadFlow.ts";
import { dropUpload, folderInView, retryUpload, shareOf, shareOfBatch, startUpload, stopUpload, uploadEnded, uploads, type UploadingFile, type UploadQuestions } from "../src/files/uploads.ts";
import { app, signedOut } from "../src/state/app.ts";
import { apiError, FakeFilesRouter } from "./helpers/fakeRouter.ts";
import { flush } from "./helpers/timers.ts";

// The uploads of the page (src/files/uploads.ts): each has its place by the folder it goes into, says how far it is, can
// be stopped, and keeps what did not get there until the owner sends it again or lets go.

const NS = "spc_01m4ct3ve8hmpcbsmmqz5y9jyz";
const item = (text: string, path: string): UploadItem => ({ blob: new Blob([text]), path });
const ask: UploadQuestions = { deviceName: "iPhone", resolveConflict: async () => "skip", allowProtected: async () => true };

let router: FakeFilesRouter;
beforeEach(() => {
  router = new FakeFilesRouter().install();
  app.set({ status: { spaces: [{ spaceId: NS, caseInsensitive: true }], caps: {} } as unknown as DeploymentStatus, toasts: [] });
});
afterEach(() => {
  for (const b of uploads.get().batches) dropUpload(b.id);
  uploads.set({ batches: [] });
  app.set({ status: null, toasts: [] });
});

/** Holds back the answer to one kind of request until `go` is called. */
function hold(method: string, part: string): { go: () => void } {
  let go = () => undefined as void;
  const gate = new Promise<void>((resolve) => (go = resolve));
  router.intercept = async (r) => {
    if (r.method === method && r.path.includes(part)) await gate;
    return null;
  };
  return { go: () => go() };
}

const toasts = () => app.get().toasts.map((t) => t.text);

describe("an upload", () => {
  it("shows in its folder while it goes on, and is gone when it is there", async () => {
    const gate = hold("POST", "/commit");
    const ended: string[] = [];
    const stop = uploadEnded.on((e) => void ended.push(e.dir));
    const done = startUpload(NS, "docs", [item("a", "docs/a.txt"), item("bb", "docs/b.txt")], ask);
    await flush();
    const [b] = uploads.get().batches;
    expect(b).toMatchObject({ ns: NS, dir: "docs", ended: false });
    expect(b!.files.map((f) => [f.path, f.size])).toEqual([
      ["docs/a.txt", 1],
      ["docs/b.txt", 2],
    ]);
    gate.go();
    expect(await done).toMatchObject({ done: 2, failed: 0 });
    expect(uploads.get().batches).toEqual([]);
    expect(ended).toEqual(["docs"]);
    stop();
  });

  it("says so in a toast when its folder is out of sight, and not when it is on the screen", async () => {
    await startUpload(NS, "docs", [item("a", "docs/a.txt")], ask);
    expect(toasts()).toEqual(["Uploaded 1 file to docs."]);
    app.set({ toasts: [] });
    const leave = folderInView(NS, "docs");
    await startUpload(NS, "docs", [item("b", "docs/b.txt")], ask);
    expect(toasts()).toEqual([]);
    leave();
    await startUpload(NS, "docs", [item("c", "docs/c.txt")], ask);
    expect(toasts()).toEqual(["Uploaded 1 file to docs."]);
  });

  it("keeps the files that did not get there, with why, and sends just those again", async () => {
    const res = await startUpload(NS, "docs", [item("a", "docs/a.txt"), item("KEY=1", "docs/.env")], ask);
    expect(res).toMatchObject({ done: 1, failed: 1 });
    const [b] = uploads.get().batches;
    expect(b).toMatchObject({ ended: true });
    expect(b!.files.map((f) => [f.path, f.detail])).toEqual([["docs/.env", "It never syncs: secrets stay on their own machine."]]);
    // Another try ends the same way, so the folder offers none (ui/files/Uploads.tsx).
    expect(b!.files.map((f) => f.never)).toEqual([true]);
    expect(toasts()).toEqual(["1 file not uploaded to docs."]);
    const before = router.commits().length;
    expect(await retryUpload(b!.id)).toMatchObject({ failed: 1, done: 0 });
    expect(router.commits()).toHaveLength(before);
    // It is one row again, not two.
    expect(uploads.get().batches).toHaveLength(1);
    dropUpload(uploads.get().batches[0]!.id);
    expect(uploads.get().batches).toEqual([]);
  });

  it("goes through on the second try", async () => {
    let refuse = true;
    router.intercept = (r) => (refuse && r.method === "POST" && r.path.endsWith("/commit") ? apiError(422, "invalid_request") : null);
    expect(await startUpload(NS, "", [item("a", "a.txt")], ask)).toMatchObject({ failed: 1 });
    // What the hub refused may go through another time.
    expect(uploads.get().batches[0]!.files.map((f) => f.never)).toEqual([undefined]);
    refuse = false;
    expect(await retryUpload(uploads.get().batches[0]!.id)).toMatchObject({ done: 1, failed: 0 });
    expect(uploads.get().batches).toEqual([]);
    expect(router.entries.has("a.txt")).toBe(true);
  });

  it("can be stopped: nothing of it is saved, and nothing is left on the screen", async () => {
    const gate = hold("PUT", "/v1/blobs/");
    const done = startUpload(NS, "docs", [item("a", "docs/a.txt"), item("b", "docs/b.txt")], ask);
    await flush();
    stopUpload(uploads.get().batches[0]!.id);
    gate.go();
    expect(await done).toBeNull();
    expect(router.commits()).toEqual([]);
    expect(uploads.get().batches).toEqual([]);
  });

  it("sends small files side by side, no more at once than the hub is asked for, and saves them in their order", async () => {
    let now = 0;
    let most = 0;
    const waiting: Array<() => void> = [];
    router.intercept = async (r) => {
      if (r.method !== "PUT") return null;
      most = Math.max(most, ++now);
      await new Promise<void>((resolve) => waiting.push(resolve));
      now--;
      return null;
    };
    let over = false;
    const done = startUpload(NS, "docs", Array.from({ length: 10 }, (_, i) => item(`text ${i}`, `docs/${i}.txt`)), ask).finally(() => (over = true));
    // As many as may go at once stand there, which takes a busy machine a while. One more would come in the next moments.
    await vi.waitFor(() => expect(waiting).toHaveLength(D.uploadConcurrency));
    for (let i = 0; i < 5; i++) await flush();
    while (!over) {
      waiting.shift()?.();
      await flush();
    }
    expect(await done).toMatchObject({ done: 10, failed: 0 });
    expect(most).toBe(D.uploadConcurrency);
    // One commit, in the order they were picked.
    expect(router.commits().map((c) => c.changes.map((x) => (x as { path: string }).path))).toEqual([Array.from({ length: 10 }, (_, i) => `docs/${i}.txt`)]);
  });

  it("two into the same folder stand side by side", async () => {
    const gate = hold("POST", "/commit");
    const both = [startUpload(NS, "docs", [item("a", "docs/a.txt")], ask), startUpload(NS, "docs", [item("b", "docs/b.txt")], ask)];
    await flush();
    expect(uploads.get().batches.map((b) => b.files[0]!.path)).toEqual(["docs/a.txt", "docs/b.txt"]);
    gate.go();
    expect((await Promise.all(both)).map((r) => r?.done)).toEqual([1, 1]);
  });

  it("ends with the sign-out", async () => {
    const gate = hold("PUT", "/v1/blobs/");
    const done = startUpload(NS, "docs", [item("a", "docs/a.txt")], ask);
    await flush();
    signedOut();
    expect(uploads.get().batches).toEqual([]);
    gate.go();
    expect(await done).toBeNull();
    expect(toasts()).toEqual([]);
  });

  it("has the browser ask before the page goes, for as long as it goes on", async () => {
    const page = { addEventListener: vi.fn(), removeEventListener: vi.fn() };
    vi.stubGlobal("window", page);
    const gate = hold("POST", "/commit");
    const done = startUpload(NS, "docs", [item("a", "docs/a.txt")], ask);
    await flush();
    expect(page.addEventListener).toHaveBeenCalledWith("beforeunload", expect.any(Function));
    expect(page.removeEventListener).not.toHaveBeenCalled();
    gate.go();
    await done;
    expect(page.removeEventListener).toHaveBeenCalledWith("beforeunload", page.addEventListener.mock.calls[0]![1]);
    vi.unstubAllGlobals();
  });
});

describe("how far an upload is", () => {
  const file = (size: number, status: UploadingFile["status"], doneBytes = 0, totalBytes = size): UploadingFile => ({ path: "a", size, status, doneBytes, totalBytes });

  it("only ever grows from one phase to the next", () => {
    const steps = [file(100, "waiting"), file(100, "hashing", 50), file(100, "hashing", 100), file(100, "uploading", 0), file(100, "uploading", 60), file(100, "uploading", 100), file(100, "committing", 100), file(100, "done", 100)].map(shareOf);
    expect(steps).toEqual([...steps].sort((a, b) => a - b));
    expect(steps[0]).toBe(0);
    expect(steps.at(-1)).toBe(1);
    expect(shareOf(file(0, "uploading", 0, 0))).toBeGreaterThan(0);
  });

  it("counts a large file for more than a small one", () => {
    const small = file(2000, "done");
    const large = file(8000, "waiting");
    expect(shareOfBatch([small, large])).toBeCloseTo(0.2);
    expect(shareOfBatch([])).toBe(1);
    // An empty file is some work too.
    expect(shareOfBatch([file(0, "done"), file(0, "waiting")])).toBeCloseTo(0.5);
  });
});
