// @vitest-environment happy-dom
import "fake-indexeddb/auto";
import { IDBFactory } from "fake-indexeddb";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { D, type AcpPermissionOption, type SessionSummary } from "../src/contract.ts";
import type { Tap } from "../src/lib/tapsDb.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { byId, session } from "./helpers/hub.ts";

// A tap arrives, once (src/state/sending.ts, contracts/files-api.md §10.8): in a tunnel, over a page that was closed, from
// two tabs, and never after a sign-out or its time. A page here is its own copy of the app's modules over one browser
// database; the hub counts what it takes.

const SID = "ses_1";
const ALLOW: AcpPermissionOption = { optionId: "allow_once", name: "Allow", kind: "allow_once" };
const MINUTE = 60_000;

/** The hub's side: what it has taken, and how its line is. "lost": it takes a request, and its answer never arrives. */
const hub = {
  line: "there" as "there" | "away" | "lost",
  tries: [] as Array<{ path: string; body: Record<string, unknown>; keepalive: boolean }>,
  taken: [] as string[],
  refuse: null as (() => Response | Promise<Response>) | null,
  /** The answers that counted, by their path. */
  counted: {} as Record<string, unknown>,
  /** What it says of the session beside what follows from `taken`. */
  now: {} as Partial<SessionSummary>,
  queue: [] as Array<{ promptId: string; content: unknown }>,
  /** The words of the owner in the conversation, and when they came. */
  said: [] as Array<{ text: string; ts: number }>,
};
/** What a page of the conversation holds in this hub. */
const PAGE = 2;

function records(query: URLSearchParams): Response {
  const all = hub.said.map(({ text, ts }, i) => ({ v: 1, seq: i + 1, eventKey: `k${i}`, ts, type: "turn.started", data: { turnId: `trn_${i}`, promptId: `prm_${i}`, source: "viewer", prompt: [{ type: "text", text }] } }));
  const older = all.filter((e) => e.seq < Number(query.get("beforeSeq") ?? Infinity));
  const events = older.slice(-PAGE);
  return json(200, { events, firstSeq: events[0]?.seq ?? 0, lastSeq: events.at(-1)?.seq ?? 0, hasMoreBefore: older.length > PAGE, hasMoreAfter: false });
}

async function handle(input: string, init: RequestInit): Promise<Response> {
  const [path = "", query] = input.replace("/v1/sessions/", "").split("?");
  if (init.method !== "POST" && hub.line === "there" && path.endsWith("/events")) return records(new URLSearchParams(query));
  if (init.method !== "POST") return hub.line === "there" ? json(200, { ...summary(hub.taken.length > 0 ? { pendingInputs: 0, state: "running" } : {}), ...hub.now, queue: hub.queue, permissions: [], elicitations: [], currentTurn: null }) : Promise.reject(new TypeError("network"));
  const body = JSON.parse(String(init.body)) as Record<string, unknown>;
  hub.tries.push({ path, body, keepalive: init.keepalive === true });
  if (hub.line === "away") throw new TypeError("network");
  if (hub.refuse) return hub.refuse();
  const once = path.endsWith("/prompt") ? String(body.idempotencyKey) : path;
  const known = hub.taken.includes(once);
  if (!known) {
    hub.taken.push(once);
    hub.counted[path] = body;
  }
  if (hub.line === "lost") throw new TypeError("network");
  if (path.endsWith("/prompt")) return json(202, { prompt: { promptId: `prm_${once}` }, position: 0 });
  if (path.endsWith("/cancel")) return json(200, { sent: true });
  return known ? apiError(409, "already_resolved", { details: { same: JSON.stringify(hub.counted[path]) === JSON.stringify(body) } }) : json(200, { resolved: true });
}

const summary = (patch: Partial<SessionSummary> = {}) => session({ sessionId: SID, state: "awaiting_permission", pendingInputs: 1, updatedAt: 5, ...patch });
const never = () => new Promise<never>(() => undefined);

const pages: Array<{ close(): Promise<void> }> = [];

