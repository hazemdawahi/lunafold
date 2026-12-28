// One conversation on all of a person's computers, the hub's half (DECISIONS.md section 111; state.md §4.1, §13.4; modes.md
// §5.5, §6): while Lunafold's own sessions are off, a computer writes a session that nobody holds with the version its copy
// goes on from (`seen`), a terminal's lease means that a reply runs, and one that ends in its reply leaves `behind` and
// starts nobody. Real sockets under a fake clock; one deployment, a session for each case.
import { evictDurableObject, runDurableObjectAlarm } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { contentIdOf, crc32, crc32Hex, sha256Hex } from "../../contracts/ts/src/files-service.ts";
import { DEFAULTS, type CommitRequest, type RunnerKind } from "../../contracts/ts/src/index.ts";
import type { App } from "../src/control/app.ts";
import type { SessionRec } from "../src/control/sessions/model.ts";
import { setClock } from "../src/lib/clock.ts";
import { bootstrap, call, device, fails, key, ok, stepUp, webLogin, type Deployment, type Json, type Peer, type Web } from "./helpers/client.ts";
import { joinComputer } from "./helpers/join.ts";
import { inApp } from "./helpers/push.ts";
import { expectFits } from "./helpers/schema.ts";

const vars = env as { LUNAFOLD_SESSIONS?: string | undefined };
const given = vars.LUNAFOLD_SESSIONS;
const clock = { t: Date.now() + 365 * 86_400_000 };
let dep: Deployment;
let web: Web;
let [macId, pcId, pcToken, serverToken] = ["", "", "", ""];
let [mac, pc, server]: [Peer, Peer, Peer] = [null!, null!, null!];
let n = 0;

/** Another version of the Worker with this value of the switch, and the three devices on it. */
async function deploy(word: string | undefined): Promise<void> {
  vars.LUNAFOLD_SESSIONS = word;
  await evictDurableObject(env.CONTROL.getByName("control"));
  mac = (await device(dep.laptop.token, "laptop")).peer;
  pc = (await device(pcToken, "laptop")).peer;
  server = (await device(serverToken, "machine")).peer;
}

beforeAll(async () => {
  setClock(() => clock.t);
  dep = await bootstrap("own");
  web = await webLogin(dep.admin.token);
  const joined = await joinComputer(web, "PC");
  const box = await ok(call("POST", "/v1/enroll", {}, { code: dep.machine.enrollmentCode, appVersion: "0.1.3", os: "linux", arch: "amd64" }), 201);
  [macId, pcId, pcToken, serverToken] = [dep.laptop.device.deviceId, joined.device.deviceId, joined.token, box.token];
  await deploy(undefined);
});
afterAll(() => {
  vars.LUNAFOLD_SESSIONS = given;
  setClock(null);
});

const sid = () => `5e550000-0000-4000-8000-${String(++n).padStart(12, "0")}`;
const pathOf = (id: string) => `sessions/${id}/transcript.jsonl`;
const acked = async (p: Peer, msg: Json): Promise<Json> => {
  const answer = await p.request(msg);
  expect(answer, JSON.stringify(answer)).toMatchObject({ type: "ack" });
  return answer.result;
};
/** The error that the hub answers with. */
const refused = async (p: Peer, msg: Json): Promise<Json> => {
  const answer = await p.request(msg);
  expect(answer, JSON.stringify(answer)).toMatchObject({ type: "error" });
  return answer;
};
const record = (id: string): Promise<SessionRec> => inApp((app) => structuredClone(app.sessions.get(id)!));
const stored = (id: string): Promise<number> => inApp((app) => app.files.tree.get("agt_claude", pathOf(id))?.version ?? 0);

