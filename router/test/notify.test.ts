// state.md §9 guards beyond the mass delete (mass change, recent other writer), `guard.resolved` through the device
// outbox, `lock.changed` (stream.md §5) and the ephemeral relay (stream.md §8.6).
import { env } from "cloudflare:workers";
import { beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { FilesError, contentIdOf, crc32, crc32Hex, sha256Hex, type FilesPrincipal } from "../../contracts/ts/src/files-service.ts";
import { normalizeAppPassword, sha256Hex as sha256Text } from "../src/lib/crypto.ts";
import { RouterFilesService } from "../src/worker/files-service.ts";
import { bootstrap, call, device, fails, key, ok, sleep, stepUp, viewer, webLogin, type Deployment, type Json, type Web, type Who } from "./helpers/client.ts";

let dep: Deployment;
let web: Web;
let laptop: Who;
let machine: Who;
let ns: string;
let k = 11000;
const nextKey = () => key(++k);
const enc = new TextEncoder();
const svc = new RouterFilesService(env, () => undefined);

async function fileChange(who: Who, path: string, text: string, base: Json = { absent: true }): Promise<Json> {
  const bytes = enc.encode(text);
  const sha = await sha256Hex(bytes);
  const res = await call("PUT", `/v1/blobs/${sha}`, who, bytes, { "Content-Type": "application/octet-stream" });
  expect([200, 201]).toContain(res.status);
  await res.text();
  const chunks = [{ sha256: sha, size: bytes.byteLength }];
  return { op: "put", path, base, kind: "file", mtimeMs: 1_765_000_000_000, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks) };
}

const commit = (who: Who, changes: Json[], extra: Json = {}) => call("POST", `/v1/ns/${ns}/commit`, who, { idempotencyKey: nextKey(), changes, ...extra });

async function filesOf(who: Who, dir: string, n: number, text: (i: number) => string, base?: Json): Promise<Json[]> {
  const out: Json[] = [];
  for (let i = 0; i < n; i++) out.push(await fileChange(who, `${dir}/f${i}.txt`, text(i), base));
  return out;
}

async function appPassword(): Promise<FilesPrincipal> {
  const r = await ok(call("POST", "/v1/app-passwords", { token: dep.admin.token }, { name: "Finder", spaces: null }), 201);
  const v = await env.CONTROL.getByName("control").verifyAppPassword(await sha256Text(normalizeAppPassword(r.password)!), "192.0.2.5");
  if (!v.ok || v.value === null) throw new Error("verification failed");
  return v.value;
}

beforeAll(async () => {
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
  laptop = { token: dep.laptop.token };
  machine = { token: dep.machine.token };
  ns = dep.space.spaceId;
});

describe("guards (state.md §9)", () => {
  it("holds a mass change by the machine, but not the same edits by the laptop", async () => {
    await ok(commit(machine, await filesOf(machine, "mc", 60, (i) => `v1 ${i}`), { options: { autoParents: true } }));
    const edits = await filesOf(machine, "mc", DEFAULTS.massDeleteMinFiles + 1, (i) => `v2 ${i}`, { any: true });
    const e = await fails(commit(machine, edits), 409, "mass_delete_guard");
    expect(e.details).toMatchObject({ reason: "mass_change", changeCount: DEFAULTS.massDeleteMinFiles + 1, threshold: DEFAULTS.massDeleteMinFiles, deleteCount: 0, state: "pending" });
    // Laptops are not change-guarded (only web, app passwords and the machine are).
    await ok(commit(laptop, edits));
  });

  it("holds an app password's wide delete over another writer's recent, unseen files", async () => {
    await ok(commit(laptop, [await fileChange(laptop, "shared/a.txt", "from the laptop"), await fileChange(laptop, "shared/b.txt", "also")], { options: { autoParents: true } }));
    const finder = await appPassword();
    let err: unknown = null;
    try {
      await svc.commit(finder, ns, { idempotencyKey: nextKey(), changes: [{ op: "delete", path: "shared", base: { any: true }, recursive: true }] });
    } catch (e) {
      err = e;
    }
    expect(err).toBeInstanceOf(FilesError);
    expect((err as FilesError).code).toBe("mass_delete_guard");
    expect((err as FilesError).details).toMatchObject({ reason: "recent_other_writer", principal: { kind: "app_password" } });
    await ok(call("GET", `/v1/ns/${ns}/entry?path=shared/a.txt`, laptop));
  });

  it("tells the writing device about the decision through its outbox, once, after it reconnects", async () => {
    await ok(commit(machine, await filesOf(machine, "gr", 60, (i) => `gr ${i}`), { options: { autoParents: true } }));
    const e = await fails(commit(laptop, [{ op: "delete", path: "gr", base: { any: true }, recursive: true }]), 409, "mass_delete_guard");
    const id = e.details.confirmationId;
    // The laptop is offline when the owner decides.
    await stepUp(web);
    const confirmed = await ok(call("POST", `/v1/guards/${id}/confirm`, { cookie: web.cookie }, {}));
    const first = await device(dep.laptop.token, "laptop");
    const msg = await first.peer.next("guard.resolved");
    expect(msg).toMatchObject({ confirmationId: id, namespace: ns, decision: "confirmed", seq: confirmed.result.seq });
    first.peer.send({ type: "ack", replyTo: msg.id });
    await sleep(30);
    first.peer.close();
    const second = await device(dep.laptop.token, "laptop");
    await sleep(50);
    expect(second.peer.messages.some((m: Json) => m.type === "guard.resolved")).toBe(false);
    second.peer.close();
  });
});

