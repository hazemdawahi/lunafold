// The lines of big files for the page (contracts/data-moves.md §7), from records, copies, transfers and what waits.
import { describe, expect, it } from "vitest";
import type { DataComing, DataLine, DataSet } from "../../contracts/ts/src/index.ts";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import type { LinesInput } from "../src/control/data-lines.ts";
import { dataLines } from "../src/control/data-lines.ts";
import type { PlanTransfer, PlanWait } from "../src/control/data-seams.ts";

const S = "spc_a";
const NOW = 1_800_000_000_000;
const SEC = 1000;

type Up = Partial<DataSet> & { on?: string[] };
function lines(sets: Record<string, Up>, rest: Partial<Omit<LinesInput, "transfers" | "waits" | "left" | "came">> & {
  transfers?: (Partial<PlanTransfer> & { path: string; to: string })[];
  waits?: Omit<PlanWait, "spaceId">[];
  left?: { path: string; to: string; left: number; version?: number }[];
  /** Seconds ago, and the bytes by then. */
  came?: Record<string, [ago: number, bytes: number][]>;
} = {}): DataLine[] {
  const { transfers = [], waits = [], left = [], came = {}, ...more } = rest;
  const records = Object.entries(sets).map(([path, { on: _, ...s }]): DataSet => ({
    spaceId: S, path, kind: "file", version: 2, manifestId: "0".repeat(64), size: 100, files: 1, origin: "mac", home: "mac", changedAt: 1, goneIn: 1, ...s,
  }));
  return dataLines({
    now: NOW, spaceId: S, devices: [], projects: [{ spaceId: S, root: "p", on: [] }], sets: records,
    copies: records.flatMap((s) => (sets[s.path]!.on ?? ["mac"]).map((deviceId) => ({ spaceId: S, path: s.path, deviceId, version: s.version, came: false }))),
    transfers: transfers.map((t, i) => ({ transferId: `dtr_${i}`, spaceId: S, version: 2, from: "mac", background: true, state: "moving", ...t })),
    waits: waits.map((w) => ({ spaceId: S, ...w })),
    left: left.map((l) => ({ spaceId: S, version: 2, ...l })),
    came: Object.entries(came).flatMap(([transferId, list]) => list.map(([ago, bytes]) => ({ transferId, at: NOW - ago * SEC, bytes }))),
    ...more,
  }).lines;
}
const coming = (...args: Parameters<typeof lines>): DataComing[] => lines(...args)[0]!.coming;

describe("a line", () => {
  it("names the devices that have the current version", () => {
    expect(lines({ "p/x.pt": { on: ["mac", "gpu"] } })).toEqual([{ path: "p/x.pt", size: 100, on: ["gpu", "mac"], coming: [] }]);
  });
  it("does not count an old version or a deleted copy, and counts one that only has to be renamed", () => {
    const copy = { spaceId: S, path: "x.pt", came: false };
    const copies = [{ ...copy, deviceId: "a", version: 1 }, { ...copy, deviceId: "b", version: 2, gone: true as const }, { ...copy, deviceId: "c", version: 1, moves: true as const }];
    expect(lines({ "x.pt": {} }, { copies })[0]!.on).toEqual(["c"]);
  });
  it("carries what a conflict copy is one of", () => {
    const conflictOf = { path: "p/data/x.npy", deviceName: "gpu-box", at: 1 };
    expect(lines({ "p/data/x (conflict).npy": { conflictOf } })).toEqual([{ path: "p/data/x (conflict).npy", size: 100, on: ["mac"], coming: [], conflictOf }]);
  });
  it("names the last device that had it, when that one was removed", () => {
    expect(lines({ "x.pt": { on: [] } }, { wasOn: new Map([["x.pt", "gpu-box"]]), waits: [{ path: "x.pt", to: "mac", why: "no_path" }] })).toEqual([{ path: "x.pt", size: 100, on: [], coming: [], wasOn: "gpu-box" }]);
    const folder = { "p/data/a.npy": { on: [] }, "p/data/b.npy": {} };
    expect(lines(folder, { wasOn: new Map([["p/data/a.npy", "gpu-box"]]) })[0]).not.toHaveProperty("wasOn"); // a part of it is still there
  });
  it("is of one workspace", () => {
    expect(lines({ "x.pt": { spaceId: "spc_b" } })).toEqual([]);
  });
});

describe("an input folder", () => {
  const folder = { "p/data": { kind: "pack" as const, size: 5, on: ["mac", "gpu"] }, "p/data/a.npy": {}, "p/data/b/c.npy": {} };
  it("is one line, also when nothing moves, with the devices that have all of it", () => {
    expect(lines(folder)).toEqual([{ path: "p/data", size: 205, on: ["mac"], coming: [] }]);
  });
  it("comes when one of it comes, with all that is missing", () => {
    expect(coming(folder, { transfers: [{ path: "p/data/a.npy", to: "gpu" }], left: [{ path: "p/data/a.npy", to: "gpu", left: 40 }], waits: [{ path: "p/data/b/c.npy", to: "gpu" }], came: { dtr_0: [[10, 0], [0, 100]] } }))
      .toEqual([{ to: "gpu", state: "moving", left: 140, secondsLeft: 14, device: "mac" }]);
  });
  it("says what matters most of what its members wait for", () => {
    expect(coming(folder, { waits: [{ path: "p/data/a.npy", to: "gpu", why: "no_path", device: "box" }, { path: "p/data/b/c.npy", to: "gpu", why: "asleep", device: "mac" }] }))
      .toEqual([{ to: "gpu", state: "waits", left: 200, why: "asleep", device: "mac" }]);
  });
  it("and nothing when one only waits for its turn", () => {
    expect(coming(folder, { waits: [{ path: "p/data/a.npy", to: "gpu", device: "mac" }, { path: "p/data/b/c.npy", to: "gpu", why: "no_path", device: "box" }] }))
      .toEqual([{ to: "gpu", state: "waits", left: 200, device: "mac" }]);
  });
  it("a results folder is none", () => {
    expect(lines({ "p/runs/a.pt": {}, "p/runs/b.pt": {} }).map((l) => l.path)).toEqual(["p/runs/a.pt", "p/runs/b.pt"]);
  });
});