/** What a computer sends for a conversation; `base` goes with `seen`, or takes whatever is there. */
async function request(who: Peer["who"], path: string, text: string, how: Partial<CommitRequest> & { over?: number } = {}): Promise<CommitRequest> {
  const bytes = new TextEncoder().encode(text);
  const sha256 = await sha256Hex(bytes);
  await (await call("PUT", `/v1/blobs/${sha256}`, who, bytes, { "Content-Type": "application/octet-stream" })).text();
  const chunks = [{ sha256, size: bytes.byteLength }];
  const { over, ...more } = how;
  const base = over === undefined ? { any: true as const } : over === 0 ? { absent: true as const } : { version: over };
  return {
    idempotencyKey: key(++n),
    changes: [{ op: "put", path, base, kind: "file", mtimeMs: clock.t, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks) }],
    options: { autoParents: true },
    ...more,
  };
}
const send = (who: Peer["who"], req: unknown) => call("POST", "/v1/ns/agt_claude/commit", who, req);
/** A computer commits the conversation, which goes on from `version`. */
const writes = async (p: Peer, id: string, text: string, version: number, more: Partial<CommitRequest> = {}): Promise<Response> =>
  send(p.who, await request(p.who, pathOf(id), text, { over: version, seen: { [id]: version }, ...more }));

const registration = (id: string, more: Json = {}): Json => ({
  type: "session.register",
  session: { sessionId: id, agent: "claude", spaceId: dep.space.spaceId, cwd: "shop", title: null, kind: "tui", stateSync: "full", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null, ...more },
});
const asks = (id: string, reason = "tui_prompt"): Json => ({ type: "lease.request", sessionId: id, kind: "tui", reason });
const says = (p: Peer, id: string, epoch: number, state: string) => acked(p, { type: "session.state", sessionId: id, epoch, state, turnId: null, snapshot: null });
const release = (p: Peer, id: string, epoch: number, reason?: string) =>
  acked(p, {
    type: "lease.release", sessionId: id, epoch,
    continuation: { needed: reason !== undefined, reason: reason ?? "none", turnState: reason === undefined ? "idle" : "mid_turn", turnId: null, cutAt: null, fromDeviceId: null },
    resumeFrom: { agentSeq: 0, spaceSeqs: {}, transcript: null },
  });
/** A new session of this computer with one line stored, which nobody holds. */
async function begins(p: Peer, more: Json = {}): Promise<string> {
  const id = sid();
  await ok(writes(p, id, `${id}\n`, 0));
  await acked(p, registration(id, more));
  return id;
}
/** A prompt was typed: the computer has the session, and says so. Returns the epoch. */
async function types(p: Peer, id: string, state: string | null = "running"): Promise<number> {
  const { lease } = await acked(p, asks(id));
  if (state !== null) await says(p, id, lease.epoch, state);
  return lease.epoch;
}
/** A sign of life of a device. A server has no lease that it could renew (D-1085). */
const lives = (p: Peer) => acked(p, p === server ? { type: "presence.awake" } : { type: "lease.renew", leases: [] });
const alarm = () => runDurableObjectAlarm(env.CONTROL.getByName("control"));
/** Time passes in which these computers give their signs of life. */
async function passes(ms: number, alive: Peer[] = [mac, pc, server]): Promise<void> {
  const step = DEFAULTS.leaseTtlMs / 4;
  for (let t = 0; t < ms; t += step) {
    clock.t += step;
    for (const p of alive) await lives(p);
    await alarm();
  }
}
/** No device was given the session. */
async function nobodyGoesOn(id: string): Promise<void> {
  const s = await record(id);
  expect([s.lease, s.pendingContinuation, s.queue]).toEqual([null, null, []]);
  for (const p of [mac, pc, server]) {
    await lives(p);
    expect(p.messages.filter((m) => m.type === "lease.granted" || m.type === "session.create")).toEqual([]);
  }
}
const rings = (): Promise<boolean> => inApp((app) => app.notify.isOpen(`asleep:${macId}`));

