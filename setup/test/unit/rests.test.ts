// When a hub goes on whose free day is used up, as a person reads it (files-api.md §3.3, D-1121): by this computer's clock,
// with its day where that is another one, and never by a time that cannot be the day's end.
import { afterEach, describe, expect, it, vi } from "vitest";
import { DEFAULTS } from "../../src/contract.ts";
import type * as Errors from "../../src/errors.ts";

const HOUR = 3_600_000;
const SLACK = DEFAULTS.restsClockSlackMs;
/** December 26, 2026, 13:00 UTC: two in the afternoon in Berlin. */
const NOW = Date.UTC(2026, 11, 26, 13);
const END = Date.UTC(2026, 11, 27);
const { TZ } = process.env;

/** The words of a computer in `zone`. */
async function there(zone: string): Promise<typeof Errors> {
  process.env.TZ = zone;
  vi.resetModules();
  return import("../../src/errors.ts");
}
afterEach(() => {
  process.env.TZ = TZ;
  vi.resetModules();
});
const usedUp = ({ ApiError }: typeof Errors, details: Record<string, unknown>) => new ApiError("router", 503, "platform_quota_exceeded", "used up", true, 1, details);

describe("a used-up day", () => {
  it.each([
    ["Europe/Berlin", NOW, "01:00 tomorrow"],
    ["Europe/Berlin", Date.UTC(2026, 11, 26, 23, 30), "01:00"],
    ["America/Los_Angeles", NOW, "16:00"],
    ["Asia/Kolkata", NOW, "05:30 tomorrow"],
    ["UTC", NOW, "00:00 tomorrow"],
    // The day on which the clocks go back has 25 hours.
    ["America/New_York", Date.UTC(2026, 10, 1, 12), "19:00"],
  ])("in %s at %i goes on after %s", async (zone, now, says) => {
    const errors = await there(zone);
    const resetAt = (Math.floor(now / (24 * HOUR)) + 1) * 24 * HOUR;
    expect(errors.restsUntil(usedUp(errors, { resetAt }), now)).toBe(says);
    expect(errors.plainly(usedUp(errors, { resetAt }), now)).toEqual({
      what: "Your hub rests: Cloudflare's limit for today is reached.",
      fix: `after ${says}, run the same command again.`,
    });
  });

  it("whose end no hub can mean counts as one without an end: Cloudflare's days end at 00:00 UTC", async () => {
    const errors = await there("America/Los_Angeles");
    const none = [undefined, null, "soon", "2026-12-27", Number.NaN, Number.POSITIVE_INFINITY, 1e300, -1, 0, NOW - SLACK - 1, NOW + 24 * HOUR + SLACK + 1];
    for (const resetAt of none) {
      expect(errors.restsUntil(usedUp(errors, { resetAt }), NOW), String(resetAt)).toBe("16:00");
      let said = "";
      errors.report(usedUp(errors, { resetAt }), (text) => (said += text), true, NOW);
      expect(said.replace(/\s+/g, " "), String(resetAt)).toContain("Fix: after 16:00, run the same command again.");
    }
  });

  it("keeps the hub's time where the two clocks differ by up to an hour, also once it has passed here", async () => {
    const errors = await there("America/Los_Angeles");
    for (const [now, says] of [
      [END - 24 * HOUR - SLACK, "16:00 tomorrow"],
      [END - 1, "16:00"],
      [END, "16:00"],
      [END + 60_000, "16:00"],
      [END + SLACK, "16:00"],
      [END + SLACK + 1, "16:00 tomorrow"],
    ] as const) {
      expect(errors.restsUntil(usedUp(errors, { resetAt: END }), now), String(now - END)).toBe(says);
    }
  });

  it("names the date where that is neither today nor tomorrow", async () => {
    const errors = await there("UTC");
    expect(errors.restsUntil(usedUp(errors, { resetAt: END + 24 * HOUR }), END - HOUR / 2)).toBe("00:00 on Dec 28");
  });

  it("is no spending limit, which has no time, and no other error", async () => {
    const errors = await there("UTC");
    const limit = usedUp(errors, { quota: "spendingCap", resetAt: END });
    expect(errors.restsUntil(limit, NOW)).toBeNull();
    expect(errors.plainly(limit, NOW)).toEqual({
      what: "The spending limit that you set at Cloudflare is reached.",
      fix: "raise it there, then run the same command again. It goes on from here.",
    });
    expect(errors.restsUntil(new errors.ApiError("router", 503, "internal", "no", true, 1, { resetAt: END }), NOW)).toBeNull();
    expect(errors.restsUntil(new Error("no"), NOW)).toBeNull();
  });
});
