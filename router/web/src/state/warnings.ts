import { useMemo } from "react";
import type { DeploymentStatus, JsonObject, StorageStatus, Warning, WarningCode } from "../contract.ts";
import { app } from "./app.ts";
import { bucketRefuses } from "./hubRoom.ts";
import { machinesOf, type Machine } from "./machines.ts";
import type { SessionMap } from "./sessions.ts";
import { useStore } from "./store.ts";

// Every warning of the hub has one place in the app and words of its own (contracts/DECISIONS.md D-414). This is the
// table of the places, by code; warningWords.ts has the words, by code too, and loads with the screens that show them. A
// new code does not compile before someone gives it both. What the owner must act on is on Home and in the one count;
// the rest is a line where it belongs: on a machine, on the hub's card, in a folder, in a project, in Settings.

export type WarningPlace =
  | { at: "needs" }
  /** A line on the machine's card and page, or in the page's group "Agents and tools". */
  | { at: "machine"; id: string; group: "line" | "tools" }
  | { at: "hub" }
  | { at: "folder"; ns: string; path: string }
  /** The project that holds the path; Projects itself where none does. */
  | { at: "project"; ns: string; path: string }
  /** The session itself, or the sheet that moves it to another machine. */
  | { at: "session"; id: string; part: "screen" | "machine_sheet" }
  | { at: "settings"; page: "file-apps" | "browsers" };

export interface WarningContext {
  machines: readonly Machine[];
  sessions: SessionMap;
  spaces: ReadonlyArray<{ spaceId: string; name: string }>;
  storage?: StorageStatus;
  now: number;
}

/** A warning with what its place and its words are made from. */
export interface SeenWarning {
  w: Warning;
  d: JsonObject;
  ctx: WarningContext;
  /** The machine it is about, by name. */
  on: string;
  /** The machine itself; null where the hub names none. */
  at: Machine | null;
}

type Place = (s: SeenWarning) => WarningPlace;

export const str = (v: unknown): string | null => (typeof v === "string" && v ? v : null);

/** The device a warning is about: the one that sent it, or the one the hub names in its details. */
const deviceId = ({ w, d }: Pick<SeenWarning, "w" | "d">) => w.deviceId ?? str(d.deviceId);
const machineIn = (s: Pick<SeenWarning, "w" | "d" | "ctx">) => s.ctx.machines.find((m) => m.device !== null && m.device.deviceId === deviceId(s));

const needs: Place = () => ({ at: "needs" });
const machine =
  (group: "line" | "tools" = "line"): Place =>
  (s) => {
    // One that names no device is about the server where there is one. With several nobody knows which one is meant.
    const servers = s.ctx.machines.filter((m) => m.server !== null);
    const at = deviceId(s) !== null ? machineIn(s) : servers.length === 1 ? servers[0] : undefined;
    return at ? { at: "machine", id: at.id, group } : { at: "hub" };
  };

/** The space of a warning, while the hub still has it. */
export function spaceOf({ d, ctx }: SeenWarning): string | null {
  const ns = str(d.spaceId) ?? str(d.namespace) ?? (ctx.spaces.length === 1 ? ctx.spaces[0]!.spaceId : null);
  return ns && ctx.spaces.some((s) => s.spaceId === ns) ? ns : null;
}

/** The folder of a project from a path into its `.git`. */
export const gitFolder = (path: string | null) => (path ? path.replace(/\/\.git(\/.*)?$/, "") : null);
/** The server runs another image than the one setup recorded: the one security event that asks for something. */
export const imageMismatch = (s: SeenWarning) => s.d.event === "machine_image_mismatch";
export const diskFull = (s: SeenWarning) => s.d.rule === "disk_full";
/** Changes that a machine did not take over; the two other reasons only say what it did (state.md §18.13). */
export const notUsed = (s: SeenWarning) => s.w.code === "change_not_used" && s.d.reason !== "replaced" && s.d.reason !== "not_compared";

/** A place that is gone (a session, a folder of a space that went) falls back to the machine, and that to the hub. */
const project: Place = (s) => {
  const ns = spaceOf(s);
  const path = gitFolder(str(s.d.path));
  return ns && path !== null ? { at: "project", ns, path } : machine()(s);
};
const session =
  (part: "screen" | "machine_sheet"): Place =>
  (s) => {
    const id = str(s.d.sessionId);
    return id && s.ctx.sessions[id] ? { at: "session", id, part } : machine()(s);
  };