describe("a commit with `seen`", () => {
  it("lets two computers write in turns 50 times, without a lease", async () => {
    const id = sid();
    let text = "";
    let version = 0;
    for (let i = 0; i < 50; i++) {
      text += `line ${i}\n`;
      version = (await ok(writes(i % 2 === 0 ? mac : pc, id, text, version))).results.find((r: Json) => r.path === pathOf(id)).entry.version;
      if (i === 0) await acked(mac, registration(id)); // the hub did not know it before
    }
    expect(await stored(id)).toBe(version);
    expect(await record(id)).toMatchObject({ epoch: 0, lease: null, registeredByDeviceId: macId });
  });

  it("gives one of two that go on from the same version a conflict, with the stored one", async () => {
    const id = await begins(mac);
    const version = await stored(id);
    const both = await Promise.all([writes(mac, id, "a\n", version), writes(pc, id, "b\n", version)]);
    expect(both.map((r) => r.status).sort()).toEqual([200, 409]);
    const now = await stored(id);
    const { details } = await fails(both.find((r) => r.status === 409)!, 409, "conflict");
    expect(details.conflicts).toEqual([{ path: pathOf(id), expected: { version }, current: expect.objectContaining({ version: now }) }]);
    await both.find((r) => r.status === 200)!.text();
  });

  it("says what is wrong with a session that the hub does not know, and with one that has nothing stored", async () => {
    const id = sid();
    const { details } = await fails(writes(pc, id, "a\n", 7), 409, "conflict");
    expect(details.conflicts).toEqual([{ path: pathOf(id), expected: { version: 7 }, current: null }]);
    await ok(writes(pc, id, "a\n", 0));
    const again = await fails(writes(mac, id, "b\n", 0), 409, "conflict");
    expect(again.details.conflicts[0]).toMatchObject({ expected: { absent: true }, current: { version: await stored(id) } });
  });

  it("checks it also when the conversation itself is not in the commit, and its base after that", async () => {
    const id = await begins(mac);
    const version = await stored(id);
    const side = `sessions/${id}/dir/tool-results/one.txt`;
    await fails(send(pc.who, await request(pc.who, side, "x", { seen: { [id]: version + 1 } })), 409, "conflict");
    await fails(send(pc.who, await request(pc.who, side, "x")), 409, "stale_epoch"); // it names nothing
    await ok(send(pc.who, await request(pc.who, side, "x", { seen: { [id]: version } })));
    const { details } = await fails(send(pc.who, await request(pc.who, pathOf(id), "y\n", { over: version + 9, seen: { [id]: version } })), 409, "conflict");
    expect(details.conflicts[0].expected).toEqual({ version: version + 9 });
  });

  it("goes before an epoch, right or wrong", async () => {
    const id = await begins(mac);
    const version = await stored(id);
    await fails(writes(mac, id, "a\n", version - 1, { epochs: { [id]: 0 } }), 409, "conflict");
    await ok(writes(pc, id, "a\n", version, { epochs: { [id]: 41 } }));
  });

  it("keeps the others out while a computer has the session, and lets its holder leave the epoch out", async () => {
    const id = await begins(mac);
    const epoch = await types(pc, id);
    const version = await stored(id);
    const { details } = await fails(writes(mac, id, "a\n", version), 409, "stale_epoch");
    expect(details).toEqual({ sessionId: id, currentEpoch: epoch, holderDeviceId: pcId });
    await ok(writes(pc, id, "a\n", version, { seen: undefined as never, epochs: { [id]: epoch } }));
    await fails(writes(pc, id, "b\n", version), 409, "conflict");
    await ok(writes(pc, id, "b\n", await stored(id)));
    await fails(writes(pc, id, "c\n", await stored(id), { epochs: { [id]: epoch - 1 } }), 409, "stale_epoch");
    await release(pc, id, epoch);
    await ok(writes(mac, id, "c\n", await stored(id)));
  });

  it("is worth nothing from a server, a page or an app password", async () => {
    const id = await begins(mac);
    const version = await stored(id);
    await fails(writes(server, id, "a\n", version), 403, "forbidden");
    const req = await request(mac.who, pathOf(id), "a\n", { over: version, seen: { [id]: version } });
    const as = (kind: "web_session" | "app_password") =>
      inApp((app) => app.commit({ kind, id: "somebody", name: "Somebody", spaces: null, readOnly: false } as never, "agt_claude", { ...req, idempotencyKey: key(++n) }, "commit").then(() => "written", (e: { code: string }) => e.code));
    expect(await as("web_session")).toBe("forbidden");
    expect(await as("app_password")).toBe("forbidden");
    expect(await stored(id)).toBe(version);
  });

  it("lets no server write, replace, move or delete a conversation, whatever it names", async () => {
    // An agent opens a conversation with the limits that stand in its file, such as one that never asks.
    const any = { base: { any: true }, toBase: { any: true } };
    for (const ns of ["agt_claude", "agt_codex"]) {
      const commit = (p: Peer, change: Json, more: Json = {}) => call("POST", `/v1/ns/${ns}/commit`, p.who, { idempotencyKey: key(++n), changes: [change], options: { autoParents: true }, ...more });
      const put = async (p: Peer, path: string): Promise<Json> => (await request(p.who, path, `${path} by ${p === server ? "a server" : "a computer"}\n`)).changes[0]!;
      const refuses = async (change: Json, more: Json = {}) => expect((await fails(commit(server, change, more), 403, "forbidden")).details).toEqual({ reason: "sessions_off" });
      const [fresh, early, known] = [sid(), sid(), sid()];
      await acked(mac, registration(known, { agent: ns.slice(4) }));
      expect((await refused(server, registration(fresh, { agent: ns.slice(4) }))).details, "somebody typed there").toEqual({ reason: "sessions_off" });
      for (const id of [early, known]) await ok(commit(mac, await put(mac, pathOf(id)), { seen: { [id]: 0 } }));
      await ok(commit(mac, await put(mac, `conflicts/x/${fresh}/transcript.jsonl`)));
      const tree = () => inApp((app) => ["sessions", "conflicts"].map((of) => app.files.tree.children(ns, of).map((e) => [e.path, app.files.tree.get(ns, `${e.path}/transcript.jsonl`)?.version])));
      const before = await tree();
      for (const id of [fresh, early, known]) {
        const path = `sessions/${id}`;
        for (const change of [
          await put(server, pathOf(id)), { op: "mkdir", path, mtimeMs: clock.t, ...any }, { op: "delete", path, recursive: true, ...any },
          { op: "move", from: `conflicts/x/${fresh}`, to: path, ...any }, { op: "copy", from: `conflicts/x/${fresh}`, to: path, ...any }, { op: "move", from: path, to: "conflicts/y", ...any },
        ]) {
          for (const more of [{}, { epochs: { [id]: 0 } }, { seen: { [id]: 0 } }]) await refuses(change, more);
        }
      }
      // The folder around them is no way past that, nor is a place beside them.
      for (const change of [
        { op: "delete", path: "sessions", recursive: true, ...any }, { op: "move", from: "sessions", to: "conflicts/y", ...any }, { op: "move", from: "conflicts/x", to: "sessions", ...any },
        { op: "copy", from: "conflicts/x", to: "sessions", ...any }, await put(server, `conflicts/z/${fresh}/transcript.jsonl`),
      ]) await refuses(change);
      expect(await tree()).toEqual(before);
    }
  });

  it("is a record of whole numbers from 0 on, at most one for each change", async () => {
    const id = sid();
    const req = await request(mac.who, pathOf(id), "a\n");
    for (const [seen, field] of [[[], "seen"], ["x", "seen"], [null, "seen"], [{ [id]: -1 }, `seen.${id}`], [{ [id]: 1.5 }, `seen.${id}`], [{ [id]: "0" }, `seen.${id}`], [{ [id]: 0, [sid()]: 0 }, "seen"]] as const) {
      const { details } = await fails(send(mac.who, { ...req, seen }), 422, "invalid_request");
      expect(details.field, JSON.stringify(seen)).toBe(field);
    }
    expect(await stored(id)).toBe(0);
  });
});

