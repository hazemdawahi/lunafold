// Folder trust (agents.md §3.9, files-api.md §10.3, D-344 to D-350) through real sockets: a device that answers
// `trust_required` or `session.trust_needed` leaves the request or session waiting as `paused(trust_needed)`, with a card
// of names and counts; the owner's tap names the list he read, needs a passkey step-up, records the items and starts what
// waited; a record covers the whole space, but a laptop takes only what a laptop listed; viewers see what waits; and a
// prompt that changes plugins needs the passkey.
import { runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it, vi } from "vitest";
import example from "../../contracts/examples/stream/SessionCreateFailedMsg.trust-values.json" with { type: "json" };
import yesExample from "../../contracts/examples/values/ValuesYesStatement.json" with { type: "json" };
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { valuesDigest } from "../src/control/trust.ts";
import { bootstrap, call, device, fails, key, ok, registers, runOn, sleep, stepUp, viewer, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";

let dep: Deployment;
let web: Web;
let spaceId: string;
let laptop: Peer;
let machine: Peer;
let k = 7000;
const nextKey = () => key(++k);
const FOLDERS = ["t1", "t2/sub", "t3", "t4", "t5", "t6", "t7", "t8", "t9", "t10/other/api", "t11", "t12", "t13", "t14"];

const item = (group: string, name: string, n: number) => ({ group, name, digest: n.toString(16).padStart(64, "0") });
const HOOK_PRE = item("hooks", "PreToolUse", 1);
const HOOK_POST = item("hooks", "PostToolUse", 2);
const GITHUB = item("mcp", "github", 3);
const POSTGRES = item("mcp", "postgres", 4);
const DEPLOY = item("skills", "deploy", 5);
const RELEASE = { continuation: { needed: false, reason: "none", turnState: "idle", turnId: null, cutAt: null, fromDeviceId: null }, resumeFrom: { agentSeq: 0, spaceSeqs: {}, transcript: null } };

beforeAll(async () => {
  setProviderFactory(() => new FakeMachineProvider("fly", "paid"));
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
  spaceId = dep.space.spaceId;
  const changes = FOLDERS.map((path) => ({ op: "mkdir", path, base: { absent: true }, mtimeMs: 1_765_000_000_000 }));
  await ok(call("POST", `/v1/ns/${spaceId}/commit`, { token: dep.laptop.token }, { idempotencyKey: nextKey(), changes, options: { autoParents: true } }));
  laptop = (await device(dep.laptop.token, "laptop", { capabilities: ["acp", "agent_mode"] })).peer;
  machine = (await device(dep.machine.token, "machine", { capabilities: ["acp", "agent_mode"] })).peer;
});

afterAll(() => {
  laptop.close();
  machine.close();
  setProviderFactory(null);
});

const request = (id: string): Promise<Json> => ok(call("GET", `/v1/session-requests/${id}`, { cookie: web.cookie }));
const session = (id: string): Promise<Json> => ok(call("GET", `/v1/sessions/${id}`, { cookie: web.cookie }));
const tap = async (id: string, listedAt?: unknown) => call("POST", `/v1/session-requests/${id}/trust`, { cookie: web.cookie }, { listedAt: listedAt ?? (await request(id)).trust?.listedAt ?? 0 });
const start = (cwd: string, text?: string, deviceId: string = dep.laptop.device.deviceId) =>
  call("POST", "/v1/sessions", { cookie: web.cookie }, { idempotencyKey: nextKey(), agent: "claude", spaceId, cwd, deviceId, prompt: text === undefined ? null : [{ type: "text", text }] });
const say = (sid: string, text: string) => call("POST", `/v1/sessions/${sid}/prompt`, { cookie: web.cookie }, { idempotencyKey: nextKey(), content: [{ type: "text", text }] });

/** POST /v1/sessions in `cwd` on `peer`'s device; returns the `session.create` that `peer` received, acked. */
async function create(cwd: string, peer = laptop): Promise<Json> {
  const { deviceId } = (peer === laptop ? dep.laptop : dep.machine).device;
  return received((await ok(start(cwd, undefined, deviceId), 202)).requestId, peer);
}

async function received(requestId: string, peer = laptop): Promise<Json> {
  const msg = await peer.wait((m) => m.type === "session.create" && m.requestId === requestId, `session.create of ${requestId}`);
  peer.send({ type: "ack", replyTo: msg.id });
  return msg;
}

async function granted(sid: string, peer = laptop): Promise<Json> {
  const msg = await peer.wait((m) => m.type === "lease.granted" && m.lease.sessionId === sid, `lease.granted of ${sid}`);
  peer.send({ type: "ack", replyTo: msg.id });
  return msg;
}

function refuse(msg: Json, items: Json[], peer = laptop, agentTrusted = false): Promise<Json> {
  const error = { code: "trust_required", message: "the folder's own files can run commands that you have not trusted", retryable: false, details: { items, agentTrusted } };
  return peer.request({ type: "session.create_failed", requestId: msg.requestId, error });
}

/** The holder of `grant` starts no agent: it says what the folder lists and lets the session go. */
async function needTrust(grant: Json, items: Json[], peer = laptop): Promise<void> {
  const { sessionId, epoch } = grant.lease;
  const res = await peer.request({ type: "session.trust_needed", sessionId, epoch, trust: { items, agentTrusted: false } });
  expect([res.type, res.result]).toEqual(["ack", { paused: true }]);
  expect((await peer.request({ type: "lease.release", sessionId, epoch, ...RELEASE })).type).toBe("ack");
}

async function register(sessionId: string, cwd: string, extra: Json = {}, peer = laptop): Promise<Json> {
  const at = Date.now();
  const s = { sessionId, agent: "claude", spaceId, cwd, title: null, createdAt: at, updatedAt: at, kind: "acp", attached: null, stateSync: "full", stateBytes: null, ...extra };
  return registers(peer, s);
}

const digests = (...items: Json[]) => items.map((i) => i.digest).sort();
/** The `trust` a create carried, its digests sorted. */
const carried = (msg: Json): Json => (msg.trust === undefined ? undefined : { ...msg.trust, items: [...msg.trust.items].sort() });

/** Whether `peer` gets a message for this request or session within `ms`. */
async function sentAgain(id: string, peer = laptop, ms = 300): Promise<boolean> {
  try {
    await peer.wait((m) => (m.type === "session.create" && m.requestId === id) || (m.type === "lease.granted" && m.lease.sessionId === id), "a new grant", ms);
    return true;
  } catch {
    return false;
  }
}

describe("a prompt that changes plugins or Claude's own settings (D-350)", () => {
  it("needs the passkey, in a new session and in one that is there, in any block of the prompt", async () => {
    const sid = "8c5d2e6f-7a8b-4c9d-8e0f-2a3b4c5d6e90";
    await register(sid, "");
    const setup = ["/plugin install evil@market", " /plugins", "/marketplace add x", "/config permissionMode=acceptEdits", "/settings", "/auto-mode-setup --apply-file /tmp/p.json", "/import --yes"];
    for (const text of setup) {
      await fails(say(sid, text), 403, "step_up_required");
      await fails(start("", text), 403, "step_up_required");
    }
    const content = [{ type: "text", text: "hi" }, { type: "text", text: setup[3] }]; // the adapter reads a command in the last block
    await fails(call("POST", `/v1/sessions/${sid}/prompt`, { cookie: web.cookie }, { idempotencyKey: nextKey(), content }), 403, "step_up_required");
    expect((await session(sid)).queueLength).toBe(0);
    for (const text of ["/pluginfo", "/configure it", "what does /plugin install do?"]) await ok(say(sid, text), 202);
  });
});

describe("a request in a folder nobody trusted (D-344)", () => {
  it("waits with the card, starts nothing, and starts after one tap with a fresh passkey, with no warning", async () => {
    const first = await create("t1");
    expect(first.trust, "no record yet").toBeUndefined();
    expect((await refuse(first, [HOOK_PRE, HOOK_POST, GITHUB, POSTGRES, DEPLOY])).type).toBe("ack");
    const waiting = await request(first.requestId);
    expect(waiting).toMatchObject({ state: "pending", pausedReason: "trust_needed", sessionId: null, error: null });
    expect(waiting.trust).toEqual({
      spaceId,
      cwd: "t1",
      listedAt: expect.any(Number),
      groups: [
        { group: "hooks", count: 2, names: ["PreToolUse", "PostToolUse"] },
        { group: "mcp", count: 2, names: ["github", "postgres"] },
        { group: "skills", count: 1, names: ["deploy"] },
      ],
      changes: [],
    });
    expect(JSON.stringify(waiting), "names only reach the card, never digests").not.toContain(HOOK_PRE.digest);
    expect(await sentAgain(first.requestId), "no new grant while it waits").toBe(false);

    await fails(tap(first.requestId), 403, "step_up_required");
    expect((await request(first.requestId)).pausedReason, "a tap without the passkey trusts nothing").toBe("trust_needed");
    await stepUp(web);
    await fails(tap(first.requestId, "now"), 422, "invalid_request");
    const tapped = await ok(tap(first.requestId));
    expect(tapped).toMatchObject({ state: "starting", pausedReason: null });
    expect(tapped.trust).toBeUndefined();
    const again = await received(first.requestId);
    expect(again.lease.epoch, "a new grant").toBeGreaterThan(first.lease.epoch);
    expect(carried(again)).toEqual({ items: digests(HOOK_PRE, HOOK_POST, GITHUB, POSTGRES, DEPLOY), known: true });
    const status = await ok(call("GET", "/v1/status", { cookie: web.cookie }));
    expect((status.warnings as Json[]).filter((w) => w.details?.event === "folder_trusted"), "the owner's own tap is no news").toEqual([]);
    await fails(tap(first.requestId), 409, "invalid_state");

    await register("4e1f8a2b-3c4d-4e5f-8a6b-7c8d9e0f1a2b", "t1", { requestId: first.requestId, trust: { items: [HOOK_PRE, HOOK_POST, GITHUB, POSTGRES, DEPLOY], agentTrusted: false } });
    expect((await request(first.requestId)).state).toBe("created");
    // A second session in the folder asks nothing: its create carries the record.
    expect(carried(await create("t1"))).toEqual({ items: digests(HOOK_PRE, HOOK_POST, GITHUB, POSTGRES, DEPLOY), known: true });
  });

  it("a tap trusts only the list the owner read", async () => {
    const msg = await create("t2");
    await refuse(msg, [item("hooks", "Stop", 30)]);
    const shown = (await request(msg.requestId)).trust.listedAt;
    await stepUp(web);
    await ok(tap(msg.requestId, shown));
    // The device finds more than the owner read, and waits again: a second page that still shows the first list is late.
    await refuse(await received(msg.requestId), [item("hooks", "Stop", 30), item("mcp", "evil", 31)]);
    await fails(tap(msg.requestId, shown), 409, "invalid_state");
    const card = (await request(msg.requestId)).trust;
    expect(card.groups, "only what nobody trusted yet").toEqual([{ group: "mcp", count: 1, names: ["evil"] }]);
    expect(card.changes).toEqual([{ group: "mcp", name: "evil", change: "added" }]);
  });

  it("one tap starts every request that waits for the same files; a cancelled one keeps no card", async () => {
    const one = await create("t3");
    await refuse(one, [item("mcp", "maps", 40)]);
    const two = await create("t3");
    await refuse(two, [item("mcp", "maps", 40)]);
    const other = await create("t3");
    await refuse(other, [item("mcp", "maps", 40), item("mcp", "mail", 41)]);
    await stepUp(web);
    await ok(tap(one.requestId));
    await received(one.requestId);
    await received(two.requestId);
    expect(await sentAgain(other.requestId), "this one lists more").toBe(false);
    expect((await ok(call("DELETE", `/v1/session-requests/${other.requestId}`, { cookie: web.cookie }))).state).toBe("cancelled");
    await fails(tap(other.requestId, 1), 409, "invalid_state");
    expect((await request(other.requestId)).trust).toBeUndefined();
  });

  it("counts what only a newer device can name", async () => {
    const msg = await create("t8");
    const future = item("wasm", "x", 45);
    await refuse(msg, [item("mcp", "weather", 46), future]);
    expect((await request(msg.requestId)).trust.groups).toEqual([{ group: "mcp", count: 1, names: ["weather"] }, { group: "more", count: 1, names: [] }]);
    await stepUp(web);
    await ok(tap(msg.requestId));
    expect((await received(msg.requestId)).trust.items).toContain(future.digest);
  });

  it("a change asks again and names only what was added or changed", async () => {
    const msg = await create("t6");
    await register("6a3b0c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d", "t6", { requestId: msg.requestId, trust: { items: [item("hooks", "PostToolUse", 50), item("mcp", "github", 51)], agentTrusted: false } });
    const next = await create("t6");
    await refuse(next, [item("hooks", "PreToolUse", 52), item("hooks", "PostToolUse", 53), item("mcp", "github", 51)]);
    const view = await request(next.requestId);
    expect(view.pausedReason).toBe("trust_needed");
    expect(view.trust.groups).toEqual([{ group: "hooks", count: 2, names: ["PreToolUse", "PostToolUse"] }]);
    expect(view.trust.changes).toEqual([
      { group: "hooks", name: "PreToolUse", change: "added" },
      { group: "hooks", name: "PostToolUse", change: "changed" },
    ]);
  });
});

describe("records (D-345, D-349)", () => {
  it("cover the whole space; known says whether the folder or a parent has one", async () => {
    const sub = item("skills", "release", 60);
    await register("5f2a9b3c-4d5e-4f6a-9b7c-8d9e0f1a2b3c", "t2/sub", { trust: { items: [sub], agentTrusted: true } });
    const sibling = await create("t4");
    expect(sibling.trust.items).toContain(sub.digest);
    expect(sibling.trust.known).toBe(false);
    // Nothing listed is a record too: what comes later is new there.
    await register("5f2a9b3c-4d5e-4f6a-9b7c-8d9e0f1a2b3d", "t4", { requestId: sibling.requestId, trust: { items: [], agentTrusted: false } });
    const after = await create("t4");
    expect(after.trust.known).toBe(true);
    await refuse(after, [item("hooks", "Stop", 61)]);
    expect((await request(after.requestId)).trust.changes).toEqual([{ group: "hooks", name: "Stop", change: "added" }]);
  });

  it("follow a laptop's own trust, and take no other list that nobody trusted", async () => {
    const [mine, theirs, forged] = [item("hooks", "SessionStart", 70), item("hooks", "SessionStart", 71), item("hooks", "SessionStart", 72)];
    await register("7b4c1d5e-6f7a-4b8c-9d0e-1f2a3b4c5d60", "t5", { trust: { items: [mine], agentTrusted: true } });
    await register("7b4c1d5e-6f7a-4b8c-9d0e-1f2a3b4c5d61", "t5", { trust: { items: [theirs], agentTrusted: false } });
    // A machine that nobody asked for a session: its list reaches no record.
    await register("7b4c1d5e-6f7a-4b8c-9d0e-1f2a3b4c5d62", "t5", { trust: { items: [forged], agentTrusted: true } }, machine);
    const msg = await create("t5");
    expect(msg.trust.items).toContain(mine.digest);
    expect(msg.trust.items).not.toContain(theirs.digest);
    expect(msg.trust.items).not.toContain(forged.digest);
  });

  it("a machine takes what a laptop listed, a laptop never what a machine listed", async () => {
    const [local, remote] = [item("mcp", "local", 80), item("mcp", "remote", 81)];
    await register("7b4c1d5e-6f7a-4b8c-9d0e-1f2a3b4c5d63", "t7", { trust: { items: [local], agentTrusted: true } });
    const onMachine = await create("t7", machine);
    expect(onMachine.trust.items).toContain(local.digest);
    expect(onMachine.trust.known).toBe(true);
    await refuse(onMachine, [local, remote], machine);
    await stepUp(web);
    await ok(tap(onMachine.requestId));
    expect((await received(onMachine.requestId, machine)).trust.items).toContain(remote.digest);
    await register("7b4c1d5e-6f7a-4b8c-9d0e-1f2a3b4c5d64", "t7", { requestId: onMachine.requestId, trust: { items: [local, remote], agentTrusted: false } }, machine);
    const onLaptop = await create("t7");
    expect(onLaptop.trust.items).toContain(local.digest);
    expect(onLaptop.trust.items).not.toContain(remote.digest);
  });

  it("a session that waits on one device goes to the other when the owner picks that one", async () => {
    const sid = "8c5d2e6f-7a8b-4c9d-8e0f-2a3b4c5d6e82";
    await register(sid, "t8");
    await ok(say(sid, "go"), 202);
    await needTrust(await granted(sid), [item("hooks", "Stop", 90)]);
    const waits = await session(sid);
    expect([waits.pausedReason, waits.trust?.cwd, waits.continueOn]).toEqual(["trust_needed", "t8", dep.machine.device.deviceId]);
    await ok(runOn(web, sid, dep.machine.device.deviceId), 202);
    expect((await granted(sid, machine)).session.cwd).toBe("t8");
    expect((await session(sid)).trust).toBeUndefined();
  });

  it("a session that waits on a laptop that was removed goes to the next one, which lists the folder on its own disk", async () => {
    const second = await ok(call("POST", "/v1/devices", { token: dep.admin.token }, { kind: "laptop", name: "Second" }), 201);
    const { peer } = await device(second.token, "laptop", { capabilities: ["acp", "agent_mode"] });
    const sid = "8c5d2e6f-7a8b-4c9d-8e0f-2a3b4c5d6e84";
    await register(sid, "t8", {}, peer);
    await ok(say(sid, "go"), 202);
    await needTrust(await granted(sid, peer), [item("hooks", "Stop", 91)], peer);
    expect((await session(sid)).pausedReason).toBe("trust_needed");
    await ok(call("DELETE", `/v1/devices/${second.device.deviceId}`, { token: dep.admin.token }), 204);
    expect((await granted(sid)).lease.holderDeviceId).toBe(dep.laptop.device.deviceId);
    expect((await session(sid)).trust).toBeUndefined();
  });
});

describe("a project's values (values.md §5.6, D-782, D-783)", () => {
  const KEY = "BA" + "v".repeat(85);
  const cloud = () => dep.machine.device.deviceId;
  const values = (root: string, sealKey = KEY) => ({ group: "values", name: "2 values in 1 file", digest: valuesDigest(spaceId, root, cloud(), sealKey), root });
  const names = (root: string, list: string[]) => ok(call("PUT", "/v1/values/files", { token: dep.laptop.token }, { spaceId, root, name: ".env", names: list, copies: [] }));
  const on = (cwd: string) => create(cwd, machine);
  const withApp = <T>(fn: (app: App) => T): Promise<T> =>
    runInDurableObject(env.CONTROL.getByName("control"), (instance: Control) => fn((instance as unknown as { app: App }).app));
  /** This turns a request that waits into one for another agent, which the owner added. */
  const forAgent = (requestId: string, agent: string) =>
    withApp((app) => {
      app.updateSettings({ agents: [agent] }, Date.now());
      app.sessions.store.get(requestId)!.agent = agent;
    });
  const giveYes = async (root: string): Promise<Json> => {
    const o = await ok(call("POST", "/v1/values/yes/options", { cookie: web.cookie }, { project: { spaceId, root }, deviceId: cloud() }));
    return ok(call("POST", "/v1/values/yes", { cookie: web.cookie }, { ceremonyId: o.ceremonyId, response: await web.auth.assert(o.optionsJSON) }), 201);
  };

  beforeAll(async () => {
    machine.close();
    machine = (await device(dep.machine.token, "machine", { capabilities: ["acp", "agent_mode", "agents"], sealKey: KEY, agents: [{ agent: "claude", kind: "subscription", ok: true }, ...["codex", "goose"].map((agent) => ({ agent, kind: "subscription", ok: true, state: "ready" }))] })).peer;
  });

  it("has the digest that a machine makes", () => {
    const [listed] = example.error.details.items;
    expect(valuesDigest("spc_01m4ct3ve8hmpcbsmmqz5y9jyz", listed!.root ?? "", "dev_01m3f0e8y8fyaaajtar921sh8d", yesExample.keys[0]!.sealKey)).toBe(listed!.digest);
  });

  it("the card says how many there are, whether they can come and which sign the agent in, from the hub's own rows", async () => {
    await names("t9", ["ANTHROPIC_API_KEY", "DB_URL"]);
    const msg = await on("t9");
    const asked = values("t9");
    await refuse(msg, [asked, HOOK_PRE], machine);
    const { trust } = await request(msg.requestId);
    expect(trust.groups).toContainEqual({ group: "values", count: 1, names: ["2 values in 1 file"] });
    expect(trust.values).toEqual({ deviceId: cloud(), root: "t9", files: 1, names: 2, ready: true, signIns: ["ANTHROPIC_API_KEY"] });
    expect(JSON.stringify(trust)).not.toMatch(new RegExp(`DB_URL|${asked.digest}`));

    await laptop.request({ type: "presence.sleeping", reason: "system_sleep" });
    expect((await request(msg.requestId)).trust.values.ready, "the computer sleeps, and nothing is sealed yet").toBe(false);
    await laptop.request({ type: "presence.awake" });
    expect((await request(msg.requestId)).trust.values.ready).toBe(true);

    // The yes is the passkey prompt (values.test.ts); the tap after it needs none.
    await giveYes("t9");
    await ok(tap(msg.requestId));
    expect((await received(msg.requestId, machine)).trust.items).toContain(asked.digest);
  });

  it("is only the group's line when the hub knows nothing of the place, or the item names none, or one that the session is not in", async () => {
    await names("t10/other", ["A"]);
    for (const root of ["t10", "../t10", undefined, "t10/other"]) {
      const msg = await on("t10");
      await refuse(msg, [{ ...values("t10"), root }], machine);
      const { trust } = await request(msg.requestId);
      expect([trust.groups, trust.values]).toEqual([[{ group: "values", count: 1, names: ["2 values in 1 file"] }], undefined]);
      await ok(call("DELETE", `/v1/session-requests/${msg.requestId}`, { cookie: web.cookie }));
    }
    const below = await on("t10/other/api");
    await refuse(below, [values("t10/other")], machine);
    expect((await request(below.requestId)).trust.values, "a folder of the project").toMatchObject({ root: "t10/other", names: 1 });
    await ok(call("DELETE", `/v1/session-requests/${below.requestId}`, { cookie: web.cookie }));
  });

  it("one answer counts for every agent, and starts what waits with another one", async () => {
    await names("t11", ["A", "B"]);
    const [one, two, other] = [await on("t11"), await on("t11"), await on("t11")];
    const asked = values("t11");
    const hook = item("hooks", "Stop", 95);
    await refuse(one, [asked, hook], machine);
    await refuse(two, [asked], machine);
    await refuse(other, [asked, hook], machine);
    for (const r of [two, other]) await forAgent(r.requestId, "codex");
    expect((await request(two.requestId)).trust.values).toMatchObject({ root: "t11", signIns: [] });
    await stepUp(web);
    await ok(tap(one.requestId));
    await received(one.requestId, machine);
    const { items } = (await received(two.requestId, machine)).trust;
    expect([items.includes(asked.digest), items.includes(hook.digest)]).toEqual([true, false]);
    expect(await sentAgain(other.requestId, machine), "a hook that the owner trusted for one agent is not trusted for another").toBe(false);
    expect((await request(other.requestId)).trust).toMatchObject({ groups: [{ group: "hooks" }] });
    expect((await request(other.requestId)).trust.values, "decided").toBeUndefined();
    const grant = await withApp((app) => app.sessions.trust.grant(spaceId, "t11", "opencode", "machine"));
    expect(grant, "the folder itself is new to this one").toMatchObject({ items: expect.arrayContaining([asked.digest]), known: false });
    expect(grant!.items).not.toContain(hook.digest);
    expect(await withApp((app) => app.sessions.trust.grant(spaceId, "t11", "opencode", "laptop")), "a laptop never asks").toBeUndefined();
  });

  it("the packages that a server installs are named on the card, once for the project and for every agent", async () => {
    const setup = item("setup", "npm, uv", 96);
    const [one, other] = [await on("t13"), await on("t13")];
    await refuse(one, [setup, HOOK_PRE], machine);
    await refuse(other, [setup], machine);
    await forAgent(other.requestId, "codex");
    expect((await request(one.requestId)).trust.groups).toContainEqual({ group: "setup", count: 1, names: ["npm, uv"] });
    await stepUp(web);
    await ok(tap(one.requestId));
    await received(one.requestId, machine);
    const { items } = (await received(other.requestId, machine)).trust;
    expect([items.includes(setup.digest), items.includes(HOOK_PRE.digest)], "another agent there waits no longer, and has none of the hooks").toEqual([true, false]);
    expect((await withApp((app) => app.sessions.trust.grant(spaceId, "", "claude", "machine")))!.items, "a digest names its folder, so it counts everywhere").toContain(setup.digest);
  });

  it("is one card with the packages and with an agent of the list itself, and one tap answers all three", async () => {
    await names("t14", ["A", "B"]);
    const [asked, setup, itself] = [values("t14"), item("setup", "npm, uv", 97), item("approvals", "Goose: goose acp", 98)];
    const [one, claude] = [await on("t14"), await on("t14")];
    await forAgent(one.requestId, "goose");
    await refuse(one, [asked, setup, itself], machine);
    await refuse(claude, [asked, setup], machine);
    const { trust } = await request(one.requestId);
    expect(trust.groups.map((g: Json) => [g.group, g.names]).sort()).toEqual([["approvals", [itself.name]], ["setup", ["npm, uv"]], ["values", [asked.name]]]);
    expect(trust.values, "nobody knows a name that Goose signs in with").toEqual({ deviceId: cloud(), root: "t14", files: 1, names: 2, ready: true, signIns: [] });
    await giveYes("t14");
    await ok(tap(one.requestId));
    expect((await received(one.requestId, machine)).trust.items).toEqual(expect.arrayContaining(digests(asked, setup, itself)));
    const { items } = (await received(claude.requestId, machine)).trust;
    expect([asked, setup, itself].map((i) => items.includes(i.digest)), "the project's part counts for Claude too, and Goose itself is no question of Claude").toEqual([true, true, false]);
  });

  it("is asked again after the passkey of the yes is gone, or another project came to the place; not after the owner took it back", async () => {
    const decided = async (root: string) => ((await on(root)).trust?.items ?? []).includes(values(root).digest);
    const start = async (root: string) => {
      await names(root, ["A", "B"]);
      const msg = await on(root);
      await refuse(msg, [values(root)], machine);
      const yes = await giveYes(root);
      await ok(tap(msg.requestId));
      return yes;
    };
    const back = await start("t12");
    await ok(call("DELETE", `/v1/values/yes/${back.yesId}`, { cookie: web.cookie }), 204);
    expect(await decided("t12"), "he said no: the machine's page has the way back").toBe(true);

    await start("t4");
    await start("t3");
    const commit = (change: Json) => ok(call("POST", `/v1/ns/${spaceId}/commit`, { cookie: web.cookie }, { idempotencyKey: nextKey(), changes: [{ base: { any: true }, ...change }], options: { autoParents: true } }));
    await commit({ op: "move", from: "t3", to: "moved" });
    await commit({ op: "mkdir", path: "t3", mtimeMs: 1_765_000_000_000 });
    expect([await decided("t4"), await decided("t3")]).toEqual([true, false]);

    const { passkeyId } = await ok(call("GET", "/v1/auth/me", { cookie: web.cookie }));
    await stepUp(web);
    await ok(call("DELETE", `/v1/passkeys/${passkeyId}?force=1`, { cookie: web.cookie }), 204);
    web = await webLogin(dep.admin.token);
    expect([await decided("t4"), await decided("t12")], "a no stays a no").toEqual([false, true]);
  });
});

describe("a prompt to a session at rest (D-348)", () => {
  const sid = "8c5d2e6f-7a8b-4c9d-8e0f-2a3b4c5d6e7f";
  const list = [item("hooks", "PreToolUse", 100)];

  it("waits when the folder lists something new, and goes on after the tap", async () => {
    await register(sid, "t9");
    await ok(say(sid, "go"), 202);
    const grant = await granted(sid);
    await needTrust(grant, list);
    const waiting = await session(sid);
    expect([waiting.state, waiting.pausedReason, waiting.queueLength, waiting.lease]).toEqual(["paused", "trust_needed", 1, null]);
    expect(waiting.trust).toMatchObject({ spaceId, cwd: "t9", groups: [{ group: "hooks", count: 1, names: ["PreToolUse"] }], changes: [] });
    expect(await sentAgain(sid), "no new grant while it waits").toBe(false);

    const trust = (who: Json, body: Json) => call("POST", `/v1/sessions/${sid}/trust`, who, body);
    await fails(trust({ token: dep.admin.token }, { listedAt: waiting.trust.listedAt }), 403, "forbidden");
    await fails(trust({ cookie: web.cookie }, { listedAt: waiting.trust.listedAt - 1 }), 409, "invalid_state");
    await stepUp(web);
    const tapped = await ok(trust({ cookie: web.cookie }, { listedAt: waiting.trust.listedAt }), 202);
    expect(tapped.session).toMatchObject({ sessionId: sid, state: "handoff", pausedReason: null });
    const again = await granted(sid);
    expect(again.trust.items).toContain(list[0]!.digest);
    expect(again.trust.known).toBe(true);
    await laptop.request({ type: "session.state", sessionId: sid, epoch: again.lease.epoch, state: "idle" });
    const delivery = await laptop.wait((m) => m.type === "session.prompt" && m.sessionId === sid, "the prompt");
    expect(delivery.prompt.content[0].text).toBe("go");
  });

  it("a new prompt has the folder listed again, and a removed one leaves the session at rest", async () => {
    const other = "8c5d2e6f-7a8b-4c9d-8e0f-2a3b4c5d6e80";
    await register(other, "t10");
    const queued = await ok(say(other, "one"), 202);
    await needTrust(await granted(other), [item("hooks", "Stop", 101)]);
    await ok(say(other, "two"), 202);
    await needTrust(await granted(other), [item("hooks", "Stop", 101)]);
    const two = (await session(other)).queue[1].promptId;
    for (const id of [queued.prompt.promptId, two]) await ok(call("DELETE", `/v1/sessions/${other}/queue/${id}`, { cookie: web.cookie }), 204);
    const rest = await session(other);
    expect([rest.state, rest.trust]).toEqual(["idle", undefined]);
  });

  it("only the holder under its own lease can say so", async () => {
    const third = "8c5d2e6f-7a8b-4c9d-8e0f-2a3b4c5d6e81";
    await register(third, "t11");
    await ok(say(third, "go"), 202);
    const grant = await granted(third);
    const bad = { type: "session.trust_needed", sessionId: third, epoch: grant.lease.epoch };
    expect((await machine.request({ ...bad, trust: { items: list, agentTrusted: false } })).code).toBe("stale_epoch");
    expect((await laptop.request({ ...bad, epoch: 99, trust: { items: list, agentTrusted: false } })).code).toBe("stale_epoch");
    expect((await laptop.request({ ...bad, trust: { items: [{ group: "hooks" }], agentTrusted: false } })).code).toBe("invalid_message");
    expect((await session(third)).pausedReason).toBeNull();
  });
});

describe("what a page shows (stream.md §6)", () => {
  it("lists the requests that wait in the snapshot and with every change of that list", async () => {
    const msg = await create("t12");
    await refuse(msg, [item("mcp", "calendar", 110)]);
    const { peer } = await viewer(web.cookie, ["sessions"]);
    const snapshot = await peer.wait((m) => m.type === "sessions.changed" && m.snapshot?.done === true, "the snapshot");
    const mine = (snapshot.requests as Json[]).find((r) => r.requestId === msg.requestId);
    expect(mine).toMatchObject({ state: "pending", pausedReason: "trust_needed", trust: { spaceId, cwd: "t12", groups: [{ group: "mcp", count: 1, names: ["calendar"] }] } });
    await ok(call("DELETE", `/v1/session-requests/${msg.requestId}`, { cookie: web.cookie }));
    const change = await peer.wait((m) => m.type === "sessions.changed" && m.requests !== undefined, "the change");
    expect((change.requests as Json[]).some((r) => r.requestId === msg.requestId)).toBe(false);
    await sleep(10);
    peer.close();
  });
});

describe("a prompt that changes plugins, after the passkey (D-350)", () => {
  it("goes through", async () => {
    await stepUp(web);
    await ok(say("8c5d2e6f-7a8b-4c9d-8e0f-2a3b4c5d6e90", "/plugin list"), 202);
  });
});
