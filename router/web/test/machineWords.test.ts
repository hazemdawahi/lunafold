// @vitest-environment happy-dom
import { createElement } from "react";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { setFetch } from "../src/api/http.ts";
import type { AgentAuthStatus, DeploymentStatus, Device, MachinePower, MachineStatus, ServerAdd } from "../src/contract.ts";
import { addOf } from "../src/state/adds.ts";
import { app } from "../src/state/app.ts";
import { machinesOf, type Machine } from "../src/state/machines.ts";
import { Machines } from "../src/ui/dashboard/Machines.tsx";
import { agentWords } from "../src/ui/machines/agentWords.ts";
import { ADD_COMMAND, addCommand, connectsOf, joinCommand, offersLine } from "../src/ui/machines/connects.ts";
import { barOf, hubFacts, storedOf, storedWords } from "../src/ui/machines/hub.ts";
import { limitsWords, todayFacts } from "../src/ui/machines/limits.ts";
import { MachinePage } from "../src/ui/machines/MachinePage.tsx";
import { MachinesScreen } from "../src/ui/machines/MachinesScreen.tsx";
import { addNow, countedByMachine, nowOf, workByMachine } from "../src/ui/machines/now.ts";
import { apiError } from "./helpers/fakeRouter.ts";
import { device, LAPTOP, power, SERVER, serverDevice, session, status } from "./helpers/hub.ts";
import { render } from "./helpers/render.ts";

// The words of Machines (src/ui/machines): what a machine does now, what its agents say, what a day may cost, what the
// hub holds. A state is said only when it is not the normal one.

const NOW = new Date(2026, 11, 21, 19, 0).getTime();
const HOUR = 3_600_000;
const at1820 = new Date(2026, 11, 21, 18, 20).getTime();

const server = (m: Parameters<typeof power>[0], patch: Parameters<typeof serverDevice>[0] = {}): Machine => machinesOf(status({ machine: power(m), devices: [device(), serverDevice(patch)] })).find((x) => x.kind === "server")!;
const computer = (patch: Parameters<typeof device>[0]): Machine => machinesOf(status({ devices: [device(patch), serverDevice()] })).find((m) => m.kind === "computer")!;
const says = (m: Machine, work: Parameters<typeof nowOf>[1] = []) => nowOf(m, work, NOW, "en-GB");

