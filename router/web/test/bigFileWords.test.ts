import { describe, expect, it } from "vitest";
import type { DataComing, DataLine, DataView, Device, Entry } from "../src/contract.ts";
import { bigIn, lineAround, pathOf, withBigFiles } from "../src/files/bigRows.ts";
import { folderRows } from "../src/files/folder.ts";
import { about, bringsTo, comingWords, onlyThere, pickHint, placeWords, plain, sessionLine, wayFrom, whereWords, workPlace, type Said } from "../src/state/bigFileWords.ts";
import { machinesOf } from "../src/state/machines.ts";
import type { ProjectView } from "../src/state/projects.ts";
import { bigNews } from "../src/ui/dashboard/bigLine.ts";
import { device, LAPTOP, NS, power, SERVER, serverDevice, status } from "./helpers/hub.ts";

// What the page says of big files (src/state/bigFileWords.ts, src/ui/dashboard/bigLine.ts), and the rows they have in a folder
// (src/files/bigRows.ts).

const GB = 1e9;
const AIR = "dev_01m6b1qk4t7zc2n8r5vw3xhj9a";
const knows = { capabilities: ["data"] } as Partial<Device>;
const machinesWith = (server: Partial<Device> = {}) =>
  machinesOf(status({ devices: [device({ name: "MacBook", presence: "online", ...knows }), device({ deviceId: AIR, name: "Mac mini", primary: false, ...knows }), serverDevice({ presence: "online", ...knows, ...server })], machine: power({ state: "ready" }) }));
const machines = machinesWith();
const [mac, , box] = machines as [(typeof machines)[0], (typeof machines)[0], (typeof machines)[0]];

const line = (path: string, more: Partial<DataLine> = {}): DataLine => ({ path, size: 40 * GB, on: [LAPTOP], coming: [], ...more });
const to = (more: Partial<DataComing> & Pick<DataComing, "state">): DataComing => ({ to: SERVER, left: 40 * GB, device: LAPTOP, ...more }) as DataComing;
const view = (...lines: DataLine[]): DataView => ({ spaceId: NS, lines });
const project = (root: string, more: Partial<ProjectView> = {}): ProjectView => ({ id: root, hubId: root, spaceId: NS, root, name: root, kind: root ? "repository" : "workspace", missing: false, lastActivityAt: null, servers: null, href: "", ...more });
const projects = [project("train"), project("train/tools"), project("shop"), project("")];
const train = workPlace(NS, "train/src", projects[0]!, projects);
const words = (s: Said | null) => s && plain(s);

describe("a time", () => {
  it("is rounded, and never less than a minute", () => {
    expect([1, 60, 250, 24 * 60, 26 * 60, 56 * 60, 59 * 60, 100 * 60, 5 * 3600, 50 * 3600].map(about)).toEqual([
      "about 1 min",
      "about 1 min",
      "about 4 min",
      "about 25 min",
      "about 25 min",
      "about 55 min",
      "about 1 h",
      "about 2 h",
      "about 5 h",
      "about 2 days",
    ]);
  });
});

