import { D, type PathMode, type Settings, type SettingsPatch } from "../contract.ts";

// Owner-editable deployment settings (config.md §6, files-api.md §14). `mode` has its own route, `machineSize` changes
// through resize, `machineRegion` is informational and `newSessionModes` is saved by itself (D-377), so the form edits
// the rest.

export type NumberKey = Exclude<keyof SettingsPatch, "pathMode" | "machineRegion" | "newSessionModes">;

export interface NumberField {
  key: NumberKey;
  label: string;
  hint: string;
  unit: string;
  /** Contract units per shown unit: 60 shows seconds as minutes. */
  scale: number;
  /** Allowed range in contract units (config.md §6). */
  min: number;
  max: number;
  /** 0 means no limit and is allowed besides min–max. */
  zeroIsNoLimit?: boolean;
}

const GIB = 1073741824;

export const SETTING_GROUPS: Array<{ title: string; fields: NumberField[] }> = [
  {
    title: "Sessions",
    fields: [
      { key: "sessionRecentDays", label: "Recent sessions", unit: "days", scale: 1, min: 1, max: 365, hint: "Sessions active this recently sync to your devices." },
      { key: "awaitingInputMaxS", label: "Wait for an answer", unit: "minutes", scale: 60, min: 60, max: 86400, hint: "An unanswered approval or question is cancelled after this." },
      { key: "turnMaxDurationS", label: "Longest cloud turn", unit: "minutes", scale: 60, min: 300, max: 86400, hint: "A cloud turn running longer is cancelled." },
    ],
  },
  {
    title: "Daily cloud budget",
    fields: [
      { key: "machineDailyRunMaxS", label: "Machine run time", unit: "minutes", scale: 60, min: 600, max: 86400, zeroIsNoLimit: true, hint: "Per UTC day; cloud sessions pause when it is used up." },
      { key: "apiSpendDailyMaxUsd", label: "API spend", unit: "USD", scale: 1, min: 1, max: 10000, zeroIsNoLimit: true, hint: "Per UTC day, only for API key billing." },
    ],
  },
  {
    title: "Files",
    fields: [
      { key: "historyRetentionDays", label: "Keep file history", unit: "days", scale: 1, min: 1, max: 365, hint: "Earlier versions and deleted files stay restorable this long." },
      { key: "massDeleteMinFiles", label: "Mass delete guard: files", unit: "files", scale: 1, min: 1, max: 100000, hint: "A delete of more files than this, and more than the share below, waits for your confirmation." },
      { key: "massDeletePercent", label: "Mass delete guard: share", unit: "%", scale: 1, min: 1, max: 100, hint: "Of all files in the space." },
      { key: "webdavLockTimeoutDefaultS", label: "File app lock time", unit: "seconds", scale: 1, min: 1, max: D.webdavLockTimeoutMaxS, hint: "When a file app locks a file without asking for a time." },
      { key: "storageBudgetBytes", label: "Storage budget", unit: "GiB", scale: GIB, min: GIB, max: 1024 * GIB, hint: "Above it, new files from anything but your laptop are refused." },
    ],
  },
];

export const NUMBER_FIELDS: NumberField[] = SETTING_GROUPS.flatMap((g) => g.fields);

export type SettingsDraft = Record<NumberKey, string> & { pathMode: PathMode };
export type DraftKey = keyof SettingsDraft;
export type DraftErrors = Partial<Record<DraftKey, string>>;

const withUnit = (n: number, unit: string) => (unit === "%" ? `${n}%` : `${n} ${unit}`);

/** The allowed values in the shown unit, e.g. "0 (no limit) or 10–1440 minutes". */
export function allowedText(f: NumberField): string {
  const range = `${f.min / f.scale}–${withUnit(f.max / f.scale, f.unit)}`;
  return f.zeroIsNoLimit ? `0 (no limit) or ${range}` : range;
}

/** A contract value in the shown unit; a value that is not a whole number of units keeps two decimals. */
export function shownValue(f: NumberField, raw: number): string {
  const v = raw / f.scale;
  return Number.isInteger(v) ? String(v) : String(Math.round(v * 100) / 100);
}

/** Parses a whole number of shown units back to contract units, within config.md §6. */
export function parseValue(f: NumberField, text: string): { value: number } | { error: string } {
  const t = text.trim();
  if (!/^\d+$/.test(t)) return { error: `Enter a whole number: ${allowedText(f)}.` };
  const value = Number(t) * f.scale;
  if ((value === 0 && f.zeroIsNoLimit) || (value >= f.min && value <= f.max)) return { value };
  return { error: `Allowed: ${allowedText(f)}.` };
}

export function draftFrom(s: Settings): SettingsDraft {
  const d = { pathMode: s.pathMode } as SettingsDraft;
  for (const f of NUMBER_FIELDS) d[f.key] = shownValue(f, s[f.key]);
  return d;
}

/**
 * The PATCH body for what the owner changed. Only fields whose text differs from the router's value are sent, so
 * a value shown rounded is never written back.
 */
export function patchFrom(s: Settings, draft: SettingsDraft): { patch: SettingsPatch; errors: DraftErrors } {
  const base = draftFrom(s);
  const patch: SettingsPatch = {};
  const errors: DraftErrors = {};
  if (draft.pathMode !== base.pathMode) patch.pathMode = draft.pathMode;
  for (const f of NUMBER_FIELDS) {
    if (draft[f.key].trim() === base[f.key]) continue;
    const r = parseValue(f, draft[f.key]);
    if ("error" in r) errors[f.key] = r.error;
    else if (r.value !== s[f.key]) patch[f.key] = r.value;
  }
  return { patch, errors };
}
