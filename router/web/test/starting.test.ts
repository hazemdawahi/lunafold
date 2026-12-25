import { describe, expect, it } from "vitest";
import type { PromptContentBlock, SessionRequest, SessionSummary, TrustCard } from "../src/contract.ts";
import { ApiError } from "../src/api/errors.ts";
import { StepUpCancelled } from "../src/auth/stepUp.ts";
import { LONG_AFTER, READ_EVERY_MS, READ_FIRST_MS, READ_LONG_MS, Starter, startProblem, startRequest, type StartRequest } from "../src/state/starting.ts";
import { NS, session } from "./helpers/hub.ts";
import { FakeTimers, flush } from "./helpers/timers.ts";

// The start of a session (src/state/starting.ts, files-api.md §10.3): from the tap to the session, with the hub's push
// and the reads behind it, the owner's Cancel, a folder that waits for his trust (D-344), and what does not arrive.

const card = (listedAt = 1): TrustCard => ({ spaceId: NS, cwd: "shop", listedAt, groups: [{ group: "hooks", count: 1, names: ["SessionStart"] }], changes: [] });
let clock = 10;
const request = (patch: Partial<SessionRequest> = {}): SessionRequest => ({ requestId: "req_1", state: "pending", sessionId: null, error: null, pausedReason: null, updatedAt: ++clock, ...patch }) as unknown as SessionRequest;
const waitsForTrust = (listedAt = 1, patch: Partial<SessionRequest> = {}) => request({ pausedReason: "trust_needed", trust: card(listedAt), ...patch });
const made = (sessionId: string, createdFrom: string): SessionSummary => session({ sessionId, createdFrom } as never);
const BODY: StartRequest = startRequest({ agent: "claude", spaceId: NS, cwd: "shop", prompt: null, mode: "default" });
const gone = () => new ApiError(0, { code: "unavailable", retryable: true });

/** A hub in this test's hands: every call waits for its answer, and what it pushes comes from `push`. */
function hub(asked: SessionRequest | null = null) {
  const timers = new FakeTimers();
  const calls: Array<{ call: string; with: unknown[]; answer: (r: SessionRequest) => Promise<void>; refuse: (e: unknown) => Promise<void> }> = [];
  const left: string[] = [];
  const lost: string[] = [];
  let pushed = { sessions: {}, requests: [] } as Parameters<Parameters<ConstructorParameters<typeof Starter>[0]["watch"]>[0]>[0];
  const watchers = new Set<(s: typeof pushed) => void>();
  const ask = (call: string) => (...args: unknown[]) =>
    new Promise<SessionRequest>((resolve, reject) => {
      calls.push({ call, with: args, answer: async (r) => (resolve(r), flush()), refuse: async (e) => (reject(e), flush()) });
    });
  const starter = new Starter(
    {
      create: ask("create"),
      read: ask("read"),
      cancel: ask("cancel"),
      trust: ask("trust"),
      leave: (id) => void left.push(id),
      lost: (problem) => void lost.push(problem),
      pushed: () => pushed,
      watch: (fn) => (watchers.add(fn), () => watchers.delete(fn)),
      setTimeout: timers.setTimeout,
      clearTimeout: timers.clearTimeout,
    },
    asked,
  );
  return {
    starter,
    timers,
    calls,
    left,
    lost,
    watchers,
    now: () => starter.store.get().now,
    last: () => calls.at(-1)!,
    said: () => calls.map((c) => c.call),
    push: (p: { sessions?: SessionSummary[]; requests?: SessionRequest[] }) => {
      pushed = { sessions: p.sessions ? Object.fromEntries(p.sessions.map((s) => [s.sessionId, s])) : pushed.sessions, requests: p.requests ?? pushed.requests };
      for (const fn of [...watchers]) fn(pushed);
    },
  };
}

