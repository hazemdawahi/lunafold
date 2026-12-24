import { afterEach, describe, expect, it } from "vitest";
import type { Entry } from "../src/contract.ts";
import { ApiError } from "../src/api/errors.ts";
import { setFetch } from "../src/api/http.ts";
import { StepUpCancelled } from "../src/auth/stepUp.ts";
import { keepThis, useOther } from "../src/files/twoVersions.ts";
import { app, openNewSession, signedOut, toast } from "../src/state/app.ts";
import { twoVersions } from "../src/state/needs.ts";
import { optimistic, patchSession } from "../src/state/optimistic.ts";
import { archiveSession, renameSession } from "../src/state/sessionActions.ts";
import { lineCount, requestWords } from "../src/state/requestWords.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { byId, NS, session } from "./helpers/hub.ts";
import { flush } from "./helpers/timers.ts";

// Actions that show at once and are put back when the hub refuses (src/state/optimistic.ts), the ones on sessions and
// on files that two machines changed, and a tool's request in words (src/state/requestWords.ts).

afterEach(() => {
  signedOut();
  app.set({ auth: "unknown", toasts: [] });
});
const toasts = () => app.get().toasts.map((t) => [t.text, t.action?.label ?? null]);

describe("optimistic", () => {
  it("shows the change first, and puts it back with one line when the hub does not do it", async () => {
    app.set({ sessions: byId(session({ sessionId: "a", archived: false })) });
    const seen: boolean[] = [];
    const run = async () => {
      seen.push(app.get().sessions.a!.archived);
      throw new ApiError(0, { code: "unavailable" });
    };
    expect(await optimistic(() => patchSession("a", { archived: true }), run, "Not archived.")).toBe(false);
    expect(seen).toEqual([true]);
    expect(app.get().sessions.a!.archived).toBe(false);
    expect(toasts()).toEqual([["Not archived. Your hub did not answer. Check the connection.", null]]);
  });

  it("says nothing when the owner said no himself", async () => {
    expect(await optimistic(() => () => undefined, async () => Promise.reject(new StepUpCancelled()), "Not done.")).toBe(false);
    expect(toasts()).toEqual([]);
  });

  it("puts back only what the hub has not changed since", () => {
    app.set({ sessions: byId(session({ sessionId: "a", title: "old", archived: false })) });
    const putBack = patchSession("a", { title: "mine", archived: true });
    app.set((s) => ({ sessions: { ...s.sessions, a: { ...s.sessions.a!, title: "the hub's" } } }));
    putBack();
    expect([app.get().sessions.a!.title, app.get().sessions.a!.archived]).toEqual(["the hub's", false]);
    expect(() => patchSession("gone", { title: "x" })()).not.toThrow();
  });
});

describe("sessions", () => {
  it("archive offers Undo, which brings the session back", async () => {
    const s = session({ sessionId: "a" });
    app.set({ sessions: byId(s) });
    const sent: unknown[] = [];
    setFetch(async (_url, init) => {
      const body = JSON.parse(String(init.body)) as object;
      sent.push(body);
      return json(200, { ...app.get().sessions.a, ...body });
    });
    expect(await archiveSession(s, true)).toBe(true);
    expect(app.get().sessions.a!.archived).toBe(true);
    expect(toasts()).toEqual([["Archived.", "Undo"]]);
    app.get().toasts[0]!.action!.run();
    await flush();
    expect(sent).toEqual([{ archived: true }, { archived: false }]);
    expect(app.get().sessions.a!.archived).toBe(false);
  });

  it("rename shows the title at once; an empty one gives the agent's title back", async () => {
    const s = session({ sessionId: "a", title: "old" });
    app.set({ sessions: byId(s) });
    let sent: unknown;
    setFetch(async (_url, init) => {
      sent = JSON.parse(String(init.body));
      return json(200, { ...s, title: "The agent's" });
    });
    const done = renameSession(s, "  ");
    expect(app.get().sessions.a!.title).toBeNull();
    await done;
    expect(sent).toEqual({ title: null });
    expect(app.get().sessions.a!.title).toBe("The agent's");
    setFetch(async () => apiError(500, "internal", { message: "no" }));
    expect(await renameSession(app.get().sessions.a!, "mine")).toBe(false);
    expect(app.get().sessions.a!.title).toBe("The agent's");
  });

  it("a toast has one button at most, and New session knows the folder it was asked from", () => {
    toast("Hello", "info", 60_000, { label: "Undo", run: () => undefined });
    expect(toasts()).toEqual([["Hello", "Undo"]]);
    openNewSession({ spaceId: NS, cwd: "shop" });
    expect(app.get().newSession).toEqual({ spaceId: NS, cwd: "shop" });
    openNewSession();
    expect(app.get().newSession).toEqual({ spaceId: null, cwd: null });
  });
});

