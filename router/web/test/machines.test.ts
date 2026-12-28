import { describe, expect, it } from "vitest";
import { AGENT_PROFILES } from "../../../contracts/ts/src/agent-profiles.ts";
import { D, type Device, type Lease, type MachinePower, type MachineStatus, type SessionDetail, type SessionSummary } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { agentName, agentsOf } from "../src/state/agents.ts";
import { app } from "../src/state/app.ts";
import { machineOf, machinesOf, SERVER_ID, startsOn, startWaitsFor, waitsFor } from "../src/state/machines.ts";
import { chosenMachine, continueOn, moveTo, movingTo, offersFor, startingOn, startsWith } from "../src/state/moves.ts";
import { sessionWords } from "../src/state/sessionWords.ts";
import { machineChip, sinceWords } from "../src/state/words.ts";
import { notSetUpWords, startingWords } from "../src/state/startWords.ts";
import { nowWords } from "../src/ui/home/words.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { byId, device, LAPTOP, power, SERVER, serverDevice, session, status } from "./helpers/hub.ts";

// The machines as the screens show them (src/state/machines.ts), where a session is and where it can go
// (src/state/moves.ts), and the words for both.

const MINI = "dev_01m2h6rpe8nq3q1hhw4qwhkr9e";
const mini = device({ deviceId: MINI, name: "Mac mini", primary: false, presence: "online" });