describe("a start", () => {
  it("shows at the tap, before the hub has answered, and opens the session as soon as the hub's list has it", async () => {
    const h = hub();
    void h.starter.start(BODY);
    expect(h.now()).toEqual({ step: "waiting", request: null, problem: null });
    expect(h.last().with[0]).toMatchObject({ ...BODY, idempotencyKey: expect.any(String) });
    await h.last().answer(request());
    expect(h.now()).toMatchObject({ step: "waiting", request: { requestId: "req_1" } });
    h.push({ sessions: [made("other", "req_2")] });
    expect(h.now().step).toBe("waiting");
    h.push({ sessions: [made("mine", "req_1")] });
    expect(h.now()).toEqual({ step: "created", sessionId: "mine" });
    // Nothing asks any more.
    expect([h.timers.pending, h.watchers.size, h.said()]).toEqual([0, 0, ["create"]]);
  });

  it("opens the session that the list had before the hub's answer came", async () => {
    const h = hub();
    void h.starter.start(BODY);
    h.push({ sessions: [made("mine", "req_1")] });
    await h.last().answer(request());
    expect(h.now()).toEqual({ step: "created", sessionId: "mine" });
    expect([h.timers.pending, h.watchers.size]).toEqual([0, 0]);
  });

  it("reads the request too, for a page whose live connection is gone, and a read that is lost does not end the wait", async () => {
    const h = hub();
    void h.starter.start(BODY);
    await h.last().answer(request());
    expect(h.timers.nextDelay()).toBe(READ_FIRST_MS);
    h.timers.advance(READ_FIRST_MS);
    await h.last().refuse(gone());
    expect(h.now().step).toBe("waiting");
    expect(h.timers.nextDelay()).toBe(READ_EVERY_MS);
    h.timers.advance(READ_EVERY_MS);
    await h.last().answer(request({ state: "created", sessionId: "mine" }));
    expect(h.now()).toEqual({ step: "created", sessionId: "mine" });
    expect(h.said()).toEqual(["create", "read", "read"]);
  });

  it("asks less often once it waits for long, and has one read on its way at most", async () => {
    const h = hub();
    void h.starter.start(BODY);
    await h.last().answer(request());
    for (let i = 0; i < 31; i++) {
      h.timers.advance(READ_LONG_MS);
      expect(h.timers.pending).toBe(0);
      await h.last().answer(request({ pausedReason: "laptop_away" }));
    }
    expect(h.timers.nextDelay()).toBe(READ_LONG_MS);
    expect(h.now()).toMatchObject({ step: "waiting", request: { pausedReason: "laptop_away" } });
  });

  it("gives the form back with one line when the hub says no, and says what a machine could not do", async () => {
    const h = hub();
    void h.starter.start(BODY);
    await h.last().refuse(new ApiError(404, { code: "not_found" }));
    expect(h.now()).toEqual({ step: "form", problem: "“shop” is not a folder any more. Pick another one." });
    void h.starter.start(BODY);
    await h.last().answer(request());
    h.timers.advance(READ_FIRST_MS);
    await h.last().answer(request({ state: "failed" }));
    expect(h.now()).toEqual({ step: "form", problem: "Not started. The machine could not make the session." });
    // The owner has read why: a hub that keeps it for Home lets go of it. One that does not says no, and nothing follows.
    expect([h.last().call, h.last().with]).toEqual(["cancel", ["req_1"]]);
    await h.last().refuse(new ApiError(409, { code: "invalid_state" }));
    expect(h.now()).toEqual({ step: "form", problem: "Not started. The machine could not make the session." });
    // The hub's own no to a read ends the wait as well.
    void h.starter.start(BODY);
    await h.last().answer(request());
    h.timers.advance(READ_FIRST_MS);
    await h.last().refuse(new ApiError(404, { code: "not_found" }));
    expect(h.now()).toMatchObject({ step: "form", problem: expect.stringMatching(/^Not started\. /) });
  });

  it("sends a start whose answer was lost under the same key, and any other start under a new one", async () => {
    const h = hub();
    const key = () => (h.last().with[0] as { idempotencyKey: string }).idempotencyKey;
    void h.starter.start(BODY);
    const first = key();
    await h.last().refuse(gone());
    expect(h.now()).toMatchObject({ step: "form", problem: expect.stringMatching(/^Not started\. /) });
    void h.starter.start(BODY);
    expect(key()).toBe(first);
    await h.last().refuse(gone());
    void h.starter.start({ ...BODY, cwd: "lunafold" });
    expect(key()).not.toBe(first);
    // One that the hub had is over: the same words again are another session.
    const second = key();
    await h.last().answer(request());
    void h.starter.cancel();
    await h.last().answer(request({ state: "cancelled" }));
    void h.starter.start({ ...BODY, cwd: "lunafold" });
    expect(key()).not.toBe(second);
  });

  it("goes back without a word when the owner says no to the unlock himself", async () => {
    const h = hub();
    await h.starter.start(BODY, { run: async () => Promise.reject(new StepUpCancelled()) });
    expect(h.now()).toEqual({ step: "form", problem: null });
    expect(h.said()).toEqual([]);
  });
});

