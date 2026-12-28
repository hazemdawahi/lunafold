// A router that keeps the files itself and later gets a bucket (contracts/state.md §2.4), with the real programs: a laptop
// syncs a project, the router is killed and comes back with a bucket, and is killed again in the middle of the move. Then
// it loses its own storage, and a second device gets every file from the bucket, byte for byte.
import { randomBytes } from "node:crypto";
import { readdirSync, rmSync } from "node:fs";
import { mkdir, writeFile } from "node:fs/promises";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import { harnessEnv } from "../src/paths.ts";
import type { Entry } from "../src/phone.ts";
import { startRouter } from "../src/router.ts";
import { expectNothingToResolve, localTree, sameTree, sha256, step } from "../src/scenario.ts";
import { brings, serverIsUp } from "../src/server-holds.ts";
import { startStack, type Stack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const SYNC_MS = 120_000;
/** Some seconds of the move: a step a second copies at most 256 files (blobBatchMaxCount). */
const FILES = 1000;
const LARGE = "project/model.bin";

interface Storage {
  kind: string;
  usedBytes: number;
  move?: { copiedBytes: number; totalBytes: number };
}
const storageOf = async (s: Stack) => (await s.phone.status()).storage as Storage;

/**
 * path → sha256 of these files, downloaded from the router a few at a time, and the large one alone. `wrangler dev` hands
 * it on in small pieces, one whenever the other downloads got their turn: beside eleven of them, on a busy machine, that
 * takes longer than a download may, on any storage.
 */
async function routerFiles(s: Stack, tree: Map<string, Entry>): Promise<Map<string, string>> {
  const out = new Map<string, string>();
  const get = async (path: string) => void out.set(path, sha256(await s.phone.download(s.spaceNs, path)));
  await get(LARGE);
  const paths = [...tree.keys()].filter((path) => path !== LARGE);
  const worker = async () => {
    for (let path = paths.pop(); path !== undefined; path = paths.pop()) await get(path);
  };
  await Promise.all(Array.from({ length: 12 }, worker));
  return out;
}

/** Kills the router where it is, and starts it again on the same state; `between` runs while it is down. */
async function restart(s: Stack, storage: string, between: () => void = () => {}): Promise<void> {
  const { process, options } = s.router;
  process.killGroup("SIGKILL");
  await process.stop();
  between();
  s.router = await startRouter({ ...options, vars: { ...options.vars, LUNAFOLD_STORAGE: storage }, hadOwnStorage: true });
}

if (gate.binaries === null) {
  it.skip(`own storage waits for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("a router with storage of its own, and its move to a bucket", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, routerVars: { LUNAFOLD_STORAGE: "do" } }));

  it("keeps every file through two kills, and hands all of them to a second device", async () => {
    const s = stack();
    const { laptop, runner } = s;
    if (laptop === null || runner === null) throw new Error("the stack has no devices");
    // Without the calls that block: a thousand of them on a busy disk take seconds, and then this process sends its next
    // request on a connection that the router closed meanwhile.
    const write = async (path: string, bytes: Buffer) => {
      const p = join(laptop.spacePath, path);
      await mkdir(dirname(p), { recursive: true });
      await writeFile(p, bytes);
    };
    const synced = () =>
      waitFor(
        "every file of the laptop is in the router",
        async (seen) => {
          const l = localTree(laptop.spacePath);
          const r = await s.phone.tree(s.spaceNs);
          seen.value = { laptop: l.size, router: r.size };
          return l.size === r.size && sameTree(l, await routerFiles(s, r)) ? true : undefined;
        },
        { timeoutMs: SYNC_MS, intervalMs: 500 },
      );

    await step("the laptop syncs a project to a router without a bucket", "Blobs and OwnStore (router/src/blobs); A1 upload", async () => {
      await write(LARGE, randomBytes(9 * 1024 * 1024));
      for (let i = 0; i < FILES; i++) await write(`project/src/${i % 30}/f${i}.txt`, randomBytes(100 + i));
      await synced();
      expect(await storageOf(s)).toEqual({ kind: "do", usedBytes: expect.any(Number) });
    });

    await step("the router is killed, and comes back with a bucket", "the move starts with the deploy (state.md §2.4)", () => restart(s, "r2"));

    await step("the router is killed in the middle of the move", "Move.step, a step a second", async () => {
      const { move } = await waitFor(
        "a part of the files is copied",
        async (seen) => {
          const storage = await storageOf(s);
          seen.value = storage;
          return (storage.move?.copiedBytes ?? 0) > 0 ? storage : undefined;
        },
        { timeoutMs: 60_000, intervalMs: 50 },
      );
      expect(move!.copiedBytes).toBeLessThan(move!.totalBytes);
      await restart(s, "r2");
    });

    await step("the laptop works on during the rest of the move, and the move ends", "MovingStore; A1 after a reconnect", async () => {
      await write("project/during.txt", randomBytes(5000));
      await write("project/src/0/f0.txt", randomBytes(5000));
      await synced();
      await waitFor("the move is over", async (seen) => ((seen.value = await storageOf(s)) as Storage).move === undefined || undefined, { timeoutMs: 60_000 });
    });

    await step("the bucket alone has everything", "Move copies all before it ends", async () => {
      await restart(s, "r2", () => {
        const objects = join(s.router.options.dir, "state", "v3", "do");
        const own = readdirSync(objects).filter((name) => name.endsWith("Blobs"));
        expect(own).toHaveLength(1);
        rmSync(join(objects, own[0]!), { recursive: true });
      });
      await synced();
    });

    await step("a second device gets the same files", "A1 on the machine; MovingStore reads", async () => {
      await serverIsUp(s);
      await brings(laptop, ""); // a first command in the linked folder: the server gets everything
      await waitFor(
        "every file of the laptop is on the machine",
        (seen) => {
          const m = localTree(runner.spaceRoot(s.space.davName));
          seen.value = m.size;
          return sameTree(localTree(laptop.spacePath), m) ? true : undefined;
        },
        { timeoutMs: SYNC_MS, intervalMs: 500 },
      );
      await expectNothingToResolve(
        s.phone,
        { space: s.spaceNs, agent: "agt_claude", deviceToken: laptop.deviceToken() },
        [localTree(laptop.spacePath)],
        (await laptop.control.status()).guards,
      );
    });
  }, 600_000);
});
