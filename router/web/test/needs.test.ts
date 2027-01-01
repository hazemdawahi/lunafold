import guardExample from "../../../contracts/examples/state/GuardConfirmation.json";
import { afterEach, describe, expect, it } from "vitest";
import type { Entry, GuardConfirmation, PendingElicitation, PendingPermission, ServerAdd, SessionDetail, Warning } from "../src/contract.ts";
import { setFetch } from "../src/api/http.ts";
import { app, filesChanged, onViewerState, signedOut } from "../src/state/app.ts";
import { loadOpenRequests, openRequests } from "../src/state/details.ts";
import { takeRequest } from "../src/state/answers.ts";
import { machinesOf } from "../src/state/machines.ts";
import { countOf, needsNow, needsOf, takeCopy, twoVersions, watchTwoVersions, type NeedsInput } from "../src/state/needs.ts";
import { placeWarnings } from "../src/state/warnings.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { byId, device, LAPTOP, NS, SERVER, serverDevice, session, status } from "./helpers/hub.ts";
import { flush } from "./helpers/timers.ts";

// What needs the owner (src/state/needs.ts): one list, whose length is the app's one count.

const permission = (requestId: string, requestedAt: number): PendingPermission => ({ requestId, toolCall: { toolCallId: "t" }, options: [], requestedAt, seq: 1 });
const question = (requestId: string, requestedAt: number): PendingElicitation => ({ requestId, message: "Which?", requestedSchema: {}, toolCallId: null, requestedAt, seq: 1 });
const copy = (path: string, at: number): Entry => ({ path, version: 1, conflictOf: { path: path.replace(" (conflict)", ""), deviceName: "Mac mini", at }, committedAt: at }) as unknown as Entry;
const guard = guardExample as unknown as GuardConfirmation;

const machines = machinesOf(status());
function input(patch: Partial<NeedsInput> = {}): NeedsInput {
  return { sessions: {}, requests: [], details: {}, machines, guards: [], copies: {}, warnings: [], adds: [], ...patch };
}
const kinds = (i: NeedsInput) => needsOf(i).map((n) => [n.kind, n.key]);
const wait = (id: string, lastActivityAt: number, patch = {}) => session({ sessionId: id, lastActivityAt, state: "awaiting_permission", pendingInputs: 1, ...patch });

afterEach(() => {
  signedOut();
  app.set({ auth: "unknown", toasts: [], conn: { kind: "idle" } });
});

