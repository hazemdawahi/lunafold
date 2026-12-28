// Who has which version of a big file (data.md §4.2, data-moves.md §3.2, §3.3, §4), on the real database of an object of its
// own: every story of the contract, what the table leaves open, what a device may not say, a list that is mended page by page,
// many deletes that wait for the owner, and random stories of three devices whose disks are the truth, also with a hub whose
// storage went back.
import { describe, expect, it, vi } from "vitest";
import stories from "../../contracts/examples/data-moves/DataStories.json";
import held from "../../contracts/examples/data-moves/DataStories.held.json";
import index from "../../contracts/examples/data-moves/DataStories.index.json";
import { DEFAULTS, dataHoldText, type DataAnswer, type DataChange, type DataHeldVersion, type DataSet, type DataStories, type StoryRecord, type StoryStep } from "../../contracts/ts/src/index.ts";
import { cmpCodePoints } from "../src/control/files/tree.ts";
import { FilesError } from "../../contracts/ts/src/files-service.ts";
import { DataRecords } from "../src/control/data/records.ts";
import { DATA_SQL, migrateData } from "../src/control/data/tables.ts";
import { sha256HexSync } from "../src/lib/sha256.ts";
import { DEVICES, gone, id, inWorld, manifest, move, nameOf, put, SPACE, spendRows, type Name, type World } from "./helpers/data.ts";

vi.setConfig({ testTimeout: 180_000 });

const say = (r: DataRecords, by: Name, ...changes: unknown[]): DataAnswer[] => r.say(DEVICES[by], { type: "data.say", id: "m1", changes });
const one = (r: DataRecords, by: Name, change: unknown): DataAnswer => say(r, by, change)[0]!;
const code = (a: DataAnswer) => a.older ? "older" : (a.error?.code ?? (a.held !== undefined ? "held" : a.rejected ? "rejected" : "ok"));
const holders = (r: DataRecords, path: string) => Object.fromEntries(Object.entries(r.holders(SPACE, path)).map(([d, v]) => [nameOf(d), v]));
const place = (path: string) => ({ spaceId: SPACE, path });
/** A transfer that began just now ended with the current version, or with that one. */
const placed = (r: DataRecords, by: Name, path: string, was: { version: number; manifestId: string } = r.get(SPACE, path)!.set) => r.placed(DEVICES[by], place(path), was.version, was.manifestId, Infinity);

/** A copy with the bytes of `word`, or of its own name. */
type Copy = { path: string; version: number; word?: string };
const listOf = (copies: Copy[]) => {
  const sorted = copies.map(({ path, version, word = path }): DataHeldVersion => ({ path, version, manifestId: manifest(word) })).sort((a, b) => cmpCodePoints(a.path, b.path));
  return { sorted, head: { spaceId: SPACE, count: sorted.length, digest: sha256HexSync(dataHoldText(sorted)) } };
};
/** A device says what it holds, in pages when the hub wants them. The paths that the hub does not know, or null: all was well. */
function hold(r: DataRecords, by: Name, copies: Copy[], size: number = DEFAULTS.dataSayMax, between: (page: number) => void = () => {}): string[] | null {
  const { sorted, head } = listOf(copies);
  if (!r.hold(DEVICES[by], head).result.more) return null;
  const unknown: string[] = [];
  for (let i = 0; ; i += size) {
    between(i / size);
    const last = i + size >= sorted.length;
    const page = { ...head, held: sorted.slice(i, i + size), ...(i > 0 && { after: sorted[i - 1]!.path }), ...(last && { last: true }) };
    const { result } = r.hold(DEVICES[by], page);
    expect(result.more).toBe(!last);
    unknown.push(...(result.unknown ?? []));
    if (last) return unknown;
  }
}

describe("the stories of the contract", () => {
  const all = [stories, held, index].flatMap((f) => (f as unknown as DataStories).stories);

  function change(s: Extract<StoryStep, { op: string }>): DataChange {
    const { op, path, base, kind = "file" } = s;
    if (op === "delete" || op === "drop") return gone(op, path, base, { kind });
    const over = {
      ...{ kind, files: s.files ?? 1 },
      ...(s.conflictOf !== undefined && { conflictOf: { path: s.conflictOf, deviceName: s.by, at: 1 } }),
      ...(s.entry !== undefined && { entry: { version: s.entry, ...(s.same && { same: true }) } }),
    };
    return op === "move" ? move(s.from!, path, base, s.manifest!, over) : put(path, base, s.manifest!, over);
  }
  const recordOf = (r: DataRecords, { set }: { set: DataSet }) => ({
    ...{ version: set.version, origin: nameOf(set.origin), home: nameOf(set.home), goneIn: set.goneIn, held: holders(r, set.path) },
    ...(set.conflictOf && { conflictOf: set.conflictOf.path }),
    ...(set.entry !== undefined && { entry: set.entry }),
    ...(set.deletedAt !== undefined ? { deleted: true } : { manifest: set.manifestId, ...(set.files !== 1 && { files: set.files }) }),
  });

  it("has all of them", () => {
    expect(all.length).toBeGreaterThanOrEqual(51);
  });

  it.each(all.map((s) => [s.name, s] as const))("%s", (_name, story) =>
    inWorld((w) => {
      w.ordinary = story.ordinaryFiles ?? 0;
      let r = new DataRecords(w);
      const want: Record<string, StoryRecord> = {};
      let marked: string[] = [];
      for (const [i, step] of story.steps.entries()) {
        w.t += 1000;
        if (i % 2 === 1) r = new DataRecords(w); // a hub that starts anew knows the same
        if ("owner" in step) {
          const guard = r.guards()[0];
          if (guard !== undefined) expect(step.owner === "confirms" ? r.confirmHeld(guard.confirmationId).state : r.rejectHeld(guard.confirmationId).state).toBe(step.owner === "confirms" ? "confirmed" : "rejected");
        } else if ("placed" in step) placed(r, step.by, step.placed);
        else if (!("op" in step)) {
          // A commit to the index, from a device that knows no big files or from one that does.
          const [by, path] = "back" in step ? [DEVICES[step.by], step.back] : [DEVICES.box, step.index];
          w.device("box").capable = "back" in step;
          const set = r.get(SPACE, path)?.set;
          const fromData = "back" in step && set?.deletedAt === undefined ? set?.version : undefined;
          expect(r.refused(by, SPACE, [{ path, ...(fromData && { fromData }) }])).toEqual([]);
          r.committed(by, SPACE, [{ path, entry: step.entry, ...(fromData && { fromData }) }]);
          w.entries.set(path, step.entry);
          if (step.is !== undefined) w.others.set(path, step.is);
        } else {
          const a = one(r, step.by, change(step));
          expect({ path: a.set?.path, version: a.set?.version, says: code(a) }).toEqual({ path: step.answer.path, version: step.answer.version, says: step.answer.says ?? "ok" });
        }
        Object.assign(want, step.records);
        marked = step.marked ?? marked;
        expect([...r.marked(SPACE, [...w.entries.keys()].filter((p) => !w.others.has(p)))]).toEqual(marked);
        expect(Object.fromEntries([...r.all(SPACE)].map((rec) => [rec.set.path, recordOf(r, rec)]))).toEqual(
          Object.fromEntries(Object.entries(want).map(([p, x]) => [p, { ...x, ...(x.manifest !== undefined && { manifest: manifest(x.manifest) }) }])),
        );
      }
    }),
  );
});