describe("the one sentence of the first screen", () => {
  const says = (lines: DataLine[], more = false, of = machines) => bigNews(lines, more, of, "en-US");
  const text = (...lines: DataLine[]) => says(lines)?.text;
  const ALL = [LAPTOP, SERVER];

  it("has nothing to say when more than one machine has each of them, and none that is on lacks one", () => {
    expect(says([])).toEqual({ text: "", moves: false });
    expect(says([line("a.pt", { on: ALL }), line("data", { on: [AIR, SERVER] })])).toEqual({ text: "", moves: false });
    // The Mac mini is away: what it lacks comes when it is back, as every other file.
    expect(text(line("a.pt", { on: ALL, coming: [to({ to: AIR, state: "waits", why: "asleep" })] }))).toBe("");
  });

  it("says what is on its way, where to, and for about how long where somebody knows", () => {
    const last = line("train/runs/last.pt", { coming: [to({ state: "moving", secondsLeft: 1500 })] });
    expect(says([last])).toEqual({ text: "Everything else is up to date. last.pt is coming to build-box, about 25 min.", moves: true });
    expect(text(line("a.pt", { coming: [to({ state: "moving" })] }))).toBe("Everything else is up to date. a.pt is coming to build-box.");
    // The largest by its name. What waits for its turn comes over the same line, what waits for something else does not.
    const turn = line("train/data", { size: 90 * GB, coming: [to({ state: "waits", left: 40 * GB })] });
    expect(text(last, turn)).toBe("Everything else is up to date. data/ and 1 more are coming to build-box, about 50 min.");
    expect(text(last, line("b.pt", { size: 90 * GB, coming: [to({ state: "waits", why: "no_room" })] }))).toBe("last.pt is coming to build-box, about 25 min.");
    // Of a machine that was removed nobody says anything.
    expect(text(line("a.pt", { on: ALL, coming: [to({ to: "dev_gone", state: "moving" })] }))).toBe("");
  });

  it("does not say that everything else is level while another one is only on one machine, or lacks somewhere", () => {
    const moving = line("last.pt", { coming: [to({ state: "moving", secondsLeft: 1500 })] });
    for (const other of [line("a.pt"), line("a.pt", { on: [AIR, SERVER], coming: [to({ to: LAPTOP, state: "waits", why: "costly" })] }), line("a.pt", { on: [AIR, SERVER], coming: [to({ to: LAPTOP, state: "moving" })] })]) {
      expect(text(moving, other)).toBe("last.pt is coming to build-box, about 25 min.");
    }
    expect(text(line("a.pt"), line("b.pt", { on: [AIR, SERVER], coming: [to({ to: LAPTOP, state: "waits", why: "costly" })] }))).toBe("a.pt is only on MacBook.");
  });

  it("says what one machine has alone", () => {
    expect(says([line("train/runs/last.pt")])).toEqual({ text: "Everything else is up to date. last.pt is only on MacBook.", moves: false });
    expect(text(line("a.pt"), line("b.pt"), line("c.pt"), line("d.pt", { on: ALL }))).toBe("Everything else is up to date. 3 big files are only on MacBook.");
    expect(text(line("a.pt"), line("b.pt"), line("train/data"))).toBe("Everything else is up to date. 3 big files and folders are only on MacBook.");
    expect(text(line("a.pt"), line("b.pt"), line("c.pt", { on: [SERVER] }))).toBe("Everything else is up to date. 3 big files are only on one machine each.");
    // It waits for something: it is only there all the same.
    expect(text(line("a.pt", { coming: [to({ state: "waits", why: "no_room" })] }))).toBe("Everything else is up to date. a.pt is only on MacBook.");
  });

  it("says what no machine has whole, or none has any more", () => {
    expect(text(line("train/data", { on: [] }))).toBe("Everything else is up to date. No machine has all of data/.");
    expect(text(line("a.pt", { on: ["dev_gone"] }))).toBe("Everything else is up to date. No machine has a.pt.");
    expect(text(line("a.pt", { on: [] }), line("b.pt"))).toBe("Everything else is up to date. 2 big files are on one machine at most.");
  });

  it("says what a machine that is on lacks, whatever it waits for", () => {
    const lacks = (path: string, why?: string, id = LAPTOP) => line(path, { on: [LAPTOP, AIR, SERVER].filter((x) => x !== id), coming: [to({ to: id, state: "waits", why: why as never })] });
    for (const why of ["no_path", "no_room", "costly", "paced", "month_limit", "in_use", "asleep", undefined, "moonrise"]) expect(says([lacks("a.pt", why)])).toEqual({ text: "Everything else is up to date. a.pt is not on MacBook.", moves: false });
    expect(text(lacks("a.pt", "no_path"), lacks("b.pt", "paced"))).toBe("Everything else is up to date. 2 big files are not on MacBook.");
    expect(text(lacks("a.pt", "no_path"), lacks("b.pt", "in_use", SERVER))).toBe("Everything else is up to date. 2 big files are not on every machine.");
  });

  it("does not know the rest when the hub did not name them all", () => {
    const many = Array.from({ length: 1000 }, (_, i) => line(`${i}.pt`));
    expect(says(many, true)).toEqual({ text: "1,000+ big files are only on MacBook.", moves: false });
    expect(says([line("last.pt", { coming: [to({ state: "moving" })] })], true)).toEqual({ text: "last.pt is coming to build-box.", moves: true });
    expect(says([line("a.pt", { on: ALL })], true)).toBeNull();
  });
});

