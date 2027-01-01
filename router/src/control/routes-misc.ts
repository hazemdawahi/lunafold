// Devices, enrollment, machine, settings, mode, status and health (files-api.md §12–§14).
import { DEFAULTS, type EnrollRequest, type MachineStatus, type SettingsPatch } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { DAY_MS } from "../lib/clock.ts";
import { newServerRequest } from "./adds.ts";
import { DEVICE_NAME, bodyOf, forbid, invalid, isAdmin, isDevice, isWeb, notFound, optBool, optStr, queryInt, reply, requireStepUp, route, str, type Req, type Route } from "./http.ts";
import { ownerAnswers, startsIn } from "./agents.ts";
import type { App } from "./app.ts";
import { guardsWhileOff } from "./background.ts";
import type { StoredDevice } from "./devices.ts";
import { refuseSettings } from "./launch.ts";
import { onlyByList } from "./lists.ts";
import { asksFirst, yesCovers } from "./owner-yes.ts";
import { forgetServer, machineStatusOf, ownServers, sendPlans, takesServers } from "./power/host.ts";
import { startServer, stopServer } from "./power/routes.ts";
import { withoutWords } from "./power/view.ts";
import { currentSession, endCodesOf, endPasskeysOf, endSignIns, findCode, mintEnrollmentCode } from "./routes-auth.ts";
import { jobsSeenBy } from "./routes-jobs.ts";
import { onDeviceRevoked } from "./sessions/device.ts";
import { isAdded, isOwn, parseSettingsPatch } from "./settings.ts";
import { tellValuesChanged } from "./values.ts";
import { withoutAddresses, wholeFolderRoutes } from "./whole-folder.ts";
import { duplicateKey } from "./ws.ts";

// -- devices (files-api.md §12) ----------------------------------------------------------------------

/** Names of files go to the owner's web session and an admin token, never to a device (files-api.md §12). */
const seesNames = (req: Req): boolean => isWeb(req.principal) || isAdmin(req.principal);

const isServer = (req: Req): boolean => isDevice(req.principal) && req.principal.deviceKind === "machine";

function listDevices(req: Req) {
  const devices = req.app.devices.list().map((d) => req.app.deviceView(d, seesNames(req)));
  return reply(200, { devices: isServer(req) ? devices.map(withoutAddresses) : devices });
}

async function createDevice(req: Req) {
  onlyByList(req.app);
  const b = bodyOf(req);
  const kind = b["kind"];
  if (kind !== "laptop" && kind !== "machine") throw invalid("kind", "enum");
  const name = str(b, "name", DEVICE_NAME);
  const { app, at } = req;
  if (kind === "machine" && app.devices.machine() !== null) throw new FilesError("already_exists", "a machine device already exists");
  const d = app.devices.create(kind, app.devices.freeName(name), at);
  const token = await app.auth.issueDeviceToken(d.deviceId, at);
  app.warnings.security("device_created", { deviceId: d.deviceId, kind }, at);
  app.statusChanged();
  return reply(201, { device: app.deviceView(d), token });
}

function deviceOf(req: Req) {
  const d = req.app.devices.get(req.params["id"]!);
  if (d === null || d.revokedAt !== null) notFound("no such device");
  return d;
}

function renameDevice(req: Req) {
  const d = deviceOf(req);
  const name = optStr(bodyOf(req), "name", DEVICE_NAME);
  if (name !== undefined) {
    // The owner says yes to a device by its name (values.md §10.3), so no two have the same.
    if (req.app.devices.active().some((o) => o !== d && o.name.toLowerCase() === name.toLowerCase())) throw new FilesError("already_exists", "another device has this name", { name });
    d.name = name;
    req.app.devices.save(d);
    req.app.keep.renamed(d);
    if (d.kind === "machine") sendPlans(req.app);
    req.app.statusChanged();
  }
  return reply(200, req.app.deviceView(d, seesNames(req)));
}

function deleteDevice(req: Req) {
  if (isWeb(req.principal)) requireStepUp(req);
  removeDevice(req.app, deviceOf(req), req.at);
  return reply(204);
}

