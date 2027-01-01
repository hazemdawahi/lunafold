// What sleeps in this version (launch.md): built, tested, and behind no door. The router and setup ask `awakeIn`, the page
// `DeploymentStatus.awake`; app/internal/contract/launch.go is the same for the program.
import type { Capability, ErrorCode, JsonObject, MessageType, SettingsPatch } from "./index.ts";

/** launch.md §1. */
export const SLEEPING = [
  "sessions", "agent_state", "power", "ports", "file_apps", "page_files", "push", "ready", "gpu_driver", "copies", "fly", "budgets",
] as const;
export type SleepingFeature = (typeof SLEEPING)[number];
/** Whether a feature of launch.md §1 is awake here. */
export type Awake = (feature: SleepingFeature) => boolean;

/**
 * Reads the two variables of a test (launch.md §2); without them everything sleeps. Setup calls it only with
 * `LUNAFOLD_TEST_HOOKS=1`. `all` does not wake `sessions`, which has a variable of its own.
 */
export function awakeIn(env: { LUNAFOLD_SESSIONS?: string | undefined; LUNAFOLD_AWAKE?: string | undefined }): Awake {
  const names = (env.LUNAFOLD_AWAKE ?? "").split(",");
  return (feature) => (feature === "sessions" ? env.LUNAFOLD_SESSIONS === "on" : names.includes("all") || names.includes(feature));
}

/** What a person reads (launch.md §3). */
export const NOT_IN_THIS_VERSION = "Not in this version.";
/** The refusal of launch.md §3, for the error type of each part. */
export const asleep = (feature: SleepingFeature): { code: ErrorCode; message: string; details: JsonObject } => ({
  code: "not_supported",
  message: NOT_IN_THIS_VERSION,
  details: { reason: "not_in_this_version", feature },
});

/** launch.md §4. A message that is not here is in this version. */
export const SLEEPING_MESSAGES: Readonly<Partial<Record<MessageType, SleepingFeature>>> = {
  "session.create": "sessions",
  "lease.granted": "sessions",
  "session.prompt": "sessions",
  "session.set_mode": "sessions",
  "session.permission_response": "sessions",
  "session.elicitation_response": "sessions",
  "session.cancel": "sessions",
  "agent.sign_in": "sessions",
  "agent.sign_in_cancel": "sessions",
  "session.events": "sessions",
  "session.ephemeral": "sessions",
  "session.create_failed": "sessions",
  "session.trust_needed": "sessions",
  "session.subscribe": "sessions",
  "session.changed": "sessions",
  "lease.request": "agent_state",
  "lease.renew": "agent_state",
  "lease.release": "agent_state",
  "session.state": "agent_state",
  "session.register": "agent_state",
  "lease.revoke": "agent_state",
  "lease.revoke_cancel": "agent_state",
  "lease.lost": "agent_state",
  "session.upload_request": "agent_state",
  "machine.plans": "power",
  "machine.power": "power",
  "machine.power_result": "power",
  "machine.key": "power",
  "machine.key_result": "power",
  "device.poweroff": "power",
  "device.poweroff_state": "power",
  "device.drain": "power",
  "forwards.changed": "ports",
  "forward.listening": "ports",
  "presence.owner": "push",
};

/** launch.md §5. */
export const SLEEPING_CAPABILITIES: Readonly<Partial<Record<Capability, SleepingFeature>>> = {
  acp: "sessions",
  agent_mode: "sessions",
  owner_yes: "sessions",
  agents: "sessions",
  prompt_injection: "sessions",
  tui_hooks: "agent_state",
  wrapper: "agent_state",
  setup_sync: "agent_state",
  power: "power",
  ports: "ports",
  forwards: "ports",
};

/** launch.md §6: the fields of `PATCH /v1/settings`. */
export const SLEEPING_SETTINGS: Readonly<Partial<Record<keyof SettingsPatch, SleepingFeature>>> = {
  sessionRecentDays: "agent_state",
  olderWork: "agent_state",
  webdavLockTimeoutDefaultS: "file_apps",
  machineRegion: "fly",
  machineDailyRunMaxS: "budgets",
  apiSpendDailyMaxUsd: "budgets",
};
