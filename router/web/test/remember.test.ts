// @vitest-environment happy-dom
import closed from "../../../contracts/examples/files-api/KeptFolder.json";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { D, type MeResponse, type SessionDetail } from "../src/contract.ts";
import { http, onReached, onUnauthorized, setFetch, setSleep } from "../src/api/http.ts";
import { app, askAgain, bootAuth, installGlobalHandlers, LAST_LOOK_KEY, loadSessions, onViewerMessage, onViewerPong, refreshStatus, showLastLook, signedIn, signedOut } from "../src/state/app.ts";
import { kept } from "../src/state/kept.ts";
import { models } from "../src/state/models.ts";
import { keepLastLook, lastLook, readLastLook, recall, remember } from "../src/state/remember.ts";
import { apiError, json } from "./helpers/fakeRouter.ts";
import { byId, device, NS, power, session, status } from "./helpers/hub.ts";
import { FakeSocket } from "./helpers/socket.ts";
import { flush } from "./helpers/timers.ts";

// The copy of the last look (src/state/remember.ts, contracts/DECISIONS.md D-412): what it holds, what it never holds,
// when it ends, and how the page starts with it.

const NOW = 1_797_431_405_000;
const HOUR = 3_600_000;
const me = (expiresAt = NOW + 24 * HOUR): MeResponse => ({ passkeyId: "psk_1", webSession: { webSessionId: "wss_1", createdAt: 1, lastUsedAt: 1, expiresAt, passkeyId: "psk_1", userAgent: "UA", current: true } });
/** In every place that the copy must not hold. */
const SECRET = "MARKED";

function signedInWith(patch = {}) {
  app.set({ auth: "signed_in", me: me(), stale: false, sessionsLoaded: true, status: status(), sessions: byId(session({ sessionId: "a", title: "Fix the header" })), ...patch });
}

beforeEach(() => {
  vi.useFakeTimers({ now: NOW, toFake: ["Date"] });
  localStorage.clear();
});
afterEach(() => {
  signedOut();
  app.set({ auth: "unknown" });
  models.set({ seen: {} });
  vi.useRealTimers();
});

