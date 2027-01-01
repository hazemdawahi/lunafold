// What the phone says of a computer's files (files-api.md §12, D-680 to D-682), through the real daemon and hub: a pause
// that counts what waits, a computer that is away and comes back, and a file that is too big for every way.
import { existsSync, mkdirSync, renameSync, rmSync, truncateSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { DEFAULTS, type DeviceSync, type Warning } from "../../contracts/ts/src/index.ts";
import { Elsewhere } from "../src/elsewhere.ts";
import { harnessEnv } from "../src/paths.ts";
import { startStack } from "../src/stack.ts";
import { scenarioGate, useStack } from "../src/use-stack.ts";
import { waitFor } from "../src/wait.ts";

const env = harnessEnv();
const gate = await scenarioGate(env);
/** Counts alone come every `deviceCountsIntervalMs`; a slow machine needs longer. */
const WAIT = { timeoutMs: 90_000, intervalMs: 250 };

if (gate.binaries === null) {
  it.skip(`the status of a computer's files waits for: ${gate.missing.join("; ")}`, () => {});
}

describe.skipIf(gate.binaries === null)("what the phone says of a computer's files", () => {
  const stack = useStack(() => startStack({ env, binaries: gate.binaries }));

  const laptop = () => {
    const l = stack().laptop;
    if (l === null) throw new Error("no laptop");
    return l;
  };
  const write = (path: string, text: string): void => {
    mkdirSync(join(laptop().spacePath, "notes"), { recursive: true });
    writeFileSync(join(laptop().spacePath, path), text);
  };
  /** What the hub says of the laptop once `pred` holds. */
  const says = (what: string, pred: (s: DeviceSync) => boolean): Promise<DeviceSync> =>
    waitFor(what, async (seen) => {
      const { boot, phone } = stack();
      const sync = (await phone.devices()).find((d) => d.deviceId === boot.laptop.device.deviceId)?.fileSync;
      seen.value = sync;
      return sync !== undefined && pred(sync) ? sync : undefined;
    }, WAIT);
  const inSync = (what = "in sync") => says(what, (s) => s.state === "in_sync");
  const hubHas = async (path: string): Promise<boolean> => (await stack().phone.tree(stack().spaceNs)).has(path);

  it("a paused folder says so, counts what waits, and goes on", async () => {
    write("notes/first.md", "one\n");
    await waitFor("the first file is in the hub", async () => ((await hubHas("notes/first.md")) ? true : undefined), WAIT);
    const before = await inSync();
    expect([before.up, before.down]).toEqual([0, 0]);

    const from = Date.now();
    await laptop().control.pause(30 * 60_000);
    const paused = await says("paused", (s) => s.state === "paused");
    expect(paused).toMatchObject({ spaceId: stack().spaceNs, pausedReason: "user" });
    expect(paused.pausedUntil).toBeGreaterThanOrEqual(from + 30 * 60_000);
    expect(paused.pausedUntil).toBeLessThanOrEqual(Date.now() + 30 * 60_000);

    write("notes/a.md", "a\n");
    write("notes/b.md", "b\n");
    const waits = await says("two files wait", (s) => s.up === 2);
    expect(waits.state).toBe("paused");
    expect(waits.oldestUpAt).toBeGreaterThanOrEqual(from);
    expect(await hubHas("notes/a.md"), "nothing goes up").toBe(false);

    await laptop().control.resume();
    expect(await inSync("in sync again")).toMatchObject({ up: 0, down: 0 });
    expect([await hubHas("notes/a.md"), await hubHas("notes/b.md")]).toEqual([true, true]);
  });

  it("a computer that is away is behind, by the changes of others, and level again after its return", async () => {
    const elsewhere = await Elsewhere.add(stack(), "e2e-elsewhere");
    await inSync();
    await laptop().control.network(false);
    try {
      const away = await says("nobody knows of a computer that is away", (s) => s.state === "unknown");
      expect([away.up, away.down]).toEqual([0, 0]);
      const from = Date.now();
      for (const name of ["x", "y", "z"]) await elsewhere.saves(`notes/${name}.md`, name);
      const behind = await says("three changes behind", (s) => s.down === 3);
      expect(behind.state).toBe("behind");
      // The hub of this test has the clock of this computer.
      expect(behind.behindSince).toBeGreaterThanOrEqual(from - 1_000);
      expect(behind.lastSyncAt).toBeLessThanOrEqual(from);
    } finally {
      await laptop().control.network(true);
    }
    const level = await inSync("level again");
    expect(level).toMatchObject({ up: 0, down: 0 });
    expect(level).not.toHaveProperty("behindSince");
    for (const name of ["x", "y", "z"]) expect(existsSync(join(laptop().spacePath, `notes/${name}.md`))).toBe(true);
  });

  it("a file that is too big for every way is named with its size, and everything else is in sync", async () => {
    const { boot, phone } = stack();
    // With the separate way awake almost every file of this size goes there instead. One of a project's own Lunafold files never does
    // (data.md §2.1, row 3).
    const path = "film/.lunafold/video.mov";
    const bytes = DEFAULTS.maxFileBytes + 1;
    const about = async (): Promise<Warning | undefined> =>
      ((await phone.status()) as { warnings: Warning[] }).warnings.find((w) => w.deviceId === boot.laptop.device.deviceId && w.details?.["path"] === path);
    mkdirSync(join(laptop().spacePath, "film", ".lunafold"), { recursive: true });
    // Made beside the folder, so that no smaller version of it goes up. It is a hole and takes no room on the disk.
    const made = join(laptop().tmpDir, "CLAUDE.md");
    writeFileSync(made, "");
    truncateSync(made, bytes);
    renameSync(made, join(laptop().spacePath, path));
    try {
      const warning = await waitFor("the file is named", about, WAIT);
      expect(warning).toMatchObject({ code: "invalid_name", details: { path, rule: "maxFileBytes", bytes } });
      write("notes/small.md", "small\n");
      await waitFor("the file beside it is in the hub", async () => ((await hubHas("notes/small.md")) ? true : undefined), WAIT);
      expect((await inSync("everything else is in sync")).problems).toBeUndefined();
    } finally {
      rmSync(join(laptop().spacePath, path), { force: true });
    }
    await waitFor("the line is gone", async () => ((await about()) === undefined ? true : undefined), WAIT);
  });
});
