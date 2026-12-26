// A new computer beside an old one, or in its place, as the hub sees it: the lists that each computer writes for itself
// (state.md §13.7), what a computer says is back (stream.md §7.6, files-api.md §12), and what becomes of the sessions of
// a computer that is removed (modes.md §2). Real sockets under a fake clock; every test has a deployment of its own.
import { reset } from "cloudflare:test";
import { afterAll, afterEach, beforeEach, describe, expect, it } from "vitest";
import example from "../../contracts/examples/files-api/Device.new-computer.json";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { contentIdOf, crc32, crc32Hex, sha256Hex } from "../../contracts/ts/src/files-service.ts";
import { setClock } from "../src/lib/clock.ts";
import { bootstrap, call, device, fails, key, ok, registers, stepUp, viewer, webLogin, type Deployment, type Json, type Peer, type Web, type Who } from "./helpers/client.ts";
import { fits, joinComputer } from "./helpers/join.ts";
import { inApp } from "./helpers/push.ts";

const clock = { t: 0 };
let dep: Deployment;
let web: Web;
let n = 0;
/** The old computer and the new one: their ids, tokens and connections. */
let [old, next] = ["", ""];
let [mac, air]: [Peer, Peer] = [null!, null!];
let [macToken, airToken] = ["", ""];

beforeEach(async () => {
  await reset();
  clock.t = Date.now() + 365 * 86_400_000;
  setClock(() => clock.t);
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
  [old, macToken] = [dep.laptop.device.deviceId, dep.laptop.token];
  mac = (await device(macToken, "laptop")).peer;
  const joined = await joinComputer(web, "MacBook-Air");
  [next, airToken] = [joined.device.deviceId, joined.token];
  air = (await device(airToken, "laptop", { capabilities: ["acp", "setup_sync", "one_of_a_newer_version", "acp", 5, ""] })).peer;
});
afterEach(() => {
  mac.close();
  air.close();
});
afterAll(() => setClock(null));

const shown = async (id: string): Promise<Json> => {
  const { devices } = await ok(call("GET", "/v1/devices", { token: macToken }));
  for (const d of devices) fits(d, "Device");
  return devices.find((d: Json) => d.deviceId === id);
};
const remove = async (id: string): Promise<void> => {
  await stepUp(web);
  await ok(call("DELETE", `/v1/devices/${id}`, { cookie: web.cookie }), 204);
};

const commit = (who: Who, changes: Json[], more: Json = {}) => call("POST", "/v1/ns/agt_claude/commit", who, { idempotencyKey: key(++n), changes, options: { autoParents: true }, ...more });
async function fileChange(who: Who, path: string, content: string, base: Json = { absent: true }): Promise<Json> {
  const bytes = new TextEncoder().encode(content);
  const sha256 = await sha256Hex(bytes);
  await call("PUT", `/v1/blobs/${sha256}`, who, bytes);
  const chunks = [{ sha256, size: bytes.byteLength }];
  return { op: "put", path, base, kind: "file", mtimeMs: clock.t, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks) };
}