describe("the lease of a terminal", () => {
  it("names the stored conversation and who wrote it last, and nothing where none is stored", async () => {
    const id = await begins(mac);
    const version = await stored(id);
    const result = await acked(pc, asks(id));
    expectFits(result, "LeaseRequestResult", "stream.json");
    expect(result.transcript).toEqual({ version, size: id.length + 1, contentId: expect.stringMatching(/^[0-9a-f]{64}$/), deviceId: macId });
    expect((await acked(pc, asks(id))).transcript).toEqual(result.transcript); // asked again, while it has it
    const empty = sid();
    await acked(mac, registration(empty, { stateSync: "metadata" }));
    expect(await acked(mac, asks(empty))).not.toHaveProperty("transcript");
  });

  it("refuses another computer only while the reply runs, and says why", async () => {
    const id = await begins(mac);
    for (const state of [null, "running", "awaiting_permission"]) {
      const epoch = await types(mac, id, state);
      const error = await refused(pc, asks(id));
      expect(error, `${state}`).toMatchObject({ code: "lease_held", details: { holderDeviceId: macId, holderKind: "laptop", why: "running" } });
      await release(mac, id, epoch);
    }
    const epoch = await types(mac, id);
    await says(mac, id, epoch, "idle");
    expect((await acked(pc, asks(id))).lease).toMatchObject({ holderDeviceId: pcId, epoch: epoch + 1 });
    expect(await mac.next("lease.lost")).toMatchObject({ sessionId: id, epoch, reason: "superseded" });
    const s = await record(id);
    expect([s.behind ?? null, s.pendingContinuation]).toEqual([null, null]);
  });

  it("is not refused for a process that may still run, a server's place or files that wait", async () => {
    const id = await begins(mac);
    await inApp((app) => {
      const s = app.sessions.get(id)!;
      s.mayStillRun = { deviceId: macId, instanceId: "x", bootId: null, epoch: 0, until: clock.t + 60_000 };
      s.staysInCloud = true;
      app.sessions.store.save(s);
    });
    await acked(mac, registration(id, { behind: true, filesOnly: true }));
    expect(await record(id)).toMatchObject({ behind: macId, filesOnly: true });
    expect((await acked(pc, asks(id))).lease.holderDeviceId).toBe(pcId);
  });

  it("is refused with `behind` while messages of another computer are missing", async () => {
    const id = await begins(mac, { behind: true });
    const error = await refused(pc, asks(id));
    expect(error).toMatchObject({ code: "lease_held", details: { holderDeviceId: macId, holderKind: "laptop", why: "behind" } });
    expect((await acked(mac, asks(id))).lease.holderDeviceId).toBe(macId); // not for the one that has them
  });

  it("goes back again and again at rest, and nothing slows that down", async () => {
    const id = await begins(mac);
    for (let i = 0; i < 12; i++) await release(mac, id, await types(mac, id, i < 6 ? "idle" : null));
    const s = await record(id);
    expect([s.giveBacks ?? null, s.behind ?? null, s.pendingContinuation]).toEqual([null, null, null]);
    expect((await acked(pc, asks(id))).lease.holderDeviceId).toBe(pcId);
  });
});

