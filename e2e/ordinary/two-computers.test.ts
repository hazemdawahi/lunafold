// Two computers and no server, with ordinary files alone: a computer that is new while the old one is off, and the two limits,
// a video that the hub has no room for and one that is over the size of a file. Real hub and real programs.
import { closeSync, existsSync, ftruncateSync, openSync, readFileSync, rmSync, statSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { MIB } from "../src/big-files.ts";
import type { Laptop } from "../src/instances.ts";
import { sha256 } from "../src/scenario.ts";
import { startStack } from "../src/stack.ts";
import { useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";
import { holds } from "./red.ts";
import { env, gate, makeFile, makeFolder, same, SYNC_MS, tree, whole } from "./world.ts";

const VIDEO = "Videos/Vacation.mp4";
const WEDDING = "Videos/Wedding.mp4";
/** All the room of the hub, less than the video. */
const BUDGET = 100_000_000;
/** One byte more than maxFileBytes. */
const TOO_BIG = 5 * 1024 ** 3 + 1;

describe.skipIf(gate.binaries === null)("two computers without a server", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries, routerNumbers: { storageBudgetBytes: BUDGET } }));
  let second: Laptop;
  /** The sum of the video that the hub has no room for. */
  let video = "";
  const first = () => {
    const { laptop } = stack();
    if (laptop === null) throw new Error("the stack has no computer");
    return laptop;
  };
  /** Waits until the letter `path`, made on the first computer after a file that cannot go, is whole on the second one. */
  const letterComes = async (path: string, seed: number): Promise<void> => {
    makeFile(join(first().spacePath, path), seed, 20_000);
    await waitFor(`${path} is on the second computer`, () => (existsSync(join(second.spacePath, path)) ? true : undefined), { timeoutMs: SYNC_MS });
    whole(join(second.spacePath, path));
  };
  /** Waits until `lunafold status` on the first computer has a line with the file's name. */
  const named = (path: string): Promise<string> =>
    waitFor(`the status names ${path}`, async (seen) => {
      const says = (seen.value = await first().cliOk("status")) as string;
      return says.split("\n").find((line) => line.includes(path));
    }, { timeoutMs: SYNC_MS, intervalMs: 1000 });

  it("a new computer gets everything while the old one is off: folders, loose files and every sort of name", async () => {
    makeFolder(first().spacePath);
    await waitFor("the hub has all of it", async (seen) => {
      const there = new Set((await stack().phone.tree(stack().space.spaceId)).keys());
      const missing = [...tree(first().spacePath)].filter(([p, is]) => is !== "folder" && !there.has(p)).map(([p]) => p); // it lists files only
      seen.value = `${missing.length} of them are not there, such as ${missing.slice(0, 8).join(", ")}; the status says: ${await first().cliOk("status")}`;
      return missing.length === 0 ? true : undefined;
    }, { timeoutMs: SYNC_MS, intervalMs: 500 });
    await first().stop();
    second = await stack().addLaptop("e2e-second");
    await same("the new computer has all of it", first().spacePath, second.spacePath);
    await first().start();
  }, 300_000);

  // Sparse: it takes no room on this disk. It goes at the end, so that nobody reads 5 GB again and again.
  holds("a video over the size of a file: what is small goes on, and the status names it", async () => {
    const at = join(first().spacePath, WEDDING);
    makeFile(at, 9, 100_000);
    const fd = openSync(at, "r+");
    ftruncateSync(fd, TOO_BIG);
    closeSync(fd);
    try {
      await letterComes("Office/After the wedding.docx", 10);
      expect(await named(WEDDING)).toMatch(/only here: too big to sync/);
      expect(existsSync(join(second.spacePath, WEDDING)), "the second computer has it").toBe(false);
      expect(statSync(at).size).toBe(TOO_BIG);
    } finally {
      rmSync(at);
    }
  }, 300_000);

  holds("a hub without room: what is small goes on, and the status names the video", async () => {
    const old = tree(second.spacePath).get(VIDEO); // the folder came with a smaller one of this name
    expect(old).toBeDefined();
    makeFile(join(first().spacePath, VIDEO), 7, 120 * MIB);
    video = sha256(readFileSync(join(first().spacePath, VIDEO)));
    await letterComes("Office/After the video.docx", 8);
    expect(await named(VIDEO)).toMatch(/^Your hub is full\. .* on this (computer|Mac): |is only here: your hub has no room for /);
    expect(tree(second.spacePath).get(VIDEO), "the second computer keeps the version that it has, whole").toBe(old);
  }, 300_000);

  it("and the video is still the same where it was made", () => {
    expect(video, "it was made").not.toBe("");
    expect(sha256(readFileSync(join(first().spacePath, VIDEO)))).toBe(video);
  });
});