describe("machinesOf", () => {
  it("lists the home computer first, then the other computers, then the servers, each with one state", () => {
    const all = machinesOf(status({ devices: [mini, device(), serverDevice(), device({ deviceId: "dev_gone", revokedAt: 5 })] }));
    expect(all.map((m) => [m.id, m.kind, m.name, m.state])).toEqual([
      [LAPTOP, "computer", "Studio MacBook", "asleep"],
      [MINI, "computer", "Mac mini", "online"],
      [SERVER, "server", "build-box", "online"],
    ]);
  });

  it("calls a computer asleep for the whole night, and not offline once its connection has ended", () => {
    const states = (...devices: Device[]) => machinesOf(status({ devices })).flatMap((m) => (m.kind === "computer" ? [m.state] : []));
    expect(states(device({ presence: "offline", asleep: true }), { ...mini, presence: "offline" })).toEqual(["asleep", "offline"]);
    // Whoever is there again sleeps no more, whatever an old word says.
    expect(states(device({ presence: "online", asleep: true }), { ...mini, presence: "sleeping" })).toEqual(["online", "asleep"]);
  });

  it("has one word for each state the hub can say of its server", () => {
    const states = { not_configured: "not_set_up", stopped: "off", starting: "starting", ready: "online", draining: "stopping", stopping: "stopping", failed: "failed", offline: "offline" } as const;
    for (const [state, name] of Object.entries(states)) {
      const [, m] = machinesOf(status({ machine: power({ state: state as never, provider: "own" }) }));
      expect([state, m!.state]).toEqual([state, name]);
      expect(machineChip(m!).text).not.toContain("_");
    }
  });

  it("has a server without a device, no server where none is set up, and a second one by its presence", () => {
    const [, own] = machinesOf(status({ devices: [device()], machine: power({ provider: "own", state: "not_configured", deviceId: null }) }));
    expect([own!.id, own!.name, own!.state]).toEqual([SERVER_ID, "Your server", "not_set_up"]);
    expect(machinesOf(status({ machine: power({ provider: "none", state: "not_configured", deviceId: null }) })).map((m) => m.kind)).toEqual(["computer"]);
    const second = serverDevice({ deviceId: "dev_second", name: "gpu-box", presence: "online", lastSeenAt: 7 });
    expect(machinesOf(status({ devices: [device(), serverDevice(), second] })).map((m) => [m.name, m.state, m.server !== null])).toEqual([
      ["Studio MacBook", "asleep", false],
      ["build-box", "online", true],
      ["gpu-box", "online", false],
    ]);
  });

  it("has every server of the owner's own with its own name, state and power, wherever `machine` stands", () => {
    const own = (deviceId: string, patch: Partial<MachineStatus>) => power({ provider: "own", alwaysOn: true, deviceId, ...patch });
    const off: MachinePower = { state: "off", since: 5, can: { start: true, stop: false, restart: false }, by: [], provider: "aws", key: "none" };
    const names = ["gpu-box", `<img src=x onerror="x">`, "\u202Eeman eht si siht dna sretcarahc"];
    const servers = [own("dev_a", { state: "ready" }), own("dev_b", { state: "stopped", alwaysOn: false, power: off }), own("dev_c", { state: "offline" })];
    const devices = [device(), ...servers.map((m, i) => serverDevice({ deviceId: m.deviceId!, name: names[i]!, lastSeenAt: i === 2 ? null : 7 }))];
    // The one that has said hello first is `machine`, and not the first of the list.
    const [mac, ...all] = machinesOf(status({ devices, machine: servers[1]!, machines: servers }));
    expect(mac!.kind).toBe("computer");
    expect(all.map((m) => [m.id, m.name, m.state, m.power?.state, m.can.start, m.since === null])).toEqual([
      ["dev_a", names[0], "online", undefined, false, false],
      ["dev_b", names[1], "off", "off", true, false],
      ["dev_c", names[2], "offline", undefined, false, true],
    ]);
    expect(all.map((m) => m.server)).toEqual(servers);
    // One that was removed on this page a moment ago is no server without a name.
    expect(machinesOf(status({ devices: devices.slice(0, 3), machine: servers[1]!, machines: servers })).map((m) => m.id)).toEqual([LAPTOP, "dev_a", "dev_b"]);
    expect(machinesOf(status({ devices: [device()], machine: servers[0]!, machines: [servers[0]!] })).map((m) => m.id)).toEqual([LAPTOP]);
    // As many as a hub takes.
    const many = Array.from({ length: D.machinesMax }, (_, i) => own(`dev_${i}`, { state: i % 2 ? "ready" : "offline" }));
    const listed = machinesOf(status({ devices: [device(), ...many.map((m) => serverDevice({ deviceId: m.deviceId!, name: m.deviceId! }))], machine: many[0]!, machines: many })).slice(1);
    expect(listed.map((m) => [m.name, m.state])).toEqual(many.map((m, i) => [m.deviceId, i % 2 ? "online" : "offline"]));
  });

  it("offers start or stop and nothing else, and neither for a server that is always on", () => {
    const can = (m: Parameters<typeof power>[0]) => machinesOf(status({ machine: power(m) }))[1]!.can;
    expect(can({ state: "stopped" })).toEqual({ start: true, stop: false });
    expect(can({ state: "ready" })).toEqual({ start: false, stop: true });
    // On its way up or down it takes neither: the button stays in its place, and is off.
    expect(can({ state: "draining" })).toEqual({ start: false, stop: false });
    expect(can({ state: "ready", provider: "own", alwaysOn: true })).toEqual({ start: false, stop: false });
  });

  it("counts the sessions that work on each", () => {
    const list = byId(session({ sessionId: "a", state: "running" }), session({ sessionId: "b", state: "idle" }), session({ sessionId: "c", state: "awaiting_permission", where: "laptop", runnerDeviceId: LAPTOP }), session({ sessionId: "d", state: "running", archived: true }));
    expect(machinesOf(status(), list).map((m) => [m.name, m.sessions])).toEqual([
      ["Studio MacBook", 1],
      ["build-box", 1],
    ]);
  });

  it("says where a session starts when nothing else says it: at home, or on the server where the owner stored that, whoever is awake", () => {
    const at = (mode: "laptop" | "cloud", ...devices: Device[]) => machinesOf(status({ mode, devices })).find((m) => m.startsNew)?.name;
    const [awake, asleep, server] = [device({ presence: "online" }), device({ presence: "sleeping" }), serverDevice()];
    expect([at("laptop", awake, server), at("laptop", asleep, server), at("cloud", awake, server)]).toEqual(["Studio MacBook", "Studio MacBook", "build-box"]);
    // With one kind of machine there is no choice.
    const alone = machinesOf(status({ mode: "cloud", devices: [awake], machine: power({ provider: "none", state: "not_configured", deviceId: null }) }));
    expect([alone.find((m) => m.startsNew)?.name, at("laptop", server)]).toEqual(["Studio MacBook", "build-box"]);
    expect(startsOn("laptop", [])).toBeNull();
  });

  it("says what a machine is good at only where it has said it itself: a hub's word on a server's size is none", () => {
    expect(status().machine.size).not.toBeNull();
    expect(machinesOf(status()).map((m) => [m.name, m.fact])).toEqual([["Studio MacBook", null], ["build-box", null]]);
    const said = { hardware: { cpus: 16, memoryBytes: 64 * 1024 ** 3 } } as Partial<Device>;
    expect(machinesOf(status({ devices: [device(), serverDevice(said)] })).map((m) => [m.name, m.fact])).toEqual([["Studio MacBook", null], ["build-box", "16 CPUs"]]);
  });
});

