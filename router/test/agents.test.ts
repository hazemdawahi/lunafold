// The agents that the owner added (files-api.md §12.1, agents.md §3.12, D-734 to D-738): adding and removing one, its sign-in,
// what a device may be asked for, and a session of it. A change of a session's agent is in conversation.test.ts.
import { afterAll, beforeAll, beforeEach, describe, expect, it } from "vitest";
import { AGENT_LIST } from "../../contracts/ts/src/agent-list.ts";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { agentName } from "../src/control/notify/words.ts";
import { call, device, fails, key, ok, runOn, sleep, stepUp, storeConversation, type Json, type Peer } from "./helpers/client.ts";
import { Held, inApp, PushBed } from "./helpers/push.ts";

const bed = new PushBed();
const web = () => ({ cookie: bed.web.cookie });
const claude = { agent: "claude", kind: "subscription", ok: true, state: "ready" };
const BROWSER = { id: "browser", name: "Browser", where: "here" };
const status = (agent: string, more: Json = {}): Json => ({ agent, kind: "subscription", ok: true, state: "ready", modes: [{ id: "ask", name: "Ask" }, { id: "all", name: "All" }], phoneModes: ["ask"], signIn: [BROWSER], ...more });
const runs = (...agents: Json[]) => ({ capabilities: ["acp", "agent_mode", "owner_yes", "agents"], agents: [claude, ...agents] });
let n = 0;
const nextKey = () => key(800_000 + ++n);

const add = (kind: string) => call("POST", "/v1/agents", web(), { kind });
const take = (kind: string) => call("DELETE", `/v1/agents/${kind}`, web());
const added = async (): Promise<string[]> => (await ok(call("GET", "/v1/settings", web()))).agents ?? [];
const start = (agent: string, more: Json = {}) =>
  call("POST", "/v1/sessions", web(), { idempotencyKey: nextKey(), agent, spaceId: bed.dep.space.spaceId, cwd: "", prompt: [{ type: "text", text: "go" }], ...more });
const laptopId = () => bed.dep.laptop.device.deviceId as string;
const machineId = () => bed.dep.machine.device.deviceId as string;
const stored = () => inApp((app) => app.sessions.store.list().length);
const none = async (p: Peer, type: string) => {
  await sleep(50);
  expect(p.messages.filter((m) => m.type === type)).toEqual([]);
};
const says = async (p: Peer, ...agents: Json[]) => {
  bed.clock.t += DEFAULTS.deviceStatusMinIntervalMs; // one that comes sooner is not read
  p.send({ type: "device.status", status: { agents: [claude, ...agents] } });
  await p.request({ type: "from.a.newer.version" }); // it has no answer of its own
};

beforeAll(async () => {
  await bed.open();
});
afterAll(() => bed.close());
beforeEach(async () => {
  await bed.clean();
  await inApp((app) => app.updateSettings({ agents: [], newSessionModes: {} }, bed.clock.t));
  await bed.connect("laptop", runs(status("goose")));
  await stepUp(bed.web);
});

