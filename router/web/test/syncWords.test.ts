import { afterEach, describe, expect, it } from "vitest";
import { D, type Device, type DeviceSync, type DeviceSyncProblem, type Warning, type WarningCode } from "../src/contract.ts";
import { app } from "../src/state/app.ts";
import { machinesOf } from "../src/state/machines.ts";
import { behindWords, syncAlert } from "../src/state/syncAlert.ts";
import { heldBack, heldWords, isFileWarning, loneFiles, syncSentence } from "../src/state/syncWords.ts";
import { placeWarnings } from "../src/state/warnings.ts";
import { warningLine, warningWords } from "../src/state/warningWords.ts";
import { noRoomWords, waitsForYesWords } from "../src/ui/machines/connects.ts";
import { device, LAPTOP, NS, SERVER, serverDevice, status } from "./helpers/hub.ts";

// What the pages say of a machine's files (src/state/syncWords.ts, syncAlert.ts), sentence by sentence: one and many, a
// clock of twelve hours and one of twenty-four, a number with a comma and one with a point.

const NOW = new Date(2026, 11, 22, 18, 0).getTime();
const HOUR = 3_600_000;
const at = (h: number, min = 0, day = 22) => new Date(2026, 11, day, h, min).getTime();
/** Node writes a narrow space before AM and PM. */
const plain = (text: string | null) => text?.replace(/[\u00a0\u202f]/g, " ") ?? null;

const spaces = [{ spaceId: NS, name: "dev" }];
const sync = (patch: Partial<DeviceSync>): DeviceSync => ({ reportedAt: NOW, state: "in_sync", up: 0, down: 0, ...patch });
const say = (patch: Partial<DeviceSync>, named = false, locale = "en-US", noRoom = 0) => plain(syncSentence(sync(patch), { spaces, named, noRoom, now: NOW }, locale));

