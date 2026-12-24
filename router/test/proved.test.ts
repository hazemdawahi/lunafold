// Promises of the hub that no other test shows, through real sockets and routes: one writer for a session, a message that
// counts once, a content id that must be true, and a removed computer. One deployment, tests in order.
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { contentIdOf, crc32, crc32Hex, sha256Hex } from "../../contracts/ts/src/files-service.ts";
import { sha256Hex as hashOfText } from "../src/lib/crypto.ts";
import { call, fails, key, ok, runOn, stepUp, upgrade, type Json, type Peer, type Who } from "./helpers/client.ts";
import { Held, PushBed } from "./helpers/push.ts";

const bed = new PushBed();
const NS = "agt_claude";
const enc = new TextEncoder();
let machine: Peer;
let k = 910_000;
const nextKey = () => key(++k);
const web = () => ({ cookie: bed.web.cookie });
const laptopToken = () => ({ token: bed.dep.laptop.token });
const machineToken = () => ({ token: bed.dep.machine.token });

/** The file change of `text` at `path`, with its piece stored. */
async function put(who: Who, path: string, text: string, base: Json): Promise<Json> {
  const bytes = enc.encode(text);
  const sha256 = await sha256Hex(bytes);
  await (await call("PUT", `/v1/blobs/${sha256}`, who, bytes, { "Content-Type": "application/octet-stream" })).text();
  const chunks = [{ sha256, size: bytes.byteLength }];
  return { op: "put", path, base, kind: "file", mtimeMs: 1, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks) };
}
async function transcript(who: Who, id: string, text: string, epoch: number): Promise<Response> {
  const changes = [await put(who, `sessions/${id}/transcript.jsonl`, text, { any: true })];
  return call("POST", `/v1/ns/${NS}/commit`, who, { idempotencyKey: nextKey(), changes, epochs: { [id]: epoch }, options: { autoParents: true } });
}
const stored = async (id: string) => (await call("GET", `/v1/ns/${NS}/file?path=${encodeURIComponent(`sessions/${id}/transcript.jsonl`)}`, machineToken())).text();
const events = async (id: string) => (await ok(call("GET", `/v1/sessions/${id}/events?afterSeq=0`, web()))).events as Json[];
const queue = async (id: string) => (await ok(call("GET", `/v1/sessions/${id}`, web()))).queue as Json[];
const grantOf = (id: string) => machine.wait((m) => m.type === "lease.granted" && m.lease.sessionId === id, `the server's grant of ${id}`);
async function started(turnId: string): Promise<Json> {
  const data = { turnId, promptId: null, source: "viewer", prompt: null };
  return { eventKey: `turn:${turnId}:start`, type: "turn.started", ts: bed.clock.t, contentHash: await hashOfText(JSON.stringify(data)), data };
}

beforeAll(async () => {
  await bed.open();
  machine = await bed.connect("machine");
});
afterAll(() => bed.close());

describe("one machine at a time (modes.md §5.3)", () => {
  it("after a session moved, the old holder writes nothing: not under its old number, not under the new one", async () => {
    const h = await bed.session();
    const { id, epoch: one } = h;
    await ok(transcript(laptopToken(), id, "laptop line\n", one));
    await ok(runOn(bed.web, id, bed.dep.machine.device.deviceId), 202);
    await ok(call("POST", `/v1/sessions/${id}/prompt`, web(), { idempotencyKey: nextKey(), content: [{ type: "text", text: "go on" }] }), 202);
    await h.release();
    const grant = await grantOf(id);
    const two = grant.lease.epoch as number;
    expect(two).toBe(one + 1);
    machine.send({ type: "ack", replyTo: grant.id });
    await new Held(bed, machine, id, two).state("idle");
    await ok(transcript(machineToken(), id, "laptop line\nmachine line\n", two));
    const before = (await events(id)).length;

    for (const epoch of [one, two]) {
      expect((await bed.laptop.request({ type: "session.events", sessionId: id, epoch, events: [await started(`late${epoch}`)] })).code, `events under ${epoch}`).toBe("stale_epoch");
      expect((await bed.laptop.request({ type: "session.state", sessionId: id, epoch, state: "running" })).code, `state under ${epoch}`).toBe("stale_epoch");
      await fails(transcript(laptopToken(), id, `the old holder writes ${epoch}\n`, epoch), 409, "stale_epoch");
    }
    // The holder itself may not go back to an old number either.
    expect((await machine.request({ type: "session.events", sessionId: id, epoch: one, events: [await started("old")] })).code).toBe("stale_epoch");
    await fails(transcript(machineToken(), id, "old number\n", one), 409, "stale_epoch");
    expect((await events(id)).length).toBe(before);
    expect(await stored(id)).toBe("laptop line\nmachine line\n");
  });
});

