// A computer joins at a hub with its real lists (trust.md §10.2, §15 and §16.1): only a signed list brings it in, and only
// then its own key gets a token. The recovery code's list may come over the request, any other one not.
import { reset } from "cloudflare:test";
import { afterAll, beforeEach, expect, it } from "vitest";
import { joinedDeviceId } from "../../contracts/ts/src/index.ts";
import { setClock } from "../src/lib/clock.ts";
import { base64url, randomBytes, sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, fails, ok, ORIGIN, type Deployment, type Json } from "./helpers/client.ts";
import { JOINS, proveAccount, setSecret } from "./helpers/join.ts";
import { Chain, newCode, newMachine, type M } from "./helpers/lists.ts";

const clock = { t: 0 };
let dep: Deployment;
let mac: M;
let chain: Chain;

beforeEach(async () => {
  await reset();
  clock.t = Date.now() + 365 * 86_400_000;
  setClock(() => clock.t);
  dep = await bootstrap("none");
  await setSecret(undefined);
  mac = await newMachine("computer", "Mac", dep.laptop.device.deviceId);
  chain = new Chain(dep.deploymentId, [{ id: dep.space.spaceId, name: dep.space.name }], await newCode());
  chain.lists.push(await chain.first(mac));
  await ok(call("PUT", "/v1/trust/1", { token: dep.laptop.token }, chain.last), 204);
});
afterAll(() => setClock(null));

async function asks(): Promise<{ id: string; pc: M; call: (method: string, path: string, body?: unknown) => Promise<Response> }> {
  const claim = base64url(randomBytes(32));
  const opened: Json = await ok(
    call("POST", JOINS, { ip: "192.0.2.9" }, { os: "windows", arch: "amd64", appVersion: "0.2.0", claimSha256: await sha256Hex(claim), accountProof: await proveAccount(clock.t) }),
    201,
  );
  const id = opened.requestId as string;
  const pc = await newMachine("computer", "My-PC", joinedDeviceId(id));
  const at = (method: string, path: string, body?: unknown) => call(method, `${JOINS}/${id}${path}`, { ip: "192.0.2.9" }, body, { "Lunafold-Claim": claim });
  await ok(at("PUT", "/steps/commit", { name: "My-PC", day: pc.day.pub, seal: pc.line.seal, commit: "ab".repeat(32) }), 204);
  return { id, pc, call: at };
}
const token = async (m: M): Promise<Response> => {
  const text = JSON.stringify({ host: new URL(ORIGIN).host, at: clock.t, nonce: base64url(randomBytes(16)) });
  return call("POST", "/v1/trust/token", { ip: "192.0.2.9" }, await chain.sign("token", chain.list.n, text, m));
};

it("comes in by a list that a computer's yes signed, and by nothing before", async () => {
  const { pc, call: at } = await asks();
  await fails(token(pc), 401, "unauthorized");
  const next = await chain.next(mac, "yes", (l) => l.machines.push(pc.line));
  // The request is no way around a computer's token, whatever is signed.
  await fails(at("PUT", "/trust/2", next), 403, "forbidden");
  expect((await ok(at("GET", ""))).state).toBe("asks");
  await ok(call("PUT", "/v1/trust/2", { token: dep.laptop.token }, next), 204);
  chain.lists.push(next);
  expect((await ok(at("GET", ""))).state).toBe("in");
  expect((await ok(at("GET", "/trust?after=1"))).lists).toEqual([next]);
  const got = await ok(token(pc), 201);
  const devices: Json = await ok(call("GET", "/v1/devices", { token: got.token }));
  expect(devices.devices.find((d: Json) => d.deviceId === pc.id)).toMatchObject({ name: "My-PC", os: "windows" });
});

it("comes in by a list of the recovery code over its own request", async () => {
  const { pc, call: at } = await asks();
  const thief = new Chain(chain.workspace, chain.spaces, await newCode());
  thief.lists.push(...chain.lists);
  await fails(at("PUT", "/trust/2", await thief.next("code", "yes", (l) => l.machines.push(pc.line))), 403, "forbidden");
  const next = await chain.next("code", "yes", (l) => l.machines.push(pc.line));
  await ok(at("PUT", "/trust/2", next), 204);
  chain.lists.push(next);
  expect((await ok(at("GET", ""))).state).toBe("in");
  await ok(token(pc), 201);
});

it("gets nothing any more once a list took it off, and its old request asks nobody again", async () => {
  const { pc, call: at } = await asks();
  chain.lists.push(await chain.next(mac, "yes", (l) => l.machines.push(pc.line)));
  await ok(call("PUT", "/v1/trust/2", { token: dep.laptop.token }, chain.last), 204);
  const got = await ok(token(pc), 201);
  chain.lists.push(await chain.next(mac, "yes", (l) => void l.machines.pop()));
  await ok(call("PUT", "/v1/trust/3", { token: dep.laptop.token }, chain.last), 204);
  await fails(call("GET", "/v1/spaces", { token: got.token }), 401, "unauthorized");
  expect((await ok(at("GET", ""))).state).toBe("ended");
  expect((await ok(call("GET", "/v1/status", { token: dep.laptop.token }))).joins ?? []).toEqual([]);
  clock.t += 1000;
  await fails(token(pc), 401, "unauthorized");
});