describe("a reply that was cut", () => {
  /** Its lease ends while the reply runs; what a computer that comes back finds. */
  const cuts: [string, (id: string, epoch: number) => Promise<unknown>][] = [
    ["the lease ran out", () => passes(DEFAULTS.leaseTtlMs + 5000)],
    ["the computer went to sleep", (id, epoch) => release(mac, id, epoch, "sleep")],
    ["the daemon stopped", (id, epoch) => release(mac, id, epoch, "shutdown")],
    ["the daemon is another process", async () => void (mac = (await device(dep.laptop.token, "laptop")).peer)],
  ];
  for (const [what, cut] of cuts) {
    for (const state of ["running", "awaiting_permission", null]) {
      it(`leaves \`behind\` and starts nobody: ${what}, ${state ?? "before its first word"}`, async () => {
        const id = await begins(mac, { attached: { kind: "tui", wrapped: false, pid: 7 } });
        const { lease } = await acked(mac, asks(id));
        if (state !== null) await says(mac, id, lease.epoch, state);
        await cut(id, lease.epoch);
        expect(await record(id)).toMatchObject({ behind: macId, filesOnly: false });
        await nobodyGoesOn(id);
        expect((await refused(pc, asks(id))).details).toMatchObject({ holderDeviceId: macId, why: "behind" });
        // With it, the mark stays; the word of another computer is none about it; without it, everything is here.
        await acked(mac, registration(id, { behind: true }));
        await acked(pc, registration(id));
        expect((await record(id)).behind).toBe(macId);
        await acked(mac, registration(id));
        expect((await record(id)).behind).toBeNull();
        expect((await acked(pc, asks(id))).lease.holderDeviceId).toBe(pcId);
      });
    }
  }

  it("is forgotten once the computer that is behind sent its conversation, and by no other commit", async () => {
    const id = await begins(mac);
    await release(mac, id, await types(mac, id), "sleep");
    await ok(send(mac.who, await request(mac.who, `sessions/${id}/dir/tool-results/one.txt`, "x", { seen: { [id]: await stored(id) } })));
    await fails(writes(mac, id, "a\n", (await stored(id)) + 1), 409, "conflict");
    // A window that closes on another computer leaves a line that nobody said, and that goes up.
    await ok(writes(pc, id, `${id}\nlast-prompt\n`, await stored(id)));
    expect((await record(id)).behind).toBe(macId);
    expect((await refused(pc, asks(id))).details).toMatchObject({ holderDeviceId: macId, why: "behind" });
    await ok(writes(mac, id, "a\n", await stored(id)));
    expect((await record(id)).behind).toBeNull();
  });

  it("is forgotten when the person sends the message again on another computer", async () => {
    const id = await begins(mac);
    await release(mac, id, await types(mac, id), "sleep");
    const again = { ...asks(id), anyway: true };
    // A start is no message, and a word that is not `true` says nothing.
    for (const ask of [{ ...asks(id, "tui_started"), anyway: true }, { ...asks(id), anyway: "true" }]) {
      expect((await refused(pc, ask)).details).toMatchObject({ holderDeviceId: macId, why: "behind" });
    }
    const { lease } = await acked(pc, again);
    expect([lease.holderDeviceId, (await record(id)).behind]).toEqual([pcId, null]);
    await acked(mac, registration(id, { behind: true })); // it comes back, and somebody went on without it
    expect((await record(id)).behind).toBeNull();
    // It is no way around a reply that runs, and says nothing where nothing is missing.
    await says(pc, id, lease.epoch, "running");
    expect((await refused(mac, again)).details).toMatchObject({ holderDeviceId: pcId, why: "running" });
    await release(pc, id, lease.epoch);
    expect((await acked(mac, again)).lease.holderDeviceId).toBe(macId);
  });

  it("leaves nothing when it rested, whichever way the lease ends", async () => {
    for (const [what, cut] of cuts) {
      if (what.includes("sleep") || what.includes("stopped")) continue; // `needed` says that something is left
      const id = await begins(mac);
      await types(mac, id, "idle");
      await cut(id, 0);
      const s = await record(id);
      expect([s.lease, s.behind ?? null, s.pendingContinuation], what).toEqual([null, null, null]);
    }
  });

  it("gives the session to nobody when the terminal closes, nor in the hour after", async () => {
    const id = await begins(mac, { attached: { kind: "tui", wrapped: false, pid: 7 } });
    await types(mac, id);
    await inApp((app) => app.notify.close(`asleep:${macId}`));
    await passes(DEFAULTS.leaseTtlMs + 5000);
    expect([(await record(id)).behind, await rings()]).toEqual([macId, false]); // and no phone rings for it
    await acked(mac, registration(id));
    clock.t += 3_600_000;
    await alarm();
    for (const p of [mac, pc, server]) await acked(p, { type: "presence.awake" });
    await alarm();
    await nobodyGoesOn(id);
  });

  it("tells nobody to open a computer that was removed", async () => {
    const old = await joinComputer(web, "old-pc");
    const { peer } = await device(old.token, "laptop");
    const [running, waiting] = [await begins(peer), await begins(peer, { behind: true })];
    await types(peer, running);
    await stepUp(web);
    await ok(call("DELETE", `/v1/devices/${old.device.deviceId}`, { cookie: web.cookie }), 204);
    for (const id of [running, waiting]) {
      expect((await record(id)).behind ?? null).toBeNull();
      await nobodyGoesOn(id);
      expect((await acked(pc, asks(id))).lease.holderDeviceId).toBe(pcId);
    }
  });
});

