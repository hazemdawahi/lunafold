// What rings and when it stays quiet (push.md §1 to §3), through the real sockets, routes and alarm under a fake
// clock: one test or more for each row of the contract's tables. The helper's fake push service checks and decrypts
// every request.
import { afterAll, afterEach, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { ProviderError } from "../../contracts/ts/src/machine-provider.ts";
import { call, key, ok, runOn, sleep, stepUp, type Json } from "./helpers/client.ts";
import { expectFits, inApp, MIN, PushBed, type Got, type Held } from "./helpers/push.ts";

const DELAY = DEFAULTS.notifyDelayMs;
const TOUCHED = DEFAULTS.notifyTouchedMs;
const LONG = DEFAULTS.notifyLongReplyMs;
const TERMINAL = { attached: { kind: "tui", wrapped: true, pid: 7 } };
const HOOK = [{ group: "hooks", name: "PreToolUse", digest: "1".repeat(64) }];
const bed = new PushBed();
type Page = Awaited<ReturnType<PushBed["page"]>>;
let k = 52_000;
const nextKey = () => key(++k);

const says = (got: Got[]) => got.map((g) => g.says);
const web = () => ({ cookie: bed.web.cookie });
const last = async () => (await bed.status()).last;
const laptopId = () => bed.dep.laptop.device.deviceId;
const machineId = () => bed.dep.machine.device.deviceId;
/** The owner picks the device the session runs on. */
const pick = (s: Held, deviceId: string, when?: "now" | "turn_end") => ok(runOn(bed.web, s.id, deviceId, when), 202);
const prompt = (s: Held, text = "go on") => ok(call("POST", `/v1/sessions/${s.id}/prompt`, web(), { idempotencyKey: nextKey(), content: [{ type: "text", text }] }), 202);
const answer = (s: Held, id: string) => ok(call("POST", `/v1/sessions/${s.id}/permissions/${id}`, web(), { outcome: { outcome: "selected", optionId: "no" } }));
const newSession = () => ok(call("POST", "/v1/sessions", web(), { idempotencyKey: nextKey(), agent: "claude", spaceId: bed.dep.space.spaceId, cwd: "", prompt: [{ type: "text", text: "hi" }] }), 202);
const asksApproval = () => ok(call("POST", "/v1/admin-token-requests", { token: bed.dep.laptop.token }, { purpose: "rotate a token" }), 201);
const deny = (id: string) => ok(call("POST", `/v1/admin-token-requests/${id}/deny`, web(), {}));

/** The session comes back to the laptop under a new lease; returns its epoch. */
async function granted(s: Held): Promise<number> {
  const grant = await bed.laptop.wait((m) => m.type === "lease.granted" && m.lease.sessionId === s.id, "the grant");
  bed.laptop.send({ type: "ack", replyTo: grant.id });
  return grant.lease.epoch;
}

beforeAll(() => bed.open());
afterEach(() => bed.clean());
afterAll(() => bed.close());

describe("what rings (push.md §1)", () => {
  it("a permission, in the words of its tool's kind, once", async () => {
    const s = await bed.session();
    const expected: [string | null, string][] = [
      ["execute", "Claude asks before it runs a command."],
      ["edit", "Claude asks before it changes a file."],
      ["delete", "Claude asks before it changes a file."],
      ["move", "Claude asks before it changes a file."],
      ["fetch", "Claude asks before it opens a web page."],
      ["other", "Claude asks for your permission."],
      [null, "Claude asks for your permission."],
    ];
    for (const [kind, text] of expected) {
      const id = await s.ask(kind);
      expect(await bed.later(DELAY - 1)).toEqual([]);
      const [push, ...more] = await bed.later(1);
      expect(more).toEqual([]);
      expect(push).toMatchObject({ endpoint: bed.phone.endpoint, title: "shop on Test MacBook", says: text, navigate: `http://localhost:8787/#/s/${s.id}` });
      // The runner cancels a question after awaitingInputMaxS, so a later push would be of no use.
      expect(push!.headers).toMatchObject({ urgency: "high", ttl: String(DEFAULTS.awaitingInputMaxS - DELAY / 1000) });
      expect(await last()).toEqual({ at: bed.clock.t, path: `/#/s/${s.id}` });
      // Once: not again while it is open, also not after a restart of the object.
      await bed.restart();
      expect(await bed.later(10 * MIN)).toEqual([]);
      await answer(s, id);
      expect((await last()).path).toBeNull();
      await s.state("running");
    }
  });

  it("a terminal's question once, also while the owner's pick of another device waits for the end of its reply", async () => {
    await bed.connect("machine");
    for (const pickedFirst of [true, false]) {
      const s = await bed.session(TERMINAL);
      await s.start();
      if (pickedFirst) await pick(s, machineId());
      await s.state("awaiting_permission", { terminalAsk: "question" });
      const got = pickedFirst ? [] : await bed.later(DELAY);
      if (!pickedFirst) await pick(s, machineId());
      expect(await s.view()).toMatchObject({ state: "handoff", moveAtTurnEnd: machineId(), terminalAsk: "question" });
      expect(says([...got, ...(await bed.later(DELAY)), ...(await bed.later(MIN))])).toEqual(["Claude asks you a question."]);
      await s.state("running");
      expect((await s.view()).terminalAsk).toBeUndefined();
      expect(await bed.rings()).toEqual({});
      await s.end();
      await s.release({ reason: "owner" });
    }
  });

  it("two questions of one session as two rings with one tag, so that the newer one takes the place of the older", async () => {
    const s = await bed.session();
    const first = await s.ask();
    const [a] = await bed.later(DELAY);
    await answer(s, first);
    await s.ask("edit");
    const [b] = await bed.later(DELAY);
    expect([a!.says, b!.says]).toEqual(["Claude asks before it runs a command.", "Claude asks before it changes a file."]);
    expect(b!.tag).toBe(a!.tag);
    const other = await bed.session();
    await other.ask();
    expect((await bed.later(DELAY))[0]!.tag).not.toBe(a!.tag);
  });

  it("a plan, a question as a form, and the same for every agent", async () => {
    for (const [agent, name] of [["claude", "Claude"], ["codex", "Codex"], ["gemini", "Gemini"], ["opencode", "OpenCode"]] as const) {
      const s = await bed.session({ agent });
      await s.ask("switch_mode");
      expect(says(await bed.later(DELAY))).toEqual([`${name} asks about its plan.`]);
      await s.form();
      expect(says(await bed.later(DELAY))).toEqual([`${name} asks you a question.`]);
    }
  });

  it("what only a terminal can answer, and the page learns where; the state alone rings nothing", async () => {
    const s = await bed.session(TERMINAL);
    for (const [ask, text, seen] of [
      ["permission", "Claude asks for your permission.", "permission"],
      ["question", "Claude asks you a question.", "question"],
      ["plan", "Claude asks about its plan.", "plan"],
      ["a-newer-word", "Claude asks for your permission.", "permission"],
    ] as const) {
      await s.state("awaiting_permission", { terminalAsk: ask });
      expect((await s.view()).terminalAsk).toBe(seen);
      expect(says(await bed.later(DELAY))).toEqual([text]);
      await s.state("running");
      expect((await s.view()).terminalAsk).toBeUndefined();
      expect((await last()).path).toBeNull();
    }
    await s.state("awaiting_permission");
    expect(await bed.later(DELAY)).toEqual([]);
    expect(await bed.rings()).toEqual({});
  });

  it("a reply that ends with a question, however short, also when its text comes after its end", async () => {
    const s = await bed.session();
    await s.reply("I can use the old schema.\n\n**Shall I go on?**\n");
    const [push] = await bed.later(DELAY);
    expect(push).toMatchObject({ says: "Claude asks you a question.", headers: { urgency: "high", ttl: String(DEFAULTS.pushTtlS - DELAY / 1000) } });
    // The next reply closes it.
    await s.start();
    expect((await last()).path).toBeNull();
    await s.end();
    expect(await bed.later(DELAY)).toEqual([]);
    await s.text("Which of the two?");
    expect(says(await bed.later(DELAY))).toEqual(["Claude asks you a question."]);
    // Only the last message counts, and only this reply's.
    await s.start();
    await s.text("Which one?");
    await s.text("I took the first.");
    await s.end();
    expect(await bed.later(DELAY)).toEqual([]);
    await s.start();
    await s.end();
    expect(await bed.later(DELAY)).toEqual([]);
    expect(await bed.later(DELAY)).toEqual([]);
    expect(await bed.rings()).toEqual({});
    // A message that the agent took back counts no more.
    await s.start();
    await s.text("It is done.");
    const gone = await s.text("Is it done?");
    await s.event("retract:1", "retract", { eventKeys: [gone], reason: "transcript_rewritten" });
    await s.end();
    expect(await bed.later(DELAY)).toEqual([]);
  });

  it("the end of a long reply, not of a short one", async () => {
    const s = await bed.session({ agent: "opencode" });
    await s.reply("Done.", LONG);
    expect(await bed.later(DELAY)).toEqual([]);
    expect(await bed.rings()).toEqual({});
    await s.reply("Done.", 85 * MIN);
    const [push] = await bed.later(DELAY);
    expect(push).toMatchObject({ title: "shop on Test MacBook", says: "OpenCode finished after 1 h 25 min.", headers: { urgency: "normal" } });
    await s.start(LONG + 2 * MIN);
    await s.text("I ran out of room.");
    await s.end("max_tokens");
    expect(says(await bed.later(DELAY))).toEqual(["OpenCode stopped after 7 min."]);
    // The time limit cancels a reply, and the notice before its end says so (modes.md §11).
    await s.start(6 * 60 * MIN);
    await s.text("Epoch 3 of 90.");
    await s.event(`notice:${s.turnId}`, "acp.update", { update: { sessionUpdate: "notice", severity: "warning", title: "Turn time limit reached" }, source: "runner", promptId: null, recordUuid: null, truncated: null });
    await s.end("cancelled");
    expect(says(await bed.later(DELAY))).toEqual(["OpenCode stopped after 6 h."]);
  });

  it("a reply that waited for its owner worked no longer for it", async () => {
    const s = await bed.session();
    for (const [worked, rings] of [[4000, []], [LONG + MIN, ["Claude finished after 6 min."]]] as const) {
      await s.start();
      const [first, second] = [await s.ask(), await s.form()];
      expect((await bed.later(DELAY)).length).toBe(2);
      await bed.later(10 * MIN);
      await answer(s, first);
      await ok(call("POST", `/v1/sessions/${s.id}/elicitations/${second}`, web(), { response: { action: "decline" } }));
      await s.state("running");
      bed.clock.t += worked;
      await s.text("Done.");
      await s.end();
      expect(says(await bed.later(DELAY))).toEqual(rings);
    }
  });

  it("a long reply counts from its first start, across an agent that was started again", async () => {
    const s = await bed.session();
    await s.start(8 * MIN);
    await s.end("error", "agent_crashed");
    expect(await bed.later(DELAY)).toEqual([]);
    await s.start(0, { source: "continuation" });
    await s.text("Done after all.");
    await s.end();
    expect(says(await bed.later(DELAY))).toEqual(["Claude finished after 8 min."]);
  });

  it("a session that wakes itself: never its end, and a question once until the owner answers", async () => {
    const s = await bed.session();
    await s.reply("Nothing new.", 20 * MIN, { scheduled: true });
    expect(await bed.later(DELAY)).toEqual([]);
    // The end of the owner's own long reply asks nothing, so it hides no question that comes after it.
    await s.reply("Watching the build from now on.", 20 * MIN);
    expect(says(await bed.later(DELAY))).toEqual(["Claude finished after 20 min."]);
    await s.reply("The build broke. Shall I fix it?", 0, { scheduled: true });
    expect(says(await bed.later(DELAY))).toEqual(["Claude asks you a question."]);
    await s.reply("It is still broken. Shall I fix it?", 0, { scheduled: true });
    expect(await bed.later(DELAY)).toEqual([]);
    await s.reply("Both are red now. Which one first?");
    expect(says(await bed.later(DELAY))).toEqual(["Claude asks you a question."]);
  });

  it("a sign-in that only the owner can do", async () => {
    const s = await bed.session();
    await s.start();
    await s.end("error", "agent_auth_failed");
    expect(says(await bed.later(DELAY))).toEqual(["Claude needs you to sign in."]);
    // The pause that follows it is the same news.
    await prompt(s);
    expect((await s.view()).pausedReason).toBe("agent_auth_failed");
    expect(await bed.later(DELAY)).toEqual([]);
  });

  /** The device says how its Claude is signed in, as it does every minute. */
  const status = async (peer: typeof bed.laptop, ok: boolean, kind = "subscription") => {
    bed.clock.t += DEFAULTS.deviceStatusMinIntervalMs;
    const agent = { agent: "claude", kind, method: "claude.ai", ok, cliVersion: null, adapterVersion: null, credentialSetAt: null, loginExpiresAt: null, warnings: [], checkedAt: bed.clock.t };
    peer.send({ type: "device.status", status: { agents: [agent], uptimeS: 60, warnings: [], sync: { state: "idle", namespaces: [], guards: [] } } });
    await peer.request({ type: "lease.renew", leases: [] }); // a status has no answer of its own
  };

  it("no sign-in that is there again when the ring is due, though its reply has not begun again", async () => {
    const s = await bed.session();
    await s.start();
    await s.end("error", "agent_auth_failed");
    // As when the owner signed in on a server while the reply still ran with his old key (agents.md §3.10).
    await status(bed.laptop, true);
    expect(await bed.later(DELAY)).toEqual([]);
    expect(await bed.rings()).toEqual({});
  });

  it("a sign-in that a server refused, once, whatever a computer says of its own", async () => {
    await bed.mode("cloud");
    const server = await bed.connect("machine");
    const s = await bed.session({ peer: server });
    await s.start();
    await s.end("error", "agent_auth_failed");
    await s.release();
    expect(says(await bed.later(DELAY))).toEqual(["Claude needs you to sign in."]);
    await prompt(s);
    for (let minute = 0; minute < 3; minute++) {
      await status(server, false);
      await status(bed.laptop, true);
      expect((await s.view()).pausedReason).toBe("agent_auth_failed");
      expect(await bed.later(MIN)).toEqual([]);
    }
    // The server's own word ends it (modes.md §3.2).
    await status(server, true);
    expect((await s.view()).pausedReason).toBeNull();
    expect((await server.wait((m) => m.type === "lease.granted" && m.lease.epoch > s.epoch, "the session again")).lease.sessionId).toBe(s.id);
  });

  it("one sign-in that a server refused, once for all its sessions there, and once more when it is refused again", async () => {
    await bed.mode("cloud");
    const server = await bed.connect("machine");
    const all: Held[] = [];
    for (const cwd of ["clients/shop", "clients/blog", "clients/app", "clients/site", "clients/docs"]) all.push(await bed.session({ peer: server, cwd }));
    const refuse = async (some: Held[]) => {
      for (const s of some) await s.start();
      for (const s of some) {
        await s.end("error", "agent_auth_failed");
        await s.release();
      }
    };
    await refuse(all.slice(0, 3));
    expect(await bed.later(DELAY)).toMatchObject([{ title: "cloud", says: "Claude needs you to sign in.", navigate: "http://localhost:8787/#/" }]);
    // One that fails later, and one that waits because the server now says that it has no login: still that sign-in.
    await refuse([all[3]!]);
    await all[4]!.release();
    await status(server, false, "none");
    await prompt(all[4]!);
    expect((await all[4]!.view()).pausedReason).toBe("agent_auth_missing");
    expect(await bed.later(DELAY)).toEqual([]);
    // Signed in: over for all of them, also where no prompt waited to run again.
    await status(server, true);
    expect(await bed.rings()).toEqual({});
    expect((await last()).path).toBeNull();
    // Refused again: that is news.
    await refuse([await bed.session({ peer: server, cwd: "clients/shop" })]);
    expect(await bed.later(DELAY)).toMatchObject([{ title: "shop on cloud", says: "Claude needs you to sign in." }]);
  });

  it("a sign-in that failed in a terminal, and none once its owner goes on there", async () => {
    await bed.connect("machine"); // signed in, which says nothing about the computer
    const s = await bed.session(TERMINAL);
    await s.start();
    await s.end("error", "agent_auth_failed");
    expect(says(await bed.later(DELAY))).toEqual(["Claude needs you to sign in."]);
    // He signed in there and sent the next prompt. The computer cannot tell yet: it says so once a reply has worked.
    await status(bed.laptop, false);
    await s.start();
    expect(await s.view()).toMatchObject({ state: "running", pausedReason: null });
    await status(bed.laptop, false);
    expect((await s.view()).state).toBe("running");
    await s.end();
    // Not signed in after all: the next failure is news.
    await s.start();
    await s.end("error", "agent_auth_failed");
    expect(says(await bed.later(DELAY))).toEqual(["Claude needs you to sign in."]);
  });

  it("a sign-in that fails in every reply of a loop, once, until one works again: then what the loop asks", async () => {
    const s = await bed.session(TERMINAL);
    const round = async (code: string | null, text?: string): Promise<string[]> => {
      await s.start(0, { scheduled: true });
      expect((await s.view()).state).toBe("running"); // whatever comes of it
      if (text !== undefined) await s.text(text);
      await s.end(code === null ? "end_turn" : "error", code);
      return says([...(await bed.later(DELAY)), ...(await bed.later(10 * MIN))]);
    };
    expect(await round("agent_auth_failed")).toEqual(["Claude needs you to sign in."]);
    for (let i = 0; i < 3; i++) expect(await round("agent_auth_failed")).toEqual([]);
    expect(await round(null, "Nothing new.")).toEqual([]);
    expect(await bed.rings()).toEqual({});
    // Refused again: that is news. So is the first question after it.
    expect(await round("agent_auth_failed")).toEqual(["Claude needs you to sign in."]);
    expect(await round(null, "The build broke. Shall I fix it?")).toEqual(["Claude asks you a question."]);
    // Closed in the middle of a reply that says no end: nothing is held by it.
    await s.start();
    await s.end("error", "agent_auth_failed");
    expect(says(await bed.later(DELAY))).toEqual(["Claude needs you to sign in."]);
    await s.start(0, { scheduled: true });
    await s.release();
    expect(await bed.rings()).toEqual({});
  });

  it("what a loop's reply ends with, when it began before the end of the owner's long reply had rung", async () => {
    for (const [text, code, rings] of [
      ["The build failed. Shall I fix it?", null, "Claude asks you a question."],
      [undefined, "agent_auth_failed", "Claude needs you to sign in."],
      [undefined, "internal", "Claude could not go on."],
    ] as const) {
      for (const [runs, meanwhile] of [[1000, []], [DELAY, ["Claude finished after 20 min."]]] as const) {
        const s = await bed.session(TERMINAL);
        await s.reply("I look at the build from now on.", 20 * MIN);
        bed.clock.t += 2000;
        await s.start(0, { scheduled: true });
        expect(says(await bed.later(runs))).toEqual(meanwhile);
        if (text !== undefined) await s.text(text);
        await s.end(code === null ? "end_turn" : "error", code);
        expect(says([...(await bed.later(DELAY)), ...(await bed.later(DELAY))]), `${rings} after ${runs} ms`).toEqual([rings]);
        await inApp((app) => app.run(() => app.sessions.remove(s.id))); // one cause rings once
      }
    }
  });

  it("what a loop asks once the owner has seen the end of his long reply and left, and a text that comes late", async () => {
    const s = await bed.session(TERMINAL);
    await bed.owner(true);
    await s.reply("I look at the build from now on.", 20 * MIN);
    expect(await bed.later(MIN)).toEqual([]);
    await s.reply("The build failed. Shall I fix it?", 0, { scheduled: true });
    expect(await bed.later(DEFAULTS.ownerCheckIntervalMs + 80_000)).toEqual([]);
    await bed.owner(false); // his last touch was after the long reply, and before the question
    expect(says(await bed.later(DELAY))).toEqual(["Claude asks you a question."]);
    for (const [text, rings] of [["The build failed. Shall I fix it?", "Claude asks you a question."], ["Nothing new.", "Claude finished after 20 min."]] as const) {
      const t = await bed.session(TERMINAL);
      await t.reply("I look at the build from now on.", 20 * MIN);
      bed.clock.t += 1000;
      await t.start(0, { scheduled: true });
      bed.clock.t += DELAY - 1100;
      await t.end();
      expect(await bed.later(100)).toEqual([]);
      await t.text(text);
      expect(says([...(await bed.later(DELAY)), ...(await bed.later(DELAY))])).toEqual([rings]);
    }
  });

  it("a sign-in no more, once the session is to run on a computer that is signed in", async () => {
    await bed.mode("cloud");
    const server = await bed.connect("machine");
    const s = await bed.session({ peer: server });
    await s.start();
    await s.end("error", "agent_auth_failed");
    await s.release();
    await prompt(s);
    await pick(s, laptopId());
    await status(server, false);
    await status(bed.laptop, true);
    expect((await s.view()).pausedReason).toBeNull();
    await granted(s);
    expect(await bed.later(DELAY)).toEqual([]);
    expect(await bed.rings()).toEqual({});
  });

  it("a sign-in that the device lacks", async () => {
    const s = await bed.session();
    await s.release();
    await bed.connect("laptop", { agents: [{ agent: "claude", kind: "none", ok: false }] });
    await prompt(s);
    expect((await s.view()).pausedReason).toBe("agent_auth_missing");
    expect(await bed.later(DELAY)).toMatchObject([{ title: "shop on Test MacBook", says: "Claude needs you to sign in." }]);
    // The title names the machine to sign in on, which is not where the session ran last. It was signed in at the pick.
    const server = await bed.connect("machine");
    const t = await bed.session();
    await t.release();
    await pick(t, machineId());
    await status(server, false, "none");
    await prompt(t);
    expect((await bed.later(DELAY)).filter((g) => g.navigate.endsWith(t.id))).toMatchObject([{ title: "shop on cloud", says: "Claude needs you to sign in." }]);
  });

  it("a folder that nobody trusted, of a new session", async () => {
    const request = await newSession();
    await bed.laptop.next("session.create");
    await bed.laptop.request({ type: "session.create_failed", requestId: request.requestId, error: { code: "trust_required", message: "new files", retryable: false, details: { items: HOOK, agentTrusted: false } } });
    // A request has no page of its own: the tap opens the start page. At the root of the space its name is the project.
    expect(await bed.later(DELAY)).toMatchObject([{ title: "Files on Test MacBook", says: "Claude waits until you trust this folder.", navigate: "http://localhost:8787/#/" }]);
    await ok(call("DELETE", `/v1/session-requests/${request.requestId}`, web()));
    expect((await last()).path).toBeNull();
  });

  it("a project's values that a server asks for: that is a yes, not only trust", async () => {
    const request = await newSession();
    await bed.laptop.next("session.create");
    const items = [...HOOK, { group: "values", name: "2 values in 1 file", digest: "2".repeat(64), root: "" }];
    await bed.laptop.request({ type: "session.create_failed", requestId: request.requestId, error: { code: "trust_required", message: "new files", retryable: false, details: { items, agentTrusted: false } } });
    expect(await bed.later(DELAY)).toMatchObject([{ title: "Files on Test MacBook", says: "Claude waits for your yes." }]);
    await ok(call("DELETE", `/v1/session-requests/${request.requestId}`, web()));
    expect((await last()).path).toBeNull();
  });

  it("a folder that nobody trusted, of a session that is there", async () => {
    const s = await bed.session();
    await s.release();
    await prompt(s);
    const lease = { sessionId: s.id, epoch: await granted(s) };
    await bed.laptop.request({ type: "session.trust_needed", ...lease, trust: { items: HOOK, agentTrusted: false } });
    await bed.laptop.request({ type: "lease.release", ...lease, continuation: { needed: false, reason: "none", turnState: "idle" }, resumeFrom: { agentSeq: 0, spaceSeqs: {}, transcript: null } });
    expect(await bed.later(DELAY)).toMatchObject([{ title: "shop on Test MacBook", says: "Claude waits until you trust this folder.", navigate: `http://localhost:8787/#/s/${s.id}` }]);
  });

  it("a failure that does not mend itself: one ring for one failure", async () => {
    const s = await bed.session();
    const breaks = (epoch: number, eventKey: string, code: string) =>
      bed.laptop.request({ type: "session.events", sessionId: s.id, epoch, events: [{ eventKey, type: "session.error", ts: bed.clock.t, contentHash: "0".repeat(64), data: { error: { code, message: "no", retryable: false } } }] });
    await s.start();
    await s.end("error", "internal");
    await breaks(s.epoch, "err:1", "resume_failed");
    expect((await s.view()).state).toBe("error");
    expect(says(await bed.later(DELAY))).toEqual(["Claude could not go on."]);
    expect(await bed.later(DELAY)).toEqual([]);
    // The owner tries again and no agent starts for it: that is another failure.
    await s.release();
    await prompt(s);
    await ok(call("POST", `/v1/sessions/${s.id}/retry`, web(), {}), 202);
    await breaks(await granted(s), "err:2", "agent_start_failed");
    expect(says(await bed.later(DELAY))).toEqual(["Claude could not go on."]);
    expect(await bed.later(DELAY)).toEqual([]);
  });

  it("an error, then the end of the reply that it broke: one ring too", async () => {
    const s = await bed.session();
    await s.start();
    await s.event("err:1", "session.error", { error: { code: "agent_crashed", message: "no", retryable: false } });
    await s.end("error", "internal");
    expect(says(await bed.later(DELAY))).toEqual(["Claude could not go on."]);
    expect(await bed.later(DELAY)).toEqual([]);
  });

  it("a new session on a server without a sign-in, and the start page that the tap opens lists it", async () => {
    await bed.mode("cloud");
    const server = await bed.connect("machine", { agents: [{ agent: "claude", kind: "none", ok: false }] });
    const { requestId } = await newSession();
    const listed = async () => {
      const { peer } = await bed.page();
      await peer.request({ type: "subscribe", topics: ["sessions"] });
      return { peer, requests: (await peer.wait((m) => m.type === "sessions.changed", "the list")).requests };
    };
    const { peer, requests } = await listed();
    expect(requests).toMatchObject([{ requestId, state: "pending", pausedReason: "agent_auth_missing" }]);
    expect(await bed.later(DELAY)).toMatchObject([{ title: "Files on cloud", says: "Claude needs you to sign in.", navigate: "http://localhost:8787/#/" }]);
    // Signed in: it starts, and waits for nobody any more.
    await status(server, true);
    expect((await peer.wait((m) => m.type === "sessions.changed" && m.requests !== undefined, "the new list")).requests).toEqual([]);
    expect((await server.wait((m) => m.type === "session.create", "the session")).requestId).toBe(requestId);
  });

  it("a new session that could not start", async () => {
    const request = await newSession();
    const create = await bed.laptop.next("session.create");
    bed.laptop.send({ type: "ack", replyTo: create.id });
    await bed.laptop.request({ type: "session.create_failed", requestId: request.requestId, error: { code: "create_failed", message: "npm is missing", retryable: false } });
    expect(await bed.later(DELAY)).toMatchObject([{ title: "Files on Test MacBook", says: "Claude could not go on.", navigate: "http://localhost:8787/#/" }]);
    expect(await bed.later(DELAY)).toEqual([]);
    // The tap opens the list, which has it until the owner closes it there.
    const page = await bed.page();
    await page.peer.request({ type: "subscribe", topics: ["sessions"] });
    const listed = async () => (await page.peer.wait((m) => m.type === "sessions.changed" && m.requests !== undefined, "the requests")).requests;
    expect(await listed()).toMatchObject([{ requestId: request.requestId, state: "failed", error: { code: "create_failed", message: "npm is missing" } }]);
    page.peer.messages.length = 0;
    expect((await ok(call("DELETE", `/v1/session-requests/${request.requestId}`, web()))).state).toBe("cancelled");
    expect(await listed()).toEqual([]);
    expect(await bed.rings()).toEqual({});
  });

  it("a new session that could not start, also when he uses the app: 2 minutes after his last touch at the latest", async () => {
    for (const [shows, wait] of [["another-session", DELAY], [null, TOUCHED]] as const) {
      const request = await newSession();
      const create = await bed.laptop.wait((m) => m.type === "session.create" && m.requestId === request.requestId, "the request");
      bed.laptop.send({ type: "ack", replyTo: create.id });
      const page = await bed.page();
      await bed.laptop.request({ type: "session.create_failed", requestId: request.requestId, error: { code: "create_failed", message: "no", retryable: false } });
      await page.look(shows);
      expect(await bed.later(wait - 1)).toEqual([]);
      expect((await bed.later(1)).length).toBe(1);
      page.peer.close();
    }
  });

  it("one cause once, whoever waits for it: a server that does not start, a missing sign-in, a folder nobody trusted", async () => {
    const waiting = async (...cwds: string[]): Promise<Held[]> => {
      const all: Held[] = [];
      for (const cwd of cwds) {
        all.push(await bed.session({ cwd }));
        await all.at(-1)!.release();
      }
      return all;
    };
    await bed.connect("laptop", { agents: [{ agent: "claude", kind: "none", ok: false }] });
    const [a, b, c] = await waiting("clients/shop", "clients/blog", "clients/shop");
    for (const s of [a!, b!, c!]) await prompt(s);
    // It names the machine for several projects, and a tap opens the list.
    expect(await bed.later(DELAY)).toMatchObject([{ title: "Test MacBook", says: "Claude needs you to sign in.", navigate: "http://localhost:8787/#/" }]);
    expect((await last()).path).toBe("/#/");
    // One more that comes later, and the first one gone: still the same cause.
    await prompt((await waiting("clients/app"))[0]!);
    await inApp((app) => app.run(() => app.sessions.remove(a!.id)));
    expect(await bed.later(DELAY)).toEqual([]);
    // Signed in, and out again: that is news.
    await bed.connect("laptop");
    for (const s of [b!, c!]) expect((await s.view()).pausedReason).toBeNull();
    await bed.clean();
    await bed.connect("laptop", { agents: [{ agent: "claude", kind: "none", ok: false }] });
    await prompt((await waiting("clients/shop"))[0]!);
    expect(await bed.later(DELAY)).toMatchObject([{ title: "shop on Test MacBook" }]);
  });

  it("the project of the session, wherever its agent went in it, by the name its owner gave it (state.md §17.4)", async () => {
    const { spaceId } = bed.dep.space;
    const mkdir = (path: string) => ({ op: "mkdir", path, base: { any: true }, mtimeMs: bed.clock.t });
    const changes = ["store/.git/objects", "store/src/cart"].map(mkdir);
    await ok(call("POST", `/v1/ns/${spaceId}/commit`, { token: bed.dep.laptop.token }, { idempotencyKey: nextKey(), changes, options: { autoParents: true } }));
    const at = async (cwd: string, deeper: string): Promise<Held> => {
      const s = await bed.session({ cwd });
      await bed.register(bed.laptop, s.id, { cwd: deeper });
      expect((await s.view()).cwd).toBe(deeper);
      return s;
    };
    const title = async (s: Held) => (await s.ask(), (await bed.later(DELAY)).map((g) => g.title));
    const s = await at("store", "store/src/cart");
    expect(await title(s)).toEqual(["store on Test MacBook"]);
    await ok(call("PATCH", `/v1/projects/${(await s.view()).projectId}`, web(), { name: "Web shop" }));
    expect(await title(s)).toEqual(["Web shop on Test MacBook"]);
    // In no project but the linked folder: the folder it was started in, which here never synced.
    expect(await title(await at("clients/shop", "clients/shop/src"))).toEqual(["shop on Test MacBook"]);
    expect(await title(await at("", "clients"))).toEqual(["Files on Test MacBook"]);
  });

  it("one trust for one folder, and one for each other folder", async () => {
    const refuse = async (cwd: string) => {
      const { requestId } = await ok(call("POST", "/v1/sessions", web(), { idempotencyKey: nextKey(), agent: "claude", spaceId: bed.dep.space.spaceId, cwd: "", prompt: null }), 202);
      await bed.laptop.wait((m) => m.type === "session.create" && m.requestId === requestId, "the request");
      await inApp((app) => app.run(() => void (app.sessions.get(requestId)!.cwd = cwd)));
      await bed.laptop.request({ type: "session.create_failed", requestId, error: { code: "trust_required", message: "new files", retryable: false, details: { items: HOOK, agentTrusted: false } } });
    };
    for (const cwd of ["", "", "clients/shop", ""]) await refuse(cwd);
    expect((await bed.later(DELAY)).map((g) => [g.title, g.says])).toEqual([
      ["Files on Test MacBook", "Claude waits until you trust this folder."],
      ["shop on Test MacBook", "Claude waits until you trust this folder."],
    ]);
  });

  it("holds one cause back on the page of any session that waits for it", async () => {
    await bed.connect("laptop", { agents: [{ agent: "claude", kind: "none", ok: false }] });
    const both = [await bed.session(), await bed.session()];
    for (const s of both) await s.release();
    const page = await bed.page();
    await page.look(both[1]!.id);
    for (const s of both) await prompt(s);
    expect(await bed.later(DELAY)).toEqual([]);
    expect((await bed.later(TOUCHED - DELAY)).length).toBe(1);
    expect(await bed.later(TOUCHED)).toEqual([]);
  });

  it("nothing for a request without an id, and the hub goes on telling of that session", async () => {
    const s = await bed.session();
    const page = await bed.page();
    await page.peer.request({ type: "subscribe", topics: ["sessions"] });
    await s.start();
    await bed.laptop.request({ type: "session.events", sessionId: s.id, epoch: s.epoch, events: [{ eventKey: "perm:bad", type: "permission.requested", ts: bed.clock.t, contentHash: "0".repeat(64), data: { toolCall: { kind: "execute" }, options: [] } }] });
    expect(await bed.rings()).toEqual({});
    page.peer.messages.length = 0;
    await s.state("idle");
    expect((await page.peer.wait((m) => m.type === "sessions.changed" && m.sessions.length > 0, "its state")).sessions[0].state).toBe("idle");
  });

  it("a server that is too small for the folder", async () => {
    await bed.mode("cloud");
    const s = await bed.session({ peer: await bed.connect("machine") });
    await s.event("err:1", "session.error", { error: { code: "insufficient_storage", message: "full", retryable: false, details: { limitName: "machineSpaceMaxPercent" } } });
    await s.release({ needed: true, reason: "sleep", turnState: "mid_turn" });
    expect((await s.view()).pausedReason).toBe("space_too_large");
    expect(await bed.later(DELAY)).toMatchObject([{ title: "shop on cloud", says: "Claude could not go on." }]);
  });

  it("a server that has used up its day, once something waits for it and not while the last reply still runs", async () => {
    await bed.mode("cloud");
    const s = await bed.session({ peer: await bed.connect("machine") });
    await s.start();
    await inApp((app) => app.run(() => app.machine.addApiCost(DEFAULTS.apiSpendDailyMaxUsd + 1, bed.clock.t)));
    expect(await bed.later(DELAY)).toEqual([]);
    expect((await s.view()).pausedReason).toBe("budget_exceeded");
    expect(await bed.later(DELAY)).toEqual([]);
    await s.end();
    await s.release();
    expect(await bed.later(DELAY)).toEqual([]);
    await prompt(s);
    expect(await bed.later(DELAY)).toMatchObject([{ title: "shop on cloud", says: "Claude could not go on." }]);
  });

  it("a server that did not start, as that failure and not as a computer that sleeps", async () => {
    const s = await bed.session();
    await s.start();
    bed.provider.start = () => Promise.reject(new ProviderError("provider_auth_failed", "the key is wrong"));
    await bed.laptop.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 4500 });
    await s.release({ needed: true, reason: "sleep", turnState: "mid_turn", fromDeviceId: laptopId() });
    await pick(s, machineId()); // "Continue on" the server
    const got: Got[] = [];
    for (let i = 0; i < 12; i++) got.push(...(await bed.later(10_000)));
    expect((await s.view()).pausedReason).toBe("machine_start_failed");
    expect(got).toMatchObject([{ title: "shop on cloud", says: "Claude could not go on." }]);
  });

  it("nothing for what the owner did himself, what goes on by itself, and what rang before", async () => {
    const s = await bed.session();
    for (const reason of ["cancelled", "interrupted", "handoff", "lease_lost"]) {
      await s.start(30 * MIN);
      await s.text("Shall I?");
      await s.end(reason);
      expect(await bed.rings(), reason).toEqual({});
    }
    // A question that nobody answered in time rang when it came; the pause after it is no news.
    await s.start();
    await s.ask();
    expect((await bed.later(DELAY)).length).toBe(1);
    await s.release({ needed: true, reason: "input_timeout", turnState: "awaiting_permission", fromDeviceId: laptopId() });
    expect((await s.view()).pausedReason).toBe("input_timeout");
    expect(await bed.later(DELAY)).toEqual([]);
    expect(await bed.rings()).toEqual({});
  });

  it("a computer that asks for approval, until it is answered or out of time", async () => {
    const first = await asksApproval();
    const [push] = await bed.later(DELAY);
    expect(push).toMatchObject({ title: "Test MacBook", says: "This computer asks for your approval.", navigate: `http://localhost:8787/approve#${first.requestId}`, headers: { ttl: String((first.expiresAt - bed.clock.t) / 1000) } });
    expect((await last()).path).toBe(`/approve#${first.requestId}`);
    await deny(first.requestId);
    expect(await bed.rings()).toEqual({});
    expect((await last()).path).toBeNull();
    // Approved before it is due: silent.
    const second = await asksApproval();
    await stepUp(bed.web);
    await ok(call("POST", `/v1/admin-token-requests/${second.requestId}/approve`, web(), { userCode: second.userCode }));
    expect(await bed.later(DELAY)).toEqual([]);
    // Nobody answers: the alarm at its end takes it away.
    const third = await asksApproval();
    expect((await bed.later(DELAY)).length).toBe(1);
    expect((await bed.rings())[third.requestId].due).toBe(third.expiresAt);
    expect(await bed.later(third.expiresAt - bed.clock.t)).toEqual([]);
    expect(await bed.rings()).toEqual({});
    expect((await last()).path).toBeNull();
  });

  it("a program that outlived its agent, once its keeper says so", async () => {
    const ended = async (more: Json = {}): Promise<Got[]> => {
      const job = { jobId: "b7", sessionId: null, spaceId: bed.dep.space.spaceId, cwd: "clients/shop", deviceId: bed.dep.machine.device.deviceId, ranMs: 134 * MIN, failed: false, ...more };
      await inApp(async (app) => {
        app.run(() => app.notify.jobEnded(job, bed.clock.t));
        await app.afterEntry(bed.clock.t);
      });
      return bed.later(DELAY);
    };
    expect(await ended()).toMatchObject([{ title: "shop on cloud", says: "A program ended after 2 h 14 min.", navigate: "http://localhost:8787/#/", headers: { urgency: "normal" } }]);
    expect(await ended()).toEqual([]); // one ring for one program, whoever tells of it again
    expect(says(await ended({ jobId: "b8", failed: true }))).toEqual(["A program failed after 2 h 14 min."]);
  });
});