/** All of it or nothing: a computer that is gone leaves no code that lets a server in (auth.md §3.1). */
export function removeDevice(app: App, d: StoredDevice, at: number): void {
  app.run(() => {
    app.setupHeard(d);
    d.revokedAt = at;
    app.devices.save(d);
    app.auth.removeDeviceCredentials(d.deviceId);
    app.adds.endCodesOf(d.deviceId, at);
    endCodesOf(app, d.deviceId);
    endPasskeysOf(app, d.deviceId, at);
    if (d.kind === "laptop" && app.lists.newest() !== null) endSignIns(app); // one of them can have been on it, with a copy of any passkey
    app.values.deviceRemoved(d.deviceId);
    if (d.kind === "machine") for (const { spaceId } of app.files.spaces()) app.projects.serversChanged(spaceId);
    app.computers.removed(d.deviceId);
    tellValuesChanged(app, (o) => o.kind === "laptop"); // values.md §4.3
    app.hub.closeDevice(d.deviceId, 4401, "unauthorized");
    app.tunnels.closeDevice(d.deviceId, 4401, "unauthorized");
    app.forwards.dropDevice(d.deviceId);
    app.ask.gone(d.deviceId);
    app.jobs.dropDevice(d.deviceId);
    app.data.forgetDevice(d.deviceId);
    app.hub.clearOutbox(d.deviceId);
    onDeviceRevoked(app.sessions, d, at);
    app.files.dropPrincipalState("device", d.deviceId);
    forgetServer(app, d.deviceId, at);
    app.warnings.clear("duplicate_instance", duplicateKey(d.deviceId));
    sendPlans(app);
    app.warnings.security("device_revoked", { deviceId: d.deviceId }, at);
    app.sessions.evaluateAll(at);
    app.statusChanged();
  });
}

async function rotateToken(req: Req) {
  const { app, at } = req;
  const d = deviceOf(req);
  const p = req.principal;
  const self = isDevice(p) && p.id === d.deviceId;
  const adminForMachine = isAdmin(p) && d.kind === "machine";
  if (!self && !adminForMachine) forbid("only the device itself, or an admin token for the machine, rotates this token");
  const token = await app.auth.rotateDeviceToken(d.deviceId, at);
  app.warnings.security("device_token_rotated", { deviceId: d.deviceId }, at);
  return reply(200, { token });
}

/**
 * What an admin's code is for, which nothing changes later (auth.md §3, D-615): the server that the request names, or the
 * only one there is, or a new one while there is none. A copy of a provider's machine is a device of its own (D-403), so
 * there the oldest one is meant.
 */
function codeIsFor(app: App, deviceId: string | undefined): string {
  const servers = app.devices.servers();
  if (deviceId === undefined) {
    if (takesServers(app) && servers.length > 1) throw invalid("deviceId", "required");
    return app.devices.machine()?.deviceId ?? "none";
  }
  if (!servers.some((d) => d.deviceId === deviceId)) throw invalid("deviceId", "unknown");
  return deviceId;
}

/** An admin's code gives one server a new token, or makes the first; one with `for: "new"` only makes a server (auth.md §3). */
function enrollmentCode(req: Req) {
  const { app, at, principal: p } = req;
  onlyByList(app);
  const b = bodyOf(req);
  if (b["for"] !== undefined) {
    if (isWeb(p)) requireStepUp(req);
    const by = isAdmin(p) ? { deviceId: p.issuer } : isDevice(p) ? { deviceId: p.id } : { web: true as const };
    return reply(201, app.adds.makeCode(by, newServerRequest(b), at));
  }
  if (!isAdmin(p)) forbid("only an admin token makes a code for a server that is there", { required: ["admin"] });
  if (b["kind"] !== "machine") throw invalid("kind", "enum");
  const name = str(b, "name", DEVICE_NAME);
  const server = codeIsFor(app, optStr(b, "deviceId"));
  const out = mintEnrollmentCode(app, name, at, { by: p.issuer, server });
  app.warnings.security("enrollment_code_created", {}, at);
  return reply(201, { code: out.enrollmentCode, expiresAt: out.expiresAt, ...(server === "none" ? {} : { deviceId: server }) });
}

/**
 * `POST /v1/enroll` (code). An admin's code gives the server that it was made for a new token, or makes a new one when it
 * was made for none; that of a copied server (D-403) makes one of its own and leaves the first as it is; any other is one
 * for a new server, or none. A refusal spends no code and ends no token.
 */