describe("needsOf", () => {
  it("a full disk stands above alarms, whenever each of them came", () => {
    const alarm = (reason: string): Warning => ({ code: "change_not_used", message: "", details: { reason }, deviceId: LAPTOP });
    const disk: Warning = { code: "unsafe_path", message: "", details: { path: "a", rule: "disk_full" }, deviceId: SERVER };
    const warnings = placeWarnings(status({ warnings: [alarm("unsigned"), alarm("older"), disk] }), { machines, sessions: {}, now: 1 });
    expect(needsOf(input({ warnings })).map((n) => n.kind === "warning" && (n.warning.warning.details as { reason?: string; rule?: string }).reason)).toEqual([undefined, "unsigned", "older"]);
  });

  it("lists every kind in its order, the oldest first inside a kind", () => {
    const sessions = byId(
      wait("late", 20),
      wait("early", 10),
      session({ sessionId: "trust", state: "paused", pausedReason: "trust_needed" }),
      session({ sessionId: "limit", state: "paused", pausedReason: "budget_exceeded" }),
      session({ sessionId: "broken", state: "error", errorReason: "internal", lastActivityAt: 1 }),
      { ...session({ sessionId: "away", state: "paused", pausedReason: "laptop_away", where: "laptop" }), continueOn: SERVER } as SessionDetail,
      // No other machine can go on with it: the owner wakes his computer.
      session({ sessionId: "waits", state: "paused", pausedReason: "laptop_away", lastActivityAt: 2 }),
      // Nothing for the owner to do: done, working, waiting for a server, archived, a reason of a newer hub.
      session({ sessionId: "done" }),
      session({ sessionId: "works", state: "running" }),
      session({ sessionId: "server", state: "paused", pausedReason: "machine_offline" }),
      wait("archived", 1, { archived: true }),
      session({ sessionId: "new", state: "paused", pausedReason: "brand_new" as never }),
    );
    const signIns: Warning = { code: "auth_failures_high", message: "", details: null, deviceId: null };
    const quiet: Warning = { code: "git_locked", message: "", details: {}, deviceId: SERVER };
    const warnings = placeWarnings(status({ warnings: [quiet, signIns] }), { machines, sessions, now: 1 });
    const requests = [
      { requestId: "req_1", state: "pending", pausedReason: "trust_needed", updatedAt: 5 },
      { requestId: "req_2", state: "failed", pausedReason: null, updatedAt: 3 },
      { requestId: "req_3", state: "pending", pausedReason: "agent_auth_missing", updatedAt: 4 },
      { requestId: "req_4", state: "pending", pausedReason: "laptop_away", updatedAt: 6 },
    ] as never[];
    expect(kinds(input({ sessions, guards: [guard], copies: { [NS]: [copy("b (conflict)", 2), copy("a (conflict)", 1)] }, warnings, requests }))).toEqual([
      ["asleep", "session:away"],
      ["asks", "session:early"],
      ["asks", "session:late"],
      ["trust", "request:req_1"],
      ["trust", "session:trust"],
      ["stopped", "session:broken"],
      // New sessions that could not start, or wait for the owner: no session stands for them.
      ["not_started", "request:req_2"],
      ["start_waits", "request:req_3"],
      ["stopped", "session:limit"],
      // What only a machine that is away can go on with stands under what the owner can answer.
      ["asleep", `away:${LAPTOP}`],
      ["start_waits", "request:req_4"],
      ["held_delete", `guard:${guard.confirmationId}`],
      ["two_versions", `copy:${NS}:a (conflict)`],
      ["two_versions", `copy:${NS}:b (conflict)`],
      ["warning", "warning:auth_failures_high:::"],
    ]);
  });

  it("gives a session one card, whose place stays when its request's words arrive: the oldest request is asked first", () => {
    const sessions = byId(wait("a", 10, { pendingInputs: 2 }), wait("b", 20), wait("c", 30));
    const before = kinds(input({ sessions }));
    const details = { a: { ...session(), permissions: [permission("p2", 9)], elicitations: [question("q1", 5)] }, b: { ...session(), permissions: [permission("p1", 20)] } } as unknown as Record<string, SessionDetail>;
    const after = needsOf(input({ sessions, details }));
    expect(after.map((n) => n.key)).toEqual(before.map(([, key]) => key));
    expect(after.map((n) => [n.kind, "request" in n && n.request && "requestId" in n.request ? n.request.requestId : null, "more" in n ? n.more : 0])).toEqual([
      ["question", "q1", 1],
      ["permission", "p1", 0],
      ["asks", null, 0],
    ]);
  });

  it("says once that a computer is away, however many sessions wait for it, and nothing once it is back", () => {
    const waits = (id: string, lastActivityAt: number, patch = {}) => session({ sessionId: id, lastActivityAt, state: "paused", pausedReason: "laptop_away", where: "laptop", runnerDeviceId: null, lastHolderDeviceId: LAPTOP, ...patch });
    const mini = device({ deviceId: "dev_mini", name: "Mac mini", primary: false, presence: "offline" });
    const two = machinesOf(status({ devices: [device(), mini, serverDevice()] }));
    const sessions = byId(waits("a", 5), waits("b", 9), waits("c", 7), waits("d", 6, { lastHolderDeviceId: "dev_mini" }));
    const cards = (i: NeedsInput) => needsOf(i).map((n) => (n.kind === "asleep" ? [n.key, n.at, n.session.sessionId, n.waitsFor?.name, n.to, n.more] : [n.kind]));
    // It names the session used last, and stands where the first one that waited did.
    expect(cards(input({ sessions, machines: two }))).toEqual([
      [`away:${LAPTOP}`, 5, "b", "Studio MacBook", null, 2],
      ["away:dev_mini", 6, "d", "Mac mini", null, 0],
    ]);
    // One that can go on elsewhere has a card of its own, with that answer.
    const goes = { ...sessions, b: { ...waits("b", 9), continueOn: SERVER } as SessionDetail };
    expect(needsOf(input({ sessions: goes, machines: two })).map((n) => [n.key, n.kind === "asleep" ? (n.to?.name ?? null) : null])).toEqual([
      ["session:b", "build-box"],
      [`away:${LAPTOP}`, null],
      ["away:dev_mini", null],
    ]);
    const awake = machinesOf(status({ devices: [device({ presence: "online" }), { ...mini, presence: "online" }, serverDevice()] }));
    expect(cards(input({ sessions, machines: awake }))).toEqual([]);
  });

  it("asks nothing from a detail that is older than an answer given elsewhere", () => {
    const details = { a: { ...session(), permissions: [permission("answered", 1), permission("open", 2)] } } as unknown as Record<string, SessionDetail>;
    expect(kinds(input({ sessions: byId(wait("a", 1)), details }))).toEqual([["asks", "session:a"]]);
  });

  it("has a card for a new server that asks and for an add that stopped, and none for one that gets ready or a line nobody used", () => {
    const add = (addId: string, patch: Partial<ServerAdd>): ServerAdd => ({ addId, via: "line", state: "waiting", name: "fsn1", createdAt: 5, expiresAt: 9, ...patch });
    const adds = [
      add("stopped", { state: "stopped" }),
      add("asks", { state: "asks", word: "K7QM" }),
      add("ready", {}),
      add("unused", { name: null }),
      add("over", { state: "stopped", name: null }),
    ];
    expect(kinds(input({ adds, guards: [guard] }))).toEqual([
      ["server_asks", "add:asks"],
      ["server_stopped", "add:stopped"],
      ["held_delete", `guard:${guard.confirmationId}`],
    ]);
  });

  it("makes one card of many files that changed on two machines", () => {
    const list = ["a", "b", "c", "d"].map((p, i) => copy(p, i));
    expect(kinds(input({ copies: { [NS]: list.slice(0, 3) } })).map(([k]) => k)).toEqual(["two_versions", "two_versions", "two_versions"]);
    expect(kinds(input({ copies: { [NS]: list.slice(0, 2), other: list.slice(2) } }))).toEqual([["many_versions", "copies"]]);
  });
});

