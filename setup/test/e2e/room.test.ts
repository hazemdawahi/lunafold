// The room at Cloudflare before the first upload (state.md §2.6): one line when everything fits, else what does not by name,
// and nothing goes up in part without the person's word.
import { describe, expect, it } from "vitest";
import { DEFAULTS, type FolderProjects, type RoomCheck } from "../../src/contract.ts";
import { SetupError } from "../../src/errors.ts";
import { at, sam } from "../helpers/sam.ts";
import { type World } from "../helpers/world.ts";
import { JoinWorld, LINE } from "../join/world.ts";

const DEV = at("~/dev");
const JOINED = DEV;
const GB = 1e9;
const SIZES: Record<string, number> = { video: 6.1 * GB, "ml/data": 1.2 * GB, shop: 0.5 * GB, api: 0.2 * GB, notes: 0.1 * GB, docs: 0.05 * GB };
/** What the program answers for these projects, less the ones in its list. */
const roomOf = (sizes: Record<string, number>, roomBytes: number, more: Partial<RoomCheck> = {}, folder = DEV) => (kept: string[]): RoomCheck => {
  let left = roomBytes;
  const here = Object.entries(sizes).filter(([path]) => !kept.includes(`${folder}/${path}`));
  const bytes = here.reduce((n, [, size]) => n + size, 0);
  const waits = new Set(here.toReversed().flatMap(([path, size]) => (size <= left ? ((left -= size), []) : [path])));
  return {
    files: here.length * 100,
    bytes,
    roomBytes,
    storage: "do",
    fits: bytes <= roomBytes && (more.tooLarge ?? []).length === 0,
    projects: here.map(([path, size]) => ({ path, files: 100, bytes: size, ...(waits.has(path) && { waits: true as const }) })),
    more: 0,
    tooLarge: [],
    tooLargeMore: 0,
    ...more,
  };
};
const LIST: FolderProjects = { projects: Object.keys(SIZES).map((path) => ({ path, name: path, lastUsedAt: null })), more: 0, complete: true };
const some = (room: ReturnType<typeof roomOf> | null): World => {
  const w = sam();
  w.rooms.set(DEV, room);
  w.projects.set(DEV, LIST);
  return w;
};
const QUESTION = /Send what fits: go/;
/** What the screen says from the look at the room on. */
const said = (w: World): string[] => w.out.slice(w.out.findIndex((l) => /would sync|files fit|could not find out|too large for your hub/.test(l)));
/** No file goes to the hub before the program starts: it does, and after the word. */
const started = (w: World): number => w.launchdBootstraps;