describe("the agents", () => {
  it("have the names people know them by, and one the page has never heard of its own word", () => {
    const kinds = ["claude", "codex", "opencode", "antigravity", "gemini", "goose"] as never[];
    expect(kinds.map((kind) => agentName(kind))).toEqual(["Claude", "Codex", "OpenCode", "Antigravity", "Gemini", "Goose"]);
    // The page does not load the profiles, but its names are theirs, as in a notification.
    for (const p of AGENT_PROFILES) expect(agentName(p.kind)).toBe(p.pickerName);
    expect(agentName(null)).toBe("The agent");
  });

  it("are listed when they are signed in on a machine, the first one always", () => {
    const agent = (name: string, ok: boolean) => ({ agent: name, ok }) as never;
    const on = (...agents: never[]) => agentsOf(machinesOf(status({ devices: [device({ agents }), serverDevice()] })));
    expect(on()).toEqual(["claude"]);
    expect(on(agent("codex", true), agent("claude", false), agent("gemini", false))).toEqual(["claude", "codex"]);
  });
});

describe("where a session is", () => {
  const all = machinesOf(status({ devices: [device(), mini, serverDevice()] }));
  const terminal = { deviceId: LAPTOP, kind: "tui", wrapped: false, since: 1 } as SessionSummary["attached"];

  const on = (patch: Parameters<typeof session>[0]) => machineOf(session(patch), all)?.name ?? null;

  it("names the machine that holds the session now or held it last", () => {
    expect(on({ where: "cloud" })).toBe("build-box");
    expect(on({ where: "laptop", runnerDeviceId: null, lastHolderDeviceId: MINI })).toBe("Mac mini");
    // The hub's last word on the kind of machine counts: a name of the other kind is older than it.
    expect(on({ where: "laptop", runnerDeviceId: null, lastHolderDeviceId: SERVER })).toBe("Studio MacBook");
  });

  it("says so when a terminal on the computer has the session open", () => {
    // A row names the machine at its end, and says the rest before it.
    const row = (patch: Parameters<typeof session>[0]) => [on(patch), nowWords(session({ lastActivityAt: 1000, ...patch }), all, 1000).text];
    expect(row({ where: "laptop", runnerDeviceId: LAPTOP, attached: terminal })).toEqual(["Studio MacBook", "Open in a terminal"]);
    expect(row({ where: "laptop", runnerDeviceId: LAPTOP, attached: terminal, state: "running" })).toEqual(["Studio MacBook", "Working in a terminal"]);
    // The terminal is the computer's: a session the server holds is on the server.
    expect(row({ where: "cloud", attached: terminal })).toEqual(["build-box", "Done just now"]);
  });

  it("claims no machine for a session that none has held", () => {
    const none = { runnerDeviceId: null, lastHolderDeviceId: null };
    expect(on({ where: "none", ...none })).toBeNull();
    expect(on({ where: "somewhere new" as never, ...none })).toBeNull();
    expect(machineOf(session({ where: "cloud" }), [])).toBeNull();
  });

  it("knows which machine a pause is about", () => {
    const paused = (pausedReason: SessionSummary["pausedReason"], patch = {}) => waitsFor(session({ state: "paused", pausedReason, where: "cloud", lastHolderDeviceId: SERVER, registeredByDeviceId: MINI, runnerDeviceId: null, ...patch }), all)?.name;
    expect([paused("laptop_away"), paused("machine_start_failed"), paused("agent_auth_missing")]).toEqual(["Mac mini", "build-box", "build-box"]);
    // What the hub lacks is on the machine that had the session last, a server too, or where one that never ran was started.
    expect([paused("state_unavailable", { where: "laptop" }), paused("state_unavailable", { lastHolderDeviceId: null }), paused("state_unavailable", { lastHolderDeviceId: LAPTOP })]).toEqual(["build-box", "Mac mini", "Studio MacBook"]);
    // What only a removed computer had is on no other one.
    expect(paused("state_unavailable", { lastHolderDeviceId: "dev_removed" })).toBeUndefined();
    expect(paused("state_unavailable", { lastHolderDeviceId: null, registeredByDeviceId: "dev_removed" })).toBeUndefined();
    // A sign-in can be a computer's too: the one that was refused is where the session ran last, whatever holds it now.
    expect([paused("agent_auth_failed"), paused("agent_auth_failed", { lastHolderDeviceId: MINI })]).toEqual(["build-box", "Mac mini"]);
  });

  it("knows where a missing sign-in is: on the machine whose agent has none, and says how to give it one there", () => {
    const has = (kind: string) => ({ agents: [{ agent: "claude", kind, ok: kind !== "none", warnings: [] }] }) as never;
    const words = (mac: string, server: string, patch = {}) => {
      const at = machinesOf(status({ devices: [device(has(mac)), serverDevice(has(server))] }));
      const { line, help } = sessionWords(session({ state: "paused", pausedReason: "agent_auth_missing", where: "none", runnerDeviceId: null, lastHolderDeviceId: LAPTOP, ...patch }), at);
      return `${line} ${help}`;
    };
    expect(words("subscription", "none")).toBe("Claude is not signed in on build-box. On your computer, run `lunafold agent login claude --on user@server`.");
    expect(words("none", "api_key")).toBe("Claude is not signed in on Studio MacBook. Run `claude` there and sign in.");
    // On both: the one that had the session last.
    expect(words("none", "none")).toMatch(/on Studio MacBook/);
    expect(words("none", "none", { lastHolderDeviceId: SERVER })).toMatch(/on build-box/);
    expect(words("none", "api_key", { pausedReason: "agent_auth_failed", lastHolderDeviceId: LAPTOP })).toBe("Claude's sign-in on Studio MacBook was refused. Run `claude` there and sign in, then retry.");
  });
});

