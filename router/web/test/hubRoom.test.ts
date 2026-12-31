import { afterEach, describe, expect, it, vi } from "vitest";
import fullExample from "../../../contracts/examples/files-api/DeploymentStatus.full.json";
import moving from "../../../contracts/examples/files-api/DeploymentStatus.moving.json";
import own from "../../../contracts/examples/files-api/DeploymentStatus.own-storage.json";
import both from "../../../contracts/examples/files-api/DeploymentStatus.own-and-bucket.json";
import old from "../../../contracts/examples/files-api/DeploymentStatus.json";
import waiting from "../../../contracts/examples/files-api/DeploymentStatus.waiting.json";
import { ApiError } from "../src/api/errors.ts";
import { statusApi } from "../src/api/routes.ts";
import type { DeploymentStatus, Settings, Warning } from "../src/contract.ts";
import { formatStored, freeDayWords, nextFreeDay } from "../src/lib/format.ts";
import { app } from "../src/state/app.ts";
import { hubRoom, keepOnMachines, noRoomFor, type HubRoom, type RoomStatus } from "../src/state/hubRoom.ts";
import { historyLine, roomLine, waitersLine } from "../src/ui/machines/hub.ts";
import { status } from "./helpers/hub.ts";

// What the owner sees of the hub's room (src/state/hubRoom.ts): one function, as a table.

const NOW = 1_797_431_405_000;
const GB = 1e9;
const HOUR = 3_600_000;
const DAY = 24 * HOUR;
const MAC = "dev_mac";
const NOTHING: HubRoom = { show: "nothing" };

/** A hub with this storage, half filled or wrong as an older or a newer one may send it. */
function hub(storage: Record<string, unknown> | undefined, { olderWork, budget, warnings = [] }: { olderWork?: "machines"; budget?: number; warnings?: Warning[] } = {}): RoomStatus {
  const settings = { storageBudgetBytes: budget ?? (storage?.kind === "do" ? 3.5 * GB : 9 * GB), ...(olderWork ? { olderWork } : {}) };
  return { serverTime: NOW, warnings, settings, ...(storage ? { storage: storage as RoomStatus["storage"] } : {}) };
}
const room = (bytes: unknown = 4.7 * GB, more: Record<string, unknown> = {}) => ({ bytes, files: 41_200, for: "room", deviceId: MAC, ...more });
const day = (more: Record<string, unknown> = {}) => ({ bytes: 1.2 * GB, files: 900, for: "day", deviceId: MAC, until: NOW + 6 * HOUR, ...more });
const failing = (part: string): Warning => ({ code: "cleanup_failing", message: "", details: { part, failures: 3 }, deviceId: null });
const ask = (patch: Partial<Extract<HubRoom, { show: "ask" }>> = {}): HubRoom => ({ show: "ask", why: "waits", bytes: 4.7 * GB, deviceId: MAC, more: "add", ...patch });
const almost = ask({ why: "almost", bytes: null, deviceId: null });
const full = { show: "ask", why: "full", bytes: 4.7 * GB, deviceId: null, more: "add" } as const;