describe("adding and removing", () => {
  it("asks for a fresh passkey tap, tells every device, and says it in the warnings of the hub", async () => {
    bed.clock.t += DEFAULTS.stepUpMaxAgeMs + 1000;
    await fails(add("goose"), 403, "step_up_required");
    await fails(take("goose"), 403, "step_up_required");
    await stepUp(bed.web);
    expect(await ok(add("goose"))).toEqual({ agents: ["goose"] });
    const told = await bed.laptop.wait((m) => m.type === "settings.changed" && m.settings.agents?.length === 1, "the new list");
    expect(told.settings.agents).toEqual(["goose"]);
    expect(await ok(add("cline"))).toEqual({ agents: ["goose", "cline"] });
    bed.laptop.messages.length = 0;
    expect(await ok(add("goose")), "again: nothing in it changes, and a device whose setup failed hears of it").toEqual({ agents: ["goose", "cline"] });
    await bed.laptop.next("settings.changed");
    expect(await ok(take("goose"))).toEqual({ agents: ["cline"] });
    expect(await ok(take("goose"))).toEqual({ agents: ["cline"] });
    expect(await added()).toEqual(["cline"]);
  });

  it("takes only what can be added, and no more than addedAgentsMax", async () => {
    for (const kind of ["claude", "nobody", "myown", "__proto__", "constructor", "", "Goose"]) await fails(add(kind), 422, "invalid_request");
    const kinds = AGENT_LIST.map((a) => a.kind).slice(0, DEFAULTS.addedAgentsMax + 1);
    for (const kind of kinds.slice(0, -1)) await ok(add(kind));
    expect((await fails(add(kinds.at(-1)!), 413, "too_large")).details).toMatchObject({ limitName: "addedAgentsMax" });
    expect(await ok(add(kinds[0]!)), "one that is there already is no more").toEqual({ agents: kinds.slice(0, -1) });
  });

  it("is only the page's: a PATCH of the settings, a device and a deploy token change nothing", async () => {
    await fails(call("PATCH", "/v1/settings", web(), { agents: ["goose"] }), 422, "invalid_request");
    for (const who of [{ token: bed.dep.laptop.token }, { token: bed.dep.machine.token }, { token: bed.dep.admin.token }]) {
      await fails(call("POST", "/v1/agents", who, { kind: "goose" }), 403, "forbidden");
      await fails(call("DELETE", "/v1/agents/goose", who), 403, "forbidden");
    }
    expect(await added()).toEqual([]);
  });

  it("a kind that no page and no device of now knows stays in the list, and is called by its word", async () => {
    await inApp((app) => app.updateSettings({ agents: ["later", "goose"] }, bed.clock.t));
    expect(await ok(add("cline"))).toEqual({ agents: ["later", "goose", "cline"] });
    expect(agentName("later")).toBe("Later");
    expect([agentName("goose"), agentName("copilot"), agentName("constructor")]).toEqual(["Goose", "GitHub Copilot", "Constructor"]);
  });

  it("not while one of its sessions works; the others let it go, stay readable, and take no message", async () => {
    await ok(add("goose"));
    const [works, rests] = [await bed.session({ agent: "goose" }), await bed.session({ agent: "goose" })];
    await works.start();
    expect((await fails(take("goose"), 409, "invalid_state")).details).toEqual({ state: "in_use", sessions: [works.id] });
    await works.text("Done.");
    await works.end();
    await ok(take("goose"));
    for (const h of [works, rests]) {
      expect((await bed.laptop.wait((m) => m.type === "lease.revoke" && m.sessionId === h.id, "its lease goes")).reason).toBe("stop");
      await h.release();
    }
    expect((await ok(call("GET", `/v1/sessions/${works.id}/events`, web()))).events.map((e: Json) => e.type)).toEqual(["handoff", "turn.started", "acp.update", "turn.ended"]);
    const say = call("POST", `/v1/sessions/${rests.id}/prompt`, web(), { idempotencyKey: nextKey(), content: [{ type: "text", text: "x" }] });
    expect((await fails(say, 409, "agent_not_available")).details).toMatchObject({ reason: "not_added" });
    await ok(add("goose"));
    await ok(call("POST", `/v1/sessions/${rests.id}/prompt`, web(), { idempotencyKey: nextKey(), content: [{ type: "text", text: "x" }] }), 202);
    await bed.laptop.wait((m) => m.type === "lease.granted" && m.lease.sessionId === rests.id, "it runs again");
  });
});

describe("the mode that the form starts on", () => {
  const patch = (newSessionModes: Json) => call("PATCH", "/v1/settings", web(), { newSessionModes });
  it("is one that some device starts for a page, needs no passkey, and goes with its agent", async () => {
    await ok(add("goose"));
    bed.clock.t += DEFAULTS.stepUpMaxAgeMs + 1000;
    expect((await fails(patch({ goose: "all" }), 422, "invalid_request")).details).toMatchObject({ reason: "not_allowed" });
    expect((await ok(patch({ goose: "ask", cline: "ask", nobody: "ask" }))).newSessionModes).toEqual({ goose: "ask" });
    await stepUp(bed.web);
    await ok(take("goose"));
    expect((await ok(call("GET", "/v1/settings", web()))).newSessionModes).toBeUndefined();
  });
});