describe("lock.changed (stream.md §5)", () => {
  it("tells connected devices when a lock is taken and released", async () => {
    await ok(commit(laptop, [await fileChange(laptop, "lockme.txt", "x")]));
    const { peer } = await device(dep.laptop.token, "laptop");
    const lock = await ok(call("POST", `/v1/ns/${ns}/locks`, { cookie: web.cookie }, { path: "lockme.txt", reason: "user", timeoutS: 60 }), 201);
    const on = await peer.next("lock.changed");
    expect(on).toMatchObject({ namespace: ns, path: "lockme.txt" });
    expect(on.lock.lockId).toBe(lock.lockId);
    await ok(call("DELETE", `/v1/ns/${ns}/locks/${lock.lockId}`, { cookie: web.cookie }), 204);
    const off = await peer.next("lock.changed");
    expect(off).toMatchObject({ namespace: ns, path: "lockme.txt", lock: null });
    peer.close();
  });
});

describe("ephemeral relay (stream.md §8.6)", () => {
  it("relays the holder's ephemeral updates to subscribed viewers, fenced and never stored", async () => {
    const sid = "5a4b3c2d-1e0f-4a9b-8c7d-6e5f4a3b2c1d";
    const { peer } = await device(dep.laptop.token, "laptop");
    const at = Date.now();
    const session = { sessionId: sid, agent: "claude", spaceId: ns, cwd: "", title: null, kind: "tui", stateSync: "metadata", stateBytes: null, updatedAt: at, createdAt: at, attached: null };
    await peer.request({ type: "session.register", session });
    const lease = (await peer.request({ type: "lease.request", sessionId: sid, kind: "tui", reason: "tui_started" })).result.lease;
    const v = await viewer(web.cookie);
    expect((await v.peer.request({ type: "session.subscribe", sessionId: sid, sinceSeq: 0 })).type).toBe("ack");
    const replay = await v.peer.wait((m: Json) => m.type === "session.events" && m.replay !== null);
    const lastSeq = replay.events.at(-1)?.seq ?? 0;

    const chunk = { n: 1, ts: at, update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text: "thinking" } } };
    const canonicalOnly = { n: 2, ts: at, update: { sessionUpdate: "user_message_chunk", content: { type: "text", text: "x" } } };
    peer.send({ type: "session.ephemeral", sessionId: sid, epoch: lease.epoch + 1, events: [chunk] });
    peer.send({ type: "session.ephemeral", sessionId: sid, epoch: lease.epoch, events: [chunk, canonicalOnly] });
    const relayed = await v.peer.next("session.ephemeral");
    expect(relayed).toMatchObject({ sessionId: sid, afterSeq: lastSeq, events: [chunk] });
    await sleep(30);
    expect(v.peer.messages.filter((m: Json) => m.type === "session.ephemeral")).toEqual([]);
    const page = await ok(call("GET", `/v1/sessions/${sid}/events?afterSeq=0`, { cookie: web.cookie }));
    expect(page.events.filter((e: Json) => e.type === "acp.update")).toEqual([]);
    v.peer.close();
    peer.close();
  });
});