describe("what a device may say", () => {
  const cases: [string, string, unknown][] = [
    ["an id that is a path", "invalid_request", put("a", 0, "m", { manifestId: "../../etc/passwd" })],
    ["an id in capitals", "invalid_request", put("a", 0, "m", { manifestId: manifest("m").toUpperCase() })],
    ["another kind", "invalid_request", put("a", 0, "m", { kind: "folder" })],
    ["a size below zero", "invalid_request", put("a", 0, "m", { size: -1 })],
    ["no file", "invalid_request", put("a", 0, "m", { kind: "pack", files: 0 })],
    ["one file that is three", "invalid_request", put("a", 0, "m", { files: 3 })],
    ["no base", "invalid_request", put("a", 0, "m", { base: undefined })],
    ["a file from the future", "invalid_request", put("a", 0, "m", { ageMs: -1 })],
    ["an age that is no number", "invalid_request", put("a", 0, "m", { ageMs: "a week" })],
    ["another op", "invalid_request", { ...put("a", 0, "m"), op: "copy" }],
    ["no change at all", "invalid_request", null],
    ["a move without its old path", "invalid_request", { ...put("a", 0, "m"), op: "move" }],
    ["no path", "invalid_path", put("", 0, "m")],
    ["a path out of the workspace", "invalid_path", put("../data", 0, "m")],
    ["a path from the root", "invalid_path", put("/data", 0, "m")],
    ["half a character", "invalid_path", put("a\ud800", 0, "m")],
    ["a path that is too long", "invalid_path", put(`${"a/".repeat(600)}b`, 0, "m")],
    ["a folder that never syncs", "never_synced_path", put("a/.ssh", 0, "m", { kind: "pack", files: 2 })],
    ["a secret under another spelling", "never_synced_path", put("data/.EN\u200cV", 0, "m")],
    ["the agent's folder", "protected_path", put("a/.claude/skills", 0, "m", { kind: "pack", files: 2 })],
    ["another agent's file", "protected_path", put("a/OpenCode.json", 0, "m")],
    ["what git reads", "protected_path", put("app/.git/objects/info/alternates", 0, "m")],
    ["a rule file", "protected_path", put("app/.gitignore", 0, "m")],
    ["another workspace", "not_found", put("a", 0, "m", { spaceId: id("spc_", 2) })],
  ];
  it.each(cases)("%s: %s", (_name, want, change) =>
    inWorld((w) => {
      const r = new DataRecords(w);
      // One that is refused stops no other, and its error names no path.
      const [bad, good] = say(r, "mac", change, put("good", 0, "m"));
      expect(code(bad!)).toBe(want);
      expect(JSON.stringify(bad)).not.toMatch(/data\/|skills|\.git|OpenCode|\.ssh|EN/);
      expect(good!.set?.version).toBe(1);
      expect([...r.all(SPACE)]).toHaveLength(1);
    }),
  );

  it("takes the names that git and Git LFS give, and a name that is not NFC", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      const pack = `app/.git/objects/pack/pack-${"4d7a".repeat(10)}.pack`;
      const lfs = `app/.git/lfs/objects/4d/7a/${"4d7a".repeat(16)}`;
      const said = say(r, "mac", put(pack, 0, "a"), put(lfs, 0, "b"), put("app/.git/lfs/objects", 0, "c", { kind: "pack", files: 9 }), put("data/e\u0301.bin", 0, "d"));
      expect(said.map(code)).toEqual(["ok", "ok", "ok", "ok"]);
      expect(r.get(SPACE, "data/e\u0301.bin")!.set.version).toBe(1);
    }));

  it("a version is as old as the device says, but never older than the one before it", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      const at = (ago: number) => w.t - ago;
      const changed = (path: string, base: number, word: string, over: Record<string, unknown> = {}) => one(r, "gpu", put(path, base, word, over)).set?.changedAt;
      expect(changed("a", 0, "m1")).toBe(at(0));
      expect(changed("b", 0, "m1", { ageMs: 5000 })).toBe(at(5000));
      expect(changed("c", 0, "m1", { ageMs: Number.MAX_SAFE_INTEGER })).toBe(0);
      w.t += 1000;
      expect(changed("a", 1, "m2", { ageMs: 5000 })).toBe(at(1000));
      expect(changed("b", 1, "m2", { ageMs: 2000 })).toBe(at(2000));
      // What was deleted is no version before it: a file from an older time can come to its place.
      one(r, "mac", put("d", 0, "m1"));
      one(r, "mac", gone("delete", "d", 1));
      expect(changed("d", 0, "m2", { ageMs: 5000 })).toBe(at(5000));
      expect(r.get(SPACE, "d")!.set.version).toBe(3);
    }));

  it("refuses a message that is no list of 1 to 100 changes", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      const many = Array.from({ length: DEFAULTS.dataSayMax + 1 }, (_, i) => put(`f${i}`, 0, "m"));
      for (const changes of [[], many, "a", undefined]) expect(() => r.say(DEVICES.mac, { changes })).toThrowError(expect.objectContaining({ code: "invalid_request" }));
    }));

  it("two devices say the same path in the same moment: the second one hears of the first", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      expect(code(one(r, "mac", put("a", 0, "m1")))).toBe("ok");
      const second = one(r, "gpu", put("a", 0, "m2"));
      expect([code(second), second.set!.home, second.set!.manifestId]).toEqual(["conflict", DEVICES.mac, manifest("m1")]);
      expect(holders(r, "a")).toEqual({ mac: 1 });
    }));

  it("a base from before a delete makes a new data set", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      say(r, "mac", put("a", 0, "m1"), gone("delete", "a", 1));
      expect(one(r, "gpu", put("a", 1, "m2")).set).toMatchObject({ version: 3, origin: DEVICES.gpu, goneIn: 3 });
      expect(one(r, "mac", put("a", 1, "m3")).error?.code).toBe("conflict");
    }));
});

describe("a move that a device has not followed", () => {
  const start = (w: World) => {
    const r = new DataRecords(w);
    one(r, "mac", put("a", 0, "m1"));
    placed(r, "gpu", "a");
    one(r, "mac", move("a", "b", 1, "m1"));
    return r;
  };
  const news = (r: DataRecords, path: string) => {
    const n = r.newsFor(DEVICES.gpu, r.get(SPACE, path)!);
    return n && { path: n.set.path, from: n.from, deleted: n.set.deletedAt !== undefined };
  };

  it("is told where its copy is, also after a second move", () =>
    inWorld((w) => {
      const r = start(w);
      expect(news(r, "b")).toEqual({ path: "b", from: "a", deleted: false });
      expect(news(r, "a")).toBeNull();
      one(r, "mac", move("b", "c", 2, "m1"));
      expect(news(r, "c")).toEqual({ path: "c", from: "a", deleted: false });
      expect(hold(r, "gpu", [{ path: "a", version: 1, word: "m1" }])).toBeNull();
      one(r, "gpu", put("c", 3, "m1"));
      expect(news(r, "c")).toBeNull();
      expect(hold(r, "gpu", [{ path: "c", version: 3, word: "m1" }])).toBeNull();
    }));

  it("is told to let go of its copy when the bytes changed or went meanwhile", () =>
    inWorld((w) => {
      const r = start(w);
      one(r, "mac", put("b", 2, "m2"));
      expect(news(r, "b")).toEqual({ path: "a", from: undefined, deleted: true });
      one(r, "gpu", gone("drop", "a", 2));
      expect(holders(r, "b")).toEqual({ mac: 3 });
      expect(hold(r, "gpu", [])).toBeNull();
    }));

  it("a server that has an older copy at the new path: the hub knows both", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      for (const path of ["a", "b"]) {
        one(r, "mac", put(path, 0, path));
        placed(r, "gpu", path);
      }
      one(r, "mac", gone("delete", "b", 1));
      one(r, "mac", move("a", "b", 1, "a"));
      expect(news(r, "b")).toEqual({ path: "b", from: "a", deleted: false });
      expect(hold(r, "gpu", [{ path: "a", version: 1 }, { path: "b", version: 1 }])).toEqual([]);
      // Both of its copies are known, so none is taken for the other: the one of the old path goes, and the version comes.
      expect([holders(r, "a"), holders(r, "b")]).toEqual([{ gpu: 1 }, { mac: 3, gpu: 1 }]);
      expect([news(r, "a"), news(r, "b")]).toEqual([{ path: "a", from: undefined, deleted: true }, null]);
      one(r, "gpu", gone("drop", "a", 1));
      placed(r, "gpu", "b");
      expect([holders(r, "a"), holders(r, "b")]).toEqual([{}, { mac: 3, gpu: 3 }]);
    }));

  it("a server that deleted its copy does not get that version again by itself, a new one it does", () =>
    inWorld((w) => {
      const r = start(w);
      one(r, "gpu", gone("delete", "a", 1));
      expect(r.get(SPACE, "b")!.held[DEVICES.gpu]).toMatchObject({ v: 2, gone: true });
      one(r, "mac", move("b", "c", 2, "m1"));
      expect(r.get(SPACE, "c")!.held[DEVICES.gpu]).toMatchObject({ v: 3, gone: true });
      one(r, "mac", put("c", 3, "m2"));
      expect(r.get(SPACE, "c")!.held[DEVICES.gpu]).toBeUndefined();
    }));
});