describe("the lists of each computer (state.md §13.7)", () => {
  const list = (id: string, name = "manifest.json") => `config/devices/${id}/${name}`;
  const read = (path: string, token: string) => call("GET", `/v1/ns/agt_claude/entry?path=${encodeURIComponent(path)}`, { token });
  /** The two computers, as who asks; the tokens are there only once a test runs. */
  const Mac = () => ({ token: macToken });
  const Air = () => ({ token: airToken });

  it("are written by that computer alone, and read by every device", async () => {
    for (const name of ["manifest.json", "skipped.json", "redactions.json"]) await ok(commit(Mac(), [await fileChange(Mac(), list(old, name), "{}")]));
    await ok(commit(Air(), [await fileChange(Air(), list(next), "{}")]));
    const { version } = await ok(read(list(old), airToken));
    await ok(read(list(old), dep.machine.token));

    const others: Json[] = [
      await fileChange(Air(), list(old), "{ }", { version }),
      { op: "delete", path: list(old), base: { version } },
      { op: "delete", path: `config/devices/${old}`, base: { any: true }, recursive: true },
      { op: "delete", path: "config/devices", base: { any: true }, recursive: true },
      { op: "delete", path: "config", base: { any: true }, recursive: true },
      { op: "move", from: list(old), to: list(next, "skipped.json"), base: { version } },
      { op: "move", from: list(next), to: list(old, "skipped.json"), base: { any: true } },
      { op: "mkdir", path: `config/devices/${old}`, base: { any: true }, mtimeMs: clock.t },
    ];
    for (const change of others) await fails(commit(Air(), [change]), 403, "forbidden");
    await fails(commit({ token: dep.machine.token }, [await fileChange({ token: dep.machine.token }, list(old), "{ }", { version })]), 403, "forbidden");
    expect((await ok(read(list(old), macToken))).version).toBe(version);
    await ok(commit(Mac(), [{ op: "delete", path: list(old), base: { version } }]));
  });

  it("have three names, below the id of a device; the lists of older computers stay where they are", async () => {
    for (const path of [list(old, "other.json"), `${list(old)}/x`, list("mac"), "config/devices/manifest.json"]) {
      await fails(commit(Mac(), [await fileChange(Mac(), path, "{}")]), 422, "invalid_agent_path");
    }
    for (const path of ["tooling/manifest.json", "config/skipped.json", "config/redactions.json", "config/hooks/check.sh"]) await ok(commit(Mac(), [await fileChange(Mac(), path, "{}")]));
  });

  it("a new computer hears of each deleted setup file whether its commit was one of the setup", async () => {
    for (const [name, message] of [["mine", "setup"], ["lost", undefined]]) {
      const path = `config/agents/${name}.md`;
      const put = await ok(commit(Mac(), [await fileChange(Mac(), path, name!)], { message: "setup" }));
      await ok(commit(Mac(), [{ op: "delete", path, base: { any: true } }], message ? { message } : {}));
      const { items } = await ok(call("GET", "/v1/ns/agt_claude/deleted?prefix=config", Air()));
      const { deletedSeq, lastEntry } = items.find((i: Json) => i.path === path);
      expect(lastEntry.version).toBe(put.seq);
      const { versions } = await ok(call("GET", `/v1/ns/agt_claude/history?path=${encodeURIComponent(path)}&limit=1`, Air()));
      expect(versions).toMatchObject([{ op: "delete", seq: deletedSeq, message: message ?? null }]);
    }
  });

  it("stay for the others after their computer was removed, and nobody writes them any more", async () => {
    const tools = JSON.stringify({ npmGlobals: [{ name: "vercel", version: "60.0.0" }] });
    await ok(commit(Mac(), [await fileChange(Mac(), list(old), tools)]));
    await remove(old);
    const { version, size } = await ok(read(list(old), airToken));
    expect(size).toBe(tools.length);
    await fails(commit(Mac(), [{ op: "delete", path: list(old), base: { version } }]), 401, "unauthorized");
    await fails(commit(Air(), [{ op: "delete", path: list(old), base: { version } }]), 403, "forbidden");
  });
});