describe("what a prompt costs", () => {
  /** Rows that `fn` wrote, the alarm among them. */
  async function rows(fn: () => Promise<unknown>): Promise<number> {
    const count = await inApp((app: App, { storage }) => {
      const { sql } = app.db;
      const exec = sql.exec.bind(sql);
      const setAlarm = storage.setAlarm.bind(storage);
      const cursors: { rowsWritten: number }[] = [];
      let alarms = 0;
      (sql as { exec: unknown }).exec = (q: string, ...args: never[]) => {
        const c = exec(q, ...args);
        cursors.push(c);
        return c;
      };
      storage.setAlarm = (at) => ((alarms += 1), setAlarm(at));
      return {
        done: () => {
          delete (sql as { exec?: unknown }).exec;
          delete (storage as { setAlarm?: unknown }).setAlarm;
          return alarms + cursors.reduce((sum, c) => sum + c.rowsWritten, 0);
        },
      };
    });
    await fn();
    return inApp(() => count.done());
  }

  it("is a few rows for each step", async () => {
    const id = await begins(mac);
    let epoch = 0;
    const steps = async (): Promise<Record<string, number>> => ({
      grant: await rows(async () => (epoch = (await acked(mac, asks(id))).lease.epoch)),
      running: await rows(() => says(mac, id, epoch, "running")),
      commit: await rows(async () => ok(writes(mac, id, `${epoch}\n`, await stored(id), { seen: undefined as never, epochs: { [id]: epoch } }))),
      idle: await rows(() => says(mac, id, epoch, "idle")),
      release: await rows(() => release(mac, id, epoch)),
    });
    await steps(); // the first one of a session is told apart from the others
    const cost = await steps();
    const typed = await rows(async () => ok(writes(pc, id, "without a lease\n", await stored(id))));
    const moved = await rows(() => acked(pc, asks(id))); // the other computer was the last one to have it
    for (const [step, count] of Object.entries({ ...cost, typed, moved })) expect(count, step).toBeLessThanOrEqual(8);
    expect(Object.values(cost).reduce((a, b) => a + b, 0)).toBeLessThanOrEqual(20);
  });
});