/** A page of the browser, signed in unless it is told otherwise. `close` ends it as a browser does: nothing of it runs on. */
async function openPage({ began = 1 }: { began?: number } = {}) {
  vi.resetModules();
  const alive = { now: true };
  vi.doMock("../src/lib/tapsDb.ts", async (load) => {
    const { tapsDb } = await load<typeof import("../src/lib/tapsDb.ts")>();
    return { tapsDb: { all: () => (alive.now ? tapsDb.all() : never()), change: (...a: Parameters<typeof tapsDb.change>) => (alive.now ? tapsDb.change(...a) : never()), clear: () => (alive.now ? tapsDb.clear() : never()) } };
  });
  const http = await import("../src/api/http.ts");
  http.setFetch((input, init) => (alive.now ? handle(input, init) : never()));
  const [state, sending, answers, outbox, actions, ways, step, db] = await Promise.all([import("../src/state/app.ts"), import("../src/state/sending.ts"), import("../src/state/answers.ts"), import("../src/state/outbox.ts"), import("../src/state/sessionActions.ts"), import("../src/state/onWay.ts"), import("../src/auth/stepUp.ts"), import("../src/lib/tapsDb.ts")]);
  const { app } = state;
  sending.installSending();
  app.set({ sessions: byId(summary()), sessionsLoaded: true });
  app.set({ auth: "signed_in", me: { webSession: { createdAt: began } } as never });
  const page = {
    ...answers,
    ...outbox,
    ...actions,
    ...ways,
    ...step,
    app,
    db: db.tapsDb,
    signedOut: state.signedOut,
    lookAgain: sending.lookAgain,
    toasts: () => app.get().toasts.map((t) => t.text),
    allow: (requestId = "per_1", option = ALLOW) => answers.answerWith(() => answers.takeRequest(SID, requestId), (went) => answers.answerPermission(SID, requestId, option, { where: "cloud" }, went)),
    /** The hub's news of the session. */
    hears: (patch: Partial<SessionSummary>) => app.set({ sessions: byId(ways.withoutAnswered(summary(patch))) }),
    close: () => {
      window.dispatchEvent(new Event("pagehide"));
      return settle().then(() => void (alive.now = false));
    },
  };
  pages.push(page);
  await settle();
  return page;
}

type Open = Awaited<ReturnType<typeof openPage>>;

/** Lets promises and the browser's database run; no time goes by. */
async function settle(): Promise<void> {
  for (let i = 0; i < 40; i++) await new Promise((r) => setImmediate(r));
}
const after = async (ms: number) => {
  await vi.advanceTimersByTimeAsync(ms);
  await settle();
};
const online = async () => {
  hub.line = "there";
  window.dispatchEvent(new Event("online"));
  await settle();
};
const kept = (p: Open): Promise<Tap[]> => p.db.all();
/** The pages' connections to the browser's database. */
let connections: IDBDatabase[] = [];
/** iOS ends them under an app that nobody sees. */
const browserEndsTheDatabase = () => connections.splice(0).forEach((c) => c.close());

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval", "Date"], now: 1_797_431_405_000 });
  connections = [];
  const factory = new IDBFactory();
  const open = factory.open.bind(factory);
  factory.open = (...a) => {
    const req = open(...a);
    req.addEventListener("success", () => connections.push(req.result));
    return req;
  };
  globalThis.indexedDB = factory;
  Object.assign(hub, { line: "there", tries: [], taken: [], refuse: null, counted: {}, now: {}, queue: [], said: [] });
});
afterEach(async () => {
  for (const p of pages.splice(0)) await p.close();
  vi.doUnmock("../src/lib/tapsDb.ts");
  vi.useRealTimers();
});