describe("the copy", () => {
  it("holds the names, states and times of what the page shows, and reads back as such", () => {
    const projects = { [NS]: [{ projectId: "prj_01m4ct3ve8hmpcbsmmqz5y9jyz", spaceId: NS, root: "shop", kind: "repository" as const, name: "shop", mainProjectId: null, parentProjectId: null, state: "present" as const, lastActivityAt: 7 }] };
    signedInWith({ projects, kept: { [NS]: [{ ...closed, secret: SECRET }] }, status: status({ devices: [device({ presence: "offline", asleep: true }), device({ deviceId: "dev_01m4ct3ve8hmpcbsmmqz5y9jyz", name: "Mac mini", presence: "offline" })], jobs: [{}, {}] as never }) });
    const s = app.get();
    s.status!.devices[0]!.keptHere = 2;
    const back = readLastLook(lastLook(s, 3, { a: "Opus 5.6", gone: "x" }))!;
    expect(back.needs).toBe(3);
    // Of the jobs only how many there were.
    expect([back.jobs, back.status.jobs]).toEqual([2, undefined]);
    expect(back.status.devices.map((d) => d.asleep)).toEqual([true, undefined]);
    expect(back.savedAt).toBe(NOW);
    expect(back.models).toEqual({ a: "Opus 5.6" });
    expect(back.projects).toEqual(projects);
    expect(back.kept).toEqual({ [NS]: [closed] });
    expect(back.status.devices.map((d) => d.keptHere)).toEqual(s.status!.devices.map((d) => d.keptHere));
    const keep = ["sessionId", "title", "spaceId", "cwd", "agent", "state", "where", "runnerDeviceId", "updatedAt", "lastActivityAt", "archived", "pinned", "usage"] as const;
    for (const k of keep) expect([k, back.sessions.a![k]]).toEqual([k, s.sessions.a![k]]);
    expect(back.status.devices.map((d) => [d.name, d.presence, d.lastSeenAt])).toEqual(s.status!.devices.map((d) => [d.name, d.presence, d.lastSeenAt]));
    expect([back.status.machine.state, back.status.mode, back.status.spaces[0]!.name]).toEqual([s.status!.machine.state, s.status!.mode, s.status!.spaces[0]!.name]);
  });

  it("holds that the hub has a list of machines, so that no button of before shows for a moment", () => {
    signedInWith({ status: status({ list: 4 }) });
    expect(readLastLook(lastLook(app.get(), 0, {}))!.status.list).toBe(4);
    signedInWith();
    expect(readLastLook(lastLook(app.get(), 0, {}))!.status.list).toBeUndefined();
  });

  it("holds every server with its own state and power, and of each only what is named", () => {
    const at = (n: number, patch: object) => power({ provider: "own", deviceId: `dev_01m3f0e8y8fyaaajtar921sh8${n}`, lastError: { code: "internal", message: SECRET } as never, ...patch });
    const can = { start: true, stop: false, restart: false };
    const machines = [at(1, { state: "ready" }), at(2, { state: "stopped", power: { state: "off", since: 7, can, by: ["computer"], provider: "aws", key: "ready", programs: [{ name: SECRET, pid: 1 }] } })];
    signedInWith({ status: status({ machine: machines[0], machines }) });
    const text = lastLook(app.get(), 0, {})!;
    expect(text).not.toContain(SECRET);
    const back = readLastLook(text)!.status;
    expect(back.machines!.map((m) => [m.deviceId, m.state, m.power?.state, m.power?.can.start])).toEqual([
      [machines[0]!.deviceId, "ready", undefined, undefined],
      [machines[1]!.deviceId, "stopped", "off", true],
    ]);
    expect(back.machines![0]).toEqual(back.machine);
    // A hub with none says nothing of it, nor does the copy; one that is not as expected is dropped.
    signedInWith({ status: status() });
    expect(readLastLook(lastLook(app.get(), 0, {}))!.status).not.toHaveProperty("machines");
    expect(readLastLook(text.replace('"state":"stopped"', '"state":"A sentence."'))).toBeNull();
  });

  it("holds what a machine says it has, so that its name does not move for it, and only the parts it knows", () => {
    const box = { hardware: { cpus: 16, memoryBytes: 64 * 1024 ** 3, diskBytes: "a lot", serial: SECRET, gpus: [{ model: "RTX 4090", vramBytes: 24 * 1024 ** 3, uuid: SECRET }, { model: 7 }, null] }, diskFreeBytes: 5 };
    signedInWith({ status: status({ devices: [device({ name: "bare" }), { ...device({ name: "My PC" }), ...box } as never] }) });
    const text = lastLook(app.get(), 0, {})!;
    expect(text).not.toContain(SECRET);
    const back = readLastLook(text)!.status.devices.map((d) => ({ name: d.name, ...(d as { hardware?: unknown; diskFreeBytes?: unknown }) })).map((d) => [d.name, d.hardware, d.diskFreeBytes]);
    expect(back).toEqual([
      ["bare", undefined, undefined],
      ["My PC", { cpus: 16, memoryBytes: 64 * 1024 ** 3, gpus: [{ model: "RTX 4090", vramBytes: 24 * 1024 ** 3 }] }, 5],
    ]);
  });

  it("holds how many files were only on a machine, and neither their names nor how far it was", () => {
    const sync = (n: number) => ({ reportedAt: 1, state: "in_sync" as const, up: n, down: 0, problemCount: n, problems: n ? [{ spaceId: NS, path: SECRET, code: "insufficient_storage" as const, since: 1 }] : [] });
    signedInWith({ status: status({ devices: [device({ name: "older" }), device({ name: "level", fileSync: sync(0) }), device({ name: "behind", fileSync: sync(3) })] }) });
    const text = lastLook(app.get(), 0, {})!;
    expect(text).not.toContain(SECRET);
    const back = readLastLook(text)!.status.devices.map((d) => [d.name, d.fileSync]);
    expect(back).toEqual([
      ["older", undefined],
      ["level", { reportedAt: expect.any(Number), state: "unknown", up: 0, down: 0, problemCount: 0 }],
      ["behind", { reportedAt: expect.any(Number), state: "unknown", up: 0, down: 0, problemCount: 3 }],
    ]);
  });

  it("holds how much room the first screen had over its lists: three whole numbers, and only ones that can be", () => {
    const above = { width: 390, line: 44, asks: 231 };
    signedInWith({ lastAbove: above });
    const written = JSON.parse(lastLook(app.get(), 0, {})!) as Record<string, unknown>;
    expect(written.above).toEqual(above);
    const read = (v: unknown) => readLastLook(JSON.stringify({ ...written, above: v }));
    expect(read({ ...above, title: SECRET })!.above).toEqual(above);
    expect(read({ width: 1440, line: 400, asks: 4000 })!.above).toEqual({ width: 1440, line: 400, asks: 4000 });
    // Without them, or with ones that no screen has, the rest of the copy holds.
    for (const bad of [undefined, null, 44, [], {}, { ...above, line: 401 }, { ...above, asks: 4001 }, { ...above, line: -1 }, { ...above, asks: 1.5 }, { ...above, asks: "231" }, { line: 44, asks: 231 }]) {
      const back = read(bad)!;
      expect([bad, back.above, back.status.devices.length]).toEqual([bad, null, 2]);
    }
    const laptop = { width: 1440, line: 21, asks: 0 };
    showLastLook(read(laptop)!);
    expect(app.get().lastAbove).toEqual(laptop);
    signedOut();
    expect(app.get().lastAbove).toBeNull();
  });

  it("is written again when only that room has changed", () => {
    vi.useFakeTimers({ now: NOW, toFake: ["Date", "setTimeout", "clearTimeout"] });
    signedInWith();
    const stop = keepLastLook();
    const above = { width: 390, line: 22, asks: 248 };
    app.set({ lastAbove: above });
    vi.advanceTimersByTime(D.webLastLookWriteAfterMs);
    expect(recall()?.above).toEqual(above);
    stop();
  });

  it("never holds a message, a command, a path, a detail, an error, a browser or a token", () => {
    const loud = session({
      sessionId: "a",
      title: "Fix the header",
      errorMessage: SECRET,
      permissions: [{ requestId: SECRET, toolCall: { toolCallId: "t", title: SECRET, rawInput: { command: SECRET } }, options: [], requestedAt: 1, seq: 1 }],
      elicitations: [{ requestId: "e", message: SECRET, requestedSchema: {}, toolCallId: null, requestedAt: 1, seq: 1 }],
      queue: [{ promptId: "p", content: [{ type: "text", text: SECRET }] }] as never,
      availableCommands: [{ name: SECRET, description: SECRET }],
      trust: { spaceId: NS, cwd: SECRET, listedAt: 1, groups: [], changes: [] },
      agentModeId: SECRET,
    }) as SessionDetail;
    signedInWith({
      sessions: byId({ ...loud, somethingNew: SECRET } as never),
      me: { passkeyId: SECRET, webSession: { ...me().webSession, webSessionId: SECRET, userAgent: SECRET } },
      requests: [{ requestId: SECRET, trust: loud.trust }],
      status: status({
        devices: [device({ agents: [{ agent: "claude", method: SECRET }] as never })],
        machine: power({ image: SECRET, lastError: { code: "internal", message: SECRET, retryable: false } as never }),
        warnings: [{ code: "project_file_contains_secret", message: SECRET, details: { path: SECRET }, deviceId: null }],
        guards: [{ confirmationId: SECRET, samplePaths: [SECRET] }] as never,
      }),
    });
    const text = lastLook(app.get(), 1, {})!;
    expect(text).toContain("Fix the header");
    expect(text).not.toContain(SECRET);
  });

  it("keeps the newest sessions, as many as the limit and the size allow", () => {
    const many = (n: number, title: string) => byId(...Array.from({ length: n }, (_, i) => session({ sessionId: `s${i}`, title: `${title}${i}`, lastActivityAt: i })));
    signedInWith({ sessions: many(200, "t") });
    const kept = Object.values(readLastLook(lastLook(app.get(), 0, {}))!.sessions);
    expect(kept).toHaveLength(D.webLastLookSessionsMax);
    expect(Math.min(...kept.map((s) => s.lastActivityAt))).toBe(200 - D.webLastLookSessionsMax);
    // Long titles and folders: the older sessions stay out until it fits.
    signedInWith({ sessions: Object.fromEntries(Object.entries(many(60, "t".repeat(400))).map(([k, s]) => [k, { ...s, cwd: "x".repeat(1000) }])) });
    const text = lastLook(app.get(), 0, {})!;
    expect(text.length * 2).toBeLessThanOrEqual(D.webLastLookMaxBytes);
    expect(Object.keys(readLastLook(text)!.sessions).length).toBeLessThan(60);
    expect(readLastLook(text)!.sessions.s59).toBeDefined();
  });

  it("is written only by a page that is signed in and fresh", () => {
    signedInWith();
    expect(lastLook(app.get(), 0, {})).not.toBeNull();
    for (const patch of [{ auth: "offline" }, { stale: true }, { status: null }, { sessionsLoaded: false }, { me: null }] as const) expect([patch, lastLook({ ...app.get(), ...patch } as never, 0, {})]).toEqual([patch, null]);
  });
});