describe("with Lunafold's own sessions on", () => {
  beforeAll(() => deploy("on"));

  it("counts `seen` for nothing: every case is as it was", async () => {
    const id = sid();
    await fails(writes(pc, id, "a\n", 0), 409, "stale_epoch");
    await acked(mac, registration(id, { stateSync: "metadata" }));
    await fails(writes(pc, id, "a\n", 0), 409, "stale_epoch");
    await fails(writes(mac, id, "a\n", 0), 409, "stale_epoch"); // it names no epoch
    await ok(writes(mac, id, "a\n", 0, { epochs: { [id]: 0 }, seen: { [id]: 9 } }));
    await fails(writes(server, id, "b\n", await stored(id)), 409, "stale_epoch");
    const { lease } = await acked(mac, asks(id));
    await fails(writes(mac, id, "b\n", await stored(id)), 409, "stale_epoch");
    await ok(writes(mac, id, "b\n", await stored(id), { epochs: { [id]: lease.epoch } }));
  });

  it("keeps a terminal's session while it is open, and goes on with a reply that was cut", async () => {
    const id = sid();
    await acked(mac, registration(id, { stateSync: "metadata" }));
    await ok(writes(mac, id, "a\n", 0, { epochs: { [id]: 0 } }));
    const result = await acked(mac, asks(id));
    expect(result).not.toHaveProperty("transcript");
    await says(mac, id, result.lease.epoch, "idle");
    const error = await refused(pc, asks(id));
    expect(error).toMatchObject({ code: "lease_held", details: { holderDeviceId: macId, holderKind: "laptop" } });
    expect(error.details).not.toHaveProperty("why");
    await says(mac, id, result.lease.epoch, "running");
    await release(mac, id, result.lease.epoch, "sleep");
    const s = await record(id);
    expect(s.behind ?? null).toBeNull();
    const cut = s.pendingContinuation ?? (await mac.next("lease.granted")).continuation;
    expect(cut).toMatchObject({ needed: true, reason: "sleep" });
    const kind: RunnerKind | undefined = s.lease?.kind;
    expect(kind === undefined || kind === "acp").toBe(true);
  });

  it("refuses for files that wait, and a commit does not end `behind`", async () => {
    const id = sid();
    await acked(mac, registration(id, { stateSync: "metadata", behind: true, filesOnly: true }));
    await ok(writes(mac, id, "a\n", 0, { epochs: { [id]: 0 } }));
    expect((await record(id)).behind).toBe(macId);
    for (const ask of [asks(id), { ...asks(id), anyway: true }]) {
      expect((await refused(pc, ask)).details).toEqual({ holderDeviceId: macId, holderKind: "laptop" });
    }
  });
});
