// The never-synced list at the router (state.md §10.3): a copy of a listed name counts as that name, whoever sends it
// (D-561), and a file that synced before its name was on the list keeps its version (D-562).
import { runInDurableObject } from "cloudflare:test";
import { env, exports } from "cloudflare:workers";
import { beforeAll, describe, expect, it } from "vitest";
import { contentIdOf, crc32, crc32Hex, sha256Hex } from "../../contracts/ts/src/files-service.ts";
import type { App } from "../src/control/app.ts";
import type { Control } from "../src/control/control.ts";
import { bootstrap, call, fails, key, ok, webLogin, type Json, type Who } from "./helpers/client.ts";

let laptop: Who;
let server: Who;
let web: Who;
let ns: string;
let dav: string;
let fileApp: string;
let n = 98_000;

async function put(path: string, text: string): Promise<Json> {
  const bytes = new TextEncoder().encode(text);
  const sha = await sha256Hex(bytes);
  expect([200, 201]).toContain((await call("PUT", `/v1/blobs/${sha}`, laptop, bytes)).status);
  const chunks = [{ sha256: sha, size: bytes.byteLength }];
  return { op: "put", path, base: { any: true }, kind: "file", mtimeMs: 1_765_000_000_000, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks) };
}

const commit = (who: Who, ...changes: Json[]) => call("POST", `/v1/ns/${ns}/commit`, who, { idempotencyKey: key(++n), changes, options: { autoParents: true } });
/** A file app's save: its status and what it says. */
async function save(path: string): Promise<string> {
  const res = await exports.default.fetch(new Request(`${dav}/${encodeURI(path)}`, { method: "PUT", headers: { Authorization: `Basic ${btoa(`lunafold:${fileApp}`)}` }, body: "KEY=1" }));
  return `${res.status} ${await res.text()}`;
}
const entry = async (path: string): Promise<Json> => (await ok(call("GET", `/v1/ns/${ns}/index`, laptop))).entries.find((e: Json) => e.path === path);

beforeAll(async () => {
  const dep = await bootstrap("fly");
  laptop = { token: dep.laptop.token };
  server = { token: dep.machine.token };
  web = { cookie: (await webLogin(dep.admin.token)).cookie };
  fileApp = (await ok(call("POST", "/v1/app-passwords", { token: dep.admin.token }, { name: "Finder", spaces: null }), 201)).password;
  ns = dep.space.spaceId;
  dav = `https://router.test/dav/${dep.space.davName}`;
  await ok(commit(laptop, await put("a/notes.txt", "notes")));
});

it("a branch can have a listed name, and no other file of a .git can (D-1209)", async () => {
  const ref = "0123456789012345678901234567890123456789\n";
  await ok(commit(laptop, await put("a/.git/refs/heads/kubeconfig-new", ref), await put("a/.git/logs/refs/heads/KUBECONFIG-new", ref)));
  await fails(commit(laptop, await put("a/.git/kubeconfig-new", "KEY=1")), 422, "never_synced_path");
});

describe("a copy of a listed name", () => {
  it.each([".env (conflict from MacBook 2026-12-21 101010)", "server.key.bak", ".config/doctl/config (1).yaml", "CREDENTIALS-2.json"])("%s is taken only from a computer that allows it", async (name) => {
    const path = `a/${name}`;
    const plain = await put(path, "KEY=1");
    const allowed = { ...plain, neverSyncOverride: true };
    for (const [who, change] of [
      [laptop, plain],
      [server, plain],
      [server, allowed],
      [web, plain],
      [web, { op: "copy", from: "a/notes.txt", to: path }],
    ] as const) {
      expect((await fails(commit(who, change), 422, "never_synced_path")).details.path).toBe(path);
    }
    expect(await save(path)).toMatch(/^403 .*never syncs/s);
    await ok(commit(laptop, allowed));
    expect((await entry(path)).neverSyncOverride).toBe(true);
  });

  it("is taken from everybody when the name itself syncs", async () => {
    for (const who of [laptop, server, web]) await ok(commit(who, await put("a/.env copy.example", "KEY=")));
    expect(await save("a/.env (1).example")).toMatch(/^201/);
  });
});

describe("a file that synced before its name was on the list", () => {
  it("keeps its version until the owner deletes it, and the files beside it go on", async () => {
    const path = "b/.config/doctl/config.yaml";
    await ok(commit(laptop, await put("b/.config/doctl/other.yaml", "the login")));
    // No commit writes such a name, so the entry gets it in the router's own storage.
    const { path: old, ...rest } = await entry("b/.config/doctl/other.yaml");
    const before = { ...rest, path };
    await runInDurableObject(env.CONTROL.getByName("control"), (control: Control) => (control as unknown as { app: App }).app.files.tree.write(ns, new Map([[old, null], [path, before]]))());
    for (const who of [laptop, server, web]) {
      await fails(commit(who, await put(path, "a new login"), await put("b/main.go", "package main")), 422, "never_synced_path");
      await ok(commit(who, await put("b/main.go", "package main")));
    }
    expect(await entry(path)).toEqual(before);
    await ok(commit(web, { op: "delete", path, base: { any: true } }));
    expect(await entry(path)).toBeUndefined();
  });
});
