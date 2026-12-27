// The transfers of big files (data-moves.md §3.4 to §3.6, §5, §7, §8), with the hub's own planner on the real database of an
// object of its own: who is told and in which order, words that are lost, a hub that starts anew, what a server sent out, the
// rows that it costs, and what the page gets. The devices are the test's.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULTS, dataHoldText, type DataReport, type DataSaid, type DataSet } from "../../contracts/ts/src/index.ts";
import { FilesError } from "../../contracts/ts/src/files-service.ts";
import { dataRoutes, Desk, onDataMessage } from "../src/control/data/messages.ts";
import { plan as planner } from "../src/control/data-plan.ts";
import { matchRoute, checkAllowed, type Req } from "../src/control/http.ts";
import type { Principal } from "../src/control/types.ts";
import { sha256HexSync } from "../src/lib/sha256.ts";
import { DEVICES, GB, gone, id, inWorld, manifest, move, put, report, SPACE, spendRows, type Name, type World } from "./helpers/data.ts";

vi.setConfig({ testTimeout: 180_000 });
beforeEach(() => void vi.useFakeTimers({ toFake: ["setTimeout"] }));
afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
});

const MIN = 60_000;
const SIZE = 40 * GB;
const big = (path: string, base: number, word: string, size = SIZE) => put(path, base, word, { size });

/** All that waits for an answer goes on. */
const settle = async () => {
  for (let i = 0; i < 50; i++) await Promise.resolve();
};
const say = (d: Desk, by: Name, ...changes: unknown[]) => onDataMessage(d, DEVICES[by], { type: "data.say", id: "m", changes });
const tellRoom = (d: Desk, by: Name, over: Partial<DataReport> = {}) => onDataMessage(d, DEVICES[by], { type: "data.report", id: "m", ...report(over) });
const moved = (d: Desk, by: Name, transferId: string, state: string, bytes: number, over: Record<string, unknown> = {}) =>
  onDataMessage(d, DEVICES[by], { type: "data.moved", id: "m", transferId, state, pieces: Math.ceil(bytes / 4e6), bytes, left: Math.max(0, SIZE - bytes), ...over });
const holds = (d: Desk, by: Name, copies: { path: string; version: number; word: string }[]) => {
  const held = copies.map(({ word, ...c }) => ({ ...c, manifestId: manifest(word) }));
  const head = { type: "data.hold", id: "m", spaceId: SPACE, count: held.length, digest: sha256HexSync(dataHoldText(held)) };
  const first = onDataMessage(d, DEVICES[by], head) as { more: boolean };
  return first.more ? onDataMessage(d, DEVICES[by], { ...head, held, last: true }) : first;
};
/** The transfers that have not ended, and those of them that have a row. */
const ids = (d: Desk) => [...d.transfers["state"].moves.keys()];
const saved = (w: World) => w.db.all<{ id: string }>("SELECT id FROM data_move").map((r) => r.id);
/** Time goes by, and what runs for a while gets its row. */
const later = (w: World, ms: number = DEFAULTS.dataSaveAfterMs) => {
  w.t += ms;
  vi.advanceTimersByTime(ms);
};
/** All that the tables have, as text. */
const tables = (w: World) =>
  JSON.stringify(w.db.all<{ name: string }>("SELECT name FROM sqlite_master WHERE name LIKE 'data_%'").map(({ name }) => w.db.all(`SELECT * FROM ${name}`)));

const REACH = { reach: [{ deviceId: DEVICES.gpu, ownNetwork: false }] };

/** The Mac reaches gpu, where a session of the project `train` runs. The other two are away, and `air` has an old Lunafold. */
async function start(w: World): Promise<Desk> {
  w.device("air").online = w.device("box").online = w.device("air").capable = false;
  w.use = [{ spaceId: SPACE, root: "train", on: [{ deviceId: DEVICES.gpu, running: true }] }];
  const d = new Desk(w);
  tellRoom(d, "gpu");
  tellRoom(d, "mac", REACH);
  await settle();
  return d;
}
/** A file of 40 GB on its way to the server, since a while. */
async function up(w: World, path = "train/corpus.bin"): Promise<{ d: Desk; id: string }> {
  const d = await start(w);
  say(d, "mac", big(path, 0, "m1"));
  await settle();
  later(w);
  return { d, id: ids(d)[0]! };
}
/** A result of 40 GB on its way home, since a while. */
async function down(w: World): Promise<{ d: Desk; id: string }> {
  const d = await start(w);
  say(d, "gpu", big("train/model.pt", 0, "m1"));
  await settle();
  later(w);
  return { d, id: ids(d)[0]! };
}

