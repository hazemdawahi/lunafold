// What a device lacks of a project for a start there, and which results of a start have not come home yet (data-moves.md §8.1),
// on the real records and the real planner. The route through the whole hub is in job-start.test.ts.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULTS, FREE_PLAN_DEFAULTS, type DataReport } from "../../contracts/ts/src/index.ts";
import { FilesError } from "../../contracts/ts/src/files-service.ts";
import { dataRoutes, Desk } from "../src/control/data/messages.ts";
import { checkAllowed, matchRoute, type Req } from "../src/control/http.ts";
import type { Principal } from "../src/control/types.ts";
import { DEVICES, GB, gone, HEAD, id, inWorld, move, put, report, SPACE, type Name, type World } from "./helpers/data.ts";
import { expectFits } from "./helpers/schema.ts";

const HOUR = 3_600_000;
/** config.md §9: what a free router passes on in a day, about 15.7 GB. */
const DAY_BYTES = ((FREE_PLAN_DEFAULTS.doRequestsPerDay * DEFAULTS.forwardDaySharePercent) / 100) * DEFAULTS.tunnelMessageMaxBytes;

beforeEach(() => void vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] }));
afterEach(() => void vi.useRealTimers());

const settle = async () => {
  for (let i = 0; i < 20; i++) await Promise.resolve();
};
const file = (path: string, word: string, size = GB, over: Record<string, unknown> = {}) => put(path, 0, word, { size, ...over });
function say(d: Desk, by: Name, ...changes: unknown[]): void {
  for (const a of d.say(DEVICES[by], { changes }).answers) expect(a.error).toBeUndefined();
}
const ask = (d: Desk, by: Name, on?: Name, cwd = "train") => {
  const said = d.missing(DEVICES[by], { spaceId: SPACE, cwd, ...(on !== undefined && { on: DEVICES[on] }) });
  expectFits(said, "DataMissing", "data-moves.json");
  const { seq, ...rest } = said;
  expect(seq).toBe(HEAD);
  return rest;
};
const NOTHING = { files: 0, bytes: 0 };

/** The Mac asked the Air an hour ago for a command in `train`. Both pass big files on; the Mac reaches gpu, and nobody box. */
async function world(w: World, options: ConstructorParameters<typeof Desk>[1] = {}, reports: Partial<Record<Name, Partial<DataReport>>> = {}): Promise<Desk> {
  w.device("mac").relay = w.device("air").relay = true;
  w.use = [{ spaceId: SPACE, root: "train", on: [] }, { spaceId: SPACE, root: "other", on: [] }];
  w.rows = [{ spaceId: SPACE, root: "train", device: DEVICES.air, by: DEVICES.mac, since: w.t - HOUR }];
  const d = new Desk(w, options);
  for (const n of ["mac", "air", "gpu", "box"] as const) d.report(DEVICES[n], report({ ...(n === "mac" && { reach: [{ deviceId: DEVICES.gpu, ownNetwork: false }] }), ...reports[n] }));
  await settle();
  return d;
}
/** The owner picked servers for the project `train`. Only then they say what they have of it. */
function picks(w: World, ...names: Name[]): void {
  w.use[0]!.on = names.map((n) => ({ deviceId: DEVICES[n], running: false }));
}
/** The Mac asked a server too, which gets the files of the project from then on. */
function starts(w: World, n: Name): void {
  w.rows.push({ ...w.rows[0]!, device: DEVICES[n] });
  picks(w, n);
}
/** `by` said a file at a time from before now. */
function saidAt(w: World, d: Desk, ago: number, by: Name, ...changes: unknown[]): void {
  const { t } = w;
  w.t = t - ago;
  say(d, by, ...changes);
  w.t = t;
}