describe("an answer", () => {
  it("that never reached the hub is sent again by itself when the connection is back", async () => {
    const p = await openPage();
    hub.line = "away";
    const done = p.allow();
    await after(3000);
    expect((await kept(p)).map((t) => [t.id, t.sessionId, t.answer])).toEqual([["per_1", SID, { optionId: "allow_once" }]]);
    await online();
    expect(await done).toBe(true);
    expect(hub.taken).toEqual([`${SID}/permissions/per_1`]);
    expect(p.toasts()).toEqual([]);
    expect(await kept(p)).toEqual([]);
    // Nothing goes on after it.
    const { length } = hub.tries;
    await after(MINUTE);
    expect(hub.tries).toHaveLength(length);
  });

  it("whose own answer was lost counts: the repeat is no error, and the question does not come back", async () => {
    const p = await openPage();
    hub.line = "lost";
    const done = p.allow();
    await after(0);
    expect(hub.taken).toHaveLength(1);
    await online();
    expect(await done).toBe(true);
    expect(hub.tries.length).toBeGreaterThan(1);
    expect(p.toasts()).toEqual([]);
    expect(p.app.get().sessions[SID]).toMatchObject({ pendingInputs: 0, state: "running" });
  });

  it("says that it is on its way only when that takes long, and a second tap sends nothing", async () => {
    const p = await openPage();
    hub.line = "away";
    const done = p.allow();
    await after(D.webSlowAfterMs - 1);
    expect(p.onWay.get().byId.per_1).toMatchObject({ went: true, shown: false, name: "Allow" });
    await after(1);
    expect(p.onWay.get().byId.per_1).toMatchObject({ went: true, shown: true });
    const { length } = hub.tries;
    expect(await p.allow()).toBe(false);
    expect(hub.tries).toHaveLength(length);
    expect(p.toasts()).toEqual([]);
    await online();
    expect(await done).toBe(true);
    expect(p.onWay.get().byId).toEqual({});
  });

  it("stays on its card while the hub is known to be away, and the hub's older news do not bring back one that went", async () => {
    const p = await openPage();
    p.app.set({ conn: { kind: "waiting", retryAt: 0, attempt: 1, lastCode: null } });
    hub.line = "away";
    const done = p.allow();
    await settle();
    expect(p.onWay.get().byId.per_1).toMatchObject({ went: false, shown: true });
    expect(p.app.get().sessions[SID]!.pendingInputs).toBe(1);
    expect(p.withoutAnswered(summary())).toMatchObject({ pendingInputs: 1 });
    await online();
    expect(await done).toBe(true);
    expect(p.app.get().sessions[SID]!.pendingInputs).toBe(0);
    // One that went with the tap.
    p.app.set({ conn: { kind: "idle" }, sessions: byId(summary()) });
    hub.line = "away";
    void p.allow("per_2");
    await settle();
    expect(p.withoutAnswered(summary())).toMatchObject({ pendingInputs: 0, state: "running" });
    expect(p.withoutAnswered(summary({ pendingInputs: 2 }))).toMatchObject({ pendingInputs: 1, state: "awaiting_permission" });
  });

  it("is still sent after 14:59, and not after 15:01: then its card asks again without a word", async () => {
    for (const [ms, sent] of [[14 * MINUTE + 59_000, true], [15 * MINUTE + 1000, false]] as const) {
      const p = await openPage();
      Object.assign(hub, { line: "away", tries: [], taken: [] });
      void p.allow();
      await settle();
      await p.close();
      vi.setSystemTime(Date.now() + ms);
      hub.line = "there";
      const next = await openPage();
      await after(0);
      expect(hub.taken).toHaveLength(sent ? 1 : 0);
      expect(next.toasts()).toEqual([]);
      expect(next.onWay.get().byId).toEqual({});
      expect(await kept(next)).toEqual([]);
      if (!sent) expect(next.app.get().sessions[SID]!.pendingInputs).toBe(1);
    }
    // The same in a page that stays open.
    const p = await openPage();
    Object.assign(hub, { line: "away", tries: [], taken: [] });
    const done = p.allow();
    await after(15 * MINUTE + 1000);
    expect(await done).toBe(false);
    expect(p.app.get().sessions[SID]!.pendingInputs).toBe(1);
    expect(p.toasts()).toEqual([]);
    expect(await kept(p)).toEqual([]);
  });

  it("never opens the unlock by itself: the card asks again", async () => {
    const p = await openPage();
    hub.line = "away";
    const done = p.allow();
    await settle();
    hub.refuse = () => apiError(403, "step_up_required");
    await online();
    expect(await done).toBe(false);
    expect(p.stepUpState.get().request).toBeNull();
    expect(p.toasts()).toEqual([]);
    expect(await kept(p)).toEqual([]);
  });

  it("with the owner's own words is in no browser, and is sent as long as the page is open", async () => {
    const p = await openPage();
    hub.line = "away";
    const done = p.answerQuestion(SID, "elc_1", { action: "accept", content: { password: "s3cret" } }, { typed: true });
    await settle();
    expect(await kept(p)).toEqual([]);
    await online();
    await done;
    expect(hub.taken).toEqual([`${SID}/elicitations/elc_1`]);
  });

  it("that finds another one says so, and only then", async () => {
    const p = await openPage();
    hub.line = "away";
    const done = p.allow();
    await after(3000);
    hub.taken.push(`${SID}/permissions/per_1`);
    hub.counted[`${SID}/permissions/per_1`] = { outcome: { outcome: "selected", optionId: "reject_once" } };
    await online();
    expect(await done).toBe(true);
    expect(p.toasts()).toEqual(["This request was already answered."]);
    // A hub from before this does not say whose answer it was.
    Object.assign(hub, { line: "away", taken: [], refuse: null });
    const other = p.allow("per_2");
    await after(3000);
    hub.refuse = () => apiError(409, "already_resolved");
    await online();
    expect(await other).toBe(true);
    expect(p.toasts()).toHaveLength(1);
  });

  it("that the browser itself sent a second time is his own", async () => {
    const p = await openPage();
    // The connection died under the request, and the browser repeated it: all that the page hears is about the second one.
    hub.taken.push(`${SID}/permissions/per_1`);
    hub.counted[`${SID}/permissions/per_1`] = { outcome: { outcome: "selected", optionId: "allow_once" } };
    expect(await p.allow()).toBe(true);
    expect([p.toasts(), hub.tries.length]).toEqual([[], 1]);
  });

  it("given in two tabs is the one that he gave last", async () => {
    const [one, two] = [await openPage(), await openPage()];
    hub.line = "away";
    const yes = one.allow();
    await after(1000);
    const no = two.allow("per_1", { optionId: "reject_once", name: "Reject", kind: "reject_once" });
    await after(1000);
    await online();
    await after(D.webRequestTimeoutMs);
    expect([await yes, await no]).toEqual([true, true]);
    expect(Object.values(hub.counted)).toEqual([{ outcome: { outcome: "selected", optionId: "reject_once" } }]);
    expect([...one.toasts(), ...two.toasts()]).toEqual([]);
    expect(await kept(one)).toEqual([]);
  });

  it("that another tab has sent is soon no longer on its way here", async () => {
    const one = await openPage();
    let taken!: () => void;
    hub.refuse = () => new Promise((resolve) => (taken = () => resolve(json(200, { resolved: true }))));
    void one.allow();
    await settle();
    const two = await openPage();
    await after(D.webSlowAfterMs);
    expect(Object.keys(two.onWay.get().byId)).toEqual(["per_1"]);
    taken();
    await settle();
    await after(D.webTapWaitMinMs);
    expect(two.onWay.get().byId).toEqual({});
    expect(hub.tries).toHaveLength(1);
  });

  it("does not hide the other question of its session", async () => {
    const p = await openPage();
    p.app.set({ sessions: byId(summary({ pendingInputs: 2 })) });
    let answers!: (r: Response) => void;
    hub.refuse = () => new Promise((r) => (answers = r));
    const first = p.allow("per_1");
    await settle();
    // The hub has it, and its news of that is here before its answer: the page cannot know which one waits there.
    p.hears({ pendingInputs: 1 });
    expect(p.app.get().sessions[SID]).toMatchObject({ pendingInputs: 0, state: "running" });
    hub.now = { pendingInputs: 1, updatedAt: 6 };
    answers(json(200, { resolved: true }));
    await first;
    await settle();
    expect(p.app.get().sessions[SID]).toMatchObject({ pendingInputs: 1, state: "awaiting_permission" });
    // Once nothing waited there, whatever waits is a new one.
    const second = p.allow("per_2");
    await settle();
    p.hears({ pendingInputs: 0, state: "running" });
    p.hears({ pendingInputs: 1 });
    expect(p.app.get().sessions[SID]).toMatchObject({ pendingInputs: 1, state: "awaiting_permission" });
    answers(json(200, { resolved: true }));
    expect(await second).toBe(true);
  });

  it("that the hub refuses says so once, and is not sent again", async () => {
    const p = await openPage();
    hub.refuse = () => apiError(403, "forbidden", { message: "Not allowed." });
    expect(await p.allow()).toBe(false);
    expect(p.toasts()).toEqual([expect.stringMatching(/^Not answered\. /)]);
    await after(MINUTE);
    expect(hub.tries).toHaveLength(1);
    expect(await kept(p)).toEqual([]);
  });
});