describe("a transfer", () => {
  it("is told to the machine first, and to the laptop once the machine said yes", () =>
    inWorld(async (w) => {
      const logged = (["log", "info", "warn", "error", "debug"] as const).map((k) => vi.spyOn(console, k));
      let yes: (v: Record<string, unknown>) => void = () => {};
      w.answer = (to) => (to === "gpu" ? new Promise((done) => (yes = done)) : Promise.resolve({}));
      const { d } = await up(w);
      const [first, ...none] = w.take("data.transfer");
      expect([first!.to, none]).toEqual(["gpu", []]);
      yes({});
      await settle();
      const [second] = w.take("data.transfer");
      expect(second!.to).toBe("mac");
      expect(second!.msg).toEqual(first!.msg);
      const { transfer, background } = first!.msg;
      expect(transfer).toMatchObject({ transferId: ids(d)[0], from: DEVICES.mac, to: DEVICES.gpu, set: { path: "train/corpus.bin", version: 1, size: SIZE } });
      expect(transfer.secret).toMatch(/^[0-9a-f]{64}$/);
      expect(background).toBe(false);
      expect(first!.msg).not.toHaveProperty("asked");
      later(w);
      expect(saved(w)).toEqual(ids(d));

      moved(d, "gpu", transfer.transferId, "moving", 10 * GB);
      moved(d, "gpu", transfer.transferId, "whole", SIZE);
      expect(tables(w)).not.toContain(transfer.secret);
      moved(d, "gpu", transfer.transferId, "placed", SIZE);
      expect(d.records.holders(SPACE, "train/corpus.bin")).toEqual({ [DEVICES.mac]: 1, [DEVICES.gpu]: 1 });
      expect([ids(d), saved(w)]).toEqual([[], []]);
      expect(tables(w)).not.toContain(transfer.secret);
      expect(JSON.stringify([...d.transfers["ended"].values()])).not.toContain(transfer.secret);
      expect(logged.flatMap((s) => s.mock.calls)).toEqual([]);
      expect(w.take("data.cancel")).toEqual([]);
    }));

  it("each has another secret", () =>
    inWorld(async (w) => {
      const { d, id: first } = await up(w);
      moved(d, "gpu", first, "placed", SIZE);
      say(d, "mac", big("train/more.bin", 0, "m2"));
      await settle();
      const secrets = new Set(w.take("data.transfer").map((s) => s.msg["transfer"].secret));
      expect(secrets.size).toBe(2);
    }));

  it("ends when a side does not answer, and is tried again after a minute, then two", () =>
    inWorld(async (w) => {
      w.answer = async (to) => {
        if (to === "mac") throw new FilesError("unavailable", "the device does not answer");
        return {};
      };
      const d = await start(w);
      say(d, "mac", big("train/corpus.bin", 0, "m1"));
      await settle();
      expect(w.take("data.transfer").map((s) => s.to)).toEqual(["gpu", "mac"]);
      expect(w.take("data.cancel").map((s) => s.to).sort()).toEqual(["gpu", "mac"]);
      expect(ids(d)).toEqual([]);
      for (const wait of [1, 2, 4]) {
        expect(w.wake).toBe(w.t + wait * MIN);
        w.t += wait * MIN - 1;
        d.tick();
        await settle();
        expect(w.take("data.transfer")).toEqual([]);
        w.t += 1;
        d.tick();
        await settle();
        expect(w.take("data.transfer")).toHaveLength(2);
      }
      // A connection of one of the two ends the wait.
      w.t += 1;
      w.answer = async () => ({});
      holds(d, "mac", [{ path: "train/corpus.bin", version: 1, word: "m1" }]);
      await settle();
      expect(ids(d)).toHaveLength(1);
    }));

  it("that the receiver refuses by its rules comes again only with a new version", () =>
    inWorld(async (w) => {
      const { d, id: first } = await up(w);
      moved(d, "gpu", first, "failed", 0, { code: "forbidden" });
      expect(w.take("data.cancel").map((s) => s.to)).toEqual(["mac"]);
      w.take("data.transfer");
      w.t += 24 * 60 * MIN;
      holds(d, "mac", [{ path: "train/corpus.bin", version: 1, word: "m1" }]);
      d.tick();
      await settle();
      expect(w.take("data.transfer")).toEqual([]);
      say(d, "mac", big("train/corpus.bin", 1, "m2"));
      await settle();
      expect(w.take("data.transfer")).toHaveLength(2);
    }));

  it("a receiver that has all of it: a laptop that gives is told nothing, a machine that gives stops", () =>
    inWorld(async (w) => {
      w.answer = async (to) => (to === "gpu" ? { whole: true } : {});
      const { d, id: first } = await up(w);
      expect(w.take("data.transfer").map((s) => s.to)).toEqual(["gpu"]);
      expect(w.take("data.cancel")).toEqual([]);
      tellRoom(d, "mac", REACH); // it knows of none, and that ends nothing
      expect(ids(d)).toEqual([first]);
      moved(d, "gpu", first, "placed", 0);
      expect(d.records.holders(SPACE, "train/corpus.bin")).toEqual({ [DEVICES.mac]: 1, [DEVICES.gpu]: 1 });

      w.answer = async (to) => (to === "mac" ? { whole: true } : {});
      say(d, "gpu", big("train/model.pt", 0, "m2"));
      await settle();
      expect(w.take("data.transfer").map((s) => s.to)).toEqual(["gpu", "mac"]);
      expect(w.take("data.cancel").map((s) => s.to)).toEqual(["gpu"]);
    }));

  it("ends on both sides when its file is deleted or moved", () =>
    inWorld(async (w) => {
      const { d, id: first } = await up(w);
      say(d, "mac", gone("delete", "train/corpus.bin", 1));
      await settle();
      expect(w.take("data.cancel").map((s) => [s.to, s.msg["transferId"]]).sort()).toEqual([["gpu", first], ["mac", first]]);
      expect(ids(d)).toEqual([]);
      expect(w.wake === null || w.wake > w.t).toBe(true);
    }));

  it.each(["whole", "later"])("a folder that is placed as one, and was %s: the words for its files come one by one, and nothing is told again", (was) =>
    inWorld(async (w) => {
      const d = await start(w);
      const paths = ["a", "b", "c"].map((n) => `train/data/${n}.npy`);
      say(d, "mac", ...paths.map((p) => put(p, 0, p, { size: 2e6 })));
      const told: string[] = [];
      for (let i = 0; i < 3; i++) {
        await settle();
        const [first] = w.take("data.transfer");
        expect(first!.msg["together"]).toMatchObject({ path: "train/data", count: 3 });
        told.push(first!.msg["transfer"].transferId);
        moved(d, "gpu", told[i]!, "whole", 2e6, { left: 0 });
      }
      if (was === "later") for (const one of told) moved(d, "gpu", one, "later", 2e6, { left: 0, code: "locked" }); // a program holds the folder
      for (const [i, one] of told.entries()) {
        moved(d, "gpu", one, "placed", 2e6, { left: 0 });
        await settle();
        expect(ids(d)).toEqual(told.slice(i + 1));
      }
      expect([w.take("data.transfer"), w.take("data.cancel")]).toEqual([[], []]);
    }));

  it("a file that came alone before its folder was one holds up none of the others", () =>
    inWorld(async (w) => {
      const d = await start(w);
      const [a, b] = ["train/data/a.npy", "train/data/b.npy"] as const;
      say(d, "mac", put(a, 0, "a", { size: 2e6 }));
      await settle();
      const alone = w.take("data.transfer")[0]!.msg;
      expect(alone).not.toHaveProperty("together");
      say(d, "mac", put(b, 0, "b", { size: 2e6 }));
      moved(d, "gpu", alone["transfer"].transferId, "whole", 2e6, { left: 0 });
      await settle();
      const second = w.take("data.transfer")[0]!.msg;
      expect(second["together"]).toMatchObject({ count: 2 });
      moved(d, "gpu", alone["transfer"].transferId, "placed", 2e6, { left: 0 });
      w.answer = async (to) => (to === "gpu" ? { whole: true } : {});
      moved(d, "gpu", second["transfer"].transferId, "whole", 2e6, { left: 0 });
      await settle();
      const again = w.take("data.transfer").map((s) => [s.to, s.msg["transfer"].set.path, s.msg["together"]]);
      expect(again).toEqual([["gpu", b, undefined]]); // the server has it whole, and places it alone now
      moved(d, "gpu", ids(d)[0]!, "placed", 0, { left: 0 });
      expect(d.view(SPACE).lines).toEqual([{ path: "train/data", size: 4e6, on: [DEVICES.gpu, DEVICES.mac].sort(), coming: [] }]);
    }));

  it("only the receiver says how it goes, and a stranger ends nothing", () =>
    inWorld(async (w) => {
      const { d, id: first } = await up(w);
      expect(() => moved(d, "mac", first, "placed", SIZE)).toThrowError(expect.objectContaining({ code: "invalid_request" }));
      moved(d, "box", first, "failed", 0, { code: "forbidden" });
      expect(() => moved(d, "box", first, "placed", SIZE)).toThrowError(expect.objectContaining({ code: "not_found" }));
      expect(ids(d)).toEqual([first]);
      expect(d.records.holders(SPACE, "train/corpus.bin")).toEqual({ [DEVICES.mac]: 1 });
      for (const bad of [{ state: "done" }, { state: "failed", code: undefined }, { state: "moving", bytes: -1 }, { state: "moving", transferId: "x" }]) {
        expect(() => moved(d, "gpu", first, "moving", 1, bad)).toThrowError(expect.objectContaining({ code: "invalid_request" }));
      }
    }));
});