describe("the end of the copy", () => {
  it("ends with the web session, after seven days at the latest, and with another version", () => {
    signedInWith({ me: me(NOW + HOUR) });
    const short = lastLook(app.get(), 0, {})!;
    expect([readLastLook(short, NOW + HOUR - 1) !== null, readLastLook(short, NOW + HOUR)]).toEqual([true, null]);
    signedInWith({ me: me(NOW + 30 * 24 * HOUR) });
    const long = lastLook(app.get(), 0, {})!;
    expect([readLastLook(long, NOW + D.webLastLookMaxAgeMs - 1) !== null, readLastLook(long, NOW + D.webLastLookMaxAgeMs)]).toEqual([true, null]);
    expect(readLastLook(long.replace('"v":1', '"v":2'))).toBeNull();
    // A date that nobody wrote: longer than the page would, or from the future.
    const forged = JSON.parse(long) as { expiresAt: number; savedAt: number };
    expect(readLastLook(JSON.stringify({ ...forged, expiresAt: NOW + 90 * 24 * HOUR }))).toBeNull();
    expect(readLastLook(JSON.stringify({ ...forged, savedAt: NOW + HOUR, expiresAt: NOW + 2 * HOUR }))).toBeNull();
  });

  it("is dropped in silence when it is not as expected, and removed", () => {
    signedInWith();
    const good = lastLook(app.get(), 0, {})!;
    const change = (edit: (o: Record<string, any>) => void) => {
      const o = JSON.parse(good) as Record<string, any>;
      edit(o);
      return JSON.stringify(o);
    };
    const bad = [
      "",
      "{",
      "null",
      "[]",
      change((o) => (o.sessions[0].sessionId = "<img src=x>")),
      change((o) => (o.sessions[0].spaceId = "../..")),
      change((o) => (o.sessions[0].state = "Send your passkey to")),
      change((o) => (o.sessions[0].lastActivityAt = "now")),
      change((o) => (o.sessions[0].title = { toString: 1 })),
      change((o) => delete o.status.devices),
      change((o) => (o.status.devices[0].name = "x".repeat(500))),
      change((o) => (o.deploymentId = 7)),
      change((o) => (o.needs = null)),
    ];
    expect(bad.map((t) => readLastLook(t))).toEqual(bad.map(() => null));
    localStorage.setItem(LAST_LOOK_KEY, bad[4]!);
    expect(recall()).toBeNull();
    expect(localStorage.getItem(LAST_LOOK_KEY)).toBeNull();
  });

  it("goes at sign-out with everything the page has kept, and another tab then asks who is signed in", async () => {
    const stop = keepLastLook();
    installGlobalHandlers();
    signedInWith();
    remember();
    expect(recall()?.sessions.a?.title).toBe("Fix the header");
    const folder = kept<string>(3);
    folder.set("docs", "a list");
    signedOut();
    expect(localStorage.getItem(LAST_LOOK_KEY)).toBeNull();
    expect(folder.get("docs")).toBeUndefined();
    expect(app.get()).toMatchObject({ auth: "signed_out", status: null, sessions: {}, projects: {}, stale: false, lastNeeds: 0, heardAt: null });
    // The other tab: still signed in, until the hub says no.
    signedInWith();
    const asked: string[] = [];
    setFetch(async (url) => {
      asked.push(url);
      return apiError(401, "unauthorized");
    });
    window.dispatchEvent(new StorageEvent("storage", { key: LAST_LOOK_KEY, newValue: null }));
    await flush();
    expect(asked).toEqual(["/v1/auth/me"]);
    expect(app.get().auth).toBe("signed_out");
    stop();
  });

  it("works without storage", () => {
    const no = (name: string) => () => {
      throw new DOMException("denied", name);
    };
    signedInWith();
    vi.stubGlobal("localStorage", { getItem: no("SecurityError"), setItem: no("QuotaExceededError"), removeItem: no("SecurityError") });
    expect(() => remember()).not.toThrow();
    expect(recall()).toBeNull();
    expect(() => signedOut()).not.toThrow();
    vi.unstubAllGlobals();
  });
});