describe("what is missing for a start", () => {
  it("is what the device has not of the project, as said a moment ago and with no plan in between", () =>
    inWorld(async (w) => {
      const d = await world(w);
      expect(ask(d, "air")).toEqual(NOTHING);
      const plans = vi.fn();
      w.planSoon = plans;
      say(d, "mac", file("train/data/a.bin", "a", 2 * GB), file("train/data/b.bin", "b"), file("other/data/c.bin", "c"), file("train/lib.bin", "l"));
      expect(plans).toHaveBeenCalled();
      expect(ask(d, "air")).toEqual({ files: 3, bytes: 4 * GB, folder: "train/data", from: DEVICES.mac });
      expect(ask(d, "air", undefined, "train/src/deep")).toMatchObject({ files: 3 });
      expect(ask(d, "air", undefined, "other")).toMatchObject({ files: 1, folder: "other/data" });
      expect(ask(d, "mac")).toEqual(NOTHING);
      say(d, "air", file("train/data/b.bin", "b"), file("train/lib.bin", "l"));
      expect(ask(d, "air")).toMatchObject({ files: 1, bytes: 2 * GB });
    }));

  it("counts no deleted file, no conflict copy and nothing that the device deleted itself, but a new version of that", () =>
    inWorld(async (w) => {
      const d = await world(w);
      w.use[0]!.on = [{ deviceId: DEVICES.gpu, running: true }];
      say(d, "mac", file("train/a.bin", "a"), file("train/b.bin", "b"), file("train/c.conflict.bin", "c", GB, { conflictOf: { path: "train/c.bin", deviceName: "MacBook", at: w.t } }));
      w.pick(DEVICES.gpu, SPACE, "train");
      say(d, "gpu", file("train/b.bin", "b"));
      expect(ask(d, "gpu")).toMatchObject({ files: 1 });
      say(d, "mac", gone("delete", "train/a.bin", 1));
      expect(ask(d, "gpu")).toEqual(NOTHING);
      say(d, "gpu", gone("delete", "train/b.bin", 1));
      expect(ask(d, "gpu")).toEqual(NOTHING);
      say(d, "mac", put("train/b.bin", 1, "b2", { size: 3 * GB }));
      expect(ask(d, "gpu")).toMatchObject({ files: 1, bytes: 3 * GB });
    }));

  it("has an input folder that another server made, and an older version", () =>
    inWorld(async (w) => {
      const reach = [DEVICES.gpu, DEVICES.box].map((deviceId) => ({ deviceId, ownNetwork: false }));
      const d = await world(w, {}, { mac: { reach } }); // a new version from a server that nobody reaches waits there
      picks(w, "gpu", "box");
      say(d, "box", file("train/data/made.bin", "m"));
      expect(ask(d, "gpu")).toMatchObject({ files: 1, bytes: GB, folder: "train/data", from: DEVICES.box });
      say(d, "gpu", file("train/data/made.bin", "m"));
      expect(ask(d, "gpu")).toEqual(NOTHING);
      say(d, "box", put("train/data/made.bin", 1, "m2", { size: 2 * GB }));
      expect(ask(d, "gpu")).toMatchObject({ files: 1, bytes: 2 * GB });
    }));

  it("has a file that only has to get its new name there, with no byte to come", () =>
    inWorld(async (w) => {
      const d = await world(w);
      say(d, "mac", file("train/old.bin", "a"));
      say(d, "air", file("train/old.bin", "a"));
      say(d, "mac", move("train/old.bin", "train/new.bin", 1, "a", { size: GB }));
      expect(ask(d, "air")).toMatchObject({ files: 1, bytes: 0, folder: "train/new.bin" });
      say(d, "air", put("train/new.bin", 2, "a", { size: GB }));
      expect(ask(d, "air")).toEqual(NOTHING);
    }));

  it("counts of what moves only what is still to come, and says no reason", () =>
    inWorld(async (w) => {
      const d = await world(w);
      say(d, "mac", file("train/data/a.bin", "a", 10 * GB));
      await settle();
      const { transfer } = w.take("data.transfer").find((o) => o.to === "air")!.msg as { transfer: { transferId: string } };
      d.moved(DEVICES.air, { transferId: transfer.transferId, state: "moving", pieces: 1, bytes: 4 * GB, left: 6 * GB });
      expect(ask(d, "air")).toEqual({ files: 1, bytes: 6 * GB, folder: "train/data", from: DEVICES.mac });
    }));

  // On a disk without clones the only copy of what the hub knows is the very file that SQLite writes into.
  it("counts a database that a program has open on the computer that asked only while its older version can come", () =>
    inWorld(async (w) => {
      const [db, set] = ["train/data/app.db", "train/data/set.bin"];
      const d = await world(w);
      say(d, "mac", file(db, "yesterday"), file(set, "s"));
      const transfer = (path: string) => w.take("data.transfer").map((o) => o.msg as { transfer: { transferId: string; set: { path: string } } }).findLast((m) => m.transfer.set.path === path)!.transfer.transferId;
      const fails = async (path: string) => {
        d.moved(DEVICES.mac, { transferId: transfer(path), state: "failed", code: "conflict", pieces: 0, bytes: 0, left: GB });
        await settle();
      };
      await settle();
      const opened = (...paths: string[]) => { d.records.opened(SPACE, DEVICES.mac, paths, () => true); };
      opened(db, "train/nowhere.db");
      expect(ask(d, "air")).toMatchObject({ files: 2 });
      await fails(db);
      expect(ask(d, "air")).toEqual({ files: 1, bytes: GB, folder: "train/data", from: DEVICES.mac });
      say(d, "air", file(set, "s"));
      expect(ask(d, "air")).toEqual(NOTHING);
      // The next start from there finds it closed: it is waited for like any file.
      opened();
      expect(ask(d, "air")).toMatchObject({ files: 1, bytes: GB });
      opened(db);
      expect(ask(d, "air")).toEqual(NOTHING);
      // Its program closed it, so there is a whole version again. That one is waited for, also after a try that failed.
      say(d, "mac", put(db, 1, "today", { size: GB }));
      expect(ask(d, "air")).toMatchObject({ files: 1, bytes: GB });
      await settle();
      await fails(db);
      expect(ask(d, "air")).toMatchObject({ files: 1, bytes: GB });
    }));

  it("makes a plan at the first question of a start, so its room is the one that a start has", () =>
    inWorld(async (w) => {
      const waits = new Set<string>();
      const asks = (device: string, _space: string, root: string) => {
        const first = !waits.has(device);
        waits.add(device);
        w.use[0]!.on = [{ deviceId: device, running: true, waits: true }];
        expect(root).toBe("train");
        return first;
      };
      // 40 GB fit beside the reserve, but not into the share that comes by itself.
      const disk = { spaceIds: [SPACE], free: 100 * GB, total: 1000 * GB, reserve: 10 * GB, promised: 0, trash: 0, yields: 0 };
      const d = await world(w, { asks }, { air: { disks: [disk] } });
      say(d, "mac", file("train/data/a.bin", "a", 85 * GB));
      await settle();
      expect(d.transfers.waits).toMatchObject([{ why: "no_room" }]);
      const run = vi.spyOn(d.transfers, "run");
      expect(ask(d, "air")).toEqual({ files: 1, bytes: 85 * GB, folder: "train/data", from: DEVICES.mac });
      expect(ask(d, "air").why).toBeUndefined();
      expect(run).toHaveBeenCalledTimes(1);
    }));
});