describe("where the table is not enough", () => {
  /** The device goes for good. */
  const leaves = (w: World, r: DataRecords, by: Name) => {
    w.list.splice(w.list.findIndex((d) => d.deviceId === DEVICES[by]), 1);
    r.forgetDevice(DEVICES[by]);
  };
  const now = (r: DataRecords, path: string) => {
    const { set } = r.get(SPACE, path)!;
    return { version: set.version, word: ["m1", "m2", "m3"].find((m) => manifest(m) === set.manifestId), deleted: set.deletedAt !== undefined, held: holders(r, path) };
  };

  it("nobody has a version any more: the next file at its path is the next version, whatever its base", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      one(r, "gpu", put("runs/last.pt", 0, "m1"));
      expect(code(one(r, "box", put("runs/last.pt", 0, "m2")))).toBe("conflict");
      leaves(w, r, "gpu");
      expect(code(one(r, "box", put("runs/last.pt", 0, "m2")))).toBe("ok");
      expect(now(r, "runs/last.pt")).toEqual({ version: 2, word: "m2", deleted: false, held: { box: 2 } });
    }));

  it("the same for a device that has the workspace no more", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      one(r, "gpu", put("a", 0, "m1"));
      w.device("gpu").spaces = [];
      expect(holders(r, "a")).toEqual({});
      expect(code(one(r, "mac", put("a", 0, "m2")))).toBe("ok");
    }));

  it("the newest copy that there is counts, and goes to no server that deleted the lost one", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      one(r, "mac", put("a", 0, "m1"));
      placed(r, "air", "a");
      placed(r, "gpu", "a");
      one(r, "gpu", put("a", 1, "m2"));
      expect(hold(r, "mac", [{ path: "a", version: 1, word: "m1" }])).toBeNull(); // gpu has a newer one
      one(r, "gpu", gone("delete", "a", 2));
      w.t += 1000;
      for (const by of ["mac", "air"] as const) expect(hold(r, by, [{ path: "a", version: 1, word: "m1" }])).toEqual(["a"]);
      for (const by of ["mac", "air"] as const) expect(one(r, by, put("a", 1, "m1")).set?.version).toBe(3);
      expect(now(r, "a")).toEqual({ version: 3, word: "m1", deleted: false, held: { mac: 3, air: 3 } });
      expect(r.get(SPACE, "a")!.held[DEVICES.gpu]).toMatchObject({ v: 3, gone: true });
      expect(hold(r, "mac", [{ path: "a", version: 3, word: "m1" }])).toBeNull();
    }));

  it("a device has an older version than the hub thought: that one counts, and is the next one when nobody has a newer one", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      const says = () => {
        w.t += 1000;
        return hold(r, "mac", [{ path: "a", version: 1, word: "m1" }]);
      };
      one(r, "mac", put("a", 0, "m1"));
      one(r, "mac", put("a", 1, "m2"));
      placed(r, "gpu", "a");
      expect(says()).toEqual([]);
      expect(holders(r, "a")).toEqual({ mac: 1, gpu: 2 });
      leaves(w, r, "gpu");
      expect(says()).toEqual(["a"]);
      expect(one(r, "mac", put("a", 1, "m1")).set?.version).toBe(3);
      expect(now(r, "a")).toEqual({ version: 3, word: "m1", deleted: false, held: { mac: 3 } });
    }));

  it.each(["a list", "a late word"])("a delete that counted because nobody was known to have a copy takes no copy that turns up: %s", (how) =>
    inWorld((w) => {
      const r = new DataRecords(w);
      const { set } = one(r, "gpu", put("a", 0, "m1"));
      one(r, "gpu", gone("delete", "a", 1));
      expect(now(r, "a")).toMatchObject({ version: 2, deleted: true });
      if (how === "a late word") placed(r, "mac", "a", set);
      else {
        expect(hold(r, "mac", [{ path: "a", version: 1, word: "m1" }])).toEqual(["a"]);
        expect(r.newsFor(DEVICES.mac, r.get(SPACE, "a")!)).toBeNull();
        expect(one(r, "mac", put("a", 1, "m1")).set?.version).toBe(3);
      }
      expect(now(r, "a")).toEqual({ version: 3, word: "m1", deleted: false, held: { mac: 3 } });
      expect(r.get(SPACE, "a")!.held[DEVICES.gpu]).toMatchObject({ v: 3, gone: true });
      expect(hold(r, "gpu", [])).toBeNull();
    }),
  );

  it("a laptop's delete is for everyone, also for a copy that turns up", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      const { set } = one(r, "mac", put("a", 0, "m1"));
      one(r, "mac", gone("delete", "a", 1));
      placed(r, "gpu", "a", set);
      expect(hold(r, "air", [{ path: "a", version: 1, word: "m1" }])).toEqual([]);
      for (const by of ["gpu", "air"] as const) expect(r.newsFor(DEVICES[by], r.get(SPACE, "a")!)?.set.deletedAt).toBeDefined();
    }));

  it("a word about a transfer that comes after a delete of the same device brings nothing back", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      one(r, "mac", put("a", 0, "m1"));
      const { set } = r.get(SPACE, "a")!;
      const began = w.t;
      w.t += 1000;
      one(r, "gpu", gone("delete", "a", 1));
      r.placed(DEVICES.gpu, place("a"), 1, set.manifestId, began);
      expect(holders(r, "a")).toEqual({ mac: 1 });
      r.placed(DEVICES.gpu, place("a"), 1, set.manifestId, w.t + 1); // asked for again since
      expect(holders(r, "a")).toEqual({ mac: 1, gpu: 1 });
    }));

  it("a file that was changed and changed back: a copy from before is the current version", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      one(r, "mac", put("a", 0, "m1"));
      placed(r, "air", "a");
      one(r, "mac", put("a", 1, "m2"));
      one(r, "mac", put("a", 2, "m1"));
      expect(one(r, "air", gone("delete", "a", 1)).set).toMatchObject({ version: 4, deletedAt: w.t });
      expect(r.newsFor(DEVICES.mac, r.get(SPACE, "a")!)).not.toBeNull();
    }));

  it("a put that met a conflict wants what it met, and saying it again costs no row", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      one(r, "gpu", put("a", 0, "m1"));
      expect(code(one(r, "mac", put("a", 0, "m2")))).toBe("conflict");
      expect(r.get(SPACE, "a")!.held[DEVICES.mac]).toMatchObject({ v: 0 });
      expect(holders(r, "a")).toEqual({ gpu: 1 });
      expect(hold(r, "mac", [])).toBeNull();
      w.db.takeRowsWritten();
      expect(code(one(r, "mac", put("a", 0, "m2")))).toBe("conflict");
      expect(w.db.takeRowsWritten()).toBe(0);
      placed(r, "mac", "a");
      expect(holders(r, "a")).toEqual({ gpu: 1, mac: 1 });
    }));

  it("a conflict copy that gets a name of its own is a file like any other", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      one(r, "mac", put("m (MacBook).pt", 0, "m1", { conflictOf: { path: "m.pt", deviceName: "MacBook", at: 1 } }));
      expect(r.get(SPACE, "m (MacBook).pt")!.set.conflictOf).toBeDefined();
      expect(one(r, "mac", move("m (MacBook).pt", "best.pt", 1, "m1")).set).not.toHaveProperty("conflictOf");
    }));

  describe("the hub's storage went back", () => {
    it("to a version before the one that a device has: that one is the newest", () =>
      inWorld((w) => {
        const r = new DataRecords(w);
        one(r, "mac", put("a", 0, "m1"));
        expect(hold(r, "gpu", [{ path: "a", version: 7, word: "m2" }])).toEqual(["a"]);
        expect(one(r, "gpu", put("a", 7, "m2")).set?.version).toBe(7); // the number that it had
        expect(now(r, "a")).toEqual({ version: 7, word: "m2", deleted: false, held: { mac: 1, gpu: 7 } });
        // The same bytes under a number from before, and a change that nobody heard.
        w.t += 1000;
        expect(hold(r, "mac", [{ path: "a", version: 9, word: "m2" }])).toEqual(["a"]);
        expect(one(r, "mac", put("a", 9, "m3")).set?.version).toBe(10);
        expect(now(r, "a")).toEqual({ version: 10, word: "m3", deleted: false, held: { gpu: 7, mac: 10 } });
      }));

    it("the older of two copies comes back first: the newer one counts", () =>
      inWorld((w) => {
        const r = new DataRecords(w);
        const says = (by: Name, version: number, word: string) => {
          expect(hold(r, by, [{ path: "a", version, word }])).toEqual(["a"]);
          return one(r, by, put("a", version, word)).set?.version;
        };
        expect([says("mac", 1, "m1"), says("gpu", 2, "m2")]).toEqual([1, 2]);
        expect(now(r, "a")).toEqual({ version: 2, word: "m2", deleted: false, held: { mac: 1, gpu: 2 } });
        expect(hold(r, "air", [{ path: "a", version: 1, word: "m1" }])).toEqual([]);
      }));

    it("and a number was given twice: the hub's version gets the next one, and the device takes it", () =>
      inWorld((w) => {
        const r = new DataRecords(w);
        one(r, "gpu", put("a", 0, "m2"));
        expect(hold(r, "mac", [{ path: "a", version: 1, word: "m1" }])).toEqual(["a"]);
        const answer = one(r, "mac", put("a", 1, "m1"));
        expect([code(answer), answer.set?.version]).toEqual(["conflict", 2]);
        expect(now(r, "a")).toEqual({ version: 2, word: "m2", deleted: false, held: { gpu: 1 } });
        // Its maker has the same bytes under the first number, and what it does to them is no conflict.
        expect(hold(r, "gpu", [{ path: "a", version: 1, word: "m2" }])).toBeNull();
        expect(one(r, "gpu", put("a", 1, "m3")).set?.version).toBe(3);
      }));

    it("takes no number that would end the counting", () =>
      inWorld((w) => {
        const r = new DataRecords(w);
        one(r, "mac", put("a", 0, "m1"));
        expect(code(one(r, "gpu", put("a", DEFAULTS.dataVersionMax + 1, "m2")))).toBe("invalid_request");
        expect(one(r, "gpu", put("a", DEFAULTS.dataVersionMax, "m2")).set?.version).toBe(DEFAULTS.dataVersionMax + 1);
        expect(one(r, "gpu", put("a", DEFAULTS.dataVersionMax + 1, "m3")).set?.version).toBe(DEFAULTS.dataVersionMax + 2);
      }));
  });
});

