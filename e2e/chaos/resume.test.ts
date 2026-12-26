// Chaos: the transfer of a big file is cut in the middle. The laptop reaches the router through the network rig's TCP
// proxy, which counts the bytes it passes on, so the test sees what goes over the line a second time.
//
// Upload: a big file goes up in pieces of workerChunkBytes, one request each, and the router keeps every piece it got
// whole (state.md §2.2, §2.3). So after a cut only the pieces go up that it lacks: those that had not left yet and those
// that were on their way.
// Download: no contract promises anything yet. A cut inside a piece makes the laptop drop what it had of the file and ask
// for all of it again.
//
// Before each cut the line stands still, and the test waits until neither side has anything more to do. What the router
// or the laptop has then is what it has at the cut, so the bytes after it can be compared with what was missing.
import { existsSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../contracts/ts/src/index.ts";
import { known } from "../lanes/lib/lane.ts";
import type { Binaries } from "../src/binaries.ts";
import { harnessEnv } from "../src/paths.ts";
import { sha256, step } from "../src/scenario.ts";
import { scenarioGate } from "../src/use-stack.ts";
import { sleep, waitFor } from "../src/wait.ts";
import { MiB } from "./lib/files-big.ts";
import { bytesOf, chunksOfBytes, contentIdOfChunks, daemonProcess, entryAt, historyOf, laptopSpace, local, missingBlobs, sha256OfFile, tempFiles, webCommit, webPutChange, world, writeAt } from "./lib/files-world.ts";
import { useNetworkRig } from "./lib/network-stack.ts";
import type { Direction } from "./lib/proxy.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const PIECE = DEFAULTS.workerChunkBytes;
/** The cut download in bytes: what the laptop lacked at the cut, and what came down after it. */
const down = { missing: Number.NaN, bytes: Number.NaN };

if (gate.binaries === null) {
  it.skip(`chaos resume waits for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("chaos resume: the transfer of a big file is cut in the middle", () => {
  const rig = useNetworkRig(env, gate.binaries as Binaries);

  /** Bytes the proxy passed on so far, over all the laptop's links. */
  const passed = (dir: Direction): number => rig().laptopProxy.links().reduce((n, l) => n + l.bytes[dir], 0);

  it.each([
    { what: "the link is reset", path: "up-link.zip", power: false },
    { what: "the laptop loses its power", path: "up-power.zip", power: true },
  ])("upload of 36 MiB, $what: only what the router lacks goes up again", async ({ what, path, power }) => {
    const { stack: s, laptopProxy } = rig();
    const w = world(s);
    // Nine pieces go up, uploadConcurrency (4) at a time. A cut after the first four finds stored ones, some on their way
    // and one that has not left.
    const file = bytesOf(path, 36 * MiB);
    const pieces = chunksOfBytes(file);
    const lacking = async (): Promise<number> => (await missingBlobs(w, pieces.map((p) => p.sha256))).length;

    const missing = await step("the first pieces are on the router, nothing is committed, and the line stands still", "A1 upload (state.md §2.2)", async () => {
      await waitFor("the laptop's space reads idle", async () => ((await laptopSpace(w)).state === "idle" ? true : undefined), { timeoutMs: 60_000, intervalMs: 250 });
      laptopProxy.slow(2_000_000, "up"); // per link: four pieces, on a link each, take about 2 s
      writeAt(w.laptopRoot, path, file);
      await waitFor(
        "the first four pieces are stored",
        async (seen) => {
          const n = await lacking();
          seen.value = { lacking: n, of: pieces.length };
          return n <= pieces.length - DEFAULTS.uploadConcurrency ? true : undefined;
        },
        { timeoutMs: 90_000, intervalMs: 50 },
      );
      laptopProxy.stall("up");
      const n = await still(lacking);
      expect(n, "pieces the router lacks at the cut").toBeGreaterThan(0);
      expect(await entryAt(w, path), "nothing is committed").toBeNull();
      return n * PIECE;
    });

    await step(`${what}; the line is good again and the file lands`, "A1 upload retry and missing check (files-api.md §5)", async () => {
      const before = passed("up");
      if (power) {
        const d = daemonProcess(w);
        d.signal("SIGKILL");
        await d.wait();
        await d.closeLog();
      }
      laptopProxy.reset(); // what was on the line is lost, also what the proxy still held
      laptopProxy.setFlow("both", { mode: "pass" });
      if (power) await w.laptop.start();
      await waitFor("the router has the whole file", async () => ((await entryAt(w, path))?.contentId === contentIdOfChunks(pieces) ? true : undefined), { timeoutMs: 120_000, intervalMs: 100 });
      const bytes = passed("up") - before;
      console.info(`[e2e] upload, ${what}: ${mib(missing)} of ${mib(file.length)} MiB were missing, ${mib(bytes)} MiB went up after the cut`);
      expect(bytes, "the proxy saw the missing pieces go up").toBeGreaterThan(missing - PIECE);
      expectOnlyTheRest(bytes, missing);
      expect((await historyOf(w, path)).length, "versions of the file").toBe(1);
    });
  });

  it("download of 16 MiB, the link is reset inside a piece: the file arrives whole", async () => {
    const { stack: s, laptopProxy } = rig();
    const w = world(s);
    const path = "down-link.zip";
    const file = bytesOf(path, 16 * MiB);
    const inTemp = (): number => tempFiles(w.laptopRoot).reduce((n, t) => n + t.size, 0);

    await step("half of the pieces are on the laptop, in a temp file, and the line stands still inside the next one", "A1 download (state.md §5.4)", async () => {
      laptopProxy.slow(4_000_000, "down"); // the pieces of one file come one after another, on one link
      expect((await webCommit(w, [await webPutChange(w, path, file, { absent: true })])).status).toBe(200);
      await waitFor(
        "half of the pieces and a part of the next one are in the temp file",
        (seen) => {
          seen.value = inTemp();
          return inTemp() > file.length / 2 + PIECE / 8 ? true : undefined;
        },
        { timeoutMs: 90_000, intervalMs: 20 },
      );
      laptopProxy.stall("down");
      const had = await still(inTemp);
      expect(had % PIECE, "bytes of the piece that is cut").toBeGreaterThan(0);
      expect(existsSync(local(w.laptopRoot, path)), "the laptop shows no part of the file").toBe(false);
      down.missing = file.length - Math.floor(had / PIECE) * PIECE;
    });

    await step("the link is reset; the line is good again and the file lands", "A1 download retry", async () => {
      const before = passed("down");
      expect(laptopProxy.reset().length, "links reset").toBeGreaterThan(0);
      laptopProxy.setFlow("both", { mode: "pass" });
      const hash = sha256(file);
      await waitFor("the laptop has the whole file", () => (existsSync(local(w.laptopRoot, path)) && sha256OfFile(local(w.laptopRoot, path)) === hash ? true : undefined), { timeoutMs: 120_000, intervalMs: 100 });
      down.bytes = passed("down") - before;
      console.info(`[e2e] download, the link is reset inside a piece: ${mib(down.missing)} of ${mib(file.length)} MiB were missing, ${mib(down.bytes)} MiB came down after the cut`);
      expect(down.bytes, "the proxy saw the missing pieces come down").toBeGreaterThan(down.missing - PIECE);
    });
  });
});

// Right would be what an upload does: a piece that had arrived does not come again. This is red too when the test above
// measured nothing.
if (gate.binaries !== null) {
  known("a download that was cut inside a piece starts again at its first byte", /^bytes after the cut, where \d+ were missing/, async () => expectOnlyTheRest(down.bytes, down.missing));
}

/**
 * After the cut `missing` bytes of the file had to go over the line, and `bytes` went. One piece more is allowed: TLS, the
 * web socket and the commit need a little, and a client on a busy computer may give up a request just before its answer
 * and send that piece again (D-99).
 */
function expectOnlyTheRest(bytes: number, missing: number): void {
  expect(bytes, `bytes after the cut, where ${missing} were missing`).toBeLessThanOrEqual(missing + PIECE);
}

/** What `read` says once it has said the same for a second. */
async function still(read: () => number | Promise<number>): Promise<number> {
  let last = await read();
  for (;;) {
    await sleep(1_000);
    const now = await read();
    if (now === last) return now;
    last = now;
  }
}

function mib(n: number): string {
  return (n / MiB).toFixed(1);
}