describe("moves", () => {
  const all = machinesOf(status({ devices: [device({ presence: "online" }), mini, serverDevice()] }));
  const offers = (s: SessionSummary, machines = all) => offersFor(s, machines).map((o) => [o.to.name, [o.current ? "here" : "", ...o.when].join(" ").trim() || o.why]);

  it("offers every machine that is there, and says why not for the others", () => {
    expect(offers(session({}))).toEqual([
      ["Studio MacBook", "now"],
      ["Mac mini", "now"],
      ["build-box", "here"],
    ]);
    // A reply that runs ends first, or is cut when the owner says so.
    expect(offers(session({ state: "running" }))).toEqual([
      ["Studio MacBook", "after_reply now"],
      ["Mac mini", "after_reply now"],
      ["build-box", "here"],
    ]);
    const second = serverDevice({ deviceId: "dev_second", name: "gpu-box", presence: "online" });
    const away = machinesOf(status({ devices: [device({ presence: "sleeping" }), device({ ...mini, presence: "offline" }), serverDevice({ presence: "offline" }), second], machine: power({ state: "stopped" }) }));
    expect(offers(session({ where: "laptop", runnerDeviceId: MINI, lastHolderDeviceId: MINI }), away)).toEqual([
      ["Studio MacBook", "It is asleep."],
      ["Mac mini", "here"],
      // It starts for the session.
      ["build-box", "now"],
      ["gpu-box", "It runs no sessions."],
    ]);
  });

  it("lets the owner cut the reply that a move waits for, send it somewhere else, or keep it where it is", () => {
    // As the hub has it: a move already, with its reply still running.
    const waits = session({ state: "handoff", moveAtTurnEnd: LAPTOP, switchAtTurnEnd: true });
    expect(offers(waits)).toEqual([
      ["Studio MacBook", "now"],
      ["Mac mini", "after_reply now"],
      ["build-box", "here now"],
    ]);
    expect(offersFor(waits, all)[2]!.why).toBe("Here until this reply ends.");
  });

  it("offers the machine that a newer hub names for a session that waits", () => {
    const waits = { ...session({ state: "paused", pausedReason: "laptop_away", where: "laptop", runnerDeviceId: null, lastHolderDeviceId: LAPTOP }), continueOn: SERVER };
    expect(continueOn(waits, all)?.name).toBe("build-box");
    expect(offers(waits)[2]).toEqual(["build-box", "now"]);
    expect(continueOn(session({ state: "paused", pausedReason: "laptop_away" }), all)).toBeNull();
  });

  // One computer and one server, and the same with the computer asleep.
  const two = machinesOf(status({ devices: [device({ presence: "online" }), serverDevice()] }));
  const away = machinesOf(status({ devices: [device({ presence: "sleeping" }), serverDevice()] }));
  const lease = (holderDeviceId: string, status: Lease["status"] = "granted") => ({ holderDeviceId, status, epoch: 5, kind: "acp" }) as Lease;
  /** Where a session in the hub's state `handoff` goes, or where it starts. */
  const handed = (patch: Partial<SessionDetail>, machines = two) => {
    const s = session({ state: "handoff", ...patch });
    return [movingTo(s, machines)?.name ?? null, startingOn(s, machines)?.name ?? null];
  };

  it("knows where a session is going, or that nobody can say", () => {
    expect(movingTo(session({ state: "handoff", moveAtTurnEnd: LAPTOP, switchAtTurnEnd: true }), all)?.name).toBe("Studio MacBook");
    expect(movingTo(session({ state: "handoff", moveAtTurnEnd: MINI, switchAtTurnEnd: true, where: "laptop", runnerDeviceId: LAPTOP, lastHolderDeviceId: LAPTOP }), all)?.name).toBe("Mac mini");
    // Its holder is asked to let go of it (modes.md §5.1): it goes to the other machine.
    expect(handed({ lastHolderDeviceId: LAPTOP, lease: lease(LAPTOP, "revoking") })).toEqual(["build-box", null]);
    expect(handed({ lastHolderDeviceId: SERVER, lease: lease(SERVER, "revoking") })).toEqual(["Studio MacBook", null]);
    // Two computers: the hub does not say which one takes it, before it has given it to one.
    expect(handed({ lastHolderDeviceId: SERVER, lease: lease(SERVER, "revoking") }, all)).toEqual([null, null]);
    // It has been given it: it is there, and its agent starts.
    expect(handed({ lastHolderDeviceId: SERVER, lease: lease(MINI) }, all)).toEqual([null, "Mac mini"]);
    // Nothing goes on elsewhere by itself: a session whose computer sleeps is that computer's.
    expect(handed({ where: "laptop", runnerDeviceId: null, lastHolderDeviceId: LAPTOP, lease: null }, away)).toEqual([null, "Studio MacBook"]);
    expect(movingTo(session({}), all)).toBeNull();
    // What its field says: where it goes, and where it is while nobody can say that.
    const unknown = session({ state: "handoff", lastHolderDeviceId: SERVER, lease: lease(SERVER, "revoking") });
    expect([session({ state: "handoff", moveAtTurnEnd: MINI }), unknown, session({})].map((s) => chosenMachine(s, all)?.name)).toEqual(["Mac mini", "build-box", "build-box"]);
  });

  it("tells a start from a move: a machine that had the session gets it again for the next prompt (modes.md §5.2)", () => {
    // The hub has the same state for both. Its machine had given it back, as nothing was to do for some seconds.
    for (const [id, where, name] of [[LAPTOP, "laptop", "Studio MacBook"], [SERVER, "cloud", "build-box"]] as const) {
      const at = { where, runnerDeviceId: null, lastHolderDeviceId: id };
      expect(handed({ ...at, lease: null })).toEqual([null, name]);
      expect(handed({ ...at, lease: lease(id) })).toEqual([null, name]);
      // It has said yes, and its agent is not there yet: after a move, too.
      expect(handed({ ...at, lease: lease(id, "active") })).toEqual([null, name]);
    }
    // A new session, which no machine has had.
    expect(handed({ lastHolderDeviceId: null, lease: lease(LAPTOP) })).toEqual([null, "Studio MacBook"]);
    // A server that he picked while it was off: it starts once his computer has sent the rest of the session.
    const off = { state: "off", since: 0, can: { start: true, stop: false, restart: false }, by: [], provider: "aws", key: "none" } as const;
    const waits = session({ state: "handoff", where: "cloud", runnerDeviceId: null, lastHolderDeviceId: LAPTOP, lease: null });
    const there = machinesOf(status({ machine: power({ provider: "own", power: off as never }) }));
    expect([movingTo(waits, there)?.name, startingOn(waits, there)?.name, sessionWords(waits, there).line]).toEqual(["build-box", undefined, "Moving to build-box"]);
    // One that runs, and one that moves after its reply, start nowhere.
    expect(startingOn(session({ state: "running", lease: lease(SERVER, "active") }), two)).toBeNull();
    expect(startingOn(session({ state: "handoff", moveAtTurnEnd: LAPTOP, switchAtTurnEnd: true, lease: lease(SERVER, "revoking") }), two)).toBeNull();
  });

  it("knows where the next message goes: to the machine the session is on, whoever holds it, sleeps, or starts the new ones", () => {
    const next = (patch: Partial<SessionDetail>, mode: "laptop" | "cloud", machines: Device[]) =>
      chosenMachine(session({ state: "idle", ...patch }), machinesOf(status({ mode, devices: machines })))?.name;
    const [awake, asleep, server] = [device({ presence: "online" }), device({ presence: "sleeping" }), serverDevice()];
    const onServer = { where: "cloud", runnerDeviceId: null, lastHolderDeviceId: SERVER } as const;
    const onLaptop = { where: "laptop", runnerDeviceId: null, lastHolderDeviceId: LAPTOP } as const;
    for (const mode of ["laptop", "cloud"] as const) {
      expect([mode, next({ ...onServer, lease: lease(SERVER, "active") }, mode, [awake, server]), next({ ...onServer, lease: null }, mode, [awake, server])]).toEqual([mode, "build-box", "build-box"]);
      expect([mode, next({ ...onLaptop, lease: null }, mode, [awake, server]), next({ ...onLaptop, lease: null }, mode, [asleep, server])]).toEqual([mode, "Studio MacBook", "Studio MacBook"]);
    }
  });

  it("says that the next message starts a server only where it does: the session rests on it, it is off, and the hub can start it", () => {
    const at = (patch: Partial<SessionDetail>, server: Parameters<typeof power>[0] = { state: "stopped" }, hub: Parameters<typeof status>[0] = { mode: "cloud" }) => {
      const now = status({ ...hub, devices: [device(), serverDevice({ presence: "offline" })], machine: power(server) });
      app.set({ status: now });
      return startsWith(session({ state: "idle", lastHolderDeviceId: SERVER, lease: null, attached: null, ...patch }), machinesOf(now))?.name ?? null;
    };
    expect(at({})).toBe("build-box");
    expect(at({}, { state: "ready" })).toBeNull();
    expect(at({}, { state: "stopped", provider: "own", alwaysOn: true })).toBeNull();
    expect(at({ state: "paused", pausedReason: "budget_exceeded" })).toBeNull();
    // Where new sessions start says nothing about this one.
    expect(at({}, { state: "stopped" }, { mode: "laptop" })).toBe("build-box");
    // Its next message goes to the computer.
    expect(at({ where: "laptop", runnerDeviceId: null, lastHolderDeviceId: LAPTOP })).toBeNull();
    app.set({ status: null });
  });

  it("knows the machine the owner has picked here, from his tap until the hub has given it the session", async () => {
    const to = all.find((m) => m.id === MINI)!;
    const at = session({ sessionId: "s1", epoch: 4, state: "idle", lastHolderDeviceId: SERVER, lease: lease(SERVER, "active") });
    app.set({ auth: "signed_in", status: status(), sessions: byId(at) });
    const goes = (patch: Partial<SessionDetail> = {}) => movingTo({ ...at, ...patch }, all)?.name ?? null;
    let answer: () => Response = () => json(202, { session: { ...at, updatedAt: at.updatedAt + 1, state: "handoff", lease: lease(SERVER, "revoking") } });
    setFetch(async () => answer());
    const moved = moveTo(at, to, "now");
    // At the tap: the hub has not answered, and the machine that has the session still holds it.
    expect(app.get().sessions.s1).toMatchObject({ state: "handoff", lease: { status: "active" } });
    expect(goes({ state: "handoff" })).toBe("Mac mini");
    expect(await moved).toBe(true);
    // The hub's own words, which name no target before it has given the session to one.
    expect(movingTo(app.get().sessions.s1!, all)?.name).toBe("Mac mini");
    // One that waits for the reply's end has the hub's own word for it, and another page may have picked another machine.
    expect(goes({ state: "handoff", moveAtTurnEnd: LAPTOP, switchAtTurnEnd: true })).toBe("Studio MacBook");
    // From its next epoch on the hub's word counts: it is there and starts, and who gets it after that is another pick.
    expect([goes({ state: "handoff", epoch: 5, lease: lease(MINI) }), startingOn({ ...at, state: "handoff", epoch: 5, lease: lease(MINI) } as SessionDetail, all)?.name]).toEqual([null, "Mac mini"]);
    expect(goes({ state: "handoff", epoch: 5, lease: lease(MINI, "revoking"), lastHolderDeviceId: MINI })).toBeNull();
    // A pick that the hub refuses is none.
    answer = () => apiError(409, "machine_unavailable");
    expect(await moveTo({ ...at, epoch: 6 }, to, "now")).toBe(false);
    expect(goes({ state: "handoff", epoch: 6, lease: lease(SERVER, "revoking") })).toBeNull();
    app.set({ auth: "signed_out" });
    app.set({ auth: "unknown", status: null, sessions: {}, toasts: [] });
  });
});