const say = (p: Open, text = "deploy to staging") => p.send(p.app.get().sessions[SID]!, text);
const out = (p: Open) => p.boxOf(SID).store.get().out.map((o) => [o.text, o.state]);

describe("a message", () => {
  it("goes out from the next page after this one was closed, under the same key, and once", async () => {
    const p = await openPage();
    hub.line = "lost";
    void say(p);
    await settle();
    const key = hub.taken[0]!;
    await p.close();
    hub.line = "there";
    const next = await openPage();
    await after(0);
    expect(hub.taken).toEqual([key]);
    expect(hub.tries.at(-1)!.body.idempotencyKey).toBe(key);
    expect(out(next)).toEqual([["deploy to staging", "sent"]]);
    expect(await kept(next)).toEqual([]);
    // A small one is not cut when the page closes.
    expect(hub.tries.every((t) => t.keepalive)).toBe(true);
  });

  it("is sent by one of two tabs", async () => {
    const one = await openPage();
    hub.line = "away";
    void say(one);
    await settle();
    const two = await openPage();
    await after(D.webRequestTimeoutMs);
    hub.tries = [];
    await online();
    await after(D.webRequestTimeoutMs);
    expect(hub.taken).toHaveLength(1);
    expect(hub.tries).toHaveLength(1);
    // The tab that did not send it lets go of it: the hub shows it.
    expect([...out(one), ...out(two)]).toEqual([["deploy to staging", "sent"]]);
    expect(await kept(one)).toEqual([]);
  });

  it("does not outlive a sign-out, and another web session never sends it", async () => {
    const p = await openPage();
    hub.line = "away";
    void say(p);
    void p.allow();
    await settle();
    expect(await kept(p)).toHaveLength(2);
    p.signedOut();
    await settle();
    expect(await kept(p)).toEqual([]);
    expect(p.boxOf(SID).store.get()).toEqual({ text: "", out: [] });
    hub.tries = [];
    await online();
    await after(MINUTE);
    expect(hub.tries).toEqual([]);

    // A page that was closed before it could clean up.
    const q = await openPage();
    hub.line = "away";
    void say(q);
    await settle();
    await q.close();
    Object.assign(hub, { line: "there", tries: [], taken: [] });
    const next = await openPage({ began: Date.now() + 1 });
    await after(0);
    expect(hub.tries).toEqual([]);
    expect(await kept(next)).toEqual([]);
  });

  it("from a day ago is not sent: its words are back in the box, and stay in the browser until they were seen", async () => {
    const p = await openPage();
    const at = Date.now();
    hub.line = "away";
    void say(p);
    await settle();
    await p.close();
    vi.setSystemTime(at + D.idempotencyTtlMs + 1000);
    Object.assign(hub, { line: "there", tries: [] });
    const next = await openPage();
    expect(hub.tries).toEqual([]);
    const { text, wrote } = next.boxOf(SID).store.get();
    expect([text, wrote!.at]).toEqual(["deploy to staging", at]);
    expect(await kept(next)).toHaveLength(1);
    next.seenWrote(wrote!.keys);
    await settle();
    expect(await kept(next)).toEqual([]);
    // Another word of the owner's makes them new ones.
    next.setDraft(SID, "");
    expect(next.boxOf(SID).store.get().wrote).toBeNull();
  });

  it("from a day ago that the hub had all the time does not come back as words", async () => {
    const p = await openPage();
    const lose = async (text: string) => {
      hub.line = "lost";
      void say(p, text);
      await settle();
    };
    await lose("deploy to staging");
    const at = Date.now();
    await lose("and write it down");
    await p.close();
    // One is some pages back in the conversation, the other one still waits for its machine.
    hub.said = ["deploy to staging", "go on", "and test it", "thank you", "one more"].map((text, i) => ({ text, ts: at + i }));
    hub.queue = [{ promptId: "prm_9", content: [{ type: "text", text: "and write it down" }] }];
    vi.setSystemTime(at + D.idempotencyTtlMs + 1000);
    hub.line = "there";
    const next = await openPage();
    expect(next.boxOf(SID).store.get()).toEqual({ text: "", out: [] });
    expect(await kept(next)).toEqual([]);
    expect(hub.taken).toHaveLength(2);
  });

  it("from a day ago waits until the hub can say whether it had it, and the same words from before it are another one", async () => {
    const p = await openPage();
    const at = Date.now();
    hub.line = "away";
    void say(p);
    await settle();
    await p.close();
    hub.said = [{ text: "deploy to staging", ts: at - 1000 }, { text: "go on", ts: at + 1000 }];
    vi.setSystemTime(at + D.idempotencyTtlMs + 1000);
    const next = await openPage();
    expect(next.boxOf(SID).store.get()).toEqual({ text: "", out: [] });
    expect(await kept(next)).toHaveLength(1);
    await online();
    await after(D.webRequestTimeoutMs);
    expect(next.boxOf(SID).store.get().text).toBe("deploy to staging");
  });

  it("is kept and let go of also after the browser ended the database under the page", async () => {
    const p = await openPage();
    hub.line = "away";
    void say(p);
    await after(3000);
    expect(await kept(p)).toHaveLength(1);
    browserEndsTheDatabase();
    void say(p, "and write it down");
    await settle();
    expect(await kept(p)).toHaveLength(2);
    browserEndsTheDatabase();
    await online();
    expect(hub.taken).toHaveLength(2);
    expect(await kept(p)).toEqual([]);
  });

  it("that meets the end of the hub's free day is still in the browser: the next page sends it", async () => {
    const p = await openPage();
    hub.refuse = () => apiError(503, "platform_quota_exceeded", { retryable: true });
    await say(p);
    await say(p, "and write it down");
    expect(out(p)).toEqual([["deploy to staging", "failed"], ["and write it down", "failed"]]);
    p.lookAgain();
    await settle();
    expect(hub.tries).toHaveLength(2);
    // One that he takes back into the box is gone from there.
    p.editOutgoing(SID, p.boxOf(SID).store.get().out[1]!);
    await settle();
    expect((await kept(p)).map((t) => t.message!.text)).toEqual(["deploy to staging"]);
    await p.close();
    hub.refuse = null;
    const next = await openPage();
    await after(0);
    expect(out(next)).toEqual([["deploy to staging", "sent"]]);
    expect(hub.taken).toHaveLength(1);
    expect(await kept(next)).toEqual([]);
  });

  it("whose photo was not at the hub when the page closed comes back as words", async () => {
    const p = await openPage();
    await p.db.change("key_1", () => ({ id: "key_1", owner: 1, sessionId: SID, at: Date.now(), by: "a page that is gone", until: 0, message: { text: "look at this", content: null, after: null, waits: false } }));
    const next = await openPage();
    expect(hub.tries).toEqual([]);
    expect(next.boxOf(SID).store.get()).toMatchObject({ text: "look at this", out: [] });
    // Signed in and connected in one moment: the page looks twice, and the words come once.
    await p.db.change("key_2", () => ({ id: "key_2", owner: 1, sessionId: "other", at: Date.now(), by: "a page that is gone", until: 0, message: { text: "and at this", content: null, after: null, waits: false } }));
    next.lookAgain();
    next.lookAgain();
    await settle();
    expect(next.boxOf("other").store.get().text).toBe("and at this");
  });

  it("that the hub refuses says why, and one that it cannot take now is tried a few times", async () => {
    const p = await openPage();
    hub.refuse = () => apiError(409, "queue_full", { details: { limit: 20 } });
    await say(p);
    expect(p.boxOf(SID).store.get().out).toMatchObject([{ state: "failed", problem: "The queue is full (20 messages)." }]);
    expect(await kept(p)).toEqual([]);
    p.dropOutgoing(SID, p.boxOf(SID).store.get().out[0]!.key);
    hub.tries = [];
    hub.refuse = () => apiError(409, "laptop_not_present", { retryable: true });
    void say(p);
    // In steps: the browser's database answers between them.
    for (let i = 0; i < 8; i++) await after(15_000);
    expect(hub.tries).toHaveLength(D.webTapRefusedMax);
    expect(out(p)).toEqual([["deploy to staging", "failed"]]);
  });

  it("goes on after a long tunnel when the hub cannot take it at once", async () => {
    const p = await openPage();
    hub.line = "away";
    void say(p);
    for (let i = 0; i < 6; i++) await after(15_000);
    expect(hub.tries.length).toBeGreaterThan(D.webTapRefusedMax);
    let refusals = D.webTapRefusedMax - 1;
    hub.refuse = () => (refusals-- > 0 ? apiError(409, "laptop_not_present", { retryable: true }) : json(202, { prompt: { promptId: "prm_1" }, position: 0 }));
    await online();
    for (let i = 0; i < 4; i++) await after(15_000);
    expect(out(p)).toEqual([["deploy to staging", "sent"]]);
  });

  it("arrives without the browser's database too, as long as its page is open", async () => {
    Object.assign(globalThis, { indexedDB: undefined });
    const p = await openPage();
    hub.line = "away";
    void say(p);
    await after(3000);
    await online();
    expect(hub.taken).toHaveLength(1);
    expect(out(p)).toEqual([["deploy to staging", "sent"]]);
  });
});

