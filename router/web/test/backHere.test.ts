import { describe, expect, it } from "vitest";
import example from "../../../contracts/examples/files-api/Device.new-computer.json";
import type { Device, RestoreReport, SessionSummary } from "../src/contract.ts";
import { comingWords } from "../src/state/coming.ts";
import { machinesOf } from "../src/state/machines.ts";
import { nowOf } from "../src/ui/machines/now.ts";
import { backWords, removedWords } from "../src/ui/machines/restore.ts";
import { device, LAPTOP, serverDevice, session, status } from "./helpers/hub.ts";

// What comes back on a computer that joined, in one line (src/ui/machines/restore.ts), what a session says that is not
// there yet (src/state/coming.ts), and what the question before a computer is removed says of its sessions.

const count = (here: number, all: number) => ({ here, all, bytes: (all - here) * 1000 });
const said = (restore: RestoreReport | undefined) => backWords({ restore })?.replaceAll("\u00a0", " ") ?? null;
const MIN = 60_000;

describe("what is back on a computer", () => {
  it("at the start, in the middle and at the end", () => {
    expect(said({ state: "coming" })).toBe("Getting everything back");
    expect(said({ state: "coming", projects: count(0, 6), sessions: count(0, 18), leftMs: 38 * MIN })).toBe("0 of 6 projects · 0 of 18 sessions · about 38 min");
    expect(said({ state: "go_on", projects: count(4, 6), sessions: count(12, 18), leftMs: 9 * MIN })).toBe("4 of 6 projects · 12 of 18 sessions · about 9 min");
    expect(said({ state: "work_here", projects: count(6, 6), sessions: count(18, 18), leftMs: 5000 })).toBe("6 of 6 projects · 18 of 18 sessions · about 1 min");
    expect(said({ state: "everything", projects: count(6, 6), sessions: count(18, 18) })).toBe("Everything is here");
    expect(said({ state: "everything", projects: count(6, 6), sessions: count(18, 18), cannot: true })).toBe("Everything that can come is here");
  });

  it("without a steady speed it names no time, and a long one in hours", () => {
    expect(said({ state: "go_on", projects: count(1, 1), sessions: count(0, 1) })).toBe("1 of 1 project · 0 of 1 session");
    expect(said({ state: "coming", projects: count(124, 300), sessions: count(812, 1840), leftMs: 125 * MIN })).toBe("124 of 300 projects · 812 of 1,840 sessions · about 2 h");
  });

  it("counts the projects that are ready once all of them are there", () => {
    const work = { sessions: count(18, 18) };
    expect(said({ state: "go_on", projects: count(5, 6), ready: count(2, 6), ...work })).toBe("5 of 6 projects · 18 of 18 sessions");
    expect(said({ state: "work_here", projects: count(6, 6), ready: count(4, 6), ...work })).toBe("4 of 6 projects ready · 18 of 18 sessions");
    expect(said({ state: "work_here", projects: count(1, 1), ready: count(0, 1), ...work })).toBe("0 of 1 project ready · 18 of 18 sessions");
    expect(said({ state: "work_here", projects: count(6, 6), ready: count(0, 0), ...work })).toBe("6 of 6 projects · 18 of 18 sessions");
    expect(said({ state: "everything", projects: count(6, 6), ready: count(4, 6), cannot: true })).toBe("Everything that can come is here");
  });

  it("leaves out what there is nothing of", () => {
    expect(said({ state: "coming", projects: count(0, 0), sessions: count(3, 5) })).toBe("3 of 5 sessions");
    expect(said({ state: "coming", projects: count(0, 0), sessions: count(0, 0), setup: count(3, 90), leftMs: MIN })).toBe("Getting everything back");
  });

  it("is nothing on an older hub, and for a computer that has had everything for long", () => {
    expect(said(undefined)).toBeNull();
    expect(backWords(null)).toBeNull();
  });

  it("breaks between its parts only", () => {
    expect(backWords(example as unknown as Device)!.split(" ")).toEqual(["3\u00a0of\u00a08\u00a0projects\u00a0·", "5\u00a0of\u00a018\u00a0sessions\u00a0·", "about\u00a09\u00a0min"]);
  });
});

