// @vitest-environment happy-dom
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { MachinePower, SessionDetail, SessionRequest } from "../src/contract.ts";
import { networkError } from "../src/api/errors.ts";
import { setFetch } from "../src/api/http.ts";
import { app, signedOut } from "../src/state/app.ts";
import { machinesOf, type Machine } from "../src/state/machines.ts";
import { canTake, offersFor, startsFor, startsWith } from "../src/state/moves.ts";
import { needsOf } from "../src/state/needs.ts";
import { boxOf, send, sendAgain, setDraft } from "../src/state/outbox.ts";
import { startHelp } from "../src/state/powerState.ts";
import { lastLook, readLastLook } from "../src/state/remember.ts";
import { afterTap } from "../src/state/serverPower.ts";
import { sessionWords } from "../src/state/sessionWords.ts";
import { startThenSend } from "../src/state/startThenSend.ts";
import { machineNow, nowWords } from "../src/ui/home/words.ts";
import { nowOf, powerNow } from "../src/ui/machines/now.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { byId, device, LAPTOP, power as machine, SERVER, serverDevice, session, status } from "./helpers/hub.ts";
import { flush } from "./helpers/timers.ts";

// A server of the owner's own that he stops and starts (power.md §14, modes.md §8.1): what the lists, the picks and the
// session's words make of its power, and "Start and send".

const NOW = 1_797_431_405_000;
const NONE = { start: false, stop: false, restart: false };
const START = { ...NONE, start: true };
const power = (over: Partial<MachinePower> = {}): MachinePower => ({ state: "on", since: NOW, can: NONE, by: [], provider: "aws", key: "none", ...over });
const hub = (over: Partial<MachinePower>, state = "offline") =>
  status({ devices: [device(), serverDevice({ presence: state === "ready" ? "online" : "offline" })], machine: machine({ state: state as never, provider: "own", power: power(over) }) });
const server = (over: Partial<MachinePower>, state?: string): Machine => machinesOf(hub(over, state))[1]!;

afterEach(() => {
  signedOut();
  app.set({ auth: "unknown", status: null, sessions: {}, toasts: [] });
});

describe("the server in the lists", () => {
  it("is off, starting or stopping by its power, and by its connection while that is on", () => {
    const states = { off: "off", starting: "starting", stopping: "stopping", not_started: "failed", on: "offline", not_stopped: "offline" } as const;
    for (const [state, name] of Object.entries(states)) expect([state, server({ state: state as never }).state]).toEqual([state, name]);
    expect(server({ state: "on" }, "ready").state).toBe("online");
    expect(server({ state: "off", can: START }).can).toMatchObject({ start: true, stop: false });
  });

  it("takes a session where it ends up on, and says why not elsewhere", () => {
    const takes = (over: Partial<MachinePower>, state?: string) => canTake(server(over, state));
    expect(takes({ state: "off", can: START })).toBe(true);
    expect(takes({ state: "not_started", can: START })).toBe(true);
    expect(takes({ state: "off" })).toBe(false);
    expect(takes({ state: "starting" })).toBe(true);
    expect(takes({ state: "starting", next: "stop" })).toBe(false);
    expect(takes({ state: "stopping", step: "saving" }, "ready")).toBe(false);
    expect(takes({ state: "stopping", step: "going_off", next: "start" })).toBe(true);
    const offer = offersFor(session({ state: "idle", runnerDeviceId: null, lastHolderDeviceId: LAPTOP, lease: null, where: "laptop" }), machinesOf(hub({ state: "starting", next: "stop" }))).find((o) => o.to.id === SERVER);
    expect(offer?.why).toBe("It goes off again.");
  });

  it("needs the owner's unlock for a pick only where the pick turns it on", () => {
    expect(startsFor(server({ state: "off", can: START }))).toBe(true);
    expect(startsFor(server({ state: "starting" }))).toBe(false);
    expect(startsFor(server({ state: "on" }, "ready"))).toBe(false);
    expect(startsFor(machinesOf(status({ machine: machine({ state: "stopped" }) }))[1]!)).toBe(false);
  });

  it("does not start for a message alone", () => {
    const s = session({ state: "idle", lastHolderDeviceId: SERVER, lease: null, attached: null });
    expect(startsWith(s, machinesOf(hub({ state: "off", can: START })))).toBeNull();
  });
});

