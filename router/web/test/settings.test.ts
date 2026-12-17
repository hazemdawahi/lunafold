import { describe, expect, it } from "vitest";
import example from "../../../contracts/examples/config/Settings.json";
import type { Settings } from "../src/contract.ts";
import { allowedText, draftFrom, NUMBER_FIELDS, parseValue, patchFrom, type NumberField } from "../src/state/settings.ts";

const settings = example as unknown as Settings;
const field = (key: string) => NUMBER_FIELDS.find((f) => f.key === key) as NumberField;

describe("settings form (config.md §6, files-api.md §14)", () => {
  it("edits every patchable number and nothing that is not patchable", () => {
    const keys = NUMBER_FIELDS.map((f) => f.key).sort();
    expect(keys).toEqual(
      ["apiSpendDailyMaxUsd", "awaitingInputMaxS", "historyRetentionDays", "machineDailyRunMaxS", "massDeleteMinFiles", "massDeletePercent", "sessionRecentDays", "storageBudgetBytes", "turnMaxDurationS", "webdavLockTimeoutDefaultS"].sort(),
    );
    const d = draftFrom(settings);
    expect(Object.keys(d)).not.toContain("mode");
    expect(Object.keys(d)).not.toContain("machineSize");
  });

  it("an untouched form sends nothing", () => {
    expect(patchFrom(settings, draftFrom(settings))).toEqual({ patch: {}, errors: {} });
  });

  it("sends only the changed fields, in contract units", () => {
    const d = { ...draftFrom(settings), awaitingInputMaxS: "90", storageBudgetBytes: "200", pathMode: "rewrite" as const };
    expect(patchFrom(settings, d)).toEqual({ patch: { awaitingInputMaxS: 5400, storageBudgetBytes: 200 * 1073741824, pathMode: "rewrite" }, errors: {} });
  });

  it("accepts the edges of each range and refuses one past them", () => {
    for (const f of NUMBER_FIELDS) {
      expect(parseValue(f, String(f.min / f.scale))).toEqual({ value: f.min });
      expect(parseValue(f, String(f.max / f.scale))).toEqual({ value: f.max });
      expect(parseValue(f, String(f.max / f.scale + 1))).toHaveProperty("error");
      if (f.min / f.scale > 1) expect(parseValue(f, String(f.min / f.scale - 1))).toHaveProperty("error");
    }
  });

  it("0 means no limit only for the daily budgets; below the minimum is refused", () => {
    expect(parseValue(field("machineDailyRunMaxS"), "0")).toEqual({ value: 0 });
    expect(parseValue(field("apiSpendDailyMaxUsd"), "0")).toEqual({ value: 0 });
    expect(parseValue(field("machineDailyRunMaxS"), "9")).toEqual({ error: "Allowed: 0 (no limit) or 10–1440 minutes." });
    expect(parseValue(field("sessionRecentDays"), "0")).toEqual({ error: "Allowed: 1–365 days." });
    expect(parseValue(field("massDeletePercent"), "101")).toEqual({ error: "Allowed: 1–100%." });
    expect(allowedText(field("webdavLockTimeoutDefaultS"))).toBe("1–3600 seconds");
  });

  it("refuses text, decimals, signs and empty input instead of rounding them", () => {
    const f = field("turnMaxDurationS");
    for (const bad of ["", " ", "abc", "1.5", "-10", "+10", "1e3", "0x10"]) expect(parseValue(f, bad)).toHaveProperty("error");
    const d = { ...draftFrom(settings), turnMaxDurationS: "12.5" };
    const r = patchFrom(settings, d);
    expect(r.patch).toEqual({});
    expect(r.errors.turnMaxDurationS).toMatch(/whole number/);
  });

  it("a value that is not a whole number of shown units is shown rounded and never written back", () => {
    const odd = { ...settings, awaitingInputMaxS: 100, storageBudgetBytes: 1500000000 };
    const d = draftFrom(odd);
    expect(d.awaitingInputMaxS).toBe("1.67");
    expect(d.storageBudgetBytes).toBe("1.4");
    expect(patchFrom(odd, d)).toEqual({ patch: {}, errors: {} });
  });
});
