// @vitest-environment happy-dom
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Device, SessionSummary } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { app, signedOut } from "../src/state/app.ts";
import { machinesOf } from "../src/state/machines.ts";
import { canTake, moveTo, offersFor } from "../src/state/moves.ts";
import { projectsOf } from "../src/state/projects.ts";
import { canStartOn, DEFAULT_MODEL, forgetNext, nextPicksOf, pickNext, placeName, projectHere, startPlace, startsFirst, startsWith, type StartPicks } from "../src/state/start.ts";
import { parseHash } from "../src/ui/router.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { byId, device, LAPTOP, NS, power, SERVER, serverDevice, session, status } from "./helpers/hub.ts";

// What New session opens with (src/state/start.ts): the place, and in it the agent, the machine and the model used last
// or picked. And moving an open session to the machine the owner picks (src/state/moves.ts), which goes by the same
// rule.

const spaces = { spaces: [{ ...status().spaces[0]!, spaceId: NS, name: "dev" }] };
const at = (sessionId: string, cwd: string, lastActivityAt: number, patch: Partial<SessionSummary> = {}) => session({ sessionId, cwd, lastActivityAt, spaceId: NS, ...patch } as never);
const onLaptop = { where: "laptop", runnerDeviceId: LAPTOP, lastHolderDeviceId: LAPTOP } as const;
const onServer = { where: "cloud", runnerDeviceId: SERVER, lastHolderDeviceId: SERVER } as const;

/** What a newer hub says of an agent on a machine. */
const signedIn = (agent: string, ...models: string[]) => ({ agent, ok: true, ...(models.length > 0 ? { models: models.map((name) => ({ id: name.toLowerCase(), name })) } : {}) });
const machines = (laptop: Partial<Device> = {}, server: Partial<Device> = {}, on: Parameters<typeof power>[0] = {}) =>
  machinesOf(status({ mode: "laptop", devices: [device({ presence: "online", ...laptop }), serverDevice({ presence: "online", ...server })], machine: power(on) }));

afterEach(() => {
  signedOut();
  app.set({ auth: "unknown", toasts: [] });
});