describe("words that are lost", () => {
  it("a hub that starts anew goes on with a transfer and tells it to nobody again", () =>
    inWorld(async (w) => {
      const { id: first } = await up(w);
      w.take("data.transfer");
      const d = new Desk(w);
      d.changed();
      await settle();
      tellRoom(d, "mac", { ...REACH, transfers: [first] });
      tellRoom(d, "gpu", { transfers: [first] });
      moved(d, "gpu", first, "moving", 5 * GB);
      await settle();
      expect([w.take("data.transfer"), w.take("data.cancel")]).toEqual([[], []]);
      moved(d, "gpu", first, "placed", SIZE);
      expect(ids(d)).toEqual([]);
    }));

  it("a hub that starts anew while it tells: the device that knows of it is told to stop", () =>
    inWorld(async (w) => {
      w.answer = (to) => (to === "gpu" ? Promise.resolve({}) : new Promise(() => {}));
      await up(w);
      const old = w.take("data.transfer")[0]!.msg["transfer"].transferId;
      expect(saved(w)).toEqual([]);
      w.answer = async () => ({});
      const d = new Desk(w);
      tellRoom(d, "gpu", { transfers: [old] });
      await settle();
      expect(w.take("data.cancel").map((s) => [s.to, s.msg["transferId"]])).toEqual([["gpu", old]]);
      // It was done before it heard that. The hub cannot say of which file, so the device has to say what it holds.
      moved(d, "gpu", old, "whole", SIZE);
      expect(() => moved(d, "gpu", old, "placed", SIZE)).toThrowError(expect.objectContaining({ code: "not_found" }));
      expect(ids(d)).toHaveLength(1);
      expect(ids(d)).not.toContain(old);
    }));

  it("a device that started anew names no transfer, so it ended, and a new one begins at once", () =>
    inWorld(async (w) => {
      const { d, id: first } = await up(w);
      w.take("data.transfer");
      tellRoom(d, "gpu");
      await settle();
      expect(w.take("data.cancel").map((s) => s.to)).toEqual(["mac"]);
      expect(w.take("data.transfer")).toHaveLength(2);
      expect(ids(d)).toHaveLength(1);
      expect(ids(d)).not.toContain(first);
    }));

  it("the last word is lost, and what the device holds says it", () =>
    inWorld(async (w) => {
      const { d } = await up(w);
      moved(d, "gpu", ids(d)[0]!, "whole", SIZE);
      w.device("gpu").online = false;
      d.changed();
      w.t += MIN;
      w.device("gpu").online = true;
      d.changed();
      w.answer = async () => ({ whole: true });
      tellRoom(d, "gpu");
      holds(d, "gpu", [{ path: "train/corpus.bin", version: 1, word: "m1" }]);
      await settle();
      expect(d.records.holders(SPACE, "train/corpus.bin")).toEqual({ [DEVICES.mac]: 1, [DEVICES.gpu]: 1 });
      expect(d.view(SPACE).lines[0]!.coming).toEqual([]);
      expect(ids(d)).toEqual([]);
    }));

  it("a word that comes after the end still counts", () =>
    inWorld(async (w) => {
      const { d, id: first } = await up(w);
      moved(d, "gpu", first, "whole", SIZE);
      tellRoom(d, "gpu"); // made before the word that is on its way
      moved(d, "gpu", first, "placed", SIZE);
      expect(d.records.holders(SPACE, "train/corpus.bin")).toEqual({ [DEVICES.mac]: 1, [DEVICES.gpu]: 1 });
    }));

  it("ten minutes without a word of a receiver that is there end it, a receiver that is away has all the time", () =>
    inWorld(async (w) => {
      const { d, id: first } = await up(w);
      w.device("gpu").online = false;
      d.changed();
      w.t += 60 * MIN;
      d.tick();
      expect(ids(d)).toEqual([first]);
      w.device("gpu").online = true;
      d.changed();
      w.t += DEFAULTS.dataStandstillMs - 1;
      d.tick();
      expect(ids(d)).toEqual([first]);
      expect(w.take("data.cancel")).toEqual([]);
      expect(w.wake).toBe(w.t + 1);
      w.t += 1;
      d.tick();
      expect(w.take("data.cancel").map((s) => s.to).sort()).toEqual(["gpu", "mac"]);
      expect(ids(d)).toEqual([]);
    }));

  it("a hub that is new at each alarm ends it as well, and not one whose receiver has just connected", () =>
    inWorld(async (w) => {
      const { id: first } = await up(w);
      const began = w.t;
      for (const at of [1, 2, 3]) {
        w.t = began + (at * DEFAULTS.dataStandstillMs) / 2;
        const d = new Desk(w);
        d.tick();
        expect(ids(d)).toEqual([first]);
      }
      w.t = began + 2 * DEFAULTS.dataStandstillMs;
      w.device("gpu").since = w.t - 1;
      const fresh = new Desk(w);
      fresh.tick();
      expect([ids(fresh), w.wake]).toEqual([[first], w.t - 1 + DEFAULTS.dataStandstillMs]);
      delete w.device("gpu").since;
      const d = new Desk(w);
      d.tick();
      expect(w.take("data.cancel").map((s) => s.to).sort()).toEqual(["gpu", "mac"]);
      expect(ids(d)).not.toContain(first);
    }));

  it("a delete and a move reach the others at once, and those who were away when they are back", () =>
    inWorld(async (w) => {
      const { d, id: first } = await up(w);
      moved(d, "gpu", first, "placed", SIZE);
      say(d, "mac", move("train/corpus.bin", "train/words.bin", 1, "m1", { size: SIZE }));
      const news = () => w.take("data.changed").map((s) => [s.to, s.msg["sets"].map((n: { set: DataSet; from?: string }) => [n.set.path, n.from, n.set.deletedAt !== undefined])]);
      expect(news()).toEqual([["gpu", [["train/words.bin", "train/corpus.bin", false]]]]);
      await settle();
      expect(ids(d)).toEqual([]); // no byte moves for it
      w.device("gpu").online = false;
      d.changed();
      say(d, "mac", gone("delete", "train/words.bin", 2));
      expect(news()).toEqual([]);
      w.device("gpu").online = true;
      holds(d, "gpu", [{ path: "train/corpus.bin", version: 1, word: "m1" }]);
      expect(news()).toEqual([["gpu", [["train/corpus.bin", undefined, true]]]]);
    }));
});

describe("a version that nobody could fetch", () => {
  /** The Mac reaches gpu, the Air reaches nobody. All three have the first version. */
  async function three(w: World): Promise<Desk> {
    const d = await start(w);
    Object.assign(w.device("air"), { capable: true, online: true });
    tellRoom(d, "air");
    say(d, "mac", put("train/model.pt", 0, "m1", {}));
    for (const by of ["air", "gpu"] as const) say(d, by, put("train/model.pt", 0, "m1"));
    return d;
  }
  const at = (d: Desk) => d.records.get(SPACE, "train/model.pt")!.set.version;

  it("does not become the one that the others wait for, and a guard asks nobody about it", () =>
    inWorld(async (w) => {
      const d = await three(w);
      say(d, "air", put("train/set", 0, "p1", { kind: "pack", files: 500 }));
      say(d, "mac", put("train/set", 0, "p1", { kind: "pack", files: 500 }));
      const edit = put("train/model.pt", 1, "air");
      const less = put("train/set", 1, "p2", { kind: "pack", files: 1 });
      for (let i = 0; i < 2; i++) expect(say(d, "air", edit, less)).toMatchObject({ answers: [{ set: { version: 1, manifestId: manifest("m1") }, waits: "no_path" }, { set: { version: 1 }, waits: "no_path" }] });
      expect(d.records.guards()).toEqual([]);
      // What the other two make goes on between them.
      await settle();
      w.take("data.transfer");
      expect(say(d, "gpu", put("train/model.pt", 1, "gpu"))).toMatchObject({ answers: [{ set: { version: 2 } }] });
      await settle();
      expect(w.take("data.transfer").map((s) => s.to)).toEqual(["gpu", "mac"]);
      // Its delete and its new name need no byte.
      expect(say(d, "air", move("train/set", "train/other", 1, "p1", { kind: "pack", files: 500 }))).toMatchObject({ answers: [{ set: { path: "train/other", version: 2 } }] });
    }));

  it("is taken once there is a way, also when the other side sleeps, and at once where nobody else has the file", () =>
    inWorld(async (w) => {
      const d = await three(w);
      expect(say(d, "air", put("train/mine.pt", 0, "a1"), put("train/mine.pt", 1, "a2"))).toMatchObject({ answers: [{ set: { version: 1 } }, { set: { version: 2 } }] });
      const edit = put("train/model.pt", 1, "air");
      expect(say(d, "air", edit)).toMatchObject({ answers: [{ waits: "no_path" }] });
      tellRoom(d, "air", REACH);
      w.device("gpu").online = false;
      expect(say(d, "air", edit)).toMatchObject({ answers: [{ set: { version: 2, manifestId: manifest("air") } }] });
      expect(at(d)).toBe(2);
    }));

  it("nor does an ordinary file that grew on both sides", () =>
    inWorld(async (w) => {
      const d = await start(w);
      Object.assign(w.device("air"), { capable: true, online: true });
      tellRoom(d, "air");
      w.entries.set("train/log.csv", 3);
      say(d, "mac", put("train/log.csv", 0, "small", { entry: { version: 3, same: true } }));
      expect(say(d, "air", put("train/log.csv", 0, "air", { entry: { version: 3 } }))).toMatchObject({ answers: [{ set: { version: 1 }, waits: "no_path" }] });
    }));
});