const TABLE: Array<[name: string, status: RoomStatus | null, shows: HubRoom]> = [
  ["no status yet", null, NOTHING],
  ["an older hub, which says nothing of its storage", hub(undefined), NOTHING],
  ["an older hub whose cleanup fails", hub(undefined, { warnings: [failing("gc")] }), NOTHING],
  ["a small hub with its own storage", hub({ kind: "do", usedBytes: 0.8 * GB }), NOTHING],
  ["a small hub with a bucket", hub({ kind: "r2", usedBytes: 0.8 * GB }), NOTHING],
  ["a storage without a word in it", hub({}), NOTHING],
  ["a kind of a newer hub", hub({ kind: "d1", usedBytes: 8 * GB }), NOTHING],

  ["older work waits for room", hub({ kind: "do", usedBytes: 3 * GB, waiting: room() }), ask()],
  ["its size is not there", hub({ kind: "do", usedBytes: 3 * GB, waiting: { for: "room" } }), ask({ bytes: null, deviceId: null })],
  ["its size is no number", hub({ kind: "do", usedBytes: 3 * GB, waiting: room("much", { files: null, deviceId: 7 }) }), ask({ bytes: null, deviceId: null })],
  ["how much is stored is not there", hub({ kind: "do", waiting: room() }), ask()],
  ["a small part of it is all that waits, and there is no room", hub({ kind: "do", usedBytes: 2.95 * GB, waiting: room(0.1 * GB) }), ask({ bytes: 0.1 * GB })],
  ["the room has grown, and it is about to go", hub({ kind: "do", usedBytes: 1 * GB, waiting: room(1 * GB) }), NOTHING],
  ["it would fit by its size alone, and not with a record for each file", hub({ kind: "do", usedBytes: 2 * GB, waiting: room(0.99 * GB) }), ask({ bytes: 0.99 * GB })],
  ["it waits for a reason of a newer hub", hub({ kind: "do", usedBytes: 3 * GB, waiting: room(1, { for: "rain" }) }), NOTHING],
  ["a full bucket asks for a higher limit", hub({ kind: "r2", usedBytes: 9 * GB, waiting: room() }), ask({ more: "raise" })],
  ["a full bucket of another provider too", hub({ kind: "s3", usedBytes: 9 * GB, waiting: room() }), ask({ more: "raise" })],
  ["a hub from before with more in it than the limit", hub({ kind: "r2", usedBytes: 40 * GB, waiting: room() }), ask({ more: "raise" })],
  ["right after the move the last word of the computer is old", hub({ kind: "r2", own: true, usedBytes: 3.4 * GB, waiting: room() }), NOTHING],

  ["he keeps it on his machines", hub({ kind: "do", usedBytes: 3 * GB, waiting: room() }, { olderWork: "machines" }), { show: "kept", more: "add" }],
  ["he does, and nothing waits now", hub({ kind: "do", usedBytes: 1 * GB }, { olderWork: "machines" }), { show: "kept", more: "add" }],
  ["he does, and the hub is almost full", hub({ kind: "do", usedBytes: 3.4 * GB, historyFrom: NOW - DAY }, { olderWork: "machines" }), { show: "kept", more: "add" }],
  ["he does with a full bucket", hub({ kind: "r2", usedBytes: 9 * GB, waiting: room() }, { olderWork: "machines" }), { show: "kept", more: "raise" }],
  ["he did, and his bucket has room", hub({ kind: "r2", usedBytes: 2 * GB }, { olderWork: "machines" }), NOTHING],

  ["today's work has no room either", hub({ kind: "do", usedBytes: 3.5 * GB, full: true, waiting: room() }), full],
  ["the same, and he keeps the rest on his machines", hub({ kind: "do", usedBytes: 3.5 * GB, full: true, waiting: room() }, { olderWork: "machines" }), full],
  ["the same, and nothing older waits", hub({ kind: "do", usedBytes: 3.5 * GB, full: true }), { ...full, bytes: null }],
  ["the same on a day that is used up", hub({ kind: "do", usedBytes: 3.5 * GB, full: true, waiting: day() }), { ...full, bytes: 1.2 * GB }],
  ["the same with a bucket", hub({ kind: "r2", usedBytes: 9.5 * GB, full: true }, { olderWork: "machines" }), { ...full, bytes: null, more: "raise" }],
  ["he has added storage to a full hub", hub({ kind: "do", own: true, usedBytes: 3.5 * GB, full: true }), { show: "move", copied: 0, total: 0 }],

  ["almost full, and history has given all it may",hub({ kind: "do", usedBytes: 2.8 * GB, historyFrom: NOW - DAY }), almost],
  ["a byte under the share", hub({ kind: "do", usedBytes: 2.8 * GB - 1, historyFrom: NOW - DAY }), NOTHING],
  ["almost full, and history has not given way", hub({ kind: "do", usedBytes: 3.2 * GB }), NOTHING],
  ["almost full, and history has more to give", hub({ kind: "do", usedBytes: 3.2 * GB, historyFrom: NOW - 20 * DAY }), NOTHING],
  ["a share of his own lower limit", hub({ kind: "do", usedBytes: 1.7 * GB, historyFrom: NOW - DAY }, { budget: 2 * GB }), almost],
  ["a stored limit above what the storage has", hub({ kind: "do", usedBytes: 2.9 * GB, historyFrom: NOW - DAY }, { budget: 107_374_182_400 }), almost],
  ["a bucket that is almost full", hub({ kind: "r2", usedBytes: 8.9 * GB, historyFrom: NOW - DAY }), NOTHING],

  ["the day is used up", hub({ kind: "do", usedBytes: 1 * GB, waiting: day() }), { show: "day", bytes: 1.2 * GB, until: NOW + 6 * HOUR }],
  ["the day is used up in an almost full hub", hub({ kind: "do", usedBytes: 3 * GB, historyFrom: NOW - DAY, waiting: day() }), { show: "day", bytes: 1.2 * GB, until: NOW + 6 * HOUR }],
  ["the day is used up, he does not say until when", hub({ kind: "do", waiting: { for: "day" } }), { show: "day", bytes: null, until: nextFreeDay(NOW) }],
  ["that day is over", hub({ kind: "do", waiting: day({ until: NOW - 1 }) }), NOTHING],

  ["the move", hub({ kind: "r2", own: true, usedBytes: 3.5 * GB, move: { copiedBytes: 1.2 * GB, totalBytes: 3.4 * GB } }), { show: "move", copied: 1.2 * GB, total: 3.4 * GB }],
  ["the move, while the computer still says that older work waits", hub({ kind: "r2", own: true, usedBytes: 3.5 * GB, waiting: room(90 * GB), move: { copiedBytes: 0, totalBytes: 3.4 * GB } }), { show: "move", copied: 0, total: 3.4 * GB }],
  ["the move has counted more than there was", hub({ kind: "r2", own: true, move: { copiedBytes: 4 * GB, totalBytes: 3 * GB } }), { show: "move", copied: 3 * GB, total: 3 * GB }],
  ["the move without its numbers", hub({ kind: "r2", own: true, move: {} }), { show: "move", copied: 0, total: 0 }],
  ["the bucket is there, and the move has not begun", hub({ kind: "do", own: true, usedBytes: 3 * GB, waiting: room() }), { show: "move", copied: 0, total: 0 }],
  ["the move is over", hub({ kind: "r2", own: true, usedBytes: 3.5 * GB }), NOTHING],

  ["the bucket refuses", hub({ kind: "r2", own: true, usedBytes: 3.5 * GB }, { warnings: [failing("gc")] }), { show: "refuses" }],
  ["the bucket refuses in the middle of the move", hub({ kind: "r2", own: true, move: { copiedBytes: 1, totalBytes: 2 }, waiting: room() }, { warnings: [failing("move")] }), { show: "refuses" }],
  ["another part of the cleanup fails", hub({ kind: "r2", own: true }, { warnings: [failing("checkpoints")] }), NOTHING],
  ["the cleanup of a hub with a bucket alone fails", hub({ kind: "r2" }, { warnings: [failing("gc")] }), NOTHING],
  ["the cleanup of a hub without a bucket fails", hub({ kind: "do" }, { warnings: [failing("gc")] }), NOTHING],
];