describe("where the index has a file of that path", () => {
  const entry = (version: number, same = false) => ({ entry: { version, ...(same && { same: true }) } });

  it("a new file on top of a deleted one is the next version, though its device never had the marked entry", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      w.entries.set("n/last.pt", 3);
      say(r, "mac", put("n/last.pt", 0, "m1", entry(3, true)), gone("delete", "n/last.pt", 1));
      expect(one(r, "gpu", put("n/last.pt", 0, "new"))).toMatchObject({ set: { version: 3, home: DEVICES.gpu } });
      expect([...r.marked(SPACE, ["n/last.pt"])]).toEqual(["n/last.pt"]);
      // An ordinary entry comes first, as before.
      w.entries.set("n/other.pt", 4);
      expect(code(one(r, "gpu", put("n/other.pt", 0, "new")))).toBe("invalid_state");
    }));

  it("two edits of one entry at the same time are a conflict, and a file that only grew is none", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      for (const path of ["edited", "same"]) w.entries.set(path, 3);
      say(r, "mac", put("edited", 0, "a", entry(3)), put("same", 0, "a", entry(3, true)));
      expect(say(r, "gpu", put("edited", 0, "b", entry(3)), put("same", 0, "b", entry(3))).map((a) => [code(a), a.set?.version])).toEqual([["conflict", 1], ["ok", 2]]);
    }));

  it("an entry that an older program wrote since then is on top of a file that only grew, and of one that was edited", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      for (const path of ["edited", "same", "as it was"]) w.entries.set(path, 3);
      say(r, "mac", put("edited", 0, "a", entry(3)), put("same", 0, "a", entry(3, true)), put("as it was", 0, "a", entry(3)));
      for (const path of ["edited", "same"]) w.entries.set(path, 7);
      expect(say(r, "gpu", put("edited", 0, "b", entry(7, true)), put("same", 0, "b", entry(7, true)), put("as it was", 0, "b", entry(3))).map((a) => [code(a), a.set?.version])).toEqual([["ok", 2], ["ok", 2], ["conflict", 1]]);
      // Once there is a second version, it is another file.
      expect(code(one(r, "air", put("edited", 0, "c", entry(7))))).toBe("conflict");
    }));

  it("a file that was deleted as an ordinary one: an edit from before it is a new file, an unchanged copy is not", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      say(r, "mac", put("x", 0, "m1"));
      r.committed(DEVICES.mac, SPACE, [{ path: "x", entry: 5, fromData: 1 }]);
      w.entries.set("x", 5);
      expect(code(one(r, "gpu", put("x", 0, "edit", entry(4))))).toBe("conflict");
      w.entries.delete("x");
      expect(code(one(r, "gpu", put("x", 0, "m1", entry(4, true))))).toBe("conflict");
      expect(one(r, "gpu", put("x", 0, "edit", entry(4)))).toMatchObject({ set: { version: 3 } });
    }));
});

describe("where the index has a link or a folder", () => {
  it.each(["file", "dir", "symlink"] as const)("a %s that took the place of a big file is no delete of it", (kind) =>
    inWorld((w) => {
      const r = new DataRecords(w);
      one(r, "mac", put("a", 0, "m1"));
      r.committed(DEVICES.mac, SPACE, [{ path: "a", entry: 5, fromData: 1 }]);
      const late = () => r.refused(DEVICES.gpu, SPACE, [{ path: "a", fromData: 1 }]);
      w.entries.set("a", 5);
      if (kind !== "file") w.others.set("a", kind);
      expect(late()).toEqual([]);
      w.entries.delete("a");
      expect(late()).toEqual(["a"]);
    }));

  it("it is never the entry of a big file: the page may delete it, nobody hears of it as of one, and a new big file waits", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      say(r, "mac", put("w/file", 0, "m1"), put("w/link", 0, "m1"), put("w/gone", 0, "m1"), gone("delete", "w/gone", 1));
      // A computer that knows no big files put them there.
      for (const [i, path] of ["w/file", "w/link", "w/gone"].entries()) w.entries.set(path, i + 5);
      for (const path of ["w/link", "w/gone"]) w.others.set(path, "symlink");
      expect(r.refused(null, SPACE, [], [{ op: "delete", path: "w" }])).toEqual(["w/file"]);
      expect(r.newsFor(DEVICES.gpu, r.get(SPACE, "w/gone")!)).toBeNull();
      expect(code(one(r, "gpu", put("w/gone", 0, "x")))).toBe("invalid_state");
    }));
});

describe("who hears of a delete", () => {
  it("who waits for the version that is gone, and who can still have the small file of its entry", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      const told = (path: string) => (["mac", "air", "gpu", "box"] as const).filter((n) => r.newsFor(DEVICES[n], r.get(SPACE, path)!)?.set.deletedAt !== undefined);
      say(r, "mac", put("a", 0, "m1"), put("b", 0, "m1"));
      expect(say(r, "gpu", put("a", 0, "own"), put("b", 0, "own")).map(code)).toEqual(["conflict", "conflict"]);
      say(r, "mac", gone("delete", "a", 1), move("b", "c", 1, "m1"));
      expect([told("a"), told("b")]).toEqual([["gpu"], ["gpu"]]);
      say(r, "gpu", gone("drop", "a", 0), gone("drop", "b", 0));
      expect([told("a"), told("b")]).toEqual([[], []]);
      w.entries.set("grew", 4);
      say(r, "mac", put("grew", 0, "m1", { entry: { version: 4, same: true } }), gone("delete", "grew", 1));
      expect(told("grew")).toEqual(["air", "gpu", "box"]);
      w.t += 31 * 86_400_000;
      expect(told("grew")).toEqual([]);
    }));
});

describe("the first time that a computer and a server meet in an input folder", () => {
  it("the computer's file has the name, and the server's is an older one", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      const at = "data/train.bin";
      say(r, "gpu", put(at, 0, "made up"));
      expect(one(r, "mac", put(at, 0, "real"))).toMatchObject({ set: { version: 2, manifestId: manifest("real"), origin: DEVICES.mac, home: DEVICES.mac, goneIn: 2 } });
      expect(holders(r, at)).toEqual({ gpu: 1, mac: 2 });
      // The second computer meets a file of the first one: both keep theirs, as ever.
      expect(code(one(r, "air", put(at, 0, "third")))).toBe("conflict");
    }));

  it("not for a result, and not when a computer had it", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      say(r, "gpu", put("runs/m.pt", 0, "a"), put("data/b", 0, "b"));
      placed(r, "air", "data/b");
      expect(say(r, "mac", put("runs/m.pt", 0, "x"), put("data/b", 0, "x")).map(code)).toEqual(["conflict", "conflict"]);
    }));
});