describe("what is back on a computer (stream.md §7.6)", () => {
  const { restore } = example;
  const status = (more: Json = {}): Json => ({ type: "device.status", status: { sync: { state: "syncing", namespaces: [], guards: [] }, agents: [], diskFreeBytes: null, uptimeS: 5, warnings: [], ...more } });
  /** The new computer reports; its next answer comes after the hub has read that. */
  const says = async (more: Json = {}): Promise<Json> => {
    clock.t += DEFAULTS.deviceStatusMinIntervalMs;
    air.send(status(more));
    await air.request({ type: "from.a.newer.version" });
    return (await shown(next)).restore;
  };

  it("is on the device as it said it, with what it can do; a wrong field costs the whole report", async () => {
    expect((await shown(next)).capabilities).toEqual(["acp", "setup_sync", "one_of_a_newer_version"]);
    expect(await says()).toBeUndefined();
    expect(await says({ restore: { state: "coming" } })).toEqual({ state: "coming" });
    expect(await says({ restore: { ...restore, of: "a newer version" } })).toEqual(restore);
    for (const wrong of [
      5,
      {},
      { ...restore, state: "nearly" },
      { ...restore, projects: { here: 1, all: 2 } },
      { ...restore, sessions: { here: -1, all: 2, bytes: 0 } },
      { ...restore, ready: { here: 4, all: 6 } },
      { ...restore, leftMs: "soon" },
      { ...restore, last: { sessionId: "<b>" } },
      { ...restore, last: { ...restore.last, here: false } },
    ]) {
      expect(await says({ restore }), "before").toEqual(restore);
      expect(await says({ restore: wrong }), JSON.stringify(wrong)).toBeUndefined();
    }
  });

  it("goes with the report that has none, and that everything is there stays for a day", async () => {
    await says({ restore });
    expect(await says()).toBeUndefined();
    const done = { ...restore, state: "everything" };
    expect(await says({ restore: done })).toEqual(done);
    expect(await says()).toEqual(done);
    clock.t += 86_400_000 - 2 * DEFAULTS.deviceStatusMinIntervalMs - 1;
    expect(await says()).toEqual(done);
    expect(await says()).toBeUndefined();
    expect(await says()).toBeUndefined();
    await says({ restore });
    await remove(next);
    expect((await shown(next)).restore).toBeUndefined();
  });

  it("an older computer and one that never connected say nothing, and the hub says that it knows", async () => {
    mac.close();
    mac = (await device(macToken, "laptop", { capabilities: undefined })).peer;
    expect(await shown(old)).toMatchObject({ capabilities: [] });
    expect(await shown(old)).not.toHaveProperty("restore");
  });

  it("100 reports with other counts are stored once a minute at most (D-683), and a page hears of each count", async () => {
    const rows = async (report: (i: number) => Json): Promise<number> => {
      let written = 0;
      await inApp((app) => {
        const run = app.db.run.bind(app.db);
        app.db.run = (...a) => {
          const did = run(...a);
          written += did;
          return did;
        };
      });
      for (let i = 0; i < 100; i++) {
        clock.t += DEFAULTS.deviceStatusMinIntervalMs;
        air.send(status(report(i)));
        await air.request({ type: "from.a.newer.version" });
      }
      await inApp((app) => void Reflect.deleteProperty(app.db, "run"));
      return written;
    };
    const without = await rows(() => ({}));
    expect(without).toBeLessThan(10);
    const minutes = Math.ceil((100 * DEFAULTS.deviceStatusMinIntervalMs) / DEFAULTS.deviceReportSaveIntervalMs);
    const page = (await viewer(web.cookie, ["status"])).peer;
    expect(await rows((i) => ({ restore: { ...restore, sessions: { here: i, all: 100, bytes: 100 - i } } }))).toBeLessThanOrEqual(without + minutes);
    await page.request({ type: "unsubscribe", topics: [] });
    const heard = page.messages.flatMap((m) => (m.type === "status.changed" ? [m.status.devices.find((d: Json) => d.deviceId === next).restore?.sessions?.here] : []));
    expect(new Set(heard).size).toBeGreaterThan(90);
    page.close();
  });
});

describe("the sessions of before (state.md §13.3, D-877)", () => {
  const sid = () => `4d000000-0000-4000-8000-${String(++n).padStart(12, "0")}`;
  const day = 86_400_000;
  /** What a device says of a session that it found on its disk. */
  const found = (id: string, updatedAt: number, more: Json = {}): Json => ({
    sessionId: id, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, kind: "tui", stateSync: "metadata", stateBytes: null, updatedAt, createdAt: updatedAt - 1000, attached: null, ...more,
  });
  const says = async (p: Peer, session: Json) => expect(await p.request({ type: "session.register", session })).toMatchObject({ type: "ack" });

  it("stand in the list by the day they were used, not by the day they came", async () => {
    const [week, month, soon] = [sid(), sid(), sid()];
    const [t, future] = [clock.t, clock.t + day];
    // The newest one goes up first, so the order of the upload is the wrong one.
    await says(mac, found(week, t - 7 * day));
    await says(mac, found(month, t - 30 * day));
    const listed = async () => (await ok(call("GET", "/v1/sessions", { token: airToken }))).sessions.map((s: Json) => [s.sessionId, s.lastActivityAt]);
    expect(await listed()).toEqual([[week, t - 7 * day], [month, t - 30 * day]]);

    clock.t += 1000;
    await says(mac, found(soon, future)); // a clock that is ahead counts as now
    await says(mac, found(month, t - 40 * day)); // never older than it was
    expect(await listed()).toEqual([[soon, clock.t], [week, t - 7 * day], [month, t - 30 * day]]);
    await says(mac, found(month, clock.t));
    expect((await listed()).find(([id]: [string]) => id === month)).toEqual([month, clock.t]);
  });

  it("of a removed computer pass to a computer that has them, and never to a server", async () => {
    const [id, there] = [sid(), sid()];
    const server = { token: dep.machine.token };
    const { peer: machine } = await device(dep.machine.token, "machine");
    const words = async (who: Who, text: string, of = id): Promise<Response> => commit(who, [await fileChange(who, `sessions/${of}/transcript.jsonl`, text, { any: true })], { epochs: { [of]: 0 } });
    const by = async (of = id) => inApp((app) => app.sessions.get(of)!.registeredByDeviceId);
    await says(mac, found(id, clock.t - 40 * day, { stateSync: "full" }));
    await ok(words({ token: macToken }, "the owner's words\n"));
    await says(machine, found(there, clock.t));
    await remove(old);

    await says(machine, found(id, clock.t, { stateSync: "full" }));
    expect(await by()).toBe(old);
    await fails(words(server, "words of a server\n"), 409, "stale_epoch");
    await says(air, found(id, clock.t - 40 * day));
    expect(await by()).toBe(next);
    await fails(words(server, "words of a server\n"), 409, "stale_epoch");
    await ok(words({ token: airToken }, "the owner goes on\n"));

    // What a server started itself passes to any device that has it, once that server is removed.
    await inApp((app) => app.devices.save(Object.assign(app.devices.get(dep.machine.device.deviceId)!, { revokedAt: clock.t })));
    await says(air, found(there, clock.t));
    expect(await by(there)).toBe(next);
    machine.close();
  });
});