describe("what a server sends out", () => {
  const out = (d: Desk, w: World) => d.transfers.sent(DEVICES.gpu, w.t);

  it("counts each byte once, also when a word comes twice, comes late, or the hub starts anew", () =>
    inWorld(async (w) => {
      let { d, id: first } = await down(w);
      moved(d, "mac", first, "moving", 3 * GB);
      moved(d, "mac", first, "moving", 3 * GB);
      moved(d, "mac", first, "moving", 2 * GB);
      expect(out(d, w)).toBe(3 * GB);
      moved(d, "mac", first, "moving", 9 * GB);
      d = new Desk(w);
      moved(d, "mac", first, "moving", 12 * GB);
      expect(out(d, w)).toBe(12 * GB);
      moved(d, "mac", first, "whole", SIZE);
      moved(d, "mac", first, "placed", SIZE);
      expect(out(d, w)).toBe(SIZE);
      expect(() => moved(d, "mac", first, "placed", SIZE)).not.toThrow();
      expect(out(new Desk(w), w)).toBe(SIZE);
    }));

  it("counts a transfer that failed, and none that goes to a server", () =>
    inWorld(async (w) => {
      const { d, id: first } = await down(w);
      moved(d, "mac", first, "failed", 7 * GB, { code: "unavailable" });
      expect(out(d, w)).toBe(7 * GB);
      say(d, "mac", big("train/corpus.bin", 0, "c"));
      await settle();
      const second = ids(d).at(-1)!;
      moved(d, "gpu", second, "placed", SIZE);
      later(w);
      expect(w.db.all("SELECT device, bytes FROM data_out")).toEqual([{ device: DEVICES.gpu, bytes: 7 * GB }]);
    }));

  it("counts for the month in which it left", () =>
    inWorld(async (w) => {
      w.t = Date.UTC(2027, 0, 31, 23, 59);
      const { d, id: first } = await down(w);
      moved(d, "mac", first, "moving", 10 * GB);
      w.t += 5 * MIN;
      expect(out(d, w)).toBe(0);
      moved(d, "mac", first, "placed", SIZE);
      expect(w.db.all("SELECT month, bytes FROM data_out ORDER BY month")).toEqual([{ month: "2027-01", bytes: 10 * GB }, { month: "2027-02", bytes: 30 * GB }]);
    }));

  it("counts what came between the last word of a laptop and its new start", () =>
    inWorld(async (w) => {
      const { d, id: first } = await down(w);
      moved(d, "mac", first, "moving", 10 * GB);
      // It was killed half a minute later, two gigabytes on: it knows of no transfer, and has them on its disk.
      tellRoom(d, "mac", REACH);
      await settle();
      const [second] = ids(d);
      expect(second).not.toBe(first);
      expect(out(d, w)).toBe(10 * GB);
      moved(d, "mac", second!, "moving", 0, { left: SIZE }); // it has not looked yet
      expect(out(d, w)).toBe(10 * GB);
      moved(d, "mac", second!, "moving", 0, { left: 28 * GB });
      expect(out(d, w)).toBe(12 * GB);
      moved(d, "mac", second!, "moving", 8 * GB, { left: 20 * GB });
      moved(d, "mac", second!, "placed", 28 * GB, { left: 0 });
      expect(out(d, w)).toBe(SIZE);
    }));

  it("counts what came in evenings after which the hub slept and the laptop was shut down", () =>
    inWorld(async (w) => {
      let { d, id: first } = await down(w);
      for (let came = 4 * GB; came < SIZE; came += 4 * GB) {
        moved(d, "mac", first, "moving", 1 * GB, { left: SIZE - came + 3 * GB });
        expect(out(d, w)).toBe(came - 3 * GB); // with all of the evening before
        w.t += DEFAULTS.dataProgressMs;
        moved(d, "mac", first, "moving", 4 * GB, { left: SIZE - came }); // less than what is worth a row of its own
        d = new Desk(w);
        tellRoom(d, "gpu", { transfers: [first] });
        w.t += 12 * 60 * MIN;
        tellRoom(d, "mac", REACH);
        await settle();
        later(w);
        [first] = ids(d) as [string];
      }
    }));

  it("counts it also when all was there already, and after a new start of the hub", () =>
    inWorld(async (w) => {
      let { d, id: first } = await down(w);
      moved(d, "mac", first, "failed", 10 * GB, { code: "unavailable" });
      d = new Desk(w);
      w.answer = async (to) => (to === "mac" ? { whole: true } : {});
      w.t += 60 * MIN;
      d.tick();
      await settle();
      expect(out(d, w)).toBe(SIZE);
    }));

  it("counts the last word of a laptop that was told to stop", () =>
    inWorld(async (w) => {
      const { d, id: first } = await down(w);
      moved(d, "mac", first, "moving", 10 * GB);
      say(d, "mac", big("train/model.pt", 1, "m2"));
      tellRoom(d, "gpu"); // the server gave it up
      expect(ids(d)).not.toContain(first);
      moved(d, "mac", first, "failed", 11 * GB, { code: "unavailable" });
      expect(out(d, w)).toBe(11 * GB);
      later(w);
      expect(out(new Desk(w), w)).toBe(11 * GB);
    }));

  it("saves the count when the laptop goes away", () =>
    inWorld(async (w) => {
      const { d, id: first } = await down(w);
      moved(d, "mac", first, "moving", 0);
      moved(d, "mac", first, "moving", 3 * GB);
      expect(out(new Desk(w), w)).toBe(0);
      w.device("mac").online = false;
      d.changed();
      expect(out(new Desk(w), w)).toBe(3 * GB);
      w.db.takeRowsWritten();
      d.changed();
      expect(w.db.takeRowsWritten()).toBe(0);
    }));

  it("nothing more leaves after the limit but what the owner asks for, and his word is told", () =>
    inWorld(async (w) => {
      const { d, id: first } = await down(w);
      moved(d, "mac", first, "placed", DEFAULTS.dataAutoOutboundMonthlyBytes);
      w.take("data.transfer");
      say(d, "gpu", big("train/next.pt", 0, "m2"));
      await settle();
      expect(d.view(SPACE).lines.find((l) => l.path === "train/next.pt")!.coming).toEqual([expect.objectContaining({ why: "month_limit" })]);
      d.bring(null, { spaceId: SPACE, path: "train/next.pt", deviceId: DEVICES.mac });
      await settle();
      expect(w.take("data.transfer").map((s) => [s.to, s.msg["asked"], s.msg["background"]])).toEqual([["gpu", true, false], ["mac", true, false]]);
    }));
});

