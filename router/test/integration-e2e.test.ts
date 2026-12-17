// Integration phase 3 (docs/integration/e2e.md): router bugs the end-to-end demo loop found, each reproduced here with
// the device messages of the failing run. FakeMachineProvider under a fake clock; one deployment for the file.
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { FakeMachineProvider } from "../../contracts/ts/src/machine-provider.ts";
import { setProviderFactory } from "../src/control/provider.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, device, ok, sleep, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";

const clock = { t: Date.now() + 3_600_000 };
const fake = new FakeMachineProvider("fly", "paid");
let dep: Deployment;
let web: Web;
const peers: Peer[] = [];
const sid = (n: number) => `e2e2e2e2-0000-4000-8000-${String(n).padStart(12, "0")}`;

beforeAll(async () => {
  setClock(() => clock.t);
  fake.now = () => clock.t;
  setProviderFactory(() => fake);
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
});

afterAll(() => {
  for (const p of peers) p.close();
  setClock(null);
  setProviderFactory(null);
});

const session = (id: string) => ok(call("GET", `/v1/sessions/${id}`, { cookie: web.cookie }));

async function register(p: Peer, id: string, stateSync: string): Promise<void> {
  const session = { sessionId: id, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, kind: "acp", stateSync, stateBytes: 2447, updatedAt: clock.t, createdAt: clock.t, attached: null };
  expect((await p.request({ type: "session.register", session })).type).toBe("ack");
}

describe("stateSync from several devices (modes.md §4)", () => {
  it("a machine registering its materialized copy as metadata does not undo the laptop's upload", async () => {
    expect((await ok(call("PUT", "/v1/mode", { cookie: web.cookie }, { mode: "auto" }))).mode).toBe("auto");
    const id = sid(1);
    const laptop = (await device(dep.laptop.token, "laptop")).peer;
    peers.push(laptop);
    await register(laptop, id, "partial");
    const lease = (await laptop.request({ type: "lease.request", sessionId: id, kind: "acp", reason: "local_resume" })).result.lease;
    await laptop.request({ type: "session.state", sessionId: id, epoch: lease.epoch, state: "running" });
    expect((await laptop.request({ type: "presence.sleeping", reason: "system_sleep" })).type).toBe("ack");
    // The pre-started machine comes up and registers the session it materialized from storage before any grant.
    const machine = (await device(dep.machine.token, "machine")).peer;
    peers.push(machine);
    await register(machine, id, "metadata");
    const continuation = { needed: true, reason: "sleep", turnState: "mid_turn", turnId: null, cutAt: clock.t, fromDeviceId: dep.laptop.device.deviceId };
    const resumeFrom = { agentSeq: 0, spaceSeqs: {}, transcript: null };
    expect((await laptop.request({ type: "lease.release", sessionId: id, epoch: lease.epoch, continuation, resumeFrom })).type).toBe("ack");
    const granted = await machine.wait((m) => m.type === "lease.granted" && m.lease.sessionId === id, `lease.granted for ${id}`);
    machine.send({ type: "ack", replyTo: granted.id });
    expect(granted.continuation).toMatchObject({ needed: true, reason: "sleep" });
    await sleep(20);
    expect(laptop.messages.filter((m: Json) => m.type === "session.upload_request")).toEqual([]);
    const s = await session(id);
    expect([s.stateSync, s.pausedReason]).toEqual(["partial", null]);
  });

  it("a registration still raises stateSync (metadata → full) and clears the upload request", async () => {
    const id = sid(2);
    const laptop = (await device(dep.laptop.token, "laptop")).peer;
    peers.push(laptop);
    await register(laptop, id, "metadata");
    expect((await session(id)).stateSync).toBe("metadata");
    await register(laptop, id, "full");
    expect((await session(id)).stateSync).toBe("full");
  });
});

describe("a prompt's transcript copy sent again by a later holder (stream.md §8.5, IM-20)", () => {
  const promptId = "prm_01m2h6rpe8nq3q1hhw4qwhkr9d";
  async function userMessage(text: string, prompt: string | null): Promise<Json> {
    const data = { update: { sessionUpdate: "user_message_chunk", content: { type: "text", text }, messageId: "u1" }, source: "transcript", promptId: prompt, recordUuid: "u1", truncated: null };
    return { eventKey: "msg:u1:0", type: "acp.update", ts: clock.t, contentHash: await sha256Hex(JSON.stringify(data)), data };
  }

  it("keeps the event that carries the promptId; other changes still replace it", async () => {
    const id = sid(3);
    const laptop = (await device(dep.laptop.token, "laptop")).peer;
    peers.push(laptop);
    await register(laptop, id, "partial");
    const { epoch } = (await laptop.request({ type: "lease.request", sessionId: id, kind: "acp", reason: "local_resume" })).result.lease;
    const send = async (ev: Json) => (await laptop.request({ type: "session.events", sessionId: id, epoch, events: [ev] })).result.lastSeq as number;
    const first = await send(await userMessage("fake:echo hi", promptId));
    expect(await send(await userMessage("fake:echo hi", null))).toBe(first);
    expect(await send(await userMessage("fake:echo hi, edited", null))).toBe(first + 1);
    const page = await ok(call("GET", `/v1/sessions/${id}/events?afterSeq=0`, { cookie: web.cookie }));
    const copies = page.events.filter((e: Json) => e.eventKey === "msg:u1:0").map((e: Json) => [e.data.promptId, e.data.update.content.text]);
    expect(copies).toEqual([
      [promptId, "fake:echo hi"],
      [null, "fake:echo hi, edited"],
    ]);
  });
});