describe("photos and files that go along", () => {
  const PROMPT: PromptContentBlock[] = [{ type: "image", mimeType: "image/png", data: "", uri: `lunafold-blob:${"a".repeat(64)}` }, { type: "text", text: "Fix this" }];
  /** The upload in this test's hands. */
  function along() {
    let arrive: (p: PromptContentBlock[]) => void = () => undefined;
    let fail: (e: Error) => void = () => undefined;
    const made: number[] = [];
    const prompt = { of: "a1", make: () => (made.push(1), new Promise<PromptContentBlock[]>((resolve, reject) => ((arrive = resolve), (fail = reject)))) };
    return { prompt, made, arrive: async () => (arrive(PROMPT), flush()), fail: async (e: Error) => (fail(e), flush()) };
  }

  it("are waited for on the page of the session, and then the hub is asked with the whole prompt", async () => {
    const h = hub();
    const a = along();
    void h.starter.start(BODY, { prompt: a.prompt });
    expect(h.now()).toEqual({ step: "waiting", request: null, problem: null });
    expect(h.said()).toEqual([]);
    await a.arrive();
    expect(h.last().with[0]).toMatchObject({ ...BODY, prompt: PROMPT });
  });

  it("are not put up twice: the same start again, or on another machine, has the same prompt", async () => {
    const h = hub();
    const a = along();
    void h.starter.start(BODY, { prompt: a.prompt });
    await a.arrive();
    const first = h.last().with[0] as { idempotencyKey: string };
    await h.last().refuse(gone());
    void h.starter.start(BODY, { prompt: a.prompt });
    await flush();
    expect(h.last().with[0]).toEqual(first);
    await h.last().answer(request({ pausedReason: "machine_start_failed" }));
    void h.starter.startOn("dev_2");
    await h.last().answer(request({ state: "cancelled" }));
    expect(h.last().with[0]).toMatchObject({ prompt: PROMPT, deviceId: "dev_2" });
    expect(a.made).toHaveLength(1);
    // Another file is another start.
    await h.last().refuse(gone());
    void h.starter.start(BODY, { prompt: { ...a.prompt, of: "a1,a2" } });
    await a.arrive();
    expect((h.last().with[0] as typeof first).idempotencyKey).not.toBe(first.idempotencyKey);
  });

  it("that do not arrive give the form back, and a start that he takes back meanwhile asks the hub for nothing", async () => {
    const h = hub();
    const a = along();
    void h.starter.start(BODY, { prompt: a.prompt });
    await a.fail(new Error("photo.png did not arrive."));
    expect(h.now()).toEqual({ step: "form", problem: "Not started. photo.png did not arrive." });
    void h.starter.start(BODY, { prompt: a.prompt });
    expect(await h.starter.cancel()).toBe(true);
    await a.arrive();
    expect([h.now(), h.said()]).toEqual([{ step: "form", problem: null }, []]);
  });
});

describe("the owner's Cancel", () => {
  it("takes the request back at the hub, once, and the form is there again", async () => {
    const h = hub();
    void h.starter.start(BODY);
    await h.last().answer(request());
    const done = h.starter.cancel();
    expect([h.last().call, h.last().with]).toEqual(["cancel", ["req_1"]]);
    await h.last().answer(request({ state: "cancelled" }));
    expect(await done).toBe(true);
    expect(h.now()).toEqual({ step: "form", problem: null });
    expect([h.timers.pending, h.watchers.size]).toEqual([0, 0]);
    // The session of a request that was taken back opens nothing.
    h.push({ sessions: [made("mine", "req_1")] });
    expect(h.now().step).toBe("form");
  });

  it("counts before the hub has answered: what it makes then is taken back", async () => {
    const h = hub();
    void h.starter.start(BODY);
    const create = h.last();
    expect(await h.starter.cancel()).toBe(true);
    expect(h.now()).toEqual({ step: "form", problem: null });
    await create.answer(request());
    expect([h.last().call, h.last().with]).toEqual(["cancel", ["req_1"]]);
    expect(h.now().step).toBe("form");
  });

  it("that comes too late says so, and the wait goes on", async () => {
    const h = hub();
    void h.starter.start(BODY);
    await h.last().answer(request());
    const done = h.starter.cancel();
    await h.last().refuse(new ApiError(409, { code: "invalid_state" }));
    expect(await done).toBe(false);
    expect(h.now()).toMatchObject({ step: "waiting", problem: "The session is starting already." });
    h.push({ sessions: [made("mine", "req_1")] });
    expect(h.now().step).toBe("created");
  });

  it("on another screen gives the form back here too", async () => {
    const h = hub();
    void h.starter.start(BODY);
    await h.last().answer(request());
    h.timers.advance(READ_FIRST_MS);
    await h.last().answer(request({ state: "cancelled" }));
    expect(h.now()).toEqual({ step: "form", problem: null });
  });
});