describe("what comes", () => {
  const x = { "x.pt": {} };
  const t = [{ path: "x.pt", to: "gpu" }];
  const left = [{ path: "x.pt", to: "gpu", left: 60 }];
  it("has all of its bytes before it as long as nobody said more, and no time", () => {
    expect(coming(x, { transfers: t })).toEqual([{ to: "gpu", state: "moving", left: 100, device: "mac" }]);
  });
  it("has the time of the last minutes, not of the whole way", () => {
    const window = DEFAULTS.dataSpeedWindowMs / SEC;
    expect(coming(x, { transfers: t, left, came: { dtr_0: [[window * 9, 0], [window, 1000], [0, 1000 + window * 2]] } })[0]).toMatchObject({ left: 60, secondsLeft: 30 });
  });
  it("has no time when nothing moved in that while", () => {
    const window = DEFAULTS.dataSpeedWindowMs / SEC;
    expect(coming(x, { transfers: t, left, came: { dtr_0: [[window * 3, 0], [window * 2, 40]] } })[0]).not.toHaveProperty("secondsLeft");
    expect(coming(x, { transfers: t, left, came: { dtr_0: [[5, 40]] } })[0]).not.toHaveProperty("secondsLeft");
  });
  it("takes longer when it stands still", () => {
    const at = (ago: number) => (coming(x, { transfers: t, left, came: { dtr_0: [[ago + 10, 0], [ago, 40]] } })[0] as { secondsLeft: number }).secondsLeft;
    expect(at(0)).toBe(15);
    expect(at(50)).toBe(90);
  });
  it("waits at once for a device that sleeps, and keeps what is there", () => {
    const devices = (mac: boolean, gpu: boolean) => [{ deviceId: "mac", online: mac }, { deviceId: "gpu", online: gpu }];
    const came: Record<string, [number, number][]> = { dtr_0: [[10, 0], [0, 40]] };
    expect(coming(x, { transfers: t, left, came, devices: devices(false, true) })).toEqual([{ to: "gpu", state: "waits", left: 60, why: "asleep", device: "mac" }]);
    expect(coming(x, { transfers: t, left, came, devices: devices(true, false) })).toEqual([{ to: "gpu", state: "waits", left: 60, why: "asleep", device: "gpu" }]);
    expect(coming(x, { transfers: [{ ...t[0]!, state: "whole" }], devices: devices(false, true) })[0]).toMatchObject({ state: "moving", left: 0 });
  });
  it("counts the speed from the wake", () => {
    const devices = [{ deviceId: "mac", online: true, since: NOW - 40 * SEC }, { deviceId: "gpu", online: true, since: 0 }];
    // 40 bytes in 200 seconds with the sleep, 20 in 30 since it woke.
    const came: Record<string, [number, number][]> = { dtr_0: [[200, 0], [180, 20], [30, 40], [0, 60]] };
    expect(coming(x, { transfers: t, left: [{ ...left[0]!, left: 20 }], came, devices })[0]).toMatchObject({ left: 20, secondsLeft: 30 });
    expect(coming(x, { transfers: t, left, came: { dtr_0: came["dtr_0"]!.slice(0, 2) }, devices })[0]).not.toHaveProperty("secondsLeft");
  });
  it("has nothing left when it is whole", () => {
    expect(coming(x, { transfers: [{ ...t[0]!, state: "whole" }] })).toEqual([{ to: "gpu", state: "moving", left: 0, device: "mac" }]);
  });
  it("waits when a program uses the copy that it replaces", () => {
    expect(coming(x, { transfers: [{ ...t[0]!, state: "later" }], waits: [{ path: "x.pt", to: "gpu", why: "in_use", device: "mac" }] }))
      .toEqual([{ to: "gpu", state: "waits", left: 0, why: "in_use", device: "mac" }]);
  });
  it("counts what is there of a transfer that was cut", () => {
    expect(coming(x, { waits: [{ path: "x.pt", to: "gpu", why: "asleep", device: "mac" }], left })).toEqual([{ to: "gpu", state: "waits", left: 60, why: "asleep", device: "mac" }]);
  });
});

describe("the list", () => {
  const sets = { "a.pt": { size: 1 }, "b.pt": { size: 3 }, "c.pt": { size: 2 }, "d.pt": { size: 3 } };
  const rest = { transfers: [{ path: "a.pt", to: "gpu" }], waits: [{ path: "c.pt", to: "gpu" }] };
  it("has what is on its way first, then the largest", () => {
    expect(lines(sets, rest).map((l) => l.path)).toEqual(["a.pt", "b.pt", "d.pt", "c.pt"]);
  });
  it("ends at the limit and says so", () => {
    const input: LinesInput = { now: NOW, spaceId: S, devices: [], projects: [], copies: [], transfers: [], waits: [], left: [], came: [], sets: [1, 2, 3].map((n) => ({ spaceId: S, path: `${n}.pt`, kind: "file", version: 1, manifestId: "0".repeat(64), size: n, files: 1, origin: "mac", home: "mac", changedAt: 1, goneIn: 1 })) };
    expect(dataLines(input, 2)).toMatchObject({ lines: [{ path: "3.pt" }, { path: "2.pt" }], more: true });
    expect(dataLines(input, 3)).not.toHaveProperty("more");
  });
});