describe("before the first upload", () => {
  it("everything fits: one line and no question", async () => {
    const w = some(roomOf({ shop: 1.9 * GB, api: 0.2 * GB }, 3 * GB));
    await w.init();
    expect(w.out).toContain("ok Your files fit: 2 projects, 2.1 GB of 3.0 GB.");
    expect(w.prompt.asked).toEqual([]);
    expect(w.looks.filter((l) => l.startsWith("--room"))).toEqual([`--room ${DEV}`]);
    expect(started(w)).toBe(1);
  });

  it("an empty folder says nothing", async () => {
    const w = some(roomOf({}, 3 * GB, { files: 0 }));
    await w.init();
    expect(w.output()).not.toMatch(/files fit|would sync/);
    expect(started(w)).toBe(1);
  });

  it("it does not fit: how much, how much fits, the largest by name and what a person can do, all before a file goes", async () => {
    const w = some(roomOf(SIZES, 3 * GB));
    let before = -1;
    w.prompt.on(QUESTION, "go");
    const text = w.prompt.text.bind(w.prompt);
    w.prompt.text = async (q, o) => ((before = started(w)), text(q, o));
    await w.init();
    expect(before).toBe(0);
    expect(started(w)).toBe(1);
    const lines = said(w).join("\n");
    expect(lines).toContain("8.2 GB in ~/dev would sync, and 3.0 GB fits at Cloudflare.");
    expect(lines).toContain("1 video, 6.1 GB\n2 ml/data, 1.2 GB\n3 shop, 500 MB\n4 api, 200 MB\nAnd 2 more, 150 MB together.");
    expect(lines).toContain("write its name into ~/dev/.lunafoldignore.");
    expect(lines).toContain("nothing up to 10 GB, then $0.0185 per GB a month");
    expect(lines).toContain("`npx lunafold init --storage r2`");
    expect(w.prompt.asked).toEqual(["Keep some on this computer only: numbers such as 1 2. Send what fits: go. Look again: Enter"]);
    expect(lines).toContain("Not all of video goes up now. What has no room waits on this computer.");
    expect(lines).toMatch(/What waits, at any time: .*lunafold status/);
    expect(w.keptHere).toEqual([]);
  });

  it("the largest stays here: it is in the program's list, and the rest fits", async () => {
    const w = some(roomOf(SIZES, 3 * GB));
    w.prompt.on(QUESTION, "1");
    await w.init();
    expect(w.keptHere).toEqual([`${DEV}/video`]);
    expect(w.out).toContain("ok video stays on this computer only.");
    expect(w.out).toContain("ok Your files fit: 5 projects, 2.0 GB of 3.0 GB.");
    expect(w.calls.lastIndexOf("lunafold.keepHere")).toBeLessThan(w.calls.indexOf("launchd.bootstrap"));
    expect((w.state() as { keepHere?: unknown }).keepHere).toBeUndefined();
  });

  it("Enter looks again, after a folder was left out", async () => {
    const w = some(roomOf(SIZES, 3 * GB));
    w.prompt.on(QUESTION, () => (w.rooms.set(DEV, roomOf({ shop: GB }, 3 * GB)), ""));
    await w.init();
    expect(w.prompt.asked).toHaveLength(1);
    expect(w.out).toContain("ok Your files fit: 1 project, 1.0 GB of 3.0 GB.");
  });

  it("as many projects have a number as have to stay here", async () => {
    const twenty = Object.fromEntries(Array.from({ length: 20 }, (_, i) => [`p${i + 1}`, GB]));
    const w = some(roomOf(twenty, 3 * GB));
    w.prompt.on(QUESTION, Array.from({ length: 17 }, (_, i) => i + 1).join(","));
    await w.init();
    expect(said(w).join("\n")).toContain("\n17 p17, 1.0 GB\nAnd 3 more, 3.0 GB together.");
    expect(w.keptHere).toHaveLength(17);
    expect(w.out).toContain("ok Your files fit: 3 projects, 3.0 GB of 3.0 GB.");
  });

  it.each(["0", "7", "1 x", "all", "1.5"])("%j is no answer", async (typed) => {
    const w = some(roomOf(SIZES, 3 * GB));
    w.prompt.on(QUESTION, typed);
    await expect(w.init()).rejects.toThrow("enter numbers from 1 to 4, go, or nothing");
    expect([started(w), w.keptHere]).toEqual([0, []]);
  });

  it("a project that cannot stay alone is told, and the question comes again", async () => {
    const w = some(roomOf(SIZES, 3 * GB));
    w.keepFails = new SetupError("project_not_whole", "video is a part of another project.");
    w.prompt.on(QUESTION, "go").on(QUESTION, "1", 1);
    await w.init();
    expect(w.output()).toContain("video is a part of another project.");
    expect(w.output()).not.toContain("video stays on this computer only.");
    expect(w.prompt.asked).toHaveLength(2);
    expect((w.state() as { keepHere?: unknown }).keepHere).toBeUndefined();
  });

  it("a list that cannot be written ends setup, and the next run knows the choice", async () => {
    const w = some(roomOf(SIZES, 3 * GB));
    w.keepFails = "no space left on device";
    w.prompt.on(QUESTION, "1, 2");
    await expect(w.init()).rejects.toMatchObject({ code: "keep_here_failed", why: "no space left on device" });
    expect(started(w)).toBe(0);
    w.keepFails = null;
    await w.init();
    expect([w.keptHere, started(w)]).toEqual([[`${DEV}/video`, `${DEV}/ml/data`], 1]);
  });

  it("a file over the limit is named, although all the rest fits", async () => {
    const w = some(roomOf({ shop: GB }, 3 * GB, { tooLarge: [{ path: "shop/raw.mov", bytes: 7.4 * GB }], tooLargeMore: 2 }));
    w.prompt.on(QUESTION, "go");
    await w.init();
    const lines = said(w).join("\n");
    expect(lines).toContain("3 files in ~/dev are too large for your hub: 5.4 GB is the most for one. They stay on this computer. A server that you add here gets them straight from it.");
    expect(lines).toContain("shop/raw.mov, 7.4 GB\nAnd 2 more.");
    expect(lines).not.toMatch(/would sync|R2|What has no room/);
    expect(w.prompt.asked).toEqual(["Send what fits: go. Look again: Enter"]);
  });

  it("a hub with a bucket: its limit is on the dashboard, and nothing is said of a card", async () => {
    const w = some(roomOf(SIZES, GB, { storage: "r2" }));
    w.prompt.on(QUESTION, "go");
    await w.init();
    expect(said(w).join("\n")).toContain("raise the storage limit on your dashboard");
    expect(said(w).join("\n")).not.toContain("with a card");
  });

  it("more than one day of Cloudflare's free plan is said", async () => {
    const w = some(roomOf({ shop: GB }, 3 * GB, { days: true }));
    await w.init();
    expect(w.output()).toContain("The first upload can take more than a day");
    expect(w.prompt.asked).toEqual([]);
  });

  it("names cannot write on the screen", async () => {
    const w = some(roomOf({ "\u001b[31mred\u001b[0m\nevil": 9 * GB }, 3 * GB));
    w.prompt.on(QUESTION, "go");
    await w.init();
    expect(said(w).join("\n")).toContain("1 red evil, 9.0 GB");
    w.screen.check();
  });

  it.each<[string, ReturnType<typeof roomOf> | null, string]>([
    ["the program gave no answer", null, "Setup could not find out whether the files in ~/dev fit at Cloudflare."],
    ["the hub did not say", ((kept) => { const { roomBytes: _, ...rest } = roomOf(SIZES, 0)(kept); return { ...rest, fits: false }; }) as ReturnType<typeof roomOf>, "8.2 GB in ~/dev would sync. Your hub did not say how much fits."],
  ])("%s: that is said, and the person decides", async (_, room, line) => {
    const w = some(room);
    w.prompt.on(QUESTION, "go");
    await w.init();
    expect(w.output()).toContain(line);
    expect(w.prompt.asked).toHaveLength(1);
    expect(started(w)).toBe(1);
  });
});

