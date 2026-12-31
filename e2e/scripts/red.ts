// The tests of this folder that wait for the part that runs a project's own scripts: the only place where one is marked. Each
// has the words with which it fails today. `make scripts` wants it to fail with exactly these: it is red when such a test
// holds, or fails in another way, so nobody can forget its line here. `make scripts RED=1` runs all as they stand.
import { expect, it } from "vitest";

const PART = "the project's own scripts (projectenv.Scripts, the daemon and the runner)";

export const RED: Record<string, RegExp> = {
  "an address on another host: nothing of the project ran, and one line says why": /^lunafold back does not say "real: DATABASE_URL points to db\.example\.com\. I ran nothing\."/,
  "the look shows what would run, in its order, and neither an agent nor a pipe says yes": /^nothing of shop waits for a look/,
  "with the yes they run once, in their order, and never again": /^nothing of shop waits for a look/,
  "a script that fails says so, and its project is not ready": /^nothing of bad waits for a look/,
  "on a server too: nothing ran, and the note for its agents says why": /^the note of the server does not say "package\.json points to db\.example\.com\. I ran nothing\."/,
  "a server cannot give the yes, and a computer of the owner can": /^the hub answers a server with 404/,
};

export function holds(name: string, right: () => Promise<void>, timeoutMs: number): void {
  const today = RED[name];
  if (today === undefined || process.env.LUNAFOLD_E2E_RED === "1") {
    it(name, right, timeoutMs);
    return;
  }
  it(`red until its part is built: ${name}`, async () => {
    const failed = await right().then(() => null, (err: unknown) => err as Error);
    if (failed === null) throw new Error(`this holds now: take "${name}" out of scripts/red.ts`);
    expect(failed.message, `it waits for ${PART} and fails in another way`).toMatch(today);
    console.log(`[e2e]   red until ${PART} is built: ${failed.message.split("\n")[0]}`);
  }, timeoutMs);
}
