import { describe, expect, it } from "vitest";
import type { Entry, HistoryVersion, Lock } from "../src/contract.ts";
import { changedTwice, dayAndTime, inSentence, lockEnds, lockLine, lockSentence, lockWords, placeOf, versionNote, versionOp } from "../src/files/fileWords.ts";
import { folderRows, holds, lockOf } from "../src/files/folder.ts";
import { cleanFolder, offered } from "../src/ui/files/FolderField.tsx";

// What a folder shows and says (src/files/folder.ts, fileWords.ts): one row a file, a lock where it holds, days and
// times as one says them.

const entry = (path: string, more: Partial<Entry> = {}): Entry =>
  ({ path, kind: "file", version: 1, size: 1, mtimeMs: 1, exec: false, etag: `"${path}"`, deviceId: "dev_x", deviceName: "Laptop", committedAt: 1, conflictOf: null, ...more }) as Entry;
const dir = (path: string) => entry(path, { kind: "dir", etag: null });
const copy = (path: string, of: string) => entry(path, { conflictOf: { path: of, deviceName: "Air", at: 5 } } as Partial<Entry>);
/** With plain spaces for the ones at which no line breaks. */
const breaking = (s: string) => s.replace(/\u00a0/g, " ");
const NOW = 1_000_000;
const lock = (path: string, more: Partial<Lock> = {}): Lock =>
  ({ lockId: `lck_${path}`, path, depth: 0, reason: "open_in_app", informational: false, expiresAt: NOW + 60_000, holder: { kind: "app_password", id: "apw_1", name: "Files app" }, ...more }) as Lock;

describe("the rows of a folder", () => {
  it("has folders first, one row for a file with its other versions, and leaves out the system's own files", () => {
    const list = [entry("d/a.md"), copy("d/a (conflict from Air).md", "d/a.md"), entry("d/.DS_Store"), dir("d/zoo"), entry("d/b.md")];
    const rows = folderRows(list, []);
    expect(rows.map((r) => [r.entry.path, r.copies.map((c) => c.path)])).toEqual([
      ["d/zoo", []],
      ["d/a.md", ["d/a (conflict from Air).md"]],
      ["d/b.md", []],
    ]);
    expect(folderRows(list, [], true).map((r) => r.entry.path)).toContain("d/.DS_Store");
  });

  it("gives a version whose file is gone a row of its own", () => {
    const rows = folderRows([copy("d/a (conflict from Air).md", "d/a.md"), entry("d/b.md")], []);
    expect(rows.map((r) => r.entry.path)).toEqual(["d/a (conflict from Air).md", "d/b.md"]);
  });

  it("puts a lock on the file it holds, and one of a whole folder on everything in it", () => {
    const rows = folderRows([entry("d/a.md"), entry("d/b.md")], [lock("d/a.md")]);
    expect(rows.map((r) => r.lock?.path ?? null)).toEqual(["d/a.md", null]);
    expect(lockOf("d/b.md", [lock("d", { depth: "infinity" })])?.path).toBe("d");
    expect(lockOf("d/b.md", [lock("d")])).toBeNull();
    expect(lockOf("d/b.md", [lock("", { depth: "infinity" })])?.path).toBe("");
    // The one that blocks counts before one that only tells.
    expect(lockOf("d/a.md", [lock("d/a.md", { informational: true }), lock("d/a.md", { lockId: "lck_2" })])?.lockId).toBe("lck_2");
  });

  it("lets a lock go when it ends, and says nothing about what this browser has open itself", () => {
    expect(holds(lock("a"), NOW)).toBe(true);
    expect(holds(lock("a", { expiresAt: NOW }), NOW)).toBe(false);
    const mine = lock("a", { informational: true, holder: { kind: "web_session", id: "web_1", name: "Safari" } } as Partial<Lock>);
    expect(holds(mine, NOW, "web_1")).toBe(false);
    expect(holds(mine, NOW, "web_2")).toBe(true);
    // A lock that blocks is news even to the one who took it.
    expect(holds({ ...mine, informational: false }, NOW, "web_1")).toBe(true);
  });
});

