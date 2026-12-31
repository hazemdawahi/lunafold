// The attacks that still get through: the only place where a red test is marked. Each stands under the part that will make it
// green, with the words that it fails with today. A run counts it as expected as long as it fails with them: when the test
// holds, or fails in another way, the run is red until the line here is taken out or changed, so nobody can forget it.
// `make hostile RED=1` runs all of them as they stand. An attack that is not here has to be held off.
import { it } from "vitest";

const ASLEEP = /\/v1\/machines\/\S+\/stop → 501 not_supported: Not in this version\./;

const RED: Record<string, Record<string, RegExp>> = {
  // The start and stop of servers sleeps: the hub gives no honest stop, with which each of these three begins (power.test.ts).
  "the features that sleep": {
    "a paid server is started": ASLEEP,
    "a computer is asked for a key that starts a paid server": ASLEEP,
    "a server that works is switched off": ASLEEP,
  },
};

const all = new Map(Object.entries(RED).flatMap(([part, tests]) => Object.entries(tests).map(([name, today]) => [name, { part, today }] as const)));
/** Every name that is marked. */
export const marked = (): string[] => [...all.keys()];

/** One attack: a test that has to pass, or one that is marked above. */
export function attack(name: string, run: () => Promise<void>, timeoutMs?: number): void {
  const red = all.get(name);
  if (red === undefined || process.env.LUNAFOLD_E2E_RED === "1") {
    it(name, run, timeoutMs);
    return;
  }
  it(`${name} (gets through until there is: ${red.part})`, async () => {
    const said = await run().then(() => null, (err: unknown) => String(err));
    if (said === null) throw new Error(`it is held off now: take "${name}" out of hostile/red.ts`);
    if (!red.today.test(said)) throw new Error(`it fails in another way than hostile/red.ts says (${red.today}): ${said}`);
  });
}