describe("signing in", () => {
  const signIn = (d: string, kind = "goose", methodId = "browser") => call("POST", `/v1/devices/${d}/agents/${kind}/sign-in`, web(), { methodId });
  const cancel = (d: string) => call("POST", `/v1/devices/${d}/agents/goose/sign-in/cancel`, web(), {});
  const out = status("goose", { state: "sign_in", ok: false, kind: "none" });
  /** The laptop's next order to open a sign-in; `answer` is what it says to it: that it took it, or an error. */
  const opens = async (answer: Json = { type: "ack" }): Promise<Json> => {
    const m = await bed.laptop.next("agent.sign_in");
    bed.laptop.send({ ...answer, replyTo: m.id });
    return m;
  };
  const refuses = (code: string) => ({ type: "error", code, message: "/Users/me", retryable: false });

  it("on a computer opens there; the last tap counts", async () => {
    await ok(add("goose"));
    await says(bed.laptop, out);
    expect(await ok(signIn(laptopId()), 202), "it said nothing yet").toEqual({ opensOn: laptopId() });
    const m = await bed.laptop.next("agent.sign_in");
    expect(m).toMatchObject({ agent: "goose", methodId: "browser" });
    expect(m.forDevice).toBeUndefined();
    await ok(signIn(laptopId()), 202);
    expect(await inApp((app) => app.hub.pending(laptopId()).filter((x) => x.type === "agent.sign_in").length)).toBe(1);
    expect((await cancel(laptopId())).status).toBe(204);
    await bed.laptop.next("agent.sign_in_cancel");
    expect(await inApp((app) => app.hub.pending(laptopId()).filter((x) => x.type === "agent.sign_in").length)).toBe(0);
  });

  it("says so when that computer opens no window, and at once (D-982)", async () => {
    await ok(add("goose"));
    await says(bed.laptop, out);
    const t0 = Date.now();
    const [res] = await Promise.all([signIn(laptopId()), opens(refuses("not_supported"))]);
    const refused = await fails(Promise.resolve(res), 409, "invalid_state");
    expect(refused.details).toEqual({ state: "no_window", deviceId: laptopId() });
    expect(JSON.stringify(refused), "its own words stay there").not.toContain("/Users/me");
    // One that runs there already is no window that did not open.
    for (const answer of [{ type: "ack" }, refuses("invalid_state")]) {
      expect(await ok((await Promise.all([signIn(laptopId()), opens(answer)]))[0], 202)).toEqual({ opensOn: laptopId() });
    }
    expect(Date.now() - t0, "nobody waits for more").toBeLessThan(DEFAULTS.agentSignInOpenWaitMs);
  });

  it("on a server opens on the computer that added it, with the server's name, and on no other one", async () => {
    await ok(add("goose"));
    const machine = await bed.connect("machine", runs(out));
    const adder = (addedBy?: string, addedVia?: "ssh" | "line") => inApp((app) => app.devices.save({ ...app.devices.get(machineId())!, addedBy, addedVia }));
    // `init` set this one up with the hub, on the main computer.
    const [res, m] = await Promise.all([signIn(machineId()), opens()]);
    expect(await ok(res, 202)).toEqual({ opensOn: laptopId() });
    expect(m.forDevice).toEqual({ deviceId: machineId(), name: bed.dep.machine.device.name });
    try {
      for (const [by, via] of [["dev_another", "ssh"], [undefined, "line"]] as const) {
        await adder(by, via);
        await fails(signIn(machineId()), 409, "laptop_not_present");
        expect((await cancel(machineId())).status).toBe(204);
      }
      await adder(laptopId(), "ssh");
      expect(await ok((await Promise.all([signIn(machineId()), opens()]))[0], 202)).toEqual({ opensOn: laptopId() });
    } finally {
      await adder();
    }
    await none(bed.laptop, "agent.sign_in");
    machine.close();
    await sleep(100);
    bed.clock.t += DEFAULTS.wsCloseGraceMs + 1000;
    expect((await fails(signIn(machineId()), 409, "machine_unavailable")).details).toMatchObject({ deviceId: machineId() });
    await bed.connect("machine", runs(out));
    bed.laptop.close();
    await sleep(100);
    bed.clock.t += DEFAULTS.wsCloseGraceMs + 1000;
    await fails(signIn(machineId()), 409, "laptop_not_present");
  });

  it("refuses what cannot work, and asks for a fresh passkey tap", async () => {
    await fails(signIn(laptopId()), 409, "agent_not_available");
    await ok(add("goose"));
    expect((await fails(signIn(laptopId(), "goose", "telepathy"), 422, "invalid_request")).details).toMatchObject({ field: "methodId", reason: "unknown" });
    await fails(signIn("dev_nobody"), 404, "not_found");
    await says(bed.laptop, status("goose", { state: "installing", ok: false }));
    expect((await fails(signIn(laptopId()), 409, "agent_not_available")).details).toMatchObject({ reason: "installing" });
    bed.clock.t += DEFAULTS.stepUpMaxAgeMs + 1000;
    await fails(signIn(laptopId()), 403, "step_up_required");
    await none(bed.laptop, "agent.sign_in");
  });
});

