import { D, type PathMode, type Settings, type SettingsPatch, type StorageStatus } from "../contract.ts";
import { app } from "./app.ts";
import { keepsAll } from "./hubRoom.ts";
import { hasList } from "./list.ts";
import { onFirstScreen, withSessions } from "./side.ts";

// The settings of the hub that its owner edits (config.md §6, files-api.md §14). `mode` has its own route, and
// `newSessionModes` (D-377) and `olderWork` (D-809) are saved by themselves. What only a rented server had is not here,
// whatever the hub still says of it: its size, its region, its hours a day (D-410). Nor is how old a session is that
// goes to a server: every session is in the hub (D-877).

export type NumberKey = Exclude<keyof SettingsPatch, "pathMode" | "machineRegion" | "newSessionModes" | "olderWork" | "machineDailyRunMaxS" | "sessionRecentDays">;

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
  /** One digit after the point is allowed. */
  tenths?: boolean;
}

/** As Cloudflare counts what is stored; the least a hub takes is a little more than one (config.md §6). */
const GB = 1e9;
const FULL = "When it is full, the rest waits on your machines.";
/** What a GB of R2 costs a month past the free 10. */
const R2_GB_MONTH = `$${D.r2GbMonthMicrodollars / 1e6}`;

const HISTORY: NumberField = { key: "historyRetentionDays", label: "Keep file history", unit: "days", scale: 1, min: 1, max: 365, hint: "How long you can bring back an earlier version or a deleted file." };
const STORAGE: NumberField = { key: "storageBudgetBytes", label: "Storage limit", unit: "GB", scale: GB, min: 2 * GB, max: 1099 * GB, tenths: true, hint: FULL };

/** What the hub keeps, and how much: on its own page. */
export const KEEP_FIELDS: NumberField[] = [HISTORY, STORAGE];

/** The same for this hub: its own storage has an end, and past the free part of R2 a GB has a price. `typed` is what stands in the box. */
export function keepFields(storage: Pick<Partial<StorageStatus>, "kind"> | undefined, typed?: string): NumberField[] {
  if (keepsAll(storage)) return [HISTORY, { ...STORAGE, max: D.doRoomBytes }];
  const costs = storage?.kind === "r2" && typed !== undefined && numberOf(typed) * GB > D.storageBudgetBytes;
  return [HISTORY, costs ? { ...STORAGE, hint: `R2 is free up to 10 GB. After that, 1 GB more costs ${R2_GB_MONTH} a month.` } : STORAGE];
}

/** What an API key on a server may cost a day: one row under the machines. */
export const LIMIT_FIELDS: NumberField[] = [{ key: "apiSpendDailyMaxUsd", label: "API spend", unit: "USD", scale: 1, min: 1, max: 10000, zeroIsNoLimit: true, hint: "Counts only what an API key pays for." }];

/** About the replies of our own sessions. */
const REPLY_FIELDS: NumberField[] = [
  { key: "awaitingInputMaxS", label: "Wait for an answer", unit: "minutes", scale: 60, min: 60, max: 86400, hint: "A question or a request that nobody answers is cancelled after this." },
  { key: "turnMaxDurationS", label: "Longest reply on a server", unit: "minutes", scale: 60, min: 300, max: 86400, hint: "A reply that runs longer is stopped." },
];

/** The place where a big delete waits has another name on each side of the page. */
const bigDeletes = (where: string): NumberField => ({ key: "massDeleteMinFiles", label: "Big deletes: files", unit: "files", scale: 1, min: 1, max: 100000, hint: `A delete of more files than this, and of more than the share below, waits for you ${where}.` });

/** All that works by itself. What the owner sees of it: advancedFields(). */
export const ADVANCED_FIELDS: NumberField[] = [
  ...REPLY_FIELDS,
  bigDeletes("on Home"),
  { key: "massDeletePercent", label: "Big deletes: share", unit: "%", scale: 1, min: 1, max: 100, hint: "Of all files in the folder." },
  { key: "webdavLockTimeoutDefaultS", label: "File app lock", unit: "seconds", scale: 1, min: 1, max: D.webdavLockTimeoutMaxS, hint: "How long a file app keeps a file to itself when it does not say." },
];

/**
 * What works by itself, as the page shows it: an owner who changed one can see it, and set it back. With a list of machines a
 * device holds a big delete by its own numbers, and the hub's can only make them stricter: a field here would promise more.
 */
export const advancedFields = (): NumberField[] =>
  ADVANCED_FIELDS.filter((f) => (withSessions() || !REPLY_FIELDS.includes(f)) && !(f.key.startsWith("massDelete") && hasList(app.get().status))).map((f) => (f.key === "massDeleteMinFiles" ? bigDeletes(onFirstScreen()) : f));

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

/** A phone's keyboard has the point of its own language: "3,5" is 3.5. */
const numberOf = (text: string): number => Number(text.trim().replace(",", "."));

/** Parses shown units, a whole number of them or tenths, back to contract units, within config.md §6. */
export function parseValue(f: NumberField, text: string): { value: number } | { error: string } {
  if (!(f.tenths ? /^\d+([.,]\d)?$/ : /^\d+$/).test(text.trim())) return { error: `Enter a ${f.tenths ? "number like 3 or 3.5" : "whole number"}: ${allowedText(f)}.` };
  const value = Math.round(numberOf(text) * f.scale);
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
 * a value shown rounded is never written back. `storage`: where this hub has its files, for what the limit may be.
 */
export function patchFrom(s: Settings, draft: SettingsDraft, storage?: Pick<Partial<StorageStatus>, "kind">): { patch: SettingsPatch; errors: DraftErrors } {
  const base = draftFrom(s);
  const patch: SettingsPatch = {};
  const errors: DraftErrors = {};
  if (draft.pathMode !== base.pathMode) patch.pathMode = draft.pathMode;
  for (const f of [...keepFields(storage), ...LIMIT_FIELDS, ...ADVANCED_FIELDS]) {
    if (draft[f.key].trim() === base[f.key]) continue;
    const r = parseValue(f, draft[f.key]);
    if ("error" in r) errors[f.key] = r.error;
    else if (r.value !== s[f.key]) patch[f.key] = r.value;
  }
  return { patch, errors };
}