function enroll(req: Req) {
  const { app, at } = req;
  onlyByList(app);
  const b = bodyOf(req);
  // auth.md §3: wrong codes (malformed ones included) → `401 code_invalid`, counted towards codeFailuresMax.
  const code = str(b, "code", { max: 200 });
  const info = { appVersion: str(b, "appVersion", { max: 64 }), os: str(b, "os", { pattern: /^(darwin|linux)$/ }), arch: str(b, "arch", { pattern: /^(arm64|amd64)$/ }) };
  const claim = optStr(b, "claim", { pattern: /^[A-Za-z0-9_-]{43}$/ });
  const hostname = optStr(b, "hostname", { min: 0 });
  const dep = app.deployment();
  if (dep === null) throw new FilesError("invalid_state", "the deployment is not set up", { state: "not_bootstrapped" });
  const taken = findCode(app, code, "enroll", at);
  if (taken === null) {
    const more = { ...(claim === undefined ? {} : { claim }), ...(hostname === undefined ? {} : { hostname }) };
    const out = app.adds.enroll({ code, ...info, ...more } as EnrollRequest, req.call.auth.ip, at);
    return reply("waiting" in out ? 202 : 201, out);
  }
  const name = typeof taken.data["name"] === "string" ? taken.data["name"] : "machine";
  const copyOf = typeof taken.data["copyOf"] === "string" ? taken.data["copyOf"] : null;
  return app.run(() => {
    // A code ends with its server (`endCodesOf`), so the one that it was made for is there.
    let device = app.devices.servers().find((d) => d.deviceId === taken.data["server"]) ?? null;
    // A copy comes in beyond the limit: refused, it would go on with the token of the one that it was copied from.
    if (device === null && copyOf === null && takesServers(app)) app.adds.makeRoom(at);
    app.db.run("DELETE FROM code WHERE hash = ?", taken.hash);
    if (device === null) device = app.devices.create("machine", app.devices.freeName(name), at, info);
    else {
      // The machine may be another server now: its old start key would start and stop the old one, and the add that it
      // came with would give the old one its token back. Before its report goes: that names the key's server.
      forgetServer(app, device.deviceId, at);
      app.adds.endCodesOf(device.deviceId, at);
      // The computer that had it may still run a reply: a `bootId` that is no one's makes its sessions wait for that,
      // also when it never named its system (as in a recovery, modes.md §2). What it said it is made of is not true of
      // this one, and an older program never says it.
      // The person said yes to that server, not to this one.
      Object.assign(device, info, { bootId: device.bootId ?? "", report: undefined, wholeFolder: undefined });
      app.devices.save(device);
      // It moved to the computer that enrolls: the one that had it loses its connection with its token, or its sign of
      // life would make this one a copy (modes.md §2).
      app.hub.closeDevice(device.deviceId, 4401, "unauthorized");
      app.tunnels.closeDevice(device.deviceId, 4401, "unauthorized");
    }
    const token = app.adds.newToken(device.deviceId, at);
    sendPlans(app);
    app.warnings.security("machine_enrolled", { deviceId: device.deviceId, ...(copyOf === null ? {} : { copyOf }) }, at);
    app.statusChanged();
    return reply(201, { deploymentId: dep.deploymentId, device: app.deviceView(device), token });
  });
}

/** `POST /v1/enroll/check`: install.sh asks before it changes the server that a line was pasted on (auth.md §3.1). */
function checkCode(req: Req) {
  req.app.adds.check(str(bodyOf(req), "code", { max: 200 }), req.call.auth.ip, req.at);
  return reply(204);
}

/** `POST /v1/adds/{id}/answer`: a no grants nothing and needs no unlock (auth.md §3.1). */
function answerAdd(req: Req) {
  const yes = optBool(bodyOf(req), "yes");
  if (yes === undefined) throw invalid("yes", "required");
  if (yes) requireStepUp(req);
  req.app.adds.answer(req.params["id"]!, yes, req.at, currentSession(req).session.passkeyId);
  return reply(204);
}

/** `POST /v1/adds/{id}/stopped`, from the computer that adds the server. */
function stoppedAdd(req: Req) {
  const p = req.principal;
  req.app.adds.stopped(req.params["id"]!, isAdmin(p) ? p.issuer : isDevice(p) ? p.id : "", req.at);
  return reply(204);
}

function dismissAdd(req: Req) {
  req.app.adds.dismiss(req.params["id"]!, req.at);
  return reply(204);
}

// -- machine (files-api.md §13) ------------------------------------------------------------------------