describe("a file that two machines changed", () => {
  const original = { path: "docs/plan.md", kind: "file", version: 41, deviceName: "Studio MacBook" } as unknown as Entry;
  const contents = { size: 7, mtimeMs: 5, exec: false, chunks: [{ sha256: "a".repeat(64), size: 7 }], crc32: "00000001", contentId: "b".repeat(64), conflictOf: { path: "docs/plan.md", deviceName: "Mac mini", at: 1 } };
  const copy = { path: "docs/plan (conflict).md", kind: "file", version: 44, ...contents } as unknown as Entry;
  // With its mark: a restore would bring back an ordinary file that nobody is asked about.
  const COPY_AGAIN = { op: "put", path: copy.path, base: { absent: true }, kind: "file", ...contents };
  let calls: Array<[string, unknown]> = [];
  function hub(file: Entry | null = original): void {
    calls = [];
    twoVersions.set({ byNs: { [NS]: [copy] } });
    app.set({ status: { spaces: [{ spaceId: NS, caseInsensitive: false }] } as never });
    setFetch(async (url, init) => {
      if (init.method === "GET" && url.includes("/entry")) return file ? json(200, file) : apiError(404, "not_found");
      if (init.method === "GET") return json(200, { items: [], nextCursor: null });
      const body = JSON.parse(String(init.body)) as Record<string, unknown>;
      calls.push([url.split("/").at(-1)!, body.changes ?? { path: body.path, seq: body.seq, base: body.base }]);
      return json(200, { seq: 50, committedAt: 1, results: [], conflictCopy: null });
    });
  }

  it("keeps the file as it is, at once, and Undo brings the copy back", async () => {
    hub();
    await keepThis(NS, copy);
    expect(calls).toEqual([["commit", [{ op: "delete", path: copy.path, base: { version: 44 } }]]]);
    expect(twoVersions.get().byNs[NS]).toEqual([]);
    expect(toasts()).toEqual([["Kept plan.md as it is.", "Undo"]]);
    app.get().toasts[0]!.action!.run();
    await flush();
    await flush();
    expect(calls[1]).toEqual(["commit", [COPY_AGAIN]]);
  });

  it("does not delete the last version when the file itself has gone since", async () => {
    hub(null);
    await keepThis(NS, copy);
    expect(calls).toEqual([]);
    expect(twoVersions.get().byNs[NS]).toEqual([copy]);
    expect(toasts()).toEqual([["plan.md is gone, and this version of it is left.", null]]);
    // The other answer is still there: the copy takes the file's place, and Undo makes it a copy again.
    await useOther(NS, copy);
    expect(calls).toEqual([["commit", [{ op: "move", from: copy.path, to: "docs/plan.md", base: { version: 44 }, toBase: { absent: true } }]]]);
  });

  it("uses the other machine's version, and Undo puts both back as they were", async () => {
    hub();
    await useOther(NS, copy);
    expect(calls).toEqual([["commit", [{ op: "move", from: copy.path, to: "docs/plan.md", base: { version: 44 }, toBase: { version: 41 } }]]]);
    expect(toasts()).toEqual([["plan.md is now the version from Mac mini.", "Undo"]]);
    app.get().toasts[0]!.action!.run();
    for (let i = 0; i < 4; i++) await flush();
    expect(calls.slice(1)).toEqual([
      ["restore", { path: "docs/plan.md", seq: 49 }],
      ["commit", [COPY_AGAIN]],
    ]);
  });
});

describe("requestWords", () => {
  const words = (rawInput: unknown, title = "Run it") => requestWords({ title, rawInput });

  it("puts a command in its box as it is, and lists every other field by its name", () => {
    expect(words({ command: "go test ./...\n| tee log", description: "Run the tests", timeout: 60000, run_in_background: true })).toEqual({
      title: "Run it",
      command: "go test ./...\n| tee log",
      files: [],
      rest: [
        { name: "description", value: "Run the tests" },
        { name: "timeout", value: "60000" },
        { name: "run_in_background", value: "true" },
      ],
      whole: undefined,
    });
  });

  it("names the files of an edit, with what it changes under them", () => {
    const w = words({ file_path: "/src/a.ts", old_string: "a", new_string: "b", edits: [{ x: 1 }] });
    expect([w.command, w.files, w.rest.map((f) => f.name)]).toEqual([null, ["/src/a.ts"], ["old_string", "new_string", "edits"]]);
    expect(w.rest[2]!.value).toBe('[\n  {\n    "x": 1\n  }\n]');
    expect(words({ paths: ["a", "b"] }).files).toEqual(["a", "b"]);
  });

  it("shows an unknown shape whole, and loses no field of any", () => {
    for (const input of [{ url: "https://x", method: "POST" }, ["a"], "text", 3, null, { command: 5 }, { paths: [1] }]) expect(words(input).whole).toEqual(input);
    expect(words(undefined).whole).toBeUndefined();
    const odd = { command: "ls", cmd: "rm -rf /", path: ["x", 1], file_path: "a", notebook_path: "b" };
    const w = words(odd);
    expect([w.command, ...w.files, ...w.rest.map((f) => f.name)]).toEqual(["ls", "a", "b", "cmd", "path"]);
    expect(requestWords({ rawInput: {} }).title).toBe("Use a tool");
    expect(lineCount("a\nb\n")).toBe(3);
  });
});