describe("what is only on a device without a path", () => {
  it("does not hold a start up: the answer names the largest of it", () =>
    inWorld(async (w) => {
      const d = await world(w);
      starts(w, "gpu");
      say(d, "air", file("train/checkpoints/old.pt", "old", 2 * GB), file("train/lib.bin", "l"));
      say(d, "mac", file("train/data/a.bin", "a", 3 * GB));
      await settle();
      const elsewhere = { files: 2, bytes: 3 * GB, folder: "train/checkpoints", from: DEVICES.air };
      expect(ask(d, "gpu")).toEqual({ files: 1, bytes: 3 * GB, folder: "train/data", from: DEVICES.mac, elsewhere });
      say(d, "gpu", file("train/data/a.bin", "a", 3 * GB));
      expect(ask(d, "gpu")).toEqual({ ...NOTHING, elsewhere });
      // From here on the computer that asked has it too.
      say(d, "mac", file("train/lib.bin", "l"));
      expect(ask(d, "gpu")).toMatchObject({ files: 1, bytes: GB, folder: "train/lib.bin", elsewhere: { files: 1, bytes: 2 * GB } });
    }));

  it("the other way round: a file that a server made, for a start on a computer", () =>
    inWorld(async (w) => {
      const d = await world(w);
      picks(w, "gpu");
      say(d, "gpu", file("train/data/x.bin", "x", 5 * GB));
      await settle();
      const said = ask(d, "air");
      expect(said).toEqual({ ...NOTHING, elsewhere: { files: 1, bytes: 5 * GB, folder: "train/data", from: DEVICES.gpu } });
    }));

  it("is a file that no device has any more", () =>
    inWorld(async (w) => {
      const d = await world(w);
      picks(w, "box");
      say(d, "box", file("train/checkpoints/lost.pt", "x"));
      w.list.splice(w.list.indexOf(w.device("box")), 1);
      d.forgetDevice(DEVICES.box);
      await settle();
      expect(ask(d, "air")).toEqual({ ...NOTHING, elsewhere: { files: 1, bytes: GB, folder: "train/checkpoints" } });
    }));

  it("ends a start when the computer that asked has it, and says so", () =>
    inWorld(async (w) => {
      const d = await world(w);
      starts(w, "box");
      say(d, "mac", file("train/data/a.bin", "a"));
      await settle();
      expect(ask(d, "box")).toEqual({ files: 1, bytes: GB, folder: "train/data", from: DEVICES.mac, why: "no_path" });
    }));

  it("does not end one from a computer that no server can fetch from: nobody could repair that", () =>
    inWorld(async (w) => {
      const d = await world(w, {}, { mac: { reach: [], noReach: true } });
      starts(w, "gpu");
      say(d, "mac", file("train/checkpoints/last.pt", "c", 2 * GB));
      await settle();
      const elsewhere = { files: 1, bytes: 2 * GB, folder: "train/checkpoints", from: DEVICES.mac };
      expect(ask(d, "gpu")).toEqual({ ...NOTHING, elsewhere });
      // Another computer gets it through the router, and waits for it.
      expect(ask(d, "air")).toEqual({ files: 1, bytes: 2 * GB, folder: "train/checkpoints", from: DEVICES.mac });
      // One that asked too, and that a server could reach with a key.
      w.rows.push({ ...w.rows[0]!, device: DEVICES.gpu, by: DEVICES.air });
      say(d, "air", file("train/checkpoints/last.pt", "c", 2 * GB));
      expect(ask(d, "gpu")).toEqual({ files: 1, bytes: 2 * GB, folder: "train/checkpoints", from: DEVICES.mac, why: "no_path" });
    }));
});