describe("the line of a session", () => {
  const says = (...lines: DataLine[]) => words(sessionLine(view(...lines), train, box, machines));

  it("says what comes, where to, and for about how long where somebody knows", () => {
    expect(says(line("train/data", { coming: [to({ state: "moving", secondsLeft: 1500 })] }))).toBe("Bringing data/ to build-box, about 25 min");
    expect(says(line("train/data", { coming: [to({ state: "moving" })] }))).toBe("Bringing data/ to build-box");
    expect(says(line("train/data", { coming: [to({ state: "waits" })] }))).toBe("Bringing data/ to build-box");
    // What waits for its turn goes over the same line, one after the other.
    expect(says(line("train/base.pt", { size: 4 * GB, coming: [to({ state: "waits", left: 40 * GB })] }), line("train/data", { coming: [to({ state: "moving", secondsLeft: 1500 })] }))).toBe("Bringing data/ and 1 more to build-box, about 50 min");
  });

  it("says whose waking up it waits for, and where a file stays that has no way", () => {
    expect(says(line("train/data", { coming: [to({ state: "waits", why: "asleep" })] }))).toBe("data/ comes when MacBook wakes");
    expect(says(line("train/data", { coming: [to({ state: "waits", why: "no_path", device: undefined })] }))).toBe("data/ is only on MacBook");
    expect(says(line("train/runs/last.pt", { on: [LAPTOP, AIR], coming: [to({ state: "waits", why: "no_room" })] }))).toBe("runs/last.pt is only on MacBook and Mac mini");
  });

  it("is not there when all is there, when it is for another project or machine, and for what comes in a moment", () => {
    const moving = [to({ state: "moving", secondsLeft: 1500 })];
    expect(says(line("train/data", { on: [LAPTOP, SERVER] }))).toBeNull();
    expect(says(line("shop/data", { coming: moving }))).toBeNull();
    expect(says(line("train/tools/data", { coming: moving }))).toBeNull();
    expect(says(line("training/data", { coming: moving }))).toBeNull();
    expect(says(line("train/runs/last.pt", { on: [SERVER], coming: [to({ to: LAPTOP, state: "moving", secondsLeft: 900 })] }))).toBeNull();
    expect(says(line("train/data", { coming: [to({ state: "moving", left: 5e6, secondsLeft: 2 })] }))).toBeNull();
    // A newer version that only waits: the server works with the one that it has.
    expect(says(line("train/data", { coming: [to({ state: "waits", why: "in_use" })] }))).toBeNull();
    // The server itself is away: the box says so.
    expect(says(line("train/data", { coming: [to({ state: "waits", why: "asleep", device: SERVER })] }))).toBeNull();
    // A reason that this page does not know.
    expect(says(line("train/data", { coming: [to({ state: "waits", why: "moonrise" as never })] }))).toBeNull();
  });

  it("takes the folder of a session without a project", () => {
    const at = workPlace(NS, "loose", projects.at(-1)!, projects);
    expect([at.root, at.has("loose/data"), at.has("data"), at.has("train/data")]).toEqual(["loose", true, false, false]);
    // A workspace that is a repository itself is the project.
    const whole = [project("", { kind: "repository" }), project("train")];
    const all = workPlace(NS, "src", whole[0]!, whole);
    expect([all.root, all.has("data"), all.has("train/data")]).toEqual(["", true, false]);
  });
});

describe("the hint beside a server", () => {
  const disk = (diskFreeBytes: number, diskBytes?: number) => ({ diskFreeBytes, ...(diskBytes && { hardware: { diskBytes } }) }) as Partial<Device>;
  const hint = (server: Partial<Device>, ...lines: DataLine[]) => {
    const all = machinesWith(server);
    return words(pickHint(view(...lines), train, all.at(-1)!, all));
  };

  it("says what comes with it, and how long where something moves there now", () => {
    expect(hint({}, line("train/data"))).toBe("data/ (40 GB) comes with it");
    expect(hint({}, line("train/data"), line("train/base.pt", { size: 12 * GB }))).toBe("data/ and 1 more (52 GB) come with it");
    expect(hint({}, line("train/data", { coming: [to({ state: "moving", secondsLeft: 7200 })] }))).toBe("data/ (40 GB) comes with it, about 2 h");
    // After what another project gets first.
    expect(hint({}, line("train/data"), line("shop/data", { coming: [to({ state: "moving", secondsLeft: 3600 })] }))).toBe("data/ (40 GB) comes with it, about 2 h");
  });

  it("says when there is not enough room, with the room that stays free", () => {
    expect(hint(disk(45 * GB, 500 * GB), line("train/data"))).toBe("Not enough room for data/ (40 GB)");
    expect(hint(disk(55 * GB, 500 * GB), line("train/data"))).toBe("data/ (40 GB) comes with it");
    // 15 % of a small disk.
    expect(hint(disk(45 * GB, 20 * GB), line("train/data"))).toBe("data/ (40 GB) comes with it");
    expect(hint(disk(55 * GB, 500 * GB), line("train/data"), line("shop/data", { size: 10 * GB, coming: [to({ state: "waits", left: 10 * GB })] }))).toBe("Not enough room for data/ (40 GB)");
    expect(hint({}, line("train/data", { coming: [to({ state: "waits", why: "no_room" })] }))).toBe("Not enough room for data/ (40 GB)");
  });

  it("says nothing where the choice does not change", () => {
    expect(hint({}, line("train/data", { on: [LAPTOP, SERVER] }))).toBeNull();
    expect(hint({}, line("train/data", { size: 1e6 }))).toBeNull();
    expect(hint({}, line("shop/data"))).toBeNull();
    expect(hint({}, line("train/data", { conflictOf: { path: "train/x", deviceName: "Air", at: 1 } }))).toBeNull();
    expect(hint({ capabilities: [] }, line("train/data"))).toBeNull();
    expect(pickHint(view(line("train/data", { on: [SERVER] })), train, mac, machines)).toBeNull();
    expect(hint({}, line("train/data", { coming: [to({ state: "waits", why: "no_path" })] }))).toBe("data/ is only on MacBook");
  });
});

