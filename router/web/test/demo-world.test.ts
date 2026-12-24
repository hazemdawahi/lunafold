import { afterAll, afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Now } from "../demo/world.ts";
import { PICTURE } from "../e2e/mock/picture.ts";
import type { SessionDetail } from "../src/contract.ts";
import { forget, load, stop } from "./helpers/demo.ts";

// The demo's three things to try, as the hub in the page tells them (demo/world.ts): answer Claude, close the laptop,
// continue on the server. Each test is a page that has just opened.

type Hub = typeof import("../demo/hub.ts");
type World = typeof import("../demo/world.ts");
let hub: Hub;
let world: World;
let now: Now;
/** Every step the page was told, in its order. */
let steps: string[];
let key = 0;

const HONEST = (agent: string) => `This is a simulation, so no agent runs here. With Lunafold, ${agent} would work on this in your project.`;
const { page: PAGE, train: TRAIN, data: DATA } = PICTURE;

beforeEach(async () => {
  forget();
  hub = await load<Hub>("/demo/hub.ts");
  world = await load<World>("/demo/world.ts");
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
  world.start();
  steps = [];
  world.onChange((to) => {
    now = to;
    steps.push(to.step);
  });
}, 60_000);
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});
afterAll(stop);

const pass = (ms: number) => vi.advanceTimersByTimeAsync(ms);
const session = (id: string): SessionDetail => hub.state.sessions.get(id)!;
const device = (name: string) => hub.state.devices.find((d) => d.name === name)!;
const on = (id: string) => hub.state.devices.find((d) => d.deviceId === session(id).lastHolderDeviceId)!.name;
/** What the agents said and their commands printed in a session, and where it went, in its order. */
const said = (id: string): string[] =>
  hub.state.events.get(id)!.flatMap((e) => {
    const d = e.data as { update?: { sessionUpdate: string; title?: string; content?: { text?: string } | Array<{ content?: { text: string } }> }; from?: { deviceId: string }; to?: { deviceId: string } };
    if (e.type === "handoff") return [`to ${hub.state.devices.find((x) => x.deviceId === d.to!.deviceId)!.name}`];
    if (e.type === "permission.requested") return ["asks"];
    const u = d.update;
    if (u?.sessionUpdate === "agent_message_chunk") return [(u.content as { text: string }).text];
    if (u?.sessionUpdate === "tool_call") return [`$ ${u.title}`];
    return u?.sessionUpdate === "tool_call_update" ? (u.content as Array<{ content?: { text: string } }>).flatMap((c) => (c.content ? [c.content.text] : [])) : [];
  });
const since = (id: string, n: number) => said(id).slice(n);

