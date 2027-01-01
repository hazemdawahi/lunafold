import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { DeploymentStatus, Device, JoinRequest } from "../src/contract.ts";
import { serverClock } from "../src/lib/clock.ts";
import { app, onViewerMessage, signedOut } from "../src/state/app.ts";
import { closeJoin, digitsOf, endingsOf, follow, noteJoin, noteMine, noteTyped, systemWords } from "../src/state/joining.ts";
import { joins, joinShown, watchJoins } from "../src/state/joins.ts";
import { needsNow, needsOf } from "../src/state/needs.ts";
import { lastLook } from "../src/state/remember.ts";
import { placeWarnings } from "../src/state/warnings.ts";
import { warningLine, warningWords } from "../src/state/warningWords.ts";
import { connectsOf, connectWords, joinCommand } from "../src/ui/machines/connects.ts";
import { device, LAPTOP, serverDevice, status } from "./helpers/hub.ts";

// The computers that ask to join (src/state/joins.ts, joining.ts): which card shows, what waits on Home, and the one line at the end.

const T = 1_797_431_405_000;
const ask = (patch: Partial<JoinRequest> = {}): JoinRequest => ({ requestId: "jrq_1", via: "account", state: "asks", name: "MacBook-Air", os: "darwin", arch: "arm64", createdAt: T, expiresAt: T + 600_000, ...patch });
const air = (patch: Partial<Device> = {}): Device => device({ deviceId: "dev_air", name: "MacBook-Air", primary: false, createdAt: T + 1000, ...patch });

const say = (list: JoinRequest[] | undefined, devices: Device[] = [device(), serverDevice()]) => onViewerMessage({ type: "status.changed", status: status({ joins: list, devices, serverTime: Date.now() }) } as never);
const said = () => app.get().toasts.map((t) => t.text);
const shown = () => joinShown(joins.get())?.requestId ?? null;