describe("a start that its machine holds up", () => {
  it("goes to another one with one tap: the request is taken back and made anew, with its words", async () => {
    const h = hub();
    void h.starter.start(BODY);
    const first = h.last().with[0] as { idempotencyKey: string };
    await h.last().answer(request({ pausedReason: "machine_start_failed" }));
    void h.starter.startOn("dev_2");
    await h.last().answer(request({ state: "cancelled" }));
    expect(h.last().call).toBe("create");
    const second = h.last().with[0] as { idempotencyKey: string };
    expect(second).toMatchObject({ ...BODY, deviceId: "dev_2" });
    expect(second.idempotencyKey).not.toBe(first.idempotencyKey);
    // He never sees the form between the two.
    expect(h.now()).toEqual({ step: "waiting", request: null, problem: null });
    await h.last().answer(request({ requestId: "req_2" }));
    h.push({ sessions: [made("old", "req_1"), made("new", "req_2")] });
    expect(h.now()).toEqual({ step: "created", sessionId: "new" });
  });

  it("stays where it is when the hub does not take it back", async () => {
    const h = hub();
    void h.starter.start(BODY);
    await h.last().answer(request({ pausedReason: "machine_start_failed" }));
    void h.starter.startOn("dev_2");
    await h.last().refuse(gone());
    expect(h.said()).toEqual(["create", "cancel"]);
    expect(h.now()).toMatchObject({ step: "waiting", request: { requestId: "req_1" }, problem: expect.stringMatching(/^Not cancelled\. /) });
  });
});

describe("a folder with commands of its own", () => {
  it("asks before anything starts; the answer names the list that was read", async () => {
    const h = hub();
    void h.starter.start(BODY);
    await h.last().answer(waitsForTrust(7));
    expect(h.now()).toMatchObject({ step: "trust", card: { listedAt: 7 } });
    void h.starter.trust(7);
    expect([h.last().call, h.last().with]).toEqual(["trust", ["req_1", 7]]);
    await h.last().answer(request());
    expect(h.now().step).toBe("waiting");
    h.push({ sessions: [made("mine", "req_1")] });
    expect(h.now()).toEqual({ step: "created", sessionId: "mine" });
  });

  it("shows another list as soon as the hub has one, from its push or from a read, never an older one", async () => {
    const h = hub();
    void h.starter.start(BODY);
    await h.last().answer(request());
    h.push({ requests: [waitsForTrust(1)] });
    expect(h.now()).toMatchObject({ step: "trust", card: { listedAt: 1 } });
    const older = waitsForTrust(0, { updatedAt: 1 });
    h.push({ requests: [older] });
    expect(h.now()).toMatchObject({ card: { listedAt: 1 } });
    h.push({ requests: [waitsForTrust(2)] });
    expect(h.now()).toMatchObject({ card: { listedAt: 2 } });
    void h.starter.read();
    await h.last().answer(waitsForTrust(3));
    expect(h.now()).toMatchObject({ card: { listedAt: 3 } });
  });

  it("goes on by itself when another screen has answered", async () => {
    const h = hub(waitsForTrust(1));
    expect(h.now().step).toBe("trust");
    h.push({ requests: [waitsForTrust(1)] });
    expect(h.said()).toEqual([]);
    h.push({ requests: [] });
    expect(h.said()).toEqual(["read"]);
    await h.last().answer(request());
    expect(h.now().step).toBe("waiting");
    // Said once: the list without it asks nothing more.
    h.push({ requests: [] });
    expect(h.said()).toEqual(["read"]);
  });

  it("Not now takes the start back and trusts nothing", async () => {
    const h = hub();
    void h.starter.start(BODY);
    await h.last().answer(waitsForTrust());
    void h.starter.cancel();
    await h.last().answer(request({ state: "cancelled" }));
    expect(h.now()).toEqual({ step: "form", problem: null });
    expect(h.said()).toEqual(["create", "cancel"]);
  });
});