describe("the count", () => {
  it("is last time's until the hub has answered, and does not dip while the files that changed twice are on their way", () => {
    expect(countOf(0, 7, true, false)).toBe(7);
    expect(countOf(6, 7, false, false)).toBe(7);
    expect(countOf(9, 7, false, false)).toBe(9);
    expect(countOf(6, 7, false, true)).toBe(6);
    expect(countOf(0, 0, false, false)).toBe(0);
  });
});

describe("what the page asks the hub for", () => {
  it("loads the details of the first six sessions that wait, each once for each change of the session", async () => {
    const asked: string[] = [];
    setFetch(async (url) => {
      asked.push(url);
      return json(200, { ...wait(url.split("/").at(-1)!, 1), updatedAt: 5 });
    });
    const ids = ["a", "b", "c", "d", "e", "f", "g"];
    app.set({ sessions: byId(...ids.map((id) => wait(id, 1, { updatedAt: 5 }))) });
    await Promise.all([loadOpenRequests(ids), loadOpenRequests(ids)]);
    expect(asked).toEqual(ids.slice(0, 6).map((id) => `/v1/sessions/${id}`));
    // The seventh goes without its words: its card keeps no room for them.
    expect(openRequests.get().without).toEqual({ g: true });
    await loadOpenRequests(["a"]);
    expect(asked).toHaveLength(6);
    // Its session changed: the detail is old now.
    app.set((s) => ({ sessions: { ...s.sessions, a: wait("a", 1, { updatedAt: 6 }) } }));
    await loadOpenRequests(["a"]);
    expect(asked).toHaveLength(7);
    // Answered somewhere else: what the detail holds is over.
    app.set((s) => ({ sessions: { ...s.sessions, b: session({ sessionId: "b", state: "running" }) } }));
    expect(Object.keys(openRequests.get().byId).sort()).toEqual(["a", "c", "d", "e", "f"]);
  });

  it("takes an answered request off the page at once, and puts it back", () => {
    const detail = { ...wait("a", 1, { pendingInputs: 2 }), permissions: [permission("p1", 1), permission("p2", 2)] } as SessionDetail;
    app.set({ sessions: byId(wait("a", 1, { pendingInputs: 2 })) });
    openRequests.set({ byId: { a: detail } });
    const putBack = takeRequest("a", "p1");
    expect(needsNow().map((n) => (n.kind === "permission" ? n.request.requestId : n.kind))).toEqual(["p2"]);
    putBack();
    expect(needsNow().map((n) => (n.kind === "permission" ? n.request.requestId : n.kind))).toEqual(["p1"]);
    const last = takeRequest("a", "p1");
    takeRequest("a", "p2");
    expect(needsNow()).toEqual([]);
    expect(app.get().sessions.a!.state).toBe("running");
    last();
  });

  it("asks for the files that two machines changed once a folder, again when the hub says so, and after a break", async () => {
    const asked: string[] = [];
    const files: string[] = [];
    let answer = () => json(200, { items: [copy("a (conflict)", 1)], nextCursor: null });
    setFetch(async (url) => {
      if (url.includes("/entry")) {
        files.push(url);
        return apiError(404, "not_found");
      }
      asked.push(url);
      return answer();
    });
    const stop = watchTwoVersions();
    app.set({ auth: "signed_in", status: status({ spaces: [{ ...status().spaces[0]!, spaceId: NS }] }) });
    app.set({ sessionsLoaded: true });
    await flush();
    expect(asked).toEqual([`/v1/ns/${NS}/conflicts`]);
    expect(twoVersions.get().byNs[NS]).toHaveLength(1);
    // The file itself comes with it, so the card can name both machines at once; this one is gone.
    await flush();
    expect(files).toEqual([`/v1/ns/${NS}/entry?path=a`]);
    expect(twoVersions.get().files).toEqual({ [`${NS}:a`]: null });
    // A settled one is off the page at once; an ordinary change asks nothing.
    const putBack = takeCopy(NS, "a (conflict)");
    expect(twoVersions.get().byNs[NS]).toEqual([]);
    putBack();
    expect(twoVersions.get().byNs[NS]).toHaveLength(1);
    filesChanged.emit({ namespace: NS, seq: 9 });
    expect(asked).toHaveLength(1);
    filesChanged.emit({ namespace: NS, seq: -1 });
    expect(asked).toHaveLength(2);
    onViewerState({ kind: "open", welcome: {} } as never);
    expect(asked).toHaveLength(2);
    onViewerState({ kind: "waiting", retryAt: 0, attempt: 1, lastCode: 1006 });
    onViewerState({ kind: "open", welcome: {} } as never);
    expect(asked).toHaveLength(3);
    answer = () => apiError(500, "internal");
    stop();
  });
});