describe("how far a machine's files are", () => {
  it("says in sync only when the hub does, and never alone over a file that is not", () => {
    expect(say({ state: "in_sync" })).toBe("In sync.");
    expect(say({ state: "in_sync" }, true)).toBe("Everything else is in sync.");
    expect(say({ state: "error", up: 2, problemCount: 2, errorCode: "insufficient_storage" }, true)).toBe("Everything else is in sync.");
    for (const state of ["unknown", "brand_new" as never] as const) expect(say({ state, up: 3, down: 4 })).toBeNull();
    expect(syncSentence(undefined, { spaces, named: false, noRoom: 0, now: NOW })).toBeNull();
  });

  it("never says in sync alone while a warning of that machine names what is not", () => {
    const warning = (code: WarningCode, deviceId = LAPTOP, details: object = {}): Warning => ({ code, message: "", deviceId, details: { spaceId: NS, path: "shop/a", ...details } }) as Warning;
    const own = (...list: Warning[]) => ((s) => heldBack(s.m, s.warnings))(seen({}, list));
    for (const [reason, named] of [["unsigned", true], ["replaced", false]] as const) expect(own({ ...warning("change_not_used"), details: { reason } }), reason).toEqual({ named, noRoom: 0 });
    for (const code of ["invalid_name", "settings_contains_secret", "unsafe_path", "protected_change_pending", "git_locked", "gitdir_outside_space", "setup_held"] as const) expect(own(warning(code)), code).toEqual({ named: true, noRoom: 0 });
    // These say something else of a file: it is in sync, or it never was meant to be.
    for (const code of ["project_file_contains_secret", "delete_kept", "conflict_branch", "config_files_skipped"] as const) expect(own(warning(code)), code).toEqual({ named: false, noRoom: 0 });
    expect(own(warning("unsafe_path", SERVER))).toEqual({ named: false, noRoom: 0 });
    expect(own(warning("unsafe_path", LAPTOP, { rule: "disk_full", count: 5 }), warning("unsafe_path", LAPTOP, { rule: "disk_full" }))).toEqual({ named: true, noRoom: 6 });
  });

  it("counts what moves, one and many", () => {
    expect(say({ state: "moving" })).toBe("Looking through its files.");
    expect(say({ state: "moving", up: 1 })).toBe("Sending 1 file.");
    expect(say({ state: "moving", up: 3 })).toBe("Sending 3 files.");
    expect(say({ state: "moving", down: 1 })).toBe("Getting 1 file.");
    expect(say({ state: "moving", down: 8100 })).toBe("Getting 8,100 files.");
    expect(say({ state: "moving", down: 8100 }, false, "de-DE")).toBe("Getting 8.100 files.");
    expect(say({ state: "moving", up: 3, down: 212 })).toBe("Sending 3 files, getting 212.");
  });

  it("says of the rest beside a refused file that it waits", () => {
    const refused = (patch: Partial<DeviceSync>) => say({ state: "error", problemCount: 2, errorCode: "insufficient_storage", ...patch }, true);
    expect(refused({ up: 3 })).toBe("1 more file waits.");
    expect(refused({ up: 5 })).toBe("3 more files wait.");
    expect(refused({ up: 2, down: 1 })).toBe("Getting 1 file.");
    expect(refused({ up: 5, down: 212 })).toBe("Getting 212 files. 3 more files wait.");
    // That the hub is silent, or that something is wrong there, is more than that one file.
    expect(refused({ up: 2, errorCode: "unavailable" })).toBe("Syncing stopped there: your hub does not answer. It tries again.");
    expect(refused({ up: 2, errorCode: "internal" })).toBe("Syncing stopped there: something went wrong. It tries again.");
  });

  it("says when it was in sync last, and of what moves only after a while", () => {
    const last = NOW - D.webRefusedShowAfterMs;
    expect(say({ state: "moving", down: 212, lastSyncAt: last })).toBe("Getting 212 files. Last in sync: 5:00 PM.");
    expect(say({ state: "moving", down: 212, lastSyncAt: last + 1 })).toBe("Getting 212 files.");
    expect(say({ state: "paused", pausedReason: "user", pausedUntil: at(20), lastSyncAt: at(17, 58) })).toBe("Sync is paused there until 8:00 PM. Last in sync: 5:58 PM.");
    expect(say({ state: "folder_missing", spaceId: NS, lastSyncAt: at(18, 20, 21) })).toBe("The folder dev is missing there. Last in sync: yesterday, 6:20 PM.");
    expect(say({ state: "waiting", spaceId: NS, lastSyncAt: at(9, 0, 16) })).toBe("Its files wait for your answer on Home. Last in sync: Dec 16.");
    expect(say({ state: "error", up: 1, errorCode: "unavailable", lastSyncAt: at(17, 58) }, false, "de-DE")).toBe("Syncing stopped there: your hub does not answer. It tries again. Last in sync: 17:58.");
    // One time in a sentence is enough.
    expect(say({ state: "behind", up: 3, lastSyncAt: at(18, 20, 21) })).toBe("3 files are only there. They come when it is back. Last in sync: yesterday, 6:20 PM.");
    expect(say({ state: "behind", down: 2, behindSince: at(14, 2), lastSyncAt: at(14) })).toBe("2 changes behind since 2:02 PM. It catches up when it is back.");
    for (const state of ["in_sync", "unknown"] as const) expect(say({ state, lastSyncAt: at(9) }) ?? "").not.toContain("Last");
  });

  it("says why nothing moves", () => {
    expect(say({ state: "paused", pausedReason: "user", pausedUntil: at(20) })).toBe("Sync is paused there until 8:00 PM.");
    expect(say({ state: "paused", pausedReason: "user", pausedUntil: at(20) }, false, "de-DE")).toBe("Sync is paused there until 20:00.");
    expect(say({ state: "paused" })).toBe("Sync is paused there.");
    expect(say({ state: "paused", pausedReason: "space_too_large", spaceId: NS })).toBe("The folder dev is too big for its disk.");
    expect(say({ state: "folder_missing", spaceId: NS })).toBe("The folder dev is missing there.");
    expect(say({ state: "folder_missing", spaceId: "spc_gone" })).toBe("Its folder is missing there.");
    expect(say({ state: "waiting", spaceId: NS })).toBe("Its files wait for your answer on Home.");
    expect(say({ state: "waiting", waiting: { files: 8100, bytes: 1, for: "room" } })).toBe("8,100 files wait for room in your hub.");
    expect(say({ state: "waiting", waiting: { files: 1, bytes: 1, for: "room" } })).toBe("1 file waits for room in your hub.");
    // The next midnight is tomorrow, and needs no date.
    expect(say({ state: "waiting", waiting: { files: 8100, bytes: 1, for: "day", until: at(1, 0, 23) } })).toBe("8,100 files wait until 1:00 AM: today's free limit is used up.");
    expect(say({ state: "waiting", waiting: { files: 1, bytes: 1, for: "day", until: at(1, 0, 23) } }, false, "de-DE")).toBe("1 file waits until 01:00: today's free limit is used up.");
  });

  describe("without sessions of our own", () => {
    afterEach(() => app.set({ ourSessions: true }));
    it("says of a missing folder what to do, on the page where the first screen leads", () => {
      app.set({ ourSessions: false });
      expect(say({ state: "folder_missing", spaceId: NS })).toBe("The folder dev is missing there. Put it back there, and syncing goes on.");
      expect(say({ state: "folder_missing", spaceId: "spc_gone", lastSyncAt: at(18, 20, 21) })).toBe("Its folder is missing there. Put it back there, and syncing goes on. Last in sync: yesterday, 6:20 PM.");
    });
  });

  it("says why it stopped, in one of five ways", () => {
    const stopped = (errorCode?: DeviceSync["errorCode"]) => say({ state: "error", up: 1, spaceId: NS, errorCode });
    expect(stopped("insufficient_storage")).toBe("Syncing stopped there: your hub is full. It tries again.");
    expect(stopped("upload_budget_exceeded")).toBe("Syncing stopped there: your hub is full. It tries again.");
    expect(stopped("platform_quota_exceeded")).toBe("Syncing stopped there: today's free limit is used up. It tries again.");
    expect(stopped("internal")).toBe("Syncing stopped there: something went wrong. It tries again.");
    for (const code of ["unavailable", "rate_limited", "provider_unavailable"] as const) expect(stopped(code)).toBe("Syncing stopped there: your hub does not answer. It tries again.");
    expect(stopped("bad_request")).toBe("Syncing stopped there: your hub refused it. It tries again.");
    expect(stopped()).toBe("Syncing stopped there: your hub refused it. It tries again.");
  });

  it("says that only what has no room waits: all else goes on", () => {
    const waits = (files: number, errorCode: DeviceSync["errorCode"], why: "room" | "day" = "room") => say({ state: "error", up: files, spaceId: NS, errorCode, waiting: { files, bytes: 1, for: why } });
    expect(waits(300, "insufficient_storage")).toBe("300 files wait for room in your hub.");
    expect(waits(1, "insufficient_storage")).toBe("1 file waits for room in your hub.");
    expect(waits(3, "unavailable")).toBe("Syncing stopped there: your hub does not answer. It tries again.");
    expect(waits(3, "platform_quota_exceeded", "day")).toBe("Syncing stopped there: today's free limit is used up. It tries again.");
  });

  it("names its own full disk, and not the hub", () => {
    const full = (patch: Partial<DeviceSync>, n: number) => say(patch, true, "en-US", n);
    expect(full({ state: "error", down: 5, errorCode: "insufficient_storage" }, 5)).toBe("Its disk is full: 5 files wait for room.");
    expect(full({ state: "moving", down: 1 }, 1)).toBe("Its disk is full: 1 file waits for room.");
    expect(full({ state: "folder_missing", spaceId: NS }, 5)).toBe("The folder dev is missing there.");
  });

  it("says of an agent's own files that they are its", () => {
    const agent = { agent: "codex", up: 1, down: 0, state: "error" } as const;
    expect(say({ state: "error", up: 1, errorCode: "bad_request", agentFiles: [{ agent: "claude", state: "moving", up: 0, down: 2 }, { ...agent, errorCode: "bad_request" }] })).toBe("Syncing Codex's files stopped there: your hub refused it. It tries again.");
    expect(say({ state: "error", up: 1, problemCount: 1, agentFiles: [agent] })).toBe("Syncing Codex's files stopped there: your hub refused it. It tries again.");
    // The folder's own trouble comes first.
    expect(say({ state: "error", up: 2, spaceId: NS, errorCode: "platform_quota_exceeded", agentFiles: [agent] })).toBe("Syncing stopped there: today's free limit is used up. It tries again.");
  });

  it("says what a machine that is away lacks, and since when", () => {
    const away = (patch: Partial<DeviceSync>, locale?: string) => say({ state: "behind", ...patch }, false, locale);
    expect(away({ down: 212, behindSince: at(14, 2) })).toBe("212 changes behind since 2:02 PM. It catches up when it is back.");
    expect(away({ down: 212, behindSince: at(18, 20, 21) })).toBe("212 changes behind since yesterday, 6:20 PM. It catches up when it is back.");
    expect(away({ down: 1, behindSince: at(18, 20, 21) }, "de-DE")).toBe("1 change behind since yesterday, 18:20. It catches up when it is back.");
    expect(away({ down: 212, behindSince: at(9, 0, 16) })).toBe("212 changes behind since Dec 16. It catches up when it is back.");
    expect(away({ down: 2 })).toBe("2 changes behind. It catches up when it is back.");
    expect(away({ up: 3 })).toBe("3 files are only there. They come when it is back.");
    expect(away({ up: 1 })).toBe("1 file is only there. It comes when it is back.");
    expect(away({ up: 3, down: 212, behindSince: at(14, 2) })).toBe("212 changes behind since 2:02 PM, and 3 files are only there. It catches up when it is back.");
  });
});

