// @vitest-environment happy-dom
import { readFileSync } from "node:fs";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import listFile from "../../../contracts/agent-list.json";
import { AGENT_PROFILES } from "../../../contracts/ts/src/agent-profiles.ts";
import type { AgentAuthStatus, SessionDetail } from "../src/contract.ts";
import { ApiError, describeError } from "../src/api/errors.ts";
import { setFetch } from "../src/api/http.ts";
import { agentInfo, everyAgent, fits, searchAgents } from "../src/state/agentInfo.ts";
import { offeredModes, startModes } from "../src/state/agentMode.ts";
import { agentChoice, agentName, inAgentOrder, isOwnAgent, isRemoved, noteOwnAgents, ownedAgents } from "../src/state/agents.ts";
import { agentProblem, changeWords, goesOnAt, listed, problemWords, signInOn, standingNote, stepLine } from "../src/state/agentStates.ts";
import { app, onViewerMessage, signedOut } from "../src/state/app.ts";
import type { ViewBlock } from "../src/state/chatView.ts";
import { Earlier, passagesIn } from "../src/state/earlier.ts";
import { machinesOf } from "../src/state/machines.ts";
import { boxOf, carryBox, send, sendAgain, setDraft } from "../src/state/outbox.ts";
import { withoutHandover } from "../src/state/passages.ts";
import type { SessionController, SessionView } from "../src/state/sessionController.ts";
import { applySessionsChanged } from "../src/state/sessions.ts";
import { sessionWords } from "../src/state/sessionWords.ts";
import { standingOf } from "../src/state/start.ts";
import { startThenSend } from "../src/state/startThenSend.ts";
import { startWaitsWords } from "../src/state/startWords.ts";
import { createStore } from "../src/state/store.ts";
import { agentWords } from "../scripts/agent-words.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { byId, device, LAPTOP, power, SERVER, serverDevice, session, status } from "./helpers/hub.ts";
import { flush } from "./helpers/timers.ts";

// Any agent beside Claude: its name, where it stands on each machine, what the page says of that, and the conversation
// that goes from one agent to the next (contracts/agents.md §3.12, handoff.md §13).

const says = (agent: string, state: AgentAuthStatus["state"] | null, more: Partial<AgentAuthStatus> = {}): AgentAuthStatus =>
  ({ agent, ok: state === "ready" || state === null, ...(state ? { state } : {}), warnings: [], ...more }) as unknown as AgentAuthStatus;
const hub = (laptop: AgentAuthStatus[], server: AgentAuthStatus[] = laptop, added?: string[]) =>
  status({
    settings: { ...status().settings, ...(added ? { agents: added } : {}) },
    devices: [device({ name: "MacBook", presence: "online", agents: laptop }), serverDevice({ name: "gpu-box", presence: "online", agents: server })],
    machine: power(),
  });
const machines = (...args: Parameters<typeof hub>) => machinesOf(hub(...args));
const on = (list: ReturnType<typeof machines>, id: string) => list.find((m) => m.id === id)!;
/** gpu-box as a server of the owner's own: how it stands, and what it says of its agents. */
const box = (state: string, agents: AgentAuthStatus[] = [says("claude", "ready"), says("goose", "ready")], more: object = {}) => {
  const own = { state, since: 0, can: { start: state === "off", stop: state === "on", restart: false }, by: [], provider: "aws", key: "none", ...more };
  const s = hub([says("claude", "ready")], agents, ["goose"]);
  return on(machinesOf({ ...s, machine: power({ provider: "own", power: own as never }), devices: [s.devices[0]!, { ...s.devices[1]!, presence: state === "on" ? "online" : "offline" }] }), SERVER);
};

afterEach(() => {
  noteOwnAgents([]);
  signedOut();
  app.set({ auth: "unknown", status: null, toasts: [] });
});