/** power.md §14: a machine's own token reads the state, not what a provider said of the owner's account. */
function seenBy(req: Req, m: MachineStatus): MachineStatus {
  return isServer(req) && m.power !== undefined ? { ...m, power: withoutWords(m.power) } : m;
}

function machineStatus(req: Req) {
  return reply(200, seenBy(req, req.app.machine.view(req.at)));
}

async function machineSizes(req: Req) {
  return reply(200, { sizes: await req.app.machine.sizes(), current: req.app.settings().machineSize });
}

/** The own server that a request without an id means, if any: with several it could stop the wrong one (power.md §14). */
function theOwnServer(app: App): StoredDevice | undefined {
  const servers = ownServers(app);
  if (servers.length > 1) throw new FilesError("invalid_state", "this hub has several servers", { state: "several" });
  return servers[0];
}

function machineStart(req: Req) {
  const own = theOwnServer(req.app);
  if (own !== undefined) return startServer(req.app.orders, machineStatusOf, req, own.deviceId);
  const out = req.app.machine.start(req.at);
  req.app.statusChanged();
  return reply(202, out);
}

function machineStop(req: Req) {
  const force = optBool(bodyOf(req), "force") === true;
  const own = theOwnServer(req.app);
  if (own !== undefined) return stopServer(req.app.orders, machineStatusOf, req, own.deviceId, force ? { now: true, endPrograms: true } : {});
  const out = req.app.machine.stop(req.at, force);
  req.app.sessions.markAll(); // what needs the machine waits for it from now on (modes.md §8)
  req.app.statusChanged();
  return reply(202, out);
}

async function machineResize(req: Req) {
  const b = bodyOf(req);
  const size = str(b, "size", { max: 16 });
  const out = await req.app.machine.resize(req.at, size, optBool(b, "force") === true);
  req.app.statusChanged();
  return reply(202, out);
}

// -- settings, mode, status, health (files-api.md §14) ---------------------------------------------------

function getSettings(req: Req) {
  return reply(200, req.app.settings());
}

/**
 * config.md §6 (D-334): with a lower historyRetentionDays the next hourly prune deletes every log record older than
 * the new value, for good. The owner must have seen what goes first: the change is refused with the numbers until the
 * request repeats the new value in `confirmHistoryRetentionDays`. A change that deletes nothing asks nothing.
 */
function confirmHistoryLoss(req: Req, patch: SettingsPatch): void {
  const to = patch.historyRetentionDays;
  const from = req.app.settings().historyRetentionDays;
  if (to === undefined || to >= from || queryInt(req.query, "confirmHistoryRetentionDays") === to) return;
  const files = req.app.files;
  const cutoffAt = req.at - to * DAY_MS;
  let versions = 0;
  let deletedPaths = 0;
  let oldestAt: number | null = null;
  for (const n of files.namespaces()) {
    if (n.kind !== "space") continue;
    const old = files.log.olderThan(n.id, cutoffAt);
    if (old.versions === 0) continue;
    versions += old.versions;
    oldestAt = oldestAt === null ? old.oldestAt : Math.min(oldestAt, old.oldestAt);
    const gone = files.log.deleted(n.id, "", (p) => files.tree.get(n.id, p) !== null, null, Number.MAX_SAFE_INTEGER).items;
    deletedPaths += gone.filter((i) => i.deletedAt < cutoffAt).length;
  }
  if (versions === 0) return;
  throw new FilesError(
    "invalid_request",
    `keeping history for ${to} days instead of ${from} deletes ${versions} earlier versions for good within the hour; repeat the new value in confirmHistoryRetentionDays once the owner has seen this`,
    { field: "historyRetentionDays", reason: "confirmation_required", from, to, cutoffAt, versions, deletedPaths, oldestAt },
  );
}