describe("a file's place", () => {
  it("is said in a row only where a computer has not got it", () => {
    expect(words(whereWords(line("a.pt", { on: [SERVER] }), machines))).toBe("on build-box");
    expect(words(whereWords(line("a.pt", { on: [LAPTOP, SERVER] }), machines))).toBe("on MacBook and build-box");
    expect(whereWords(line("a.pt", { on: [LAPTOP, AIR] }), machines)).toBeNull();
    expect(whereWords(line("a.pt", { on: [] }), machines)).toBeNull();
    expect(words(placeWords(line("a.pt", { on: [LAPTOP, AIR, SERVER] }), machines))).toBe("On MacBook and 2 others");
    expect(placeWords(line("a.pt", { on: ["dev_gone"] }), machines)).toBeNull();
  });

  it("says what is coming, or what it waits for, without a word of how it is done", () => {
    const says = (more: Partial<DataComing> & Pick<DataComing, "state">) => words(comingWords(to({ to: LAPTOP, device: SERVER, ...more }), machines));
    const all = [
      says({ state: "moving", secondsLeft: 240 }),
      says({ state: "moving" }),
      says({ state: "waits" }),
      ...(["asleep", "no_path", "no_room", "in_use", "costly", "paced", "month_limit", "paused", "moonrise"] as never[]).map((why) => says({ state: "waits", why })),
    ];
    expect(all).toEqual([
      "Coming to MacBook, about 4 min",
      "Coming to MacBook",
      "Coming to MacBook",
      "Comes to MacBook when build-box is on again",
      "It does not go to MacBook",
      "Not enough room on MacBook",
      "Comes to MacBook when nothing uses it there",
      "Comes to MacBook when MacBook is on another network",
      "Comes to MacBook when the work is done",
      "Comes to MacBook next month",
      "Comes to MacBook when you resume syncing on build-box",
      "Comes to MacBook later",
    ]);
    // The server that it goes to is off, and the network that costs money is the computer's.
    expect(words(comingWords(to({ state: "waits", why: "asleep", device: SERVER }), machines))).toBe("Comes to build-box when it is on again");
    expect(words(comingWords(to({ state: "waits", why: "costly" }), machines))).toBe("Comes to build-box when MacBook is on another network");
    expect(all.join(" ")).not.toMatch(/data ?set|pack|piece|manifest|relay|planner|%|\/s\b/i);
    expect(comingWords(to({ to: "dev_gone", state: "moving" }), machines)).toBeNull();
  });

  it("names the machine that had the only copy and was removed", () => {
    const gone = line("a.pt", { on: [], wasOn: "gpu-box" });
    expect([words(whereWords(gone, machines)), words(placeWords(gone, machines))]).toEqual(["was on gpu-box", "It was only on gpu-box, which was removed."]);
  });

  it("knows on which computer one command opens the way", () => {
    const stays = line("a.pt", { coming: [to({ state: "waits", why: "no_path" })] });
    const home = line("a.pt", { on: [SERVER], coming: [to({ to: AIR, state: "waits", why: "no_path", device: SERVER })] });
    const at = (l: DataLine, ways?: string[]) => wayFrom(l, ways, machines)?.name ?? null;
    expect([at(stays, []), at(home, [])]).toEqual(["MacBook", "Mac mini"]);
    // One has a way already, two computers need none that a command makes, and an older hub does not say.
    expect([at(stays, [SERVER]), at(line("a.pt", { coming: [to({ to: AIR, state: "waits", why: "no_path" })] }), []), at(stays)]).toEqual([null, null, null]);
    expect(at(line("a.pt", { coming: [to({ state: "waits", why: "no_room" })] }), [])).toBeNull();
  });

  it("says before a removal what is only there", () => {
    const files = (...sizes: number[]) => sizes.map((size, i) => ({ spaceId: NS, path: `train/runs/${"abc"[i]}.pt`, size }));
    expect(onlyThere({ files: [] })).toBeNull();
    expect(words(onlyThere({ files: files(1e8) }))).toBe("a.pt (100 MB) is only on it.");
    expect(words(onlyThere({ files: files(2e9, 1e9, 1e9) }))).toBe("a.pt and 2 more (4 GB) are only on it.");
    expect(words(onlyThere({ files: files(2e9, 1e9), more: true }))).toBe("a.pt and many more are only on it.");
  });

  it("offers one computer that would not get it by itself", () => {
    const none = () => false;
    const at = (more: Partial<DataLine>) => bringsTo(line("a.pt", { on: [SERVER], ...more }), machines, none)?.name ?? null;
    expect(at({})).toBe("MacBook");
    expect(at({ on: [SERVER, LAPTOP] })).toBe("Mac mini");
    expect(at({ on: [LAPTOP, AIR] })).toBeNull();
    expect(at({ coming: [to({ to: LAPTOP, state: "waits", why: "costly" })] })).toBe("MacBook");
    expect(at({ coming: [to({ to: LAPTOP, state: "moving" }), to({ to: AIR, state: "waits", why: "asleep" })] })).toBeNull();
    expect(bringsTo(line("a.pt", { on: [SERVER] }), machines, (id) => id === LAPTOP)?.name).toBe("Mac mini");
    const older = machinesOf(status({ devices: [device({ name: "MacBook" }), serverDevice()] }));
    expect(bringsTo(line("a.pt", { on: [SERVER] }), older, none)).toBeNull();
    expect(at({ on: [], wasOn: "gpu-box" }), "nobody has it").toBeNull();
  });
});