describe("what it costs", () => {
  async function rows(w: World, start: (w: World) => Promise<{ d: Desk; id: string }>, to: Name): Promise<{ rows: number; alarms: number }> {
    const { d, id: first } = await start(w);
    w.db.takeRowsWritten();
    w.wakes = 0;
    const from: Name = to === "mac" ? "gpu" : "mac";
    // 40 GB at 20 MB/s: a word each 30 seconds, and the disk's room as often.
    for (let bytes = 0.6 * GB; bytes < SIZE; bytes += 0.6 * GB) {
      w.t += DEFAULTS.dataProgressMs;
      moved(d, to, first, "moving", bytes);
      tellRoom(d, to, { ...(to === "mac" ? REACH : {}), transfers: [first], disks: [{ spaceIds: [SPACE], free: 900 * GB - bytes, total: 1000 * GB, reserve: 50 * GB, promised: SIZE - bytes, trash: 0, yields: 0 }] });
      if (w.wake !== null && w.wake <= w.t) d.tick();
    }
    moved(d, to, first, "whole", SIZE);
    moved(d, to, first, "placed", SIZE);
    expect(d.records.holders(SPACE, d.view(SPACE).lines[0]!.path)).toEqual({ [DEVICES[from]]: 1, [DEVICES[to]]: 1 });
    // The row of the start was written before the count began.
    return { rows: w.db.takeRowsWritten() + 1, alarms: w.wakes };
  }

  it("40 GB to a server and 40 GB home are fewer than 20 rows each", () =>
    inWorld(async (w) => {
      const there = await rows(w, up, "gpu");
      const back = await inWorld((other) => rows(other, down, "mac"));
      console.log(`rows of 40 GB: to a server ${JSON.stringify(there)}, home ${JSON.stringify(back)}`);
      expect(there.rows).toBeLessThan(20);
      expect(back.rows).toBeLessThan(20);
    }));

  it("a job that writes and writes makes no plan by the room that it takes, unless something waits for room", () =>
    inWorld(async (w) => {
      await start(w);
      let plans = 0;
      const desk = () => new Desk(w, { plan: (input) => (plans++, planner(input)) });
      let d = desk();
      d.changed();
      const room = (free: number) => ({ busy: [{ spaceId: SPACE, root: "train" }], disks: [{ spaceIds: [SPACE], free: free * GB, total: 1000 * GB, reserve: 50 * GB, promised: 0, trash: 0, yields: 0 }] });
      tellRoom(d, "gpu", room(900));
      plans = 0;
      for (let free = 899; free > 80; free -= 100) {
        d = desk(); // it slept meanwhile
        tellRoom(d, "gpu", room(free));
      }
      expect(plans).toBe(0);
      tellRoom(d, "gpu", room(60));
      say(d, "mac", big("train/corpus.bin", 0, "m1"));
      await settle();
      expect(ids(d)).toEqual([]);
      d = desk();
      plans = 0;
      tellRoom(d, "gpu", room(500));
      await settle();
      expect([plans > 0, ids(d).length]).toEqual([true, 1]);
      plans = 0;
      tellRoom(desk(), "gpu", { ...room(490), transfers: [] });
      expect(plans).toBe(0);
    }));

  it("small results of a project that works take their part of its day", () =>
    inWorld(async (w) => {
      const d = await start(w);
      tellRoom(d, "gpu", { busy: [{ spaceId: SPACE, root: "train" }] });
      const size = 60e6;
      let home = 0;
      for (let n = 0; n < 144; n++) {
        say(d, "gpu", put("train/runs/last.pt", n, `v${n}`, { size }));
        await settle();
        for (const t of ids(d)) {
          moved(d, "mac", t, "placed", size, { left: 0 });
          home += size;
        }
        w.t += 5 * MIN;
      }
      // Half a day with a version every five minutes: the share, and what of it grew again.
      expect(home / DEFAULTS.dataResultsDayBytes).toBeGreaterThan(1.3);
      expect(home / DEFAULTS.dataResultsDayBytes).toBeLessThan(1.5);
      expect(d.view(SPACE).lines[0]!.coming).toEqual([expect.objectContaining({ why: "paced" })]);
      tellRoom(d, "gpu");
      await settle();
      expect(ids(d)).toHaveLength(1);
    }));

  it("a file that comes within seconds costs one row, and many of them one more for the month", () =>
    inWorld(async (w) => {
      const d = await start(w);
      say(d, "gpu", ...Array.from({ length: 50 }, (_, i) => put(`train/log-${i}.bin`, 0, `m${i}`, { size: 2e6 })));
      w.db.takeRowsWritten();
      for (let i = 0; i < 50; i++) {
        await settle();
        w.t += 50;
        moved(d, "mac", ids(d)[0]!, "placed", 2e6, { left: 0 });
      }
      expect(ids(d)).toEqual([]);
      later(w);
      expect(w.db.takeRowsWritten()).toBe(51);
      expect(d.transfers.sent(DEVICES.gpu, w.t)).toBe(1e8);
      expect(w.db.all("SELECT bytes FROM data_out")).toEqual([{ bytes: 1e8 }]);
    }));

  it("an idle day writes nothing and asks for no alarm", () =>
    inWorld(async (w) => {
      const { d, id: first } = await up(w);
      moved(d, "gpu", first, "placed", SIZE);
      await settle();
      later(w);
      w.t = w.wake === null ? w.t : Math.max(w.t, w.wake);
      d.tick();
      w.db.takeRowsWritten();
      w.wakes = 0;
      const held = [{ path: "train/corpus.bin", version: 1, word: "m1" }];
      for (let hour = 0; hour < 24; hour++) {
        w.t += 60 * MIN;
        const now = new Desk(w); // it slept meanwhile
        for (const by of ["mac", "gpu"] as const) {
          tellRoom(now, by, by === "mac" ? REACH : {});
          expect(holds(now, by, held)).toEqual({ more: false });
        }
        now.changed();
        await settle();
      }
      expect([w.db.takeRowsWritten(), w.wakes]).toEqual([0, 0]);
      expect(w.take("data.cancel")).toEqual([]);
    }));

  it("a plan of 50,000 data sets", () =>
    inWorld(async (w) => {
      const d = await start(w);
      // One transaction: 50,000 of them wait for the disk of a busy computer.
      w.db.tx(() => {
        for (let i = 0; i < 50_000; i += 100) d.records.say(DEVICES.mac, { changes: Array.from({ length: 100 }, (_, k) => put(`notes/${i + k}/embeddings.npy`, 0, `${i + k}`, { size: 2e6 })) });
      });
      const fresh = new Desk(w);
      const times = [0, 1, 2].map(() => {
        const at = performance.now();
        fresh.changed();
        return Math.round(performance.now() - at);
      });
      const at = performance.now();
      expect(fresh.view(SPACE)).toMatchObject({ more: true });
      console.log(`50,000 data sets: the first plan ${times[0]} ms with the reading, then ${times.slice(1)} ms, the view ${Math.round(performance.now() - at)} ms`);
      expect(fresh.view(SPACE).lines).toHaveLength(DEFAULTS.dataViewMax);
    }));
});

describe("a day whose free rows are spent", () => {
  /** The rest of the day is for sessions and files. */
  const reserve = (w: World) => {
    const resetAt = w.t + 60 * MIN;
    w.checkReserve = () => {
      throw new FilesError("platform_quota_exceeded", "the rest of the day is for sessions and files", { resetAt });
    };
    return resetAt;
  };

  it("starts nothing more until the next day, and says so where a device waits for the answer", () =>
    inWorld(async (w) => {
      const d = await start(w);
      say(d, "mac", big("train/corpus.bin", 0, "m1", 1));
      await settle();
      later(w);
      const first = ids(d)[0]!;
      const restore = spendRows(w, 0);
      reserve(w);
      const before = tables(w);
      expect(() => moved(d, "gpu", first, "placed", SIZE)).toThrowError(expect.objectContaining({ code: "platform_quota_exceeded" }));
      expect(say(d, "mac", put("x", 0, "x"))).toEqual({ answers: [{ error: { code: "platform_quota_exceeded", message: expect.any(String) } }] });
      expect(tables(w)).toBe(before);
      tellRoom(d, "gpu"); // it says no more of the transfer
      await settle();
      w.take("data.transfer");
      w.take("data.cancel");
      for (let i = 0; i < 5; i++) {
        w.t += MIN;
        d.changed();
        await settle();
      }
      expect(w.take("data.transfer")).toEqual([]);
      restore();
      w.checkReserve = () => {};
      w.t += 60 * MIN;
      d.tick();
      await settle();
      const second = w.take("data.transfer").map((s) => s.msg["transfer"].transferId)[0];
      later(w);
      // The first one's row could not go. A hub that starts anew finds it, and the next report ends it.
      expect(saved(w).sort()).toEqual([first, second].sort());
      const anew = new Desk(w);
      tellRoom(anew, "gpu", { transfers: [second] });
      expect([ids(anew), saved(w)]).toEqual([[second], [second]]);
    }));

  it("starts nothing once only the reserve is left, and goes on the next day", () =>
    inWorld(async (w) => {
      const d = await start(w);
      say(d, "mac", big("train/corpus.bin", 0, "m1"));
      const resetAt = reserve(w);
      await settle();
      expect(w.take("data.transfer")).toHaveLength(2); // it began before
      moved(d, "gpu", ids(d)[0]!, "failed", 0, { code: "unavailable" });
      w.t += MIN;
      d.tick();
      holds(d, "mac", [{ path: "train/corpus.bin", version: 1, word: "m1" }]);
      await settle();
      expect([w.take("data.transfer"), ids(d)]).toEqual([[], []]);
      expect(w.wake).toBe(resetAt);
      w.checkReserve = () => {};
      w.t = resetAt;
      d.tick();
      await settle();
      expect(w.take("data.transfer")).toHaveLength(2);
    }));
});