function patchSettings(req: Req) {
  refuseSettings(bodyOf(req), req.app.awake);
  // bodyOf: malformed JSON or a wrong Content-Type is refused (400/415) instead of being read as an empty patch.
  const { agents } = req.app.settings();
  const own = req.app.devices.active().flatMap((d) => d.agents.map((a) => a.agent)).filter(isOwn);
  const patch = parseSettingsPatch(bodyOf(req), (agent) => own.includes(agent) || (!isOwn(agent) && isAdded(agent, agents)));
  const fields = Object.keys(patch);
  // D-377: the mode the New session form starts on needs no passkey by itself and is no news while the agent asks first
  // in it, or the owner's yes stands. Another one is where his later sessions would start, also after the page that set
  // it is signed out: it asks what a laptop asks for the mode (auth.md §4.4).
  // D-809: `olderWork` costs nothing and deletes nothing, so by itself it asks for nothing, and beside others for nothing more.
  const others = fields.filter((f) => f !== "olderWork");
  const formOnly = fields.length > 0 && (others.length === 0 || others.join() === "newSessionModes");
  const modes = Object.entries(patch.newSessionModes ?? {});
  if (!formOnly) requireStepUp(req);
  for (const [agent, mode] of modes) if (!startsIn(req.app, null, agent, mode)) throw invalid("newSessionModes", "not_allowed");
  if (formOnly && !modes.every(([agent, mode]) => req.app.devices.active().some((d) => ownerAnswers(d, agent, mode)) || asksFirst(mode) || yesCovers(req.app, agent))) requireStepUp(req, DEFAULTS.stepUpApproveMaxAgeMs);
  confirmHistoryLoss(req, patch);
  const settings = req.app.updateSettings(patch, req.at);
  if (!formOnly) req.app.warnings.security("settings_changed", { fields }, req.at);
  return reply(200, settings);
}

function getMode(req: Req) {
  return reply(200, req.app.modeView());
}

function putMode(req: Req) {
  const mode = bodyOf(req)["mode"];
  if (mode !== "auto" && mode !== "laptop" && mode !== "cloud") throw invalid("mode", "enum");
  return reply(200, req.app.changeMode(mode === "auto" ? "laptop" : mode, req.at));
}

function status(req: Req) {
  const { jobs = [], machines, adds, ...all } = req.app.status(req.at, seesNames(req), req.principal);
  // A server needs to know nothing of the others, nor of the addresses and the word of those that come in (files-api.md §14.1).
  const servers = isServer(req) ? { devices: all.devices.map(withoutAddresses) } : { ...(machines && { machines }), ...(adds && { adds }) };
  const guards = req.app.sessionsOn ? all.guards : guardsWhileOff(all.guards, req.principal);
  const seen = jobsSeenBy(req, req.app.jobs, jobs);
  return reply(200, { ...all, ...servers, guards, machine: seenBy(req, all.machine), ...(seen.length > 0 && { jobs: seen }) });
}

function health(req: Req) {
  if (req.principal === null) return reply(200, { ok: true });
  return reply(200, { ok: true, version: req.app.version, durableObject: "ok" });
}

export function miscRoutes(): Route[] {
  const readers = ["web", "admin", "laptop", "machine"] as const;
  const owner = ["web", "admin"] as const;
  return [
    route("GET", "/v1/health", ["none"], health),
    route("GET", "/v1/status", [...readers], status),
    route("GET", "/v1/settings", [...readers], getSettings),
    route("PATCH", "/v1/settings", ["web"], patchSettings),
    route("GET", "/v1/mode", [...readers], getMode),
    route("PUT", "/v1/mode", [...owner, "laptop"], putMode),
    route("GET", "/v1/devices", [...readers], listDevices),
    route("POST", "/v1/devices", ["admin"], createDevice),
    route("PATCH", "/v1/devices/{id}", [...owner], renameDevice),
    route("DELETE", "/v1/devices/{id}", [...owner], deleteDevice),
    route("POST", "/v1/devices/{id}/rotate-token", ["admin", "laptop", "machine"], rotateToken),
    ...wholeFolderRoutes(),
    route("POST", "/v1/enrollment-codes", ["admin", "laptop", "web"], enrollmentCode),
    route("POST", "/v1/enroll", ["none"], enroll),
    route("POST", "/v1/enroll/check", ["none"], checkCode),
    route("POST", "/v1/adds/{id}/answer", ["web"], answerAdd),
    route("POST", "/v1/adds/{id}/stopped", ["admin", "laptop"], stoppedAdd),
    route("DELETE", "/v1/adds/{id}", [...owner], dismissAdd),
    route("GET", "/v1/machine", [...readers], machineStatus),
    route("GET", "/v1/machine/sizes", [...readers], machineSizes),
    route("POST", "/v1/machine/start", [...owner], machineStart),
    route("POST", "/v1/machine/stop", [...owner], machineStop),
    route("POST", "/v1/machine/resize", [...owner], machineResize),
  ];
}
