// state.md §4.2 step 6 and §12.3 (D-400): a conflict of a device's change inside `.git` names the repository's git
// authority, so that the authority keeps the version it is about to replace and commits over exactly that one.
import { runInDurableObject } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { beforeAll, describe, expect, it } from "vitest";
import { contentIdOf, crc32, crc32Hex, sha256Hex } from "../../contracts/ts/src/files-service.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { bootstrap, call, fails, key, ok, webLogin, type Deployment, type Json, type Web, type Who } from "./helpers/client.ts";

let dep: Deployment;
let web: Web;
let laptop: Who;
let machine: Who;
let ns: string;
let n = 0;
const enc = new TextEncoder();
const OBJECT = "repo/.git/objects/ab/" + "c".repeat(38);
const STATE = ["repo/.git/HEAD", "repo/.git/index", "repo/.git/packed-refs", "repo/.git/refs/heads/main", "repo/.git/worktrees/fix/HEAD"];

async function put(who: Who, path: string, text: string, base: Json): Promise<Json> {
  const bytes = enc.encode(text);
  const sha = await sha256Hex(bytes);
  await call("PUT", `/v1/blobs/${sha}`, who, bytes, { "Content-Type": "application/octet-stream" });
  const chunks = [{ sha256: sha, size: bytes.byteLength }];
  return { op: "put", path, base, kind: "file", mtimeMs: 1_765_000_000_000, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks) };
}

const commit = (who: Who, changes: Json[], options: Json = { autoParents: true }) => call("POST", `/v1/ns/${ns}/commit`, who, { idempotencyKey: key(++n), changes, options });

/** The conflict of `who` putting every path of `paths` over a version it does not know. */
async function conflicts(who: Who, paths: string[]): Promise<Json[]> {
  const changes: Json[] = [];
  for (const p of paths) changes.push(await put(laptop, p, `new ${p}`, { version: 999_999 }));
  return (await fails(commit(who, changes), 409, "conflict")).details.conflicts;
}

/** What a grant of a session in `cwd` leaves behind: the device is the git authority of the repositories above it. */
async function leaseIn(cwd: string, deviceId: string): Promise<void> {
  await runInDurableObject(env.CONTROL.getByName("control"), (instance: Control) => {
    (instance as unknown as { app: App }).app.db.run("INSERT INTO lease_cwd (space, cwd, device, at) VALUES (?, ?, ?, ?)", ns, cwd, deviceId, Date.now());
  });
}

beforeAll(async () => {
  dep = await bootstrap("fly");
  web = await webLogin(dep.admin.token);
  laptop = { token: dep.laptop.token };
  machine = { token: dep.machine.token };
  ns = dep.space.spaceId;
  const changes: Json[] = [];
  for (const p of [...STATE, OBJECT, "repo/a.txt", "repo/wt/.git"]) changes.push(await put(laptop, p, `old ${p}`, { absent: true }));
  await ok(commit(laptop, changes));
});

describe("a conflict inside .git (state.md §12.3)", () => {
  it("names the primary laptop, for both devices, until a lease names another device", async () => {
    for (const who of [laptop, machine]) {
      const items = await conflicts(who, STATE);
      expect(items.map((c) => c.path)).toEqual(STATE);
      expect(items.map((c) => c.authorityDeviceId)).toEqual(STATE.map(() => dep.laptop.device.deviceId));
    }
  });

  it("names the device whose session in that repository started last", async () => {
    await leaseIn("repo/src", dep.machine.device.deviceId);
    for (const who of [laptop, machine]) {
      expect((await conflicts(who, ["repo/.git/refs/heads/main"]))[0]).toMatchObject({ current: { deviceName: "Test MacBook" }, authorityDeviceId: dep.machine.device.deviceId });
    }
    // A path that is gone conflicts with nothing stored, and names the authority all the same.
    expect((await conflicts(laptop, ["repo/.git/refs/heads/gone"]))[0]).toMatchObject({ current: null, authorityDeviceId: dep.machine.device.deviceId });
    // A file where the hub has a folder.
    const e = await fails(commit(laptop, [await put(laptop, "repo/.git/refs/heads", "file", { any: true })], {}), 409, "not_git_authority");
    expect(e.details.authorityDeviceId).toBe(dep.machine.device.deviceId);
    const f = await fails(commit(machine, [await put(laptop, "repo/.git/refs/heads", "file", { any: true })], {}), 409, "conflict");
    expect(f.details.conflicts[0].authorityDeviceId).toBe(dep.machine.device.deviceId);
  });

  it("names nobody for git's objects, a .git file, an ordinary file, or the web page", async () => {
    for (const c of await conflicts(machine, [OBJECT, "repo/wt/.git", "repo/a.txt"])) expect(c).not.toHaveProperty("authorityDeviceId");
    for (const c of await conflicts({ cookie: web.cookie }, ["repo/.git/refs/heads/main", "repo/a.txt"])) expect(c).not.toHaveProperty("authorityDeviceId");
  });

  it("takes the authority's version over exactly the one it kept, and conflicts again when that one moved on", async () => {
    const path = "repo/.git/refs/heads/main";
    const [first] = await conflicts(machine, [path]);
    await ok(commit(laptop, [await put(laptop, path, "one more commit", { version: first!.current.version })]));
    const e = await fails(commit(machine, [await put(machine, path, "the machine's", { version: first!.current.version })]), 409, "conflict");
    const again = e.details.conflicts[0];
    expect(again.current.version).toBeGreaterThan(first!.current.version);
    // What it replaces goes into the same commit, under another name: the stored content, which is here already.
    const index = await ok(call("GET", `/v1/ns/${ns}/index?prefix=${encodeURIComponent(path)}`, machine));
    const stored = index.entries.find((x: Json) => x.path === path);
    expect(stored.version).toBe(again.current.version);
    const kept = `${path}-from-Test-MacBook-1a2b3c4d`;
    const { size, chunks, crc32: crc, contentId, mtimeMs } = stored;
    const conflictOf = { path, deviceName: stored.deviceName, at: Date.now() };
    const res = await ok(
      commit(machine, [
        { op: "put", path: kept, base: { absent: true }, kind: "file", mtimeMs, size, chunks, crc32: crc, exec: false, contentId, conflictOf },
        await put(machine, path, "the machine's", { version: stored.version }),
      ]),
    );
    expect((res.results as Json[]).map((x) => [x.entry.path, x.entry.contentId === contentId, x.entry.conflictOf?.deviceName ?? null])).toEqual([
      [kept, true, "Test MacBook"],
      [path, false, null],
    ]);
  });

  it("names the device that asks when there is no authority, since any device may replace the file then", async () => {
    const path = "other/.git/refs/heads/main";
    await ok(commit(laptop, [await put(laptop, path, "old", { absent: true })]));
    const change = await put(machine, path, "new", { version: 999_999 });
    await ok(call("DELETE", `/v1/devices/${dep.laptop.device.deviceId}`, { token: dep.admin.token }), 204);
    const e = await fails(commit(machine, [change]), 409, "conflict");
    expect(e.details.conflicts[0].authorityDeviceId).toBe(dep.machine.device.deviceId);
  });
});