describe("the name of an agent", () => {
  it("is the one of its profile or of the list, for every agent there is", () => {
    // Also one that is offered nowhere now: its sessions keep their name.
    const all = [...AGENT_PROFILES, ...(listFile.agents as Array<{ kind: string; name: string; pickerName?: string }>)].map((a) => [a.kind, a.pickerName ?? a.name]);
    expect(all.map(([kind]) => [kind, agentName(kind!)])).toEqual(all);
    // None of them is taken for one that a person added with a file of his own.
    expect(all.filter(([kind]) => isOwnAgent(kind!))).toEqual([]);
  });

  it("of an own agent is what its computer says, and says whose it is where it looks like another", () => {
    const named = (name: string) => (noteOwnAgents([{ agents: [says("my-one", "ready", { name })] }]), agentName("my-one"));
    expect(named("House helper")).toBe("House helper");
    for (const name of ["Claude", "claude code", "C l a u d e", "\u200bClaude", "Сlaude", "Codex 2", "Lunafold"]) expect(named(name), name).toMatch(/ \(added by you\)$/);
    expect(named("\u202eedualC")).toBe("edualC");
    // A name in another alphabet alone is a name.
    expect(named("Помощник")).toBe("Помощник");
  });

  it("puts Claude first, then the ones most people know, then all others by name", () => {
    expect(inAgentOrder(["qwen", "goose", "opencode", "claude", "cline", "codex", "goose"])).toEqual(["claude", "codex", "opencode", "cline", "goose", "qwen"]);
  });
});

describe("the agents that the owner has", () => {
  it("are none that he can add to while the hub knows no others", () => {
    const old = hub([says("claude", null), says("codex", null)]);
    expect(ownedAgents(old)).toBeNull();
    expect(agentChoice(old, machinesOf(old))).toEqual({ agents: ["claude", "codex"], adds: false });
  });

  it("are Claude, those he added, and those of a file on one of his computers", () => {
    expect(ownedAgents(hub([], [], []))).toEqual(["claude"]);
    expect(ownedAgents(hub([says("claude", "ready"), says("my-one", "ready", { name: "House helper" })], [], ["goose"]))).toEqual(["claude", "goose", "my-one"]);
    // Also those that are not ready anywhere: each row says why.
    const s = hub([says("claude", "ready"), says("goose", "installing")], [], ["goose"]);
    expect(agentChoice(s, machinesOf(s))).toEqual({ agents: ["claude", "goose"], adds: true });
  });
});

describe("where an agent stands", () => {
  it("is what its machine says of it, and what that leaves out", () => {
    const m = machines([says("claude", "ready"), says("goose", "sign_in"), says("my-one", "ready")], [says("claude", "ready")]);
    const [mac, box] = [on(m, LAPTOP), on(m, SERVER)];
    expect(["claude", "goose", "cline", "my-one"].map((a) => standingOf(a, mac))).toEqual(["ready", "sign_in", "installing", "ready"]);
    expect(["goose", "my-one"].map((a) => standingOf(a, box))).toEqual(["installing", "unsupported"]);
    // A machine from before says only whether each is signed in, and nothing of the others.
    const old = on(machines([says("claude", null), says("codex", null, { ok: false })]), LAPTOP);
    expect(["claude", "codex", "goose"].map((a) => standingOf(a, old))).toEqual(["ready", "sign_in", "update"]);
  });

  it("is one thing to do in the row of a list", () => {
    const m = on(machines([says("claude", "ready"), says("goose", "installing"), says("cline", "sign_in"), says("kilo", "failed"), says("qwen", "unsupported")]), LAPTOP);
    expect(["claude", "goose", "cline", "kilo", "qwen"].map((a) => standingNote(a, m))).toEqual([null, "Being installed on MacBook", "Sign in on MacBook first", "Did not start on MacBook", "Does not run on MacBook"]);
  });

  it("says the next step first in the list of agents", () => {
    const line = (laptop: AgentAuthStatus["state"], server: AgentAuthStatus["state"]) => stepLine("goose", machines([says("goose", laptop)], [says("goose", server)]));
    expect(line("installing", "ready")).toBe("Installing on MacBook");
    expect(line("sign_in", "sign_in")).toBe("Sign in on MacBook and gpu-box");
    expect(line("ready", "sign_in")).toBe("Ready on MacBook. Sign in on gpu-box");
    expect(line("failed", "ready")).toBe("Ready on gpu-box. Did not start on MacBook");
    expect(line("ready", "ready")).toBe("Ready");
    expect(line("ready", "unsupported")).toBe("Ready on MacBook");
    // An own agent is on its own computer alone, so nothing is missing.
    expect(stepLine("my-one", machines([says("my-one", "ready")], [says("claude", "ready")]))).toBe("Ready");
    // Nobody knows it of a machine that has said nothing yet.
    expect(stepLine("goose", machines([says("goose", "ready")], []))).toBe("Ready");
    expect(stepLine("goose", machines([], []))).toBe("Waits for a machine");
    expect(listed(["a", "b", "c"])).toBe("a, b and c");
  });

  it("waits for a machine that is off: nothing is being installed there", () => {
    const off = (laptop: AgentAuthStatus["state"], state: string) => {
      const s = hub([says("goose", laptop)], [says("goose", "installing")]);
      return machinesOf({ ...s, machine: power({ state: state as never }), devices: [s.devices[0]!, { ...s.devices[1]!, presence: state === "ready" ? "online" : "offline" }] });
    };
    expect(["ready", "stopped"].map((state) => stepLine("goose", off("ready", state)))).toEqual(["Installing on gpu-box", "Ready on MacBook. Waits for gpu-box"]);
    // What there is to do comes first.
    expect(stepLine("goose", off("sign_in", "stopped"))).toBe("Sign in on MacBook");
    expect(standingNote("goose", on(off("ready", "stopped"), SERVER))).toBe("Waits for gpu-box");
  });

  it("has a sentence for each reason, with the names in it", () => {
    expect(problemWords("disk_full", "goose", { name: "gpu-box" })).toBe("The disk of gpu-box is full. Make room there, and it goes on.");
    // One that this page does not know yet.
    expect(problemWords("new_word" as never, "goose", { name: "gpu-box" })).toBe("Goose did not start on gpu-box.");
  });
});