async function post(path: string, body: unknown = {}, method = "POST"): Promise<Response> {
  const got = hub.answer(path, { method, headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
  await pass(200);
  return got;
}
const stopClaude = () => post(`/v1/sessions/${PAGE}/cancel`);
const removeServer = () => post(`/v1/devices/${device("gpu-box").deviceId}`, undefined, "DELETE");
const answerClaude = (optionId = "allow-once") => post(`/v1/sessions/${PAGE}/permissions/${session(PAGE).permissions[0]!.requestId}`, { outcome: { outcome: "selected", optionId } });
const goOnAt = (id: string, name: string, when = "turn_end") => post(`/v1/sessions/${id}/run-on`, { deviceId: device(name).deviceId, when });
const write = (id: string, text: string) => post(`/v1/sessions/${id}/prompt`, { idempotencyKey: `k${++key}`, content: [{ type: "text", text }] });

describe("the three things to try", () => {
  it("Claude commits after the yes, waits when the laptop closes, and goes on at gpu-box after one tap", async () => {
    expect(now).toEqual({ step: "answer", closed: false });
    const n = said(PAGE).length;
    expect((await answerClaude()).status).toBe(200);
    await pass(1000);
    expect(since(PAGE, n)).toEqual(["[main 4e1f9a2] Show the first result\n 1 file changed, 1 insertion(+), 1 deletion(-)", "Committed. Now I'll run all the tests once more.", "$ npm test"]);
    expect(session(PAGE).state).toBe("running");
    expect(now).toEqual({ step: "close", closed: false });
    // It works until the lid closes, however long that takes.
    await pass(10 * 60_000);
    expect(session(PAGE).state).toBe("running");

    world.lid(true);
    expect(now).toEqual({ step: "continue", closed: true });
    expect(device("MacBook Air").presence).toBe("sleeping");
    expect(session(PAGE)).toMatchObject({ state: "paused", pausedReason: "laptop_away", continueOn: device("gpu-box").deviceId, currentTurn: null, lease: null });
    await pass(10 * 60_000);
    expect(session(PAGE).state).toBe("paused");
    expect(on(PAGE)).toBe("MacBook Air");

    const m = said(PAGE).length;
    await goOnAt(PAGE, "gpu-box");
    await pass(1200);
    expect(session(PAGE).state).toBe("running");
    expect(now).toEqual({ step: "done", closed: true });
    await pass(3000);
    expect(since(PAGE, m)).toEqual(["to gpu-box", "I'm on gpu-box now, with the same files and our whole conversation. The demo page is ready."]);
    expect(session(PAGE).state).toBe("idle");

    // The lid opens: the session stays where the visitor put it, and may go home.
    world.lid(false);
    await pass(5000);
    expect(on(PAGE)).toBe("gpu-box");
    expect(session(PAGE).canSwitchToLaptop).toBe(true);
    expect(now).toEqual({ step: "done", closed: false });
  });

  it("goes on on the laptop when the lid opens again, and works until it closes again", async () => {
    await answerClaude();
    await pass(1000);
    const n = said(PAGE).length;
    world.lid(true);
    await pass(3000);
    world.lid(false);
    expect(now).toEqual({ step: "close", closed: false });
    await pass(5000);
    expect(since(PAGE, n)).toEqual(["to MacBook Air", "I'm back on MacBook Air, with the same files and our whole conversation.", "$ npm test"]);
    expect(session(PAGE).state).toBe("running");
    world.lid(true);
    expect(now.step).toBe("continue");
  });

  it("asks again where it goes on when the lid cancelled the question", async () => {
    const n = said(PAGE).length;
    world.lid(true);
    expect(now).toEqual({ step: "continue", closed: true });
    expect(session(PAGE).permissions).toEqual([]);
    world.lid(false);
    expect(now).toEqual({ step: "answer", closed: false });
    await pass(5000);
    expect(since(PAGE, n)).toEqual(["to MacBook Air", "I'm back on MacBook Air, with the same files and our whole conversation. I still need your yes for the commit.", '$ git commit -am "Show the first result"', "asks"]);
    expect(session(PAGE).state).toBe("awaiting_permission");

    const m = said(PAGE).length;
    world.lid(true);
    await goOnAt(PAGE, "gpu-box");
    await pass(5000);
    expect(now.step).toBe("done");
    expect(session(PAGE).state).toBe("awaiting_permission");
    await answerClaude();
    await pass(1000);
    expect(since(PAGE, m)).toEqual(["to gpu-box", "I'm on gpu-box now, with the same files and our whole conversation. I still need your yes for the commit.", '$ git commit -am "Show the first result"', "asks", expect.stringContaining("[main "), "Committed. The demo page is ready."]);
    expect(session(PAGE).state).toBe("idle");
  });

  it("commits nothing after a No, and works on", async () => {
    const n = said(PAGE).length;
    await answerClaude("reject");
    await pass(1000);
    expect(since(PAGE, n)).toEqual(["The user rejected this.", "All right, no commit. Now I'll run all the tests once more.", "$ npm test"]);
    expect(now.step).toBe("close");
    world.lid(true);
    expect(now.step).toBe("continue");
  });

  it("keeps the yes when the lid closes before the command has run", async () => {
    const n = said(PAGE).length;
    await answerClaude();
    world.lid(true);
    await pass(1000);
    expect(session(PAGE).state).toBe("paused");
    await goOnAt(PAGE, "gpu-box");
    await pass(5000);
    expect(since(PAGE, n)).toEqual(["to gpu-box", "I'm on gpu-box now, with the same files and our whole conversation. The demo page is ready."]);
  });
});

// The page never asks for something that cannot be done, or that shows nothing.
describe("a visitor who leaves the way of the three things", () => {
  it("has seen it all once he stops Claude, whatever the lid does then", async () => {
    await answerClaude();
    await pass(1000);
    await stopClaude();
    await pass(1000);
    expect(now).toEqual({ step: "done", closed: false });
    for (const closed of [true, false, true]) {
      world.lid(closed);
      await pass(3000);
      expect(now).toEqual({ step: "done", closed });
      expect(session(PAGE).state).toBe("idle");
    }
    // His next message gives the closed laptop work again.
    await write(PAGE, "Go on");
    expect(now.step).toBe("continue");
  });

  it("has seen it all once he puts the session into the archive", async () => {
    expect((await post(`/v1/sessions/${PAGE}`, { archived: true }, "PATCH")).status).toBe(200);
    expect(now).toEqual({ step: "done", closed: false });
    world.lid(true);
    expect(now).toEqual({ step: "done", closed: true });
  });

  it.each(["before", "after"])("is not sent to gpu-box when he removes it %s the lid closes", async (when) => {
    await answerClaude();
    await pass(1000);
    if (when === "before") expect((await removeServer()).status).toBe(204);
    world.lid(true);
    if (when === "after") expect((await removeServer()).status).toBe(204);
    // Only the laptop can go on with it.
    expect(now).toEqual({ step: "close", closed: true });
    expect(session(PAGE).state).toBe("paused");
    world.lid(false);
    await pass(5000);
    expect(now).toEqual({ step: "close", closed: false });
    expect(session(PAGE).state).toBe("running");
  });
});

describe("the lid", () => {
  it("leaves every session on another machine at work", async () => {
    const before = [TRAIN, DATA].map((id) => JSON.stringify([session(id).state, session(id).currentTurn, session(id).lease]));
    world.lid(true);
    await pass(60_000);
    expect([TRAIN, DATA].map((id) => JSON.stringify([session(id).state, session(id).currentTurn, session(id).lease]))).toEqual(before);
    expect(session(TRAIN).canSwitchToLaptop).toBeUndefined();
  });

  it("takes 20 fast taps and ends where the last one says", async () => {
    await answerClaude();
    await pass(1000);
    for (let i = 0; i < 20; i++) {
      world.lid(i % 2 === 0);
      await pass(i * 90);
    }
    await pass(6000);
    expect(now).toEqual({ step: "close", closed: false });
    expect(session(PAGE).state).toBe("running");
    expect(on(PAGE)).toBe("MacBook Air");
    const turns = hub.state.events.get(PAGE)!.filter((e) => e.type === "turn.started" || e.type === "turn.ended");
    // Every turn that began has ended before the next one, but for the one that runs.
    expect(turns.map((e) => e.type)).toEqual(turns.map((_, i) => (i % 2 === 0 ? "turn.started" : "turn.ended")));
    expect(turns.at(-1)!.type).toBe("turn.started");
    expect(vi.getTimerCount()).toBe(0);
  });

  it.each([0, 100, 700, 900])("lets a tap on gpu-box win, %i ms after the lid opens", async (ms) => {
    await answerClaude();
    await pass(1000);
    const n = said(PAGE).length;
    world.lid(true);
    await pass(1000);
    world.lid(false);
    await pass(ms);
    await goOnAt(PAGE, "gpu-box", "now");
    await pass(8000);
    expect(on(PAGE)).toBe("gpu-box");
    expect(session(PAGE).state).toBe("idle");
    expect(now).toEqual({ step: "done", closed: false });
    expect(since(PAGE, n).at(-1)).toBe("I'm on gpu-box now, with the same files and our whole conversation. The demo page is ready.");
  });

  it("closes while the session leaves for gpu-box: it arrives", async () => {
    await answerClaude();
    await pass(1000);
    await goOnAt(PAGE, "gpu-box", "now");
    world.lid(true);
    await pass(5000);
    expect(on(PAGE)).toBe("gpu-box");
    expect(said(PAGE).at(-1)).toContain("The demo page is ready.");
  });
});

describe("a message of the visitor", () => {
  it.each([
    [PAGE, "Claude"],
    [TRAIN, "Codex"],
    [DATA, "OpenCode"],
  ])("gets the honest answer in a session at work (%s, %s)", async (id, agent) => {
    if (id === PAGE) await answerClaude();
    await pass(1000);
    expect((await write(id, "Make the button blue")).status).toBe(202);
    await pass(8000);
    expect(said(id).filter((text) => text === HONEST(agent))).toHaveLength(1);
    expect(session(id).queue).toEqual([]);
    // Claude goes back to its tests, so the laptop still has something to close on, and nothing else was said in between.
    expect(session(id).state).toBe(id === PAGE ? "running" : "idle");
    if (id === PAGE) expect(steps).toEqual(["answer", "close"]);
  });

  it("stopped in the middle of its answer leaves nothing to wait for", async () => {
    await answerClaude();
    await pass(1000);
    await write(PAGE, "Make the button blue");
    await pass(3200);
    expect(session(PAGE).currentTurn?.promptId).toBeTruthy();
    await stopClaude();
    await pass(1000);
    expect(now).toEqual({ step: "done", closed: false });
    world.lid(true);
    expect(now).toEqual({ step: "done", closed: true });
  });

  it("waits for the laptop that is closed, runs there when it opens, or elsewhere after a tap", async () => {
    await answerClaude();
    await pass(1000);
    await stopClaude();
    await pass(1000);
    expect(session(PAGE).state).toBe("idle");
    world.lid(true);
    expect(session(PAGE).state).toBe("idle");
    expect(await (await write(PAGE, "Go on")).json()).toMatchObject({ position: 0 });
    await pass(5000);
    expect(session(PAGE)).toMatchObject({ state: "paused", pausedReason: "laptop_away", queueLength: 1 });
    expect(now.step).toBe("continue");
    expect(said(PAGE)).not.toContain(HONEST("Claude"));
    world.lid(false);
    await pass(5000);
    expect(said(PAGE).at(-1)).toBe(HONEST("Claude"));
    expect(session(PAGE).state).toBe("idle");

    world.lid(true);
    await write(PAGE, "And now?");
    await goOnAt(PAGE, "gpu-box");
    await pass(5000);
    expect(on(PAGE)).toBe("gpu-box");
    expect(said(PAGE).filter((text) => text === HONEST("Claude"))).toHaveLength(2);
  });

  it("taken back leaves nothing to wait for", async () => {
    await answerClaude();
    await stopClaude();
    await pass(1000);
    world.lid(true);
    const { prompt } = (await (await write(PAGE, "Go on")).json()) as { prompt: { promptId: string } };
    const gone = hub.answer(`/v1/sessions/${PAGE}/queue/${prompt.promptId}`, { method: "DELETE" });
    await pass(200);
    expect((await gone).status).toBe(204);
    expect(session(PAGE).state).toBe("idle");
    expect(now).toEqual({ step: "done", closed: true });
  });

  it("starts a session with the machine, the agent and the model that were picked", async () => {
    const { spaceId } = hub.state.spaces[0]!;
    const made = await post("/v1/sessions", { idempotencyKey: "new", agent: "codex", spaceId, cwd: "demo", deviceId: device("gpu-box").deviceId, modelId: "gpt-6.2-sol", prompt: [{ type: "text", text: "Hello" }] });
    expect(made.status).toBe(202);
    await pass(6000);
    const s = [...hub.state.sessions.values()].at(-1)!;
    expect(s).toMatchObject({ agent: "codex", state: "idle", lastHolderDeviceId: device("gpu-box").deviceId, configOptions: [{ currentValue: "gpt-6.2-sol" }] });
    expect(said(s.sessionId)).toEqual([HONEST("Codex")]);
  });

  it("in a new session on the laptop is answered elsewhere when the lid cuts its answer", async () => {
    const { spaceId } = hub.state.spaces[0]!;
    await post("/v1/sessions", { idempotencyKey: "new", agent: "claude", spaceId, cwd: "demo", deviceId: device("MacBook Air").deviceId, prompt: [{ type: "text", text: "Hello" }] });
    await pass(1300);
    const { sessionId: id } = [...hub.state.sessions.values()].at(-1)!;
    expect(session(id).state).toBe("running");
    world.lid(true);
    expect(session(id).state).toBe("paused");
    await goOnAt(id, "gpu-box");
    await pass(5000);
    expect(said(id)).toEqual(["to gpu-box", HONEST("Claude")]);
  });
});

it("a move after the reply does not wait for ever: the command ends, and the session goes", async () => {
  const n = said(TRAIN).length;
  await goOnAt(TRAIN, "My PC");
  await pass(6000);
  expect(since(TRAIN, n)).toEqual(["saved search-model/model.pt", "The training is done. The model is saved as `model.pt`.", "to My PC"]);
  expect(on(TRAIN)).toBe("My PC");
  expect(session(TRAIN).state).toBe("idle");
});

it("starts over in the middle of a reply and leaves no timer", async () => {
  const [reload, replaceState] = [vi.fn(), vi.fn()];
  vi.stubGlobal("location", { pathname: "/demo/app/", reload });
  vi.stubGlobal("history", { replaceState });
  await post(`/v1/sessions/${PAGE}/run-on`, { deviceId: device("gpu-box").deviceId, when: "now" });
  await pass(1100);
  expect(session(PAGE).state).toBe("running");
  expect(vi.getTimerCount()).toBeGreaterThan(0);
  world.again();
  expect(vi.getTimerCount()).toBe(0);
  expect(replaceState).toHaveBeenCalledWith(null, "", "/demo/app/");
  expect(reload).toHaveBeenCalledOnce();
});

it("asks for no passkey, however long the page is open", async () => {
  await pass(3 * 3_600_000);
  expect((await answerClaude()).status).toBe(200);
  expect((await post("/v1/setup-codes")).status).toBe(201);
});

it("shows nothing real: no name of the tests' machines, no address but the made-up one", async () => {
  const { state } = hub;
  const shown = JSON.stringify([state.status, state.devices, state.projects, [...state.sessions.values()], [...state.events.values()], [...state.ns.values()].map((ns) => [...ns.files.values(), ...ns.history.values(), ...ns.deleted.values()])]);
  expect([...shown.matchAll(/.{60}(Studio MacBook|build-box|fly\.|\.io\b|\$\d)/gi)].map((m) => m[0])).toEqual([]);
  expect([...shown.matchAll(/https?:\/\/[^"/\s]+/g)].map((m) => m[0]).filter((u) => !u.endsWith(".example"))).toEqual([]);
  expect(state.status).toMatchObject({ guards: [], warnings: [], spaces: [{ name: "my-workspace", trackedFiles: 3 }] });
  // Every time of an hour ago or of last week is one, whenever the page opens.
  const { devices, spaces, passkeys, appPasswords } = state;
  for (const { createdAt } of [...devices, ...spaces, ...passkeys, ...appPasswords]) expect(Date.now() - createdAt).toBe(12 * 86_400_000);
  for (const s of state.sessions.values()) expect(Date.now() - s.lastActivityAt).toBeLessThan(60_000);
});

it("has every file that a session says it wrote or changed", () => {
  const { state } = hub;
  const folder = [...state.ns.get(state.spaces[0]!.spaceId)!.files.keys()];
  const named = [...state.events.values()].flat().flatMap((e) => (e.data as { update?: { locations?: Array<{ path: string }> } }).update?.locations ?? []);
  expect(named.length).toBeGreaterThan(1);
  for (const { path } of named) expect(folder.some((file) => path.endsWith(`/${file}`)), path).toBe(true);
});

describe("the app's socket", () => {
  const open = (protocol = "lunafold.v1") => {
    const socket = new hub.PageSocket("wss://my-workspace.example/v1/ws/view", [protocol]);
    const got: Array<Record<string, unknown>> = [];
    const end = vi.fn();
    socket.onmessage = (e) => got.push(JSON.parse(e.data) as Record<string, unknown>);
    socket.onclose = end;
    return { socket, got, end };
  };

  it("opens after it is made, wants a hello first, and tells everything in its order", async () => {
    const { socket, got } = open();
    const opened = vi.fn();
    socket.onopen = opened;
    expect(socket.readyState).toBe(0);
    await pass(0);
    expect(opened).toHaveBeenCalledOnce();
    socket.send(JSON.stringify({ v: 1, type: "subscribe", id: "0", topics: ["status"] }));
    await pass(0);
    expect(got).toMatchObject([{ type: "error", replyTo: "0", code: "invalid_message" }]);
    socket.send(JSON.stringify({ v: 1, type: "hello", id: "1" }));
    socket.send(JSON.stringify({ v: 1, type: "session.subscribe", id: "2", sessionId: PAGE, sinceSeq: 0 }));
    await pass(0);
    expect(got.slice(1).map((m) => m.type)).toEqual(["welcome", "ack", "session.events", "session.changed"]);
    await answerClaude();
    await goOnAt(PAGE, "gpu-box", "now");
    await pass(8000);
    const seqs = got.flatMap((m) => (m.type === "session.events" ? (m.events as Array<{ seq: number }>).map((e) => e.seq) : []));
    expect(seqs).toEqual(hub.state.events.get(PAGE)!.map((e) => e.seq));
  });

  it("is refused without the protocol, and closes from both ends", async () => {
    const refused = open("other");
    await pass(0);
    expect(refused.end).toHaveBeenCalledWith({ code: 1006, reason: "" });
    const [near, far] = [open(), open()];
    await pass(0);
    expect(hub.viewers.conns.size).toBe(2);
    near.socket.close(1000, "bye");
    await pass(0);
    expect(near.end).toHaveBeenCalledWith({ code: 1000, reason: "bye" });
    hub.viewers.closeAll(1001, "reset");
    await pass(0);
    expect(far.end).toHaveBeenCalledWith({ code: 1001, reason: "reset" });
    expect(hub.viewers.conns.size).toBe(0);
  });
});