describe("the machine of the next session", () => {
  const sessions = byId(at("a", "shop", 9, onServer), at("b", "lunafold", 20, onLaptop));
  const projects = projectsOf(spaces, sessions);
  const start = (all = machines(), picked?: StartPicks, cwd = "shop") => {
    const s = startsWith({ spaceId: NS, cwd }, { sessions, projects, machines: all, seen: {}, picked });
    return [s.machine?.name ?? null, s.away?.name ?? null];
  };

  it("starts on the machine used last in its project, or on the one he picks", () => {
    expect(start()).toEqual(["build-box", null]);
    expect(start(machines(), undefined, "lunafold")).toEqual(["Studio MacBook", null]);
    expect(start(machines(), { deviceId: LAPTOP })).toEqual(["Studio MacBook", null]);
    // A machine that is gone is no pick any more.
    expect(start(machines(), { deviceId: "dev_gone" })).toEqual(["build-box", null]);
  });

  it("has no machine while that one is away, and never goes to another one by itself", () => {
    expect(start(machines({ presence: "sleeping" }), undefined, "lunafold")).toEqual([null, "Studio MacBook"]);
    expect(start(machines({ presence: "offline" }), { deviceId: LAPTOP })).toEqual([null, "Studio MacBook"]);
    expect(start(machines({}, {}, { state: "failed" }))).toEqual([null, "build-box"]);
    // A server that is off starts for it.
    expect(start(machines({}, {}, { state: "stopped" }))).toEqual(["build-box", null]);
    expect(start([])).toEqual([null, null]);
  });

  it("is the one that is away all the same where nothing else is on and the hub starts sessions there: the session waits for it", () => {
    const alone = (presence: "sleeping" | "online", more: Parameters<typeof status>[0] = {}) =>
      machinesOf(status({ mode: "laptop", devices: [device({ presence })], machine: power({ provider: "none", state: "not_configured", deviceId: null }), ...more }));
    expect(start(alone("sleeping"))).toEqual(["Studio MacBook", null]);
    expect(start(alone("online"))).toEqual(["Studio MacBook", null]);
    // The server is not there either.
    expect(start(machines({ presence: "sleeping" }, {}, { state: "failed" }), undefined, "lunafold")).toEqual(["Studio MacBook", null]);
    // It is the server's that waits here, and a request that names none would go home.
    expect(start(machines({ presence: "sleeping" }, {}, { state: "failed" }))).toEqual([null, "build-box"]);
    // One that needs its owner first is none that a session could wait for.
    expect(start(alone("sleeping", { devices: [device({ presence: "sleeping", agents: [signedIn("codex")] as never })] }))).toEqual([null, "Studio MacBook"]);
  });

  it("needs its agent to be signed in on the machine", () => {
    const all = machines({ agents: [signedIn("claude")] as never }, { agents: [signedIn("codex")] as never });
    expect(all.map((m) => [m.name, canStartOn(m, "claude")])).toEqual([
      ["Studio MacBook", { can: true, why: null }],
      ["build-box", { can: false, why: "Claude is not signed in there." }],
    ]);
    expect(start(all)).toEqual([null, "build-box"]);
    expect(start(all, { agent: "codex" })).toEqual(["build-box", null]);
  });

  it("can be a server that is off and has never had the agent: it starts, installs it, and the session begins", () => {
    const goose = (state: string) => ({ agent: "goose", ok: state === "ready", state, warnings: [] });
    const server = (state: string, ...agents: object[]) => machines({ agents: [goose("ready")] as never }, { agents: agents as never, ...(state === "ready" ? {} : { presence: "offline" as const }) }, { state: state as never })[1]!;
    const on = (...args: Parameters<typeof server>) => canStartOn(server(...args), "goose");
    expect(on("stopped", signedIn("claude"), goose("installing"))).toEqual({ can: true, why: null });
    // Also while it is on its way: nothing is being installed there yet.
    expect(on("starting", signedIn("claude"), goose("installing"))).toEqual({ can: true, why: null });
    // Its row says that it lacks the agent.
    const first = (...args: Parameters<typeof server>) => startsFirst("goose", server(...args));
    expect([first("stopped", signedIn("claude"), goose("installing")), first("stopped", goose("ready")), first("ready", goose("ready")), first("stopped", goose("sign_in"))]).toEqual(["It starts first and installs Goose.", "It starts first.", null, null]);
    expect(on("ready", signedIn("claude"), goose("installing"))).toEqual({ can: false, why: "Goose is being installed there." });
    // What only the owner can do stays in the way, on or off.
    expect(on("stopped", signedIn("claude"), goose("sign_in"))).toEqual({ can: false, why: "Goose is not signed in there." });
  });

  it("does not start or move to a server that has never connected: the hub has no name for it yet", () => {
    const [, never] = machinesOf(status({ mode: "laptop", devices: [device()], machine: power({ state: "ready", deviceId: null }) }));
    expect([never!.id, never!.state, canTake(never!)]).toEqual(["server", "online", false]);
  });
});