describe("what is there no more", () => {
  it("a removed server: the other side stops, and nothing of it is left but its name in the records", () =>
    inWorld(async (w) => {
      const { d } = await down(w);
      w.list.splice(w.list.findIndex((x) => x.deviceId === DEVICES.gpu), 1);
      d.forgetDevice(DEVICES.gpu);
      expect(w.take("data.cancel").map((s) => s.to)).toEqual(["mac"]);
      expect(ids(d)).toEqual([]);
      expect(w.db.all("SELECT device FROM data_device WHERE device = ? UNION ALL SELECT device FROM data_out WHERE device = ?", DEVICES.gpu, DEVICES.gpu)).toEqual([]);
      expect(d.view(SPACE).lines).toEqual([expect.objectContaining({ path: "train/model.pt", on: [] })]);
      expect(d.records.get(SPACE, "train/model.pt")!.set.home).toBe(DEVICES.gpu);
    }));

  it("a removed workspace: its transfers end, and no row of it is left", () =>
    inWorld(async (w) => {
      const { d } = await up(w);
      d.bring(null, { spaceId: SPACE, path: "train/corpus.bin", deviceId: DEVICES.gpu });
      await settle();
      w.take("data.cancel");
      for (const x of w.list) x.spaces = [];
      d.forgetSpace(SPACE);
      expect(w.take("data.cancel").map((s) => s.to).sort()).toEqual(["gpu", "mac"]);
      d.changed();
      later(w);
      expect(w.db.all("SELECT space FROM data_page UNION ALL SELECT space FROM data_log UNION ALL SELECT space FROM data_want UNION ALL SELECT id FROM data_move")).toEqual([]);
      expect(d.transfers.facts().asks).toEqual([]);
    }));
});

describe("the page", () => {
  it("says what moves and how long it takes, and hears of its progress at most every 30 seconds, and of its end at once", () =>
    inWorld(async (w) => {
      const { d, id: first } = await up(w);
      expect(d.view(SPACE)).toEqual({ spaceId: SPACE, lines: [{ path: "train/corpus.bin", size: SIZE, on: [DEVICES.mac], coming: [{ to: DEVICES.gpu, state: "moving", left: SIZE, device: DEVICES.mac }] }], ways: [DEVICES.gpu] });
      moved(d, "gpu", first, "moving", 1 * GB);
      const seen = w.views.length;
      for (let i = 0; i < 9; i++) {
        w.t += 10_000;
        moved(d, "gpu", first, "moving", (2 + i) * GB);
      }
      expect(w.views.length - seen).toBe(3);
      expect(d.view(SPACE).lines[0]!.coming).toEqual([{ to: DEVICES.gpu, state: "moving", left: 30 * GB, secondsLeft: 300, device: DEVICES.mac }]);
      w.t += DEFAULTS.dataPlanEveryMs;
      const before = w.views.length;
      moved(d, "gpu", first, "placed", SIZE);
      expect(w.views.length - before).toBe(1);
      expect(d.view(SPACE).lines).toEqual([{ path: "train/corpus.bin", size: SIZE, on: [DEVICES.gpu, DEVICES.mac].sort(), coming: [] }]);
    }));

  it("says at once that a laptop sleeps, and goes on with its speed from the wake", () =>
    inWorld(async (w) => {
      const { d, id: first } = await up(w);
      const word = (bytes: number) => {
        w.t += 10_000;
        moved(d, "gpu", first, "moving", bytes);
      };
      for (let i = 1; i <= 6; i++) word(i * GB); // 100 MB/s
      const seen = w.views.length;
      w.t += DEFAULTS.dataPlanEveryMs;
      w.device("mac").online = false;
      d.changed();
      expect(w.views.length - seen).toBe(1);
      expect(d.view(SPACE).lines[0]!.coming).toEqual([{ to: DEVICES.gpu, state: "waits", left: 34 * GB, why: "asleep", device: DEVICES.mac }]);
      w.t += 4 * MIN;
      Object.assign(w.device("mac"), { online: true, since: w.t });
      d.changed();
      expect(d.view(SPACE).lines[0]!.coming).toEqual([{ to: DEVICES.gpu, state: "moving", left: 34 * GB, device: DEVICES.mac }]);
      word(7 * GB);
      word(8 * GB);
      expect(d.view(SPACE).lines[0]!.coming).toEqual([{ to: DEVICES.gpu, state: "moving", left: 32 * GB, secondsLeft: 320, device: DEVICES.mac }]);
    }));

  it("hears of a transfer that ended because its receiver says nothing", () =>
    inWorld(async (w) => {
      const { d } = await up(w);
      const seen = w.views.length;
      w.t += DEFAULTS.dataStandstillMs;
      d.tick();
      expect(ids(d)).toEqual([]);
      expect(w.views.length - seen).toBe(1);
    }));

  it("names the last device that had a file, once that one is removed, and takes the line away when the owner says so", () =>
    inWorld(async (w) => {
      const { d, id: first } = await down(w);
      const at = { spaceId: SPACE, path: "train/model.pt" };
      expect(() => d.forget(at)).toThrowError(expect.objectContaining({ code: "conflict" }));
      expect(w.t).toBeGreaterThan(0);
      w.list.splice(w.list.findIndex((x) => x.name === "gpu"), 1);
      d.forgetDevice(DEVICES.gpu);
      expect(ids(d)).not.toContain(first);
      expect(d.view(SPACE).lines).toEqual([{ path: "train/model.pt", size: SIZE, on: [], coming: [], wasOn: "gpu" }]);
      expect(() => d.forget({ spaceId: SPACE, path: "train/other.pt" })).toThrowError(expect.objectContaining({ code: "not_found" }));
      w.take("data.changed");
      d.forget(at);
      expect(d.view(SPACE).lines).toEqual([]);
      expect(w.take("data.changed")).toEqual([]);
      // Who finds it again on a disk says it, and it is there as before.
      expect((say(d, "mac", big("train/model.pt", 0, "m1")) as DataSaid).answers[0]!.set).toMatchObject({ version: 3, home: DEVICES.mac });
    }));

  it("a line that is taken away leaves the small file from before it an ordinary one", () =>
    inWorld(async (w) => {
      const d = await start(w);
      w.entries.set("train/model.pt", 4);
      say(d, "gpu", put("train/model.pt", 0, "m1", { size: SIZE, entry: { version: 4, same: true } }));
      await settle();
      w.list.splice(w.list.findIndex((x) => x.name === "gpu"), 1);
      d.forgetDevice(DEVICES.gpu);
      expect(d.marked(SPACE, ["train/model.pt"]).size).toBe(1);
      w.take("data.changed");
      d.forget({ spaceId: SPACE, path: "train/model.pt" });
      expect(d.marked(SPACE, ["train/model.pt"]).size).toBe(0);
      expect(w.take("data.changed").map((s) => [s.to, s.msg["sets"][0].set.entry])).toEqual([["mac", 4]]);
    }));
});

