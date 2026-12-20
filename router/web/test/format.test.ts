import { describe, expect, it, vi } from "vitest";
import { DOT, formatDateTime, oneLine } from "../src/lib/format.ts";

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