describe("what a device holds", () => {
  it("mends a list in both directions, page by page", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      const paths = Array.from({ length: 25 }, (_, i) => `f${String(i).padStart(2, "0")}`);
      say(r, "gpu", ...paths.map((p) => put(p, 0, p)));
      say(r, "mac", ...paths.slice(0, 20).map((p) => put(p, 0, p)));
      w.t += 1000;
      // f03 and the last five are gone at the Mac, f21 and f22 came, and nobody told the hub. z is new to it.
      const copies = [...paths.slice(0, 15).filter((p) => p !== "f03"), "f21", "f22", "z"].map((path) => ({ path, version: 1 }));
      expect(hold(r, "mac", copies, 4)).toEqual(["z"]);
      expect([...r.all(SPACE)].filter((x) => x.held[DEVICES.mac]).map((x) => x.set.path)).toEqual(copies.slice(0, -1).map((c) => c.path));
      expect(code(one(r, "mac", put("z", 0, "z")))).toBe("ok");
      w.db.takeRowsWritten();
      expect(hold(r, "mac", copies, 4)).toBeNull();
      expect(w.db.takeRowsWritten()).toBe(0);
    }));

  it("writes a row for a page that changes something, and none for the others", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      const paths = Array.from({ length: 100 }, (_, i) => `f${String(i).padStart(3, "0")}`);
      say(r, "mac", ...paths.map((p) => put(p, 0, p)));
      w.t += 1000;
      w.db.takeRowsWritten();
      hold(r, "mac", paths.slice(1).map((path) => ({ path, version: 1 })), 10);
      expect(w.db.takeRowsWritten()).toBe(1);
    }));

  it("a change between two pages is newer than the list", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      say(r, "mac", put("a", 0, "a"), put("b", 0, "b"), put("c", 0, "c"));
      w.t += 1000;
      const copies = ["a", "c"].map((path) => ({ path, version: 1 }));
      hold(r, "mac", copies, 1, (page) => {
        w.t += 1000;
        if (page === 1) say(r, "mac", put("c", 1, "c2"), put("d", 0, "d"));
      });
      expect(["a", "b", "c", "d"].map((p) => holders(r, p).mac)).toEqual([1, undefined, 2, 1]);
    }));

  it("orders names as their bytes are", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      const paths = ["\u{1f600}", "\uffee", "z", "Z", "é"];
      say(r, "mac", ...paths.map((p) => put(p, 0, p)));
      expect(hold(r, "mac", paths.map((path) => ({ path, version: 1 })))).toBeNull();
      const { sorted } = listOf(paths.map((path) => ({ path, version: 1 })));
      const bytes = (path: string) => [...new TextEncoder().encode(path)].map((b) => b.toString(16).padStart(2, "0")).join("");
      expect(sorted.map((s) => bytes(s.path))).toEqual(paths.map(bytes).sort());
    }));

  it("refuses a page out of order, without an end, or of another workspace", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      const head = listOf([]).head;
      const [a, b] = listOf(["a", "b"].map((path) => ({ path, version: 1 }))).sorted;
      for (const page of [{ held: [b, a] }, { held: [a], after: "a" }, { held: [] }, { last: true }, { after: "a" }, { held: [{ ...a, version: 0 }] }, { held: [{ ...a, manifestId: undefined }] }]) {
        expect(() => r.hold(DEVICES.mac, { ...head, ...page })).toThrowError(expect.objectContaining({ code: "invalid_request" }));
      }
      expect(() => r.hold(DEVICES.mac, { ...head, spaceId: id("spc_", 2) })).toThrowError(expect.objectContaining({ code: "not_found" }));
    }));
});

describe("many deletes at once", () => {
  const start = (w: World, files = 40) => {
    const r = new DataRecords(w);
    for (const p of ["a", "b", "c"]) {
      one(r, "mac", put(p, 0, p, { kind: "pack", files }));
      placed(r, "gpu", p);
    }
    return r;
  };

  it("counts what one laptop took within ten minutes, also when the hub starts anew", () =>
    inWorld((w) => {
      const r = start(w);
      expect(code(one(r, "mac", gone("delete", "a", 1, { kind: "pack" })))).toBe("ok");
      w.t += 60_000;
      const again = new DataRecords(w);
      const a = one(again, "mac", gone("delete", "b", 1, { kind: "pack" }));
      expect(code(a)).toBe("held");
      expect(again.guards()).toEqual([expect.objectContaining({ confirmationId: a.held, namespace: SPACE, principal: { kind: "device", id: DEVICES.mac, name: "mac" }, deleteCount: 80, trackedCount: 80, threshold: 50, samplePaths: ["b"], state: "pending" })]);
      w.t += DEFAULTS.massDeleteWindowMs;
      expect(code(one(again, "mac", gone("delete", "c", 1, { kind: "pack" })))).toBe("ok");
    }));

  it("a delete that waits is no missing copy, and is refused after seven days", () =>
    inWorld((w) => {
      const r = start(w, 100);
      const waits = one(r, "mac", gone("delete", "a", 1, { kind: "pack" }));
      expect(code(waits)).toBe("held");
      expect(hold(r, "mac", [{ path: "b", version: 1 }, { path: "c", version: 1 }])).toBeNull();
      expect(holders(r, "a")).toEqual({ mac: 1, gpu: 1 });
      w.t += DEFAULTS.guardConfirmationTtlDays * 86_400_000;
      expect(r.guards()).toEqual([]);
      expect(() => r.confirmHeld(waits.held!)).toThrowError(expect.objectContaining({ code: "not_found" }));
      expect(code(one(r, "mac", gone("delete", "a", 1, { kind: "pack" })))).toBe("rejected");
    }));

  it("ordinary files that went in the same ten minutes count, and what waits of them takes these along", () =>
    inWorld((w) => {
      const r = start(w);
      w.deletes = { count: 30, held: null };
      const { held } = one(r, "mac", gone("delete", "a", 1, { kind: "pack" }));
      expect(r.guards()).toEqual([expect.objectContaining({ confirmationId: held, deleteCount: 70 })]);
      // More of them joins the same question, however few they are. Another device has one of its own.
      expect(one(r, "mac", gone("delete", "b", 1, { kind: "pack" })).held).toBe(held);
      expect(r.waiting(SPACE, DEVICES.mac, w.t - 1)).toBe(held);
      expect(r.waiting(SPACE, DEVICES.air, w.t - 1)).toBeNull();
      expect(r.guards()).toEqual([expect.objectContaining({ confirmationId: held, deleteCount: 110, samplePaths: ["a", "b"] })]);
      const ordinary = { ...r.guards()[0]!, deleteCount: 200, samplePaths: ["x"] };
      expect(r.guards([ordinary])).toEqual([expect.objectContaining({ confirmationId: held, deleteCount: 280, samplePaths: ["a", "b", "x"] })]);
      expect(r.confirmHeld(held!)).toMatchObject({ state: "confirmed", deleteCount: 110 });
      expect([..."ab"].map((p) => r.get(SPACE, p)!.set.deletedAt)).toEqual([w.t, w.t]);

      w.deletes = { count: 0, held: "cnf_ordinary" };
      expect(one(r, "mac", gone("delete", "c", 1, { kind: "pack" })).held).toBe("cnf_ordinary");
      expect(r.rejectHeld("cnf_ordinary").state).toBe("rejected");
      expect(r.guards()).toEqual([]);
      expect(one(r, "mac", gone("delete", "c", 1, { kind: "pack" })).rejected).toBe(true);
    }));

  it("the owner's own numbers count", () =>
    inWorld((w) => {
      start(w, 100);
      const r = new DataRecords(w, () => ({ massDeleteMinFiles: 100, massDeletePercent: 30 }));
      expect(code(one(r, "mac", gone("delete", "a", 1, { kind: "pack" })))).toBe("ok");
    }));
});

describe("what is there no more", () => {
  it("a removed device holds nothing, and the record of its only copy stays", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      say(r, "gpu", put("only", 0, "m1"), put("both", 0, "m2"));
      placed(r, "mac", "both");
      placed(r, "box", "both");
      w.db.takeRowsWritten();
      w.list.splice(w.list.findIndex((d) => d.deviceId === DEVICES.gpu), 1);
      r.forgetDevice(DEVICES.gpu);
      expect(w.db.takeRowsWritten()).toBe(0);
      expect(holders(r, "only")).toEqual({});
      expect(r.get(SPACE, "only")!.set).toMatchObject({ home: DEVICES.gpu, version: 1 });
      expect(holders(r, "both")).toEqual({ mac: 1, box: 1 });
      expect(() => say(r, "gpu", put("x", 0, "m"))).toThrowError(expect.objectContaining({ code: "not_found" }));
    }));

  it("a commit of a removed device, to which the owner said yes only now, is one of a device that knows no big files", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      one(r, "mac", put("a", 0, "m1"));
      w.list.splice(w.list.findIndex((d) => d.deviceId === DEVICES.gpu), 1);
      expect(r.refused(DEVICES.gpu, SPACE, [{ path: "a", fromData: 1 }])).toEqual([]);
      r.committed(DEVICES.gpu, SPACE, [{ path: "a", entry: 5, fromData: 1 }]);
      expect(r.get(SPACE, "a")!.set).toMatchObject({ version: 1, manifestId: manifest("m1") });
      expect(r.get(SPACE, "a")!.set.deletedAt).toBeUndefined();
    }));

  it("of a workspace that was removed nothing is left", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      for (let i = 0; i < DEFAULTS.dataLogMaxRows + 20; i++) say(r, "mac", ...Array.from({ length: 10 }, (_, k) => put(`${i}/${k}`, 0, "m")));
      w.db.takeRowsWritten();
      r.forgetSpace(SPACE);
      expect(w.db.takeRowsWritten()).toBeLessThan(DEFAULTS.dataLogMaxRows + 10);
      expect(w.db.all("SELECT space FROM data_page UNION ALL SELECT space FROM data_log")).toEqual([]);
      expect([...r.all(SPACE)]).toEqual([]);
      expect(one(r, "mac", put("new", 0, "m")).set?.version).toBe(1);
    }));

  it("a deleted data set is forgotten after thirty days, and not while a device has a copy", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      say(r, "mac", put("old", 0, "m1"), put("asleep", 0, "m2"), put("was", 0, "m3"), put("live", 0, "m4"));
      placed(r, "gpu", "asleep");
      placed(r, "gpu", "was");
      say(r, "mac", gone("delete", "old", 1), gone("delete", "asleep", 1), move("was", "is", 1, "m3"), gone("delete", "is", 2));
      const names = () => [...r.all(SPACE)].map((x) => x.set.path).sort();
      const work = (n: number) => {
        for (let i = 0; i < n; i++) one(r, "mac", put("live", r.get(SPACE, "live")!.set.version, `v${w.t}${i}`));
      };
      w.t += (DEFAULTS.historyRetentionDays - 1) * 86_400_000;
      work(DEFAULTS.dataLogMaxRows + 1);
      expect(names()).toEqual(["asleep", "is", "live", "old", "was"]);
      w.t += 2 * 86_400_000;
      work(DEFAULTS.dataLogMaxRows + 1);
      expect(names()).toEqual(["asleep", "is", "live", "was"]); // gpu has not followed the move, and hears of it by the old path
      say(r, "gpu", gone("drop", "asleep", 2), gone("drop", "was", 2));
      work(DEFAULTS.dataLogMaxRows + 1);
      expect(names()).toEqual(["live"]);
      expect([...new DataRecords(w).all(SPACE)]).toEqual([...r.all(SPACE)]);
    }));
});