describe("the rows of a folder with big files", () => {
  const entry = (path: string, more: Partial<Entry> = {}): Entry => ({ path, kind: "file", version: 1, size: 1, mtimeMs: 1, etag: `"${path}"`, deviceName: "Laptop", conflictOf: null, ...more }) as Entry;
  const all = view(line("train/data"), line("train/runs/a/last.pt"), line("train/runs/b.pt"), line("train/base.pt"), line("train/was.bin"), line("shop/x.bin"));
  const listed = [entry("train/src", { kind: "dir" }), entry("train/README.md"), entry("train/was.bin", { data: true }), entry("train/gone.bin", { data: true })];
  const rows = (more: Partial<Parameters<typeof withBigFiles>[2]> = {}) => withBigFiles(folderRows(listed, []), bigIn(all, "train"), { whole: true, upTo: null, max: 200, ...more });

  it("stand among the others, folders first, in the order of the names", () => {
    expect(rows().rows.map((r) => [pathOf(r), "entry" in r ? "entry" : r.folder ? "folder" : "file"])).toEqual([
      ["train/data", "folder"],
      ["train/runs", "folder"],
      ["train/src", "entry"],
      ["train/README.md", "entry"],
      ["train/base.pt", "file"],
      ["train/was.bin", "file"],
    ]);
    // With more of them than the hub said, nobody can tell whether one without a line was deleted.
    expect(rows({ whole: false }).rows.map(pathOf)).toContain("train/gone.bin");
    expect([...bigIn(all, "").keys()].sort()).toEqual(["shop", "train"]);
  });

  it("show a part at a time, and never past the end of what was read of a long folder", () => {
    expect(rows({ max: 1 })).toMatchObject({ more: true });
    expect(rows({ upTo: "train/c" }).rows.map(pathOf)).not.toContain("train/runs");
  });

  it("know the folder that a file inside belongs to", () => {
    expect(lineAround(all, "train/data/images/1.png")?.path).toBe("train/data");
    expect(lineAround(all, "train/base.pt/x")).toBeNull();
    expect(lineAround(null, "train/data/x")).toBeNull();
  });

  it("are quick to find among 5,000", () => {
    const many = view(...Array.from({ length: 5000 }, (_, i) => line(`train/runs/${String(i).padStart(4, "0")}.pt`)));
    const big = bigIn(many, "train/runs");
    expect(big.size).toBe(5000);
    expect(withBigFiles([], big, { whole: true, upTo: null, max: 200 })).toMatchObject({ more: true, rows: { length: 200 } });
  });
});