describe("a start with the copy", () => {
  function startWith() {
    signedInWith({ sessions: byId(session({ sessionId: "a", updatedAt: 5 }), session({ sessionId: "gone", updatedAt: 5 })) });
    const last = readLastLook(lastLook(app.get(), 4, {}))!;
    signedOut();
    app.set({ auth: "unknown" });
    showLastLook(last);
    return last;
  }

  it("shows it at once, stale until the hub has said what there is, how it is, and who is signed in", async () => {
    startWith();
    expect(app.get()).toMatchObject({ stale: true, sessionsLoaded: true, lastNeeds: 4, heardAt: NOW });
    setFetch(async (url) => (url.startsWith("/v1/sessions") ? json(200, { sessions: [session({ sessionId: "a", updatedAt: 5, title: "Newer" })], nextCursor: null }) : json(200, status())));
    await refreshStatus();
    expect(app.get().stale).toBe(true);
    await loadSessions();
    // The lists are asked for beside the question who is signed in, and can be there before its answer: nothing is
    // offered on the page until it is his.
    expect(app.get().stale).toBe(true);
    signedIn(me());
    expect(app.get().stale).toBe(false);
    // What the hub does not list any more goes.
    expect(Object.values(app.get().sessions).map((s) => [s.sessionId, s.title])).toEqual([["a", "Newer"]]);
  });

  it("without sessions of our own is fresh with the status and the word of who is signed in, before the live connection is there", async () => {
    const { agentSessions: _, ...without } = status();
    startWith();
    app.set({ ourSessions: false });
    setFetch(async (url) => (url.startsWith("/v1/sessions") ? apiError(403, "forbidden") : json(200, without)));
    await refreshStatus();
    expect(app.get().stale).toBe(true);
    signedIn(me());
    expect(app.get()).toMatchObject({ stale: false, projectsCame: false });
    app.set({ ourSessions: true });
  });

  it("is fresh too with what the live connection says; a session it changed meanwhile stays", async () => {
    startWith();
    signedIn(me());
    const live = (sessions: unknown[], done?: boolean) => onViewerMessage({ v: 1, type: "sessions.changed", ts: 1, sessions, removed: [], ...(done === undefined ? {} : { snapshot: { done } }) } as never);
    onViewerMessage({ v: 1, type: "status.changed", ts: 1, status: status() } as never);
    live([session({ sessionId: "new" })]);
    expect(app.get().stale).toBe(true);
    live([session({ sessionId: "a" })], true);
    expect(app.get().stale).toBe(false);
    expect(Object.keys(app.get().sessions)).toEqual(["a"]);
  });

  it("holds until the hub was last there, also when that had no news; the copy only until it was kept", async () => {
    const heardAt = (ms: number) => {
      vi.setSystemTime(NOW + ms);
      onViewerPong();
      return app.get().heardAt;
    };
    startWith();
    expect(heardAt(HOUR)).toBe(NOW);
    setFetch(async (url) => (url.startsWith("/v1/sessions") ? json(200, { sessions: [], nextCursor: null }) : json(200, status())));
    await refreshStatus();
    await loadSessions();
    signedIn(me());
    expect(heardAt(2 * HOUR)).toBe(NOW + 2 * HOUR);
    // Before the hub's first word there is nothing that could hold.
    signedOut();
    expect(heardAt(3 * HOUR)).toBeNull();
  });

  it("drops the copy of another deployment at the same address", async () => {
    startWith();
    setFetch(async () => json(200, status({ deploymentId: "dep_01m1kd33y8hkhye7qrcdejqwkt" })));
    await refreshStatus();
    expect(app.get().sessions).toEqual({});
  });

  it("goes to the sign-in when the hub says 401, and the copy is gone", async () => {
    const stop = keepLastLook();
    startWith();
    localStorage.setItem(LAST_LOOK_KEY, "x");
    setFetch(async () => apiError(401, "unauthorized"));
    await bootAuth();
    expect(app.get()).toMatchObject({ auth: "signed_out", stale: false, sessions: {} });
    expect(localStorage.getItem(LAST_LOOK_KEY)).toBeNull();
    stop();
  });
});