describe("an agent that the owner removed", () => {
  const waits = session({ agent: "goose", state: "paused", pausedReason: "agent_not_available", where: "none", runnerDeviceId: null, lastHolderDeviceId: SERVER });
  const gone = "Goose is not one of your agents any more. Add it again first.";
  const notYet = "Goose can't start on gpu-box yet. This session waits.";

  it.each<[string, string[] | undefined, string]>([
    ["is what a session and a start wait for", ["cline"], gone],
    ["is so when it was the last one too", [], gone],
    ["is not meant while he has it", ["goose"], notYet],
    ["is nothing that an older hub knows", undefined, notYet],
  ])("%s", (_what, added, line) => {
    const s = hub([says("claude", "ready")], [says("claude", "ready")], added);
    onViewerMessage({ v: 1, ts: 0, type: "status.changed", status: s });
    expect(sessionWords(waits, machinesOf(s)).line).toBe(line);
    expect(startWaitsWords("agent_not_available", on(machinesOf(s), SERVER), "goose")).toEqual({ line });
  });

  it("is told by the hub's refusal of a message, and never of Claude or of an own one", () => {
    const refused = (reason: string) => describeError(new ApiError(409, { code: "agent_not_available", message: "x", retryable: false, details: { reason } } as never));
    expect([refused("not_added"), refused("failed")]).toEqual(["This agent is not one of your agents any more. Add it again first.", "This agent cannot start there now."]);
    noteOwnAgents([], []);
    expect(["claude", "my-one", "goose"].map(isRemoved)).toEqual([false, false, true]);
  });
});

describe("the sign-in of an agent", () => {
  const here = [{ id: "browser", name: "Browser", where: "here" as const }];
  const code = [{ id: "code", name: "Code", where: "terminal" as const }];

  it("opens on the computer itself, and the line has the server's address to fill in", () => {
    const m = machines([says("goose", "sign_in", { signIn: [...code, ...here] })], [says("goose", "sign_in", { signIn: code })]);
    expect(signInOn("goose", on(m, LAPTOP), m)).toMatchObject({ way: here[0], opensOn: { id: LAPTOP }, command: "lunafold agent login goose" });
    // The name of a server is no address of it.
    expect(signInOn("goose", on(m, SERVER), m)).toMatchObject({ way: code[0], opensOn: { id: LAPTOP }, command: "lunafold agent login goose --on user@server" });
  });

  it("has only the line where no computer is on, or none can open it", () => {
    const s = hub([says("goose", "sign_in", { signIn: here })], [says("goose", "sign_in")]);
    const away = machinesOf({ ...s, devices: [{ ...s.devices[0]!, presence: "offline" }, s.devices[1]!] });
    expect(signInOn("goose", on(away, LAPTOP), away).opensOn).toBeNull();
    expect(signInOn("goose", on(away, SERVER), away)).toMatchObject({ way: null, opensOn: null });
  });

  it("is on the server's own console where a line there brought it in: no computer knows its address", () => {
    const s = hub([], [says("goose", "sign_in", { signIn: code })]);
    const m = machinesOf({ ...s, devices: [s.devices[0]!, { ...s.devices[1]!, addedVia: "line" }] });
    expect(signInOn("goose", on(m, SERVER), m)).toEqual({ way: code[0], opensOn: null, command: "docker exec -it lunafold-machine lunafold agent login goose" });
  });
});