describe("a new session that waits", () => {
  it("names its machine where the hub's reason leaves no doubt which one it is", () => {
    const at = (pausedReason: string | null, ...more: Device[]) => startWaitsFor({ pausedReason } as never, machinesOf(status({ devices: [device(), serverDevice(), ...more] })))?.name ?? null;
    expect([at("laptop_away"), at("machine_offline"), at("machine_start_failed"), at("budget_exceeded")]).toEqual(["Studio MacBook", "build-box", "build-box", "build-box"]);
    // With two computers or two servers it can be either; a sign-in and a folder's question can be about any machine.
    expect(at("machine_offline", serverDevice({ deviceId: "dev_other", name: "gpu-box", lastSeenAt: 1 }))).toBeNull();
    expect([at("laptop_away", mini), at("agent_auth_missing"), at("trust_needed"), at("brand_new"), at(null)]).toEqual([null, null, null, null, null]);
  });
});

describe("the words of a session", () => {
  const all = machinesOf(status());
  const say = (patch: Parameters<typeof session>[0]) => {
    const w = sessionWords(session({ lastActivityAt: 1000, ...patch }), all, 1000);
    return [w.chip?.text ?? null, w.line, w.button?.label ?? null];
  };

  it("has a chip, a line with the machine's own name and the one button that helps, for every state", () => {
    expect([
      say({ state: "idle" }),
      say({ state: "running" }),
      say({ state: "awaiting_permission", pendingInputs: 1 }),
      say({ state: "running", moveAtTurnEnd: LAPTOP, switchAtTurnEnd: true }),
      say({ state: "handoff", moveAtTurnEnd: LAPTOP, switchAtTurnEnd: true }),
      say({ state: "handoff", lastHolderDeviceId: SERVER, lease: { holderDeviceId: SERVER, status: "revoking" } as Lease }),
      say({ state: "handoff", lastHolderDeviceId: SERVER, lease: { holderDeviceId: SERVER, status: "granted" } as Lease }),
      say({ state: "paused", pausedReason: "laptop_away", where: "laptop" }),
      say({ state: "paused", pausedReason: "budget_exceeded" }),
      say({ state: "paused", pausedReason: "machine_start_failed" }),
      say({ state: "paused", pausedReason: "trust_needed" }),
      say({ state: "error", errorReason: "agent_crashed", errorMessage: "exit 1" }),
    ]).toEqual([
      ["Done", "active just now", null],
      ["Working", "active just now", null],
      ["Needs you", "active just now", null],
      ["Moving", "Moves to Studio MacBook when this reply ends.", "Move now"],
      ["Moving", "Moves to Studio MacBook when this reply ends.", "Move now"],
      ["Moving", "Moving to Studio MacBook", null],
      ["Working", "Waiting for build-box…", null],
      ["Waiting", "Studio MacBook is asleep. This session waits.", null],
      ["Needs you", "Today's limit on servers is used up.", "Change the limit"],
      ["Needs you", "build-box did not start.", "Retry"],
      ["Needs you", "This folder needs your yes. Claude waits for it.", null],
      ["Error", "Claude crashed on build-box and could not restart.", "Retry"],
    ]);
  });

  it("gives an unknown state or reason of a newer hub a plain sentence, and never its code", () => {
    expect(say({ state: "paused", pausedReason: "brand_new" as never })).toEqual(["Waiting", "This session waits.", null]);
    expect(say({ state: "hibernating" as never })[0]).toBe("Waiting");
    expect(say({ state: "error", errorReason: "brand_new" as never })[1]).toBe("This session stopped with an error.");
  });

  it("names the machine that has what the hub lacks of a session, and says how it goes on", () => {
    const off = { state: "off", since: 0, can: { start: true, stop: false, restart: false }, by: [], provider: "aws", key: "none" } as const;
    const there = machinesOf(status({ machine: power({ provider: "own", power: off as never }) }));
    const s = session({ state: "paused", pausedReason: "state_unavailable", where: "laptop", lastHolderDeviceId: SERVER });
    const line = "The newest part of this session is still on build-box.";
    expect(sessionWords({ ...s, continueOn: SERVER } as SessionSummary, there)).toMatchObject({ line, help: "build-box is off and starts first.", button: { label: "Continue on build-box" } });
    expect(sessionWords(s, there)).toMatchObject({ line, help: "Retry once it is online.", button: { label: "Retry" } });
  });

  it("offers to go on elsewhere where a newer hub says so", () => {
    expect(sessionWords({ ...session({ state: "paused", pausedReason: "laptop_away", where: "laptop" }), continueOn: SERVER } as SessionSummary, all).button).toMatchObject({ does: "continue_on", label: "Continue on build-box" });
  });
});