describe("when the hub has forgotten a record", () => {
  /** Thirty-one days with enough work that the hub writes its pages. */
  const month = (w: World, r: DataRecords) => {
    w.t += (DEFAULTS.historyRetentionDays + 1) * 86_400_000;
    for (let i = 0; i <= DEFAULTS.dataLogMaxRows; i++) one(r, "mac", put("live", r.get(SPACE, "live")?.set.version ?? 0, `v${i}`));
  };

  it("no path of the workspace gets a number that a forgotten record had, also from a hub that starts anew", () =>
    inWorld((w) => {
      let r = new DataRecords(w);
      w.entries.set("w/deleted", 4);
      say(r, "mac", put("w/deleted", 0, "m", { entry: { version: 4, same: true } }), gone("delete", "w/deleted", 1), put("w/moved", 0, "m"));
      say(r, "mac", put("old", 0, "m1"), put("old", 1, "m2"), gone("delete", "old", 2));
      expect(r.get(SPACE, "old")!.set.version).toBe(3);
      month(w, r);
      expect(r.get(SPACE, "old")).toBeNull();
      r = new DataRecords(w);
      expect(say(r, "gpu", put("old", 0, "x"), put("new", 0, "x")).map((a) => a.set?.version)).toEqual([4, 4]);
      expect(one(r, "mac", move("w/moved", "there", 1, "m")).set?.version).toBe(4);
      r.committed(null, SPACE, [{ path: "v/deleted", entry: 9 }], [{ op: "move", from: "w", to: "v" }]);
      expect(r.get(SPACE, "v/deleted")!.set).toMatchObject({ version: 4, deletedAt: expect.any(Number) });
      r.forgetSpace(SPACE);
      expect(one(r, "mac", put("old", 0, "m")).set?.version).toBe(1);
      expect(w.db.all("SELECT 1 FROM data_forgot")).toEqual([]);
    }));

  it("a version of before does not take the place of the file that it became, whoever was away for so long", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      say(r, "mac", put("a", 0, "m1"));
      r.committed(DEVICES.mac, SPACE, [{ path: "a", entry: 5, fromData: 1 }]);
      w.entries.set("a", 9); // somebody worked on it since
      month(w, r);
      expect(r.get(SPACE, "a")).toBeNull();
      expect(say(r, "gpu", put("a", 1, "m1"), put("a", 2, "edit"), put("a", 1, "edit", { entry: { version: 5 } })).map(code)).toEqual(Array(3).fill("invalid_state"));
      expect(one(r, "gpu", put("a", 1, "edit", { entry: { version: 9 } })).set?.version).toBe(3);
    }));
});

describe("a day whose free rows are spent", () => {
  it("does nothing half, and the device hears it for each change that was not done", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      say(r, "mac", put("a", 0, "m1"), put("b", 0, "m2"));
      placed(r, "gpu", "a");
      const before = [...r.all(SPACE)];
      // What the guard counts is the first row. The second one, with all the changes of the message, is refused.
      let restore = spendRows(w, 1);
      expect(say(r, "mac", move("b", "c", 1, "m2"), gone("delete", "a", 1), put("d", 0, "m")).map(code)).toEqual(Array(3).fill("platform_quota_exceeded"));
      restore();
      expect([...r.all(SPACE)]).toEqual(before);
      expect([...new DataRecords(w).all(SPACE)]).toEqual(before);
      expect(w.db.all("SELECT 1 FROM data_lost")).toEqual([]);
      restore = spendRows(w, 0);
      expect(() => hold(r, "air", [{ path: "a", version: 1, word: "m1" }, { path: "b", version: 1, word: "m2" }])).toThrowError(expect.objectContaining({ code: "platform_quota_exceeded" }));
      restore();
      expect([...r.all(SPACE)]).toEqual(before);
      expect(say(r, "mac", move("b", "c", 1, "m2"), gone("delete", "a", 1), put("d", 0, "m")).map(code)).toEqual(["ok", "ok", "ok"]);
    }));

  it("takes no change once only the reserve is left, and compares lists as ever", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      one(r, "mac", put("a", 0, "a"));
      w.checkReserve = () => {
        throw new FilesError("platform_quota_exceeded", "the rest of the day is for sessions and files", { resetAt: w.t + 1 });
      };
      expect(say(r, "mac", put("a", 1, "b"), put("b", 0, "b")).map(code)).toEqual(["platform_quota_exceeded", "platform_quota_exceeded"]);
      expect(hold(r, "mac", [{ path: "a", version: 1 }])).toBeNull();
    }));

  it("one refused change takes back what it did, and no other", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      // The move puts its copy at the new path, whose version nobody ever gave.
      const said = say(r, "mac", put("a", 0, "m1"), put("a", DEFAULTS.dataVersionMax + 1, "m2"), move("z", "a", 1, "m3"), put("b", 0, "m2"));
      expect(said.map(code)).toEqual(["ok", "invalid_request", "not_found", "ok"]);
      expect([...r.all(SPACE)].map((x) => [x.set.path, x.set.version])).toEqual([["a", 1], ["b", 1]]);
      expect([...new DataRecords(w).all(SPACE)]).toEqual([...r.all(SPACE)]);
    }));

  it("the tables are made once: a hub that starts anew writes nothing", () =>
    inWorld((w) => {
      const restore = spendRows(w, 0);
      migrateData(w.db);
      restore();
      expect(DATA_SQL).not.toMatch(/secret/);
    }));
});