describe("what a machine does now", () => {
  it("is ready, or not there since a time", () => {
    expect(says(computer({ presence: "online" }))).toMatchObject({ text: "Ready", away: false, making: false });
    expect(says(computer({ presence: "sleeping", lastSeenAt: at1820 }))).toMatchObject({ text: "Asleep since 18:20", away: true, asleep: true });
    expect(says(computer({ presence: "offline", lastSeenAt: NOW - 48 * HOUR }))).toMatchObject({ text: "Offline since 19 Dec", away: true, asleep: false });
    // Never "since never".
    expect(says(computer({ presence: "offline", lastSeenAt: null })).text).toBe("Not seen yet");
  });

  it("has a word for each state of a server that is not the normal one", () => {
    expect(says(server({ state: "stopped" }))).toMatchObject({ text: "Off", away: true });
    expect(says(server({ state: "starting" }))).toMatchObject({ text: "Starting", making: true });
    expect(says(server({ state: "stopping" })).text).toBe("Stopping");
    // The hub tries a start that failed again by itself, and calls the server "starting" for as long as it does.
    expect(says(server({ state: "starting", retry: { attempt: 2, nextAt: NOW + HOUR } }))).toMatchObject({ text: "Did not start. Tries again in 1 h", failed: true, making: false });
    expect(says(server({ state: "failed", retry: null }))).toMatchObject({ text: "Did not start", failed: true });
    // Why it is not, and what to do about it, is on its page.
    for (const provider of ["own", "fly"] as const) expect(says(server({ state: "not_configured", provider }))).toMatchObject({ text: "Not set up", away: true });
  });

  it("names the one session that works there, counts several, and says how many need the owner", () => {
    const m = server({ state: "ready" });
    const running = session({ sessionId: "a", title: "Fix the checkout", state: "running" });
    const asks = session({ sessionId: "b", title: "Speed up the search", state: "awaiting_permission", pendingInputs: 1 });
    expect(says(m, [running])).toMatchObject({ text: "Fix the checkout", needs: null, making: true });
    expect(says(m, [asks])).toMatchObject({ text: "Speed up the search", needs: "needs you", making: false });
    expect(says(m, [running, asks])).toMatchObject({ text: "2 sessions,", needs: "1 needs you", making: true });
    expect(says(m, [running, asks, { ...asks, sessionId: "c" }])).toMatchObject({ text: "3 sessions,", needs: "2 need you" });
    expect(says(m, [running, { ...running, sessionId: "d" }])).toMatchObject({ text: "2 sessions", needs: null });
    // One that stopped there waits for the owner as well, as its row says on the machine's page: nothing is made for it.
    const failed = session({ sessionId: "e", title: "Upgrade the dependencies", state: "error", errorReason: "agent_crashed" });
    const limited = session({ sessionId: "f", state: "paused", pausedReason: "budget_exceeded" });
    expect(says(m, [failed])).toMatchObject({ text: "Upgrade the dependencies", needs: "needs you", making: false });
    expect(says(m, [running, asks, failed, limited])).toMatchObject({ text: "4 sessions,", needs: "3 need you", making: true });
  });

  it("knows what works where, and leaves out what is done or archived", () => {
    const list = [
      session({ sessionId: "a", state: "running" }),
      session({ sessionId: "b", state: "awaiting_permission", where: "laptop", runnerDeviceId: LAPTOP }),
      session({ sessionId: "c", state: "idle" }),
      session({ sessionId: "d", state: "running", archived: true }),
      session({ sessionId: "e", state: "error", errorReason: "agent_crashed" }),
      session({ sessionId: "f", state: "paused", pausedReason: "budget_exceeded" }),
      session({ sessionId: "g", state: "paused", pausedReason: "laptop_away", where: "laptop", runnerDeviceId: LAPTOP }),
      session({ sessionId: "h", state: "error", errorReason: "internal", archived: true }),
    ];
    const ids = (by: ReturnType<typeof workByMachine>) => [...by].map(([id, s]) => [id, s.map((x) => x.sessionId)]);
    // What a stop would cut: only what works.
    expect(ids(workByMachine(list, machinesOf(status())))).toEqual([
      [SERVER, ["a"]],
      [LAPTOP, ["b"]],
    ]);
    // What the line counts: that, and what stopped there and waits for the owner. One that waits for its machine does not.
    expect(ids(countedByMachine(list, machinesOf(status())))).toEqual([
      [SERVER, ["a", "e", "f"]],
      [LAPTOP, ["b"]],
    ]);
  });
});

