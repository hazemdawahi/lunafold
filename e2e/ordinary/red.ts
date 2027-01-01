// The tests of this folder that wait for a part: the only place where one is marked. Each stands with the part that will make it
// green, and with the words with which it fails today. An ordinary run wants it to fail with exactly these: it is red when such
// a test holds, or fails in another way, so nobody can forget its line here. LUNAFOLD_E2E_RED=1 runs all as they stand.
// Today none waits.
import { expect, it } from "vitest";

export const RED: Record<string, { part: string; today: RegExp }> = {};

export function holds(name: string, right: () => Promise<void>, timeoutMs?: number): void {
  const waits = RED[name];
  if (waits === undefined || process.env.LUNAFOLD_E2E_RED === "1") {
    it(name, right, timeoutMs);
    return;
  }
  it(`red until its part is built: ${name}`, async () => {
    const failed = await right().then(() => null, (err: unknown) => err as Error);
    if (failed === null) throw new Error(`this holds now: take "${name}" out of ordinary/red.ts`);
    expect(failed.message, `it waits for ${waits.part} and fails in another way`).toMatch(waits.today);
    console.log(`[e2e]   red until this part is there: ${waits.part}: ${failed.message.split("\n")[0]}`);
  }, timeoutMs);
}
