// The hub's run (e2e/real/hub.ts --local) with the real programs: small numbers, then a pretended free day that is used
// up, then the removal. It shows that every part of the evening on a real account works, but for Cloudflare itself.
import { existsSync, readdirSync, readFileSync, rmSync } from "node:fs";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { afterAll, afterEach, beforeAll, expect, it } from "vitest";
import { harnessEnv } from "../../src/paths.ts";
import { hubRun, type Options } from "../hub.ts";
import { CLOUDFLARE } from "../lib/cloudflare.ts";

const env = harnessEnv();
const dir = join(env.stateDir, "hub-local");
const results = join(env.stateDir, "results");
const clean = (): void => [dir, results].forEach((d) => rmSync(d, { recursive: true, force: true }));
const run = (o: Partial<Options> = {}) => hubRun({ what: "run", account: undefined, yes: true, local: true, files: 1_200, hours: 0.01, sessions: 2, freePlan: false, place: CLOUDFLARE, ask: async () => true, ...o });
const result = (name: string): string => readFileSync(join(results, readdirSync(results).find((f) => new RegExp(`^${name}-\\d`).test(f))!), "utf8");

/** The folder of a red run stays: its logs say why. */
let red = false;
beforeAll(clean);
afterEach(({ task }) => {
  red ||= task.result?.state === "fail";
});
afterAll(() => {
  if (!red) clean();
});

it("fills the hub, lets it do its daily jobs, and two sessions work with nothing lost", async () => {
  expect(await run()).toEqual([]);
  const text = result("hub-local");
  expect(text).toMatch(/\| 1,200 entries \| .* \| the slowest commit took .* \|/);
  const [, replies, steps] = /\| 2 sessions of Lunafold's own at work \| .* \| (\d+) replies with (\d+) steps \|/.exec(text)!.map(Number);
  expect(replies).toBeGreaterThanOrEqual(2);
  expect(steps).toBe(replies! * 2);
  // The hub counted: both kinds of requests, and rows of its own.
  const counted = (what: string): number => Number(new RegExp(`\\| ${what} \\| ([\\d,]+) \\|`).exec(text)![1]!.replaceAll(",", ""));
  expect(counted("Requests to the hub, each message as one")).toBeGreaterThan(counted("Requests to the hub, 20 messages as one"));
  expect(counted("Rows written")).toBeGreaterThan(100);
  expect(text).toMatch(/- by rows written: [\d.]+ hours/);
  expect(text).not.toContain("inside the hub");
});

/** Makes the stopped hub believe that it used 70 % of its day, as after a long evening: then new folders wait. */
function mostOfTheDayIsUsed(): void {
  const objects = readdirSync(join(dir, "data"), { recursive: true, encoding: "utf8" }).filter((f) => f.endsWith(".sqlite"));
  const changed = objects.map((f) => {
    const db = new DatabaseSync(join(dir, "data", f));
    try {
      if (db.prepare("SELECT 1 FROM sqlite_master WHERE name = 'ns'").get() === undefined) return 0;
      return Number(db.prepare("UPDATE meta SET v = json_set(v, '$.used', 70000) WHERE k = 'rows_written'").run().changes);
    } finally {
      db.close();
    }
  });
  expect(changed.filter((n) => n === 1)).toHaveLength(1);
}

it("uses a pretended free day up, and the waiting file arrives by itself in the next one", async () => {
  mostOfTheDayIsUsed();
  expect(await run({ what: "past-limit" })).toEqual([]);
  const text = result("hub-past-limit-local");
  expect(text).toContain("The hub's answer: 503 unavailable. Cloudflare's words: the pretended free day is used up");
  expect(text).toMatch(/The laptop's status .* after the file was written: connected, its folder "error" with 1 to send/);
  expect(text).toMatch(/The hub answered again .* after the new day began, and the waiting file was there .* after it/);
});

it("removes what it made and keeps the numbers", async ({ skip }) => {
  skip(red, "the folder of a red run stays");
  await run({ what: "remove", ask: async () => false });
  expect(existsSync(dir)).toBe(true);
  await run({ what: "remove" });
  expect(existsSync(dir)).toBe(false);
  expect(readdirSync(results)).toHaveLength(2);
});