describe("a session whose server is off", () => {
  const waits = session({ state: "paused", pausedReason: "machine_offline", lastHolderDeviceId: SERVER, lease: null, attached: null } as Partial<SessionDetail>);
  const words = (over: Partial<MachinePower>, s = waits) => sessionWords(s, machinesOf(hub(over)), NOW);

  it("says how the server is, and what helps where a tap cannot start it", () => {
    expect(words({ state: "off", can: START })).toMatchObject({ line: "build-box is off. This session waits.", help: null });
    expect(words({ state: "starting" }).line).toBe("build-box is starting. This session waits.");
    expect(words({ state: "stopping", step: "saving" }).line).toBe("build-box is stopping. This session waits.");
    expect(words({ state: "off", asleep: true }).help).toBe("Wake one of your computers to start it.");
  });

  it("has one way on for each reason", () => {
    expect(startHelp(power({ state: "off", can: START }))).toBeNull();
    expect(startHelp(power({ state: "on" }))).toBeNull();
    expect(startHelp(power({ state: "off", noPlan: "ids" }))).toBe("Start it at your provider.");
    expect(startHelp(power({ state: "off", noPlan: "wake", provider: "home" }))).toBe("Start it by hand.");
    expect(startHelp(power({ state: "off" }))).toBe("Run lunafold start on a computer. It asks you once.");
  });

  it("does not need the owner for what he did himself, only when it went wrong", () => {
    const none = { requests: [], details: {}, guards: [], copies: {}, warnings: [], adds: [] };
    const of = (over: Partial<MachinePower>) => needsOf({ ...none, sessions: byId({ ...waits, continueOn: LAPTOP } as SessionDetail), machines: machinesOf(hub(over)) }).length;
    for (const state of ["stopping", "off", "starting"] as const) expect([state, of({ state, can: START })]).toEqual([state, 0]);
    for (const state of ["on", "not_started", "not_stopped"] as const) expect([state, of({ state })]).toEqual([state, 1]);
    // The same for a new session that waits for the server he has just started.
    const request = { requestId: "req_1", state: "paused", pausedReason: "machine_offline", deviceId: SERVER, updatedAt: NOW } as unknown as SessionRequest;
    const waiting = (over: Partial<MachinePower>) => needsOf({ ...none, sessions: {}, requests: [request], machines: machinesOf(hub(over)) }).map((n) => n.kind);
    expect(waiting({ state: "starting" })).toEqual([]);
    expect(waiting({ state: "not_started" })).toEqual(["start_waits"]);
  });

  it("says on its row that he starts it, and of the server what a failed Stop left", () => {
    const row = (over: Partial<MachinePower>) => nowWords(byId(waits as SessionDetail)[waits.sessionId]!, machinesOf(hub(over)), NOW).text;
    expect(row({ state: "off" })).toBe("Waits until you start it");
    expect(row({ state: "starting" })).toBe("Waits until it is back");
    expect(["on", "not_stopped", "not_started", "off"].map((state) => machineNow(server({ state: state as never }, "ready"), NOW))).toEqual([null, "Not stopped", "Did not start", "Off"]);
  });

  it("says on the server's row what its card says, while its power is not simply on", () => {
    const m = (state: string) => server({ state: state as never }, "ready");
    const row = (state: string) => powerNow(nowOf(m(state), [], NOW), m(state), "what its card says");
    expect(row("on")).toMatchObject({ text: "Ready", failed: false });
    for (const state of ["stopping", "off"]) expect(row(state)).toMatchObject({ text: "what its card says", failed: false, making: false });
    expect(row("starting")).toMatchObject({ text: "what its card says", making: true });
    for (const state of ["not_stopped", "not_started"]) expect(row(state)).toMatchObject({ text: "what its card says", failed: true });
    // An older router says nothing of its power.
    const older = { ...m("stopping"), power: null };
    expect(powerNow(nowOf(older, [], NOW), older, undefined).text).toBe("Stopping");
  });
});

describe("what a tap shows until the hub has answered", () => {
  it("is the first step of a stop or a start, and the way back from one", () => {
    const at = (p: Partial<MachinePower>, action: "start" | "stop" | "start_key") => afterTap(power(p), { action }, NOW + 5);
    expect(at({}, "stop")).toMatchObject({ state: "stopping", step: "reply", since: NOW + 5, can: NONE });
    expect(at({ state: "off", can: START }, "start")).toMatchObject({ state: "starting", can: NONE });
    expect(at({ state: "stopping", step: "saving" }, "start")).toEqual(power({ state: "on", since: NOW + 5 }));
    expect(at({ state: "stopping", step: "going_off", next: "start" }, "stop")).toEqual(power({ state: "stopping", step: "going_off", left: undefined }));
    expect(at({ state: "off", keyOffer: true }, "start_key")).toEqual(power({ state: "off", keyOffer: true }));
  });
});

