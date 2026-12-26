// Lane "full", first half (docs/integration/nightly.md): the disk under the laptop's folder is really full. What has no
// room waits and says why, smaller files and the session go on, no file is ever half written, and once there is room
// the rest arrives by itself.
import { closeSync, existsSync, fsyncSync, openSync, rmSync, writeSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { sha256 } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { bytesOf, converged, laptopSpace, local, readAt, Sampler, tempFiles, warnings, world, writeAt, type World as Files } from "../chaos/lib/files-world.ts";
import { checkSession, machineUp, makeWorld, newSession, type World } from "../chaos/lib/power-world.ts";
import { ask, laneGate } from "./lib/lane.ts";
import { onSmallDisk, smallDisk } from "./lib/small-disk.ts";

const MB = 1024 * 1024;
/** Half of the disk goes to a build folder that is not synced. Two of the four big files fit beside it. */
const DISK_MB = 100;
const BIG_MB = 20;
const BIG = ["one", "two", "three", "four"].map((n) => `proj/big/${n}.bin`);
const SMALL = ["proj/from-server.md", "proj/from-laptop.md", "proj/answer.md"];

const { env, binaries } = await laneGate();

describe("a full disk under the laptop's folder", () => {
  const stack = useStack(() => startStack({ env, binaries }));
  let w: World;
  let f: Files;

  /** The laptop says that `n` new versions wait, and the phone says why. */
  const waiting = (n: number): Promise<true> =>
    waitFor(`the status with ${n} waiting for room`, async (seen) => {
      const { state, pendingDownloads } = await laptopSpace(f);
      const why = (await warnings(f)).find((x) => x.details?.rule === "disk_full");
      seen.value = { state, pendingDownloads, why };
      return state === "error" && pendingDownloads === n && why?.details?.count === n ? true : undefined;
    }, { timeoutMs: 120_000, intervalMs: 500 });

  it("the laptop's folder is on a small disk", async () => {
    w = await makeWorld(stack());
    f = world(stack());
    await w.laptop.stop();
    w.s.disks.push(smallDisk(w.laptop.spacePath, DISK_MB));
    onSmallDisk(f.laptopRoot);
    await w.laptop.start();
    writeAt(f.laptopRoot, ".gitignore", "build/\n");
    writeAt(f.laptopRoot, "build/old.bin", bytesOf("build", (DISK_MB / 2) * MB));
    writeAt(f.laptopRoot, "proj/notes.md", "the first text\n");
    await machineUp(w);
    await converged(f, "the project is on every side", (t) => t.size === 1, undefined, "proj");
  });

  it("what has no room waits and says why; smaller files and the session go on", async () => {
    // One after the other: big files that arrive together can all run out of room, although some of them would fit.
    const eyes = BIG.map((p) => new Sampler(local(f.laptopRoot, p), new Set([sha256(bytesOf(p, BIG_MB * MB))])).start());
    for (const [i, p] of BIG.entries()) {
      writeAt(f.machineRoot, p, bytesOf(p, BIG_MB * MB));
      if (i < 2) await waitFor(`${p} is on the laptop`, () => (existsSync(local(f.laptopRoot, p)) ? true : undefined), { timeoutMs: 60_000 });
      else await waiting(i - 1);
    }
    expect(tempFiles(f.laptopRoot), "what was begun takes no room").toEqual([]);

    writeAt(f.machineRoot, "proj/from-server.md", "small\n");
    writeAt(f.laptopRoot, "proj/from-laptop.md", "small\n");
    const sid = await newSession(w, "full");
    const prompts = [await ask(w, sid, "laptop", "fake:write proj/answer.md an answer on a full disk\nfake:echo answered")];
    await waitFor("the small files are on both sides", (seen) => {
      const missing = SMALL.flatMap((p) => [f.laptopRoot, f.machineRoot].map((r) => local(r, p))).filter((p) => !existsSync(p));
      seen.value = missing;
      return missing.length === 0 ? true : undefined;
    }, { timeoutMs: 60_000 });
    await checkSession(w, sid, prompts);
    await waiting(2);
    for (const e of eyes) e.stop();
    expect(eyes.flatMap((e) => e.bad), "a big file was seen half written").toEqual([]);
  }, 600_000);

  it("not one byte more fits: a newer text waits too, and the old one stays whole", async () => {
    onSmallDisk(f.laptopRoot);
    const fill = openSync(local(f.laptopRoot, "build/fill.bin"), "w");
    // APFS gives room back a moment after it said that there is none: full is what stays full.
    for (let full = 0; full < 3; full++) {
      for (let size = MB; size >= 1; ) {
        try {
          writeSync(fill, Buffer.alloc(size, 1));
          if (size >= 4_096) full = 0;
        } catch {
          size = Math.floor(size / 2);
        }
      }
      fsyncSync(fill);
      await sleep(200);
    }
    closeSync(fill);
    writeAt(f.machineRoot, "proj/notes.md", `a newer text\n${"x".repeat(200_000)}`);
    await waiting(3);
    expect(readAt(f.laptopRoot, "proj/notes.md")?.toString()).toBe("the first text\n");
  });

  it("with room again the rest arrives by itself, and nothing says full any more", async () => {
    rmSync(local(f.laptopRoot, "build"), { recursive: true });
    await converged(f, "the project is on every side", (t) => ["proj/notes.md", ...BIG, ...SMALL].every((p) => t.has(p)) && t.size === 8, 120_000, "proj");
    await waitFor("the status is quiet", async (seen) => {
      const sp = await laptopSpace(f);
      const why = (await warnings(f)).filter((x) => x.details?.rule === "disk_full");
      seen.value = { sp, why };
      return sp.state === "idle" && why.length === 0 ? true : undefined;
    }, { timeoutMs: 60_000 });
    expect(tempFiles(f.laptopRoot), "no half file is left").toEqual([]);
  });
});
