// The attacks that still get through: the only place where a red test is marked. Each stands under the part that will make it
// green, with the words that it fails with today. A run counts it as expected as long as it fails with them: when the test
// holds, or fails in another way, the run is red until the line here is taken out or changed, so nobody can forget it.
// `make hostile RED=1` runs all of them as they stand. An attack that is not here has to be held off.
import { it } from "vitest";

const RED: Record<string, Record<string, RegExp>> = {
  // No attack on what people get is here. These three run only where the start and stop of servers is awake (power.test.ts), and
  // that feature must not wake for people before its orders are signed by a computer of the owner.
  "orders to start and stop a server that a computer signs": {
    "a paid server is started": /it happened: the paid server is on/,
    "a computer is asked for a key that starts a paid server": /it happened: the computer made a key that starts the server, and gave it to the hub/,
    "a server that works is switched off": /it happened: the server is told to go off/,
  },
};

const all = new Map(Object.entries(RED).flatMap(([part, tests]) => Object.entries(tests).map(([name, today]) => [name, { part, today }] as const)));
/** Every name that is marked. */
export const marked = (): string[] => [...all.keys()];

/** What is done right before each attack: after every hook, so a lie that a file tells all along is told again by then. */
let look = (): Promise<void> => Promise.resolve();
export const beforeAttacks = (f: () => Promise<void>): void => void (look = f);

/** One attack: a test that has to pass, or one that is marked above. */
export function attack(name: string, run: () => Promise<void>, timeoutMs?: number): void {
  const red = all.get(name);
  const act = run;
  run = () => look().then(act);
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
