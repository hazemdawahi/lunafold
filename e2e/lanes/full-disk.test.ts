// Lane "full", first half (docs/integration/nightly.md): the disk under a computer's linked folder is really full. What has
// no room waits and says why, smaller files and the conversation that somebody types there go on, no file is ever half
// written, and once there is room the rest arrives by itself. The files come from a second computer.
import { closeSync, existsSync, fsyncSync, openSync, rmSync, writeSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { sha256 } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { comesTo, knownAt, talks, withReplies } from "../src/talk.ts";
import { useStack } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { bytesOf, converged, laptopSpace, local, readAt, Sampler, sides, tempFiles, warnings, writeAt, type World } from "../chaos/lib/files-world.ts";
import { laneGate } from "./lib/lane.ts";
import { onSmallDisk, smallDisk } from "./lib/small-disk.ts";

const MB = 1024 * 1024;
/** Half of the disk goes to a build folder that is not synced. Two of the four big files fit beside it. */
const DISK_MB = 100;
const BIG_MB = 20;
const BIG = ["one", "two", "three", "four"].map((n) => `proj/big/${n}.bin`);
const SMALL = ["proj/from-other.md", "proj/from-laptop.md"];

const { env, binaries } = await laneGate();

describe("a full disk under the laptop's folder", () => {
  const stack = useStack(() => startStack({ env, binaries }));
  let w: World;
  let sid: string;
  const said: string[] = [];

  /** Somebody goes on in the conversation on the full computer, and the other one has it too. */
  const typed = async (text: string): Promise<void> => {
    sid = await talks("claude", w.laptop, "proj", [text], sid);
    said.push(...withReplies(text));
    const other = w.s.moreLaptops[0]!;
    await comesTo(w.phone, "claude", sid, w.laptop, other);
    for (const l of [w.laptop, other]) expect(knownAt("claude", l, sid), `the conversation on ${l.o.deviceName}`).toEqual(said);
  };

  /** The laptop says that `n` new versions wait, and the phone says why. */
  const waiting = (n: number): Promise<true> =>
    waitFor(`the status with ${n} waiting for room`, async (seen) => {
      const { state, pendingDownloads } = await laptopSpace(w);
      const why = (await warnings(w)).find((x) => x.details?.rule === "disk_full");
      seen.value = { state, pendingDownloads, why };
      return state === "error" && pendingDownloads === n && why?.details?.count === n ? true : undefined;
    }, { timeoutMs: 120_000, intervalMs: 500 });

  it("the laptop's folder is on a small disk", async () => {
    w = await sides(stack());
    await w.laptop.stop();
    w.s.disks.push(smallDisk(w.laptop.spacePath, DISK_MB));
    onSmallDisk(w.laptopRoot);
    await w.laptop.start();
    writeAt(w.laptopRoot, ".gitignore", "build/\n");
    writeAt(w.laptopRoot, "build/old.bin", bytesOf("build", (DISK_MB / 2) * MB));
    writeAt(w.laptopRoot, "proj/notes.md", "the first text\n");
    await w.laptop.waitConnected();
    await converged(w, "the project is on every side", (t) => t.size === 1, undefined, "proj");
    await typed("said while there is room");
  });

  it("what has no room waits and says why; smaller files and the conversation go on", async () => {
    // One after the other: big files that arrive together can all run out of room, although some of them would fit.
    const eyes = BIG.map((p) => new Sampler(local(w.laptopRoot, p), new Set([sha256(bytesOf(p, BIG_MB * MB))])).start());
    for (const [i, p] of BIG.entries()) {
      writeAt(w.other.root, p, bytesOf(p, BIG_MB * MB));
      if (i < 2) await waitFor(`${p} is on the laptop`, () => (existsSync(local(w.laptopRoot, p)) ? true : undefined), { timeoutMs: 60_000 });
      else await waiting(i - 1);
    }
    expect(tempFiles(w.laptopRoot), "what was begun takes no room").toEqual([]);

    writeAt(w.other.root, "proj/from-other.md", "small\n");
    writeAt(w.laptopRoot, "proj/from-laptop.md", "small\n");
    await waitFor("the small files are on both sides", (seen) => {
      const missing = SMALL.flatMap((p) => [w.laptopRoot, w.other.root].map((r) => local(r, p))).filter((p) => !existsSync(p));
      seen.value = missing;
      return missing.length === 0 ? true : undefined;
    }, { timeoutMs: 60_000 });
    await typed("said on a full disk");
    await waiting(2);
    for (const e of eyes) e.stop();
    expect(eyes.flatMap((e) => e.bad), "a big file was seen half written").toEqual([]);
  }, 600_000);

  it("not one byte more fits: a newer text waits too, and the old one stays whole", async () => {
    onSmallDisk(w.laptopRoot);
    const fill = openSync(local(w.laptopRoot, "build/fill.bin"), "w");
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
    writeAt(w.other.root, "proj/notes.md", `a newer text\n${"x".repeat(200_000)}`);
    await waiting(3);
    expect(readAt(w.laptopRoot, "proj/notes.md")?.toString()).toBe("the first text\n");
    await typed("said while not one byte fits");
  });

  it("with room again the rest arrives by itself, and nothing says full any more", async () => {
    rmSync(local(w.laptopRoot, "build"), { recursive: true });
    await converged(w, "the project is on every side", (t) => ["proj/notes.md", ...BIG, ...SMALL].every((p) => t.has(p)) && t.size === 7, 120_000, "proj");
    await waitFor("the status is quiet", async (seen) => {
      const sp = await laptopSpace(w);
      const why = (await warnings(w)).filter((x) => x.details?.rule === "disk_full");
      seen.value = { sp, why };
      return sp.state === "idle" && why.length === 0 ? true : undefined;
    }, { timeoutMs: 60_000 });
    expect(tempFiles(w.laptopRoot), "no half file is left").toEqual([]);
    await typed("said with room again");
  });
});