const problem = (patch: Partial<DeviceSyncProblem>): DeviceSyncProblem => ({ spaceId: NS, path: "data/set.bin", code: "insufficient_storage", since: NOW - HOUR, ...patch });
const invalid = (path: string, rule: string, more: object = {}): Warning => ({ code: "invalid_name", message: "", deviceId: LAPTOP, details: { spaceId: NS, path, rule, ...more } });

function seen(patch: Partial<DeviceSync> | undefined, warnings: Warning[] = [], own: Partial<Device> = {}) {
  const s = status({ devices: [device({ name: "MacBook", presence: "online", ...(patch && { fileSync: sync(patch) }), ...own }), serverDevice()], spaces: [{ ...status().spaces[0]!, spaceId: NS }], warnings });
  const machines = machinesOf(s);
  return { m: machines[0]!, warnings: placeWarnings(s, { machines, sessions: {}, now: NOW }) };
}
const lines = (patch: Partial<DeviceSync> | undefined, warnings: Warning[] = [], own: Partial<Device> = {}, locale = "en-US", ownPage = false) => {
  const { m, warnings: placed } = seen(patch, warnings, own);
  const { files, more } = loneFiles(m, placed, NOW, ownPage, locale);
  return { files: files.map((f) => plain(f.line)), more };
};
const refused = (patch: Partial<DeviceSyncProblem>, own: Partial<Device> = {}, locale?: string) => lines({ state: "error", up: 1, problemCount: 1, problems: [problem(patch)] }, [], own, locale).files;