describe("the words of a file", () => {
  const now = new Date(2026, 11, 21, 21, 5).getTime();
  const at = (y: number, m: number, d: number, h: number, min: number) => new Date(y, m, d, h, min).getTime();

  it("says when something was as one says it", () => {
    expect(dayAndTime(at(2026, 11, 21, 20, 31), now, "en-GB")).toBe("Today 20:31");
    expect(dayAndTime(at(2026, 11, 20, 18, 40), now, "en-GB")).toBe("Yesterday 18:40");
    expect(breaking(dayAndTime(at(2026, 11, 18, 9, 12), now, "en-GB"))).toBe("18 Dec, 09:12");
    expect(breaking(dayAndTime(at(2025, 11, 18, 9, 12), now, "en-GB"))).toBe("18 Dec 2025, 09:12");
    // Just after midnight yesterday evening is yesterday, not "today" within 24 hours.
    expect(dayAndTime(at(2026, 11, 20, 23, 59), at(2026, 11, 21, 0, 1), "en-GB")).toBe("Yesterday 23:59");
    expect(inSentence(at(2026, 11, 21, 20, 31), now, "en-GB")).toBe("today 20:31");
    expect(breaking(inSentence(at(2026, 11, 18, 9, 12), now, "en-GB"))).toBe("18 Dec, 09:12");
  });

  it("names who has a file in use, by what the lock is for", () => {
    const by = (reason: string, kind = "device") => ({ reason, holder: { kind, id: "x", name: "build-box" } }) as Pick<Lock, "reason" | "holder">;
    expect(lockWords(by("agent_writing"))).toBe("being written by an agent on build-box");
    expect(lockWords(by("uploading"))).toBe("being written by build-box");
    expect(lockWords(by("editing", "web_session"))).toBe("being edited in build-box");
    expect(lockWords(by("open_in_app", "web_session"))).toBe("open in another app from build-box");
    expect(lockWords(by("open_in_app", "app_password"))).toBe("in use by build-box");
    // A reason of a newer hub still says something true.
    expect(lockWords(by("something_new"))).toBe("in use by build-box");
    expect(lockLine(by("open_in_app", "app_password"))).toBe("In use by build-box");
    expect(lockSentence(by("editing"))).toBe("Being edited in build-box.");
    expect(lockSentence(by("editing"), true)).toBe("Being edited in build-box: the whole folder.");
    expect(breaking(lockEnds({ expiresAt: NOW + 8 * 60_000 }, NOW))).toBe("ends in 8 min");
    // It never says that it has ended while it still shows.
    expect(breaking(lockEnds({ expiresAt: NOW - 1 }, NOW))).toBe("ends in 1 min");
  });

  it("says where a file is by its project and the folders right around it", () => {
    expect(placeOf("dev", [""])).toBe("dev");
    expect(placeOf("shop", ["docs"])).toBe("shop / docs");
    expect(placeOf("shop", ["src", "ui", "forms"])).toBe("shop / src / ui / forms");
    expect(placeOf("shop", ["src", "components", "checkout", "forms", "addresses"])).toBe("shop / … / forms / addresses");
    // Until the hub has said what the linked folder is called.
    expect(placeOf("", ["docs"])).toBe("docs");
  });

  it("says what made a version only where that is not plain, and drops the page's own notes", () => {
    const v = (op: string, message: string | null = null) => ({ op, message }) as Pick<HistoryVersion, "op" | "message">;
    expect([versionOp(v("put")), versionOp(v("restore")), versionOp(v("move_in"))]).toEqual([null, "restored", "moved here"]);
    expect([versionNote(v("put", "web edit")), versionNote(v("put", " ")), versionNote(v("put", "restore")), versionNote(v("put", "Before the release"))]).toEqual([null, null, null, "Before the release"]);
    expect([changedTwice(1), changedTwice(2)]).toEqual(["Changed on 2 machines", "3 versions to choose from"]);
  });
});

describe("a folder to put something into", () => {
  it("takes the slashes off that one types around it", () => {
    expect([cleanFolder(" /docs/drafts/ "), cleanFolder("/"), cleanFolder("")]).toEqual(["docs/drafts", "", ""]);
  });

  it("offers the folders that begin with what is typed, and a tool's own only after a dot", () => {
    const top = ["Archive", "docs", "drafts", ".git"];
    expect(offered("", top)).toEqual(["Archive", "docs", "drafts"]);
    expect(offered("d", top)).toEqual(["docs", "drafts"]);
    expect(offered("a", top)).toEqual(["Archive"]);
    expect(offered(".", top)).toEqual([".git"]);
    // The folder itself is no offer any more.
    expect(offered("docs", top)).toEqual([]);
    expect(offered("docs/n", ["docs/new", "docs/old"])).toEqual(["docs/new"]);
    expect(offered("", Array.from({ length: 20 }, (_, i) => `f${i}`))).toHaveLength(6);
  });
});
