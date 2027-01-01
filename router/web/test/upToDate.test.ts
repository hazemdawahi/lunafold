import { describe, expect, it } from "vitest";
import guardExample from "../../../contracts/examples/state/GuardConfirmation.json";
import type { Device, DeviceSync, DeviceSyncProblem, GuardConfirmation, MachinePower, Warning, WarningCode } from "../src/contract.ts";
import { machinesOf } from "../src/state/machines.ts";
import { placeWarnings } from "../src/state/warnings.ts";
import { upToDate, type WorkspaceSeen } from "../src/state/upToDate.ts";
import { device, LAPTOP, NS, power, SERVER, serverDevice, status } from "./helpers/hub.ts";

// The one sentence under "My workspace" (src/state/upToDate.ts; contracts/DECISIONS.md D-1063), rule by rule in the order in
// which they win. A person closes his laptop on "Everything is up to date.": it is never said when it may be false.

const NOW = new Date(2026, 11, 22, 18, 0).getTime();
const at = (h: number, min = 0, day = 22) => new Date(2026, 11, day, h, min).getTime();
const PC = "dev_01m3f0e8y8fyaaajtar921pc00";
const FINE = "Everything is up to date.";
const NAMES: Record<string, string> = { [LAPTOP]: "MacBook Air", [PC]: "My PC", [SERVER]: "gpu-box" };

type Sync = Partial<DeviceSync> | null;
interface Is {
  sync?: Sync;
  presence?: Device["presence"];
  lastSeenAt?: number | null;
}
const fileSync = (s: Sync | undefined): Pick<Device, "fileSync"> => (s === null ? {} : { fileSync: { reportedAt: NOW, state: "in_sync", up: 0, down: 0, ...s } });
const about = ({ sync, presence = "online", lastSeenAt = NOW }: Is): Partial<Device> => ({ presence, lastSeenAt, ...fileSync(sync) });

/** The workspace of three machines: what is not given is on and in sync. */
function workspace(is: { mac?: Is; pc?: Is; box?: Is }, warnings: Warning[] = [], patch: Partial<WorkspaceSeen> = {}): WorkspaceSeen {
  const devices = [
    device({ deviceId: LAPTOP, name: NAMES[LAPTOP], primary: true, agents: [], ...about(is.mac ?? {}) }),
    device({ deviceId: PC, name: NAMES[PC], primary: false, agents: [], ...about(is.pc ?? {}) }),
    serverDevice({ deviceId: SERVER, name: NAMES[SERVER], agents: [], ...about(is.box ?? {}) }),
  ];
  const s = status({ devices, warnings, machine: power({ deviceId: SERVER }) });
  const machines = machinesOf(s);
  return { machines, warnings: placeWarnings(s, { machines, sessions: {}, now: NOW }), spaces: [{ spaceId: NS, name: "dev" }], guards: [], atWork: new Set(), big: { text: "", moves: false }, live: true, now: NOW, ...patch };
}
const guard = (patch: Partial<GuardConfirmation> = {}, id = PC): GuardConfirmation => ({ ...(guardExample as GuardConfirmation), state: "pending", principal: { kind: "device", id, name: NAMES[id]! }, ...patch });
/** Node writes a narrow space before AM and PM. */
const say = (seen: WorkspaceSeen, locale = "en-US") => {
  const line = upToDate(seen, locale);
  return line && { ...line, text: line.text.replace(/[\u00a0\u202f]/g, " ") };
};
const text = (...of: Parameters<typeof workspace>) => say(workspace(...of))?.text ?? null;
const warning = (code: WarningCode, deviceId: string, details: object = {}): Warning => ({ code, message: "", deviceId, details: { spaceId: NS, path: "shop/a", ...details } }) as Warning;
const refused = (...paths: string[]): Pick<DeviceSync, "problems" | "problemCount"> => ({
  problems: paths.map((path): DeviceSyncProblem => ({ path, spaceId: NS, code: "too_large", since: at(9) }) as DeviceSyncProblem),
  problemCount: paths.length,
});
const page = (id: string) => `#/machines/${id}`;