describe("a session of an added agent", () => {
  it("starts in the first mode that its device names for a page, and is kept in its own namespace", async () => {
    await ok(add("cline"));
    await says(bed.laptop, status("cline"));
    expect(await inApp((app) => app.files.nsRow("agt_cline"))).toBeNull();
    const r = await ok(start("cline", { deviceId: laptopId() }), 202);
    expect(r.agent).toBe("cline");
    const msg = await bed.laptop.next("session.create");
    expect(msg).toMatchObject({ agent: "cline", agentModeId: "ask" });
    expect(msg.handoverFrom).toBeUndefined();
    const at = bed.clock.t;
    const sessionId = "a9e18000-0000-4000-8000-000000000001";
    await bed.laptop.request({ type: "session.register", session: { sessionId, agent: "cline", spaceId: bed.dep.space.spaceId, cwd: "", title: null, kind: "acp", stateSync: "metadata", stateBytes: null, updatedAt: at, createdAt: at, attached: null, requestId: msg.requestId } });
    const h = new Held(bed, bed.laptop, sessionId, msg.lease.epoch);
    await h.start(0, { promptId: msg.prompt.promptId, source: "viewer" });
    await h.end();
    await storeConversation(bed.laptop, sessionId, "{}\n", undefined, "cline");
    await h.release({}, (await inApp((app) => app.sessions.transcript(app.sessions.get(sessionId)!))) as Json);
    expect(await inApp((app) => app.sessions.transcript(app.sessions.get(sessionId)!))).toMatchObject({ version: 1 });
    await fails(call("GET", "/v1/ns/agt_cline/entries", web()), 403, "forbidden");
    expect((await call("DELETE", `/v1/sessions/${sessionId}?purge=1`, web())).status).toBe(204);
    expect(await inApp((app) => app.files.tree.get("agt_cline", `sessions/${sessionId}/transcript.jsonl`))).toBeNull();
  });

  it("only the record of a session, and copies of a conflict, have a place there", async () => {
    await inApp((app) => app.files.ensureAgentNamespace("goose", bed.clock.t));
    const mkdir = (ns: string, path: string) =>
      call("POST", `/v1/ns/${ns}/commit`, { token: bed.dep.laptop.token }, { idempotencyKey: nextKey(), changes: [{ op: "mkdir", path, base: { absent: true }, mtimeMs: 1 }], options: { autoParents: true } });
    for (const path of ["config", "memory", "plans", "sessions/a9e18000-0000-4000-8000-000000000002/dir", "sessions/not-an-id"]) await fails(mkdir("agt_goose", path), 422, "invalid_agent_path");
    await ok(mkdir("agt_goose", "conflicts/sessions"));
    await ok(mkdir("agt_claude", "plans"));
  });

  it("in a mode that a page may not start is refused, whoever's yes stands", async () => {
    await ok(add("goose"));
    await stepUp(bed.web, true);
    for (const agentModeId of ["all", "bypassPermissions", "acceptEdits", "default"]) {
      expect((await fails(start("goose", { deviceId: laptopId(), agentModeId }), 422, "invalid_request")).details).toMatchObject({ field: "agentModeId", reason: "not_allowed" });
    }
    await none(bed.laptop, "session.create");
  });

  it("needs the passkey for a mode that may approve by itself: one that nobody knows as asking, but for the first", async () => {
    const modes = (...ids: string[]) => ({ modes: ids.map((id) => ({ id, name: id })), phoneModes: ids });
    // Of Devin the list knows that accept-edits asks for commands only. Of Kimi it knows no mode, and of Goose that approve asks.
    const all = [status("devin", modes("ask", "accept-edits")), status("kimicode", modes("one", "two")), status("goose", modes("auto", "approve", "plan")), status("mytool", modes("mine", "other"))];
    await inApp((app) => app.updateSettings({ agents: ["devin", "kimicode", "goose"] }, bed.clock.t));
    bed.clock.t += DEFAULTS.stepUpApproveMaxAgeMs + 1000;
    await bed.connect("laptop", runs(...all));
    const [free, tap] = [[["devin", "ask"], ["kimicode", "one"], ["goose", "approve"], ["goose", "plan"], ["mytool", "other"]], [["devin", "accept-edits"], ["kimicode", "two"]]] as const;
    const starts = (agent: string, agentModeId: string) => start(agent, { deviceId: laptopId(), agentModeId });
    const makesDefault = (agent: string, mode: string) => call("PATCH", "/v1/settings", web(), { newSessionModes: { [agent]: mode } });
    const running = { devin: await bed.session({ agent: "devin" }), kimicode: await bed.session({ agent: "kimicode" }) };
    const goesOnIn = (agent: string, agentModeId: string) => call("POST", `/v1/sessions/${running[agent as "devin" | "kimicode"].id}/agent-mode`, web(), { agentModeId });

    for (const [agent, mode] of free) {
      await ok(starts(agent, mode), 202);
      await ok(makesDefault(agent, mode));
    }
    for (const [agent, mode] of tap) for (const ask of [starts, makesDefault, goesOnIn]) await fails(ask(agent, mode), 403, "step_up_required");
    await stepUp(bed.web);
    for (const [agent, mode] of tap) for (const ask of [starts, makesDefault, goesOnIn]) expect((await ask(agent, mode)).ok, `${agent} ${mode}`).toBe(true);
  });

  it("on a device that cannot start it is refused with the reason, and nothing is stored", async () => {
    expect((await fails(start("goose", { deviceId: laptopId() }), 422, "invalid_request")).details).toMatchObject({ field: "agent", reason: "unknown" });
    await ok(add("goose"));
    for (const state of ["installing", "failed", "unsupported", "some_new_word"]) {
      await says(bed.laptop, status("goose", { state, ok: false }));
      const reason = state === "some_new_word" ? "failed" : state;
      for (const where of [{ deviceId: laptopId() }, {}]) expect((await fails(start("goose", where), 409, "agent_not_available")).details).toEqual({ deviceId: laptopId(), reason });
    }
    await says(bed.laptop, status("goose", { state: "sign_in", ok: false, kind: "none" }));
    expect((await fails(start("goose", { deviceId: laptopId() }), 409, "agent_not_signed_in")).details).toEqual({ deviceId: laptopId() });
    await says(bed.laptop);
    expect((await fails(start("goose", { deviceId: laptopId() }), 409, "agent_not_available")).details).toMatchObject({ reason: "installing" });
    expect(await stored()).toBe(0);
  });

  it("runs again on a retry when only a reply was refused: he may have signed in without Lunafold", async () => {
    await ok(add("goose"));
    await says(bed.laptop, status("goose"));
    const held = await bed.session({ agent: "goose" });
    const prompt = () => call("POST", `/v1/sessions/${held.id}/prompt`, web(), { idempotencyKey: nextKey(), content: [{ type: "text", text: "Go on." }] });
    await ok(prompt(), 202);
    await held.start();
    await held.end("error", "agent_auth_failed");
    await held.release();
    await says(bed.laptop, status("goose", { state: "sign_in", ok: false, warnings: ["agent_auth_failed"] })); // it is signed in, and its maker said no
    const view = async () => ok(call("GET", `/v1/sessions/${held.id}`, web()));
    expect(await view()).toMatchObject({ state: "paused", pausedReason: "agent_auth_failed" });
    await none(bed.laptop, "lease.granted");
    await ok(call("POST", `/v1/sessions/${held.id}/retry`, web(), {}), 202);
    expect((await bed.laptop.next("lease.granted")).session).toMatchObject({ sessionId: held.id });
  });

  it("is cancelled while the computer starts it: its agent ends, and nothing of it is seen, whatever the computer still says", async () => {
    await ok(add("goose"));
    const cancel = (requestId: string) => call("DELETE", `/v1/session-requests/${requestId}`, web());
    const starting = async (id: string) => {
      const { requestId } = await ok(start("goose", { deviceId: laptopId() }), 202);
      const msg = await bed.laptop.wait((m) => m.type === "session.create" && m.requestId === requestId, "session.create");
      bed.laptop.send({ type: "ack", replyTo: msg.id });
      await bed.laptop.request({ type: "from.a.newer.version" }); // the ack is in
      expect(await ok(cancel(requestId))).toMatchObject({ state: "cancelled" });
      const register = () => bed.laptop.request({ type: "session.register", session: { sessionId: id, agent: "goose", spaceId: msg.spaceId, cwd: msg.cwd, title: null, kind: "acp", stateSync: "metadata", stateBytes: null, updatedAt: bed.clock.t, createdAt: bed.clock.t, attached: null, requestId } });
      return { requestId, epoch: msg.lease.epoch as number, register, told: await bed.laptop.wait((m) => m.type === "lease.revoke" && m.sessionId === requestId, "it is told") };
    };
    const seen = async () => [(await ok(call("GET", "/v1/sessions", web()))).sessions, (await inApp((app) => app.sessions.snapshot(bed.clock.t)))[0]!["requests"]];

    // It heard of it in time.
    const early = await starting("a9e18000-0000-4000-8000-000000000011");
    expect(early.told).toMatchObject({ when: "now", reason: "stop" });
    await new Held(bed, bed.laptop, early.requestId, early.epoch).release();
    // The agent was there a moment before: its session comes, and goes with its files.
    const id = "a9e18000-0000-4000-8000-000000000012";
    const late = await starting(id);
    expect((await late.register()).type).toBe("ack");
    await bed.laptop.wait((m) => m.type === "lease.revoke" && m.sessionId === id, "it is told by the new name");
    await storeConversation(bed.laptop, id, "{}\n", undefined, "goose");
    await new Held(bed, bed.laptop, id, late.epoch).release();
    await bed.settled();
    expect(await inApp((app) => app.files.tree.get("agt_goose", `sessions/${id}/transcript.jsonl`))).toBeNull();
    // It failed at the same moment.
    const failed = await starting("a9e18000-0000-4000-8000-000000000013");
    await bed.laptop.request({ type: "session.create_failed", requestId: failed.requestId, error: { code: "agent_crashed", message: "x", retryable: true } });

    expect(await seen()).toEqual([[], []]);
    for (const { requestId } of [early, late, failed]) {
      expect(await ok(call("GET", `/v1/session-requests/${requestId}`, web()))).toMatchObject({ state: "cancelled" });
      await fails(cancel(requestId), 409, "invalid_state");
    }
  });

  it("goes to no computer from before this, also when it waited for it", async () => {
    await ok(add("goose"));
    bed.laptop.close();
    await sleep(100);
    bed.clock.t += DEFAULTS.wsCloseGraceMs + 1000;
    const { requestId } = await ok(start("goose"), 202);
    await device(bed.dep.laptop.token, "laptop").then(({ peer }) => (bed.laptop = peer));
    await none(bed.laptop, "session.create");
    expect(await ok(call("GET", `/v1/session-requests/${requestId}`, web()))).toMatchObject({ state: "pending", pausedReason: "agent_not_available" });
    await bed.connect("laptop", runs(status("goose")));
    expect((await bed.laptop.next("session.create")).requestId).toBe(requestId);
  });

  it("an agent of the person's own file runs where a device names it, and nowhere else", async () => {
    await says(bed.laptop, status("mytool", { name: "My tool" }));
    await ok(start("mytool", { deviceId: laptopId() }), 202);
    expect(await bed.laptop.next("session.create")).toMatchObject({ agent: "mytool", agentModeId: "ask" });
    await bed.connect("machine", runs(status("goose")));
    expect((await fails(start("mytool", { deviceId: machineId() }), 409, "agent_not_available")).details).toMatchObject({ reason: "not_added" });
  });

  it("that waits says why, stays where the owner put it, and goes on once its agent is there", async () => {
    await ok(add("goose"));
    const h = await bed.session({ agent: "goose" });
    await h.release();
    await bed.connect("machine", runs(status("goose", { state: "installing", ok: false })));
    expect((await fails(runOn(bed.web, h.id, machineId()), 409, "agent_not_available")).details).toMatchObject({ reason: "installing" });
    await says(bed.laptop, status("goose", { state: "failed", ok: false, problem: "no_answer" }));
    await ok(call("POST", `/v1/sessions/${h.id}/prompt`, web(), { idempotencyKey: nextKey(), content: [{ type: "text", text: "x" }] }), 202);
    expect(await h.view()).toMatchObject({ state: "paused", pausedReason: "agent_not_available" });
    await says(bed.laptop, status("goose"));
    await bed.laptop.wait((m) => m.type === "lease.granted" && m.lease.sessionId === h.id, "it goes on here");
  });

  it("on a server that is off starts the server, and begins once that one has the agent", async () => {
    const off = async (...agents: Json[]) => {
      const p = await bed.connect("machine", runs(...agents));
      p.close();
      await sleep(100);
      bed.clock.t += DEFAULTS.wsCloseGraceMs + 1000;
      await inApp((app) => app.db.deleteMeta("machine"));
      await inApp((app) => app.resetCaches());
    };
    await ok(add("goose"));
    await off(status("goose", { state: "unsupported", ok: false }));
    expect((await fails(start("goose", { deviceId: machineId() }), 409, "agent_not_available")).details, "what more time does not mend").toMatchObject({ reason: "unsupported" });
    await off(); // it went off before the owner added the agent
    const starts = () => bed.provider.calls.filter((c) => c === "start").length;
    const before = starts();
    const { requestId } = await ok(start("goose", { deviceId: machineId() }), 202);
    await bed.settled();
    expect(starts()).toBe(before + 1);
    const server = await bed.connect("machine", runs(status("goose", { state: "installing", ok: false })));
    await none(server, "session.create");
    expect(await ok(call("GET", `/v1/session-requests/${requestId}`, web()))).toMatchObject({ state: "pending", pausedReason: "agent_not_available" });
    await says(server, status("goose"));
    expect((await server.next("session.create")).requestId).toBe(requestId);
  });

  it("trust in a folder is asked for each agent by itself", async () => {
    const grant = (kind: string) => inApp((app) => app.sessions.trust.grant(bed.dep.space.spaceId, "shop", kind, "laptop"));
    await inApp((app) => app.sessions.trust.record(bed.dep.space.spaceId, "shop", "claude", "laptop", [{ group: "hooks", path: "a", name: null, detail: "x", digest: "b".repeat(64) } as never], "tap", bed.clock.t));
    expect((await grant("claude"))!.items).toHaveLength(1);
    expect(await grant("goose")).toBeUndefined();
  });
});