describe("a message counts once (files-api.md §1)", () => {
  it("the same key twice is one prompt, another key is a second", async () => {
    const { id } = await bed.session();
    const body = { idempotencyKey: nextKey(), content: [{ type: "text", text: "deploy to staging" }] };
    const say = (b: Json) => ok(call("POST", `/v1/sessions/${id}/prompt`, web(), b), 202);
    const a = await say(body);
    expect((await say(body)).prompt.promptId).toBe(a.prompt.promptId);
    expect(await queue(id)).toHaveLength(1);
    await say({ ...body, idempotencyKey: nextKey() });
    expect(await queue(id)).toHaveLength(2);
  });
});

describe("a commit's content id (state.md §2.3)", () => {
  it("a content id that is not the one of its pieces is refused", async () => {
    const change = { ...(await put(laptopToken(), "id.txt", "the real bytes\n", { absent: true })), contentId: "0".repeat(64) };
    const e = await fails(call("POST", `/v1/ns/${bed.dep.space.spaceId}/commit`, laptopToken(), { idempotencyKey: nextKey(), changes: [change] }), 422, "invalid_request");
    expect(e.details.reason).toBe("mismatch");
  });
});

// Last: it removes the computer.
describe("a removed computer (files-api.md §12)", () => {
  it("needs the passkey; then its reply is cut, the session goes on where the owner picks, and its token and admin token end", async () => {
    const h = await bed.session();
    const { id, epoch } = h;
    await h.start();
    // No passkey asked yet in this browser: the removal is refused and changes nothing.
    const path = `/v1/devices/${bed.dep.laptop.device.deviceId}`;
    await fails(call("DELETE", path, web()), 403, "step_up_required");
    expect(bed.laptop.closed).toBeNull();
    // An admin token the owner approved for this computer.
    const req = await ok(call("POST", "/v1/admin-token-requests", laptopToken(), { purpose: "lunafold admin" }), 201);
    await stepUp(bed.web);
    await ok(call("POST", `/v1/admin-token-requests/${req.requestId}/approve`, web(), { userCode: req.userCode }));
    const admin = (await ok(call("GET", `/v1/admin-token-requests/${req.requestId}`, laptopToken()))).token as string;
    await ok(call("GET", "/v1/devices", { token: admin }));

    await ok(call("DELETE", path, web()), 204);
    expect((await bed.laptop.waitClosed()).code).toBe(4401);
    await ok(runOn(bed.web, id, bed.dep.machine.device.deviceId), 202);
    // The removed computer may still run it until its lease would have ended.
    await bed.later(DEFAULTS.leaseTtlMs / 2);
    expect(machine.messages.filter((m) => m.type === "lease.granted" && m.lease.sessionId === id)).toEqual([]);
    await bed.later(DEFAULTS.leaseTtlMs / 2 + 1);
    const grant = await grantOf(id);
    expect(grant.lease.epoch).toBe(epoch + 1);
    expect(grant.continuation).toMatchObject({ needed: true, turnState: "mid_turn", turnId: h.turnId });
    const ended = (await events(id)).filter((e) => e.type === "turn.ended");
    expect(ended.map((e) => e.data)).toMatchObject([{ turnId: h.turnId, stopReason: "lease_lost" }]);
    for (const token of [bed.dep.laptop.token, admin]) await fails(call("GET", "/v1/devices", { token }), 401, "unauthorized");
    await fails(upgrade("/v1/ws/device", laptopToken()), 401, "unauthorized");
    await fails(transcript(laptopToken(), id, "from the removed computer\n", epoch), 401, "unauthorized");
  });
});