describe("what only one device has", () => {
  const of = (d: Desk, by: Name = "gpu") => onDataMessage(d, DEVICES[by], { type: "data.only" });
  const file = (path: string, size: number, more: object = {}) => ({ spaceId: SPACE, path, size, ...more });

  it("comes, or says why not, or that nobody asked for it", () =>
    inWorld(async (w) => {
      const { d, id: first } = await down(w);
      say(d, "gpu", put("train/data/made.bin", 0, "d", { size: 5 * GB }), put("train/next.pt", 0, "n", { size: 6 * GB }));
      expect(of(d)).toEqual({ files: [file("train/model.pt", SIZE, { coming: true }), file("train/next.pt", 6 * GB, { coming: true }), file("train/data/made.bin", 5 * GB)] });
      w.device("mac").online = false;
      d.changed();
      const sleeps = { why: "asleep", device: DEVICES.mac };
      expect(of(d)).toEqual({ files: [file("train/model.pt", SIZE, sleeps), file("train/next.pt", 6 * GB, sleeps), file("train/data/made.bin", 5 * GB)] });
      w.device("mac").online = true;
      d.changed();
      moved(d, "mac", first, "placed", SIZE);
      await settle();
      expect(of(d)).toMatchObject({ files: [{ path: "train/next.pt", coming: true }, { path: "train/data/made.bin" }] });
      expect(of(d, "mac")).toEqual({ files: [] });
    }));

  it("is worked out anew for what was said a moment ago", () =>
    inWorld(async (w) => {
      const d = await start(w);
      w.planSoon = () => {}; // the second between two plans
      say(d, "gpu", big("train/model.pt", 0, "m1"));
      expect(of(d)).toEqual({ files: [file("train/model.pt", SIZE, { coming: true })] });
    }));

  it("is not paced on a server that stops: its sessions have ended, so nothing works there", () =>
    inWorld(async (w) => {
      const d = await start(w);
      tellRoom(d, "gpu", { busy: [{ spaceId: SPACE, root: "train" }] });
      say(d, "gpu", put("train/runs/a.pt", 0, "a", { size: 6 * GB }), put("train/runs/b.pt", 0, "b", { size: 5 * GB }));
      await settle();
      expect(of(d)).toEqual({ files: [file("train/runs/a.pt", 6 * GB, { coming: true }), file("train/runs/b.pt", 5 * GB, { why: "paced", device: DEVICES.gpu })] });
      tellRoom(d, "gpu", { transfers: ids(d) });
      expect(of(d)).toMatchObject({ files: [{ coming: true }, { coming: true }] });
    }));
});