// D-1066. The page with sessions of our own keeps its words: the tests above are about it.
describe("without sessions of our own, one state has one word", () => {
  const SEEN = Date.now() - 3 * HOUR;
  const NEVER: Partial<Device> = { presence: "offline", lastSeenAt: null };
  const NONE = { start: false, stop: false, restart: false };
  const own = (state: MachinePower["state"]): Partial<MachineStatus> => ({ provider: "own", state: "ready", startedAt: null, power: { state, since: SEEN, can: NONE, by: [], provider: "aws", key: "none" } });
  let root: HTMLElement;
  beforeEach(() => {
    setFetch(async () => apiError(404, "not_found"));
    root = document.body.appendChild(document.createElement("div"));
  });
  afterEach(() => {
    render(null, root);
    root.remove();
    app.set({ ourSessions: true, status: null, sessionsLoaded: false });
  });

  /** What the first screen, the list and the machine's own page say of it; null: no word. */
  function places(d: Device, machine: Partial<MachineStatus> = { provider: "own", state: "ready", startedAt: null }, adds: ServerAdd[] = []): Array<string | null> {
    const s = status({ devices: [d], machine: power(machine), adds });
    app.set({ ourSessions: false, status: s, sessionsLoaded: true });
    const all = machinesOf(s);
    const says = (node: React.ReactNode, selector: string) => {
      render(node, root);
      return root.querySelector(selector)?.textContent?.replace(/\u00a0/g, " ") ?? null;
    };
    const row = `[data-slot="machine-row"][data-machine="${d.deviceId}"]`;
    return [
      says(createElement(Machines, { machines: all, projects: [], loading: false }), `${row} [data-slot="machine-word"]`),
      says(createElement(MachinesScreen), `${row} [data-slot="row-line"]`),
      says(createElement(MachinePage, { id: d.deviceId }), '[data-slot="machine-now"]'),
    ];
  }
  const box = (patch: Partial<Device> = {}) => serverDevice({ presence: "online", lastSeenAt: SEEN, ...patch });
  const mac = (patch: Partial<Device> = {}) => device({ presence: "online", lastSeenAt: SEEN, ...patch });
  const since = (word: string) => expect.stringMatching(new RegExp(`^${word} since \\S.*$`));

  it("a machine that is connected is on, and its server's page says since when in the same line", () => {
    expect(places(mac())).toEqual(["On", "On", "On"]);
    expect(places(box())).toEqual(["On", "On", "On"]);
    expect(places(box(), own("on"))).toEqual(["On", "On", "On"]);
    expect(places(box(), { ...own("on"), startedAt: SEEN })).toEqual(["On", "On", since("On")]);
    expect(root.querySelector('[data-slot="machine-card"]')!.textContent!.match(/\bOn\b/g)).toHaveLength(1);
  });

  it("a computer that sleeps is asleep", () => {
    expect(places(mac({ presence: "sleeping" }))).toEqual(["Asleep", since("Asleep"), since("Asleep")]);
  });

  it("one without a connection is offline, also a server whose power is on: it may run, and cost", () => {
    const offline = ["Offline", since("Offline"), since("Offline")];
    expect(places(mac({ presence: "offline" }))).toEqual(offline);
    const gone = box({ presence: "offline" });
    for (const m of [{ provider: "own", state: "offline" }, { state: "ready", startedAt: SEEN }, own("on"), { ...own("on"), startedAt: SEEN }] as Partial<MachineStatus>[]) {
      expect(places(gone, m), JSON.stringify(m)).toEqual(offline);
      expect(root.textContent).not.toMatch(/\bOn since\b/);
    }
  });

  it("only its power says that a server is off", () => {
    const gone = box({ presence: "offline" });
    expect(places(gone, { state: "stopped" })).toEqual(["Off", "Off", "Off"]);
    // Its card says since when.
    expect(places(gone, own("off"))).toEqual(["Off", "Off · 3 h ago", "Off · 3 h ago"]);
  });

  it("one that never connected", () => {
    expect(places(serverDevice(NEVER), { provider: "own", state: "offline" })).toEqual(["Not connected", "Not connected", "Not connected"]);
    expect(places(serverDevice(NEVER), { state: "ready" })).toEqual(["Not connected", "Not connected", "Not connected"]);
    // On the first screen the projects say that the first computer is on its way.
    expect(places(device(NEVER))).toEqual([null, "Not seen yet", "Not seen yet"]);
  });

  it("a server that was let in gets ready until it is there, or has stopped on its way", () => {
    const said = (state: ServerAdd["state"], d: Partial<Device> = NEVER) =>
      places(serverDevice(d), { provider: "own", state: "offline" }, [{ addId: "add_1", via: "ssh", state, name: "fsn1", deviceId: SERVER } as ServerAdd]);
    expect(said("waiting")).toEqual(["Getting ready", "Getting ready", "Getting ready"]);
    expect(said("stopped")).toEqual(["Stopped before it was ready", "Stopped before it was ready", "Stopped before it was ready"]);
    // Once it was there its connection says it, whatever the hub still lists.
    expect(said("waiting", { presence: "online", lastSeenAt: SEEN })).toEqual(["On", "On", "On"]);
    expect(said("waiting", { presence: "offline", lastSeenAt: SEEN })).toEqual(["Offline", since("Offline"), since("Offline")]);
  });

  it("one that starts or stops, did not, or has trouble with its files has its words as before", () => {
    const gone = box({ presence: "offline" });
    expect(places(gone, { state: "starting" })).toEqual(["Starting", "Starting", "Starting"]);
    expect(places(gone, { state: "stopping" })).toEqual(["Stopping", "Stopping", "Stopping"]);
    expect(places(gone, { state: "failed", retry: null })).toEqual(["Did not start", "Did not start", "Did not start"]);
    expect(places(box(), own("not_stopped"))).toEqual(["Not stopped", "Not stopped, still on", "Not stopped, still on"]);
    expect(places(mac({ fileSync: { reportedAt: SEEN, state: "paused", up: 0, down: 0 } }))).toEqual(["Sync paused", "On", "On"]);
    expect(places(mac({ restore: { state: "everything" } }))).toEqual(["On", "Everything is here", "Everything is here"]);
  });

  it("a fact without room beside the name goes under it: the name is cut last", () => {
    const s = status({ devices: [box({ hardware: { cpus: 8, memoryBytes: 32 * 1024 ** 3 } })] });
    render(createElement(Machines, { machines: machinesOf(s), projects: [], loading: false }), root);
    const fact = root.querySelector('[data-slot="machine-fact"]')!;
    expect(fact.textContent).toBe("32 GB RAM");
    expect(fact.parentElement!.classList.contains("flex-wrap")).toBe(true);
    expect(fact.classList.contains("shrink-0")).toBe(false);
  });

  it("a machine that is not there steps back", () => {
    app.set({ ourSessions: false });
    expect(says(server({ state: "ready" }, { presence: "offline", lastSeenAt: at1820 }))).toMatchObject({ text: "Offline since 18:20", away: true, asleep: false });
    expect(says(server({ state: "ready" }, { presence: "online", lastSeenAt: at1820 }))).toMatchObject({ text: "On", away: false });
    expect(says(computer({ presence: "sleeping", lastSeenAt: at1820 }))).toMatchObject({ text: "Asleep since 18:20", away: true, asleep: true });
  });
});