describe("the files that are only on one machine", () => {
  it("each has a line with its reason, and when it is tried again", () => {
    expect(refused({ retryAt: at(18, 30) })).toEqual(["data/set.bin is only on MacBook: your hub is full. It tries again at 6:30 PM."]);
    expect(refused({ retryAt: at(18, 30) }, {}, "de-DE")).toEqual(["data/set.bin is only on MacBook: your hub is full. It tries again at 18:30."]);
    expect(refused({ code: "upload_budget_exceeded", retryAt: at(9, 0, 28) })).toEqual(["data/set.bin is only on MacBook: your hub is full. It tries again on Dec 28."]);
    expect(refused({ code: "platform_quota_exceeded", retryAt: at(1, 0, 23) })).toEqual(["data/set.bin is only on MacBook: today's free limit is used up. It tries again at 1:00 AM."]);
    expect(refused({ code: "too_large", path: "video.mov" })).toEqual(["video.mov is only on MacBook: too big to sync."]);
    const noRoom = (more: object) => lines({ state: "waiting" }, [invalid("p1/film.mp4", "no_room", { bytes: 5e9, limit: 4e9, ...more })]).files;
    expect(noRoom({ limit: 9e9 })).toEqual(["p1/film.mp4 is only on MacBook: your hub has no room for 5 GB. It holds up to 9 GB. Make room, or leave it out with a line in .lunafoldignore."]);
    // More than it ever holds: no room that a person makes is enough.
    expect(noRoom({})).toEqual(["p1/film.mp4 is only on MacBook: your hub has no room for 5 GB. It holds up to 4 GB. Add a card at Cloudflare for more, or leave it out with a line in .lunafoldignore."]);
    expect(noRoom({ path: "p1/.git", project: "p1", limit: 0 })).toEqual(["The newest commits of p1 are only on MacBook: your hub has no room for 5 GB. Make room, or leave it out with a line in .lunafoldignore."]);
    expect(refused({ code: "invalid_path", path: "a:b.txt" })).toEqual(["a:b.txt is only on MacBook: its name cannot sync. Give it another name."]);
    expect(refused({ code: "case_conflict", path: "A.txt" })).toEqual(["A.txt is only on MacBook: its name cannot sync. Give it another name."]);
    expect(refused({ code: "locked", path: "report.docx" })).toEqual(["report.docx is only on MacBook: another program has it locked."]);
    expect(refused({ code: "bad_request", retryAt: at(18, 30) })).toEqual(["data/set.bin is only on MacBook: your hub refused it. It tries again at 6:30 PM."]);
    expect(refused({ code: "brand_new" as never })).toEqual(["data/set.bin is only on MacBook: your hub refused it. It tries again."]);
    // Its time is over, or it is away and tries nothing.
    expect(refused({ retryAt: NOW - 1 })).toEqual(["data/set.bin is only on MacBook: your hub is full. It tries again."]);
    expect(refused({ retryAt: at(18, 30) }, { presence: "sleeping", lastSeenAt: NOW - HOUR })).toEqual(["data/set.bin is only on MacBook: your hub is full."]);
  });

  it("has the ones that cannot sync at all by their rule, and names none twice", () => {
    const warnings = [invalid("video.mov", "maxFileBytes", { bytes: 6.2 * 1024 ** 3 }), invalid("a:b.txt", "segment"), invalid(".claude/settings.json", "invalid_json"), invalid("old.mov", "maxFileBytes"), invalid("shop/db", "unreadable")];
    const own = { state: "error", up: 2, problemCount: 2, problems: [problem({}), problem({ path: "video.mov", code: "too_large" })] } as const;
    expect(lines({ ...own, problems: [...own.problems] }, warnings).files).toEqual([
      "data/set.bin is only on MacBook: your hub is full. It tries again.",
      "video.mov is only on MacBook: too big to sync (6.2 GB).",
      "a:b.txt is only on MacBook: its name cannot sync. Give it another name.",
      ".claude/settings.json is not valid JSON. The file does not sync until you repair it on MacBook.",
      "old.mov is only on MacBook: too big to sync.",
      "Lunafold may not read shop/db on MacBook, so it does not sync.",
    ]);
    // Its own page has its name in the title.
    expect(lines({ ...own, problems: [...own.problems] }, warnings, {}, "en-US", true).files).toEqual([
      "data/set.bin is only there: your hub is full. It tries again.",
      "video.mov is only there: too big to sync (6.2 GB).",
      "a:b.txt is only there: its name cannot sync. Give it another name.",
      ".claude/settings.json is not valid JSON. The file does not sync until you repair it there.",
      "old.mov is only there: too big to sync.",
      "Lunafold may not read shop/db there, so it does not sync.",
    ]);
    // An older hub says nothing of a machine's files, and still which cannot sync.
    expect(lines(undefined, [invalid("a:b.txt", "segment")]).files).toEqual(["a:b.txt is only on MacBook: its name cannot sync. Give it another name."]);
    const placed = seen(undefined, [invalid("a:b.txt", "segment"), { code: "git_locked", message: "", deviceId: LAPTOP, details: null }]).warnings;
    expect(placed.map(isFileWarning)).toEqual([true, false]);
  });

  it("says what helps with an object of git that is over the limit, and with a file that never goes up", () => {
    const line = (path: string, rule: string, more: object = {}) => lines({}, [invalid(path, rule, more)]).files;
    const big = { bytes: 6.2 * 1024 ** 3 };
    expect(line("p1/.git/objects/pack/pack-1.pack", "maxFileBytes", { ...big, project: "p1" })).toEqual([
      "The newest commits of p1 are only on MacBook, since p1/.git/objects/pack/pack-1.pack is too big to sync (6.2 GB). Run `git repack -adk --max-pack-size=4g` in p1, then its commits go. To leave them out, add its .git folder to .lunafoldignore.",
    ]);
    // One object is no smaller in another pack.
    expect(line("p1/.git/objects/ab/cd", "maxFileBytes", { ...big, project: "p1" })).toEqual([
      "The newest commits of p1 are only on MacBook, since p1/.git/objects/ab/cd is too big to sync (6.2 GB). To leave them out, add its .git folder to .lunafoldignore.",
    ]);
    expect(line("p1/.git/lfs/objects/ab/cd/abcd", "maxFileBytes", big)).toEqual(["p1/.git/lfs/objects/ab/cd/abcd is only on MacBook: too big to sync (6.2 GB). The commits go on without it."]);
    expect(line("p1/run.log", "not_whole")).toEqual(["p1/run.log is only on MacBook: it changes each time that it is about to go up. Close the program that writes it, then it goes."]);
    expect(line("p1/.git/refs/heads/main", "commits_left_out")).toEqual(["The branch main of p1 is only on MacBook: a line in .lunafoldignore leaves its commits out. Take that line away, or leave out the whole .git folder."]);
  });

  it("counts all that wait for room, and not only the ones that are named", () => {
    const named = [invalid("p1/a", "no_room", { bytes: 3000 }), invalid("p1/b", "no_room", { bytes: 3000 })];
    const waits = { state: "error", errorCode: "insufficient_storage", up: 300, waiting: { files: 300, bytes: 9e5, for: "room" } } as const;
    expect(lines(waits, named).more).toBe(298);
    expect(lines({ ...waits, waiting: { files: 1, bytes: 3000, for: "room" } }, named).more).toBe(0);
    expect(lines(waits, [invalid("a:b.txt", "segment")]).more).toBe(0);
  });

  it("counts the ones that the hub does not name, and is still where nobody knows", () => {
    expect(lines({ state: "error", up: 40, problemCount: 40, problems: [problem({}), problem({ path: "b" })] }).more).toBe(38);
    expect(lines({ state: "unknown", up: 1, problemCount: 1, problems: [problem({})] })).toEqual({ files: [], more: 0 });
  });

  it("only counts what waits for an answer on Home", () => {
    const secret = (path: string): Warning => ({ code: "settings_contains_secret", message: "", deviceId: LAPTOP, details: { path } });
    const held = (list: Warning[]) => ((s) => heldWords(s.m, s.warnings))(seen({}, list));
    expect(held([])).toBeNull();
    expect(held([secret("a")])).toBe("1 file waits for your answer on Home.");
    expect(held([secret("a"), secret("b")])).toBe("2 files wait for your answer on Home.");
    const review = (paths?: string[]): Warning => ({ code: "protected_change_pending", message: "", deviceId: LAPTOP, details: { spaceId: NS, ...(paths && { paths }) } });
    expect(held([review([".vscode/tasks.json", ".git/config"]), secret("a")])).toBe("3 files wait for your answer on Home.");
    expect(held([review()])).toBe("1 file waits for your answer on Home.");
    // This one syncs all the same.
    expect(held([{ ...secret("a"), code: "project_file_contains_secret" }])).toBeNull();
  });
});