describe("a workspace that is paused on a device", () => {
  it("ends what runs there, says so, and goes on when it is resumed", () =>
    inWorld(async (w) => {
      const { d, id: first } = await up(w);
      tellRoom(d, "mac", { ...REACH, transfers: [first], paused: [SPACE, id("spc_", 9)] });
      await settle();
      expect(ids(d)).toEqual([]);
      expect(w.take("data.cancel").map((s) => s.to).sort()).toEqual(["gpu", "mac"]);
      expect(d.view(SPACE).lines[0]!.coming).toEqual([{ to: DEVICES.gpu, state: "waits", left: SIZE, why: "paused", device: DEVICES.mac }]);
      const anew = new Desk(w); // it slept
      tellRoom(anew, "mac", REACH);
      await settle();
      expect(ids(anew)).toHaveLength(1);
    }));

  it("the time that is left is known also when the hub sleeps between two words, and not by the hours that a laptop slept", () =>
    inWorld(async (w) => {
      const { id: first } = await up(w);
      const word = () => {
        const d = new Desk(w); // it forgot all since the last one
        moved(d, "gpu", first, "moving", (bytes += 1e4 * DEFAULTS.dataProgressMs)); // 10 MB/s, so 4,000 seconds in all
        return (d.view(SPACE).lines[0]!.coming[0] as { secondsLeft?: number }).secondsLeft;
      };
      let bytes = 1e4 * DEFAULTS.dataSaveAfterMs; // `up` waited so long for its row
      const left: (number | undefined)[] = [];
      for (let i = 0; i < 40; i++) {
        w.t += DEFAULTS.dataProgressMs;
        left.push(word());
      }
      for (const [i, n] of left.entries()) expect(Math.abs(n! - (4000 - 30 * (i + 1)))).toBeLessThan(30);
      w.t += 8 * 60 * MIN;
      expect(word()).toBeUndefined();
      w.t += DEFAULTS.dataProgressMs;
      expect(word()).toBeLessThan(4000);
    }));

  const people: Record<string, Principal> = {
    web: { kind: "web_session", id: id("wss_", 1), name: "phone", passkeyId: "p", sessionHash: "h" },
    laptop: { kind: "device", id: DEVICES.mac, name: "MacBook", deviceKind: "laptop" },
    server: { kind: "device", id: DEVICES.gpu, name: "gpu-box", deviceKind: "machine" },
    "app password": { kind: "app_password", id: id("apw_", 1), name: "Finder", spaces: null, readOnly: false },
  };
  /** A request as the hub answers it: its status, or the code of its error. */
  async function ask(d: Desk, who: string, method: string, path: string, body?: unknown): Promise<{ status: number | string; body?: any }> {
    const [pathname, search = ""] = path.split("?");
    const m = matchRoute(dataRoutes(d, (s) => s === SPACE), method, pathname!);
    if (m === null || !("route" in m)) return { status: 404 };
    const principal = people[who]!;
    try {
      checkAllowed(m.route.allow, principal);
      const req = { principal, params: m.params, query: Object.fromEntries(new URLSearchParams(search)), at: 0, cookies: [], call: { body } } as unknown as Req;
      return (await m.route.handler(req)) as { status: number; body?: unknown };
    } catch (err) {
      if (err instanceof FilesError) return { status: err.code };
      throw err;
    }
  }

  it("the two routes: who may ask for what", () =>
    inWorld(async (w) => {
      const d = await start(w);
      say(d, "mac", big("train/corpus.bin", 0, "m1"), put("other/a.bin", 0, "a"), put("other/b.bin", 0, "b"), put("taxes/c.bin", 0, "c"));
      await settle();
      const bring = (path: string, deviceId: string, spaceId = SPACE) => ({ spaceId, path, deviceId });
      expect((await ask(d, "web", "GET", `/v1/data?spaceId=${SPACE}`)).body).toEqual(d.view(SPACE));
      expect((await ask(d, "laptop", "GET", `/v1/data?spaceId=${SPACE}`)).status).toBe(200);
      expect((await ask(d, "server", "GET", `/v1/data?spaceId=${SPACE}`)).status).toBe("forbidden");
      expect((await ask(d, "app password", "GET", `/v1/data?spaceId=${SPACE}`)).status).toBe("forbidden");
      expect((await ask(d, "web", "GET", `/v1/data?spaceId=${id("spc_", 9)}`)).status).toBe("not_found");
      expect((await ask(d, "web", "GET", "/v1/data")).status).toBe("invalid_request");

      const post = (who: string, body: unknown) => ask(d, who, "POST", "/v1/data/bring", body);
      expect(await post("web", bring("other", DEVICES.gpu))).toEqual({ status: 200, body: { path: "other", size: 20, on: [DEVICES.mac], coming: [{ to: DEVICES.gpu, state: "waits", left: 20, device: DEVICES.mac }] } });
      expect((await post("server", bring("train/corpus.bin", DEVICES.gpu))).status).toBe(200);
      expect((await post("server", bring("train/none.bin", DEVICES.gpu))).status).toBe("not_found");
      expect((await post("server", bring("taxes/c.bin", DEVICES.gpu))).status).toBe("forbidden");
      expect((await post("server", bring("train/corpus.bin", DEVICES.mac))).status).toBe("forbidden");
      expect((await post("web", bring("nothing", DEVICES.gpu))).status).toBe("not_found");
      expect((await post("web", bring("other", id("dev_", 9)))).status).toBe("not_found");
      expect((await post("web", bring("other", DEVICES.gpu, id("spc_", 9)))).status).toBe("not_found");
      expect((await post("web", bring("../x", DEVICES.gpu))).status).toBe("invalid_request");
      w.device("box").capable = false;
      expect((await post("web", bring("other", DEVICES.box))).status).toBe("not_supported");
    }));

  it("what the owner asks for goes to a computer until it has it, and is then as any other copy", () =>
    inWorld(async (w) => {
      const d = await start(w);
      say(d, "gpu", put("train/data/a.bin", 0, "a"));
      await settle();
      expect(ids(d)).toEqual([]); // a server made it in an input folder
      d.bring(null, { spaceId: SPACE, path: "train/data", deviceId: DEVICES.mac });
      await settle();
      expect(ids(d)).toHaveLength(1);
      w.t += 1000;
      moved(d, "mac", ids(d)[0]!, "placed", 10);
      d.changed();
      expect(w.db.all("SELECT * FROM data_want")).toEqual([]);
      say(d, "gpu", put("train/data/b.bin", 0, "b"));
      await settle();
      expect(ids(d)).toEqual([]);
    }));

  it("what he brings to a server picks it for the project, and for no other", () =>
    inWorld(async (w) => {
      const d = await start(w);
      say(d, "mac", put("notes/taxes/data/a.bin", 0, "a"), put("notes/taxes/b.bin", 0, "b"), put("notes/c.bin", 0, "c"), put("top.bin", 0, "t"));
      await settle();
      expect(ids(d)).toEqual([]);
      for (const path of ["notes/taxes/data/a.bin", "top.bin"]) d.bring(null, { spaceId: SPACE, path, deviceId: DEVICES.gpu });
      expect(w.use.map((p) => p.root)).toEqual(["train", "notes/taxes"]);
      for (let i = 0; i < 3; i++) {
        await settle();
        w.t += 1000;
        moved(d, "gpu", ids(d)[0]!, "placed", 10);
      }
      await settle();
      expect(ids(d)).toEqual([]);
      expect(w.take("data.transfer").filter((s) => s.to === "gpu").map((s) => s.msg["transfer"].set.path).sort()).toEqual(["notes/taxes/b.bin", "notes/taxes/data/a.bin", "top.bin"]);
      // What came to it, it may change; beside it, it makes nothing.
      expect(say(d, "gpu", put("top.bin", 1, "t2"), put("other.bin", 0, "o"))).toMatchObject({ answers: [{ set: { version: 2 } }, { error: { code: "forbidden" } }] });
    }));

  it("a server that asks gets no more than its own projects, in front, and lifts nothing", () =>
    inWorld(async (w) => {
      const d = await start(w);
      w.use = [{ spaceId: SPACE, root: "all/train", on: [{ deviceId: DEVICES.gpu, running: false }] }, { spaceId: SPACE, root: "all/other", on: [] }];
      say(d, "mac", big("all/train/a.bin", 0, "a"), big("all/other/b.bin", 0, "b"));
      await settle();
      const [background] = w.take("data.transfer");
      expect([background!.msg["background"], background!.msg["asked"]]).toEqual([true, undefined]);
      const line = d.bring(DEVICES.gpu, { spaceId: SPACE, path: "all", deviceId: DEVICES.gpu });
      expect([line.path, line.size]).toEqual(["all", SIZE]);
      await settle();
      expect(w.take("data.transfer").map((s) => [s.to, s.msg["transfer"].set.path, s.msg["background"], s.msg["asked"]])).toEqual([["gpu", "all/train/a.bin", false, undefined], ["mac", "all/train/a.bin", false, undefined]]);
      tellRoom(d, "mac", { ...REACH, costly: true, transfers: ids(d) });
      expect(ids(d)).toEqual([]);
      expect(d.view(SPACE).lines.map((l) => [l.path, ...l.coming.map((c) => (c.state === "waits" ? c.why : c.state))])).toEqual([["all/other/b.bin"], ["all/train/a.bin", "costly"]]);
      // The owner's own wish is another one, and does what the server's cannot.
      d.bring(null, { spaceId: SPACE, path: "all", deviceId: DEVICES.gpu });
      expect(w.db.one("SELECT count(*) AS n FROM data_want")).toEqual({ n: 2 });
      await settle();
      expect(w.take("data.transfer").map((s) => s.msg["asked"])).toEqual([true, true]);
      d.bring(DEVICES.gpu, { spaceId: SPACE, path: "all", deviceId: DEVICES.gpu });
      expect(new Desk(w).transfers.facts().asks.filter((a) => a.owner)).toHaveLength(2);
    }));

  it("the owner asks for what is on its way already: it is told again, once", () =>
    inWorld(async (w) => {
      const { d, id: first } = await up(w);
      moved(d, "gpu", first, "moving", 10 * GB);
      w.take("data.transfer");
      d.bring(null, { spaceId: SPACE, path: "train/corpus.bin", deviceId: DEVICES.gpu });
      await settle();
      expect(w.take("data.cancel").map((s) => [s.to, s.msg["transferId"]]).sort()).toEqual([["gpu", first], ["mac", first]]);
      expect(w.take("data.transfer").map((s) => s.msg["asked"])).toEqual([true, true]);
      expect(d.view(SPACE).lines[0]!.coming).toEqual([{ to: DEVICES.gpu, state: "moving", left: 30 * GB, device: DEVICES.mac }]);
      d.changed();
      await settle();
      expect([w.take("data.transfer"), w.take("data.cancel")]).toEqual([[], []]);
    }));

  it("a tap tries again what failed", () =>
    inWorld(async (w) => {
      const { d, id: first } = await up(w);
      moved(d, "gpu", first, "failed", 0, { code: "unavailable" });
      await settle();
      expect(ids(d)).toEqual([]);
      w.t += 1000;
      d.bring(null, { spaceId: SPACE, path: "train/corpus.bin", deviceId: DEVICES.gpu });
      await settle();
      expect(ids(d)).toHaveLength(1);
    }));

  it("the owner's yes to many deletes reaches the others", () =>
    inWorld(async (w) => {
      const { d, id: first } = await up(w);
      moved(d, "gpu", first, "placed", SIZE);
      const pack = (over: object) => ({ kind: "pack", ...over });
      say(d, "mac", put("train/photos", 0, "p", pack({ files: 500 })));
      await settle();
      moved(d, "gpu", ids(d)[0]!, "placed", 10);
      say(d, "mac", gone("delete", "train/photos", 1, pack({})));
      expect(w.take("data.changed")).toEqual([]);
      const [guard] = d.guards([]);
      expect(d.resolve(guard!.confirmationId, true).state).toBe("confirmed");
      expect(w.take("data.changed").map((s) => [s.to, s.msg["sets"][0].set.path])).toEqual([["gpu", "train/photos"]]);
      expect(d.guards([])).toEqual([]);
      expect(manifest("p")).toMatch(/^[0-9a-f]{64}$/);
    }));

  it("refuses a message that it does not know", () =>
    inWorld(async (w) => {
      const d = await start(w);
      expect(() => onDataMessage(d, DEVICES.mac, { type: "data.else" })).toThrowError(expect.objectContaining({ code: "invalid_request" }));
      for (const bad of [{ disks: "x" }, { reach: [{}] }, { busy: [{ spaceId: SPACE, root: "../x" }] }, { costly: "yes" }, { transfers: undefined }]) {
        expect(() => tellRoom(d, "mac", bad as never)).toThrowError(expect.objectContaining({ code: "invalid_request" }));
      }
    }));
});