describe("where nobody can be asked", () => {
  const script = (room = roomOf(SIZES, 3 * GB)): World => {
    const w = some(room);
    w.prompt.interactive = false;
    return w;
  };

  it("the same facts, a stop, and not one file sent; with --keep-here the same command ends", async () => {
    const w = script();
    await expect(w.init(["--folder", DEV])).rejects.toMatchObject({ code: "room_short", message: "Not everything in ~/dev can go up, so setup stopped before the first upload.", hint: expect.stringContaining("--send-what-fits") });
    expect(said(w).join("\n")).toContain("1 video, 6.1 GB");
    expect(started(w)).toBe(0);
    await w.init(["--folder", DEV, "--keep-here", "video"]);
    expect([w.keptHere, started(w)]).toEqual([[`${DEV}/video`], 1]);
    expect(w.out).toContain("ok Your files fit: 5 projects, 2.0 GB of 3.0 GB.");
  });

  it("--send-what-fits is the word: the facts are said, and what waits", async () => {
    const w = script();
    await w.init(["--folder", DEV, "--send-what-fits"]);
    expect(said(w).join("\n")).toContain("8.2 GB in ~/dev would sync, and 3.0 GB fits at Cloudflare.");
    expect(said(w).join("\n")).toContain("Not all of video goes up now. What has no room waits on this computer.");
    expect(started(w)).toBe(1);
  });

  it("everything fits: nothing is needed", async () => {
    const w = script(roomOf({ shop: GB }, 3 * GB));
    await w.init(["--folder", DEV]);
    expect(started(w)).toBe(1);
  });
});

it("after a stop for the room, a card adds the storage and the run ends", async () => {
  const w = some(roomOf(SIZES, 3 * GB));
  w.cf.notEntitled = Number.POSITIVE_INFINITY;
  w.prompt.interactive = false;
  await expect(w.init(["--folder", DEV])).rejects.toMatchObject({ code: "room_short" });
  w.cf.notEntitled = 0;
  w.prompt.interactive = true;
  w.rooms.set(DEV, roomOf(SIZES, 9 * GB, { storage: "r2" }));
  await w.init(["--storage", "r2"]);
  expect((w.state() as { bucket?: unknown }).bucket).toBeDefined();
  expect(w.out).toContain("ok Your files fit: 6 projects, 8.2 GB of 9.0 GB.");
  expect(started(w)).toBe(1);
});

describe("a computer that joins", () => {
  const back = async (): Promise<JoinWorld> => {
    const w = new JoinWorld();
    expect(await w.join([LINE])).toBe(0);
    const [old] = w.hub1.joined();
    if (old !== undefined) old.revoked = true;
    w.fs.writeSync(`${JOINED}/shop/a.txt`, "mine");
    w.rooms.set(JOINED, roomOf(SIZES, 3 * GB, {}, JOINED));
    w.projects.set(JOINED, LIST);
    return w;
  };

  it("with an empty folder is asked nothing", async () => {
    const w = new JoinWorld();
    w.rooms.set(JOINED, roomOf(SIZES, 3 * GB, {}, JOINED));
    expect(await w.join([LINE])).toBe(0);
    expect(w.looks.filter((l) => l.startsWith("--room"))).toEqual([]);
  });

  it("with files of its own hears the same, before its program starts", async () => {
    const w = await back();
    w.prompt.on(QUESTION, "1");
    const before = w.launchdBootstraps;
    expect(await w.join([])).toBe(0);
    expect(w.said).toContain("8.2 GB in ~/dev would sync, and 3.0 GB fits at Cloudflare.");
    expect(w.said).toContain("On the computer that made the hub, run");
    expect(w.said).toContain("Your files fit: 5 projects, 2.0 GB of 3.0 GB.");
    expect([w.keptHere, w.launchdBootstraps > before]).toEqual([[`${JOINED}/video`], true]);
  });

  it("without a terminal stops before that, and --keep-here or --send-what-fits is the word", async () => {
    const w = await back();
    w.prompt.interactive = false;
    const before = w.launchdBootstraps;
    expect(await w.join([])).toBe(1);
    expect(w.said).toContain("setup stopped before the first upload");
    expect(w.launchdBootstraps).toBe(before);
    expect(await w.join(["--keep-here", "video"])).toBe(0);
    expect(w.said).toContain("Your files fit: 5 projects");
    expect(w.keptHere).toEqual([`${JOINED}/video`]);
  });
});

it("the names on the screen are as many as setup shows elsewhere", () => expect(DEFAULTS.setupNamesShown).toBe(4));
