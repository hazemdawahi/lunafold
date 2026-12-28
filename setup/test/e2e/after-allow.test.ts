// Allow was chosen, and then Cloudflare cannot be asked who is signed in (config.md §7, D-1122). The sign-in is there, so a
// network that is away costs an Enter and no second Allow.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { SetupError } from "../../src/errors.ts";
import { saved, Terminal } from "../helpers/saved.ts";

const SILENT = "× Cloudflare did not answer. Why: fetch failed Fix: look at your network, then press Enter.";
const words = (t: Terminal) => t.text.replace(/\s+/g, " ");

/** From Allow on the network is away for `ms`. Cloudflare's tool takes a second to say so, in its own words. */
function away(t: Terminal, ms: number, why = "fetch failed"): void {
  const wrangler = t.cf.wrangler.bind(t.cf);
  let until: number | undefined;
  t.cf.wrangler = (opts) => {
    const real = wrangler(opts);
    return {
      ...real,
      whoami: async () => {
        until ??= t.t + ms;
        if (t.t >= until) return real.whoami();
        t.t += 1_000;
        throw new SetupError("wrangler_failed", "Cloudflare's tool failed: `wrangler whoami` ended with 1.", undefined, { why });
      },
    };
  };
}
/** The person reads for `seconds` what went wrong, does `more`, and presses Enter. */
const reads = (t: Terminal, seconds: number, more: () => void = () => undefined): void => {
  t.onTrouble = () => {
    t.t += seconds * 1_000;
    more();
    return "enter";
  };
};

beforeEach(() => void vi.stubEnv("NO_COLOR", "1").stubEnv("TERM", "xterm").stubEnv("LC_ALL", "en_US.UTF-8"));
afterEach(() => void vi.unstubAllEnvs());

describe("a network that goes right after Allow", () => {
  it("for half a minute costs an Enter, and no second Allow", () =>
    saved("after-allow-no-network", async (t) => {
      away(t, 30_000);
      reads(t, 20);
      expect(await t.run()).toBe(0);
      expect([t.cf.logins, t.browserOpened.length, t.cf.logouts, t.cf.live.size]).toEqual([1, 1, 1, 0]);
      expect(words(t).split(SILENT)).toHaveLength(2);
      expect(words(t)).toContain("Full moon: setup is done.");
      t.screen.check();
    }));

  it("and stays away says the same words again after each Enter, and opens no page", async () => {
    const t = new Terminal(80);
    away(t, 120_000);
    reads(t, 5);
    expect(await t.run()).toBe(0);
    expect([t.cf.logins, t.browserOpened.length]).toEqual([1, 1]);
    expect(words(t).split(SILENT).length).toBeGreaterThan(2);
    expect(words(t)).not.toContain("The Cloudflare sign-in did not work.");
  });

  it("without a terminal stops with the same words, and the sign-in ends", async () => {
    const t = new Terminal(80);
    t.prompt.interactive = false;
    away(t, Number.POSITIVE_INFINITY);
    expect(await t.run("init", "--device-name", "Studio")).toBe(1);
    expect(words(t)).toContain("× Cloudflare did not answer. Why: fetch failed Fix: look at your network, then run the same command again.");
    expect([t.cf.logins, t.cf.logouts, t.cf.live.size]).toEqual([1, 1, 0]);
  });
});

describe("after Enter", () => {
  it("a page opens when nobody is signed in any more", async () => {
    const t = new Terminal(80);
    away(t, 30_000);
    reads(t, 20, () => t.cf.wranglerInits.forEach(({ home }) => t.fs.files.delete(`${home}/.wrangler/config/default.toml`)));
    expect(await t.run()).toBe(0);
    expect([t.cf.logins, t.browserOpened.length]).toEqual([2, 2]);
    expect(words(t).match(/ × /g)).toHaveLength(1);
  });

  it("a sign-in without an account is said before a page opens, and a network that goes while it is looked for opens none", async () => {
    const t = new Terminal(80);
    const accounts = t.cf.accounts;
    t.cf.accounts = [];
    away(t, 30_000);
    const troubles: string[] = [];
    t.onTrouble = (what) => {
      if (troubles.push(what) === 1) t.t += 20_000;
      else if (troubles.length === 2) {
        t.cf.accounts = accounts;
        away(t, 30_000);
      } else t.t += 20_000;
      return "enter";
    };
    expect(await t.run()).toBe(0);
    expect(troubles).toEqual(["Cloudflare did not answer.", "This Cloudflare sign-in has no account.", "Cloudflare did not answer."]);
    expect(t.cf.logins).toBe(1);
  });
});

it("a sign-in that Cloudflare refuses is no silence: the next one opens the page again", async () => {
  const t = new Terminal(80);
  away(t, DEFAULTS.setupHttpAttempts * DEFAULTS.reconnectMaxMs, "Authentication error [code: 10000]");
  reads(t, 600);
  expect(await t.run()).toBe(0);
  expect(words(t)).toContain("× The Cloudflare sign-in did not work. Why: Authentication error [code: 10000] Fix: press Enter to try again.");
  expect(words(t)).not.toContain("Cloudflare did not answer");
  expect(t.cf.logins).toBe(2);
});