export const WARNING_PLACES: Record<WarningCode, Place> = {
  settings_contains_secret: needs,
  project_file_contains_secret: needs,
  multiple_credentials: needs,
  lease_lost_edits: needs,
  agent_auth_failed: needs,
  protected_change_pending: needs,
  auth_failures_high: needs,
  app_password_exposed: needs,
  unsafe_path: (s) => (diskFull(s) ? needs(s) : machine()(s)),
  change_not_used: (s) => (notUsed(s) ? needs(s) : machine()(s)),
  security_event: (s) => (imageMismatch(s) ? needs(s) : { at: "settings", page: "browsers" }),

  git_locked: machine(),
  duplicate_instance: machine(),
  hooks_disabled: machine(),
  machine_setup_failed: machine(),
  machine_setup_slow: machine(),
  invalid_name: machine(),
  trees_not_persistent: machine(),
  start_key_failed: machine(),
  values_not_written: machine(),
  stays_on_server: machine(),

  config_files_skipped: machine("tools"),
  setup_held: machine("tools"),
  setup_conflict: machine("tools"),
  claude_version_skew: machine("tools"),
  agent_token_expiring: machine("tools"),
  agent_login_expiring: machine("tools"),
  api_key_billing: machine("tools"),
  mirror_unavailable: machine("tools"),
  tool_install_failed: machine("tools"),

  // Its payment is his to look at; any other failure the hub goes on trying by itself.
  cleanup_failing: ({ w, ctx }) => ({ at: bucketRefuses(w, ctx.storage) ? "needs" : "hub" }),
  // A free day that ends and a share that is used need nothing from him: the hub paces itself, and Home's card asks when
  // work waits for room (hubRoom.ts).
  free_plan_quota: () => ({ at: "hub" }),
  storage_over_budget: (s) => ({ at: s.d.limitName === "doStorage" ? "needs" : "hub" }),

  delete_kept: (s) => {
    const ns = spaceOf(s);
    const path = str(s.d.path);
    return ns && path ? { at: "folder", ns, path } : machine()(s);
  },
  conflict_branch: (s) => (str(s.d.sessionId) ? session("screen")(s) : project(s)),
  gitdir_outside_space: project,
  // Of a whole linked folder: over its projects.
  projects_too_many: (s) => {
    const ns = spaceOf(s);
    return ns ? { at: "project", ns, path: "" } : { at: "hub" };
  },
  session_large: session("machine_sheet"),
  bic_blocked: () => ({ at: "settings", page: "file-apps" }),
};

export interface PlacedWarning {
  key: string;
  warning: Warning;
  place: WarningPlace;
  seen: SeenWarning;
}

/** The hub's warnings, and what the agents on each machine report about themselves: codes without a message. */
function allWarnings(status: Pick<DeploymentStatus, "warnings" | "devices">): Warning[] {
  const out = [...status.warnings];
  for (const d of status.devices) {
    if (d.revokedAt !== null) continue;
    for (const a of d.agents) {
      for (const code of a.warnings ?? []) {
        if (!out.some((w) => w.code === code && w.deviceId === d.deviceId)) out.push({ code, message: "", details: { agent: a.agent, loginExpiresAt: a.loginExpiresAt }, deviceId: d.deviceId });
      }
    }
  }
  return out;
}

/** Every warning with its one place. None is lost: what has no place of its own is on the hub's page. */
export function placeWarnings(status: Pick<DeploymentStatus, "warnings" | "devices" | "spaces" | "storage"> | null, ctx: Omit<WarningContext, "spaces" | "storage">): PlacedWarning[] {
  if (!status) return [];
  const all: WarningContext = { ...ctx, spaces: status.spaces, storage: status.storage };
  const seen = new Map<string, number>();
  return allWarnings(status).map((w) => {
    const about = { w, d: w.details ?? {}, ctx: all };
    const at = machineIn(about);
    const s: SeenWarning = { ...about, on: at?.name ?? "a machine", at: at ?? null };
    const place = (WARNING_PLACES as Record<string, Place | undefined>)[w.code] ?? machine();
    // Two of one code differ by their machine and by what they name; equal ones are counted, so a key is never twice there.
    const name = [w.code, w.deviceId ?? "", str(s.d.spaceId) ?? "", str(s.d.path) ?? str(s.d.sessionId) ?? str(s.d.name) ?? str(s.d.limitName) ?? ""].join(":");
    const n = (seen.get(name) ?? 0) + 1;
    seen.set(name, n);
    return { key: n > 1 ? `${name}:${n}` : name, warning: w, place: place(s), seen: s };
  });
}

/** The placed warnings of the app's state; a screen takes those of its own place. */
export function usePlacedWarnings(now: number): PlacedWarning[] {
  const status = useStore(app, (s) => s.status);
  const sessions = useStore(app, (s) => s.sessions);
  return useMemo(() => placeWarnings(status, { machines: machinesOf(status, sessions), sessions, now }), [status, sessions, now]);
}