describe("the list of agents", () => {
  const all = everyAgent();

  it("has each agent once, by name, without Claude, and one line about it", () => {
    expect(all.map((a) => a.name)).toEqual([...all.map((a) => a.name)].sort((a, b) => a.localeCompare(b)));
    expect(new Set(all.map((a) => a.kind)).size).toBe(all.length);
    expect(all.some((a) => a.kind === "claude")).toBe(false);
    for (const a of all) {
      expect(a.about.length, a.kind).toBeGreaterThan(0);
      expect(a.maker, a.kind).toBeTruthy();
      expect(new URL(a.page!).protocol, a.kind).toBe("https:");
      expect(`${a.about} ${a.note ?? ""}`, a.kind).not.toMatch(/not tested|\bbasic\b|experimental|\bbeta\b/i);
    }
    expect(agentInfo("gemini").note).toBe("For companies and API keys");
  });

  it("finds one by its name, its maker or what it is, and nothing for other words", () => {
    expect(searchAgents(all, "  GOOSE ").map((a) => a.kind)).toEqual(["goose"]);
    expect(searchAgents(all, `goose ${agentInfo("goose").maker!.split(" ")[0]}`).map((a) => a.kind)).toEqual(["goose"]);
    expect(searchAgents(all, "zebra")).toEqual([]);
    expect(searchAgents(all, " ")).toEqual(all);
  });

  it("knows where one runs by its systems", () => {
    const m = (os: string, arch: string) => ({ device: device({ os, arch } as never) });
    const kind = "goose";
    expect(fits({ kind, systems: ["linux-x64"] }, m("linux", "amd64"))).toBe(true);
    expect(fits({ kind, systems: ["linux-x64"] }, m("darwin", "arm64"))).toBe(false);
    expect(fits({ kind, systems: null }, m("darwin", "arm64"))).toBe(true);
    expect(fits({ kind, systems: ["linux-x64"] }, { device: null })).toBe(true);
    // On Windows Lunafold starts Claude alone, also where the maker has a build (D-434).
    expect(fits({ kind, systems: ["windows-x64"] }, m("windows", "amd64"))).toBe(false);
    expect(fits({ kind: "claude", systems: null }, m("windows", "amd64"))).toBe(true);
  });

  it("comes with the app without how an agent is installed and started", () => {
    for (const file of ["agent-list.json", "agent-profiles/codex.json"]) {
      const text = agentWords(readFileSync(`${import.meta.dirname}/../../../contracts/${file}`, "utf8"));
      expect(text, file).toContain('"maker"');
      expect(text, file).not.toMatch(/"(install|command|args|env|package|version|sha256|integrity)"/);
    }
    const kept = JSON.parse(agentWords(readFileSync(`${import.meta.dirname}/../../../contracts/agent-list.json`, "utf8"))) as { agents: Array<{ kind: string; systems: string[] }> };
    expect(kept.agents.map((a) => [a.kind, a.systems])).toEqual(listFile.agents.map((a) => [a.kind, a.systems]));
  });
});

describe("the modes of another agent", () => {
  const m = on(machines([says("goose", "ready"), says("codex", "ready", { modes: [{ id: "auto", name: "Auto" }, { id: "read-only", name: "Read only" }, { id: "full", name: "Full access" }], phoneModes: ["read-only", "auto"] })]), LAPTOP);

  it("are those its machine lets a page start it in, and none for one without", () => {
    expect(startModes("codex", m).map((x) => x.label)).toEqual(["Read only", "Auto"]);
    expect(startModes("goose", m)).toEqual([]);
    expect(startModes("claude", m)).toHaveLength(5);
  });

  it("are the same in an open session, by the agent's own names", () => {
    const open = { agent: "codex", agentModes: { currentModeId: "auto", availableModes: [{ id: "auto", name: "Auto" }, { id: "full", name: "Full access" }] } } as never;
    expect(offeredModes(open, m).map((x) => x.label)).toEqual(["Auto"]);
  });
});

