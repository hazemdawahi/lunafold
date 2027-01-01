// Setup's limits are the contract's DEFAULTS (config.md §9), not numbers of its own: with other values in DEFAULTS,
// every consumer follows them.
import { describe, expect, it, vi } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import { ApiError } from "../../src/errors.ts";
import { request } from "../../src/io/http.ts";
import { downloader } from "../../src/io/tools.ts";
import { withRetry } from "../../src/lib/retry.ts";
import { connectPhone } from "../../src/run/phone.ts";
import { World, freshFlyAnswers } from "../helpers/world.ts";

vi.mock("../../src/contract.ts", async (importOriginal) => {
  const orig = await importOriginal<typeof import("../../src/contract.ts")>();
  return {
    ...orig,
    DEFAULTS: {
      ...orig.DEFAULTS,
      setupHttpAttempts: 2,
      setupHttpTimeoutMs: 4321,
      setupRouterHealthWaitMs: 7000,
      setupArchiveMaxBytes: 99_999,
      setupFlyAppNameAttempts: 2,
      setupFlyLoginTimeoutMs: 120_000,
      setupFlyOrgTokenHours: 3,
      cliPollIntervalMs: 1234,
    },
  };
});

describe("contract DEFAULTS drive setup's limits", () => {
  it("setupHttpAttempts: retries stop after DEFAULTS.setupHttpAttempts attempts", async () => {
    expect(DEFAULTS.setupHttpAttempts).toBe(2);
    let n = 0;
    const clock = { now: () => 0, sleep: async () => undefined };
    await expect(withRetry(clock, async () => Promise.reject(new ApiError("router", 503, null, `busy${++n}`, true)))).rejects.toThrow("busy2");
  });

  it("setupHttpTimeoutMs: the request timeout and the download idle timeout", async () => {
    const timeout = vi.spyOn(AbortSignal, "timeout");
    const timers = vi.spyOn(globalThis, "setTimeout");
    try {
      await request(async () => new Response("{}", { status: 200 }), "router", "GET", "https://r/v1/health");
      expect(timeout).toHaveBeenCalledWith(4321);
      await downloader(async () => new Response(new Uint8Array([1, 2, 3]), { status: 200 })).download("https://x/a.tar.gz", 10);
      expect(timers.mock.calls.some((c) => c[1] === 4321)).toBe(true);
    } finally {
      timeout.mockRestore();
      timers.mockRestore();
    }
  });

  it("setupRouterHealthWaitMs: a router that never answers is given up after the contract's wait", async () => {
    const w = new World();
    w.router.unhealthyChecks = 1_000_000;
    const t0 = w.t;
    await expect(w.init()).rejects.toMatchObject({ code: "router_unreachable" });
    expect(w.t - t0).toBeGreaterThanOrEqual(7000);
    expect(w.t - t0).toBeLessThan(60_000);
  });

  it("setupArchiveMaxBytes: the binary download limit", async () => {
    const w = new World();
    await w.init();
    expect(w.downloadLimits).toEqual([99_999]);
  });

  it("setupFlyAppNameAttempts: taken app names are tried that many times", async () => {
    const w = freshFlyAnswers(new World());
    const orig = w.fly.provider.bind(w.fly);
    w.fly.provider = (c) => {
      const p = orig(c);
      return {
        ...p,
        createApp: async (o) => {
          w.fly.takenNames.add(o.name);
          return p.createApp(o);
        },
      };
    };
    await expect(w.init()).rejects.toMatchObject({ code: "fly_app_name" });
    expect(w.fly.calls.filter((c) => c.startsWith("createApp"))).toHaveLength(2);
  });

  it("setupFlyLoginTimeoutMs: an abandoned Fly sign-in ends after the contract's limit, then the owner pastes a token", async () => {
    const w = freshFlyAnswers(new World());
    w.flyctlAvailable = true;
    w.flyctlSignedIn = false;
    w.flyLogin = "abandoned";
    await w.init();
    expect(w.flyLoginLimits).toEqual([120_000]);
    expect(w.output()).toContain("Sign in to Fly in the browser (fly auth login; setup waits up to 2 minutes).");
    expect(w.output()).toContain("! The Fly sign-in did not finish within 2 minutes.");
    expect(w.prompt.asked).toContain("Fly organization token");
  });

  it("setupFlyOrgTokenHours: flyctl's org token in a run that mints no deploy token", async () => {
    const w = freshFlyAnswers(new World());
    w.flyctlAvailable = true;
    await w.init();
    // An update reads the machine again, with a token of its own.
    w.publish("1.2.4");
    await w.init();
    expect(w.flyctlTokens.map((t) => t.expiryHours)).toEqual([DEFAULTS.flyTokenExpiryHours, 3]);
  });

  it("cliPollIntervalMs: the passkey poll cadence", async () => {
    const w = new World();
    const polls: number[] = [];
    const client = w.router.client.bind(w.router);
    let scan = (): void => undefined;
    w.router.onSetupCode = (d) => void (scan = () => void w.router.register(d, "iPhone", "Safari"));
    w.router.client = (url) => {
      const c = client(url);
      return {
        ...c,
        listPasskeys: async (t) => {
          if (polls.push(w.t) === 2) scan();
          return c.listPasskeys(t);
        },
      };
    };
    // No run comes there now, so it is called by itself.
    await connectPhone(await w.init());
    expect(polls).toHaveLength(2);
    expect((polls[1] ?? 0) - (polls[0] ?? 0)).toBe(1234);
  });
});
