import { describe, expect, it } from "vitest";
import example from "../../../contracts/examples/config/Settings.json";
import type { Settings } from "../src/contract.ts";
import { allowedText, draftFrom, NUMBER_FIELDS, parseValue, patchFrom, rebased, type NumberField } from "../src/state/settings.ts";

const settings = example as unknown as Settings;
const field = (key: string) => NUMBER_FIELDS.find((f) => f.key === key) as NumberField;

describe("settings form (config.md §6, files-api.md §14)", () => {
  it("edits every number that is the owner's to set, and nothing that has its own route or that only a rented server had", () => {
    const keys = NUMBER_FIELDS.map((f) => f.key).sort();
    expect(keys).toEqual(
      ["apiSpendDailyMaxUsd", "awaitingInputMaxS", "historyRetentionDays", "massDeleteMinFiles", "massDeletePercent", "sessionRecentDays", "storageBudgetBytes", "turnMaxDurationS", "webdavLockTimeoutDefaultS"].sort(),
    );
    const d = draftFrom(settings);
    // The hub still says all of these (D-410).
    for (const gone of ["mode", "machineSize", "machineRegion", "machineDailyRunMaxS"]) expect(Object.keys(d)).not.toContain(gone);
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

  it("0 means no limit only for the daily budget; below the minimum is refused", () => {
    expect(parseValue(field("apiSpendDailyMaxUsd"), "0")).toEqual({ value: 0 });
    expect(parseValue(field("apiSpendDailyMaxUsd"), "10001")).toEqual({ error: "Allowed: 0 (no limit) or 1–10000 USD." });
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

  it("what the hub has now takes the place of the old values, but never of what the owner is typing", () => {
    const typed = { ...draftFrom(settings), historyRetentionDays: "7" };
    const elsewhere = { ...settings, historyRetentionDays: 90, sessionRecentDays: 20, pathMode: "rewrite" as const };
    const draft = rebased(typed, settings, elsewhere);
    expect([draft.historyRetentionDays, draft.sessionRecentDays, draft.pathMode]).toEqual(["7", "20", "rewrite"]);
    // Only the owner's own change is sent.
    expect(patchFrom(elsewhere, draft)).toEqual({ patch: { historyRetentionDays: 7 }, errors: {} });
  });

  it("a value that is not a whole number of shown units is shown rounded and never written back", () => {
    const odd = { ...settings, awaitingInputMaxS: 100, storageBudgetBytes: 1500000000 };
    const d = draftFrom(odd);
    expect(d.awaitingInputMaxS).toBe("1.67");
    expect(d.storageBudgetBytes).toBe("1.4");
    expect(patchFrom(odd, d)).toEqual({ patch: {}, errors: {} });
  });
});
