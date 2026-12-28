import { D, type DeploymentStatus, type Device, type MachineStatus } from "../../src/contract.ts";
import { requireApproveStepUp, requireStepUp } from "./auth.ts";
import { later } from "./clock.ts";
import { jobsRoutes } from "./jobs.ts";
import { ownServers, powerRoutes } from "./power.ts";
import { asksFirst, endYes, modeAllowed, sessionChanged, sessionCounts } from "./sessions.ts";
import type { State, WebSessionRec } from "./state.ts";
import { fail, noContent, ok, type ApiReq, type Out } from "./util.ts";
import type { Viewers } from "./viewer.ts";

// Status, mode, settings, machine, devices, guards and spaces of the mock router (files-api.md §6, §8.8, §12–§14).

const MODES = ["auto", "laptop", "cloud"];
/** config.md §6 ranges as [min, max, 0 allowed as "no limit"]; `mode` has a route of its own. */
const SETTING_RANGES: Record<string, [number, number, boolean]> = {
  sessionRecentDays: [1, 365, false],
  massDeleteMinFiles: [1, 100000, false],
  massDeletePercent: [1, 100, false],
  historyRetentionDays: [1, 365, false],
  webdavLockTimeoutDefaultS: [1, 3600, false],
  storageBudgetBytes: [1073741824, 1099511627776, false],
  awaitingInputMaxS: [60, 86400, false],
  turnMaxDurationS: [300, 86400, false],
  machineDailyRunMaxS: [600, 86400, true],
  apiSpendDailyMaxUsd: [1, 10000, true],
};

function settingAllowed(key: string, v: unknown): boolean {
  if (key === "pathMode") return v === "mirror" || v === "rewrite";
  if (key === "machineRegion") return v === null || typeof v === "string";
  const r = SETTING_RANGES[key];
  if (!r || typeof v !== "number" || !Number.isInteger(v)) return false;
  return (v === 0 && r[2]) || (v >= r[0] && v <= r[1]);
}

export function currentStatus(st: State): DeploymentStatus {
  st.status.serverTime = Date.now();
  st.status.sessions = sessionCounts(st);
  st.status.guards = st.guards.filter((g) => g.state === "pending");
  st.status.devices = st.devices;
  const servers = ownServers(st);
  if (servers.length > 0) st.status.machines = servers;
  else delete st.status.machines;
  // An older hub says nothing about its passkeys: a test takes the field away (`/__mock/status`).
  const newest = st.passkeys.toSorted((a, b) => a.createdAt - b.createdAt).at(-1);
  if (st.status.passkeys) st.status.passkeys = { newest: newest ? { name: newest.name, createdAt: newest.createdAt } : null };
  for (const sp of st.status.spaces) sp.headSeq = st.ns.get(sp.spaceId)?.seq ?? sp.headSeq;
  return st.status;
}

const push = (st: State, viewers: Viewers) => viewers.statusChanged(currentStatus(st));

const DAY_MS = 86_400_000;

/**
 * config.md §6 (D-334), as the router does it: a lower `historyRetentionDays` while a space holds history older than
 * the new value saves nothing and is refused with what would go, until the same request repeats the new value in
 * `confirmHistoryRetentionDays`. The mock's history is its spaces' versions and their rows of Recently deleted.
 */
function confirmHistoryLoss(st: State, r: ApiReq, to: unknown): void {
  const from = st.status.settings.historyRetentionDays;
  if (typeof to !== "number" || to >= from) return;
  const repeated = r.query.get("confirmHistoryRetentionDays");
  if (repeated !== null && /^\d+$/.test(repeated) && Number(repeated) === to) return;
  const cutoffAt = Date.now() - to * DAY_MS;
  let versions = 0;
  let deletedPaths = 0;
  let oldestAt = cutoffAt;
  for (const sp of st.status.spaces) {
    const ns = st.ns.get(sp.spaceId);
    if (!ns) continue;
    for (const recs of ns.history.values()) {
      for (const { entry } of recs) {
        if (entry.committedAt >= cutoffAt) continue;
        versions++;
        oldestAt = Math.min(oldestAt, entry.committedAt);
      }
    }
    for (const row of ns.deleted.values()) if (row.deletedAt < cutoffAt) deletedPaths++;
  }
  if (versions === 0) return;
  fail(
    422,
    "invalid_request",
    { field: "historyRetentionDays", reason: "confirmation_required", from, to, cutoffAt, versions, deletedPaths, oldestAt },
    `keeping history for ${to} days instead of ${from} deletes ${versions} earlier versions for good within the hour; repeat the new value in confirmHistoryRetentionDays once the owner has seen this`,
  );
}