describe("the agents of a machine", () => {
  const agent = (patch: Partial<AgentAuthStatus>): AgentAuthStatus => ({ agent: "claude", kind: "subscription", method: null, ok: true, cliVersion: null, adapterVersion: null, credentialSetAt: null, loginExpiresAt: null, warnings: [], checkedAt: NOW, ...patch });

  it("says how each is signed in, and which cannot work there", () => {
    expect(agentWords(agent({}), NOW)).toEqual({ name: "Claude", line: "Signed in with your Claude plan", out: false });
    expect(agentWords(agent({ kind: "api_key" }), NOW).line).toBe("Uses an API key");
    expect(agentWords(agent({ kind: "none", ok: false }), NOW)).toMatchObject({ line: "Not signed in", out: true });
    expect(agentWords(agent({ ok: false, warnings: ["agent_auth_failed"] }), NOW)).toMatchObject({ line: "Its sign-in was refused", out: true });
  });

  it("says when a sign-in ends in the last month before it", () => {
    const ends = new Date(2027, 0, 5, 12).getTime();
    expect(agentWords(agent({ loginExpiresAt: ends }), NOW, "en-GB").line).toBe("Signed in with your Claude plan. Sign in again before 5 Jan");
    expect(agentWords(agent({ loginExpiresAt: NOW + 90 * 24 * HOUR }), NOW).line).toBe("Signed in with your Claude plan");
  });
});

describe("the daily limit", () => {
  const limits = { apiSpendDailyMaxUsd: 25 };

  it("in one line: what an API key may cost, and None without a limit", () => {
    expect(limitsWords(limits)).toBe("$25 of API spend");
    expect(limitsWords({ apiSpendDailyMaxUsd: 1000 })).toBe("$1,000 of API spend");
    expect(limitsWords({ apiSpendDailyMaxUsd: 0 })).toBe("None");
  });

  it("what a server has spent of it today is among its facts, and nothing of its hours, whoever runs it", () => {
    const today = (apiCostUsd: number, provider: "fly" | "own" = "own") => todayFacts(power({ provider, usageToday: { day: "2026-12-21", runS: 5040, apiCostUsd } }), limits);
    expect(today(1.25)).toEqual([{ label: "Today", value: "$1.25 of $25 API" }]);
    expect(today(1.25, "fly")).toEqual([{ label: "Today", value: "$1.25 of $25 API" }]);
    expect([today(0), today(0, "fly")]).toEqual([[], []]);
    expect(todayFacts(power({ usageToday: { day: "2026-12-21", runS: 5040, apiCostUsd: 3 } }), { apiSpendDailyMaxUsd: 0 })).toEqual([{ label: "Today", value: "$3.00 API" }]);
    // The copy of last time says nothing of it.
    expect(todayFacts(power({ usageToday: undefined }), limits)).toEqual([]);
  });
});

