// The look at the room before the first upload (contracts/state.md §2.6), with the real programs: a hub without a bucket that
// can take 30 MB of first copies, and a folder of 41. What the program says before it sends a byte is what then waits, in the
// same words on the computer and for the owner's page.
import { randomBytes } from "node:crypto";
import { mkdirSync, utimesSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import type { DeploymentStatus, RoomCheck } from "../../contracts/ts/src/index.ts";
import type { Laptop } from "../src/instances.ts";
import { harnessEnv } from "../src/paths.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
const MB = 1_000_000;
/** Name → days since somebody worked on it, and its size in MB. The newest go first: 3 fit, `video` does not, `notes` passes it. */
const PROJECTS: [name: string, days: number, size: number][] = [["shop", 1, 12], ["api", 2, 12], ["video", 30, 16], ["notes", 40, 1]];

function write(root: string, path: string, bytes: Buffer | string, days: number): void {
  const p = join(root, path);
  mkdirSync(dirname(p), { recursive: true });
  writeFileSync(p, bytes);
  const at = Date.now() / 1000 - days * 86_400;
  utimesSync(p, at, at);
}

const ask = async (l: Laptop) => JSON.parse(await l.cliOk("first-look", "--room", l.spacePath)) as RoomCheck;
const names = (c: RoomCheck) => c.waiting.map((w) => w.path);
let before: RoomCheck | undefined;

describe.skipIf(gate.binaries === null)("the look at the room before the first upload", () => {
  const stack = useStack(() =>
    startStack({
      env,
      binaries: gate.binaries,
      routerVars: { LUNAFOLD_STORAGE: "do" },
      // doRoomReserveBytes, 500 MB, stays free of first copies.
      routerNumbers: { storageBudgetBytes: 530 * MB },
      beforeLaptop: async (l) => {
        for (const [name, days, size] of PROJECTS) {
          write(l.spacePath, `${name}/.git/HEAD`, "ref: refs/heads/main\n", days);
          for (let i = 0; i < size; i++) write(l.spacePath, `${name}/src/${i}.bin`, randomBytes(MB), days);
        }
        write(l.spacePath, "shop/node_modules/x/big.bin", randomBytes(20 * MB), 1);
        before = await ask(l);
      },
    }),
  );

  it("before the first byte", () => {
    expect(before).toMatchObject({ storage: "do", fits: false, files: 45, more: 0, waitingMore: 0, tooLarge: [], tooLargeMore: 0, left: [], leftMore: 0 });
    expect([Math.round(before!.bytes / MB), Math.round(before!.roomBytes! / MB)]).toEqual([41, 30]);
    expect(before!.projects.map((p) => p.path)).toEqual(["video", "api", "shop", "notes"]);
    expect(names(before!)).toEqual(["video"]);
  });

  it("then the same waits, and `lunafold status` and the owner's page say it by name", async () => {
    const { laptop, phone } = stack();
    if (laptop === null) throw new Error("the stack has no laptop");
    const waiting = await waitFor(
      "the hub knows what waits",
      async (seen) => {
        const { storage } = (await phone.status()) as unknown as DeploymentStatus;
        seen.value = storage;
        return storage?.waiting?.files === 17 && storage.usedBytes > 25 * MB ? storage.waiting : undefined;
      },
      { timeoutMs: 120_000 },
    );
    expect(waiting).toMatchObject({ for: "room", names: names(before!) });
    expect(waiting.more).toBeUndefined();
    const said = await laptop.cliOk("status");
    expect(said).toMatch(/^Your hub is full\. 16 MB wait on this (Mac|computer)\.$/m);
    expect(said.match(/^.* is only here: .*$/gm)).toEqual([expect.stringMatching(/^video is only here: your hub has no room for 16 MB\. /)]);
    expect(said).toMatch(/^Your hub holds 2\d MB of 530 MB\.$/m);
    // A second look: what the hub has does not count again.
    const after = await ask(laptop);
    expect([names(after), after.projects.map((p) => p.path), after.files]).toEqual([["video"], ["video"], 17]);
  }, 180_000);

  it("a project that stays on this computer makes the rest fit", async () => {
    const { laptop } = stack();
    if (laptop === null) throw new Error("the stack has no laptop");
    await laptop.cliOk("projects", "--keep-here", "video");
    expect(await ask(laptop)).toMatchObject({ fits: true, projects: expect.not.arrayContaining([expect.objectContaining({ path: "video" })]) });
  });
});