describe("what the hub's room shows", () => {
  it.each(TABLE)("%s", (_, given, shows) => {
    expect(hubRoom(given)).toEqual(shows);
  });

  it("reads the examples of the contract", () => {
    const shows = [old, own, both, moving, waiting, fullExample].map((s) => hubRoom(s as unknown as DeploymentStatus).show);
    expect(shows).toEqual(["nothing", "nothing", "nothing", "move", "ask", "ask"]);
    expect(hubRoom(fullExample as unknown as DeploymentStatus)).toMatchObject({ why: "full" });
  });
});

describe("what a server kept when it went off", () => {
  const left = { files: 41_200, bytes: 2 * GB };

  it("has no room while the hub is full, or has less left than it needs", () => {
    const no = (storage: Record<string, unknown> | undefined, budget?: number) => noRoomFor(left, hub(storage, budget === undefined ? {} : { budget }));
    expect([no({ kind: "do", usedBytes: 1 * GB }), no({ kind: "r2", usedBytes: 8 * GB }), no({ kind: "r2", usedBytes: 1 * GB, full: true })]).toEqual([true, true, true]);
    expect([no({ kind: "do", usedBytes: 0.5 * GB }), no({ kind: "r2", usedBytes: 1 * GB }), no({ kind: "r2", usedBytes: 8 * GB }, 50 * GB)]).toEqual([false, false, false]);
    // Nobody knows it: an older hub, and the page's copy of last time.
    expect([no(undefined), no({ kind: "do" }), noRoomFor(left, null)]).toEqual([false, false, false]);
  });
});

it("names what waits in a few words, and says how full the hub is", () => {
  const line = (names?: string[], more?: number) => waitersLine({ ...hub({ kind: "do", usedBytes: 3 * GB, waiting: room(4.7 * GB, { names, more }) }), spaces: [] } as unknown as DeploymentStatus);
  const HOLDS = "Your hub holds 3 GB of 3.5 GB.";
  expect(line(["video"])).toBe(`Waiting: video. ${HOLDS}`);
  expect(line(["video", ""])).toBe(`Waiting: video, loose files. ${HOLDS}`);
  expect(line(["a", "b", "c", "d", "e"], 1200)).toBe(`Waiting: a, b, c, d and 1201 more. ${HOLDS}`);
  // A computer from before the names, and a hub that is full with nothing that waits.
  expect(line()).toBe(HOLDS);
  expect(waitersLine({ ...hub({ kind: "do", usedBytes: 3 * GB }), spaces: [] } as unknown as DeploymentStatus)).toBe(HOLDS);
});

