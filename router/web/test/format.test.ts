import { afterEach, describe, expect, it, vi } from "vitest";
import { D } from "../src/contract.ts";
import { DOT, formatDateTime, freeDayWords, oneLine, relativeTime } from "../src/lib/format.ts";

// Dates on the file screens and under More: short, the month as a word, no seconds, and the time kept with its AM or
// PM so that a phone's line never ends inside it.

const nbsp = String.fromCharCode(160);

describe("formatDateTime", () => {
  it("names the month in a word and leaves the seconds out", () => {
    // Local time, as the page shows it.
    expect(formatDateTime(new Date(2026, 11, 16, 6, 24, 1).getTime(), "en-US")).toBe(`Dec${nbsp}16, 2026, 6:24${nbsp}AM`);
    expect(formatDateTime(new Date(2026, 6, 4, 18, 5, 59).getTime(), "en-US")).toBe(`Jul${nbsp}4, 2026, 6:05${nbsp}PM`);
  });

  it("joins the time and its AM or PM, and the month and its day, with no-break spaces only", () => {
    const text = formatDateTime(new Date(2026, 11, 20, 10, 59, 43).getTime(), "en-US");
    expect(text).not.toMatch(/:\d\d:\d\d/);
    expect(text).toMatch(new RegExp(`^Dec${nbsp}20, 2026, 10:59${nbsp}AM$`));
    // A line can break only after a comma.
    expect(text.split(" ")).toEqual([`Dec${nbsp}20,`, "2026,", `10:59${nbsp}AM`]);
  });

  it("keeps Safari's \"at\" with the time, so that a line never ends with it", () => {
    // Safari's words for the same date and time; this engine says "Dec 16, 2026, 6:30 AM".
    const said = vi.spyOn(Date.prototype, "toLocaleString").mockReturnValue("Dec 16, 2026 at 6:30 AM");
    try {
      const text = formatDateTime(new Date(2026, 11, 16, 6, 30).getTime(), "en-US");
      expect(text).toBe(`Dec${nbsp}16, 2026 at${nbsp}6:30${nbsp}AM`);
      // A line can break before "at", not after it.
      expect(text.split(" ")).toEqual([`Dec${nbsp}16,`, "2026", `at${nbsp}6:30${nbsp}AM`]);
    } finally {
      said.mockRestore();
    }
  });

  it("joins a middle dot to the word before it", () => {
    expect(`used 4 d ago${DOT}synced`.split(" ")).toEqual(["used", "4", "d", `ago${nbsp}·`, "synced"]);
  });

  it("keeps a short part of a line on one line", () => {
    expect(`added today${DOT}${oneLine("used 4 d ago")}${DOT}synced`.split(" ")).toEqual(["added", `today${nbsp}·`, `used${nbsp}4${nbsp}d${nbsp}ago${nbsp}·`, "synced"]);
  });

  it("says nothing it does not know", () => {
    expect(formatDateTime(null)).toBe("–");
    expect(formatDateTime(undefined)).toBe("–");
  });
});

// The end of a used-up free day, as three places of the app say it: by the reader's own clock, and with its day where that
// is another one.
describe("freeDayWords", () => {
  const HOUR = 3_600_000;
  const SLACK = D.restsClockSlackMs;
  /** December 27, 2026, 01:00 UTC: this free day ends in 23 hours. */
  const NOW = Date.UTC(2026, 11, 27, 1);
  const END = Date.UTC(2026, 11, 28);
  const { TZ } = process.env;
  afterEach(() => {
    process.env.TZ = TZ;
  });
  const there = (zone: string, resetAt: unknown, now: number) => {
    process.env.TZ = zone;
    return freeDayWords(resetAt, now, "en-US").replaceAll(nbsp, " ");
  };

  it.each([
    ["America/Los_Angeles", NOW, "tomorrow at 4:00 PM"], // five in the afternoon there: 4:00 PM alone has passed
    ["America/Los_Angeles", END - HOUR, "at 4:00 PM"],
    ["Pacific/Auckland", NOW, "tomorrow at 1:00 PM"], // two in the afternoon
    ["Pacific/Auckland", END - HOUR, "at 1:00 PM"],
    ["Asia/Kolkata", END - 6 * HOUR, "tomorrow at 5:30 AM"],
    ["UTC", NOW, "tomorrow at 12:00 AM"],
    // The day on which the clocks go back has 25 hours.
    ["America/New_York", Date.UTC(2026, 10, 1, 12), "at 7:00 PM"],
  ])("in %s at %i is %s, with the hub's word for it and without one", (zone, now, says) => {
    const end = (Math.floor(now / (24 * HOUR)) + 1) * 24 * HOUR;
    expect([there(zone, end, now), there(zone, undefined, now)]).toEqual([says, says]);
  });

  it("counts a time that cannot be the end of a day as none", () => {
    for (const resetAt of [0, -1, null, undefined, "soon", Number.NaN, 1e300, Number.POSITIVE_INFINITY, NOW - SLACK - 1, NOW + 24 * HOUR + SLACK + 1]) {
      expect(there("America/Los_Angeles", resetAt, NOW), String(resetAt)).toBe("tomorrow at 4:00 PM");
    }
  });

  it("keeps the hub's time where the two clocks differ by up to an hour, also once it has passed here", () => {
    expect(there("America/Los_Angeles", NOW - HOUR / 6, NOW)).toBe("at 4:50 PM");
    expect(there("America/Los_Angeles", NOW - SLACK, NOW)).toBe("at 4:00 PM");
    // Neither today nor tomorrow: with the date.
    expect(there("UTC", Date.UTC(2026, 11, 28, 0, 30), Date.UTC(2026, 11, 26, 23, 45))).toBe("Dec 28 at 12:30 AM");
    expect(there("UTC", Date.UTC(2026, 11, 26, 23, 55), Date.UTC(2026, 11, 27, 0, 5))).toBe("Dec 26 at 11:55 PM");
  });
});

it("a time that is nearly an hour ago is an hour ago, and never 60 minutes", () => {
  const at = Date.UTC(2026, 11, 27, 12);
  const ago = (s: number) => relativeTime(at - s * 1000, at);
  expect([44, 45, 3569, 3570, 3600, 5400].map(ago)).toEqual(["just now", "1 min ago", "59 min ago", "1 h ago", "1 h ago", "2 h ago"]);
});