describe("a file that the device cannot keep", () => {
  it.each(["invalid_path", "case_conflict", "parent_not_dir"])("ends a start, and is named itself (%s)", (code) =>
    inWorld(async (w) => {
      const d = await world(w);
      say(d, "mac", file("train/data/aux.bin", "a"));
      await settle();
      const { transfer } = w.take("data.transfer").find((o) => o.to === "air")!.msg as { transfer: { transferId: string } };
      d.moved(DEVICES.air, { transferId: transfer.transferId, state: "failed", pieces: 0, bytes: 0, left: GB, code });
      if (code === "invalid_path") w.device("mac").online = false; // what only sleeps says less
      say(d, "mac", file("train/data/big.bin", "b", 9 * GB));
      await settle();
      const { againAt, ...said } = ask(d, "air");
      expect(said).toEqual({ files: 2, bytes: 10 * GB, folder: "train/data/aux.bin", from: DEVICES.mac, why: "refused" });
      expect(againAt === undefined).toBe(code === "invalid_path"); // one of two names that only case tells apart can go, and so can a link
    }));
});

describe("the results of a start", () => {
  it("are what the other one made since then: not its old checkpoints, and not its input folders", () =>
    inWorld(async (w) => {
      const d = await world(w);
      picks(w, "gpu");
      saidAt(w, d, 2 * HOUR, "air", file("train/checkpoints/old.pt", "old", 9 * GB), file("train/data/own.bin", "own", 300 * GB));
      expect(ask(d, "mac", "air")).toEqual(NOTHING);
      say(d, "air", file("train/checkpoints/last.pt", "new", 2 * GB), file("train/data/tokens.bin", "t", 3 * GB), file("train/datasets/x.bin", "x"), file("other/checkpoints/last.pt", "o"));
      expect(ask(d, "mac", "air")).toEqual({ files: 1, bytes: 2 * GB, folder: "train/checkpoints", from: DEVICES.air, stays: { folder: "train/data", bytes: 4 * GB } });
      // What another device made is no result of this one.
      w.pick(DEVICES.gpu, SPACE, "train");
      say(d, "gpu", file("train/checkpoints/other.pt", "g"));
      expect(ask(d, "mac", "air")).toMatchObject({ files: 1 });
      say(d, "mac", file("train/checkpoints/last.pt", "new", 2 * GB), file("train/data/tokens.bin", "t", 3 * GB));
      expect(ask(d, "mac", "air")).toEqual({ ...NOTHING, stays: { folder: "train/datasets", bytes: GB } });
    }));

  it("are not the old files that a device says late, since it looked at them for the first time", () =>
    inWorld(async (w) => {
      const d = await world(w);
      const old = { ageMs: 7 * 24 * HOUR };
      say(d, "air", file("train/checkpoints/old.pt", "old", 9 * GB, old), file("train/data/own.bin", "own", 300 * GB, old), file("train/checkpoints/last.pt", "new", 2 * GB, { ageMs: 60_000 }));
      expect(ask(d, "mac", "air")).toEqual({ files: 1, bytes: 2 * GB, folder: "train/checkpoints", from: DEVICES.air });
      await settle();
      expect(w.take("data.transfer").filter((o) => o.to === "mac").map((o) => o.msg["transfer"].set.path)).toEqual(["train/checkpoints/last.pt"]);
    }));

  it("have the conflict copy of a file that two machines made", () =>
    inWorld(async (w) => {
      const d = await world(w);
      say(d, "air", file("train/results/same.conflict.bin", "s", GB, { conflictOf: { path: "train/results/same.bin", deviceName: "Air", at: w.t } }));
      expect(ask(d, "mac", "air")).toMatchObject({ files: 1, bytes: GB, folder: "train/results" });
      expect(ask(d, "gpu")).toEqual(NOTHING); // for a start it is none of the data
    }));

  it("are not known without a start there, and count from the caller's own one", () =>
    inWorld(async (w) => {
      const d = await world(w);
      const none = (by: Name, on: Name, cwd?: string) => expect(() => ask(d, by, on, cwd)).toThrow(expect.objectContaining({ code: "not_found" }));
      none("mac", "gpu");
      none("mac", "air", "other");
      none("mac", "mac");
      saidAt(w, d, 2 * HOUR, "air", file("train/runs/1.bin", "1"));
      w.rows.push({ ...w.rows[0]!, by: DEVICES.gpu, since: w.t - 3 * HOUR });
      expect(ask(d, "mac", "air")).toEqual(NOTHING);
      expect(ask(d, "box", "air")).toMatchObject({ files: 1 }); // nobody's own: the first one
    }));

  it("are known by the folder's present name alone, never as nothing under the old one", () =>
    inWorld(async (w) => {
      const d = await world(w);
      say(d, "air", file("train/checkpoints/last.pt", "x"));
      w.use[0]!.root = w.rows[0]!.root = "model"; // the project's folder got this name
      expect(() => ask(d, "mac", "air")).toThrow(expect.objectContaining({ code: "not_found" }));
      say(d, "air", file("model/checkpoints/last.pt", "x"));
      expect(ask(d, "mac", "air", "model")).toMatchObject({ files: 1, folder: "model/checkpoints" });
    }));

  it("asked by the device itself: what the computer that lacks the most still lacks", () =>
    inWorld(async (w) => {
      const d = await world(w);
      const row = w.rows[0]!;
      w.rows = [{ ...row, device: DEVICES.gpu }, { ...row, device: DEVICES.gpu, by: DEVICES.air }];
      picks(w, "gpu");
      expect(ask(d, "gpu", "gpu")).toEqual(NOTHING);
      w.pick(DEVICES.gpu, SPACE, "train");
      say(d, "gpu", file("train/checkpoints/a.pt", "a", 2 * GB), file("train/checkpoints/b.pt", "b"));
      say(d, "mac", file("train/checkpoints/a.pt", "a", 2 * GB));
      expect(ask(d, "gpu", "gpu")).toMatchObject({ files: 2, bytes: 3 * GB });
      // One that gets no big files holds nobody awake.
      w.device("air").capable = false;
      expect(ask(d, "gpu", "gpu")).toMatchObject({ files: 1, bytes: GB, folder: "train/checkpoints" });
      say(d, "mac", file("train/checkpoints/b.pt", "b"));
      expect(ask(d, "gpu", "gpu")).toEqual(NOTHING);
    }));
});