describe("a Stop", () => {
  const cancels = () => hub.tries.filter((t) => t.path.endsWith("/cancel")).map((t) => t.body);

  it("names the reply it is for, and is sent again only while a reply runs", async () => {
    const p = await openPage();
    p.app.set({ sessions: byId(summary({ state: "running", pendingInputs: 0 })) });
    hub.line = "away";
    const done = p.cancelTurn(SID, "trn_1");
    await settle();
    await online();
    await done;
    expect(hub.taken).toEqual([`${SID}/cancel`]);
    expect(new Set(cancels().map((b) => b.turnId))).toEqual(new Set(["trn_1"]));
    // That reply ends by itself while the Stop is on its way.
    Object.assign(hub, { line: "away", tries: [], taken: [] });
    const late = p.cancelTurn(SID, "trn_2");
    await settle();
    p.app.set({ sessions: byId(summary({ state: "idle", pendingInputs: 0 })) });
    await online();
    await late;
    expect(hub.taken).toEqual([]);
    expect(p.toasts()).toEqual([]);
  });

  it("that meets the next reply stops nothing and says nothing", async () => {
    const p = await openPage();
    p.app.set({ sessions: byId(summary({ state: "running", pendingInputs: 0 })) });
    hub.line = "away";
    const done = p.cancelTurn(SID, "trn_1");
    await settle();
    // The hub runs another one by now, and says that nothing was stopped (files-api.md §10.7).
    hub.refuse = () => json(200, { sent: false });
    await online();
    await done;
    expect(cancels().at(-1)).toEqual({ turnId: "trn_1" });
    // The same without a tunnel, and then one that comes when nothing runs any more.
    await p.cancelTurn(SID, "trn_1");
    expect(p.toasts()).toEqual([]);
    p.app.set({ sessions: byId(summary({ state: "idle", pendingInputs: 0 })) });
    await p.cancelTurn(SID, "trn_2");
    expect(p.toasts()).toEqual(["No reply is running."]);
  });

  it("of a reply that the page cannot name is never sent twice, and says so while one runs", async () => {
    const p = await openPage();
    p.app.set({ sessions: byId(summary({ state: "running", pendingInputs: 0 })) });
    hub.line = "away";
    const done = p.cancelTurn(SID, null);
    await settle();
    await online();
    await done;
    expect(cancels()).toEqual([{}]);
    expect(p.toasts()).toEqual(["Not stopped. Your hub did not answer. Check the connection."]);
  });
});