describe("the model of the next session", () => {
  const all = machines({ agents: [signedIn("claude", "Opus", "Sonnet")] as never }, { agents: [signedIn("claude", "Opus"), signedIn("codex", "Large")] as never });
  const sessions = byId(at("a", "shop", 9, onLaptop), at("x", "shop", 5, { ...onLaptop, agent: "codex" }));
  const projects = projectsOf(spaces, sessions);
  const model = (picked: StartPicks | undefined, seen: Record<string, string>, list = all) => {
    const s = startsWith({ spaceId: NS, cwd: "shop" }, { sessions, projects, machines: list, seen, picked });
    return [s.model, s.modelId ?? null];
  };

  it("is the one used last, and what the page says is what the request asks for", () => {
    expect(model(undefined, { a: "Sonnet" })).toEqual(["Sonnet", "sonnet"]);
    // The agent has it no more, or not on this machine: it takes its own, and the page says so.
    expect(model(undefined, { a: "Opus 1" })).toEqual([null, null]);
    expect(model({ deviceId: SERVER }, { a: "Sonnet" })).toEqual([null, null]);
    expect(model(undefined, {})).toEqual([null, null]);
  });

  it("is the one he picks, or the agent's own when he picks that", () => {
    expect(model({ modelId: "opus" }, { a: "Sonnet" })).toEqual(["Opus", "opus"]);
    expect(model({ modelId: DEFAULT_MODEL }, { a: "Sonnet" })).toEqual([null, null]);
    expect(model({ agent: "codex", modelId: "large", deviceId: SERVER }, {})).toEqual(["Large", "large"]);
  });

  it("is asked for when this browser never saw the model of the last session, and not when that is known or he has picked one", () => {
    const list = byId(at("new", "shop", 12, onLaptop), at("a", "shop", 9, onLaptop), at("x", "shop", 14, { ...onLaptop, agent: "codex" }));
    const asks = (seen: Record<string, string>, picked: StartPicks | undefined = { agent: "claude" }) =>
      startsWith({ spaceId: NS, cwd: "shop" }, { sessions: list, projects: projectsOf(spaces, list), machines: all, seen, picked }).asks;
    // An older one is known: its model would be a guess.
    expect([asks({}), asks({ a: "Opus" }), asks({ new: "Sonnet" })]).toEqual(["new", "new", undefined]);
    expect(asks({}, { agent: "claude", modelId: "opus" })).toBeUndefined();
    expect(asks({}, { agent: "codex" })).toBe("x");
  });

  it("is only a word on a hub that takes none: the last one, and nothing in the request", () => {
    expect(model(undefined, { a: "Sonnet" }, machines())).toEqual(["Sonnet", null]);
    expect(model({ modelId: "opus" }, { a: "Sonnet" }, machines())).toEqual(["Sonnet", null]);
  });
});

describe("a project without a session", () => {
  const sessions = byId(at("a", "shop", 9, { ...onServer, agent: "codex" }));
  const projects = projectsOf(spaces, sessions);
  const start = (cwd: string, picked?: StartPicks, usual?: StartPicks) => {
    const s = startsWith({ spaceId: NS, cwd }, { sessions, projects, machines: machines(), seen: {}, picked, usual });
    return [s.agent, s.machine?.name ?? null];
  };

  it("starts as the last session anywhere, or with what the owner set for all of them", () => {
    expect(start("notes")).toEqual(["codex", "build-box"]);
    expect(start("notes", undefined, { agent: "claude", deviceId: LAPTOP })).toEqual(["claude", "Studio MacBook"]);
    // What he picks for this one wins; a project that has had a session goes on as its last one.
    expect(start("notes", { agent: "codex" }, { agent: "claude", deviceId: LAPTOP })).toEqual(["codex", "Studio MacBook"]);
    expect(start("shop", undefined, { agent: "claude", deviceId: LAPTOP })).toEqual(["codex", "build-box"]);
  });
});

describe("the picks", () => {
  const projects = projectsOf(spaces, byId(at("a", "shop", 9), at("b", "lunafold", 5)));
  const shop = { spaceId: NS, cwd: "shop" };

  it("are kept for each project until its session starts, and a folder in it has the same", () => {
    pickNext(shop, projects, { agent: "codex", modelId: "large" });
    pickNext(shop, projects, { deviceId: SERVER, modelId: null });
    expect(nextPicksOf({ spaceId: NS, cwd: "shop/web" }, projects)).toEqual({ agent: "codex", deviceId: SERVER });
    expect(nextPicksOf({ spaceId: NS, cwd: "lunafold" }, projects)).toEqual({});
    forgetNext(shop, projects);
    expect(nextPicksOf(shop, projects)).toEqual({});
  });

  it("for no project in particular are a setting: they stay in this browser until it is signed out", async () => {
    pickNext(null, projects, { agent: "codex", deviceId: SERVER });
    pickNext(shop, projects, { agent: "claude" });
    forgetNext(null, projects);
    expect(nextPicksOf(null, projects)).toEqual({ agent: "codex", deviceId: SERVER });
    expect(JSON.parse(localStorage.getItem("lunafold.startWith")!)).toEqual({ agent: "codex", deviceId: SERVER });
    // The page of the next visit has them again; what is not as expected in there is left out.
    localStorage.setItem("lunafold.startWith", JSON.stringify({ agent: "codex", deviceId: 7, else: "x" }));
    vi.resetModules();
    const again = await import("../src/state/start.ts");
    expect(again.nextPicksOf(null, projects)).toEqual({ agent: "codex" });
    signedOut();
    expect(nextPicksOf(null, projects)).toEqual({});
    expect(localStorage.getItem("lunafold.startWith")).toBeNull();
  });
});