describe("the line of a computer that is coming back", () => {
  const says = (patch: Partial<Device>, work: SessionSummary[] = []) => {
    const m = machinesOf(status({ devices: [device({ presence: "online", ...patch })] }))[0]!;
    return nowOf(m, work, Date.now(), "en-GB").text.replaceAll("\u00a0", " ");
  };
  const restore: RestoreReport = { state: "go_on", projects: count(4, 6), sessions: count(12, 18) };
  const running = session({ sessionId: "a", title: "Fix the checkout", state: "running" });
  const asks = session({ sessionId: "b", title: "Speed up the search", state: "awaiting_permission", pendingInputs: 1 });

  it("counts while it comes, but a session that needs the owner goes first", () => {
    expect(says({ restore })).toBe("4 of 6 projects · 12 of 18 sessions");
    expect(says({ restore }, [running])).toBe("4 of 6 projects · 12 of 18 sessions");
    expect(says({ restore }, [asks])).toBe("Speed up the search");
    expect(says({ restore, presence: "offline", lastSeenAt: null })).toBe("Not seen yet");
  });

  it("then says that everything is there, until something works there, and then nothing", () => {
    expect(says({ restore: { ...restore, state: "everything" } })).toBe("Everything is here");
    expect(says({ restore: { ...restore, state: "everything" } }, [running])).toBe("Fix the checkout");
    expect(says({})).toBe("Ready");
  });
});

describe("a message in a session that is not there yet", () => {
  const on = (restore?: RestoreReport, state: "online" | "offline" = "online") => ({ name: "MacBook-Air", state, device: device({ restore }) });

  it("says so, unless that session is there or nothing says that it is not", () => {
    const restore: RestoreReport = { state: "go_on", sessions: count(5, 18), last: { sessionId: "s1", here: true } };
    expect(comingWords(on(restore), "s2")).toBe("Still coming to MacBook-Air. It goes on by itself.");
    expect(comingWords(on({ state: "coming" }), "s2")).toBe("Still coming to MacBook-Air. It goes on by itself.");
    expect(comingWords(on(restore), "s1")).toBeNull();
    expect(comingWords(on({ ...restore, last: { sessionId: "s1" } }), "s1")).not.toBeNull();
    expect(comingWords(on({ ...restore, state: "work_here", sessions: count(18, 18) }), "s2")).toBeNull();
    expect(comingWords(on({ ...restore, state: "everything" }), "s2")).toBeNull();
    expect(comingWords(on(restore, "offline"), "s2")).toBeNull();
    expect(comingWords(on(), "s2")).toBeNull();
    expect(comingWords(null, "s2")).toBeNull();
  });
});

describe("the question before a computer is removed", () => {
  const [AIR, PC] = ["dev_air", "dev_pc"];
  const pro = device({ name: "MacBook-Pro", primary: true });
  const air = device({ deviceId: AIR, name: "MacBook-Air", primary: false, createdAt: pro.createdAt + 1 });
  const pc = device({ deviceId: PC, name: "A PC", primary: false, createdAt: pro.createdAt + 2 });
  const says = (sessions: SessionSummary[], devices = [pro, serverDevice(), pc, air], id = LAPTOP) => {
    const all = machinesOf(status({ devices }));
    return removedWords(all.find((m) => m.id === id)!, all, sessions);
  };
  const ofPro = (n: number, patch: Partial<SessionSummary> = {}) =>
    Array.from({ length: n }, (_, i) => session({ sessionId: `s${i}`, where: "laptop", stateSync: "full", runnerDeviceId: null, lastHolderDeviceId: LAPTOP, registeredByDeviceId: LAPTOP, archived: false, ...patch }));
  const REST = "What it had not sent stays on it.";

  it("says which sessions go on, and on which computer: with none, one and 14", () => {
    expect(says([])).toBe(REST);
    expect(says(ofPro(1))).toBe(`MacBook-Pro's session goes on from MacBook-Air. ${REST}`);
    expect(says(ofPro(14))).toBe(`MacBook-Pro's 14 sessions go on from MacBook-Air. ${REST}`);
    expect(says(ofPro(14), [pro, serverDevice()])).toBe(`MacBook-Pro's 14 sessions go on from the next computer that you add. ${REST}`);
    expect(says(ofPro(2, { lastHolderDeviceId: PC, registeredByDeviceId: PC }), undefined, PC)).toBe(`A PC's 2 sessions go on from MacBook-Pro. ${REST}`);
  });

  it("counts one that no machine has held, and none that only it has, that a server has, or that is archived", () => {
    expect(says(ofPro(1, { where: "none", lastHolderDeviceId: null }))).toContain("MacBook-Pro's session goes on");
    for (const other of [{ stateSync: "metadata" }, { where: "cloud" }, { archived: true }, { lastHolderDeviceId: AIR }] as Partial<SessionSummary>[]) expect(says(ofPro(3, other)), JSON.stringify(other)).toBe(REST);
  });
});
