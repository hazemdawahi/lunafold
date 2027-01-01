import type { JsonObject, Warning, WarningCode } from "../../src/contract.ts";

// One warning of every code, with details as the daemon, the server and the hub send them (files-api.md §3.2). The unit
// tests of the words read the same table. A hub's message names its code here: a screen that showed one would be seen.

const MIN = 60_000;

export interface WarningIds {
  spaceId: string;
  sessionId: string;
  computerId: string;
  serverId: string;
  now: number;
}

/** Raised by the hub itself, without a device. */
const OF_THE_HUB: WarningCode[] = ["free_plan_quota", "machine_setup_slow", "security_event", "auth_failures_high", "app_password_exposed", "storage_over_budget", "cleanup_failing", "duplicate_instance", "bic_blocked"];

export function warningSamples({ spaceId, sessionId, computerId, serverId, now }: WarningIds): Record<WarningCode, Warning> {
  const details: Record<WarningCode, JsonObject | null> = {
    invalid_name: { path: "shop/a:b.txt", rule: "segment" },
    git_locked: { path: "shop/.git", spaceId },
    settings_contains_secret: { path: ".claude/settings.json", keyPath: "env.KEY", spaceId },
    session_large: { sessionId, bytes: 6e8 },
    config_files_skipped: { count: 12, bytes: 9, reasons: {}, paths: ["skills/x/.git"] },
    setup_held: { reason: "old_computer", deviceId: computerId, deviceName: "Old MacBook" },
    setup_conflict: { path: "config/settings.json", deviceName: "Old MacBook", places: ["permissions.defaultMode"], keptAt: "@@LF_HOME@@/.lunafold/kept/claude/2026-09-30 101500 Old MacBook" },
    duplicate_instance: { deviceId: computerId },
    hooks_disabled: null,
    claude_version_skew: { agent: "claude" },
    agent_token_expiring: { agent: "claude" },
    agent_login_expiring: { agent: "claude", loginExpiresAt: now + 9 * 24 * 60 * MIN },
    api_key_billing: { agent: "claude" },
    free_plan_quota: { percent: 80, quota: "doRowsWrittenPerDay" },
    bic_blocked: null,
    multiple_credentials: { agent: "claude" },
    mirror_unavailable: { path: "/Users/me/dev" },
    tool_install_failed: { name: "typescript" },
    machine_setup_failed: null,
    trees_not_persistent: { reason: "mount" },
    machine_setup_slow: null,
    lease_lost_edits: { spaceId, cwd: "shop", paths: ["shop/a", "shop/b"] },
    delete_kept: { spaceId, path: "old", kept: ["old/new.txt"], count: 1, reason: "newer" },
    conflict_branch: { path: "shop/.git/refs/heads/main", conflictRef: "refs/lunafold/conflicts/x", spaceId },
    agent_auth_failed: { agent: "claude" },
    protected_change_pending: { namespace: spaceId, paths: [".claude/settings.json"] },
    project_file_contains_secret: { path: "shop/.mcp.json", keyPath: "env.KEY", spaceId },
    security_event: { event: "passkey_registered", name: "iPhone" },
    unsafe_path: { path: "shop/CON", rule: "name_collision", spaceId },
    gitdir_outside_space: { path: "wt/.git", spaceId },
    auth_failures_high: { failures: 201, windowMs: 900_000 },
    app_password_exposed: { appPasswordId: "apw_1", name: "Finder" },
    storage_over_budget: { limitName: "storageBudgetBytes", percent: 85 },
    cleanup_failing: { part: "gc", failures: 4, since: now - 120 * MIN, retryAt: now + 8 * MIN, error: "R2 list: 500" },
    start_key_failed: { deviceId: serverId, class: "not_signed_in" },
    values_not_written: { spaceId, path: "shop/.env", reason: "tracked" },
    projects_too_many: { spaceId, limitName: "projectsPerSpaceMax" },
    stays_on_server: { spaceId, path: "lib", reason: "taken" },
    change_not_used: { spaceId, reason: "unsigned", count: 5, paths: ["shop/a.ts"] },
  };
  return Object.fromEntries(
    (Object.keys(details) as WarningCode[]).map((code): [WarningCode, Warning] => [code, { code, message: `The hub's words for it (${code}).`, details: details[code], deviceId: OF_THE_HUB.includes(code) ? null : serverId }]),
  ) as Record<WarningCode, Warning>;
}