describe("what it costs", () => {
  it("writes a row for a message, and one more for what the guard counts", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      const rows = (by: Name, c: DataChange) => {
        w.db.takeRowsWritten();
        expect(code(one(r, by, c))).toBe("ok");
        return w.db.takeRowsWritten();
      };
      expect(rows("mac", put("a", 0, "m1"))).toBe(1);
      expect(rows("mac", put("a", 0, "m1"))).toBe(0);
      expect(rows("gpu", put("a", 0, "m1"))).toBe(1);
      expect(rows("mac", put("a", 1, "m2"))).toBe(1);
      expect(rows("mac", move("a", "b", 2, "m2"))).toBe(1);
      expect(rows("mac", gone("delete", "b", 3))).toBe(2);
      expect(rows("gpu", gone("drop", "a", 3))).toBe(1);
      expect(rows("gpu", gone("drop", "a", 3))).toBe(0);
      say(r, "mac", ...Array.from({ length: 100 }, (_, i) => put(`${i}`, 0, "m")));
      expect(w.db.takeRowsWritten()).toBe(1);
    }));

  it("a hub that starts anew reads a hundred rows and a few pages, whatever happened", () =>
    inWorld((w) => {
      let r = new DataRecords(w);
      w.db.takeRowsWritten();
      let rows = 0;
      // A day of a training that writes a checkpoint each minute and keeps the last three.
      for (let i = 0; i < 1440; i++) {
        w.t += 60_000;
        say(r, "gpu", put(`runs/step-${i}.pt`, 0, `m${i}`), ...(i < 3 ? [] : [gone("delete", `runs/step-${i - 3}.pt`, 1)]));
        rows += w.db.takeRowsWritten();
        if (i % 7 === 0) r = new DataRecords(w);
        expect(r.get(SPACE, `runs/step-${i}.pt`)!.set.version).toBe(1);
      }
      const read = w.db.one<{ n: number }>("SELECT (SELECT count(*) FROM data_page) + (SELECT count(*) FROM data_log) AS n")!.n;
      expect([...r.all(SPACE)]).toHaveLength(1440);
      expect(read).toBeLessThanOrEqual(DEFAULTS.dataLogMaxRows + 5);
      expect(rows).toBeLessThan(1440 + 100);
      expect([...new DataRecords(w).all(SPACE)]).toEqual([...r.all(SPACE)]);
    }));

  it("no row is too long, also with the longest names", () =>
    inWorld((w) => {
      const r = new DataRecords(w);
      const long = (i: number) => `${i}/${"\u4e00".repeat(80)}/${"\u4e00".repeat(80)}/${"\u4e00".repeat(80)}/${"\u4e00".repeat(80)}`;
      for (let i = 0; i < 4000; i += 100) say(r, "mac", ...Array.from({ length: 100 }, (_, k) => put(long(i + k), 0, "m")));
      for (let i = 0; i < DEFAULTS.dataLogMaxRows; i++) one(r, "mac", put("a", i, `m${i}`));
      const longest = w.db.all<{ n: number }>("SELECT length(CAST(data AS BLOB)) AS n FROM data_page UNION ALL SELECT length(CAST(data AS BLOB)) AS n FROM data_log").map((x) => x.n);
      expect(longest.length).toBeGreaterThan(2);
      expect(Math.max(...longest)).toBeLessThan(2_000_000);
      expect([...new DataRecords(w).all(SPACE)]).toEqual([...r.all(SPACE)]);
    }));

  it("50,000 data sets: one short message at a connection, and pages under a megabyte", () =>
    inWorld((w) => {
      let r = new DataRecords(w);
      const paths = Array.from({ length: 50_000 }, (_, i) => `train/data/part-${String(i).padStart(6, "0")}/embeddings-of-the-day.npy`);
      // One transaction: 50,000 of them wait for the disk of a busy computer.
      w.db.tx(() => {
        for (let i = 0; i < paths.length; i += 100) say(r, "mac", ...paths.slice(i, i + 100).map((p) => put(p, 0, p)));
      });
      r = new DataRecords(w);
      const copies = paths.map((path) => ({ path, version: 1 }));
      const at = performance.now();
      expect(hold(r, "mac", copies)).toBeNull();
      const digest = performance.now();
      w.t += 1000;
      w.db.takeRowsWritten();
      expect(hold(r, "mac", copies.slice(1))).toEqual([]);
      expect(w.db.takeRowsWritten()).toBe(1);
      console.log(`50,000 data sets: read and compared in ${Math.round(digest - at)} ms, 500 pages in ${Math.round(performance.now() - digest)} ms, ${Math.round(w.db.databaseSize / 1e6)} MB`);
      // The longest names there can be.
      const long = Array.from({ length: 100 }, (_, i) => `${i}/${"é".repeat(120)}/${"é".repeat(120)}/${"é".repeat(120)}/${"é".repeat(120)}`);
      expect(JSON.stringify({ answers: say(r, "mac", ...long.map((p) => put(p, 0, p))) }).length * 2).toBeLessThan(DEFAULTS.wsMessageMaxBytes);
    }));
});

// -- random stories -----------------------------------------------------------------------------------------------------

/** mulberry32 */
function random(seed: number): (n: number) => number {
  let a = seed;
  return (n) => {
    a = (a + 0x6d2b79f5) | 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) % n;
  };
}

interface Model {
  version: number;
  word: string;
  deleted: boolean;
  origin: Name;
  home: Name;
  goneIn: number;
}
type Who = "mac" | "air" | "gpu";
/** A file on a device's disk. `of`: what it is a copy of, its own path or where that data set was moved since. */
interface OnDisk {
  version: number;
  word: string;
  of: string;
}

/**
 * Three devices with a disk each. A device changes its disk, and says it, sometimes twice; or it does what the hub tells it.
 * The table of data.md §4.2 and the rules of data-moves.md §4.4 are here a second time, in the words of the disks: who else
 * has a copy is what the disks have. After each step the records are the model's, and the hub's list of each device is the
 * device's own.
 */
class Story {
  readonly sets = new Map<string, Model>();
  readonly disks: Record<Who, Map<string, OnDisk>> = { mac: new Map(), air: new Map(), gpu: new Map() };
  readonly names = ["mac", "air", "gpu"] as const;
  readonly log: string[] = [];

  constructor(
    readonly w: World,
    public r: DataRecords,
    readonly pick: (n: number) => number,
  ) {}

  private say(by: Name, c: DataChange): DataAnswer {
    this.log.push(`${by} ${c.op} ${"from" in c ? `${c.from} ` : ""}${c.path} on ${c.base}`);
    const a = one(this.r, by, c);
    if (this.pick(4) === 0) {
      this.w.db.takeRowsWritten();
      const again = one(this.r, by, c);
      // The same change said again changes nothing. A put on a base that is old by now is the same version.
      if (code(a) === "ok") expect([code(again), again.set, this.w.db.takeRowsWritten()], this.log.join("\n")).toEqual(["ok", a.set, 0]);
    }
    return a;
  }

  private next(by: Name, s: Model, over: Partial<Model>): Model {
    const version = s.version + 1;
    return { ...s, version, home: by, ...((by !== "gpu" || s.origin === by) && { goneIn: version }), ...over };
  }

  private copiesOf(path: string, but?: Who): OnDisk[] {
    return this.names.flatMap((n) => (n === but ? [] : [...this.disks[n].values()].filter((c) => c.of === path)));
  }
  /** Nobody has the current bytes. */
  private lost(path: string): boolean {
    const s = this.sets.get(path);
    return s !== undefined && !s.deleted && !this.copiesOf(path).some((c) => c.word === s.word);
  }
  /** What the device does to its file is on top of the current bytes, whose number may be another one by now. */
  private onTop(by: Who, path: string, base: number): boolean {
    const s = this.sets.get(path)!;
    const c = this.disks[by].get(path);
    return !s.deleted && (s.version === base || (c?.of === path && c.word === s.word && c.version === base));
  }
  /** The device has a file at `path`, so a copy that waited to follow a move to there is one of its old path again. */
  private stays(by: Who, path: string): void {
    for (const [at, c] of this.disks[by]) if (c.of === path) c.of = at;
  }
  private has(by: Who, path: string, word: string): void {
    this.stays(by, path);
    this.disks[by].set(path, { version: this.sets.get(path)!.version, word, of: path });
  }

  put(by: Who, path: string, word: string, base = this.disks[by].get(path)?.version ?? 0): void {
    const s = this.sets.get(path);
    this.stays(by, path);
    const counts = s === undefined || s.deleted || s.word === word || this.onTop(by, path, base) || this.lost(path);
    const a = this.say(by, put(path, base, word));
    expect(code(a), this.log.join("\n")).toBe(counts ? "ok" : "conflict");
    if (counts) this.newVersion(by, path, word);
    else this.place(by, path); // it takes the current version first, and keeps its own beside it under another name
  }

  private newVersion(by: Who, path: string, word: string): void {
    const s = this.sets.get(path);
    if (s === undefined || s.deleted) this.sets.set(path, this.next(by, { version: s?.version ?? 0, word, deleted: false, origin: by, home: by, goneIn: 0 }, {}));
    else if (s.word !== word) this.sets.set(path, this.next(by, s, { word }));
    this.has(by, path, word);
  }

  place(by: Who, path: string): void {
    const s = this.sets.get(path)!;
    this.log.push(`${by} placed ${path} ${s.version}`);
    placed(this.r, by, path);
    this.has(by, path, s.word);
  }

  step(): void {
    this.w.t += 1000;
    const { pick } = this;
    const by = this.names[pick(3)]!;
    const disk = this.disks[by];
    const mine = [...disk.keys()];
    const path = ["a", "b", "c", "d"][pick(4)]!;
    const some = mine[pick(mine.length || 1)];
    switch (pick(8)) {
      case 0:
      case 1:
        return this.put(by, path, `m${pick(5)}`);
      case 2: {
        const s = this.sets.get(path);
        if (s !== undefined && !s.deleted && !this.lost(path) && disk.get(path)?.version !== s.version && this.r.newsFor(DEVICES[by], this.r.get(SPACE, path)!) === null) this.place(by, path);
        return;
      }
      case 3:
      case 4: {
        if (some === undefined) return;
        const { version } = disk.get(some)!;
        const op = pick(3) === 0 ? "drop" : "delete";
        const s = this.sets.get(some)!;
        const counts = op === "delete" && !s.deleted && ((by !== "gpu" && this.onTop(by, some, version)) || this.copiesOf(some, by).length === 0);
        disk.delete(some);
        expect(code(this.say(by, gone(op, some, version))), this.log.join("\n")).toBe("ok");
        if (counts) this.sets.set(some, this.next(by, s, { deleted: true }));
        return;
      }
      case 5: {
        const to = this.sets.get(path);
        const free = to === undefined || to.deleted;
        // No copy at the new path that did not follow a delete or a move yet: the hub has one place for each device and record.
        if (some === undefined || disk.has(path) || (free && this.copiesOf(path).length > 0)) return;
        const { version, word } = disk.get(some)!;
        const s = this.sets.get(some)!;
        const counts = free && this.onTop(by, some, version) && (by !== "gpu" || s.origin === by);
        disk.delete(some);
        if (!counts) this.stays(by, path);
        const taken = !free && to.word !== word && !this.lost(path);
        expect(code(this.say(by, move(some, path, version, word))), this.log.join("\n")).toBe(taken ? "conflict" : "ok");
        if (!counts) return taken ? this.place(by, path) : this.newVersion(by, path, word);
        this.sets.set(path, this.next(by, { ...s, version: Math.max(s.version, to?.version ?? 0) }, {}));
        this.sets.set(some, this.next(by, s, { deleted: true }));
        for (const c of this.copiesOf(some)) c.of = path;
        return this.has(by, path, word);
      }
      default:
        return this.follow(by);
    }
  }

