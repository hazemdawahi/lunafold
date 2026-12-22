// What leaves the hub (push.md §5, §9): a session that is full of marks, in its title, the folders above its project,
// a command, a file, a diff, a question, its options, a reply and an error, rings in every way there is. The helper's
// fake push service takes every request the hub makes, lets it go to no other host, allows only the contract's headers
// and checks each text against contracts/schema/push.json. Here, no mark may be anywhere in it, nor an address in a log.
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { call, ok, type Json } from "./helpers/client.ts";
import { expectFits, MIN, PushBed, type Got, type Held } from "./helpers/push.ts";

const MARK = "Zq7secret";
const DELAY = DEFAULTS.notifyDelayMs;
const bed = new PushBed();
const logged: string[] = [];
const decoder = new TextDecoder("latin1");

/** Everything that went out, as text: the address, the headers, the bytes and what the browser reads. */
const outside = (got: Got[]) => got.map((g) => [g.endpoint, JSON.stringify(g.headers), decoder.decode(g.body), g.text].join("\n")).join("\n");

function expectClean(got: Got[], rings: number): void {
  expect(got.length).toBe(rings);
  expect(outside(got).toLowerCase()).not.toContain(MARK.toLowerCase());
  expect(outside(got)).not.toContain(btoa(MARK).slice(0, 10));
  for (const g of got) {
    expect(g.title).toBe("shop on Test MacBook");
    // The length says nothing about what a push says.
    expect(g.body.byteLength).toBe(got[0]!.body.byteLength);
  }
}

async function marked(agent = "claude"): Promise<Held> {
  const s = await bed.session({ agent, cwd: `${MARK}/clients/shop` });
  await s.event(`title:${MARK}`, "acp.update", { update: { sessionUpdate: "session_info_update", title: `${MARK} title` }, source: "transcript", promptId: null, recordUuid: null, truncated: null });
  await ok(call("PATCH", `/v1/sessions/${s.id}`, { cookie: bed.web.cookie }, { title: `${MARK} my own title` }));
  await s.start(20 * MIN, { prompt: [{ type: "text", text: `${MARK} prompt` }] });
  return s;
}

beforeAll(async () => {
  for (const level of ["log", "info", "warn", "error", "debug"] as const) vi.spyOn(console, level).mockImplementation((...args: unknown[]) => void logged.push(args.map(String).join(" ")));
  await bed.open();
  await bed.turnOn(await bed.push.browser("fcm.googleapis.com"));
});
afterEach(() => bed.clean());
afterAll(async () => {
  await bed.close();
  vi.restoreAllMocks();
});

describe("nothing leaks (push.md §5)", () => {
  it("from a permission, whatever its tool, its command, its file and its diff say", async () => {
    const s = await marked();
    for (const kind of ["execute", "edit", "delete", "move", "fetch", "switch_mode", MARK, null]) {
      await s.ask(kind, {
        title: `rm -rf ${MARK}`,
        rawInput: { command: `curl https://${MARK}.example`, file_path: `/Users/sam/${MARK}.env` },
        content: [{ type: "diff", path: `/Users/sam/${MARK}.ts`, oldText: MARK, newText: `${MARK}2` }, { type: "content", content: { type: "text", text: `${MARK} plan` } }],
        locations: [{ path: `/Users/sam/${MARK}.ts` }],
      });
      expectClean(await bed.later(DELAY), 2);
    }
  });

  it("from a question and its options, and from what a terminal asks", async () => {
    const s = await marked("codex");
    await s.form(`${MARK}: which database?`);
    expectClean(await bed.later(DELAY), 2);
    const t = await marked();
    await t.state("awaiting_permission", { terminalAsk: MARK, snapshot: { title: `${MARK} title`, configOptions: [MARK], usage: null } });
    expectClean(await bed.later(DELAY), 2);
  });

  it("from a reply, its end, its question and its error", async () => {
    const s = await marked("gemini");
    await s.text(`The password is ${MARK}. Shall I store it in ${MARK}.env?`);
    await s.end();
    expectClean(await bed.later(DELAY), 2);
    await s.start(20 * MIN);
    await s.text(`Done with ${MARK}.`);
    await s.end();
    expectClean(await bed.later(DELAY), 2);
    for (const code of ["internal", "agent_auth_failed"]) {
      await s.start();
      await s.event(`turn:${s.turnId}:end`, "turn.ended", { turnId: s.turnId, stopReason: "error", error: { code, message: `${MARK} key refused`, retryable: false, details: { path: MARK } } });
      expectClean(await bed.later(DELAY), 2);
    }
    const t = await marked();
    await t.event("err:1", "session.error", { error: { code: "internal", message: `${MARK} broke`, retryable: false } });
    expectClean(await bed.later(DELAY), 2);
  });

  it("from a computer that fell asleep in the middle of it", async () => {
    const s = await marked();
    await bed.laptop.request({ type: "presence.sleeping", reason: "system_sleep", flushBudgetMs: 4500 });
    await s.release({ needed: true, reason: "sleep", turnState: "mid_turn", pendingPaths: [`${MARK}.ts`], fromDeviceId: bed.dep.laptop.device.deviceId });
    expectClean(await bed.later(DEFAULTS.notifySleepAfterMs), 2);
  });

  it("from an agent or a tool that names itself badly", async () => {
    const s = await bed.session({ agent: "constructor" });
    await s.ask("__proto__");
    const got = await bed.later(DELAY);
    expect(got.map((g) => g.says)).toEqual(["Constructor asks for your permission.", "Constructor asks for your permission."]);
  });
});

it("an address, its keys and the hub's own key are in no log and in no answer", async () => {
  const other = await bed.push.browser("fcm.googleapis.com");
  await bed.turnOn(other);
  bed.push.answer = (endpoint) => (endpoint === bed.phone.endpoint ? Promise.reject(new Error("no route to host")) : new Response("bad", { status: 400 }));
  await (await bed.session()).ask();
  expect((await bed.later(DELAY)).length).toBe(3);
  const res = await call("POST", "/v1/push/addresses", { cookie: bed.web.cookie }, { endpoint: `https://${MARK}.example/x`, keys: other.keys });
  const answers = [await res.text(), JSON.stringify(await bed.status())];
  const status: Json = JSON.parse(answers[1]!);
  expectFits(status, "PushStatus");
  for (const secret of [bed.phone, other].flatMap((b) => [b.endpoint, b.keys.auth, b.keys.p256dh])) {
    expect(answers.join("\n")).not.toContain(secret);
    expect(logged.join("\n")).not.toContain(secret);
  }
  expect(JSON.stringify(status)).not.toMatch(/endpoint|auth|p256dh|wss_|psk_/);
});
