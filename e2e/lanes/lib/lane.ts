// What the lanes share (docs/integration/nightly.md): the programs, the mark of a known fault, what a lane picks by
// chance, how a session gets to a side, and whether the files arrived.
import { expect, it } from "vitest";
import type { Binaries } from "../../src/binaries.ts";
import { harnessEnv, type HarnessEnv } from "../../src/paths.ts";
import { isAwake } from "../../src/position.ts";
import { CONFLICT_COPY, continueOnMachine } from "../../src/scenario.ts";
import { scenarioGate } from "../../src/use-stack.ts";
import { waitFor } from "../../src/wait.ts";
import { waitTurnEnded, waitTurnStarted } from "../../chaos/lib/network-stack.ts";
import { EXPIRY_MS, HANDOFF_MS, machineUp, presence, sameUnder, settled, type Devices, type World } from "../../chaos/lib/power-world.ts";

export type Side = "laptop" | "cloud";

/** Today's programs. A lane never skips: programs that miss a test switch fail it. */
export async function laneGate(): Promise<{ env: HarnessEnv; binaries: Binaries }> {
  const env = { ...harnessEnv(), requireScenarios: true };
  const { binaries } = await scenarioGate(env);
  if (binaries === null) throw new Error("no programs to test");
  return { env, binaries };
}

/** Numbers in [0, 1) that depend on `name` and the seed alone (mulberry32), so that a red night can be run again. */
export function chance(name: string): () => number {
  const seed = Number(process.env.LUNAFOLD_LANE_SEED ?? 1);
  console.info(`[lane] ${name}: LUNAFOLD_LANE_SEED=${seed} makes the same choices again`);
  let a = [...name].reduce((h, c) => Math.imul(h ^ c.charCodeAt(0), 16777619), seed ^ 2166136261) >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = Math.imul(a ^ (a >>> 15), a | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

/**
 * A fault that waits for its repair. `right` is the test as it has to hold; it fails today, with `today` in its message.
 * The lane stays green while it fails in exactly this way. It turns red when it fails in another, and when it holds:
 * then the repair is in, and this becomes an ordinary test.
 */
export function known(fault: string, today: RegExp, right: () => Promise<void>): void {
  it(`known: ${fault}`, async () => {
    const failed = await right().then(() => null, (err: unknown) => err as Error);
    if (failed === null) throw new Error(`this fault is gone: make it an ordinary test ("${fault}")`);
    expect(failed.message, "the known fault fails in another way").toMatch(today);
  });
}

// How a session gets to a side is a matter of the product and not of the lanes: these two are all that they use.

/** The owner picks the side and sends `text`; when this returns, the session has answered there and is idle. */
export async function ask(w: World, sid: string, side: Side, text: string): Promise<string> {
  const deviceId = side === "laptop" ? w.laptopId : w.machineId;
  if ((await w.phone.runOn(sid, deviceId, "turn_end", [200, 202, 404])).status === 404) {
    // The router of v0.1.3, which moved every session by one mode. This goes once a newer release is the newest.
    await w.phone.setMode(side === "cloud" ? "cloud" : "auto");
    if (side === "laptop") await w.phone.switchToLaptop(sid, "turn_end");
  }
  const { prompt } = await w.phone.prompt(sid, text);
  const started = await waitTurnStarted(w.phone, sid, prompt.promptId, HANDOFF_MS);
  expect(started.deviceId, `the prompt runs on the ${side}`).toBe(deviceId);
  await waitTurnEnded(w.phone, sid, String(started.data.turnId), HANDOFF_MS);
  await settled(w, sid, side);
  return prompt.promptId;
}

/** The laptop is gone in the middle of a reply: once its lease has run out, the owner lets the reply go on at the server. */
export async function serverTakesOver(w: World, sid: string): Promise<void> {
  await continueOnMachine(w.phone, sid, w.machineId, EXPIRY_MS);
  await settled(w, sid, "cloud");
}

/** The server goes off, `change` happens while it is off, and it comes back. */
export async function restartServer(w: Devices, change: () => void): Promise<void> {
  const power = isAwake("power"); // else the hub stops no server in this version, and its owner does
  if (power) await w.phone.machineAction("stop", { force: true }, [200, 202, 409]);
  else await w.provider.stopRunner();
  await waitFor("the server is off", async () => ((!power || (await w.phone.machine()).state === "stopped") && (await presence(w, w.machineId)) === "offline" ? true : undefined), { timeoutMs: HANDOFF_MS });
  change();
  await machineUp(w);
}

/** The laptop, the server and the router hold the same files under `dir`: exactly `files` (paths below it), and no copy. */
export async function expectFiles(w: Devices, dir: string, files: string[]): Promise<void> {
  const paths = [...(await sameUnder(w, dir)).keys()];
  expect(paths.filter((p) => CONFLICT_COPY.test(p)), "conflict copies").toEqual([]);
  expect(paths.sort()).toEqual(files.map((f) => `${dir}/${f}`).sort());
}