describe("the hub's page", () => {
  const line = (r: HubRoom, now = NOW) => roomLine(r, now, "en-US");

  it("says it in one line", () => {
    expect(line({ show: "move", copied: 1.2 * GB, total: 3.4 * GB })).toBe("Moving to your new storage: 1.2 of 3.4 GB.");
    expect(line({ show: "move", copied: 700e6, total: 3.4 * GB })).toBe("Moving to your new storage: 700 MB of 3.4 GB.");
    expect(line({ show: "move", copied: 0, total: 0 })).toBe("Moving to your new storage.");
    expect(line({ show: "kept", more: "add" })).toBe("What has no room here stays on your machines.");
    expect(line({ show: "kept", more: "raise" })).toBe("What has no room here stays on your machines. A higher storage limit brings it in.");
    expect(line(almost)).toBe("Your hub is almost full.");
    expect([line(ask()), line(ask({ bytes: null }))]).toEqual(["4.7 GB of your work needs a place.", "Some of your work needs a place."]);
    expect(line(full)).toBe("Your hub is full. New work stays on your machines.");
    expect(line({ ...full, more: "raise" })).toBe("Your hub is full. New work stays on your machines. A higher storage limit brings it in.");
    expect([line(NOTHING), line({ show: "refuses" })]).toEqual([null, null]);
  });

  it("says when what waits goes on, in the reader's own zone, and not after that", () => {
    const until = NOW + HOUR;
    const then = freeDayWords(until, NOW, "en-US");
    expect(line({ show: "day", bytes: 1.2 * GB, until })).toBe(`1.2 GB more goes up ${then}, when Cloudflare's free day starts again.`);
    expect(line({ show: "day", bytes: null, until })).toBe(`The rest goes up ${then}, when Cloudflare's free day starts again.`);
    // The machine that has it is off: midnight alone brings nothing up.
    expect(roomLine({ show: "day", bytes: 1.2 * GB, until }, NOW, "en-US", "build-box")).toBe(`1.2 GB more goes up ${then}, once build-box is online.`);
    expect(line({ show: "day", bytes: 1, until }, until)).toBeNull();
  });

  it("says from when on earlier versions are there, only where some went before their time", () => {
    const s = status({ serverTime: NOW });
    const from = (historyFrom?: number) => historyLine({ ...s, storage: { kind: "do", usedBytes: 1, historyFrom } }, "en-US");
    expect(from(NOW - 5 * DAY)).toMatch(/^Earlier versions of files are kept from [A-Z][a-z]{2} \d+ on\. Older ones made room\.$/);
    expect([from(), from(NOW - s.settings.historyRetentionDays * DAY), historyLine(s)]).toEqual([null, null, null]);
  });

  it("counts a GB as Cloudflare does", () => {
    expect([0, 999, 1500, 700e6, 999_400_000, 999_600_000, 3.5e9, 9e9, 107_374_182_400, 1.1e12].map(formatStored)).toEqual(["0 B", "999 B", "1.5 KB", "700 MB", "999 MB", "1 GB", "3.5 GB", "9 GB", "107 GB", "1.1 TB"]);
  });
});

describe("Keep it on my machines", () => {
  const asks = { ...status(), storage: { kind: "do" as const, usedBytes: 3 * GB, waiting: { ...room(), for: "room" as const, bytes: 4.7 * GB } } };
  afterEach(() => {
    vi.restoreAllMocks();
    app.set({ status: null, toasts: [] });
  });

  it("saves the one setting, and has the hub's answer", async () => {
    app.set({ status: asks });
    const settings: Settings = { ...asks.settings, olderWork: "machines" };
    const sent = vi.spyOn(statusApi, "patchSettings").mockResolvedValue(settings);
    expect(await keepOnMachines()).toBe(true);
    expect(sent.mock.calls).toEqual([[{ olderWork: "machines" }]]);
    expect(hubRoom(app.get().status)).toEqual({ show: "kept", more: "add" });
    expect(app.get().toasts).toEqual([]);
  });

  it("asks again when the hub did not take it, with one line that says so", async () => {
    app.set({ status: asks });
    vi.spyOn(statusApi, "patchSettings").mockRejectedValue(new ApiError(503, { code: "unavailable" }));
    expect(await keepOnMachines()).toBe(false);
    expect(hubRoom(app.get().status).show).toBe("ask");
    expect(app.get().toasts.map((t) => [t.kind, t.text])).toEqual([["error", "Not saved. Your hub is busy. Try again in a moment."]]);
  });
});