describe("why something waits", () => {
  /** A file of the Mac for the Air, and what the Air hears. */
  const waits = async (w: World, reports: Partial<Record<Name, Partial<DataReport>>> = {}, before: (w: World) => void = () => {}) => {
    const d = await world(w, {}, reports);
    before(w);
    say(d, "mac", file("train/data/a.bin", "a", 10 * GB));
    await settle();
    return ask(d, "air");
  };
  const A = { files: 1, bytes: 10 * GB, folder: "train/data", from: DEVICES.mac };
  const small = { spaceIds: [SPACE], free: 12 * GB, total: 1000 * GB, reserve: 10 * GB, promised: 0, trash: 0, yields: 0 };

  it("asleep", () => inWorld(async (w) => expect(await waits(w, {}, () => (w.device("mac").online = false))).toEqual({ ...A, why: "asleep" })));
  it("no_path", () => inWorld(async (w) => expect(await waits(w, {}, () => delete w.device("mac").relay)).toEqual({ ...A, why: "no_path" })));
  it("no_room", () => inWorld(async (w) => expect(await waits(w, { air: { disks: [small] } })).toEqual({ ...A, why: "no_room" })));
  it("costly", () => inWorld(async (w) => expect(await waits(w, { mac: { costly: true } })).toEqual({ ...A, why: "costly" })));
  it("day, with the time at which it goes on", () =>
    inWorld(async (w) => expect(await waits(w, {}, () => (w.paused = w.t + HOUR))).toEqual({ ...A, why: "day", againAt: w.t + HOUR })));

  it("in_use", () =>
    inWorld(async (w) => {
      const d = await world(w);
      say(d, "mac", file("train/data/a.bin", "a", 10 * GB));
      await settle();
      const { transfer } = w.take("data.transfer").find((o) => o.to === "air")!.msg as { transfer: { transferId: string } };
      d.moved(DEVICES.air, { transferId: transfer.transferId, state: "later", pieces: 1, bytes: 10 * GB, left: 0, code: "locked" });
      d.tick();
      expect(ask(d, "air")).toEqual({ ...A, bytes: 0, why: "in_use" });
    }));

  it("paced, while something works there", () =>
    inWorld(async (w) => {
      const d = await world(w, {}, { air: { busy: [{ spaceId: SPACE, root: "train" }] } });
      say(d, "air", file("train/checkpoints/1.pt", "1", 10 * GB));
      await settle();
      expect(ask(d, "mac", "air")).toEqual({ ...A, folder: "train/checkpoints", from: DEVICES.air, why: "paced" });
      d.report(DEVICES.air, report());
      await settle();
      expect(ask(d, "mac", "air")).toEqual({ ...A, folder: "train/checkpoints", from: DEVICES.air });
    }));

  it("month_limit, until the next month", () =>
    inWorld(async (w) => {
      const d = await world(w);
      starts(w, "gpu");
      say(d, "gpu", file("train/checkpoints/1.pt", "1", DEFAULTS.dataAutoOutboundMonthlyBytes + 1));
      await settle();
      expect(ask(d, "mac", "gpu")).toMatchObject({ files: 1, from: DEVICES.gpu, why: "month_limit", againAt: Date.UTC(2027, 1, 1) });
    }));

  it("is that of the file that waits longest, however small it is", () =>
    inWorld(async (w) => {
      const d = await world(w);
      say(d, "mac", file("train/weights/w.bin", "w"));
      await settle();
      const { transfer } = w.take("data.transfer").find((o) => o.to === "air" && o.msg.transfer.set.path === "train/weights/w.bin")!.msg;
      d.moved(DEVICES.air, { transferId: transfer.transferId, state: "later", pieces: 1, bytes: GB, left: 0, code: "locked" });
      say(d, "mac", file("train/data/a.bin", "a", 10 * GB));
      expect(ask(d, "air")).toEqual({ files: 2, bytes: 10 * GB, folder: "train/weights", from: DEVICES.mac, why: "in_use" });
    }));

  it("is no word that ends a start from a plan that is out of date", () =>
    inWorld(async (w) => {
      delete w.device("mac").relay;
      const d = await world(w);
      delete w.device("mac").relay;
      say(d, "mac", file("train/data/a.bin", "a", 10 * GB));
      d.changed();
      await settle();
      expect(ask(d, "air")).toEqual({ ...A, why: "no_path" });
      w.planSoon = () => {}; // the next plan is due, and has not come
      w.device("mac").relay = true;
      expect(ask(d, "air")).toMatchObject({ why: "no_path" }); // nobody said that something changed
      d.changed();
      expect(ask(d, "air")).toEqual(A);
    }));
});