describe("the place of a new session", () => {
  const sessions = byId(at("a", "shop", 9), at("b", "lunafold", 20));
  const projects = projectsOf(spaces, sessions);
  const from = (hash: string, asked: Parameters<typeof startPlace>[0] = null, list = projects) => startPlace(asked, parseHash(hash), list, sessions)?.cwd ?? null;

  it("is where it was asked for, else the project the owner looks at, else the one he used last", () => {
    expect(from("#/", { spaceId: NS, cwd: "notes" })).toBe("notes");
    expect(from(`#/p/${NS}?root=shop`)).toBe("shop");
    expect(from(`#/files/${NS}?path=shop/web`)).toBe("shop");
    expect(from(`#/file/${NS}?path=shop/README.md`)).toBe("shop");
    expect(from("#/s/a")).toBe("shop");
    expect(from("#/")).toBe("lunafold");
    expect(from("#/s/gone")).toBe("lunafold");
    expect(from("#/machines")).toBe("lunafold");
    expect(startPlace(null, parseHash("#/"), [], {})).toBeNull();
  });

  it("is never a project whose folder is gone, whoever looked at it last", () => {
    const hub = (root: string, state: string, lastActivityAt: number) => ({ projectId: `prj_${root}`, spaceId: NS, root, kind: "repository", name: root, mainProjectId: null, parentProjectId: null, state, lastActivityAt });
    const list = projectsOf(spaces, sessions, { [NS]: [hub("lunafold", "missing", 20), hub("shop", "present", 9)] as never });
    expect(from("#/", null, list)).toBe("shop");
    expect(from("#/p/prj_lunafold", null, list)).toBe("shop");
  });

  it("is only a project's own page's project, not Home's", () => {
    expect(projectHere(parseHash("#/"), projects, sessions)).toBeNull();
    expect(projectHere(parseHash("#/s/a"), projects, sessions)?.root).toBe("shop");
  });

  it("has the project's name, with the way to a folder inside it", () => {
    expect(["shop", "shop/web/src", "", "elsewhere/deep"].map((cwd) => placeName({ spaceId: NS, cwd }, projects))).toEqual(["shop", "shop/web/src", "All of dev", "elsewhere/deep"]);
    expect(placeName({ spaceId: "spc_other", cwd: "" }, projects)).toBe("Your folder");
  });
});