describe("the words of a machine", () => {
  const now = new Date(2026, 11, 21, 20, 0).getTime();
  it("says since when one is away: the time today, the day before that", () => {
    expect(sinceWords(new Date(2026, 11, 21, 18, 20).getTime(), now, "en-GB")).toBe("since 18:20");
    expect(sinceWords(new Date(2026, 11, 16, 18, 20).getTime(), now, "en-GB")).toBe("since 16 Dec");
  });

  it("says how far a server's start is, and when the hub tries again", () => {
    const starts = (m: Parameters<typeof power>[0]) => startingWords(machinesOf(status({ machine: power({ state: "starting", ...m }) }))[1]!.server, now);
    expect(starts({})).toBe("Starting");
    expect(starts({ settingUp: true })).toBe("Still setting up");
    expect(starts({ retry: { attempt: 1, nextAt: now + 120_000 } as never })).toBe("Did not start. Tries again in 2 min");
    expect(starts({ retry: { attempt: 1, nextAt: now - 1 } as never })).toBe("Did not start. Trying again now");
    expect(startingWords(null, now)).toBe("Starting");
  });

  it("names the command that helps a server that is not set up, and none where setup cannot add one", () => {
    expect(notSetUpWords("none")).toEqual({ line: "No server is set up. Sessions wait while your computer sleeps." });
    for (const provider of ["own", "fly"]) expect(notSetUpWords(provider).help).toContain("`npx lunafold init --recover`");
  });
});
