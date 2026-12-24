import { D, type PathMode, type Settings, type SettingsPatch } from "../contract.ts";

// The settings of the hub that its owner edits (config.md §6, files-api.md §14). `mode` has its own route, and
// `newSessionModes` is saved by itself (D-377). What only a rented server had is not here, whatever the hub still says of
// it: its size, its region, its hours a day (D-410).

export type NumberKey = Exclude<keyof SettingsPatch, "pathMode" | "machineRegion" | "newSessionModes" | "machineDailyRunMaxS">;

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

/** What the hub keeps, and how much: on its own page. */
export const KEEP_FIELDS: NumberField[] = [
  { key: "historyRetentionDays", label: "Keep file history", unit: "days", scale: 1, min: 1, max: 365, hint: "How long you can bring back an earlier version or a deleted file." },
  // The app counts a GB as 1024 MB everywhere (lib/format.ts).
  { key: "storageBudgetBytes", label: "Storage limit", unit: "GB", scale: GIB, min: GIB, max: 1024 * GIB, hint: "When it is full, only your computers can add files." },
];

/** What an API key on a server may cost a day: one row under the machines. */
export const LIMIT_FIELDS: NumberField[] = [{ key: "apiSpendDailyMaxUsd", label: "API spend", unit: "USD", scale: 1, min: 1, max: 10000, zeroIsNoLimit: true, hint: "Counts only what an API key pays for." }];

/** What works by itself: an owner who changed one can see it, and set it back. */
export const ADVANCED_FIELDS: NumberField[] = [
  { key: "sessionRecentDays", label: "Sessions that sync", unit: "days", scale: 1, min: 1, max: 365, hint: "Sessions used this recently are kept on every machine." },
  { key: "awaitingInputMaxS", label: "Wait for an answer", unit: "minutes", scale: 60, min: 60, max: 86400, hint: "A question or a request that nobody answers is cancelled after this." },
  { key: "turnMaxDurationS", label: "Longest reply on a server", unit: "minutes", scale: 60, min: 300, max: 86400, hint: "A reply that runs longer is stopped." },
  { key: "massDeleteMinFiles", label: "Big deletes: files", unit: "files", scale: 1, min: 1, max: 100000, hint: "A delete of more files than this, and of more than the share below, waits for you on Home." },
  { key: "massDeletePercent", label: "Big deletes: share", unit: "%", scale: 1, min: 1, max: 100, hint: "Of all files in the folder." },
  { key: "webdavLockTimeoutDefaultS", label: "File app lock", unit: "seconds", scale: 1, min: 1, max: D.webdavLockTimeoutMaxS, hint: "How long a file app keeps a file to itself when it does not say." },
];

export const NUMBER_FIELDS: NumberField[] = [...KEEP_FIELDS, ...LIMIT_FIELDS, ...ADVANCED_FIELDS];

export type SettingsDraft = Record<NumberKey, string> & { pathMode: PathMode };
export type DraftKey = keyof SettingsDraft;
export type DraftErrors = Partial<Record<DraftKey, string>>;

const withUnit = (n: number, unit: string) => (unit === "%" ? `${n}%` : `${n} ${unit}`);

/** The allowed values in the shown unit, e.g. "0 (no limit) or 1–10000 USD". */
export function allowedText(f: NumberField): string {
  const range = `${f.min / f.scale}–${withUnit(f.max / f.scale, f.unit)}`;
  return f.zeroIsNoLimit ? `0 (no limit) or ${range}` : range;
}

/** A contract value in the shown unit; a value that is not a whole number of units keeps two decimals. */
export function shownValue(f: NumberField, raw: number): string {
  const v = raw / f.scale;
  return Number.isInteger(v) ? String(v) : String(Math.round(v * 100) / 100);
}

/** Parses shown units, a whole number of them, back to contract units, within config.md §6. */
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

/** The hub has other settings now (saved elsewhere, too): what the owner has not touched follows, what he typed stays. */
export function rebased(draft: SettingsDraft, from: Settings, to: Settings): SettingsDraft {
  const [was, is] = [draftFrom(from), draftFrom(to)];
  return Object.fromEntries(Object.entries(draft).map(([k, v]) => [k, v === was[k as DraftKey] ? is[k as DraftKey] : v])) as SettingsDraft;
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