describe("moving an open session", () => {
  const all = machines({}, {}, { state: "stopped" });
  const offers = (s: SessionSummary, list = all) => offersFor(s, list).map((o) => [o.to.name, o.current ? "here" : o.when.join(" ") || o.why]);

  it("goes to every machine that is there, and says why not for the others", () => {
    expect(offers(session(onLaptop))).toEqual([["Studio MacBook", "here"], ["build-box", "now"]]);
    expect(offers(session({ ...onServer, state: "running" }))).toEqual([["Studio MacBook", "after_reply now"], ["build-box", "here"]]);
    expect(offers(session(onServer), machines({ presence: "sleeping" }))).toEqual([["Studio MacBook", "It is asleep."], ["build-box", "here"]]);
  });

  it("names the machine, lets a running reply end first, and says in his words when the machine cannot", async () => {
    app.set({ status: status(), sessions: byId(session({ sessionId: "a", ...onServer })) });
    const sent: unknown[] = [];
    let answer = () => json(200, { session: session({ sessionId: "a", ...onLaptop }) });
    setFetch(async (url, init) => {
      sent.push([url, JSON.parse(String(init.body))]);
      return answer();
    });
    const [laptop, server] = all;
    expect(await moveTo(session({ sessionId: "a", ...onServer }), laptop!, "after_reply")).toBe(true);
    expect(await moveTo(session({ sessionId: "a", ...onServer, state: "running" }), laptop!, "now")).toBe(true);
    expect(sent).toEqual([
      ["/v1/sessions/a/run-on", { deviceId: LAPTOP, when: "turn_end" }],
      ["/v1/sessions/a/run-on", { deviceId: LAPTOP, when: "now" }],
    ]);
    expect(app.get().sessions.a!.runnerDeviceId).toBe(LAPTOP);
    answer = () => apiError(409, "machine_unavailable");
    const before = app.get().sessions.a;
    expect(await moveTo(session({ sessionId: "a", ...onLaptop }), server!, "now")).toBe(false);
    expect(app.get().toasts.at(-1)!.text).toBe("Not moved. build-box cannot take the session now.");
    expect(app.get().sessions.a).toEqual(before);
    // Where the owner can do something about it, the page says what.
    const says = async (code: string, details: Record<string, unknown> = {}) => {
      answer = () => apiError(409, code, { message: "The hub's own words.", details });
      expect(await moveTo(session({ sessionId: "a", ...onLaptop }), server!, "now")).toBe(false);
      return app.get().toasts.at(-1)!.text;
    };
    expect([await says("machine_unavailable", { reason: "agent_auth_missing" }), await says("machine_unavailable", { reason: "budget_exceeded" })]).toEqual([
      "Not moved. Claude is not signed in on build-box.",
      "Not moved. Today's limit on servers is used up.",
    ]);
    // A move goes through the hub.
    expect(await says("insufficient_storage", { limitName: "storageBudgetBytes" })).toBe("Not moved. Your hub is full, and a session moves through it. Your hub's page under Machines shows what helps.");
    expect(await says("platform_quota_exceeded", { quota: "rowsWritten", resetAt: 0 })).toMatch(/^Not moved\. Cloudflare's limit for today is reached\. It goes on (tomorrow )?at /);
    // A folder that moved: the hub knows from where to where.
    expect(await says("folder_moved")).toBe("Not moved. The hub's own words.");
  });

  it("says which machine has what the hub lacks of a session, and why it does not come", async () => {
    app.set({ status: status({ machine: power({ state: "stopped" }) }) });
    const says = async (s: Partial<SessionSummary>, to: (typeof all)[number], code: string, details: Record<string, unknown>) => {
      setFetch(async () => apiError(409, code, { details }));
      expect(await moveTo(session({ sessionId: "a", ...s } as never), to, "now")).toBe(false);
      return app.get().toasts.at(-1)!.text;
    };
    const [laptop, server] = all;
    // His pick of a computer: the hub names the machine that has the rest (files-api.md §3.2).
    expect(await says(onServer, laptop!, "state_unavailable", { deviceId: SERVER })).toBe("Not moved. The newest part of this session is still on build-box, which is off.");
    // Of a server the hub names only that one, and the rest is where the session was last.
    const lacks = { deviceId: SERVER, reason: "state_unavailable" };
    expect(await says(onLaptop, server!, "machine_unavailable", lacks)).toBe("Not moved. The newest part of this session is still on Studio MacBook, which is asleep.");
    expect(await says({ ...onLaptop, lastHolderDeviceId: "dev_gone", registeredByDeviceId: "dev_gone" }, server!, "machine_unavailable", lacks)).toBe("Not moved. The newest part of this session is still on another machine.");
  });

  it("takes a move that still waits back at once, with a tap on the machine it is on", async () => {
    const waits = session({ sessionId: "a", ...onServer, state: "handoff", moveAtTurnEnd: LAPTOP, switchAtTurnEnd: true });
    app.set({ status: status(), sessions: byId(waits) });
    const sent: unknown[] = [];
    setFetch(async (url, init) => {
      sent.push([url, JSON.parse(String(init.body))]);
      return json(202, { session: session({ sessionId: "a", ...onServer, state: "running", updatedAt: waits.updatedAt + 1 }) });
    });
    const back = moveTo(waits, all[1]!, "now");
    expect(app.get().sessions.a).toMatchObject({ state: "running", moveAtTurnEnd: undefined, switchAtTurnEnd: undefined });
    expect(await back).toBe(true);
    // Never `now`: nothing is cut.
    expect(sent).toEqual([["/v1/sessions/a/run-on", { deviceId: SERVER, when: "turn_end" }]]);
  });
});