describe("a change of the agent", () => {
  const change = (state: "waiting" | "starting" | "failed", code?: string, pausedReason: string | null = null, details?: object) =>
    changeWords({ agent: "claude", state: "running", pausedReason, agentChange: { agent: "goose", state, at: 1, ...(code ? { error: { code, message: "x", retryable: true, details } } : {}) } } as never);

  it("says what it waits for, and why it failed, in a sentence", () => {
    expect(changeWords({ agent: "claude", state: "idle", pausedReason: null })).toBeNull();
    expect(change("waiting")).toEqual({ line: "Goose goes on when this reply ends.", failed: false });
    expect(change("waiting", undefined, "trust_needed")).toEqual({ line: "Goose goes on once you trust this folder.", failed: false });
    expect(change("starting")).toEqual({ line: "Goose is starting. Claude stays until it answers.", failed: false });
    expect(change("failed", "agent_start_failed")).toEqual({ line: "Goose did not answer. Claude is still here.", failed: true });
    expect(change("failed", "agent_not_signed_in")?.line).toBe("Goose is not signed in there. Claude is still here.");
    expect(change("failed", "agent_not_available")?.line).toBe("Goose could not start there. Claude is still here.");
    expect(change("failed", "agent_not_available", null, { reason: "installing" })?.line).toBe("Goose is still being installed there. Claude is still here.");
    expect(change("failed", "agent_not_available", null, { reason: "device_outdated" })?.line).toBe("Update Lunafold there first. Claude is still here.");
    // The new agent reads the conversation in the hub: without room or a day's rest there it has nothing to go on with.
    expect(change("failed", "insufficient_storage")?.line).toBe("Goose could not start: your hub is full, and it reads the conversation there. Claude is still here.");
    expect(change("failed", "platform_quota_exceeded")?.line).toBe("Goose could not start: Cloudflare's limit for today is reached, and it reads the conversation in your hub. Claude is still here.");
    expect(change("failed", "sync_timeout")?.line).toBe("Goose could not start: the newest files did not arrive there in time. Claude is still here.");
    expect(change("failed", "machine_unavailable", null, { reason: "budget_exceeded" })?.line).toBe("Today's limit on servers is used up. Claude is still here.");
    // No fault of the agent: it was not asked at all.
    for (const code of ["laptop_not_present", "machine_unavailable"]) {
      expect(change("failed", code)?.line).toBe("Goose could not start: this session's machine went away. Claude is still here.");
    }
    app.set({ status: hub([]) });
    const lies = (deviceId: string) => changeWords({ agent: "claude", state: "idle", pausedReason: null, agentChange: { agent: "goose", state: "failed", at: 1, error: { code: "state_unavailable", message: "x", retryable: true, details: { deviceId } } } } as never)?.line;
    expect(lies(LAPTOP)).toBe("Goose could not start: the newest part of this session is still on MacBook. Claude is still here.");
    expect(lies("dev_01m2h6rpe8nq3q1hhw4qwhkr00")).toBe("Goose could not start: the newest part of this session is still on your other computer. Claude is still here.");
  });

  it("waits for a server that is off, that starts or that stops", () => {
    const waits = (m: ReturnType<typeof box>, patch: object = {}) => changeWords({ agent: "claude", state: "paused", pausedReason: "machine_offline", agentChange: { agent: "goose", state: "waiting", at: 1 }, ...patch } as never, m);
    expect(waits(box("off"))).toEqual({ line: "gpu-box is off. Goose goes on once it is on.", failed: false });
    // The hub calls it a move while the server starts for the change.
    expect(waits(box("starting"), { state: "handoff", pausedReason: null })).toEqual({ line: "gpu-box is starting. Goose goes on once it is on.", failed: false });
    expect(waits(box("stopping"))).toEqual({ line: "gpu-box is stopping. Goose goes on once it is on again.", failed: false });
    // Nothing on this page starts it: the line says what does.
    expect(waits(box("off", undefined, { can: { start: false, stop: false, restart: false }, noPlan: "ids" }))).toEqual({ line: "gpu-box is off. Goose goes on once it is on. Start it at your provider.", failed: false });
    // Until the reply on it has ended, that is what it waits for.
    expect(waits(box("stopping"), { state: "running", pausedReason: null })?.line).toBe("Goose goes on when this reply ends.");
  });

  it("does not speak of a reply where none runs, and names what comes first", () => {
    const says1 = (m: ReturnType<typeof box> | null, change: object = {}) => changeWords({ agent: "claude", state: "handoff", pausedReason: null, agentChange: { agent: "goose", state: "waiting", at: 1, ...change } } as never, m)?.line;
    expect(says1(box("on"))).toBe("Goose is starting. Claude stays until it answers.");
    expect(says1(box("on", [says("claude", "ready"), says("goose", "installing")]))).toBe("Goose is being installed on gpu-box. Claude stays until it answers.");
    expect(says1(box("on"), { state: "starting", project: true })).toBe("Goose starts once the project is ready. Claude stays until it answers.");
  });

  it("can begin on a server that is off, which starts and installs the agent, and says so before the tap", () => {
    const at = (...args: Parameters<typeof box>) => goesOnAt("goose", box(...args));
    const lacks = [says("claude", "ready"), says("goose", "installing")];
    expect(goesOnAt("goose", null)).toEqual({ can: true, line: null, lacks: null });
    expect(at("on")).toEqual({ can: true, line: null, lacks: null });
    expect(at("off")).toEqual({ can: true, line: "gpu-box is off. It starts first.", lacks: null });
    expect(at("off", lacks)).toEqual({ can: true, line: "gpu-box is off. It starts first and installs Goose.", lacks: null });
    expect(at("starting", lacks)).toEqual({ can: true, line: "gpu-box is starting. Goose goes on once it is on.", lacks: null });
    // What only the owner can do stays in the way, on or off.
    expect(at("off", [says("claude", "ready"), says("goose", "sign_in")])).toEqual({ can: false, line: "Goose is not signed in on gpu-box.", lacks: "sign_in" });
    expect(at("on", lacks)).toEqual({ can: false, line: "Goose is being installed on gpu-box.", lacks: "installing" });
    expect(at("off", [says("claude", null)])).toEqual({ can: false, line: "Update gpu-box first.", lacks: "update" });
    // One that nobody can start from here, and a computer that sleeps.
    expect(at("off", lacks, { can: { start: false, stop: false, restart: false }, asleep: true })).toEqual({ can: false, line: "gpu-box is off. Wake one of your computers to start it.", lacks: null });
    const s = hub([says("claude", "ready"), says("goose", "ready")]);
    expect(goesOnAt("goose", on(machinesOf({ ...s, devices: [{ ...s.devices[0]!, presence: "sleeping" }, s.devices[1]!] }), LAPTOP))).toEqual({ can: false, line: "MacBook is asleep. Goose can go on there once it is back.", lacks: null });
  });

  it("that the hub does not take has a sentence too", () => {
    const why = (code: string, details: Record<string, unknown> = {}) => agentProblem(new ApiError(409, { code, message: "x", retryable: false, details } as never), "goose", { name: "MacBook" });
    expect(why("agent_not_available", { reason: "not_added" })).toBe("Goose is not one of your agents any more. Add it again first.");
    expect(why("agent_not_available", { reason: "device_outdated" })).toBe("Update Lunafold on MacBook first.");
    expect(why("agent_not_signed_in")).toBe("Goose is not signed in on MacBook.");
    expect(why("invalid_state", { state: "agent_change" })).toBe("Another agent is going on already. Cancel that first.");
    expect(why("invalid_state", { state: "in_use" })).toBe("A session of Goose is still running. Stop it first.");
    expect(why("too_large", { limitName: "addedAgentsMax", limit: 10 })).toBe("You have 10 agents. Remove one first.");
    expect(why("laptop_not_present")).toBe("MacBook is not on now.");
    expect(why("machine_unavailable", { reason: "machine_offline" })).toBe("MacBook is not on now.");
    expect(why("machine_unavailable", { reason: "budget_exceeded" })).toBe("Today's limit on servers is used up.");
    expect(why("insufficient_storage", { limitName: "storageBudgetBytes" })).toBe("Your hub is full, and Goose reads the conversation there. Your hub's page under Machines shows what helps.");
    expect(why("platform_quota_exceeded", { resetAt: 0 })).toMatch(/^Cloudflare's limit for today is reached\. It goes on (tomorrow )?at /);
  });

  it("leaves the earlier session out of every list", () => {
    const [old, next] = [session({ sessionId: "old" }), session({ sessionId: "new", continues: "old" })];
    const after = applySessionsChanged(byId(old), [{ ...old, continuedBy: "new" }, next], []);
    expect(Object.keys(after)).toEqual(["new"]);
  });

  it("takes along what is typed", () => {
    setDraft("old", "And then");
    carryBox("old", "new");
    expect([boxOf("old").store.get().text, boxOf("new").store.get().text]).toEqual(["", "And then"]);
    // What is typed there already stays, too.
    setDraft("old", "More");
    carryBox("old", "new");
    expect(boxOf("new").store.get().text).toContain("And then");
    expect(boxOf("new").store.get().text).toContain("More");
  });

  it("sends a message to the agent that goes on, under the same key, when it was on its way to the one before", async () => {
    const calls: Array<[string, string]> = [];
    setFetch(async (input, init) => {
      const { idempotencyKey } = JSON.parse(String(init.body)) as { idempotencyKey: string };
      calls.push([input, idempotencyKey]);
      if (input.includes("/old/")) return apiError(409, "invalid_state", { details: { state: "not_current", sessionId: "new" } });
      return json(202, { prompt: { promptId: "p1" }, position: 0 });
    });
    await send(session({ sessionId: "old" }), "Go on");
    expect(calls.map(([path]) => path)).toEqual(["/v1/sessions/old/prompt", "/v1/sessions/new/prompt"]);
    expect(calls[0]![1]).toBe(calls[1]![1]);
    expect(boxOf("old").store.get().out).toEqual([]);
    expect(boxOf("new").store.get().out).toMatchObject([{ text: "Go on", state: "sent", promptId: "p1" }]);
  });

  describe("a message whose answer never came", () => {
    let had = true;
    let away = true;
    /** Nothing gets through at all: the page goes on trying by itself (sending.test.ts), and says nothing. */
    let tunnel = false;
    let calls: string[];
    beforeEach(() => {
      vi.useFakeTimers();
      [had, away, tunnel, calls] = [true, true, false, []];
      // `had`: the session before has the message, and the hub took it along.
      setFetch(async (input, init) => {
        if (tunnel) throw new TypeError("Failed to fetch");
        // An error that says nothing about the message, and does not pass: nobody knows whether the hub has it.
        if (away) return apiError(500, "internal");
        calls.push(`${input.split("/")[3]} ${(JSON.parse(String(init.body)) as { idempotencyKey: string }).idempotencyKey}`);
        if (input.includes("/old/") && !had) return apiError(409, "invalid_state", { details: { state: "not_current", sessionId: "new" } });
        return json(202, { prompt: { promptId: "p1" }, position: 0 });
      });
    });
    afterEach(() => void vi.useRealTimers());
    const [old, next] = [session({ sessionId: "old" }), session({ sessionId: "new" })];
    const out = (id: string) => boxOf(id).store.get().out;
    const done = async () => {};
    const given = async (sent: Promise<void>): Promise<string> => {
      const end = sent.then(() => "sent", () => "refused");
      await vi.runAllTimersAsync();
      return end;
    };

    it("is asked for at the session before first, so nothing is said twice", async () => {
      for (had of [true, false]) {
        signedOut(); // with nothing of the one before
        away = true;
        await given(send(old, "Go on"));
        const { key } = out("old")[0]!;
        carryBox("old", "new");
        expect([out("old"), out("new").map((o) => o.state)]).toEqual([[], ["failed"]]);
        [away, calls] = [false, []];
        await sendAgain(next, out("new")[0]!);
        expect(calls).toEqual([`old ${key}`, ...(had ? [] : [`new ${key}`])]);
        // What the hub had, it shows itself.
        expect(out("new").map((o) => [o.state, o.promptId])).toEqual(had ? [] : [["sent", "p1"]]);
      }
    });

    it("also when he sent it with the start of a server", async () => {
      for (const again of [send, (s: typeof next) => startThenSend(s, { unlock: done, start: done })]) {
        away = true;
        setDraft("old", "Go on");
        // The page went while the server was asked to start, and is back.
        let end = (_: Error): void => undefined;
        const start = () => new Promise<void>((_, reject) => (end = reject));
        const sent = startThenSend(old, { unlock: done, start });
        await vi.advanceTimersByTimeAsync(0);
        window.dispatchEvent(new Event("pagehide"));
        end(new Error("Failed to fetch"));
        expect(await given(sent)).toBe("refused");
        const { key } = boxOf("old").tried!;
        carryBox("old", "new");
        [away, calls] = [false, []];
        await given(again(next, "Go on"));
        expect([calls, boxOf("new").store.get()]).toMatchObject([[`old ${key}`], { text: "", out: [] }]);
      }
    });

    it("comes along when the page was with the other agent before it knew", async () => {
      const sent = send(old, "Go on");
      carryBox("old", "new");
      expect(out("new")).toEqual([]);
      await given(sent);
      expect([out("old"), out("new").map((o) => [o.text, o.state, o.first])]).toEqual([[], [["Go on", "failed", "old"]]]);
    });

    it("goes to the agent that goes on, under its key, when it was still on its way at the change", async () => {
      [had, away, tunnel] = [false, false, true];
      const sent = send(old, "Go on");
      await vi.advanceTimersByTimeAsync(3000);
      const { key } = out("old")[0]!;
      carryBox("old", "new");
      tunnel = false;
      expect(await given(sent)).toBe("sent");
      expect(calls).toEqual([`old ${key}`, `new ${key}`]);
      expect([out("old"), out("new").map((o) => [o.key, o.state])]).toEqual([[], [[key, "sent"]]]);
    });
  });
});

describe("the earlier part of a conversation", () => {
  const text = (key: string): ViewBlock => ({ kind: "assistant", key, text: key }) as unknown as ViewBlock;
  /** Sessions as controllers: each has two pages, and says which one it goes on from. */
  function sessions(list: Record<string, { agent: string; continues?: string; phase?: SessionView["phase"]; pages?: number }>) {
    const log: string[] = [];
    const made = new Map<string, SessionController>();
    const open = (id: string) => {
      const { agent, continues, phase = "ready", pages = 1 } = list[id]!;
      const store = createStore<SessionView>({ detail: null, blocks: [], activity: null, terminalLines: false, phase: "loading", error: null, older: "more", subscribed: false });
      let left = pages;
      const show = () => store.set({ detail: { ...session({ sessionId: id, agent }), ...(continues ? { continues } : {}) } as SessionDetail, blocks: [text(`${id}-${left}`), ...store.get().blocks], phase, older: left > 1 ? "more" : "start", error: phase === "failed" ? "No answer." : null });
      const c = { sessionId: id, store, start: async () => show(), loadOlder: async () => (left--, show()), clearError: () => undefined } as unknown as SessionController;
      log.push(`open ${id}`);
      return made.get(id) ?? (made.set(id, c), c);
    };
    return { log, deps: { open, close: (c: SessionController, broken?: boolean) => void log.push(`close ${c.sessionId}${broken ? " broken" : ""}`), held: () => null } };
  }
  const shown = (e: Earlier) => [e.store.get().parts.map((p) => [p.id, p.blocks.length, p.goesOn]), e.store.get().older];

  it("comes as the owner scrolls up, one session after the other, with a line between two agents", async () => {
    const { deps, log } = sessions({ b: { agent: "goose", continues: "a", pages: 2 }, a: { agent: "claude" } });
    const e = new Earlier("b", deps);
    e.start();
    expect([shown(e), log]).toEqual([[[], "more"], []]);
    await e.load();
    expect(shown(e)).toEqual([[["b", 1, false]], "more"]);
    await e.load();
    // Its first message is here: another agent had the conversation before.
    expect(shown(e)).toEqual([[["b", 2, true]], "more"]);
    await e.load();
    expect(shown(e)).toEqual([[["a", 1, false], ["b", 2, true]], "start"]);
    await e.load();
    const [, part] = e.store.get().parts;
    expect(passagesIn(part!)[0]!.items).toEqual([{ kind: "goes_on", key: "b:goes-on", agent: "goose" }]);
    e.close();
    expect(log).toEqual(["open b", "open a", "close a", "close b"]);
  });

  it("does not say a message that only waited there for its project: the next agent got it", () => {
    const said = (key: string, waited?: "left") => ({ kind: "user", key, ts: 1, source: "viewer", truncated: false, promptId: key, blocks: [{ type: "text", text: key }], ...(waited && { waited }) }) as unknown as ViewBlock;
    const passages = passagesIn({ id: "a", session: null, blocks: [said("one"), text("yes"), said("two", "left")], goesOn: false });
    expect(passages.flatMap((p) => p.items.map((i) => i.key))).toEqual(["one", "yes"]);
  });

  it("is nothing for a conversation with one agent", () => {
    const { deps } = sessions({});
    expect(shown(new Earlier(null, deps))).toEqual([[], "start"]);
  });

  it("ends where a part is gone, and says why one did not come, to try again", async () => {
    const gone = new Earlier("a", sessions({ a: { agent: "claude", phase: "not_found" } }).deps);
    await gone.load();
    expect([shown(gone), gone.store.get().error]).toEqual([[[], "start"], null]);
    const failed = new Earlier("a", sessions({ a: { agent: "claude", phase: "failed" } }).deps);
    await failed.load();
    expect([shown(failed), failed.store.get().error]).toEqual([[[], "more"], "No answer."]);
    failed.clearError();
    expect(failed.store.get().error).toBeNull();
  });

  it("leaves out the machine's own word for it: the line above says it", async () => {
    await flush();
    const told = { kind: "notice", key: "n", title: "Conversation handed over as text" } as unknown as ViewBlock;
    const goOn = (words: string) => ({ kind: "user", key: "g", source: "continuation", blocks: [{ type: "text", text: words }] }) as unknown as ViewBlock;
    const cut = goOn("Continue the reply that was cut."); // of a move, which is told
    expect(withoutHandover([goOn("Lunafold changed the agent of this conversation, and you go on with it now."), told, cut, text("a")])).toEqual([cut, text("a")]);
    const plain = [text("a")];
    expect(withoutHandover(plain)).toBe(plain);
  });
});
