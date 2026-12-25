// Deployment settings (config.md §6), stored in the DO and changed with PATCH /v1/settings.
import { DEFAULT_SESSION_MODE, DEFAULTS, type AgentKind, type Settings, type SettingsPatch } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { isRecord } from "../lib/json.ts";
import type { Db } from "./db.ts";

export function defaultSettings(region: string | null): Settings {
  return {
    mode: "laptop",
    pathMode: "mirror",
    sessionRecentDays: DEFAULTS.sessionRecentDays,
    massDeleteMinFiles: DEFAULTS.massDeleteMinFiles,
    massDeletePercent: DEFAULTS.massDeletePercent,
    historyRetentionDays: DEFAULTS.historyRetentionDays,
    webdavLockTimeoutDefaultS: DEFAULTS.webdavLockTimeoutDefaultS,
    storageBudgetBytes: DEFAULTS.storageBudgetBytes,
    awaitingInputMaxS: DEFAULTS.awaitingInputMaxS,
    turnMaxDurationS: DEFAULTS.turnMaxDurationS,
    machineDailyRunMaxS: DEFAULTS.machineDailyRunMaxS,
    apiSpendDailyMaxUsd: DEFAULTS.apiSpendDailyMaxUsd,
    machineSize: "small",
    machineRegion: region,
    agents: [],
  };
}

type IntRule = { min: number; max: number; zeroAllowed?: boolean };
const INT_RULES: Record<string, IntRule> = {
  sessionRecentDays: { min: 1, max: 365 },
  massDeleteMinFiles: { min: 1, max: 100000 },
  massDeletePercent: { min: 1, max: 100 },
  historyRetentionDays: { min: 1, max: 365 },
  webdavLockTimeoutDefaultS: { min: 1, max: DEFAULTS.webdavLockTimeoutMaxS },
  storageBudgetBytes: { min: 1073741824, max: 1099511627776 },
  awaitingInputMaxS: { min: 60, max: 86400 },
  turnMaxDurationS: { min: 300, max: 86400 },
  machineDailyRunMaxS: { min: 600, max: 86400, zeroAllowed: true },
  apiSpendDailyMaxUsd: { min: 1, max: 10000, zeroAllowed: true },
};

/** The one agent that is always there, and that every device runs, whatever its age. */
export const FIRST_AGENT = "claude";
/** An agent of the person's own file (agent-profiles.md §8): it is there where a device says so, and in no list. */
export const isOwn = (kind: AgentKind): boolean => kind.startsWith("my");
/** Whether sessions of `kind` run at all, as far as the settings say. */
export const isAdded = (kind: AgentKind, added: readonly AgentKind[] | undefined): boolean => kind === FIRST_AGENT || isOwn(kind) || added?.includes(kind) === true;

const invalid = (field: string, reason: string) => new FilesError("invalid_request", `invalid setting ${field}: ${reason}`, { field, reason });

/** Validates a SettingsPatch; unknown fields are ignored (files-api.md §1), those with a route of their own are refused. */
export function parseSettingsPatch(body: unknown, startable: (agent: string) => boolean): SettingsPatch {
  if (!isRecord(body)) throw invalid("body", "not_an_object");
  const patch: Record<string, unknown> = {};
  for (const [field, value] of Object.entries(body)) {
    if (field === "mode" || field === "machineSize" || field === "agents") throw invalid(field, "not_patchable");
    if (field === "pathMode") {
      if (value !== "mirror" && value !== "rewrite") throw invalid(field, "enum");
      patch[field] = value;
    } else if (field === "machineRegion") {
      if (value !== null && (typeof value !== "string" || !/^[a-z0-9-]{1,32}$/.test(value))) throw invalid(field, "format");
      patch[field] = value;
    } else if (field === "olderWork") {
      if (value !== "machines") throw invalid(field, "enum");
      patch[field] = value;
    } else if (field === "newSessionModes") {
      if (!isRecord(value)) throw invalid(field, "type");
      // An agent that `startable` does not name is an unknown field, so these settings, which every welcome carries and no
      // step-up guards, stay small.
      const modes = Object.entries(value).filter(([agent]) => startable(agent));
      if (modes.some(([, mode]) => typeof mode !== "string" || mode.length < 1 || mode.length > 64)) throw invalid(field, "format");
      patch[field] = Object.fromEntries(modes);
    } else if (field in INT_RULES) {
      const rule = INT_RULES[field]!;
      if (typeof value !== "number" || !Number.isSafeInteger(value)) throw invalid(field, "integer");
      const ok = (value >= rule.min && value <= rule.max) || (rule.zeroAllowed === true && value === 0);
      if (!ok) throw invalid(field, "range");
      patch[field] = value;
    }
  }
  return patch as SettingsPatch;
}

/** Marks that a PATCH named storageBudgetBytes, in this version or a later one. */
const BUDGET_SET = "budget_set";

export class SettingsStore {
  private cached: Settings | null = null;

  constructor(
    private readonly db: Db,
    private readonly region: string | null,
    /** The most storageBudgetBytes can be: the room of the hub's own storage while its files are there. */
    private readonly room: () => number = () => Infinity,
  ) {}

  get(): Settings {
    if (this.cached === null) {
      const stored = this.db.getMeta<Partial<Settings>>("settings");
      this.cached = { ...defaultSettings(this.region), ...(stored ?? {}) };
      // modes.md §1 (D-451): an install from before keeps `auto` stored, which reads as `laptop`.
      if (this.cached.mode === "auto") this.cached.mode = "laptop";
      // config.md §6 (D-807): every PATCH stored all settings, so the default from before says nothing about the owner.
      if (this.cached.storageBudgetBytes === DEFAULTS.storageBudgetOldBytes && this.db.getMeta(BUDGET_SET) === null) this.cached.storageBudgetBytes = DEFAULTS.storageBudgetBytes;
    }
    return { ...structuredClone(this.cached), storageBudgetBytes: Math.min(this.cached.storageBudgetBytes, this.room()) };
  }

  update(patch: Partial<Settings>): Settings {
    if ((patch.storageBudgetBytes ?? 0) > this.room()) throw invalid("storageBudgetBytes", "range");
    this.get();
    const current = this.cached!;
    const next = { ...current, ...patch };
    // config.md §6: a patch changes the agents it names, and Claude needs no entry to start in the mode that asks.
    const modes = Object.entries({ ...current.newSessionModes, ...patch.newSessionModes }).filter(([agent, mode]) => (agent !== FIRST_AGENT || mode !== DEFAULT_SESSION_MODE) && isAdded(agent, next.agents));
    if (modes.length > 0) next.newSessionModes = Object.fromEntries(modes);
    else delete next.newSessionModes;
    if (patch.storageBudgetBytes !== undefined) this.db.setMeta(BUDGET_SET, true);
    this.save(next);
    return this.get();
  }

  private save(next: Settings): void {
    this.db.setMeta("settings", next);
    this.cached = next;
  }

  /** The files leave the hub's own storage (config.md §6): what the owner chose for its room is not about the bucket. */
  leftOwn(): void {
    this.get();
    const { olderWork: _, ...next } = this.cached!;
    this.db.deleteMeta(BUDGET_SET);
    this.save({ ...next, storageBudgetBytes: DEFAULTS.storageBudgetBytes });
  }

  /** Forgets the cache (after a rolled-back transaction). */
  reset(): void {
    this.cached = null;
  }
}