describe("the days that it takes", () => {
  const days = (dayBytes: number | undefined, size: number, by: Name = "mac", to: Name = "air") =>
    inWorld(async (w) => {
      const d = await world(w, dayBytes === undefined ? {} : { dayBytes });
      picks(w, "gpu");
      say(d, by, file("train/data/a.bin", "a", size));
      return ask(d, to).atLeastDays;
    });
  it("28 GB are two on a free hub, and have no such count on a paid one", async () => {
    expect(await days(DAY_BYTES, 28 * GB)).toBe(2);
    expect(await days(undefined, 28 * GB)).toBeUndefined();
  });
  it("one day is no news, and one byte more than two are three", async () => {
    expect(await days(DAY_BYTES, DAY_BYTES)).toBeUndefined();
    expect(await days(DAY_BYTES, 2 * DAY_BYTES)).toBe(2);
    expect(await days(DAY_BYTES, 2 * DAY_BYTES + 1)).toBe(3);
  });
  it("a straight path has none", async () => {
    expect(await days(DAY_BYTES, 28 * GB, "gpu", "mac")).toBeUndefined();
    expect(await days(DAY_BYTES, 28 * GB, "mac", "gpu")).toBeUndefined();
  });
});

describe("GET /v1/data/missing", () => {
  const people: Record<string, Principal> = {
    web: { kind: "web_session", id: id("wss_", 1), name: "phone", passkeyId: "p", sessionHash: "h" },
    laptop: { kind: "device", id: DEVICES.mac, name: "MacBook", deviceKind: "laptop" },
    server: { kind: "device", id: DEVICES.gpu, name: "gpu-box", deviceKind: "machine" },
    "app password": { kind: "app_password", id: id("apw_", 1), name: "Finder", spaces: null, readOnly: false },
  };
  async function get(d: Desk, who: string, query: Record<string, string>): Promise<number | string> {
    const m = matchRoute(dataRoutes(d, () => true), "GET", "/v1/data/missing");
    if (m === null || !("route" in m)) throw new Error("no such route");
    try {
      checkAllowed(m.route.allow, people[who]!);
      return ((await m.route.handler({ principal: people[who], params: {}, query } as unknown as Req)) as { status: number }).status;
    } catch (err) {
      if (err instanceof FilesError) return `${err.code} ${err.details?.["field"] ?? ""}`.trim();
      throw err;
    }
  }

  it("is for a device, about itself, in a workspace that it has", () =>
    inWorld(async (w) => {
      const d = await world(w);
      const good = { spaceId: SPACE, cwd: "train" };
      expect(await get(d, "laptop", good)).toBe(200);
      expect(await get(d, "server", { ...good, cwd: "" })).toBe(200);
      expect(await get(d, "laptop", { ...good, on: DEVICES.air })).toBe(200);
      expect(await get(d, "web", good)).toBe("forbidden");
      expect(await get(d, "app password", good)).toBe("forbidden");
      for (const cwd of ["../x", "/etc", "a//b", "a\nb"]) expect(await get(d, "laptop", { ...good, cwd })).toBe("invalid_request cwd");
      expect(await get(d, "laptop", { spaceId: SPACE })).toBe("invalid_request cwd");
      expect(await get(d, "laptop", { ...good, spaceId: "x" })).toBe("invalid_request spaceId");
      expect(await get(d, "laptop", { ...good, on: "air" })).toBe("invalid_request on");
      expect(await get(d, "laptop", { ...good, spaceId: id("spc_", 9) })).toBe("not_found");
      w.device("gpu").capable = false;
      expect(await get(d, "server", good)).toBe("not_supported");
    }));
});

it("answers with 10,000 data sets in the records", () =>
  inWorld(async (w, storage) => {
    const d = await world(w);
    w.planSoon = () => {};
    for (let i = 0; i < 10_000; i += DEFAULTS.dataSayMax) say(d, "mac", ...Array.from({ length: DEFAULTS.dataSayMax }, (_, n) => file(`train/data/part-${String(i + n).padStart(5, "0")}.bin`, `${i + n}`, 70e6)));
    d.tick();
    await settle();
    /** The clock of the runtime stands still until something outside answers. */
    const time = async () => {
      await storage.put("tick", 1);
      await storage.sync();
      return Date.now();
    };
    const began = await time();
    for (let i = 0; i < 10; i++) expect(ask(d, "air").files).toBe(10_000);
    const ms = ((await time()) - began) / 10;
    console.log(`GET /v1/data/missing with 10,000 data sets: ${ms} ms`);
    expect(ms).toBeLessThan(2000);
  }));
