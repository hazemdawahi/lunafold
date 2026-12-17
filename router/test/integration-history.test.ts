// Integration phase 2 (docs/integration/router.md, worklist-router R8, B1 MUST M8): versions of a path beyond the newest
// historyMaxVersionsPerPath are not restorable, not readable with atSeq, and GC collects blobs only they reference.
// Uses the real limit (no lowered copy): N + 2 versions of one path. Fake clock.
import { runDurableObjectAlarm } from "cloudflare:test";
import { env } from "cloudflare:workers";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { contentIdOf, crc32, crc32Hex } from "../../contracts/ts/src/files-service.ts";
import { HOUR_MS, setClock } from "../src/lib/clock.ts";
import { sha256Hex } from "../src/lib/crypto.ts";
import { bootstrap, call, fails, key, ok, type Deployment, type Json } from "./helpers/client.ts";

const clock = { t: Date.now() };
const N = DEFAULTS.historyMaxVersionsPerPath;
const PATH = "notes/hot.txt";
const enc = new TextEncoder();
let dep: Deployment;
let k = 90_000;

async function advance(ms: number): Promise<void> {
  clock.t += ms;
  await runDurableObjectAlarm(env.CONTROL.getByName("control"));
}

async function blob(text: string): Promise<Json> {
  const bytes = enc.encode(text);
  const sha = await sha256Hex(bytes);
  expect([200, 201]).toContain((await call("PUT", `/v1/blobs/${sha}`, { token: dep.laptop.token }, bytes)).status);
  const chunks = [{ sha256: sha, size: bytes.byteLength }];
  return { sha, size: bytes.byteLength, chunks, crc32: crc32Hex(crc32(bytes)), contentId: await contentIdOf(chunks) };
}

/** One new version of PATH; returns its commit seq. */
async function put(b: Json, mtimeMs: number): Promise<number> {
  const change = { op: "put", path: PATH, base: { any: true }, kind: "file", mtimeMs, size: b.size, chunks: b.chunks, crc32: b.crc32, exec: false, contentId: b.contentId };
  const r = await ok(call("POST", `/v1/ns/${dep.space.spaceId}/commit`, { token: dep.laptop.token }, { idempotencyKey: key(++k), changes: [change], options: { autoParents: true } }));
  return r.seq as number;
}

const exists = async (sha: string) => (await env.BUCKET!.head(`blobs/${sha}`)) !== null;
const ns = () => `/v1/ns/${dep.space.spaceId}`;
const q = (seq: number) => `path=${encodeURIComponent(PATH)}&atSeq=${seq}`;

beforeAll(async () => {
  setClock(() => clock.t);
  dep = await bootstrap("none");
});

afterAll(() => setClock(null));

describe("historyMaxVersionsPerPath bounds storage (R8, state.md §7.2)", () => {
  it("hides versions beyond the newest N from restore and atSeq reads, and GC collects their blobs", async () => {
    const first = await blob("version one");
    const second = await blob("version two");
    const rest = await blob("every later version");
    const seqs = [await put(first, 1), await put(second, 2)];
    for (let i = 0; i < N; i++) seqs.push(await put(rest, 3 + i));
    expect(seqs).toHaveLength(N + 2);

    const restore = (seq: number) => call("POST", `${ns()}/restore`, { token: dep.laptop.token }, { idempotencyKey: key(++k), path: PATH, seq });
    for (const seq of seqs.slice(0, 2)) {
      expect((await fails(restore(seq), 404, "not_found")).details).toEqual({ path: PATH });
      await fails(call("GET", `${ns()}/entry?${q(seq)}`, { token: dep.laptop.token }), 404, "not_found");
      await fails(call("GET", `${ns()}/file?${q(seq)}`, { token: dep.laptop.token }), 404, "not_found");
    }
    // The oldest of the newest N stays readable and restorable.
    expect(await ok(call("GET", `${ns()}/entry?${q(seqs[2]!)}`, { token: dep.laptop.token }))).toMatchObject({ path: PATH, version: seqs[2], mtimeMs: 3 });
    await ok(restore(seqs[2]!));

    await advance(DEFAULTS.gcIntervalHours * HOUR_MS + 1);
    await advance((DEFAULTS.gcGraceDays + 1) * 24 * HOUR_MS);
    for (let i = 0; i < 3; i++) await advance(1500);
    expect([await exists(first.sha), await exists(second.sha), await exists(rest.sha)]).toEqual([false, false, true]);
  });
});
