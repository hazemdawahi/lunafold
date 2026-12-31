// Cloudflare's free day ends while setup waits (config.md §7, D-1121): one sentence with the time, and the next day the same
// command comes through. The run on a computer that is set up: again.test.ts; `join`: test/join.
import { describe, expect, it } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { endsWithTheDay, midnight, saved, type Terminal } from "../helpers/saved.ts";

describe("the day ends", () => {
  const ends = (t: Terminal) => void (t.router.usedUpUntil = midnight(t.t));
  /** The same command on the next day. */
  async function comesThrough(t: Terminal): Promise<void> {
    const { text } = t;
    t.screen.onWait = () => undefined;
    t.t = t.router.usedUpUntil;
    expect(await t.run()).toBe(0);
    expect(t.text.replace(/\s+/g, " ")).toContain("Full moon: setup is done.");
    expect([t.cf.workers.size, t.deployment()?.list?.size]).toEqual([1, 1]);
    t.text = text;
  }

  it("while setup waits for the hub's address", () =>
    saved("day-ends-at-the-address", async (t) => {
      const began = t.t;
      t.screen.onWait = (words) => void (words.startsWith("Making your hub") && ends(t));
      expect(await t.run()).toBe(1);
      expect(t.t - began).toBeLessThan(DEFAULTS.setupRouterHealthWaitMs / 2);
      endsWithTheDay(t);
      expect(t.cf.deployCalls).toHaveLength(1);
      await comesThrough(t);
    }));

  it("while the program shows the recovery code: its own words, and the same command goes on", () =>
    saved("day-ends-at-the-code", async (t) => {
      t.trustSays = [{ ok: false, code: "hub", what: "Your hub rests: Cloudflare's limit for today is reached.", fix: "after 00:00 tomorrow, run the same command again." }];
      expect(await t.run()).toBe(1);
      expect(t.loaded.size).toBe(0);
      endsWithTheDay(t);
      ends(t);
      await comesThrough(t);
    }));

  it("while it waits for the hub to see this computer: all else is done, and nobody is sent to look for a fault", () =>
    saved("day-ends-at-the-end", async (t) => {
      t.online = () => false;
      t.screen.onWait = (words) => void (words.startsWith("Waiting for your hub to see") && ends(t));
      expect(await t.run()).toBe(0);
      const words = t.text.replace(/\s+/g, " ");
      expect(words).toContain("Almost full: your hub rests: Cloudflare's limit for today is reached.");
      expect(words).toContain("Next: wait until 00:00 tomorrow. It goes on by itself then.");
      expect(words).not.toMatch(/doctor|Full moon/);
      t.screen.check();
    }));
});