describe("a page that is left during the start", () => {
  it("leaves the start going, also while the hub is still answering: nothing is taken back", async () => {
    const h = hub();
    void h.starter.start(BODY);
    h.starter.leave();
    await h.last().answer(request());
    expect(h.left).toEqual(["req_1"]);
    h.push({ sessions: [made("mine", "req_1")] });
    expect(h.now()).toEqual({ step: "created", sessionId: "mine" });
    expect([h.timers.pending, h.watchers.size, h.said(), h.lost]).toEqual([0, 0, ["create"], []]);
  });

  it("is told of a start that fails then: nothing else would say it", async () => {
    const h = hub();
    void h.starter.start(BODY);
    await h.last().answer(request());
    h.starter.leave();
    expect(h.left).toEqual(["req_1"]);
    h.timers.advance(READ_FIRST_MS);
    await h.last().answer(request({ state: "failed" }));
    expect(h.lost).toEqual(["Not started. The machine could not make the session."]);
    // A line that goes by itself is easily missed: a hub that keeps it for Home still does.
    expect(h.said()).toEqual(["create", "read"]);
    // So is one that the hub never took.
    const other = hub();
    void other.starter.start(BODY);
    other.starter.leave();
    await other.last().refuse(gone());
    expect(other.lost).toEqual([expect.stringMatching(/^Not started\. /)]);
  });

  it("gets its folder's question from the app, which opens it by itself; here nothing asks any more", async () => {
    const h = hub();
    void h.starter.start(BODY);
    await h.last().answer(request());
    h.starter.leave();
    h.timers.advance(READ_FIRST_MS);
    await h.last().answer(waitsForTrust());
    expect([h.timers.pending, h.watchers.size, h.left, h.lost]).toEqual([0, 0, ["req_1"], []]);
  });

  it("is not followed for ever: a machine may be away for days", async () => {
    const h = hub();
    void h.starter.start(BODY);
    await h.last().answer(request({ pausedReason: "laptop_away" }));
    h.starter.leave();
    for (let i = 0; i < LONG_AFTER; i++) {
      h.timers.advance(READ_LONG_MS);
      await h.last().answer(request({ pausedReason: "laptop_away" }));
    }
    expect([h.timers.pending, h.watchers.size, h.lost]).toEqual([0, 0, []]);
  });

  it("does not open the question again that he closed himself", async () => {
    const h = hub();
    void h.starter.start(BODY);
    await h.last().answer(waitsForTrust());
    h.starter.leave();
    expect([h.left, h.timers.pending, h.watchers.size]).toEqual([[], 0, 0]);
  });
});

describe("the words and the request", () => {
  const no = (code: string, details: Record<string, unknown> = {}) => startProblem(new ApiError(422, { code, details }), "shop");

  it("say in one line why a session did not start, and what to do", () => {
    expect(no("invalid_request", { field: "deviceId", reason: "unknown" })).toBe("This machine is gone. Pick another one.");
    expect(no("invalid_request", { field: "agent" })).toBe("This agent is not signed in on your machines any more.");
    expect(no("invalid_request", { field: "cwd" })).toBe("“shop” is not a folder any more. Pick another one.");
    expect(no("parent_not_dir")).toBe("“shop” is not a folder any more. Pick another one.");
    expect(no("laptop_not_present")).toBe("This machine cannot take a session now. Pick another one.");
    expect(no("machine_unavailable")).toBe("This machine cannot take a session now. Pick another one.");
    expect(startProblem(gone(), "shop")).toMatch(/^Not started\. /);
    // The page knows which agent he picked.
    expect(startProblem(new ApiError(422, { code: "invalid_request", details: { field: "agent" } } as never), "shop", "Goose")).toBe("Goose is not signed in on your machines any more.");
  });

  it("leave out what the hub does not take or the owner did not pick", () => {
    expect(BODY).toEqual({ agent: "claude", spaceId: NS, cwd: "shop", prompt: null, agentModeId: "default" });
    expect(startRequest({ agent: "codex", spaceId: NS, cwd: "", prompt: [{ type: "text", text: "Hi" }], mode: "plan", deviceId: "dev_2", modelId: "large" })).toEqual({
      agent: "codex",
      spaceId: NS,
      cwd: "",
      prompt: [{ type: "text", text: "Hi" }],
      agentModeId: "plan",
      deviceId: "dev_2",
      modelId: "large",
    });
  });
});
