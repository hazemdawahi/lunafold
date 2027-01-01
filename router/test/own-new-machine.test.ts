// A new machine and what else goes on at the hub: a private folder is in none of its numbers, and a join goes on while the hub is full or its
// day is over.
import { describe, expect, it } from "vitest";
import { DEFAULTS, type Signed } from "../../contracts/ts/src/index.ts";
import { base64url, randomBytes, sha256Hex } from "../src/lib/crypto.ts";
import { newId } from "../src/lib/ids.ts";
import { call, device, fails, ok, type Json } from "./helpers/client.ts";
import { JOINS, proveAccount } from "./helpers/join.ts";
import { hub, laptop, piece, put, save, spend, status, useOwnHub, withApp } from "./helpers/own-hub.ts";

useOwnHub();
const ns = () => hub.dep.space.spaceId as string;
const b64 = (n: number): string => base64url(randomBytes(n));
const fill = (bytes: number) => withApp((app) => app.db.setMeta("storage_bytes", bytes));
const signed = (text: string, how: Partial<Signed> = {}): Signed => ({ format: 1, key: 0, by: "dev_x", list: 1, with: "day", text, sig: b64(64), ...how });
const setList = (): Promise<void> =>
  withApp((app) => {
    const me = { id: hub.dep.laptop.device.deviceId, name: "Test MacBook", kind: "computer", since: 1, day: b64(32), seal: b64(65), values: { all: true } };
    const list = { n: 1, at: 1, spaces: [], recovery: { sign: "", seal: "" }, machines: [me] };
    Object.assign(app, { lists: { reset: () => undefined, newest: () => list, after: () => ({ lists: [] }), put: async () => undefined } });
  });
async function asks(claim: string, more: Json = {}): Promise<Response> {
  const accountProof = more.accountProof ?? (await proveAccount(hub.t)); // each proof ends the one before
  return call("POST", JOINS, { ip: "192.0.2.9" }, { os: "windows", arch: "amd64", appVersion: "0.2.0", claimSha256: await sha256Hex(claim), ...more, accountProof });
}
const step = (id: string, claim: string, name: string, body: Json) => call("PUT", `${JOINS}/${id}/steps/${name}`, { ip: "192.0.2.9" }, body, { "Lunafold-Claim": claim });

/** `secret-model` has 6000 bytes and stays on the Mac; `web` has 500. */
async function withAPrivateProject(): Promise<void> {
  await save("web/a.txt", 500);
  await save("secret-model/weights.bin", 6000);
  const { peer } = await device(hub.dep.laptop.token, "laptop", { capabilities: ["keep_here", "jobs", "job_start"], paths: { home: "/Users/me", spaces: { [ns()]: "/Users/me/dev" } } });
  const seenSeq = await withApp((app) => app.files.nsRow(ns())!.head_seq);
  await ok(call("PUT", `/v1/ns/${ns()}/keep/${newId("kep_")}`, laptop(), { path: "secret-model", seenSeq }));
  peer.close();
}

describe("a private project and a new machine", () => {
  it("is in no number that a new server gets", async () => {
    await withAPrivateProject();
    expect((await status()).folder.bytes).toBe(500);
    await save("web/b.txt", 100);
    expect((await status()).folder.bytes).toBe(600);
  });
  it("does not keep a computer out that has the room for the rest", async () => {
    await withAPrivateProject();
    await setList();
    const res = await asks(b64(32), { roomBytes: 5000 });
    expect([res.status, (await res.json() as Json).error?.details?.reason ?? null]).toEqual([201, null]);
  });
});

describe("a join and a hub that takes no more", () => {
  it("full: the join goes on, only new files wait, and what is stored can be read", async () => {
    await save("a.txt", 5000);
    await fill(DEFAULTS.doRoomBytes);
    await setList();
    const claim = b64(32);
    const { requestId } = await ok(asks(claim), 201);
    await ok(step(requestId, claim, "commit", { name: "My-PC", day: b64(32), seal: b64(65), commit: "ab".repeat(32) }), 204);
    await ok(call("PUT", `${JOINS}/${requestId}/steps/answer`, laptop(), { list: signed("{}"), nonce: b64(32) }), 204);
    await ok(step(requestId, claim, "open", { nonce: b64(32) }), 204);
    await ok(step(requestId, claim, "ready", { ready: signed("{}", { by: requestId, list: 0 }) }), 204);
    expect((await fails(put(await piece(500)), 507, "insufficient_storage")).details.limitName).toBe("storageBudgetBytes");
  });
  // The recovery code takes a lost computer off through this join, and the thief reads on until then (D-1716).
  it("its day is over: who has the account goes on, and nobody else, who is told when", async () => {
    await setList();
    await spend(100);
    await setList(); // the object may have started again
    const claim = b64(32);
    const proof = await proveAccount(hub.t);
    const error = await fails(asks(claim, { accountProof: b64(32) }), 503, "platform_quota_exceeded");
    expect(error.details.resetAt).toBeGreaterThan(hub.t);
    await ok(asks(claim, { accountProof: proof }), 201);
  });
  it("its day ends between two steps: the join goes on to its end, and not with another claim", async () => {
    await setList();
    const claim = b64(32);
    const { requestId } = await ok(asks(claim), 201);
    const first = { name: "My-PC", day: b64(32), seal: b64(65), commit: "ab".repeat(32) };
    await spend(0); // on the Free plan from here
    await setList();
    await ok(step(requestId, claim, "commit", first), 204);
    await spend(100);
    await setList();
    await ok(call("PUT", `${JOINS}/${requestId}/steps/answer`, laptop(), { list: signed("{}"), nonce: b64(32) }), 204);
    await fails(step(requestId, b64(32), "open", { nonce: b64(32) }), 503, "platform_quota_exceeded");
    await ok(step(requestId, claim, "open", { nonce: b64(32) }), 204);
    await ok(step(requestId, claim, "ready", { ready: signed("{}", { by: requestId, list: 0 }) }), 204);
    const view = await ok(call("GET", `${JOINS}/${requestId}`, { ip: "192.0.2.9" }, undefined, { "Lunafold-Claim": claim }));
    expect(Object.keys(view.steps).sort()).toEqual(["answer", "commit", "open", "ready"]);
  });
});