describe("a warning about the folder itself", () => {
  const words = (code: WarningCode, details: object) => warningLine(warningWords(seen(undefined, [{ code, message: "A code.", deviceId: LAPTOP, details } as Warning]).warnings[0]!));
  it("names the folder, and where the reason is", () => {
    const name = status().spaces[0]!.name;
    expect(words("unsafe_path", { spaceId: NS, rule: "refused_folder" })).toBe(`The folder ${name} does not sync on MacBook. Run \`lunafold doctor\` there: it says why.`);
    expect(words("unsafe_path", { spaceId: NS })).toBe(`The folder ${name} does not sync on MacBook. It, or a folder above it, is a link there.`);
    expect(words("unsafe_path", { spaceId: "spc_gone", rule: "refused_folder" })).toMatch(/^A linked folder does not sync on MacBook\./);
    expect(words("unsafe_path", { spaceId: NS, path: "a", rule: "no_permission" })).toBe("a is not on MacBook: Lunafold may not write there.");
    expect(words("unsafe_path", { spaceId: NS, path: "a", rule: "big_files_closed" })).toBe("a is not on MacBook: big files do not work there now.");
    expect(words("invalid_name", { spaceId: NS, path: "db", rule: "unreadable" })).toBe("Lunafold may not read db on MacBook, so it does not sync.");
  });
});

