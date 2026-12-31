// Chaos: the links of the owner's computers, while Lunafold runs no sessions of its own (docs/chaos/REPORT.md §3). A computer's
// connection breaks, loses packets or is slow, its power fails, the hub goes away and what lets a client in ends, each while
// files are on their way. The laptop reaches the hub through a TCP fault proxy; a second computer stands beside it. After each
// case all folders and the hub hold the same bytes, no half file was ever at its place, and the hub's history has nothing that
// nobody wrote.
//
//   LUNAFOLD_CHAOS_SEED      the moments at which the hub is killed (random by default, and printed)
import { randomBytes } from "node:crypto";
import { cpSync, existsSync, mkdirSync, readdirSync, readFileSync, renameSync, rmSync, statSync, writeFileSync } from "node:fs";
import { dirname, join, relative } from "node:path";
import { beforeAll, describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import type { Binaries } from "../src/binaries.ts";
import { runOnce } from "../src/instances.ts";
import { runs } from "../src/job.ts";
import { harnessEnv } from "../src/paths.ts";
import { ManagedProcess } from "../src/proc.ts";
import { localTree, sha256, step } from "../src/scenario.ts";
import { serverHolds } from "../src/server-holds.ts";
import { MACHINE_NAME, type Stack } from "../src/stack.ts";
import { SERVER_BIN_ENV, SERVER_DATA_ENV } from "../src/stubs.ts";
import { scenarioGate } from "../src/use-stack.ts";
import { joinPlain } from "../src/values-world.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { DavClient } from "../src/webdav.ts";
import { bytesOf, chunksOfFile, conflictList, converged, hashesEverywhere, laptopSpace, missingBlobs, onlyWhatWasWritten, runOnServer, sides, tempFiles, world, writeAt, type World } from "./lib/files-world.ts";
import { OFFLINE_AFTER_MS, useNetworkRig } from "./lib/network-stack.ts";
import { killLaptop } from "./lib/power-faults.ts";
import { entriesUnder, localUnder, routerUnder } from "./lib/power-world.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 60_000;
/** Longer than a client waits before it takes a silent connection for a dead one. */
const LONG_AWAY_MS = OFFLINE_AFTER_MS + 5_000;
const FILES = 300;
const SEED = Number(process.env.LUNAFOLD_CHAOS_SEED ?? randomBytes(4).readUInt32LE());

/** Numbers from 0 to 1, the same ones for the same seed (mulberry32). */
let state = SEED;
function random(): number {
  state = (state + 0x6d2b79f5) | 0;
  let t = Math.imul(state ^ (state >>> 15), 1 | state);
  t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
  return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
}

if (gate.binaries === null) {
  it.skip(`chaos links waits for: ${gate.missing.join("; ")}`, () => {});
}

/** A file of `size` random bytes (written whole, then renamed in, as an app saves). Returns their sha256. */
function saveBig(root: string, rel: string, size: number): string {
  const data = randomBytes(size);
  const path = join(root, rel);
  mkdirSync(dirname(path), { recursive: true });
  // `name~` is never synced (state.md §10.2), so the folder only ever sees the whole file.
  writeFileSync(`${path}~`, data);
  renameSync(`${path}~`, path);
  return sha256(data);
}

/** Waits until every side holds the same files under `dir`, and returns their hashes. */
async function sameUnder(w: World, dir: string): Promise<Map<string, string>> {
  await converged(w, dir, () => true, 120_000, dir);
  const { laptop, other, router } = await hashesEverywhere(w, dir);
  expect(laptop, "the laptop's bytes").toEqual(router);
  expect(other, "the second computer's bytes").toEqual(router);
  return router;
}

/** `FILES` files of 8 KiB under `dir`, by path. */
const many = (dir: string): Map<string, Buffer> => new Map(Array.from({ length: FILES }, (_, i) => [`${dir}/f${String(i).padStart(3, "0")}.bin`, bytesOf(`${dir} ${i}`, 8 * 1024)]));

/** The end of each case: the same bytes everywhere, no half file, no second copy, and a history of what was written. */
async function clean(w: World, dir: string, wrote: Map<string, (string | Buffer)[]>): Promise<void> {
  const files = await sameUnder(w, dir);
  expect([...files].sort()).toEqual([...wrote].map(([p, texts]) => [p, sha256(texts.at(-1) as string | Buffer)]).sort());
  await waitFor("no half file is left", (seen) => ((seen.value = [w.laptopRoot, w.other.root].flatMap(tempFiles)) as unknown[]).length === 0 || undefined, { timeoutMs: 30_000 });
  expect((await conflictList(w)).filter((c) => c.path.startsWith(`${dir}/`))).toEqual([]);
  await onlyWhatWasWritten(w, wrote);
}

describe.skipIf(gate.binaries === null)("chaos links: a computer's own connection", () => {
  const rig = useNetworkRig(env, gate.binaries as Binaries);
  let w: World;
  beforeAll(async () => {
    console.info(`[e2e] LUNAFOLD_CHAOS_SEED=${SEED}`);
    w = await sides(rig().stack);
    writeAt(w.laptopRoot, "notes/first.md", "first\n");
    await converged(w, "the first file is on every side", (t) => t.has("notes/first.md"));
  });

  /** How many of these chunks the hub's store has: the proof that a file's own upload is under way. */
  const storedOf = async (hashes: string[]): Promise<number> => hashes.length - (await missingBlobs(w, hashes)).length;

  it("N7: the laptop's link breaks mid-upload and mid-download; no partial file ever shows and the transfers finish", async () => {
    const { s, laptop } = w;
    const { laptopProxy } = rig();
    const upBytes = () => laptopProxy.links().reduce((n, l) => n + l.bytes.up, 0);
    const downBytes = () => laptopProxy.links().reduce((n, l) => n + l.bytes.down, 0);

    await step("upload: a 24 MB file is cut mid-upload by an RST", "A1 upload retry; router commit (files-api.md §5, §6)", async () => {
      const big = randomBytes(24 * 1024 * 1024);
      const hash = sha256(big);
      const path = "notes/n7-up.bin";
      laptopProxy.slow(4_000_000, "up");
      const before = upBytes();
      const seen = new RouterWatch(s, path);
      writeFileSync(join(laptop.spacePath, path), big);
      // In flight: the file's bytes are going up through the proxy.
      await waitFor(
        "the upload is in flight",
        (last) => {
          last.value = { up: upBytes() - before };
          return upBytes() - before > 4 * 1024 * 1024 ? true : undefined;
        },
        { timeoutMs: 30_000, intervalMs: 20 },
      );
      expect(seen.entries, "the router has nothing of the file yet").toEqual([]);
      const moving = (await laptop.control.status()).spaces[0];
      expect(moving?.state, "the state while the bytes go up").toBe("syncing");
      expect(moving?.pendingUploads, "files that go up").toBeGreaterThanOrEqual(1);
      const sent = upBytes() - before;
      expect(sent, "cut before the whole file went up").toBeLessThan(big.length);
      expect(laptopProxy.reset().length).toBeGreaterThan(0);
      laptopProxy.setFlow("both", { mode: "pass" });
      const final = await waitFor("the router has the whole file", async () => {
        const e = (await s.phone.tree(s.spaceNs)).get(path);
        return e !== undefined && e.size === big.length ? e : undefined;
      }, { timeoutMs: 120_000, intervalMs: 250 });
      seen.stop();
      expect(sha256(await s.phone.download(s.spaceNs, path)), "the router's copy").toBe(hash);
      expect(seen.entries.filter((e) => e.size !== big.length || e.contentId !== final.contentId), "partial versions the router showed").toEqual([]);
    });

    await step("download: a 12 MB file from the phone is cut mid-download by an RST", "A1 download retry (state.md §6), temp file + rename", async () => {
      const big = randomBytes(12 * 1024 * 1024);
      const hash = sha256(big);
      const path = "notes/n7-down.bin";
      laptopProxy.slow(1_500_000, "down");
      const before = downBytes();
      const put = await s.dav.put(path, big, { ifNoneMatch: "*" });
      expect(put.status).toBe(201);
      const partial: string[] = [];
      const local = join(laptop.spacePath, path);
      const watch = setInterval(() => {
        if (!existsSync(local)) return;
        const h = sha256(readFileSync(local));
        if (h !== hash) partial.push(`${statSync(local).size} bytes`);
      }, 100);
      try {
        await waitFor(
          "the download is in flight",
          async (last) => {
            const st = await laptop.control.status();
            last.value = { pending: st.spaces[0]?.pendingDownloads, down: downBytes() - before };
            return downBytes() - before > 3 * 1024 * 1024 ? true : undefined;
          },
          { timeoutMs: 30_000, intervalMs: 50 },
        );
        expect(existsSync(local), "the laptop does not have the file yet").toBe(false);
        const moving = (await laptop.control.status()).spaces[0];
        expect(moving?.state, "the state while the bytes come down").toBe("syncing");
        expect(moving?.pendingDownloads, "files that come down").toBeGreaterThanOrEqual(1);
        expect(laptopProxy.reset().length).toBeGreaterThan(0);
        laptopProxy.setFlow("both", { mode: "pass" });
        await waitFor("the laptop has the whole file", () => (existsSync(local) && sha256(readFileSync(local)) === hash ? true : undefined), { timeoutMs: 120_000, intervalMs: 250 });
      } finally {
        clearInterval(watch);
      }
      expect(partial, "partial files the laptop showed").toEqual([]);
    });
    await step("every side agrees", "A1", () => converged(w, "N7", (t) => t.has("notes/n7-up.bin") && t.has("notes/n7-down.bin"), SYNC_MS));
  });

  // Reliability audit, gap 34 (D-322, files-api.md §1): the blob uploads of a commit have no time limit together.
  // Before, the missing check and every put of a batch shared 2 minutes. The proxy slows each link by itself, and the
  // daemon sends up to uploadConcurrency (4) pieces of 4 MiB at a time, each on a link of its own: at 300 kB per
  // second the 50 pieces of this file go up in 13 waves of about 14 s. At 2 minutes the waves in flight were cut, the
  // router stores nothing of a cut request, the space read `error`, and the file landed in pieces across rounds; a
  // link slow enough for one piece to need 2 minutes started the same pieces again, for ever (the unit tests in
  // app/internal/sync/blobput_sync_test.go show that one). N12 is slower.
  it("N11: an upload that needs more than 2 minutes (200 MiB at 300 kB per second per link) lands in one pass, and the status never reads error", async () => {
    const { s, laptop } = w;
    const { laptopProxy } = rig();
    const upBytes = () => laptopProxy.links().reduce((n, l) => n + l.bytes.up, 0);
    const big = randomBytes(200 * 1024 * 1024);
    const path = "notes/n11-slow.bin";
    const states: string[] = [];
    try {
      // The case also runs alone: the first rounds of a new laptop fail until the router's welcome.
      await waitFor("the laptop's space reads idle", async () => ((await laptop.control.status()).spaces[0]?.state === "idle" ? true : undefined), { timeoutMs: 60_000, intervalMs: 500 });
      await step("a 200 MiB file goes up at 300 kB per second per link and lands within 6 minutes", "A1 upload (state.md §2.2, files-api.md §1); D-322", async () => {
        laptopProxy.slow(300_000, "up");
        const before = upBytes();
        writeFileSync(join(laptop.spacePath, path), big);
        const entry = await waitFor("the router has the whole file", async (seen) => {
          const st = await laptop.control.status();
          const state = st.spaces[0]?.state ?? "none";
          states.push(state);
          seen.value = { state, sentMiB: Math.round((upBytes() - before) / 104857.6) / 10 };
          if (state === "error") throw new Error(`the space reads error after ${states.length} s of a working upload, ${upBytes() - before} bytes sent`);
          const e = (await s.phone.tree(s.spaceNs)).get(path);
          return e !== undefined && e.size === big.length ? e : undefined;
        }, { timeoutMs: 360_000, intervalMs: 1_000 });
        expect(entry.size).toBe(big.length);
        expect(states.filter((x) => x === "error"), "status samples that read error").toEqual([]);
        // The audit's bound. A piece can be sent twice: the last bytes of a put wait in the socket buffers while the
        // client waits for the answer, and the client's no-progress limit (D-99) can give the put up just before it.
        console.log(`[e2e] N11: ${((upBytes() - before) / big.length).toFixed(2)} times the file sent up`);
        expect(upBytes() - before, "bytes sent up").toBeLessThan(1.3 * big.length);
      });
      expect(sha256(await s.phone.download(s.spaceNs, path, 180_000)), "the router's copy").toBe(sha256(big));
    } finally {
      laptopProxy.setFlow("both", { mode: "pass" });
      // The next cases read every file of each folder at each look: this one goes.
      rmSync(join(laptop.spacePath, path), { force: true });
      await waitFor("the file is gone from the router", async () => ((await s.phone.tree(s.spaceNs)).has(path) ? undefined : true), { timeoutMs: SYNC_MS, intervalMs: 500 });
    }
  }, 660_000); // the 6 minute wait above, the idle wait before it, the download and the delete: past the suite's 5 minutes

  // At 60 kB per second a link holds more than offlineAfterMs of data in its buffers. The client's no-progress limit (D-99)
  // gave the put up while its last bytes drained, and sent all of it again. The answer to a big body gets more time
  // (D-1514). And at 32 kB per second a piece of 4 MiB needs 131 s to come down, which is longer than the 2 minutes of one
  // operation: that request was cut each time, and the file never came (D-1512).
  it("N12: a very slow link: 8 MiB go up once at 60 kB per second, and 5 MiB come down once at 32 kB per second", async () => {
    const { s, laptop } = w;
    const { laptopProxy } = rig();
    const passed = (d: "up" | "down") => laptopProxy.links().reduce((n, l) => n + l.bytes[d], 0);
    const up = randomBytes(8 * 1024 * 1024);
    const down = randomBytes(5 * 1024 * 1024);
    const [upPath, downPath] = ["notes/n12-up.bin", "notes/n12-down.bin"];
    try {
      await waitFor("the laptop's space reads idle", async () => ((await laptop.control.status()).spaces[0]?.state === "idle" ? true : undefined), { timeoutMs: 60_000, intervalMs: 500 });
      await step("8 MiB go up at 60 kB per second per link", "A1 upload (files-api.md §1); D-1514", async () => {
        laptopProxy.slow(60_000, "up");
        const before = passed("up");
        writeFileSync(join(laptop.spacePath, upPath), up);
        await waitFor("the router has the whole file", async () => ((await s.phone.tree(s.spaceNs)).get(upPath)?.size === up.length ? true : undefined), { timeoutMs: 240_000, intervalMs: 1_000 });
        const times = (passed("up") - before) / up.length;
        console.log(`[e2e] N12: ${times.toFixed(2)} times the file sent up`);
        expect(times, "bytes sent up, in files").toBeLessThan(1.3);
      });
      expect(sha256(await s.phone.download(s.spaceNs, upPath, 60_000)), "the router's copy").toBe(sha256(up));
      await step("5 MiB come down at 32 kB per second per link", "A1 download (files-api.md §1); D-1512", async () => {
        laptopProxy.setFlow("both", { mode: "pass" });
        laptopProxy.slow(32_000, "down");
        const before = passed("down");
        expect((await s.dav.put(downPath, down, { ifNoneMatch: "*" })).status).toBe(201);
        const local = join(laptop.spacePath, downPath);
        await waitFor("the laptop has the whole file", () => (existsSync(local) && sha256(readFileSync(local)) === sha256(down) ? true : undefined), { timeoutMs: 300_000, intervalMs: 1_000 });
        const times = (passed("down") - before) / down.length;
        console.log(`[e2e] N12: ${times.toFixed(2)} times the file came down`);
        expect(times, "bytes that came down, in files").toBeLessThan(1.3);
      });
    } finally {
      laptopProxy.setFlow("both", { mode: "pass" });
      for (const p of [upPath, downPath]) rmSync(join(laptop.spacePath, p), { force: true });
      await waitFor("the files are gone from the router", async () => {
        const tree = await s.phone.tree(s.spaceNs);
        return tree.has(upPath) || tree.has(downPath) ? undefined : true;
      }, { timeoutMs: SYNC_MS, intervalMs: 500 });
    }
  }, 720_000); // the waits above together

  it("P6 mid-sync upload: power loss while many files and a big one upload; nothing partial, all converge", async () => {
    const dir = "chaos/p6";
    const expected = new Map<string, string>();
    const BIG = 64 * 1024 * 1024;
    expected.set(`${dir}/big.bin`, saveBig(w.laptop.spacePath, `${dir}/big.bin`, BIG));
    const bigChunks = chunksOfFile(join(w.laptop.spacePath, `${dir}/big.bin`)).map((c) => c.sha256);
    for (let i = 0; i < 120; i++) {
      const rel = `${dir}/small/s${String(i).padStart(3, "0")}.txt`;
      const body = randomBytes(2048);
      mkdirSync(dirname(join(w.laptop.spacePath, rel)), { recursive: true });
      writeFileSync(join(w.laptop.spacePath, rel), body);
      expected.set(rel, sha256(body));
    }
    await step("P6: power loss while the upload is in flight", "A1 upload (state.md §4)", async () => {
      await waitFor("some of the big file's chunks reach the bucket", async (seen) => {
        const stored = await storedOf(bigChunks);
        const st = await w.laptop.control.status();
        seen.value = { stored, of: bigChunks.length, pending: st.spaces.map((s) => s.pendingUploads) };
        return stored > 0 ? true : undefined;
      }, { timeoutMs: 30_000, intervalMs: 50 });
      await killLaptop(w.laptop);
      const stored = await storedOf(bigChunks);
      console.info(`[chaos] P6: ${String(stored)} of ${String(bigChunks.length)} chunks of the big file stored at the kill`);
      expect(stored, "the kill landed before every chunk of the big file was stored").toBeLessThan(bigChunks.length);
      const entries = await entriesUnder(w.phone, w.ns, dir);
      expect(entries.has(`${dir}/big.bin`), "the kill landed before the big file was committed").toBe(false);
      expect(entries.size, "the kill landed mid-upload").toBeLessThan(expected.size);
    });
    await step("P6: while the laptop is dead nothing partial is visible", "state.md §2 (commit after the blobs)", async () => {
      for (let i = 0; i < 3; i++) {
        const r = await routerUnder(w.phone, w.ns, dir);
        for (const [p, h] of r) expect(h, `${p} in the router`).toBe(expected.get(p));
        for (const [p, h] of localUnder(w.other.root, dir)) expect(h, `${p} on the second computer`).toBe(expected.get(p));
        await sleep(500);
      }
    });
    await w.laptop.start();
    const files = await sameUnder(w, dir);
    expect([...files.keys()].sort()).toEqual([...expected.keys()].sort());
    for (const [p, h] of files) expect(h, p).toBe(expected.get(p));
    expect(tempFiles(w.laptop.spacePath)).toEqual([]);
    const cs = await w.phone.web<{ items: unknown[] }>("GET", `/v1/ns/${w.ns}/conflicts`);
    expect(cs.body.items.filter((i) => JSON.stringify(i).includes(dir))).toEqual([]);
  });

  it("P7 mid-sync download: power loss while the laptop applies the phone's uploads; nothing partial, all converge", async () => {
    const dir = "chaos/p7";
    const expected = new Map<string, string>();
    for (const c of ["chaos", dir, `${dir}/small`]) {
      const st = await w.s.dav.mkcol(`/${c}`);
      expect([201, 405]).toContain(st);
    }
    for (let i = 0; i < 30; i++) {
      const body = randomBytes(1024);
      const r = await w.s.dav.put(`/${dir}/small/d${String(i).padStart(3, "0")}.txt`, body);
      expect([201, 204]).toContain(r.status);
      expected.set(`${dir}/small/d${String(i).padStart(3, "0")}.txt`, sha256(body));
    }
    // The big one comes last: the laptop would have it before the small ones are up.
    const big = randomBytes(48 * 1024 * 1024);
    const put = await w.s.dav.put(`/${dir}/big.bin`, big);
    expect([201, 204]).toContain(put.status);
    expected.set(`${dir}/big.bin`, sha256(big));
    await step("P7: power loss while the laptop downloads", "A1 download and apply (state.md §6)", async () => {
      await waitFor("the laptop is applying the download (a sync temp file exists, the big file is not complete)", (seen) => {
        const tmp = tempFiles(w.laptop.spacePath);
        const have = localUnder(w.laptop.spacePath, dir);
        seen.value = { tmp: tmp.length, have: have.size };
        return tmp.length > 0 && have.get(`${dir}/big.bin`) !== expected.get(`${dir}/big.bin`) ? true : undefined;
      }, { timeoutMs: 30_000, intervalMs: 20 });
      await killLaptop(w.laptop);
      const have = localUnder(w.laptop.spacePath, dir);
      expect(have.get(`${dir}/big.bin`), "the kill landed before the big file was in place").toBeUndefined();
    });
    for (const [p, h] of localUnder(w.laptop.spacePath, dir)) expect(h, `${p} on the dead laptop`).toBe(expected.get(p));
    await w.laptop.start();
    await step("P7: the restarted laptop converges, never showing a partial file", "A1 restart (state.md §6)", async () => {
      await waitFor("the laptop has every acknowledged write", async (seen) => {
        const have = localUnder(w.laptop.spacePath, dir);
        for (const [p, h] of have) if (h !== expected.get(p)) throw new Error(`partial or wrong file on the laptop: ${p}`);
        seen.value = { have: have.size, daemon: (await w.laptop.control.status()).spaces };
        return have.size === expected.size ? true : undefined;
      }, { timeoutMs: SYNC_MS, intervalMs: 50 });
    });
    const files = await sameUnder(w, dir);
    for (const [p, h] of files) expect(h, p).toBe(expected.get(p));
    await waitFor("no sync temp file left in the laptop's space", () => (tempFiles(w.laptop.spacePath).length === 0 ? true : undefined), { timeoutMs: 30_000 });
  });

  it("the hub is killed while a computer sends 300 files, first for longer than anybody waits, then again and again: each lands once", async () => {
    const { laptopProxy } = rig();
    const { router } = w.s;
    const dir = "chaos/hub";
    const files = many(dir);
    const wrote = new Map<string, (string | Buffer)[]>([...files].map(([p, b]) => [p, [b]]));
    const chunks = (): string[] => [...files.values()].map((b) => sha256(b));
    laptopProxy.slow(200_000, "up");
    for (const [p, b] of files) writeAt(w.laptopRoot, p, b);
    await step("some of them are up and none is committed: the hub is killed", "files-api.md §5, §6", async () => {
      await waitFor("some of the bytes are stored", async (seen) => ((seen.value = await storedOf(chunks())) as number) > 0 || undefined, { timeoutMs: SYNC_MS, intervalMs: 20 });
      await router.kill();
    });
    await step(`the hub is away for ${LONG_AWAY_MS} ms, and the owner goes on`, "state.md §4", async () => {
      await sleep(DEFAULTS.fileSyncDebounceMs);
      for (const [p, b] of [...files].slice(0, 20)) {
        const next = Buffer.concat([b, Buffer.from("changed while the hub was away")]);
        writeAt(w.laptopRoot, p, next);
        wrote.get(p)?.push(next);
      }
      const until = Date.now() + LONG_AWAY_MS;
      while (Date.now() < until) {
        const sp = await laptopSpace(w);
        expect(sp.state, `the status while ${FILES} files wait: ${JSON.stringify(sp)}`).not.toBe("idle");
        await sleep(1_000);
      }
      await router.start();
    });
    for (let n = 0; n < 4; n++) {
      await w.laptop.waitConnected();
      await sleep(random() * 2_500);
      await router.kill();
      await sleep(500 + random() * 4_000);
      await router.start();
    }
    laptopProxy.heal();
    await w.laptop.waitConnected();
    await clean(w, dir, wrote);
  });

  it("the link loses one packet in five for two minutes: files still go both ways, each once", async () => {
    const { laptopProxy } = rig();
    const dir = "chaos/loss";
    const wrote = new Map<string, (string | Buffer)[]>();
    const save = (root: string, name: string, text: string | Buffer): void => {
      writeAt(root, `${dir}/${name}`, text);
      wrote.set(`${dir}/${name}`, [...(wrote.get(`${dir}/${name}`) ?? []), text]);
    };
    laptopProxy.lossy(0.2);
    save(w.laptopRoot, "big-up.bin", bytesOf("loss up", 512 * 1024));
    save(w.other.root, "big-down.bin", bytesOf("loss down", 512 * 1024));
    const until = Date.now() + 120_000;
    for (let i = 1; Date.now() < until; i++) {
      save(w.laptopRoot, `up-${i}.md`, `from the laptop ${i}\n`);
      save(w.other.root, `down-${i}.md`, `from the second computer ${i}\n`);
      save(w.laptopRoot, "edited.md", `text ${i}\n`);
      await sleep(5_000);
    }
    const lost = laptopProxy.links().reduce((n, l) => n + l.packets.up.lost + l.packets.down.lost, 0);
    expect(lost, "lost packets").toBeGreaterThan(50);
    await waitFor("a file went each way over this line", async (seen) => {
      const [down, up] = [localTree(w.laptopRoot).has(`${dir}/down-1.md`), (await entriesUnder(w.phone, w.ns, dir)).has(`${dir}/up-1.md`)];
      seen.value = { down, up };
      return down && up ? true : undefined;
    }, { timeoutMs: 180_000, intervalMs: 1_000 });
    laptopProxy.heal();
    await clean(w, dir, wrote);
  }, 600_000);

  // A line that a cut left dead ends with its first message, and that can be the one in front of a start. The hub calls the
  // server online then, and still finds no line to it.
  it("the server's line ends right before a command is started there: the command begins once the line is back (D-1197)", async () => {
    const { runnerProxy } = rig();
    const dir = "gap";
    writeAt(w.laptopRoot, `${dir}/README.md`, "a project of the server\n");
    await serverHolds(w.s, `${dir}/README.md`);
    const refused = (): number => readFileSync(join(w.s.logsDir, "router.log"), "utf8").split("\n").filter((l) => /PUT \S+\/jobs\/\S+ 409/.test(l)).length;
    const before = refused();
    runnerProxy.setAccept("hang");
    runnerProxy.reset();
    // The line is back only after the hub has refused the start once: else nothing was tried here.
    const back = waitFor("the hub refuses the start, since the server has no line", () => (refused() > before ? true : undefined), { timeoutMs: SYNC_MS });
    await Promise.all([runs(w.laptop, dir, "echo began >> began.txt"), back.finally(() => runnerProxy.heal())]);
    expect(readFileSync(join(w.machineRoot, dir, "began.txt"), "utf8"), "it ran once").toBe("began\n");
  });

  it("S1e: a copy of the server starts while the first one works: the first keeps its job, the copy joins as a server of its own, and both keep their files", async () => {
    const { s, laptop, runner, machineId, machineRoot } = w;
    // The first server has a project's .env after the owner's yes, and a value of its own in it (values.md §5, §6.2).
    const project = join(laptop.spacePath, "s1e-env");
    for (const [name, text] of [["README.md", "s1e-env\n"], [".env", "API_KEY=chaos-canary\n"]] as const) writeAt(project, name, text);
    await serverHolds(s, "s1e-env/README.md");
    const lunafold = laptop.o.binaries.lunafold;
    for (const args of [["trust", "--ssh", "owner@box"], ["send"]]) {
      const r = await runOnce(lunafold, ["values", ...args], { ...laptop.env(), [SERVER_BIN_ENV]: lunafold, [SERVER_DATA_ENV]: runner.data }, "", project, 60_000);
      expect(r.code, `lunafold values ${args.join(" ")}: ${r.stdout}${r.stderr}`).toBe(0);
    }
    await s.phone.allowValues({ spaceId: s.space.spaceId, root: "s1e-env" }, machineId);
    const envFile = join(machineRoot, "s1e-env", ".env");
    await waitFor("the values on the first server", () => (existsSync(envFile) ? true : undefined), { timeoutMs: 60_000 });
    writeFileSync(envFile, "API_KEY=chaos-canary\nOWN=1\n");
    // Each start of the job leaves a line outside of every folder that syncs.
    const starts = join(s.runDir, "s1e-starts.log");
    await runOnServer(w, "s1e-env", `echo started >> '${starts}'; mkdir -p beats; for i in $(seq 1 45); do echo $i > beats/$i.txt; sleep 1; done`);
    const beats = (root: string): string[] => (existsSync(join(root, "s1e-env/beats")) ? readdirSync(join(root, "s1e-env/beats")).filter((f) => /^\d+\.txt$/.test(f)) : []);
    await waitFor("the job works", () => (beats(machineRoot).length > 2 ? true : undefined), { timeoutMs: 90_000 });

    const dir = join(s.runDir, "m2");
    for (const sub of ["h", "t"]) mkdirSync(join(dir, sub), { recursive: true });
    const data = join(dir, "d");
    cpSync(runner.data, data, { recursive: true, verbatimSymlinks: true, filter: (p) => !statSync(p, { throwIfNoEntry: false })?.isSocket() });
    // Two real servers have their folders at the same path, each on its own disk. Here the copy must not reach the first one's.
    const kept = join(data, "state", "values");
    for (const f of readdirSync(kept, { recursive: true, encoding: "utf8" }).filter((f) => f.endsWith(".json"))) {
      writeFileSync(join(kept, f), readFileSync(join(kept, f), "utf8").replaceAll(runner.data, data));
    }
    const copyRoot = join(data, relative(runner.data, machineRoot));
    writeAt(copyRoot, "s1e-env/of-the-copy.md", "the copy wrote this\n");
    writeAt(machineRoot, "s1e-env/of-the-first.md", "the first one wrote this\n");
    const spec = runner.spec(99);
    const logFile = join(s.logsDir, "runner-copy.log");
    const copy = new ManagedProcess("runner-copy", {
      ...spec,
      env: { ...spec.env, HOME: join(dir, "h"), TMPDIR: join(dir, "t"), CLAUDE_CODE_TMPDIR: join(dir, "t"), LUNAFOLD_DATA: data, LUNAFOLD_TEST_BOOT_ID: "the-copied-computer" },
      cwd: join(dir, "h"),
      logFile,
    });
    try {
      await waitFor("the copy joins", async (seen) => {
        const ds = await s.phone.devices();
        seen.value = ds.map((d) => `${d.name}:${d.presence}`);
        return ds.find((d) => d.name === `${MACHINE_NAME} 2` && d.presence === "online");
      }, { timeoutMs: 90_000, intervalMs: 250 });
      expect(readFileSync(logFile, "utf8")).toContain("joins as a server of its own");
      const all = Array.from({ length: 45 }, (_, i) => `${i + 1}.txt`).sort();
      for (const [who, root] of [["the first server", machineRoot], ["the laptop", w.laptopRoot], ["the second computer", w.other.root]] as const) {
        await waitFor(`the whole job is on ${who}`, (seen) => ((seen.value = beats(root).sort()) as string[]).join() === all.join() || undefined, { timeoutMs: 120_000 });
      }
      expect(readFileSync(starts, "utf8"), "the job began once, on the first server").toBe("started\n");
      for (const [name, text] of [["of-the-copy.md", "the copy wrote this\n"], ["of-the-first.md", "the first one wrote this\n"]] as const) {
        for (const [who, root] of [["the first server", machineRoot], ["the copy", copyRoot], ["the laptop", w.laptopRoot]] as const) {
          await waitFor(`${name} is on ${who}`, () => (existsSync(join(root, "s1e-env", name)) && readFileSync(join(root, "s1e-env", name), "utf8") === text ? true : undefined), { timeoutMs: SYNC_MS });
        }
      }
      // What the owner allowed was for the first server: the copy has a key of its own, and only what was made there.
      const keys = (await s.phone.devices()).filter((d) => d.kind === "machine").map((d) => d.sealKey);
      expect([keys.length, new Set(keys).size, keys.includes(undefined)]).toEqual([2, 2, false]);
      expect([readFileSync(join(data, relative(runner.data, envFile)), "utf8"), readFileSync(envFile, "utf8")]).toEqual(["OWN=1\n", "API_KEY=chaos-canary\nOWN=1\n"]);
      expect((await conflictList(w)).filter((c) => c.path.startsWith("s1e-env/"))).toEqual([]);
    } finally {
      await copy.stop({ graceMs: 20_000 });
    }
  });

  it("N9: credentials that end while they are used: an app password mid-WebDAV, a web session on an open page, a device token while connected, an admin token", async () => {
    const { s, laptop, laptopId } = w;
    const { phoneProxy, laptopProxy } = rig();

    await step("app password revoked during a WebDAV session: the in-flight PUT lands whole or not at all; then 401; a new password works at once", "auth.md §7, §11; webdav.md", async () => {
      expect([201, 405], "notes/ exists (405 already_exists, webdav.md §7.1)").toContain(await s.dav.mkcol("notes"));
      expect((await s.dav.put("notes/n9-a.txt", "written before the revocation\n", { ifNoneMatch: "*" })).status).toBe(201);
      const lock = await s.dav.lock("notes/n9-a.txt");
      expect(lock.status).toBe(200);
      const slowDav = new DavClient(phoneProxy.httpsUrl(), s.space.davName, s.appPassword.password);
      const big = randomBytes(2 * 1024 * 1024);
      phoneProxy.slow(256 * 1024, "up");
      const upBefore = phoneProxy.links().reduce((n, l) => n + l.bytes.up, 0);
      const inFlight = slowDav.put("notes/n9-big.bin", big, { ifNoneMatch: "*" }).then(
        (r) => r.status,
        (err: unknown) => `error: ${String(err)}`,
      );
      await waitFor("the PUT's body is going up", () => (phoneProxy.links().reduce((n, l) => n + l.bytes.up, 0) - upBefore > 512 * 1024 ? true : undefined), { timeoutMs: 30_000, intervalMs: 20 });
      await s.phone.stepUp();
      await s.phone.web("DELETE", `/v1/app-passwords/${s.appPassword.appPasswordId}`);
      phoneProxy.setFlow("both", { mode: "pass" });
      const status = await inFlight;
      const routerHas = (await s.phone.tree(s.spaceNs)).get("notes/n9-big.bin");
      if (status === 201) expect(sha256(await s.phone.download(s.spaceNs, "notes/n9-big.bin"))).toBe(sha256(big));
      else expect(routerHas, `PUT ended ${String(status)}: nothing of it may land`).toBeUndefined();
      console.info(`[chaos-network] N9 in-flight PUT at revocation: ${String(status)}`);
      expect((await s.dav.put("notes/n9-after.txt", "x", { ifNoneMatch: "*" })).status, "the revoked password").toBe(401);
      expect((await s.dav.get("notes/n9-a.txt")).status).toBe(401);
      // Its lock went with it: the laptop's edit of the locked file lands.
      writeFileSync(join(laptop.spacePath, "notes/n9-a.txt"), "edited on the laptop after the revocation\n");
      await waitFor("the laptop's edit reached the router", async () => {
        const e = (await s.phone.tree(s.spaceNs)).get("notes/n9-a.txt");
        return e !== undefined && sha256(await s.phone.download(s.spaceNs, "notes/n9-a.txt")) === sha256("edited on the laptop after the revocation\n") ? true : undefined;
      }, { timeoutMs: SYNC_MS, intervalMs: 500 });
      const fresh = await s.phone.createAppPassword("E2E phone WebDAV (after revocation)");
      const dav2 = new DavClient(s.router.url, s.space.davName, fresh.password);
      expect((await dav2.put("notes/n9-new.txt", "with the new password\n", { ifNoneMatch: "*" })).status).toBe(201);
      await waitFor("the new file reached the laptop", () => (localTree(laptop.spacePath).has("notes/n9-new.txt") ? true : undefined), { timeoutMs: SYNC_MS, intervalMs: 250 });
    });

    await step("web session revoked while its page is open: the viewer is closed 4401; signed in again the page hears the status", "auth.md §5 (401, close 4401), stream.md §4.3", async () => {
      const v = await s.viewer(["status"]);
      await s.phone.web("POST", "/v1/auth/logout", {});
      await waitFor("the viewer socket is closed 4401", () => (v.closed !== null ? true : undefined), { timeoutMs: 15_000, intervalMs: 50 });
      expect(v.closed?.code).toBe(4401);
      await s.phone.signIn();
      const v2 = await s.viewer(["status"]);
      const heard = (): number => v2.frames.filter((f) => f.type === "status.changed").length;
      await waitFor("the new page has the status", () => (heard() > 0 ? true : undefined), { timeoutMs: 15_000 });
      const before = heard();
      writeAt(w.laptopRoot, "notes/n9-status.md", "written after the new sign-in\n");
      await waitFor("the new page hears that the status changed", () => (heard() > before ? true : undefined), { timeoutMs: 30_000 });
      expect(v2.closed).toBeNull();
    });

    await step("device token rotated while connected: the old one works until the new one is used, then the daemon reloads it and carries on", "auth.md §11 (tokenRotationOverlapMs), daemon reloadToken", async () => {
      const oldToken = laptop.deviceToken();
      const rotated = await s.phone.bearer<{ token: string }>(oldToken, "POST", `/v1/devices/${laptopId}/rotate-token`, {});
      const newToken = rotated.body.token;
      expect(newToken).not.toBe(oldToken);
      await laptop.storeToken(newToken); // as the daemon stores it (config.md §2): the running daemon still holds the old one
      expect((await s.phone.bearer(oldToken, "GET", `/v1/ns/${s.spaceNs}/entries?path=`)).status, "the old token before the new one is used").toBe(200);
      expect((await s.phone.bearer(newToken, "GET", `/v1/ns/${s.spaceNs}/entries?path=`)).status).toBe(200);
      const refused = await s.phone.bearer<unknown>(oldToken, "GET", `/v1/ns/${s.spaceNs}/entries?path=`, undefined, [401]);
      expect(refused.status, "the old token once the new one was used").toBe(401);
      const at = Date.now();
      laptopProxy.reset();
      await waitFor("the daemon reconnected with the new token", async (seen) => {
        const st = await laptop.control.status();
        seen.value = st.router;
        return st.router.connected && (st.router.lastConnectedAt ?? 0) >= at ? true : undefined;
      }, { timeoutMs: 60_000, intervalMs: 250 });
      writeFileSync(join(laptop.spacePath, "notes/n9-token.md"), "written after the rotation\n");
      await waitFor("the laptop's file reached the router", async () => ((await s.phone.tree(s.spaceNs)).has("notes/n9-token.md") ? true : undefined), { timeoutMs: SYNC_MS, intervalMs: 500 });
    });

    await step("admin token rotated: the old one is refused at once with unauthorized, the new one works", "auth.md §4, §11", async () => {
      const oldAdmin = s.boot.admin.token;
      const rotated = await s.phone.bearer<{ token: string }>(oldAdmin, "POST", "/v1/admin/rotate-token", {});
      const refused = await s.phone.bearer<unknown>(oldAdmin, "GET", "/v1/devices", undefined, [401]);
      expect(refused.status).toBe(401);
      expect((await s.phone.bearer(rotated.body.token, "GET", "/v1/devices")).status).toBe(200);
    });
  });
});

describe.skipIf(gate.binaries === null)("chaos links: a second computer joins", () => {
  const rig = useNetworkRig(env, gate.binaries as Binaries, { laptopFolder: "dev", routerVars: { LUNAFOLD_ORIGIN: "https://localhost" } });

  it("the hub is killed while one computer sends 300 files and another one gets its first copy: both end whole", async () => {
    const { stack: s, laptopProxy, phoneProxy } = rig();
    const first = world(s);
    const [old, fresh] = [many("chaos/there"), many("chaos/sent")];
    for (const [p, b] of old) writeAt(first.laptopRoot, p, b);
    await waitFor("the hub has the first 300", async (seen) => ((seen.value = (await entriesUnder(s.phone, first.ns, "chaos/there")).size) as number) >= FILES || undefined, { timeoutMs: 120_000, intervalMs: 500 });

    laptopProxy.slow(200_000, "up");
    phoneProxy.slow(150_000, "down"); // the line of the new computer
    const next = s.newComputer("MacBook-Air.local", { routerUrl: phoneProxy.httpsUrl() });
    const { run } = await joinPlain(s, next);
    for (const [p, b] of fresh) writeAt(first.laptopRoot, p, b);
    const here = (): number => (next.spacePath === "" ? 0 : localUnder(next.spacePath, "chaos").size);
    await waitFor("the new computer has a part of the files", (seen) => ((seen.value = here()) as number) > 0 || undefined, { timeoutMs: SYNC_MS, intervalMs: 5 });
    expect(here(), "and not all of them").toBeLessThan(2 * FILES);
    await step(`the hub is killed, for ${LONG_AWAY_MS} ms`, "state.md §7.2", async () => {
      await s.router.kill();
      await sleep(LONG_AWAY_MS);
      await s.router.start();
    });
    for (let n = 0; n < 3; n++) {
      await sleep(500 + random() * 3_000);
      await s.router.kill();
      await sleep(500 + random() * 4_000);
      await s.router.start();
    }
    laptopProxy.heal();
    phoneProxy.heal();
    const w = world(s); // the new computer is the other side now
    for (const [dir, files] of [["chaos/there", old], ["chaos/sent", fresh]] as const) await clean(w, dir, new Map([...files].map(([p, b]) => [p, [b]])));
    await run.ok();
  });
});

/** Polls the router's entry for one path and keeps every version it saw (to catch a partial commit). */
class RouterWatch {
  readonly entries: { size: number | undefined; contentId: string | null | undefined }[] = [];
  private stopped = false;

  constructor(s: Stack, path: string) {
    void (async () => {
      while (!this.stopped) {
        try {
          const e = (await s.phone.tree(s.spaceNs)).get(path);
          if (e !== undefined && !this.stopped) this.entries.push({ size: e.size, contentId: e.contentId });
        } catch {
          // a failed read is retried
        }
        await sleep(250);
      }
    })();
  }

  stop(): void {
    this.stopped = true;
  }
}