let stop = () => undefined as void;
beforeEach(() => {
  vi.useFakeTimers({ now: T });
  vi.stubGlobal("document", { querySelector: () => null });
  stop = follow();
});
afterEach(() => {
  stop();
  signedOut();
  app.set({ auth: "unknown", toasts: [] });
  serverClock.reset();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

it("the page follows them from the first computer that asks on", async () => {
  stop();
  const end = watchJoins();
  say([]);
  expect(shown()).toBeNull();
  say([ask()]);
  await vi.waitFor(() => expect(shown()).toBe("jrq_1"));
  say([]);
  expect(shown()).toBeNull();
  end();
  say([ask()]);
  expect(shown()).toBeNull();
});

describe("the card", () => {
  it("shows for the oldest number, one at a time, and closed it waits on Home", () => {
    say([ask({ requestId: "jrq_2", createdAt: T + 1, expiresAt: T + 600_001 }), ask()]);
    expect(shown()).toBe("jrq_1");
    expect(needsNow().filter((n) => n.kind === "join").map((n) => n.key)).toEqual(["join:jrq_1", "join:jrq_2"]);
    closeJoin("jrq_1");
    expect(shown()).toBe("jrq_2");
    closeJoin("jrq_2");
    expect(shown()).toBeNull();
    expect(needsNow().filter((n) => n.kind === "join")).toHaveLength(2);
    // Another status of the hub does not open it again.
    say([ask({ requestId: "jrq_2", createdAt: T + 1, expiresAt: T + 600_001 }), ask()]);
    expect(shown()).toBeNull();
  });

  it("goes on with the other computer after a wrong number: the one that shows a new number stands behind it", () => {
    const own = ask({ requestId: "jrq_own", createdAt: T + 60_000, expiresAt: T + 660_000 });
    say([own, ask({ requestId: "jrq_first" })]);
    expect(shown()).toBe("jrq_first");
    noteMine("jrq_first", true);
    say([own, ask({ requestId: "jrq_first", state: "approved", expiresAt: T + 690_000 })]);
    expect(shown()).toBe("jrq_first");
    say([own, ask({ requestId: "jrq_first", wrongNumbers: 1, expiresAt: T + 700_000 })]);
    expect(shown()).toBe("jrq_own");
    expect(needsNow().filter((n) => n.kind === "join").map((n) => n.key)).toEqual(["join:jrq_own", "join:jrq_first"]);
  });

  it("goes on after the owner's number only on the page where he typed it", () => {
    say([ask()]);
    say([ask({ state: "approved" })]);
    expect(shown()).toBeNull();
    expect(needsNow().some((n) => n.kind === "join")).toBe(false);
    say([ask({ requestId: "jrq_3" })]);
    noteMine("jrq_3", true);
    say([ask({ requestId: "jrq_3", state: "approved" })]);
    expect(shown()).toBe("jrq_3");
  });

  it("answered from Home it takes over, also when it was closed before", () => {
    say([ask()]);
    closeJoin("jrq_1");
    noteMine("jrq_1", true);
    noteJoin("jrq_1", ask({ state: "approved" }));
    expect(joinShown(joins.get())?.state).toBe("approved");
  });

  it("is the first thing on Home", () => {
    say([ask()]);
    const kinds = needsOf({ sessions: {}, requests: [{ requestId: "req_1", state: "pending", pausedReason: "trust_needed", updatedAt: 5 } as never], details: {}, machines: [], guards: [], copies: {}, warnings: [], adds: [], joins: joins.get().list }).map((n) => n.kind);
    expect(kinds).toEqual(["join", "trust"]);
  });

  it("ends by the hub's clock, not this browser's", () => {
    onViewerMessage({ type: "status.changed", status: status({ joins: [ask({ expiresAt: T + 3_600_000 + 1000 })], serverTime: T + 3_600_000 }) } as never);
    expect(shown()).toBe("jrq_1");
    vi.advanceTimersByTime(1100);
    expect(shown()).toBeNull();
    expect(needsNow().some((n) => n.kind === "join")).toBe(false);
  });

  it("nothing of it is in the copy of last time", () => {
    say([ask()]);
    app.set({ auth: "signed_in", me: { webSession: { expiresAt: T + 1e9 }, passkeyId: "psk" } as never, sessionsLoaded: true });
    const copy = lastLook(app.get(), 1, {})!;
    expect(copy).not.toContain("jrq_1");
    expect(copy).not.toContain("MacBook-Air");
  });
});

describe("how it ends", () => {
  it("in: one line on every page, by the name the hub gave it", () => {
    say([ask()]);
    say([ask({ state: "approved" })]);
    say([ask({ state: "joined", deviceId: "dev_air" })], [device(), air({ name: "MacBook-Air 2" })]);
    expect(said()).toEqual(["MacBook-Air 2 is in. Your folder is on its way."]);
    expect(app.get().toasts[0]).toMatchObject({ kind: "success", action: { label: "Open" } });
    // Its first word takes it off the list: nothing is said twice.
    say(undefined, [device(), air({ name: "MacBook-Air 2" })]);
    expect(said()).toHaveLength(1);
  });

  it("in, while this page heard nothing of it", () => {
    say([ask()]);
    say(undefined, [device(), air()]);
    expect(said()).toEqual(["MacBook-Air is in. Your folder is on its way."]);
  });

  it("a computer of that name that was there before is not the new one", () => {
    say([ask()]);
    say(undefined, [device(), air({ createdAt: T - 1 })]);
    expect(said()).toEqual([]);
  });

  it("a wrong number asks again on every page; the third one is over, and only his page says so", () => {
    say([ask()]);
    noteMine("jrq_1", true);
    say([ask({ state: "approved" })]);
    say([ask({ wrongNumbers: 1, expiresAt: T + 700_000 })]);
    expect(shown()).toBe("jrq_1");
    expect(joins.get().mine.size).toBe(0);
    say([ask({ state: "approved", wrongNumbers: 1 })]);
    expect(shown()).toBeNull();
    say([ask({ state: "wrong_number", wrongNumbers: 3 })]);
    expect(said()).toEqual([]);

    say([ask({ requestId: "jrq_2" })]);
    noteMine("jrq_2", true);
    say([ask({ requestId: "jrq_2", state: "approved" })]);
    say([ask({ requestId: "jrq_2", state: "wrong_number", wrongNumbers: 3 })]);
    expect(said()).toEqual(["That was not the number on MacBook-Air. Run the command there again."]);
    expect(shown()).toBeNull();
  });

  it("answered on another page, or its time is over: a line only for who was typing", () => {
    say([ask()]);
    say(undefined);
    expect(said()).toEqual([]);
    say([ask()]);
    noteTyped("jrq_1", true);
    say([ask({ state: "approved" })]);
    expect(said()).toEqual(["MacBook-Air was answered on another page."]);
    app.set({ toasts: [] });
    say([ask({ requestId: "jrq_2", expiresAt: T + 5000 })]);
    noteTyped("jrq_2", true);
    vi.advanceTimersByTime(5100);
    expect(said()).toEqual(["MacBook-Air stopped waiting."]);
  });

  it("a no on this page says nothing", () => {
    say([ask()]);
    noteTyped("jrq_1", true);
    noteTyped("jrq_1", false);
    noteJoin("jrq_1", null);
    expect(shown()).toBeNull();
    expect(said()).toEqual([]);
  });

  it("hidden characters of a name are spelled out, and signing out forgets everything", () => {
    say([ask({ name: "Mac\u202eriA" })]);
    say(undefined, [device(), air({ name: "Mac\u202eriA" })]);
    expect(said()[0]).toMatch(/^Mac⟨.+⟩riA is in\./);
    say([ask()]);
    closeJoin("jrq_1");
    signedOut();
    expect(joins.get()).toMatchObject({ list: [] });
    expect(joins.get().closed.size).toBe(0);
  });

  it("says nothing of a request that was over before", () => {
    const over = [ask({ state: "joined" }), ask({ requestId: "jrq_2", state: "wrong_number" })];
    expect(endingsOf(over, [], { status: status(), now: T, mine: () => true, follows: () => true })).toEqual([]);
  });
});

describe("words", () => {
  it("reads the digits of what was typed or pasted", () => {
    expect(digitsOf("4 8 2", 3)).toBe("482");
    expect(digitsOf("a48213", 3)).toBe("482");
    expect(digitsOf("٤٨٢", 3)).toBe("482");
    expect(digitsOf("۴۸۲", 3)).toBe("482");
    expect(digitsOf("<b>", 3)).toBe("");
  });

  it("says what the computer is", () => {
    expect([ask(), ask({ os: "linux" }), ask({ os: "plan9" as never })].map(systemWords)).toEqual(["A Mac", "A Linux PC", "A computer"]);
  });

  it("the line for a new computer has the workspace's name, or the address where a shell would read more in it", () => {
    const line = (name: string) => joinCommand(name, "lunafold.example.com");
    expect(line("my-workspace")).toBe("npx lunafold join my-workspace");
    expect(line("Hazem's dev")).toBe("npx lunafold join lunafold.example.com");
    expect(line("my projects")).toBe('npx lunafold join "my projects"');
    expect(line("مشاريع")).toBe('npx lunafold join "مشاريع"');
    for (const name of ["", "-x", 'a"b', "$HOME", "a`id`", "a\\b", "a!b", "a/b", "a\nb", "%PATH%", "a“b", "a”b", "a„b"]) expect(line(name), name).toBe("npx lunafold join lunafold.example.com");
  });

  it("the row and the sheet name what the hub takes", () => {
    expect(connectsOf({ connects: ["computer"] } as DeploymentStatus)).toEqual(["computer"]);
    expect([connectWords(["computer"]), connectWords(["server"]), connectWords(["computer", "server"])]).toEqual(["Add a computer", "Add a server", "Connect a machine"]);
  });

  it("the security list names the computer", () => {
    const line = (event: string, more = {}) => {
      const warning = { code: "security_event", message: "", details: { event, ...more }, deviceId: null } as never;
      return warningLine(warningWords(placeWarnings(status({ warnings: [warning] }), { machines: [], sessions: {}, now: T })[0]!));
    };
    expect(line("join_door_created")).toBe("A line for a new computer was made.");
    expect(line("join_wrong_number", { name: "MacBook-Air" })).toBe("A wrong number was typed for MacBook-Air.");
    expect(line("join_device_created", { name: "MacBook-Air", deviceId: LAPTOP, via: "line" })).toBe("MacBook-Air joined.");
  });
});