  /** The device does what `data.changed` says. */
  follow(by: Who): void {
    const disk = this.disks[by];
    for (const rec of [...this.r.all(SPACE)]) {
      const news = this.r.newsFor(DEVICES[by], this.r.get(SPACE, rec.set.path)!);
      if (news === null) continue;
      const { path, version, deletedAt } = news.set;
      if (deletedAt !== undefined) {
        expect(disk.has(path), this.log.join("\n")).toBe(true);
        disk.delete(path);
        this.say(by, gone("drop", path, version));
      } else {
        const copy = disk.get(news.from!)!;
        expect(copy.word, this.log.join("\n")).toBe(this.sets.get(path)!.word);
        disk.delete(news.from!); // one that is at the new path, and did not follow a move of its own, goes to the trash
        this.has(by, path, copy.word);
        this.log.push(`${by} follows ${news.from} ${path}`);
        if (this.pick(2) === 0) this.say(by, put(path, version, copy.word));
        else hold(this.r, by, this.copies(by));
      }
    }
  }

  copies(by: Who): Copy[] {
    return [...this.disks[by]].map(([path, { version, word }]) => ({ path, version, word }));
  }

  check(): void {
    for (const n of this.names) {
      // Nobody has the current version, and this device has the newest one that there is.
      const newest = [...this.disks[n]].filter(([p, c]) => c.of === p && this.lost(p) && !this.copiesOf(p).some((x) => x.version > c.version)).map(([p]) => p);
      const unknown = hold(this.r, n, this.copies(n));
      expect(unknown?.sort() ?? null, `${n}\n${this.log.join("\n")}\n${JSON.stringify([this.copies(n), [...this.r.all(SPACE)].map((x) => [x.set.path, x.held[DEVICES[n]]])])}`).toEqual(newest.length === 0 ? null : newest.sort());
      for (const p of newest) this.put(n, p, this.disks[n].get(p)!.word);
    }
    const got = Object.fromEntries([...this.r.all(SPACE)].map(({ set }) => [set.path, { version: set.version, word: set.deletedAt === undefined ? set.manifestId : "", deleted: set.deletedAt !== undefined, origin: nameOf(set.origin), home: nameOf(set.home), goneIn: set.goneIn }]));
    const want = Object.fromEntries([...this.sets].map(([p, s]) => [p, { ...s, word: s.deleted ? "" : manifest(s.word) }]));
    expect(got, this.log.join("\n")).toEqual(want);
  }

  /** The device connects: it says its list and what the hub does not know, does what it hears, and gets what it lacks. */
  connect(by: Who): void {
    this.w.t += 1000;
    const disk = this.disks[by];
    for (const p of hold(this.r, by, this.copies(by), 1 + this.pick(3)) ?? []) {
      const { version, word } = disk.get(p)!;
      const { set, error } = one(this.r, by, put(p, version, word));
      this.log.push(`${by} says ${p} ${word} on ${version}: ${error?.code ?? "ok"} ${set?.version}`);
      if (error === undefined) disk.set(p, { version: set!.version, word, of: p });
      else disk.delete(p); // to its trash, since it was a version once
    }
    for (const rec of [...this.r.all(SPACE)]) {
      const news = this.r.newsFor(DEVICES[by], this.r.get(SPACE, rec.set.path)!);
      if (news === null) continue;
      const { path, version, deletedAt } = news.set;
      if (deletedAt !== undefined) {
        disk.delete(path);
        one(this.r, by, gone("drop", path, version));
      } else {
        const { word } = disk.get(news.from!)!;
        disk.delete(news.from!);
        disk.set(path, { version, word, of: path });
        hold(this.r, by, this.copies(by));
      }
    }
    for (const { set } of [...this.r.all(SPACE)]) {
      if (set.deletedAt !== undefined || (disk.get(set.path) !== undefined && manifest(disk.get(set.path)!.word) === set.manifestId)) continue;
      const from = this.names.find((n) => manifest(this.disks[n].get(set.path)?.word ?? "") === set.manifestId);
      if (from === undefined) continue;
      placed(this.r, by, set.path);
      disk.set(set.path, { version: set.version, word: this.disks[from].get(set.path)!.word, of: set.path });
    }
  }
}

describe("random stories of three devices", () => {
  const TABLES = ["data_page", "data_log", "data_lost", "data_forgot"];
  const begin = (w: World, seed: number): Story => {
    for (const table of TABLES) w.db.run(`DELETE FROM ${table}`);
    const s = new Story(w, new DataRecords(w), random(seed));
    s.log.push(`seed ${seed}`);
    return s;
  };

  it("2,000 of them: the records are the table's, and the hub's list is what the disks have", () =>
    inWorld((w) => {
      for (let seed = 1; seed <= 2000; seed++) {
        const s = begin(w, seed);
        for (let i = 0; i < 20; i++) {
          s.step();
          s.check();
        }
        // Words were lost: a disk changed, and the hub did not hear it. Two lists later it knows again.
        const by = s.names[s.pick(3)]!;
        for (const p of [...s.disks[by].keys()]) if (s.pick(2) === 0) s.disks[by].delete(p);
        s.r = new DataRecords(w);
        s.connect(by);
        expect(hold(s.r, by, s.copies(by)), s.log.join("\n")).toBeNull();
      }
    }));

  it("1,000 of them with a hub whose storage goes back: all come to the newest version that there is", () =>
    inWorld((w) => {
      for (let seed = 1; seed <= 1000; seed++) {
        const s = begin(w, seed);
        const steps = (n: number) => {
          for (let i = 0; i < n; i++) {
            s.step();
            s.check();
          }
        };
        steps(s.pick(12));
        const rows = TABLES.map((t) => w.db.all<Record<string, string | number>>(`SELECT * FROM ${t}`));
        steps(1 + s.pick(12));
        for (const [i, table] of TABLES.entries()) {
          w.db.run(`DELETE FROM ${table}`);
          for (const row of rows[i]!) w.db.run(`INSERT INTO ${table} VALUES (${Object.keys(row).map(() => "?").join(", ")})`, ...Object.values(row));
        }
        s.log.push("the storage goes back");
        s.r = new DataRecords(w);
        const newest = new Map<string, OnDisk>();
        for (const n of s.names) for (const [p, c] of s.disks[n]) if (c.version > (newest.get(p)?.version ?? 0)) newest.set(p, { ...c });
        // Sometimes one of them works on before the others are back, and gets numbers that they have already.
        const first = s.names[s.pick(3)]!;
        const works = s.pick(2) === 0;
        const own = new Set(works ? ["a", "b"] : []);
        for (let round = 0; round < 4; round++) {
          for (const p of own) {
            const { set, error } = one(s.r, first, put(p, s.disks[first].get(p)?.version ?? 0, "m9"));
            if (error !== undefined) continue;
            s.disks[first].set(p, { version: set!.version, word: "m9", of: p });
            own.delete(p);
          }
          for (const n of s.names) s.connect(n);
          for (const p of own) if (s.disks[first].has(p)) own.delete(p); // it is beside the version that came
        }
        const story = `${s.log.join("\n")}\n${JSON.stringify([...s.r.all(SPACE)].map((x) => [x.set.path, x.set.version, x.held]))}`;
        const disks = s.names.map((n) => Object.fromEntries([...s.disks[n]].map(([p, c]) => [p, c.word]).sort()));
        expect([disks[1], disks[2]], story).toEqual([disks[0], disks[0]]);
        for (const n of s.names) expect(hold(s.r, n, s.copies(n)), story).toBeNull();
        expect([...own], story).toEqual([]);
        for (const [p, c] of newest) {
          const { set } = s.r.get(SPACE, p)!;
          if (set.deletedAt !== undefined && set.version > c.version) continue; // it was moved or deleted before all this
          expect(s.disks.mac.has(p), story).toBe(true);
          if (!works) expect(s.disks.mac.get(p)!.word, story).toBe(c.word);
        }
      }
    }));
});
