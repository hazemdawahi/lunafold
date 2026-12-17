// state.md §7.4–§7.5 under a fake clock: GC keeps referenced and fresh blobs, deletes stale unreferenced ones and
// purged ones without grace; index checkpoints land in the bucket.
import { runDurableObjectAlarm } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { contentIdOf, crc32, crc32Hex } from "../../contracts/ts/src/files-service.ts";
import { setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, key, ok, stepUp, webLogin, type Deployment, type Web } from "./helpers/client.ts";

const clock = { t: Date.now() };
const HOUR = 3_600_000;
let dep: Deployment;
let web: Web;
let k = 7000;
const enc = new TextEncoder();

async function advance(ms: number): Promise<void> {
  clock.t += ms;
  await runDurableObjectAlarm(env.CONTROL.getByName("control"));
}

async function put(path: string, text: string): Promise<string> {
  const bytes = enc.encode(text);
  const sha = await sha256Hex(bytes);
  await call("PUT", `/v1/blobs/${sha}`, { token: dep.laptop.token }, bytes);
  const chunks = [{ sha256: sha, size: bytes.byteLength }];
  await ok(
    call("POST", `/v1/ns/${dep.space.spaceId}/commit`, { token: dep.laptop.token }, {
      idempotencyKey: key(++k),
      changes: [{ op: "put", path, base: { absent: true }, kind: "file", mtimeMs: clock.t, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), exec: false, contentId: await contentIdOf(chunks) }],
    }),
  );
  return sha;
}

const exists = async (sha: string) => (await env.BUCKET!.head(`blobs/${sha}`)) !== null;

beforeAll(async () => {
  setClock(() => clock.t);
  dep = await bootstrap("none");
  web = await webLogin(dep.admin.token);
});

afterAll(() => setClock(null));

describe("garbage collection and checkpoints", () => {
  it("keeps referenced and fresh blobs, deletes stale unreferenced ones, and purged ones at once", async () => {
    const kept = await put("kept.txt", "referenced content");
    const purged = await put("purge-me.txt", "purged content");
    const orphan = enc.encode("never committed");
    const orphanSha = await sha256Hex(orphan);
    await ok(call("PUT", `/v1/blobs/${orphanSha}`, { token: dep.laptop.token }, orphan), 201);

    await advance(DEFAULTS.gcIntervalHours * HOUR + 1);
    for (let i = 0; i < 3; i++) await advance(1500);
    expect(await exists(orphanSha)).toBe(true);

    await stepUp(web);
    await ok(call("POST", `/v1/ns/${dep.space.spaceId}/purge`, { cookie: web.cookie }, { idempotencyKey: key(++k), paths: ["purge-me.txt"] }));
    await advance(DEFAULTS.gcIntervalHours * HOUR + 1);
    for (let i = 0; i < 3; i++) await advance(1500);
    expect(await exists(purged)).toBe(false);
    expect(await exists(orphanSha)).toBe(true);

    await advance((DEFAULTS.gcGraceDays + 1) * 24 * HOUR);
    for (let i = 0; i < 3; i++) await advance(1500);
    expect(await exists(orphanSha)).toBe(false);
    expect(await exists(kept)).toBe(true);
  });

  it("writes index checkpoints with a manifest", async () => {
    const listed = await env.BUCKET!.list({ prefix: `checkpoints/${dep.space.spaceId}/` });
    const manifests = listed.objects.filter((o) => o.key.endsWith("/manifest.json"));
    expect(manifests.length).toBeGreaterThan(0);
    const m = (await (await env.BUCKET!.get(manifests[manifests.length - 1]!.key))!.json()) as { namespace: string; parts: string[] };
    expect(m.namespace).toBe(dep.space.spaceId);
    const part = await (await env.BUCKET!.get(manifests[manifests.length - 1]!.key.replace("manifest.json", m.parts[0]!)))!.text();
    expect(part).toContain('"path":"kept.txt"');
  });
});