describe("the copy of the last look", () => {
  it("has the server's power without a program, a session or a file, and reads back as such", () => {
    const now = hub({ state: "off", can: START, programs: [{ name: "MARKED", since: 1 }], waitsFor: ["MARKED"], left: { files: 1, bytes: 1, names: ["MARKED"] }, result: { class: "timeout", message: "MARKED" } });
    app.set({ auth: "signed_in", stale: false, sessionsLoaded: true, status: now, sessions: {}, me: { webSession: { expiresAt: Date.now() + 3_600_000 } } as never });
    const text = lastLook(app.get(), 0, {})!;
    expect(text).not.toContain("MARKED");
    expect(readLastLook(text)!.status.machine.power).toEqual(power({ state: "off", can: START }));
  });
});

describe("Start and send", () => {
  const SID = "ses_1";
  const here = session({ sessionId: SID, cwd: "shop", state: "idle", lease: null });
  let prompts: Array<{ body: { idempotencyKey: string; content: unknown }; keepalive: boolean }>;
  let answer: () => Response | Promise<Response>;
  beforeEach(() => {
    prompts = [];
    answer = () => json(202, { prompt: { promptId: "p1" }, session: here });
    setFetch(async (url, init) => {
      if (!url.endsWith("/prompt")) return apiError(404, "not_found");
      prompts.push({ body: JSON.parse(String(init.body)), keepalive: init.keepalive === true });
      return answer();
    });
    setDraft(SID, "Go on");
  });
  const box = () => boxOf(SID).store.get();
  const done = async () => {};
  const leave = () => window.dispatchEvent(new Event("pagehide"));

  it("unlocks, starts and sends in this order, and keeps the words until the server starts", async () => {
    const steps: string[] = [];
    const step = (name: string) => async () => void steps.push(`${name}: ${box().text}, ${prompts.length}`);
    await startThenSend(here, { unlock: step("unlock"), start: step("start") });
    await flush();
    expect(steps).toEqual(["unlock: Go on, 0", "start: Go on, 0"]);
    expect(prompts).toMatchObject([{ body: { content: [{ type: "text", text: "Go on" }] }, keepalive: true }]);
    expect(box()).toMatchObject({ text: "", out: [{ state: "sent", promptId: "p1", waits: true }] });
    leave();
    expect(prompts).toHaveLength(1);
  });

  it("sends nothing and keeps the words when the unlock or the start is refused", async () => {
    const no = async () => Promise.reject(new Error("no"));
    let started = 0;
    await expect(startThenSend(here, { unlock: no, start: async () => void started++ })).rejects.toThrow("no");
    await expect(startThenSend(here, { unlock: done, start: no })).rejects.toThrow("no");
    leave();
    await flush();
    expect([started, prompts.length, box().text, box().out.length]).toEqual([0, 0, "Go on", 0]);
  });

  it("only starts the server where the box is empty", async () => {
    setDraft(SID, "  ");
    let started = 0;
    await startThenSend(here, { unlock: done, start: async () => void started++ });
    expect([started, prompts.length]).toEqual([1, 0]);
  });

  it("gives the message its place at once, where it says why the hub did not take it, and goes again under the same key", async () => {
    answer = () => apiError(409, "queue_full", { details: { limit: 20 } });
    await startThenSend(here, { unlock: done, start: done });
    await flush();
    expect(box()).toMatchObject({ text: "", out: [{ text: "Go on", state: "failed", problem: "The queue is full (20 messages)." }] });
    answer = () => json(202, { prompt: { promptId: "p1" }, session: here });
    await sendAgain(here, box().out[0]!);
    const keys = prompts.map((p) => p.body.idempotencyKey);
    expect([keys.length, new Set(keys).size]).toEqual([2, 1]);

    setDraft(SID, "Go on");
    await send(here, "Go on");
    expect(prompts[2]!.body.idempotencyKey).not.toBe(keys[0]);
  });

  it("sends the message as the page goes, also where the browser has ended the start's own request before it says so", async () => {
    let end = (_: Error): void => undefined;
    const start = () => new Promise<void>((_, reject) => (end = reject));
    const first = startThenSend(here, { unlock: done, start });
    await flush();
    leave();
    expect(prompts).toMatchObject([{ keepalive: true }]);
    // A browser fails the request, and only then tells the page that it goes.
    const lost = networkError(new TypeError("Failed to fetch"));
    end(lost);
    await expect(first).rejects.toBe(lost);
    leave();
    // The page is back: the same words are the same message, and others are another one.
    await send(here, "Go on");
    expect(new Set(prompts.map((p) => p.body.idempotencyKey)).size).toBe(1);
    expect(prompts).toHaveLength(3);
    setDraft(SID, "Go on");
    const second = startThenSend(here, { unlock: done, start });
    await flush();
    leave();
    end(lost);
    await expect(second).rejects.toBe(lost);
    setDraft(SID, "Something else");
    await startThenSend(here, { unlock: done, start: done });
    await flush();
    expect(new Set(prompts.map((p) => p.body.idempotencyKey)).size).toBe(3);
  });
});