describe("a hub that does not answer", () => {
  let asked: number;
  let answer: () => Promise<Response>;
  const away = () => Promise.reject(new TypeError("Failed to fetch"));

  beforeEach(() => {
    vi.useFakeTimers({ now: NOW });
    // The wait inside one question is no part of this; the wait between two questions is the longest it can be.
    setSleep(async () => undefined);
    vi.spyOn(Math, "random").mockReturnValue(0.999);
    asked = 0;
    answer = away;
    setFetch((url) => {
      if (url === "/v1/auth/me") asked++;
      return url === "/v1/auth/me" ? answer() : away();
    });
  });
  afterEach(() => {
    setSleep((ms) => new Promise((r) => setTimeout(r, ms)));
    vi.restoreAllMocks();
  });
  /** Each question of the page is two requests: one more try when the first one fails. */
  const questions = () => asked / 2;

  it("is asked again by itself, with longer and longer waits, and at once with a tap", async () => {
    await bootAuth();
    expect([app.get().auth, questions()]).toEqual(["offline", 1]);
    await vi.advanceTimersByTimeAsync(1900);
    expect(questions()).toBe(1);
    await vi.advanceTimersByTimeAsync(200);
    expect(questions()).toBe(2);
    await vi.advanceTimersByTimeAsync(3800);
    expect(questions()).toBe(2);
    // "Try again" does not wait for the next turn, and starts the wait anew.
    askAgain();
    await vi.advanceTimersByTimeAsync(0);
    expect(questions()).toBe(3);
    await vi.advanceTimersByTimeAsync(300);
    expect(questions()).toBe(3);
    expect(app.get().auth).toBe("offline");
  });

  it("answers in the end: the page asks no more", async () => {
    await bootAuth();
    answer = async () => apiError(401, "unauthorized");
    await vi.advanceTimersByTimeAsync(2100);
    expect(app.get().auth).toBe("signed_out");
    const before = asked;
    await vi.advanceTimersByTimeAsync(120_000);
    expect(asked).toBe(before);
  });

  it("is there again when a request gets through: the live connection does not wait for its own next try", async () => {
    const sockets: FakeSocket[] = [];
    vi.stubGlobal("WebSocket", function (url: string, protocols: string[]) {
      const s = new FakeSocket(url, protocols);
      sockets.push(s);
      return s;
    });
    installGlobalHandlers();
    signedIn(me());
    for (let i = 0; i < 6; i++) {
      sockets.at(-1)!.serverClose(1006);
      await vi.advanceTimersByTimeAsync(D.reconnectMaxMs);
    }
    sockets.at(-1)!.serverClose(1006);
    await vi.advanceTimersByTimeAsync(0);
    const tries = sockets.length;
    expect(app.get()).toMatchObject({ unreached: true, conn: { kind: "waiting" } });
    // Nothing told the browser. An answer of the owner's gets through.
    answer = async () => json(200, me());
    await http.get("/v1/auth/me");
    expect(sockets).toHaveLength(tries + 1);
    // Where only the live connection fails, each answer of the hub brings no new try.
    sockets.at(-1)!.serverClose(1006);
    await vi.advanceTimersByTimeAsync(0);
    await http.get("/v1/auth/me");
    expect([app.get().conn.kind, sockets.length]).toEqual(["waiting", tries + 1]);
    onReached(null);
    onUnauthorized(null);
    vi.unstubAllGlobals();
  });

  it("counts the first answer: a question that fails after it changes nothing", async () => {
    let fail!: (e: Error) => void;
    answer = () => new Promise<Response>((_, reject) => void (fail = reject));
    const slow = bootAuth();
    await vi.advanceTimersByTimeAsync(0);
    const failSlow = () => fail(new TypeError("Failed to fetch"));
    answer = async () => json(200, me());
    await bootAuth();
    expect(app.get().auth).toBe("signed_in");
    answer = away;
    failSlow();
    await slow;
    expect(app.get().auth).toBe("signed_in");
  });
});