describe("when it stays quiet (push.md §2)", () => {
  it("an answer within the first seconds, given anywhere", async () => {
    const s = await bed.session();
    // On a page.
    await s.start();
    const id = await s.ask();
    bed.clock.t += DELAY - 1;
    await answer(s, id);
    await s.state("running");
    expect(await bed.later(1)).toEqual([]);
    // In the terminal, which the computer tells.
    await s.state("awaiting_permission", { terminalAsk: "question" });
    bed.clock.t += 2000;
    await s.state("running");
    expect(await bed.later(DELAY)).toEqual([]);
    // To a question at the end of a reply: the next prompt, also while no reply to it began.
    await s.text("Shall I?");
    await s.end();
    bed.clock.t += 2000;
    await prompt(s, "yes");
    expect(await bed.later(DELAY)).toEqual([]);
    expect(await bed.rings()).toEqual({});
  });

  it("the end of a reply on a page that was touched since: seen, also when the page is gone by the time it would ring", async () => {
    const s = await bed.session();
    const page = await bed.page();
    for (const text of ["Shall I?", "Done."]) {
      await s.reply(text, 10 * MIN);
      bed.clock.t += 3000;
      await page.look(s.id);
      expect(await bed.later(DELAY)).toEqual([]);
      await page.look(s.id, 0, false);
      expect(await bed.later(30 * MIN)).toEqual([]);
      // Touched just before the end, so it is held back; read and put away before the hold is over.
      await page.look(s.id);
      bed.clock.t += 1000;
      await s.reply(text, 10 * MIN);
      expect(await bed.later(DELAY)).toEqual([]);
      await page.look(s.id, 500, false);
      expect(await bed.later(TOUCHED)).toEqual([]);
    }
    page.peer.close();
  });

  it("what stops the agent on a page that was touched since: not over, so it rings once that touch is 2 minutes old", async () => {
    const ends = (code: string) => async (s: Held) => {
      await s.start();
      await s.end("error", code);
    };
    for (const [what, stops, says] of [
      ["a permission", (s: Held) => s.ask(), "asks before it runs a command"],
      ["a plan", (s: Held) => s.ask("switch_mode"), "asks about its plan"],
      ["a form", (s: Held) => s.form(), "asks you a question"],
      ["a failure", ends("internal"), "could not go on"],
      ["a sign-in", ends("agent_auth_failed"), "needs you to sign in"],
    ] as const) {
      const s = await bed.session();
      const page = await bed.page();
      await page.look(s.id);
      bed.clock.t += 500;
      await stops(s);
      bed.clock.t += 500;
      await page.look(s.id); // the next key of what he types there
      expect(await bed.later(DELAY), what).toEqual([]);
      expect(await bed.later(TOUCHED - DELAY - 1), what).toEqual([]);
      expect((await bed.later(1)).map((g) => g.says), what).toEqual([`Claude ${says}.`]);
      expect(await bed.later(10 * MIN), what).toEqual([]);
    }
  });

  // A phone that is put away looks the same as one that goes dark by itself, so neither says that its owner saw it.
  it.each([
    ["in the back", (p: Page, s: Held, ago: number) => p.look(s.id, ago, false)],
    ["on another session", (p: Page, _s: Held, ago: number) => p.look("another-session", ago)],
    ["on the list", (p: Page, _s: Held, ago: number) => p.look(null, ago)],
    ["offline", async (p: Page) => (p.peer.close(), await sleep(50))],
  ] as const)("a page that is %s now holds what came while it was there until its last touch is 2 minutes old", async (_where, leaves) => {
    for (const [comes, says] of [
      [(s: Held) => s.reply("Which one?"), "Claude asks you a question."],
      [(s: Held) => s.reply("Done.", 10 * MIN), "Claude finished after 10 min."],
      [(s: Held) => s.ask(), "Claude asks before it runs a command."],
    ] as const) {
      const s = await bed.session();
      const page = await bed.page();
      await page.look(s.id); // the prompt is sent from here
      bed.clock.t += 20_000;
      await comes(s);
      bed.clock.t += 3000;
      await leaves(page, s, 23_000);
      expect(await bed.later(DELAY)).toEqual([]);
      expect(await bed.later(TOUCHED - 23_000 - DELAY - 1)).toEqual([]);
      expect((await bed.later(1)).map((g) => g.says)).toEqual([says]);
    }
  });

  it("an answer keeps it silent while a page that was put away holds it", async () => {
    const s = await bed.session();
    const page = await bed.page();
    await page.look(s.id);
    await s.reply("Which one?");
    await page.look(s.id, 0, false);
    await prompt(s, "the first");
    expect(await bed.later(TOUCHED)).toEqual([]);
  });

  it("a page that left before the question came holds nothing", async () => {
    const s = await bed.session();
    const page = await bed.page();
    await page.look(s.id);
    await page.look(s.id, 1000, false);
    await s.reply("Which one?");
    expect((await bed.later(DELAY)).length).toBe(1);
  });

  it("a session on a page that was touched just before: held back until that touch is 2 minutes old", async () => {
    const s = await bed.session();
    const page = await bed.page();
    await page.look(s.id);
    const touchedAt = bed.clock.t;
    bed.clock.t += 20_000;
    const id = await s.ask();
    expect(await bed.later(DELAY)).toEqual([]);
    expect((await bed.rings())[id].due).toBe(touchedAt + TOUCHED);
    expect(await bed.later(touchedAt + TOUCHED - bed.clock.t - 1)).toEqual([]);
    expect(says(await bed.later(1))).toEqual(["Claude asks before it runs a command."]);
  });

  it("rings beside a page that nobody touched, that shows something else, is in the back or lost its connection", async () => {
    const page = await bed.page();
    for (const [what, look, silent] of [
      ["left open on a desk", (s: Held) => page.look(s.id, TOUCHED), false],
      ["on another session", () => page.look("another-session"), false],
      ["on the list", () => page.look(null), false],
      ["in the back", (s: Held) => page.look(s.id, 0, false), false],
      ["without a sign of life", (s: Held) => page.look(s.id), true],
    ] as const) {
      const s = await bed.session();
      await look(s);
      if (silent) await bed.later(DEFAULTS.offlineAfterMs, [page.peer]);
      await s.ask();
      expect((await bed.later(DELAY, silent ? [page.peer] : [])).length, what).toBe(1);
    }
  });

  it("a computer's request is on no page but its own: a touch elsewhere ends nothing, and opening it does", async () => {
    const page = await bed.page();
    for (const shows of ["some-session", null]) {
      const { requestId } = await asksApproval();
      bed.clock.t += 1000;
      await page.look(shows); // he opens the app to look for it
      expect(says(await bed.later(DELAY))).toEqual(["This computer asks for your approval."]);
      await deny(requestId);
    }
    const third = await asksApproval();
    bed.clock.t += 1000;
    expect((await ok(call("GET", `/v1/admin-token-requests/${third.requestId}`, web()))).state).toBe("pending");
    expect(await bed.later(DELAY)).toEqual([]);
    expect(await bed.rings()).toEqual({});
    await inApp((app) => app.run(() => app.db.run("DELETE FROM atr")));
  });

  it("no page holds back what a new computer or a new server asks: its owner has put the phone away and works over there", async () => {
    const page = await bed.page();
    for (const [who, path] of [["computer", "/#/"], ["server", "/#/machines?connect=1"]] as const) {
      await page.look(null);
      await inApp((app) => app.run(() => app.notify.deviceAsks(`new:${who}`, "fsn1", who, path, bed.clock.t + 10 * MIN, bed.clock.t)));
      expect(says(await bed.later(DELAY))).toEqual([`This ${who} asks for your approval.`]);
      expect((await last()).path).toBe(path);
      await inApp((app) => app.run(() => app.notify.close(`new:${who}`)));
    }
  });

  it("a program that asks for approval again after each no rings three times, until the first one would have expired", async () => {
    const ask = () => call("POST", "/v1/admin-token-requests", { token: bed.dep.laptop.token }, { purpose: "x" });
    const first: Json = await ok(ask(), 201);
    let rang = 0;
    for (let i = 0; i < 20; i++) {
      const id = i === 0 ? first.requestId : ((await (await ask()).json()) as Json).requestId;
      rang += (await bed.later(DELAY)).length;
      if (id !== undefined) await deny(id);
    }
    expect(rang).toBe(3);
    expect((await ask()).status).toBe(429);
    bed.clock.t = first.expiresAt;
    await ok(ask(), 201);
  });

  it("a page put away and a computer that nobody uses any more: the later of the two counts", async () => {
    const s = await bed.session(TERMINAL);
    const page = await bed.page();
    await bed.owner(true);
    await page.look(s.id);
    await s.ask();
    await page.look(s.id, 1000, false);
    expect(await bed.later(DELAY)).toEqual([]);
    await bed.owner(false);
    expect(await bed.alarm()).toEqual([]);
    expect((await bed.later(TOUCHED)).length).toBe(1);
  });

  it("a terminal's question while somebody uses its computer: once nobody does, it rings", async () => {
    const s = await bed.session(TERMINAL);
    await bed.owner(true);
    await s.start();
    await s.state("awaiting_permission", { terminalAsk: "plan" });
    expect(await bed.later(DELAY)).toEqual([]);
    expect(await bed.later(TOUCHED)).toEqual([]);
    expect(await bed.later(TOUCHED)).toEqual([]);
    await bed.owner(false);
    expect(says(await bed.alarm())).toEqual(["Claude asks about its plan."]);
    // A permission that the phone can answer waits in the same way.
    await s.state("running");
    await bed.owner(true);
    const id = await s.ask();
    expect(await bed.later(DELAY)).toEqual([]);
    await bed.owner(false);
    expect(says(await bed.alarm())).toEqual(["Claude asks before it runs a command."]);
    // And so does a failure: whoever sits there may look at another window.
    await answer(s, id);
    await s.state("running");
    await bed.owner(true);
    await s.end("error", "internal");
    expect(await bed.later(DELAY)).toEqual([]);
    expect(await bed.later(3 * MIN)).toEqual([]);
    await bed.owner(false);
    expect(says(await bed.alarm())).toEqual(["Claude could not go on."]);
  });

  it("does not ring earlier because the owner left: the first seconds count for an answer", async () => {
    const s = await bed.session(TERMINAL);
    await bed.owner(true);
    await s.state("awaiting_permission", { terminalAsk: "question" });
    bed.clock.t += 1000;
    await bed.owner(false);
    expect(await bed.alarm()).toEqual([]);
    expect(says(await bed.later(DELAY - 1000))).toEqual(["Claude asks you a question."]);
  });

  it("the end of a reply in a terminal: seen by whoever used the computer after it, else it rings when he is gone", async () => {
    const s = await bed.session(TERMINAL);
    await bed.owner(true);
    await s.reply("Shall I?");
    expect(await bed.later(DELAY)).toEqual([]);
    expect(await bed.later(3 * MIN)).toEqual([]);
    await bed.owner(false); // his last use was 2 minutes ago, after the reply ended
    expect(await bed.alarm()).toEqual([]);
    expect(await bed.later(TOUCHED)).toEqual([]);
    // He typed the prompt and left; the reply ended with a question 5 seconds later. His computer looks only every
    // ownerCheckIntervalMs, so it can say that late that nobody is there.
    await bed.owner(true);
    await bed.later(5000);
    await s.reply("Shall I?");
    expect(await bed.later(DELAY)).toEqual([]);
    expect(await bed.later(TOUCHED + DEFAULTS.ownerCheckIntervalMs - 5000 - DELAY)).toEqual([]);
    await bed.owner(false);
    expect(says(await bed.alarm())).toEqual(["Claude asks you a question."]);
  });

  it("nobody is there when the terminal's computer is off", async () => {
    const s = await bed.session(TERMINAL);
    await bed.owner(true);
    await s.reply("Done.", 30 * MIN);
    bed.laptop.close();
    await sleep(50);
    expect(says(await bed.later(DEFAULTS.wsCloseGraceMs))).toEqual(["Claude finished after 30 min."]);
  });

  it("the end of a reply in a terminal that was closed since: seen, also when it failed", async () => {
    const s = await bed.session(TERMINAL);
    await s.reply("Shall I?");
    await bed.register(bed.laptop, s.id);
    expect(await bed.later(DELAY)).toEqual([]);
    expect(await bed.later(TOUCHED)).toEqual([]);
    // Its owner read it and quit, or a script ran `claude -p` and goes on.
    for (const code of ["internal", "agent_auth_failed"]) {
      const f = await bed.session(TERMINAL);
      await f.start();
      await f.end("error", code);
      await bed.register(bed.laptop, f.id);
      expect(await bed.later(DELAY)).toEqual([]);
      expect(await bed.later(TOUCHED)).toEqual([]);
    }
    // One that was closed before it ended says nothing about its owner.
    await s.reply("Shall I?");
    expect((await bed.later(DELAY)).length).toBe(1);
  });

  it("with a switch off nothing goes out, and the app goes nowhere for it", async () => {
    const s = await bed.session();
    const set = async (patch: Json) => expect(await ok(call("PATCH", "/v1/push", web(), patch))).toMatchObject(patch);
    await set({ waits: false });
    const before = await last();
    await s.ask();
    expect(await bed.later(DELAY)).toEqual([]);
    expect(await bed.status()).toMatchObject({ last: before, open: [] });
    await s.reply("Done.", 10 * MIN);
    expect(says(await bed.later(DELAY))).toEqual(["Claude finished after 10 min."]);
    await set({ waits: true, finished: false });
    // On again: what counted as sent stays silent.
    expect(await bed.later(10 * MIN)).toEqual([]);
    await s.reply("Done.", 10 * MIN);
    expect(await bed.later(DELAY)).toEqual([]);
    await s.reply("Shall I?");
    expect(says(await bed.later(DELAY))).toEqual(["Claude asks you a question."]);
    await set({ finished: true });
  });
});