describe("a list of machines", () => {
  const alert = (patch?: Partial<DeviceSync>, locale = "en-US") => plain(syncAlert(seen(patch).m, NOW, locale));
  const old = NOW - D.webRefusedShowAfterMs;

  it("speaks only of a folder that is missing, a pause, and files that the hub refuses for long", () => {
    for (const quiet of [undefined, {}, { state: "moving", up: 4, down: 9 }, { state: "waiting" }, { state: "behind", down: 212 }, { state: "unknown", problems: [problem({ since: 1 })] }] as const) expect(alert(quiet as Partial<DeviceSync>)).toBeNull();
    expect(alert({ state: "folder_missing", spaceId: NS })).toBe("Its folder is missing");
    expect(alert({ state: "paused", pausedReason: "user", pausedUntil: at(20) })).toBe("Sync paused until 8:00 PM");
    expect(alert({ state: "paused", pausedReason: "user", pausedUntil: at(20) }, "de-DE")).toBe("Sync paused until 20:00");
    expect(alert({ state: "paused", pausedReason: "space_too_large", spaceId: NS })).toBe("Too big for its disk");
    expect(alert({ state: "error", problemCount: 1, problems: [problem({ since: old + 1 })] })).toBeNull();
    expect(alert({ state: "error", problemCount: 1, problems: [problem({ since: old })] })).toBe("Some files are only there");
    expect(alert({ state: "error", problemCount: 2, problems: [problem({ since: old }), problem({ since: old })] })).toBe("Some files are only there");
    expect(alert({ state: "error", problemCount: 8100, problems: [problem({ since: old })] }, "de-DE")).toBe("Some files are only there");
    expect(alert({ state: "error", problemCount: 9, problems: [problem({ since: old }), problem({})].map((p, i) => (i ? { ...p, since: NOW } : p)) })).toBe("Some files are only there");
  });

  it("says how far behind one is where the next session picks its machine", () => {
    const behind = (patch?: Partial<DeviceSync>, locale?: string) => behindWords(seen(patch).m, locale);
    expect(behind({ state: "behind", down: 212 })).toBe("212 changes behind");
    expect(behind({ state: "behind", down: 1 })).toBe("1 change behind");
    expect(behind({ state: "behind", down: 8100 }, "de-DE")).toBe("8.100 changes behind");
    for (const quiet of [undefined, {}, { state: "behind", up: 3 }, { state: "moving", down: 3 }] as const) expect(behind(quiet as Partial<DeviceSync>)).toBeNull();
  });
});

describe("a server and the whole folder (whole-folder.md)", () => {
  it("waits for the yes, with the one command that asks for it", () => {
    expect(waitsForYesWords({ address: "sam@gpu-box" })).toBe("It waits for your yes. To give it, type on your computer: `npx lunafold add sam@gpu-box`");
    for (const address of [undefined, "", "x; reboot", "-oProxyCommand=id"]) expect(waitsForYesWords({ address })).toBe("It waits for your yes. To give it, type on your computer, with your server's address in place of user@server: `npx lunafold add user@server`");
    expect(syncAlert({ device: { ...seen({ state: "in_sync" }).m.device!, waitsForYes: {} } }, NOW)).toBe("Waits for your yes");
  });

  it("without room says both numbers", () => {
    expect(noRoomWords({ spaceBytes: 2.1e9, freeBytes: 3e9 })).toBe("It has too little room: your projects are 2.1 GB, and it has 3 GB free, of which Lunafold fills at most 40 %.");
  });
});