/** `409 machine_busy {sessions}` (files-api.md §3.2) while turns run on the machine, unless forced. */
function refuseIfBusy(st: State, force: unknown): void {
  const busy = [...st.sessions.values()].filter((s) => s.where === "cloud" && (s.state === "running" || s.state === "awaiting_permission"));
  if (busy.length && force !== true) fail(409, "machine_busy", { sessions: busy.map((s) => s.sessionId) });
}

/** Walks the machine through states (modes.md §8), pushing `status.changed` at each step. */
function walk(st: State, viewers: Viewers, steps: Array<[number, Partial<MachineStatus>]>): void {
  let at = 0;
  for (const [ms, patch] of steps) {
    at += ms;
    later(at, () => {
      Object.assign(st.status.machine, patch);
      push(st, viewers);
    });
  }
}

export function statusRoutes(st: State, r: ApiReq, ws: WebSessionRec | null, viewers: Viewers): Out | null {
  const body = (r.body ?? {}) as Record<string, unknown>;
  const m = st.status.machine;
  const key = `${r.method} ${r.path}`;
  const power = powerRoutes(st, r, ws, (at, s, patch) => sessionChanged(at, viewers, s, patch), () => push(st, viewers));
  if (power) return power;
  const jobs = jobsRoutes(st, r, () => push(st, viewers));
  if (jobs) return jobs;
  switch (key) {
    case "GET /v1/status":
      return ok(currentStatus(st));
    case "GET /v1/mode":
      return ok({ mode: st.status.mode, changedAt: st.modeChangedAt });
    case "PUT /v1/mode": {
      if (!MODES.includes(String(body.mode))) fail(422, "invalid_request", { field: "mode" });
      st.status.mode = body.mode === "cloud" ? "cloud" : "laptop"; // `auto` reads as `laptop` (modes.md §1)
      st.status.settings.mode = st.status.mode;
      st.modeChangedAt = Date.now();
      push(st, viewers);
      return ok({ mode: st.status.mode, changedAt: st.modeChangedAt });
    }
    case "GET /v1/settings":
      return ok(st.status.settings);
    case "PATCH /v1/settings": {
      const { newSessionModes, olderWork, ...rest } = body as { newSessionModes?: Record<string, string>; olderWork?: string };
      // D-377: the mode new sessions start in, sent alone, needs no step-up while the agent asks first in it or the owner's
      // yes stands; one the yes does not cover is refused.
      const alone = Object.keys(rest).length === 0 && newSessionModes !== undefined;
      // D-809: neither does what stays on his computers, sent alone.
      const stays = Object.keys(rest).length === 0 && newSessionModes === undefined && olderWork !== undefined;
      if (!alone && !stays) requireStepUp(ws);
      if (olderWork !== undefined && olderWork !== "machines") fail(422, "invalid_request", { field: "olderWork" });
      for (const [k, v] of Object.entries(rest)) if (!settingAllowed(k, v)) fail(422, "invalid_request", { field: k });
      if (Object.values(newSessionModes ?? {}).some((mode) => !modeAllowed(st, mode))) fail(422, "invalid_request", { field: "newSessionModes", reason: "not_allowed" });
      if (alone && !st.status.ownerYes && !Object.values(newSessionModes).every(asksFirst)) requireApproveStepUp(ws);
      // config.md §6: the hub's own storage has an end.
      if (st.status.storage?.kind === "do" && Number((rest as Record<string, unknown>).storageBudgetBytes ?? 0) > D.doRoomBytes) fail(422, "invalid_request", { field: "storageBudgetBytes", reason: "range" });
      confirmHistoryLoss(st, r, (rest as Record<string, unknown>).historyRetentionDays);
      Object.assign(st.status.settings, rest, olderWork ? { olderWork } : {});
      if (newSessionModes) {
        const next = Object.entries({ ...st.status.settings.newSessionModes, ...newSessionModes }).filter(([, mode]) => mode !== "default");
        st.status.settings.newSessionModes = next.length ? Object.fromEntries(next) : undefined;
      }
      push(st, viewers);
      return ok(st.status.settings);
    }
    case "DELETE /v1/owner-yes":
      endYes(st, viewers);
      return noContent();
    case "GET /v1/machine":
      return ok(m);
    case "POST /v1/machine/start": {
      if (m.provider === "none" || m.state === "not_configured") fail(409, "machine_not_configured");
      if (m.alwaysOn) fail(409, "machine_always_on");
      if (m.state === "stopped" || m.state === "failed") {
        Object.assign(m, { state: "starting", lastError: null, retry: null });
        push(st, viewers);
        walk(st, viewers, [[1500, { state: "ready", startedAt: Date.now() + 1500 }]]);
      }
      return ok(structuredClone(m), 202);
    }
    case "POST /v1/machine/stop": {
      if (m.alwaysOn) fail(409, "machine_always_on");
      refuseIfBusy(st, body.force);
      if (m.state === "ready" || m.state === "starting") {
        Object.assign(m, { state: "draining" });
        push(st, viewers);
        walk(st, viewers, [
          [600, { state: "stopping" }],
          [600, { state: "stopped", startedAt: null }],
        ]);
      }
      return ok(structuredClone(m), 202);
    }
    case "GET /v1/devices":
      return ok({ devices: st.devices });
    case "GET /v1/guards": {
      const which = r.query.get("state") ?? "pending";
      if (which !== "pending" && which !== "all") fail(422, "invalid_request", { field: "state" });
      return ok({ guards: which === "all" ? st.guards : st.guards.filter((g) => g.state === "pending") });
    }
    case "GET /v1/spaces":
      return ok({ spaces: currentStatus(st).spaces });
  }
  let match = /^\/v1\/devices\/([^/]+)$/.exec(r.path);
  if (match) {
    const id = decodeURIComponent(match[1]!);
    const d = st.devices.find((x) => x.deviceId === id);
    if (!d) fail(404, "not_found");
    if (r.method === "PATCH") {
      const name = typeof body.name === "string" ? body.name.trim() : "";
      if (!name || [...name].length > 32 || /[/\\]/.test(name)) fail(422, "invalid_request", { field: "name" });
      const taken = st.devices.find((x) => x !== d && x.revokedAt === null && x.name.toLowerCase() === name.toLowerCase());
      if (taken) fail(409, "already_exists", { name: taken.name });
      d!.name = name;
      push(st, viewers);
      return ok(d);
    }
    if (r.method === "DELETE") {
      requireStepUp(ws);
      st.devices = st.devices.filter((x) => x !== d) as Device[];
      const next = id === st.status.machine.deviceId ? st.moreServers?.shift() : undefined;
      if (next) st.status.machine = next;
      push(st, viewers);
      return noContent();
    }
  }
  match = /^\/v1\/guards\/([^/]+)\/(confirm|reject)$/.exec(r.path);
  if (match && r.method === "POST") {
    const g = st.guards.find((x) => x.confirmationId === decodeURIComponent(match![1]!));
    if (!g) fail(404, "not_found");
    if (match[2] === "reject") {
      if (g!.state === "pending") g!.state = "rejected";
      push(st, viewers);
      return ok({ guard: g });
    }
    requireStepUp(ws);
    if (g!.state !== "pending") fail(409, "already_resolved");
    if (g!.expiresAt < Date.now()) fail(410, "expired");
    const ns = st.ns.get(g!.namespace);
    const seq = ns ? ++ns.seq : 1;
    g!.state = "confirmed";
    g!.resolvedSeq = seq;
    const dir = g!.samplePaths[0]?.split("/").slice(0, -1).join("/") ?? "";
    const previous = { path: dir, kind: "dir", version: 30, size: 0, mtimeMs: 1_797_300_000_000, exec: false, etag: null, deviceId: g!.principal.id, deviceName: g!.principal.name, committedAt: 1_797_300_000_000, conflictOf: null };
    if (ns) viewers.filesChanged(ns.id, seq);
    push(st, viewers);
    return ok({ guard: g, result: { seq, committedAt: Date.now(), results: [{ op: "delete", path: dir, entry: null, previous, affected: g!.deleteCount }], conflictCopy: null } });
  }
  return null;
}