describe("what the app shows of it (push.md §7, §8)", () => {
  const path = (s: Held) => `/#/s/${s.id}`;
  const open = async () => (await bed.status()).open;

  it("the pages of all that rang and still waits, and the newest", async () => {
    const [a, b] = [await bed.session(), await bed.session()];
    const id = await a.ask();
    await bed.later(DELAY);
    await b.reply("Done.", 10 * MIN);
    expect(await open()).toEqual([path(a)]); // it has not rung yet
    await bed.later(DELAY);
    expect(await open()).toEqual([path(a), path(b)]);
    expect((await last()).path).toBe(path(b));
    await answer(a, id);
    expect(await open()).toEqual([path(b)]);
    // Nobody can act on it after a day.
    await bed.later(DEFAULTS.pushTtlS * 1000);
    expect(await open()).toEqual([]);
  });

  it("what only tells, until its page was used after it came; not when that page only came to the front", async () => {
    const page = await bed.page();
    for (const uses of [(s: Held) => page.look(s.id), (s: Held) => page.look(s.id, 5000, false), () => page.look("another-session", 5000)]) {
      const s = await bed.session();
      await s.reply("Done.", 10 * MIN);
      expect((await bed.later(DELAY)).length).toBe(1);
      bed.clock.t += MIN;
      // The tap on this notification can have brought the page here, and it asks now which one to show.
      await page.look(s.id);
      expect([(await last()).path, await open()]).toEqual([path(s), [path(s)]]);
      bed.clock.t += 5000;
      await uses(s);
      expect([(await last()).path, await open()]).toEqual([null, []]);
      await page.look(null);
    }
  });

  it("what stops the agent, until it is answered, also after a look; and a touch before the end says nothing about it", async () => {
    const page = await bed.page();
    const s = await bed.session();
    const id = await s.ask();
    await bed.later(DELAY);
    await page.look(s.id);
    await page.look(s.id, 0, false);
    expect((await last()).path).toBe(path(s));
    await answer(s, id);
    expect((await last()).path).toBeNull();
    // Left open on a desk, and put away without a touch since the reply ended.
    await page.look(s.id);
    bed.clock.t += TOUCHED;
    await s.reply("Done.", 10 * MIN);
    expect((await bed.later(DELAY)).length).toBe(1);
    await page.look(s.id, TOUCHED + DELAY, false);
    expect((await last()).path).toBe(path(s));
  });

  it("a look ends the tries for browsers that did not get it yet", async () => {
    const works = bed.push.answer;
    bed.push.answer = () => new Response(null, { status: 503 });
    const page = await bed.page();
    const s = await bed.session();
    await s.reply("Done.", 10 * MIN);
    expect((await bed.later(DELAY)).length).toBe(1);
    bed.push.answer = works;
    await page.look(s.id);
    await page.look(s.id, 0, false);
    expect(await bed.later(DEFAULTS.pushRetryDelaysMs[0])).toEqual([]);
  });
});