describe("a lost computer is removed (modes.md §2)", () => {
  const sid = () => `4c000000-0000-4000-8000-${String(++n).padStart(12, "0")}`;
  const session = (id: string): Promise<Json> => ok(call("GET", `/v1/sessions/${id}`, { cookie: web.cookie }));
  const acked = async (p: Peer, msg: Json): Promise<Json> => {
    const answer = await p.request(msg);
    expect(answer).toMatchObject({ type: "ack" });
    return answer.result;
  };
  const says = (p: Peer, id: string, epoch: number, state: string) => acked(p, { type: "session.state", sessionId: id, epoch, state, turnId: null, snapshot: null });
  /** The old computer holds a session, in the middle of a reply where `cut`. */
  async function holds(id: string, cut: boolean): Promise<void> {
    expect(await registers(mac, { sessionId: id, agent: "claude", spaceId: dep.space.spaceId, cwd: "", title: null, kind: "acp", stateSync: "full", stateBytes: null, updatedAt: clock.t, createdAt: clock.t, attached: null })).toMatchObject({ type: "ack" });
    const { epoch } = (await acked(mac, { type: "lease.request", sessionId: id, kind: "acp", reason: "local_new" })).lease;
    await says(mac, id, epoch, cut ? "running" : "idle");
  }
  const granted = async (id: string): Promise<Json[]> => {
    await acked(air, { type: "lease.renew", leases: [] });
    return air.messages.filter((m) => m.type === "lease.granted" && m.lease.sessionId === id);
  };
  const prompt = (id: string) => ok(call("POST", `/v1/sessions/${id}/prompt`, { cookie: web.cookie }, { idempotencyKey: key(++n), content: [{ type: "text", text: "go on" }] }), 202);
  /** Until the lease of the removed computer would have ended, with the other one there. */
  const passes = async (): Promise<void> => {
    for (let t = 0; t <= DEFAULTS.leaseTtlMs; t += 5000) {
      clock.t += 5000;
      await acked(air, { type: "lease.renew", leases: [] });
      await inApp((app) => app.sessions.evaluateAll(clock.t));
    }
  };

  it.each([["a session that is done", false], ["a cut reply", true]])("%s waits on the computer that is left, and starts there at the next message", async (_, cut) => {
    const id = sid();
    await holds(id, cut);
    await remove(old);
    expect((await mac.waitClosed()).code).toBe(4401);
    await fails(call("GET", "/v1/status", { token: macToken }), 401, "unauthorized");
    await passes();
    expect(await granted(id)).toEqual([]);
    expect(await session(id)).toMatchObject({ state: "idle", lease: null });

    await prompt(id);
    const [grant] = await granted(id);
    expect(grant.lease.holderDeviceId).toBe(next);
    expect(grant.continuation?.needed ?? false).toBe(cut); // the message comes after what was cut
  });

  it("a reply that was cut there is dropped with Stop, or taken by its terminal", async () => {
    const [stopped, typed] = [sid(), sid()];
    for (const id of [stopped, typed]) await holds(id, true);
    await remove(old);
    await passes();
    expect(await ok(call("POST", `/v1/sessions/${stopped}/cancel`, { cookie: web.cookie }, {}), 202)).toEqual({ sent: true });
    const { lease } = await acked(air, { type: "lease.request", sessionId: typed, kind: "acp", reason: "local_resume" });
    await says(air, typed, lease.epoch, "idle");
    expect(await session(typed)).toMatchObject({ lease: { holderDeviceId: next } });
    expect(await inApp((app) => [app.sessions.get(typed)!.waitsForPerson, app.sessions.needsRunner(app.sessions.get(stopped)!)])).toEqual([undefined, false]);
  });
});
