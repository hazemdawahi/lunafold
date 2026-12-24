import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { CommitResult, DeletedItem, DeploymentStatus, Entry, RestoreRequest } from "../src/contract.ts";
import { completeStepUp } from "../src/auth/stepUp.ts";
import { serverClock } from "../src/lib/clock.ts";
import { app } from "../src/state/app.ts";
import { restoreDeleted, restoreVersion } from "../src/files/versions.ts";
import { restoredText, stillListedText } from "../src/ui/files/restored.ts";
import { apiError, FakeFilesRouter, json } from "./helpers/fakeRouter.ts";
import { flush } from "./helpers/timers.ts";

// Restore says what came back, from the router's answer (files-api.md §8.4, §8.5; state.md §7.3).

const NS = "spc_01m4ct3ve8hmpcbsmmqz5y9jyz";
const entry = (path: string, kind: "file" | "dir", version: number) => ({ path, kind, version }) as unknown as Entry;
const put = (path: string, kind: "file" | "dir" = "file") => ({ op: kind === "dir" ? "mkdir" : "put", path, entry: entry(path, kind, 51), previous: null, affected: 1 }) as CommitResult["results"][number];
const answer = (...results: CommitResult["results"]): CommitResult => ({ seq: 51, committedAt: 1, results, conflictCopy: null });

describe("restoredText", () => {
  it("names a file, a folder with what came back in it, and an empty folder", () => {
    expect(restoredText("notes/ideas.md", answer(put("notes/ideas.md")))).toBe("Restored notes/ideas.md.");
    expect(restoredText("drafts", answer(put("drafts", "dir"), put("drafts/intro.md"), put("drafts/outline.md")))).toBe("Restored drafts with 2 files.");
    expect(restoredText("src", answer(put("src", "dir"), put("src/lib", "dir"), put("src/lib/a.go"), put("src/main.go")))).toBe("Restored src with 2 files and 1 folder.");
    expect(restoredText("src", answer(put("src", "dir"), put("src/main.go")))).toBe("Restored src with 1 file.");
    expect(restoredText("empty", answer(put("empty", "dir")))).toBe("Restored the empty folder empty.");
  });

  it("counts what the router put back, not what the folder held: a folder that is there again, an answer with nothing", () => {
    // The folder itself was made again since the delete: only its files came back.
    expect(restoredText("drafts", answer(put("drafts/intro.md")))).toBe("Restored drafts with 1 file.");
    // A sibling whose name starts the same is not inside the folder.
    expect(restoredText("drafts", answer(put("drafts", "dir"), put("drafts-old/a.md")))).toBe("Restored the empty folder drafts.");
    expect(restoredText("drafts", answer())).toBe("Nothing to restore: drafts is already as it was.");
  });

  it("says when rows below a restored folder are still listed", () => {
    expect(stillListedText("drafts", 1)).toBe("1 item in drafts was deleted before the folder and is still listed: restore it by itself.");
    expect(stillListedText("drafts", 3)).toBe("3 items in drafts were deleted before the folder and are still listed: restore them by themselves.");
  });
});

describe("restoreDeleted", () => {
  let router: FakeFilesRouter;
  beforeEach(() => {
    router = new FakeFilesRouter().install();
    app.set({ stepUpAt: serverClock.now(), status: { spaces: [{ spaceId: NS, caseInsensitive: true }] } as unknown as DeploymentStatus });
  });
  afterEach(() => {
    completeStepUp(false);
    app.set({ stepUpAt: null, status: null });
  });

  it("asks for the row as its delete found it, the commit before the delete, and hands back the router's answer", async () => {
    const back = answer(put("drafts", "dir"), put("drafts/intro.md"), put("drafts/outline.md"));
    router.intercept = (r) => (r.path.endsWith("/restore") ? json(200, back) : null);
    const folder = { path: "drafts", deletedSeq: 40, deletedAt: 1, deviceName: "cloud", lastEntry: entry("drafts", "dir", 35) } as DeletedItem;
    expect(await restoreDeleted(NS, folder)).toEqual(back);
    const file = { path: "notes/ideas.md", deletedSeq: 12, deletedAt: 1, deviceName: "cloud", lastEntry: entry("notes/ideas.md", "file", 7) } as DeletedItem;
    router.intercept = (r) => (r.path.endsWith("/restore") ? json(200, answer(put("notes/ideas.md"))) : null);
    await restoreDeleted(NS, file);
    const [first, second] = router.of("POST", "/restore").map((r) => r.body as RestoreRequest);
    expect(first).toMatchObject({ path: "drafts", seq: 39, base: { absent: true }, recursive: true });
    expect(second).toMatchObject({ path: "notes/ideas.md", seq: 11, base: { absent: true }, recursive: false });
  });
});

describe("restoreVersion", () => {
  let router: FakeFilesRouter;
  beforeEach(() => {
    router = new FakeFilesRouter().install();
    app.set({ toasts: [], status: { spaces: [{ spaceId: NS, caseInsensitive: true }] } as unknown as DeploymentStatus });
  });
  afterEach(() => app.set({ toasts: [], status: null }));
  const asked = () => router.of("POST", "/restore").map((r) => r.body as RestoreRequest);
  const version = { seq: 41, committedAt: Date.now() - 60_000 };

  it("makes a version the current one without a question, and one tap on the toast puts the file back", async () => {
    // The restore is commit 51: the file as it was before it is the one of commit 50.
    router.intercept = (r) => (r.path.endsWith("/restore") ? json(200, answer(put("docs/plan.md"))) : null);
    expect(await restoreVersion(NS, "docs/plan.md", version)).toBe(true);
    expect(asked()).toEqual([expect.objectContaining({ path: "docs/plan.md", seq: 41 })]);
    // What stood there stays in the versions: no `base`, and nothing below the path.
    expect(asked()[0]).not.toHaveProperty("recursive");
    const toast = app.get().toasts.at(-1)!;
    expect(toast).toMatchObject({ kind: "success", action: { label: "Undo" } });
    expect(toast.text).toMatch(/^Restored the version of .+\.$/);
    toast.action!.run();
    await flush();
    expect(asked().at(-1)).toMatchObject({ path: "docs/plan.md", seq: 50 });
  });

  it("says that there is nothing to do when the file already is that version, with no way back to offer", async () => {
    router.intercept = (r) => (r.path.endsWith("/restore") ? json(200, answer()) : null);
    expect(await restoreVersion(NS, "docs/plan.md", version)).toBe(false);
    expect(app.get().toasts.at(-1)).toMatchObject({ text: "Nothing to restore: the file already is this version." });
    expect(app.get().toasts.at(-1)?.action).toBeUndefined();
  });

  it("says why when the way back fails", async () => {
    router.intercept = (r) => (r.path.endsWith("/restore") ? json(200, answer(put("docs/plan.md"))) : null);
    await restoreVersion(NS, "docs/plan.md", version);
    router.intercept = (r) => (r.path.endsWith("/restore") ? apiError(422, "invalid_request") : null);
    app.get().toasts.at(-1)!.action!.run();
    await flush();
    await flush();
    expect(app.get().toasts.at(-1)?.text).toMatch(/^Not undone\. /);
  });
});