describe("a computer that left a reply unfinished (push.md §3)", () => {
  const AFTER = DEFAULTS.notifySleepAfterMs;
  /** What the daemon does at sleep: it says so, then lets the sessions go with what they had left. */
  async function lidCloses(...sessions: Held[]): Promise<void> {
    expect((await bed.laptop.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 4500 })).type).toBe("ack");
    for (const s of sessions) await s.release({ needed: true, reason: "sleep", turnState: "mid_turn", fromDeviceId: laptopId() });
  }

  it("rings a minute after the lid closed, once", async () => {
    const s = await bed.session();
    await s.start();
    await lidCloses(s);
    expect((await s.view()).pausedReason).toBe("laptop_away");
    expect(await bed.later(AFTER - 1)).toEqual([]);
    expect(await bed.later(1)).toMatchObject([{ title: "shop on Test MacBook", says: "The computer fell asleep in the middle of a reply.", navigate: `http://localhost:8787/#/s/${s.id}` }]);
    expect(await bed.later(10 * MIN)).toEqual([]);
    expect((await last()).path).toBe(`/#/s/${s.id}`);
    expect((await bed.laptop.request({ type: "presence.awake" })).type).toBe("ack");
    expect((await last()).path).toBeNull();
  });

  it("does not ring when the lid opened again", async () => {
    for (const back of [() => bed.laptop.request({ type: "presence.awake" }), () => bed.connect("laptop")]) {
      const s = await bed.session();
      await s.start();
      await lidCloses(s);
      await bed.later(AFTER - 5000);
      await back();
      expect(await bed.later(5000)).toEqual([]);
      expect(await bed.rings()).toEqual({});
    }
  });

  it("takes the place of a question that was open", async () => {
    const s = await bed.session();
    await s.start();
    await s.ask();
    expect((await bed.later(DELAY)).length).toBe(1);
    await lidCloses(s);
    expect(Object.keys(await bed.rings())).toEqual([`asleep:${laptopId()}`]);
    expect(says(await bed.later(AFTER))).toEqual(["The computer fell asleep in the middle of a reply."]);
  });

  it("stays quiet when a page that shows the session was touched since", async () => {
    const [s, t] = [await bed.session(), await bed.session()];
    const page = await bed.page();
    await s.start();
    await lidCloses(s);
    await bed.later(10_000);
    await page.look(t.id);
    expect((await bed.rings())[`asleep:${laptopId()}`].rang).toBeUndefined();
    await page.look(s.id);
    await page.look(null, 0, false);
    expect(await bed.later(AFTER)).toEqual([]);
  });

  it("of several replies is on no session's page: a touch there ends nothing, and one on the list holds it back", async () => {
    for (const [shows, held] of [["a-session-on-the-server", false], [null, true]] as const) {
      const three = [await bed.session(), await bed.session(), await bed.session()];
      const page = await bed.page();
      for (const s of three) await s.start();
      await lidCloses(...three);
      expect(await bed.later(AFTER - 5000)).toEqual([]);
      await page.look(shows);
      expect((await bed.later(5000)).length).toBe(held ? 0 : 1);
      expect((await bed.later(TOUCHED - 5000)).length).toBe(held ? 1 : 0);
      await bed.clean();
    }
  });

  it("rings also when the sleep overtook the first state of the reply", async () => {
    const s = await bed.session();
    expect((await bed.laptop.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 4500 })).type).toBe("ack");
    await s.release({ needed: true, reason: "sleep", turnState: "mid_turn", fromDeviceId: laptopId() });
    expect(await bed.later(AFTER - 1)).toEqual([]);
    expect(says(await bed.later(1))).toEqual(["The computer fell asleep in the middle of a reply."]);
    // One that is awake again when its late release comes in left nothing behind.
    await bed.connect("laptop");
    const t = await bed.session();
    await t.start();
    await t.release({ needed: true, reason: "sleep", turnState: "mid_turn", fromDeviceId: laptopId() });
    expect(await bed.rings()).toEqual({});
  });

  it("rings also when the computer vanished with a prompt that it had taken", async () => {
    const s = await bed.session();
    await prompt(s);
    const sent = await bed.laptop.wait((m) => m.type === "session.prompt" && m.sessionId === s.id, "the prompt");
    bed.laptop.send({ type: "ack", replyTo: sent.id });
    await bed.laptop.request({ type: "lease.renew", leases: [] }); // the hub has the ack
    const gone = [bed.laptop];
    expect(await bed.later(DEFAULTS.leaseTtlMs, gone)).toEqual([]);
    expect(says(await bed.later(DELAY, gone))).toEqual(["The computer cannot be reached. A reply waits there."]);
  });

  it("counts several replies in one ring, and only those that this sleep cut", async () => {
    const old = await bed.session();
    await old.start();
    await old.ask();
    await old.release({ needed: true, reason: "input_timeout", turnState: "awaiting_permission", fromDeviceId: laptopId() });
    await bed.later(60 * MIN);
    const three = [await bed.session(), await bed.session(), await bed.session()];
    for (const s of three) await s.start();
    await lidCloses(...three);
    const [push, ...more] = await bed.later(AFTER);
    expect(more).toEqual([]);
    expect(push).toMatchObject({ title: "Test MacBook", says: "The computer fell asleep in the middle of 3 replies.", navigate: "http://localhost:8787/#/" });
  });

  it("an idle session rings nothing", async () => {
    const s = await bed.session();
    await lidCloses();
    await s.release({ reason: "sleep", fromDeviceId: laptopId() }); // what a daemon says of a session without a reply
    expect(await bed.rings()).toEqual({});
  });

  it("a session that goes on elsewhere rings nothing", async () => {
    const machine = await bed.connect("machine");
    const s = await bed.session();
    await s.start();
    await lidCloses(s);
    await pick(s, machineId());
    const grant = await machine.wait((m: Json) => m.type === "lease.granted" && m.lease.sessionId === s.id, "the grant");
    machine.send({ type: "ack", replyTo: grant.id });
    await machine.request({ type: "session.state", sessionId: s.id, epoch: grant.lease.epoch, state: "running" });
    expect(await bed.later(AFTER)).toEqual([]);
    expect(await bed.rings()).toEqual({});
  });

  it("a session that would go on elsewhere and cannot rings as that failure alone", async () => {
    const s = await bed.session();
    await s.start();
    await pick(s, machineId(), "turn_end"); // the lid closes first, and the server has used up its day meanwhile
    await inApp((app) => app.run(() => app.machine.addApiCost(DEFAULTS.apiSpendDailyMaxUsd + 1, bed.clock.t)));
    await lidCloses(s);
    expect((await s.view()).pausedReason).toBe("budget_exceeded");
    expect(await bed.later(DELAY)).toMatchObject([{ title: "shop on cloud", says: "Claude could not go on." }]);
    expect(await bed.later(AFTER)).toEqual([]);
  });

  it("a computer that vanished without a word rings when its lease has expired", async () => {
    const s = await bed.session();
    await s.start();
    const gone = [bed.laptop];
    expect(await bed.later(DEFAULTS.leaseTtlMs, gone)).toEqual([]);
    expect(await bed.later(DELAY, gone)).toMatchObject([{ title: "shop on Test MacBook", says: "The computer cannot be reached. A reply waits there." }]);
    await bed.connect("laptop");
    expect((await last()).path).toBeNull();
  });

  it("a lease that ends for another reason tells of no computer that is gone", async () => {
    for (const lost of ["superseded", "device_revoked"] as const) {
      const s = await bed.session();
      await s.start();
      await inApp((app) => app.run(() => app.sessions.expire(app.sessions.require(s.id), bed.clock.t, lost, "lease_expired")));
      expect(await bed.rings(), lost).toEqual({});
    }
  });

  it("so does a server", async () => {
    // An own server that is off comes back by its owner's hand: the hub cannot start it.
    await inApp((app) => Object.defineProperty(app.machine, "kind", { value: "own", configurable: true }));
    await bed.mode("cloud");
    const machine = await bed.connect("machine");
    const both = [await bed.session({ peer: machine }), await bed.session({ peer: machine })];
    for (const s of both) await s.start();
    machine.close();
    await sleep(50);
    expect(await bed.later(DEFAULTS.leaseTtlMs)).toEqual([]);
    expect((await both[0]!.view()).pausedReason).toBe("machine_offline");
    const got = await bed.later(DELAY);
    await inApp((app) => void delete (app.machine as unknown as Json).kind);
    expect(got).toMatchObject([{ title: "cloud", says: "The server cannot be reached. 2 replies wait there." }]);
  });

  it("a server that its owner stops rings nothing, though a reply waits there", async () => {
    const machine = await bed.connect("machine");
    const s = await bed.session({ peer: machine });
    await s.start();
    await ok(call("POST", "/v1/machine/stop", web(), { force: true }), 202);
    await machine.next("device.drain");
    await s.release({ needed: true, reason: "shutdown", turnState: "mid_turn", fromDeviceId: machineId() });
    machine.close();
    await sleep(50);
    expect((await s.view()).pausedReason).toBe("machine_offline");
    expect([...(await bed.later(AFTER)), ...(await bed.later(DELAY))]).toEqual([]);
    expect(await bed.rings()).toEqual({});
  });

  it("a server that is shut down in order says so, and rings a minute later unless it is back", async () => {
    await inApp((app) => Object.defineProperty(app.machine, "kind", { value: "own", configurable: true }));
    await bed.mode("cloud");
    const got: Got[][] = [];
    for (const back of [false, true]) {
      const machine = await bed.connect("machine");
      const s = await bed.session({ peer: machine });
      await s.start();
      await machine.request({ type: "presence.sleeping", reason: "shutdown", flushBudgetMs: 10_000 });
      await s.release({ needed: true, reason: "shutdown", turnState: "mid_turn", fromDeviceId: bed.dep.machine.device.deviceId });
      machine.close();
      await sleep(50);
      got.push(await bed.later(AFTER - 1));
      if (back) await bed.connect("machine");
      got.push(await bed.later(1));
      await bed.clean();
      await bed.mode("cloud");
    }
    await inApp((app) => void delete (app.machine as unknown as Json).kind);
    expect(got.map(says)).toEqual([[], ["The server cannot be reached. A reply waits there."], [], []]);
  });
});

it("the answers of GET /v1/push fit the contract", async () => {
  expectFits(await bed.status(), "PushStatus");
});
