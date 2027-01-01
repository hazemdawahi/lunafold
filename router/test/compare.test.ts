// One machine asks another which stamps it knows (state.md §18.10), through the real hub and real sockets: the question goes to that
// device alone, and its signed answer comes back as it is. The hub reads neither.
import { afterAll, beforeAll, expect, it } from "vitest";
import { call, device, fails, ok, received, type Json, type Peer, type Who } from "./helpers/client.ts";
import { PushBed } from "./helpers/push.ts";

const ASK = "AbCdEfGhIjKlMnOpQrStU_";
const bed = new PushBed();
let mac: Who;
let server: Peer;
const url = (id: string) => `/v1/devices/${id}/compare`;
const serverId = () => bed.dep.machine.device.deviceId;
const question = (over: Json = {}): Json => ({ spaceId: bed.dep.space.spaceId, ask: ASK, ...over });

beforeAll(async () => {
  await bed.open();
  mac = { token: bed.dep.laptop.token };
  server = (await device(bed.dep.machine.token, "machine", { capabilities: ["jobs"] })).peer;
});
afterAll(() => bed.close());

it("brings the question to the device and its answer back, also one that no hub could read", async () => {
  const answer = { by: "dev_x", text: '{"no":"meaning"}', sig: "…" };
  for (const after of [undefined, "", "work/größe.txt"]) {
    const asked = call("POST", url(serverId()), mac, question(after === undefined ? {} : { after }));
    const q = await server.next("state.compare", 20_000);
    expect(q).toMatchObject(question());
    expect(q["after"]).toBe(after);
    server.send({ type: "ack", replyTo: q.id, result: { answer } });
    const res = await asked;
    expect(res.headers.get("Cache-Control")).toBe("no-store");
    expect(await ok(res)).toEqual({ answer });
  }
});

it("asks nobody for what is no question of a computer", async () => {
  const other = `${serverId().slice(0, -4)}zzzz`;
  await fails(call("POST", url(other), mac, question()), 404, "not_found");
  await fails(call("POST", url(serverId()), mac, question({ spaceId: "spc_01m9zkxhfgt1v2w3x4y5z6a7b8" })), 404, "not_found");
  await fails(call("POST", url(serverId()), mac, question({ ask: "short" })), 422, "invalid_request");
  await fails(call("POST", url(serverId()), mac, question({ after: "../x" })), 400, "invalid_path");
  expect((await call("POST", url(bed.dep.laptop.device.deviceId), mac, question())).status).toBe(422);
  for (const who of [{ token: bed.dep.machine.token }, { cookie: bed.web.cookie }]) expect((await call("POST", url(serverId()), who, question())).status).toBe(403);
  expect(await received(server, "state.compare")).toEqual([]);
});

it("says at once that a device does not answer", async () => {
  const asked = call("POST", url(serverId()), mac, question());
  const q = await server.next("state.compare", 20_000);
  server.send({ type: "ack", replyTo: q.id, result: {} });
  await fails(asked, 503, "unavailable");
});