describe("the one sentence", () => {
  it("0: is on its way without the hub's own answer, and is not there while no machine has ever reported", () => {
    expect(say(workspace({}))?.text).toBe(FINE);
    expect(say(workspace({}, [], { live: false }))).toBeUndefined();
    expect(say(workspace({ mac: { sync: { state: "folder_missing" } } }, [], { live: false }))).toBeUndefined();
    expect(text({ mac: { sync: null }, pc: { sync: null }, box: { sync: null } })).toBeNull();
    expect(say(workspace({}, [], { machines: [] }))).toBeNull();
  });

  it("1: a folder that is missing", () => {
    expect(say(workspace({ mac: { sync: { state: "folder_missing", spaceId: NS } } }))).toEqual({ text: "The folder dev is missing on MacBook Air.", tone: "person", href: page(LAPTOP) });
    expect(text({ box: { sync: { state: "folder_missing" } } })).toBe("A folder is missing on gpu-box.");
  });

  it("2: a folder that is too big", () => {
    expect(say(workspace({ box: { sync: { state: "paused", pausedReason: "space_too_large", spaceId: NS } } }))).toEqual({ text: "The folder dev is too big for gpu-box.", tone: "person", href: page(SERVER) });
  });

  it("3: a disk that is full", () => {
    const full = (count?: number) => [warning("unsafe_path", PC, { rule: "disk_full", ...(count ? { count } : {}) })];
    expect(say(workspace({ pc: { sync: { state: "error" } } }, full(212)))).toEqual({ text: "The disk of My PC is full. 212 files wait for room there.", tone: "person", href: page(PC) });
    expect(text({}, full())).toBe("The disk of My PC is full. 1 file waits for room there.");
  });

  it("4: a big change that the hub holds, by its reason and by who made it, without a way to anywhere: its card stands below", () => {
    const held = (...guards: GuardConfirmation[]) => say(workspace({ pc: { sync: { state: "waiting" } } }, [], { guards }));
    expect(held(guard())).toEqual({ text: "A big delete on My PC waits for your answer.", tone: "person", href: null });
    expect(held(guard({ reason: "client_batch_threshold" }))?.text).toBe("A big delete on My PC waits for your answer.");
    for (const reason of ["mass_change", "recent_other_writer", "brand_new" as never] as const) expect(held(guard({ reason }, SERVER))?.text).toBe("A big change on gpu-box waits for your answer.");
    expect(held(guard({ principal: { kind: "app_password", id: "apw_1", name: "Finder" } }))?.text).toBe("A big delete by Finder waits for your answer.");
    // Renamed since: the name that stands on the same screen. Removed: the one it had.
    expect(held(guard({ principal: { kind: "device", id: PC, name: "DESKTOP-4F2" } }))?.text).toBe("A big delete on My PC waits for your answer.");
    expect(held(guard({ principal: { kind: "device", id: "dev_gone", name: "Old Mac" } }))?.text).toBe("A big delete on Old Mac waits for your answer.");
    expect(held(guard(), guard({ reason: "mass_change" }, SERVER), guard())?.text).toBe("3 big changes wait for your answer.");
    // The lid is closed, and its last report counts the held files as its own.
    const closed = { mac: { presence: "offline", sync: { state: "behind", up: 55 } } } as const;
    expect(say(workspace(closed, [], { guards: [guard({}, LAPTOP)] }))?.text).toBe("A big delete on MacBook Air waits for your answer.");
    // Answered: that machine has not reported since, and nobody knows how it is.
    expect(held()).toBeNull();
    expect(held(guard({ state: "rejected" }))).toBeNull();
  });

  it("5: files that are only on one machine and do not come by themselves, on or away", () => {
    expect(say(workspace({ mac: { sync: { state: "error", up: 3, ...refused("a", "b", "c") } } }))).toEqual({ text: "3 files are only on MacBook Air.", tone: "person", href: page(LAPTOP) });
    expect(text({ mac: { presence: "sleeping", sync: { state: "behind", up: 1, ...refused("a") } } })).toBe("1 file is only on MacBook Air.");
    expect(text({}, [warning("invalid_name", PC, { rule: "maxFileBytes" })])).toBe("1 file is only on My PC.");
    // Of what waits for room the warnings name the first ones only.
    expect(text({ pc: { sync: { state: "error", errorCode: "insufficient_storage", up: 300, waiting: { files: 300, bytes: 9e5, for: "room" } } } }, [warning("invalid_name", PC, { path: "p1/a", rule: "no_room" })])).toBe("300 files are only on My PC.");
    // More than the hub names, and one that it still knows of a machine of which it knows nothing else.
    expect(text({ pc: { sync: { state: "error", up: 40, ...refused("a"), problemCount: 40 } } })).toBe("40 files are only on My PC.");
    expect(text({ pc: { presence: "offline", sync: { state: "unknown", problemCount: 2 } } })).toBe("2 files are only on My PC.");
  });

  it("5b: what Lunafold may not read is not said to be only there", () => {
    const shut = warning("invalid_name", SERVER, { path: "shop/pgdata", rule: "unreadable" });
    expect(say(workspace({}, [shut]))).toEqual({ text: "Lunafold may not read something on gpu-box, so it does not sync.", tone: "person", href: page(SERVER) });
    expect(text({}, [shut, warning("invalid_name", SERVER, { path: "shop/a:b", rule: "segment" })])).toBe("1 file is only on gpu-box.");
  });

  it("5c: what a machine that is on could not write, for each reason that the contract has", () => {
    const rules = ["name_collision", "kept_local", "disk_refused", "no_permission", "blob_missing", "git_locked", "write_failed", "not_syncable", "big_files_closed", "in_use", "symlink_unsupported", "windows_reserved_name", undefined];
    for (const rule of rules) expect(say(workspace({}, [warning("unsafe_path", PC, { rule })])), rule).toEqual({ text: "1 file is not on My PC.", tone: "person", href: page(PC) });
    expect(text({}, ["a", "b", "c"].map((path) => warning("unsafe_path", PC, { path, rule: "in_use" })))).toBe("3 files are not on My PC.");
    // The linked folder itself, also beside single files.
    for (const rule of ["refused_folder", undefined]) expect(text({}, [warning("unsafe_path", PC, { rule: "in_use" }), warning("unsafe_path", PC, { path: undefined, rule })])).toBe("The folder dev does not sync on My PC.");
    expect(text({}, [warning("unsafe_path", PC, { path: undefined, spaceId: "spc_gone", rule: "refused_folder" })])).toBe("A folder does not sync on My PC.");
    // One that is away lacks changes in any case.
    expect(text({ pc: { presence: "sleeping", sync: { state: "behind", down: 1 } } }, [warning("unsafe_path", PC, { rule: "in_use" })])).toBe(FINE);
  });

  it("6: something that waits for him, with a way to its machine only where no card on this screen asks", () => {
    const waits: Array<[Warning, string | null]> = [
      [warning("settings_contains_secret", PC), null],
      [warning("protected_change_pending", PC), null],
      [warning("setup_held", PC, { path: undefined }), page(PC)],
      [warning("invalid_name", PC, { path: undefined, rule: "segment" }), page(PC)],
    ];
    for (const [w, href] of waits) {
      for (const presence of ["online", "sleeping"] as const) {
        expect(say(workspace({ pc: { presence, sync: { state: presence === "online" ? "in_sync" : "unknown" } } }, [w])), w.code).toEqual({ text: "Something on My PC waits for you before it syncs.", tone: "person", href });
      }
    }
  });

  it("7: syncing that stopped, and why", () => {
    expect(say(workspace({ box: { sync: { state: "error", errorCode: "internal" } } }))).toEqual({ text: "Syncing stopped on gpu-box: something went wrong. It tries again.", tone: "person", href: page(SERVER) });
    expect(text({ box: { sync: { state: "error", errorCode: "insufficient_storage" } } })).toBe("Syncing stopped on gpu-box: your hub is full. It tries again.");
    const agentFiles = [{ agent: "claude", state: "error", up: 1, down: 0, errorCode: "unavailable" }] as DeviceSync["agentFiles"];
    expect(text({ box: { sync: { state: "error", agentFiles } } })).toBe("Syncing stopped on gpu-box: your hub does not answer. It tries again.");
  });

  it("8: files that are only on a machine that is away", () => {
    const away = (up: number, presence: Device["presence"] = "sleeping") => workspace({ mac: { presence, sync: { state: "behind", up, down: 4 } } });
    expect(say(away(3))).toEqual({ text: "3 files are only on MacBook Air. They come when it is on.", tone: "moves", href: null });
    expect(say(away(1, "offline"))?.text).toBe("1 file is only on MacBook Air. It comes when it is on.");
    expect(say(away(8100), "de-DE")?.text).toBe("8.100 files are only on MacBook Air. They come when it is on.");
  });

  it("8: says that they come only of one that sends them when it is back", () => {
    const away = (patch: Sync) => text({ mac: { presence: "offline", sync: { state: "behind", up: 3, ...patch } } });
    expect(away({ pausedReason: "user" })).toBe("3 files are only on MacBook Air.");
    for (const what of ["room", "day"]) expect(away({ waiting: { for: what, files: 3, bytes: 1 } as never })).toBe("3 files are only on MacBook Air.");
  });

  it("8: counts what a server was stopped with, where its last report counts less", () => {
    const stopped = (up: number, files: number, presence: Device["presence"] = "offline") => {
      const seen = workspace({ box: { presence, sync: { state: up > 0 ? "behind" : "unknown", up } } });
      return say({ ...seen, machines: seen.machines.map((m) => (m.id === SERVER ? { ...m, power: { state: "off", left: { files, bytes: 1 } } as MachinePower } : m)) })?.text;
    };
    expect(stopped(0, 4)).toBe("4 files are only on gpu-box. They come when it is on.");
    expect(stopped(2, 4)).toBe("4 files are only on gpu-box. They come when it is on.");
    expect(stopped(6, 4)).toBe("6 files are only on gpu-box. They come when it is on.");
    expect(stopped(0, 0)).toBe(FINE);
  });

  it("9 and 10: files that wait for the hub, summed", () => {
    const room = { state: "waiting", waiting: { for: "room", files: 2, bytes: 1 } } as Sync;
    expect(say(workspace({ mac: { sync: room }, pc: { sync: room } }))).toEqual({ text: "4 files wait for room in your hub.", tone: "moves", href: null });
    const day = (files: number, until?: number) => ({ state: "waiting", waiting: { for: "day", files, bytes: 1, until } }) as Sync;
    expect(say(workspace({ mac: { sync: day(3, at(1, 0, 23)) } }))).toEqual({ text: "3 files wait until 1:00 AM: today's free limit is used up.", tone: "moves", href: null });
    expect(text({ mac: { sync: day(1) } })).toBe("1 file waits: today's free limit is used up.");
  });

  it("11 to 13: what moves, summed over the machines that are on", () => {
    expect(say(workspace({ mac: { sync: { state: "moving", up: 1 } } }))).toEqual({ text: "Sending 1 file.", tone: "moves", href: null });
    expect(text({ mac: { sync: { state: "moving", up: 3 } }, pc: { sync: { state: "moving", down: 212 } } })).toBe("Sending 3 files, getting 212.");
    expect(text({ pc: { sync: { state: "moving", down: 200 } }, box: { sync: { state: "moving", down: 12 } } })).toBe("Getting 212 files.");
    expect(text({ box: { sync: { state: "moving" } } })).toBe("Looking for changes.");
  });

  it("14: a pause of the owner's", () => {
    expect(say(workspace({ mac: { sync: { state: "paused", pausedUntil: at(20) } } }))).toEqual({ text: "Sync is paused on MacBook Air until 8:00 PM.", tone: "moves", href: null });
    expect(text({ mac: { sync: { state: "paused" } } })).toBe("Sync is paused on MacBook Air.");
  });

  it("15: nothing while a machine that is on has not said how it is, or its git keeps a lock", () => {
    for (const sync of [null, { state: "unknown" }, { state: "brand_new" }, { state: "waiting" }, { state: "waiting", waiting: { for: "later", files: 1, bytes: 1 } }] as Sync[]) {
      // Known, whether the word about big files is here or not: there is nothing to wait for.
      for (const big of [{ text: "", moves: false }, null, undefined]) expect(say(workspace({ box: { sync } }, [], { big }))).toBeNull();
    }
    expect(text({}, [warning("git_locked", PC)])).toBeNull();
    expect(text({}, [warning("change_not_used", PC, { reason: "older" })])).toBeNull();
    expect(text({}, [warning("change_not_used", PC, { reason: "replaced" })])).toBe(FINE);
    expect(text({ pc: { presence: "sleeping" } }, [warning("git_locked", PC)])).toBe(FINE);
    // A worktree whose pointer leads elsewhere on that machine: no file of his is missing.
    expect(text({}, [warning("gitdir_outside_space", PC)])).toBe(FINE);
  });

  it("16a: a machine that is gone while a job of it has no end", () => {
    const since = at(10, 24);
    const gone = (...ids: string[]) => {
      const is = (id: string, lastSeenAt: number): Is => (ids.includes(id) ? { presence: "offline", lastSeenAt, sync: { state: "unknown" } } : {});
      return workspace({ pc: is(PC, at(12)), box: is(SERVER, since) }, [], { atWork: new Set(ids) });
    };
    expect(say(gone(SERVER))).toEqual({ text: "gpu-box has not been heard of since 10:24 AM. Everything else is up to date.", tone: "person", href: page(SERVER) });
    expect(say(gone(SERVER, PC))).toEqual({ text: "2 machines have not been heard of since 10:24 AM. Everything else is up to date.", tone: "person", href: "#/machines" });
    // Of all else only what is known: big files are on their way, on one machine only, or nobody knows.
    expect(say({ ...gone(SERVER), big: undefined })).toBeUndefined();
    for (const big of [null, { text: "Everything else is up to date. last.pt is only on MacBook Air.", moves: false }]) expect(say({ ...gone(SERVER), big })?.text).toBe("gpu-box has not been heard of since 10:24 AM.");
    // One that is there or asleep, and one without a job.
    for (const presence of ["online", "sleeping"] as const) expect(say(workspace({ box: { presence } }, [], { atWork: new Set([SERVER]) }))?.text).toBe(FINE);
    expect(say({ ...gone(SERVER), atWork: new Set() })?.text).toBe(FINE);
  });

  it("16b: what there is to say of big files, and nothing while nobody knows that", () => {
    const big = (of: WorkspaceSeen["big"]) => say(workspace({}, [], { big: of }));
    expect(big(undefined)).toBeUndefined();
    expect(big(null)).toBeNull();
    expect(big({ text: "Everything else is up to date. last.pt is coming to gpu-box, about 25 min.", moves: true })).toEqual({ text: "Everything else is up to date. last.pt is coming to gpu-box, about 25 min.", tone: "moves", href: null });
    expect(big({ text: "Everything else is up to date. last.pt is only on MacBook Air.", moves: false })).toEqual({ text: "Everything else is up to date. last.pt is only on MacBook Air.", tone: "fine", href: null });
    // What is worse waits for no answer about them.
    expect(say(workspace({ mac: { sync: { state: "moving", up: 3 } } }, [], { big: undefined }))?.text).toBe("Sending 3 files.");
  });

  it("16: all is level, also when machines are away that only lack changes, or have never been there", () => {
    expect(say(workspace({}))).toEqual({ text: FINE, tone: "fine", href: null });
    expect(text({ pc: { presence: "sleeping", sync: { state: "behind", down: 212 } }, box: { presence: "offline", sync: { state: "unknown" } } })).toBe(FINE);
    expect(text({ mac: { presence: "sleeping" }, pc: { presence: "offline" }, box: { presence: "offline" } })).toBe(FINE);
    expect(text({ box: { presence: "offline", lastSeenAt: null, sync: null } })).toBe(FINE);
  });

  it("takes the worst thing, whatever the order of the machines", () => {
    // Each is worse than all that stand after it.
    const worst: Array<[string, Parameters<typeof workspace>[0], Warning[]]> = [
      ["The folder dev is missing on gpu-box.", { box: { sync: { state: "folder_missing", spaceId: NS } } }, []],
      ["A folder is too big for gpu-box.", { box: { sync: { state: "paused", pausedReason: "space_too_large" } } }, []],
      ["The disk of gpu-box is full. 1 file waits for room there.", {}, [warning("unsafe_path", SERVER, { rule: "disk_full" })]],
      ["1 file is only on gpu-box.", { box: { sync: { state: "error", up: 1, ...refused("a") } } }, []],
      ["Lunafold may not read something on gpu-box, so it does not sync.", {}, [warning("invalid_name", SERVER, { rule: "unreadable" })]],
      ["The folder dev does not sync on gpu-box.", {}, [warning("unsafe_path", SERVER, { path: undefined })]],
      ["1 file is not on gpu-box.", {}, [warning("unsafe_path", SERVER, { rule: "in_use" })]],
      ["Something on gpu-box waits for you before it syncs.", {}, [warning("setup_held", SERVER)]],
      ["Syncing stopped on gpu-box: your hub refused it. It tries again.", { box: { sync: { state: "error" } } }, []],
      ["2 files are only on gpu-box. They come when it is on.", { box: { presence: "offline", sync: { state: "behind", up: 2 } } }, []],
      ["2 files wait for room in your hub.", { box: { sync: { state: "waiting", waiting: { for: "room", files: 2, bytes: 1 } } } }, []],
      ["2 files wait: today's free limit is used up.", { box: { sync: { state: "waiting", waiting: { for: "day", files: 2, bytes: 1 } } } }, []],
      ["Sending 2 files.", { box: { sync: { state: "moving", up: 2 } } }, []],
      ["Sync is paused on gpu-box.", { box: { sync: { state: "paused" } } }, []],
    ];
    worst.forEach(([sentence, is, warnings], i) => {
      for (const [, other, more] of worst.slice(i + 1)) {
        const seen = workspace({ ...is, pc: other.box }, [...warnings, ...more.map((w) => ({ ...w, deviceId: PC }))]);
        expect(say(seen)?.text, sentence).toBe(sentence);
        expect(say({ ...seen, machines: [...seen.machines].reverse() })?.text, sentence).toBe(sentence);
      }
    });
    // A held change is worse than all but a folder that is missing or too big, and a disk that is full.
    worst.forEach(([sentence, is, warnings], i) => expect(say(workspace(is, warnings, { guards: [guard()] }))?.text).toBe(i < 3 ? sentence : "A big delete on My PC waits for your answer."));
    // Of two alike the one with most files, then the first by name.
    const alone = (n: number): Is => ({ presence: "offline", sync: { state: "behind", up: n } });
    expect(text({ mac: alone(2), pc: alone(5) })).toBe("5 files are only on My PC. They come when it is on.");
    expect(text({ mac: alone(2), box: alone(2) })).toBe("2 files are only on gpu-box. They come when it is on.");
  });

  it("is never the calm one when a machine that is on is not in sync, or one that is away kept files of its own", () => {
    // The same mixtures each time.
    let seed = 7;
    const pick = <T,>(of: readonly T[]): T => of[(seed = (seed * 48271) % 2147483647) % of.length]!;
    const states = ["in_sync", "in_sync", "in_sync", "moving", "waiting", "paused", "error", "folder_missing", "behind", "unknown", "brand_new"] as const;
    const codes: Array<WarningCode | null> = [null, null, null, null, "invalid_name", "unsafe_path", "git_locked", "delete_kept", "setup_held", "gitdir_outside_space"];
    let calm = 0;
    for (let i = 0; i < 4000; i++) {
      const one = (): Is => {
        const presence = pick(["online", "online", "sleeping", "offline"] as const);
        const up = pick([0, 0, 0, 3]);
        const state = presence === "online" ? pick(states) : up > 0 ? "behind" : pick(["behind", "unknown"] as const);
        const problems = pick([0, 0, 0, 0, 1]);
        const waiting = pick([undefined, { for: pick(["room", "day", "other"]), files: pick([0, 2]), bytes: 1 }]) as DeviceSync["waiting"];
        return { presence, lastSeenAt: pick([NOW, NOW, NOW, null]), sync: pick([true, true, true, false]) ? { state: state as DeviceSync["state"], up: up + problems, down: pick([0, 9]), waiting, ...(problems ? pick([refused("a"), { problemCount: 1 }]) : {}) } : null };
      };
      const is = { mac: one(), pc: one(), box: one() };
      const code = pick(codes);
      const on = Object.values(is).filter((m) => m.presence === "online");
      const away = Object.values(is).filter((m) => m.presence !== "online" && m.lastSeenAt !== null);
      const live = pick([true, true, true, false]);
      const big = pick([{ text: "", moves: false }, { text: "", moves: false }, { text: "", moves: false }, null, undefined]);
      const atWork = new Set(pick([[], [], [LAPTOP], [SERVER]]));
      const guards = pick([[], [], [], [guard()]]);
      const line = say(workspace(is, code ? [warning(code, LAPTOP)] : [], { live, big, atWork, guards }));
      if (line?.text !== FINE) continue;
      calm++;
      expect([live, big?.text, guards.length]).toEqual([true, "", 0]);
      expect(is.box.presence !== "offline" || is.box.lastSeenAt === null || !atWork.has(SERVER)).toBe(true);
      expect(on.every((m) => m.sync?.state === "in_sync" && !m.sync.problemCount), JSON.stringify(is)).toBe(true);
      expect(away.every((m) => !m.sync?.up && !m.sync?.problemCount), JSON.stringify(is)).toBe(true);
      if (is.mac.presence === "online") expect([null, "delete_kept", "gitdir_outside_space"]).toContain(code);
      else if (is.mac.lastSeenAt !== null) expect([null, "delete_kept", "gitdir_outside_space", "unsafe_path", "git_locked"]).toContain(code);
    }
    expect(calm).toBeGreaterThan(20);
  });
});