describe("the hub", () => {
  it("holds what its folders hold, or what it says itself, of the owner's limit", () => {
    const hub = status();
    const GB = 1e9;
    expect(storedWords(hub)).toBe("734 MB of 107 GB");
    expect(storedOf({ ...hub, storage: { usedBytes: 53_687_091_200 } })).toEqual({ used: 53_687_091_200, limit: 107_374_182_400, share: 50 });
    // Over the limit the bar is full, and not longer than that.
    expect(storedOf({ ...hub, storage: { usedBytes: 300 * GB } }).share).toBe(100);
    expect(storedWords({ ...hub, storage: { usedBytes: "a lot" } })).toBe("734 MB of 107 GB");
    // The hub's own storage has less room than an owner once allowed; a lower limit of his counts there too.
    expect(storedWords({ ...hub, storage: { kind: "do", usedBytes: 1.24 * GB } })).toBe("1.2 GB of 3.5 GB");
    expect(storedWords({ ...hub, settings: { ...hub.settings, storageBudgetBytes: 3 * GB }, storage: { kind: "do", usedBytes: GB } })).toBe("1 GB of 3 GB");
    expect(storedWords({ ...hub, settings: { ...hub.settings, storageBudgetBytes: 9 * GB }, storage: { kind: "r2", usedBytes: 999_960_000 } })).toBe("1 GB of 9 GB");
  });

  it("shows a bit of its bar as soon as anything is stored, and none before", () => {
    const bar = (usedBytes: number) => barOf(storedOf({ ...status(), storage: { usedBytes } }));
    expect([0, 1, 1024 ** 3, 3 * 1024 ** 3, 50 * 1024 ** 3, 300 * 1024 ** 3].map(bar)).toEqual([0, 2, 2, 3, 50, 100]);
    expect(barOf({ used: 5, limit: 0, share: 0 })).toBe(0);
  });

  it("says its address, which is long, and where it runs, once the hub has said its plan", () => {
    expect(hubFacts(status(), false, "hub.example")).toEqual([
      { label: "Address", value: "hub.example", wide: true },
      { label: "Runs at", value: "Cloudflare, free plan" },
      { label: "Version", value: "0.1.0" },
    ]);
    expect(hubFacts(status(), true, "hub.example")[1]).toEqual({ label: "Runs at", value: null });
  });
});

describe("connecting a machine", () => {
  const hub = (connects: unknown) => ({ ...status(), connects }) as unknown as DeploymentStatus;

  it("is offered only by a hub that says it can: an older one does not", () => {
    expect(connectsOf(null)).toEqual([]);
    expect(connectsOf(status())).toEqual([]);
    expect(connectsOf(hub(true))).toEqual([]);
    expect(connectsOf(hub(["server", "toaster", "computer"]))).toEqual(["computer", "server"]);
    expect(connectsOf(hub(["computer"]))).toEqual(["computer"]);
  });

  it("has the line for a server without SSH only beside the server itself", () => {
    expect([null, status(), hub(["server"]), hub(["line"]), hub(["server", "line"])].map(offersLine)).toEqual([false, false, false, false, true]);
    // It is no machine of its own.
    expect(connectsOf(hub(["server", "line"]))).toEqual(["server"]);
  });

  it("puts only an address into the command that the owner pastes", () => {
    expect(ADD_COMMAND).toBe("npx lunafold add user@server");
    expect(addCommand("ubuntu@203.0.113.7")).toBe("npx lunafold add ubuntu@203.0.113.7");
    // zsh would look for a file by that pattern.
    expect(addCommand("root@[2001:db8::7]")).toBe("npx lunafold add 'root@[2001:db8::7]'");
    for (const bad of ["a;reboot", "$(reboot)", "-oProxyCommand=reboot", "a b", "a\nreboot", "a'b", ""]) expect(addCommand(bad), bad).toBe(ADD_COMMAND);
  });

  it("says of a new server that it gets ready, asks or stopped, and of nothing else", () => {
    const add = (state: ServerAdd["state"], deviceId = SERVER) => ({ addId: "add_1", via: "ssh", state, name: "fsn1", deviceId }) as ServerAdd;
    expect(addNow(add("waiting"))).toMatchObject({ text: "Getting ready", making: true });
    expect(addNow(add("asks")).text).toBe("Waits for your answer");
    expect(addNow(add("stopped"))).toMatchObject({ text: "Stopped before it was ready", away: true });
    expect(addNow(add("resting" as never)).text).toBe("Getting ready");
    // Let in and not heard yet: the add is its line. One that was there before is only offline.
    const fresh = server({ state: "offline", provider: "own" }, { lastSeenAt: null, presence: "offline" });
    expect(addOf(fresh, [add("waiting")])).toBeDefined();
    expect(addOf(fresh, [add("asks")])).toBeUndefined();
    expect(addOf(fresh, [])).toBeUndefined();
    // Another server's add is not its line.
    expect(addOf(fresh, [add("stopped", "dev_other")])).toBeUndefined();
    expect(addOf(server({ state: "offline", provider: "own" }, { lastSeenAt: at1820 }), [add("waiting")])).toBeUndefined();
  });

  it("the line for a new computer names the workspace", () => {
    expect(joinCommand("my-workspace", "lunafold-k3x9a2.you.workers.dev")).toBe("npx lunafold join my-workspace");
  });
});
