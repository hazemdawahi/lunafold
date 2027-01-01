// Device and viewer WebSockets on the DO (stream.md §1–§6, §11), with the hibernation API.
import { DEFAULTS, PROTOCOL_VERSION, TUNNEL_SUBPROTOCOL, WS_SUBPROTOCOL, type Continuation, type MessageType } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { SLEEPING_MESSAGES } from "../../../contracts/ts/src/launch.ts";
import { errorBodyOf, errorResponse, networkOf, toFilesError } from "../lib/http.ts";
import { canonicalJson, isRecord, utf8Bytes } from "../lib/json.ts";
import type { App } from "./app.ts";
import { sessionExpiresAt } from "./auth.ts";
import { isAgentNs, takenWhileOff } from "./background.ts";
import { bigFilesAsleep } from "./data/messages.ts";
import type { StoredDevice } from "./devices.ts";
import type { NsRow } from "./files/engine.ts";
import type { OutMsg, Screen, SocketInfo } from "./hub.ts";
import { knowsJobs } from "./jobs.ts";
import { knowsKeep } from "./keep.ts";
import { refusal } from "./launch.ts";
import { ownerProof } from "./owner-yes.ts";
import { takeKeyResult, takeOffState, takeResult } from "./power/checks.ts";
import { isOwnServer, sendPlans } from "./power/host.ts";
import { refuseWordWithoutYes, waitsForYes } from "./whole-folder.ts";
import { mintEnrollmentCode } from "./routes-auth.ts";
import { newsIn, otherLists, sameAgents, sameReport, takeAgents, takePort, takeReport, takeSync, type Report } from "./reports.ts";
import { filesCome } from "./sessions/conversation.ts";
import {
  badMessage,
  onAck,
  onCreateFailed,
  onEphemeral,
  onEvents,
  onHello,
  onLeaseRequest,
  onRefused,
  onRegister,
  onRelease,
  onRenew,
  onSleeping,
  sleepDeadline,
  onSocketClosed,
  onState,
  onTrustNeeded,
  sameSystem,
  type Conn,
} from "./sessions/device.ts";
import type { AuthInput } from "./types.ts";
import { takeSealKey, tellValuesChanged } from "./values.ts";

const TYPE = /^[a-z][a-z_]*(\.[a-z][a-z_]*)*$/;
const MSG_ID = /^[A-Za-z0-9_-]{1,64}$/;
const INSTANCE = /^[0-9A-Za-z]{26}$/;
const BOOT_ID = /^[A-Za-z0-9_-]{16,64}$/;
export const RATE_WINDOW_MS = 10_000;
const RATE_MAX = 50 * 10;

function authInputOf(request: Request): AuthInput {
  const h = request.headers;
  return {
    method: "GET",
    authorization: h.get("Authorization"),
    cookie: h.get("Cookie"),
    origin: h.get("Origin"),
    csrf: h.get("Lunafold-Request"),
    ip: h.get("CF-Connecting-IP"),
    userAgent: h.get("User-Agent"),
  };
}

/** `GET /v1/ws/device`, `/v1/ws/view` and `/v1/ws/tunnel`: every check happens before the upgrade (stream.md §1, §12.2). */
export async function upgrade(app: App, request: Request, at: number): Promise<Response> {
  try {
    const { pathname: path, searchParams } = new URL(request.url);
    const viewer = path === "/v1/ws/view";
    const tunnel = path === "/v1/ws/tunnel";
    if (!viewer && !tunnel && path !== "/v1/ws/device") throw new FilesError("not_found");
    if (request.headers.get("Upgrade")?.toLowerCase() !== "websocket") throw new FilesError("upgrade_required", "this endpoint needs a WebSocket upgrade");
    const protocol = tunnel ? TUNNEL_SUBPROTOCOL : WS_SUBPROTOCOL;
    const protocols = (request.headers.get("Sec-WebSocket-Protocol") ?? "").split(",").map((p) => p.trim());
    if (!protocols.includes(protocol)) throw new FilesError("unsupported_version", `subprotocol ${protocol} is required`);
    const input = authInputOf(request);
    if (viewer && input.origin !== app.origin) throw new FilesError("origin_mismatch", "the Origin header must be the deployment origin");
    const { principal } = await app.auth.resolve(input, at, true);
    let info: SocketInfo;
    const base = { instanceId: null, welcomed: false, openedAt: at, lastMsgAt: at, invalid: 0, topics: [], sessions: [], rateStart: at, rateCount: 0, rateStrikes: 0, statusAt: 0, savedAt: 0 };
    // auth.md §12: /v1/ws/device and /v1/ws/tunnel are for device tokens, /v1/ws/view for web sessions; other valid credentials → 403.
    if (principal === null) throw new FilesError("unauthorized", "credentials are required", { reason: "missing" });
    if (tunnel) {
      if (principal.kind === "device") refuseWordWithoutYes(app.devices.get(principal.id)!, "tunnel");
      const pair = new WebSocketPair();
      app.tunnels.accept(pair[1], principal, searchParams.get("peer") ?? "", at, searchParams.get("for") === "data");
      return new Response(null, { status: 101, webSocket: pair[0], headers: { "Sec-WebSocket-Protocol": TUNNEL_SUBPROTOCOL } });
    }
    if (viewer) {
      if (principal.kind !== "web_session") throw new FilesError("forbidden", "a web session is required", { required: ["web"] });
      const open = app.hub.viewerSockets().sort((a, b) => (app.hub.info(a)?.openedAt ?? 0) - (app.hub.info(b)?.openedAt ?? 0));
      for (const ws of open.slice(0, Math.max(0, open.length - DEFAULTS.viewerSocketsMax + 1))) app.hub.close(ws, 4409, "replaced");
      info = { ...base, kind: "view", deviceId: null, wssId: principal.id };
    } else {
      if (principal.kind !== "device") throw new FilesError("forbidden", "a device token is required", { required: ["laptop", "machine"] });
      info = { ...base, kind: principal.deviceKind, deviceId: principal.id, wssId: null, ...(principal.deviceKind === "laptop" ? networkOf(request) : {}) }; // its hello replaces an older connection
    }
    const pair = new WebSocketPair();
    const [client, server] = [pair[0], pair[1]];
    app.hub.accept(server, info);
    return new Response(null, { status: 101, webSocket: client, headers: { "Sec-WebSocket-Protocol": WS_SUBPROTOCOL } });
  } catch (err) {
    return errorResponse(err);
  }
}

function sendError(app: App, ws: WebSocket, replyTo: string | null, err: unknown): void {
  const body = errorBodyOf(err);
  const msg: OutMsg = { type: "error", code: body.code, message: body.message, retryable: body.retryable };
  if (replyTo !== null) msg["replyTo"] = replyTo;
  if (body.retryAfterMs !== undefined) msg["retryAfterMs"] = body.retryAfterMs;
  else if (typeof body.details?.["retryAfterMs"] === "number") msg["retryAfterMs"] = body.details["retryAfterMs"];
  if (body.details !== undefined) msg["details"] = body.details;
  app.hub.send(ws, msg);
}

function ack(app: App, ws: WebSocket, replyTo: string, result?: unknown): void {
  app.hub.send(ws, result === undefined ? { type: "ack", replyTo } : { type: "ack", replyTo, result });
}

/** One inbound frame. Errors become `error` frames; protocol violations close the socket. */
export function onMessage(app: App, ws: WebSocket, data: string | ArrayBuffer, at: number): void {
  const info = app.hub.info(ws);
  if (info === null) return app.hub.close(ws, 1011, "internal");
  if (typeof data !== "string") return app.hub.close(ws, 4000, "invalid_message");
  info.lastMsgAt = at;
  if (at - info.rateStart >= RATE_WINDOW_MS) {
    info.rateStart = at;
    info.rateCount = 0;
  }
  info.rateCount += 1;
  if (info.rateCount > RATE_MAX) {
    info.rateStrikes += 1;
    const retryAfterMs = Math.max(1, info.rateStart + RATE_WINDOW_MS - at);
    info.rateStart = at;
    info.rateCount = 0;
    app.hub.setInfo(ws, info);
    if (info.rateStrikes >= 2) return app.hub.close(ws, 4429, "rate_limited");
    return sendError(app, ws, null, new FilesError("rate_limited", "too many messages", { retryAfterMs }));
  }
  let id: string | null = null;
  try {
    if (utf8Bytes(data) > DEFAULTS.wsMessageMaxBytes) throw new FilesError("too_large", "frame over wsMessageMaxBytes", { limitName: "wsMessageMaxBytes", limit: DEFAULTS.wsMessageMaxBytes });
    let m: unknown;
    try {
      m = JSON.parse(data);
    } catch {
      throw badMessage("frame", "json");
    }
    if (!isRecord(m) || typeof m["type"] !== "string" || !TYPE.test(m["type"])) throw badMessage("type");
    if (m["id"] !== undefined) {
      if (typeof m["id"] !== "string" || !MSG_ID.test(m["id"])) throw badMessage("id");
      id = m["id"];
    }
    if (m["v"] !== PROTOCOL_VERSION) {
      sendError(app, ws, id, new FilesError("unsupported_version", "protocol version 1 is required"));
      return app.hub.close(ws, 4001, "unsupported_version");
    }
    if (!info.welcomed && m["type"] !== "hello") throw badMessage("type", "before_welcome");
    if (info.kind === "view") viewerMessage(app, ws, info, m, id, at);
    else deviceMessage(app, ws, info, m, id, at);
  } catch (err) {
    const e = toFilesError(err);
    if (!info.welcomed && e.code === "invalid_message") {
      info.invalid += 1;
      if (info.invalid >= 3) {
        app.hub.setInfo(ws, info);
        return app.hub.close(ws, 4000, "invalid_message");
      }
    }
    sendError(app, ws, id, e);
  } finally {
    if (ws.readyState === WebSocket.OPEN) {
      const latest = app.hub.info(ws);
      if (latest !== null) app.hub.setInfo(ws, { ...latest, lastMsgAt: info.lastMsgAt, rateStart: info.rateStart, rateCount: info.rateCount, rateStrikes: info.rateStrikes, invalid: info.invalid });
    }
  }
}

// -- devices ------------------------------------------------------------------------------------

function needId(id: string | null): string {
  if (id === null) throw badMessage("id", "required");
  return id;
}

function deviceOf(app: App, info: SocketInfo): StoredDevice {
  const d = info.deviceId === null ? null : app.devices.get(info.deviceId);
  if (d === null || d.revokedAt !== null) throw new FilesError("unauthorized", "the device was revoked", { reason: "revoked" });
  return d;
}

function deviceMessage(app: App, ws: WebSocket, info: SocketInfo, m: Record<string, unknown>, id: string | null, at: number): void {
  const type = m["type"] as string;
  if (type === "hello") return deviceHello(app, ws, info, m, needId(id), at);
  const d = deviceOf(app, info);
  if (!app.sessionsOn && !takenWhileOff(d.kind, m)) return;
  if (app.hub.sleeps(type)) {
    if (id === null) return;
    throw refusal(SLEEPING_MESSAGES[type as MessageType]!);
  }
  refuseWordWithoutYes(d, type);
  const c: Conn = { device: d, instanceId: info.instanceId };
  const ss = app.sessions;
  switch (type) {
    case "ack": {
      if (app.ask.answered(d.deviceId, m["replyTo"], m["result"])) return;
      const sent = typeof m["replyTo"] === "string" ? app.run(() => app.hub.acked(d.deviceId, m["replyTo"] as string)) : null;
      if (sent === null) return;
      const err = app.run(() => onAck(ss, c, sent, at));
      if (err !== null) sendError(app, ws, null, err);
      return;
    }
    case "error": {
      if (app.ask.refused(d.deviceId, m["replyTo"], m)) return;
      const sent = typeof m["replyTo"] === "string" ? app.run(() => app.hub.acked(d.deviceId, m["replyTo"] as string, m)) : null;
      if (sent !== null) app.run(() => onRefused(ss, c, sent, m, at));
      return;
    }
    case "presence.sleeping": {
      const reason = m["reason"];
      if (reason !== "system_sleep" && reason !== "shutdown" && reason !== "user") throw badMessage("reason");
      app.run(() => {
        if (d.kind === "machine") {
          // The idle exit, or the runner's SIGTERM: its sessions keep their place (modes.md §8).
          if (reason === "shutdown" && isTheMachine(app, d)) app.machine.onRunnerShutdown(at);
          return;
        }
        d.awake = false;
        delete d.sleeps;
        if (reason === "system_sleep") d.sleeps = true;
        d.ownerActive = false;
        d.sleepDeadline = sleepDeadline(at, m["flushBudgetMs"]);
        app.devices.save(d);
        if (onSleeping(ss, d, at)) app.notify.cut(d.deviceId, at + DEFAULTS.notifySleepAfterMs, at);
        ss.evaluateAll(at);
        app.statusChanged();
      });
      app.data.changed();
      return ack(app, ws, needId(id));
    }
    case "presence.awake":
      app.run(() => {
        if (d.kind === "laptop") {
          d.awake = true;
          delete d.sleeps;
          d.sleepDeadline = null;
          d.lastSeenAt = at;
          app.devices.save(d);
          app.notify.close(`asleep:${d.deviceId}`);
          ss.evaluateAll(at);
          app.statusChanged();
        } else if (d.settingUpSince != null) {
          // modes.md §8 (D-133): the runner's start-up set-up has ended, so the machine is ready and gets its sessions.
          d.settingUpSince = null;
          app.devices.save(d);
          if (!app.setupHeard(d)) return;
          if (isTheMachine(app, d)) app.machine.onRunnerReady(at);
          ss.evaluateAll(at);
          app.statusChanged();
        }
      });
      if (d.kind === "laptop") app.orders.computerAwake(d.deviceId);
      app.data.changed();
      return ack(app, ws, needId(id));
    case "presence.owner": {
      const active = m["active"];
      if (typeof active !== "boolean") throw badMessage("active");
      app.run(() => app.notify.owner(d, active, at));
      return ack(app, ws, needId(id));
    }
    case "device.status":
      // Each one counts, however soon it comes (D-683): a slow network brings them together, and the last one is the true one.
      app.hub.setInfo(ws, info); // the device is there, whatever its connection looked like until now
      app.run(() => deviceStatus(app, ws, d, m["status"], at));
      return;
    case "lease.request":
      return ack(app, ws, needId(id), app.run(() => onLeaseRequest(ss, c, m, at, (hid) => app.devices.get(hid)?.kind ?? null)));
    case "lease.renew":
      return ack(app, ws, needId(id), app.run(() => onRenew(ss, c, m, at)));
    case "lease.release":
      return ack(app, ws, needId(id), app.run(() => {
        const result = onRelease(ss, c, m, at);
        // push.md §3: a sleep can overtake the first state of a reply, and a server that shuts down says nothing else. One
        // that its owner stops or resizes tells him nothing new.
        const { needed, reason } = m["continuation"] as Continuation;
        const his = isTheMachine(app, d) && (app.machine.state(at) === "draining" || !app.orders.mayGrant(d.deviceId));
        const goes = (reason === "shutdown" && !his) || (reason === "sleep" && !d.awake);
        if (needed && goes && !("stale" in result)) app.notify.cut(d.deviceId, at + DEFAULTS.notifySleepAfterMs, at);
        return result;
      }));
    case "session.register":
      return ack(app, ws, needId(id), app.run(() => onRegister(ss, c, m, at, (sid) => app.files.nsRow(sid)?.kind === "space")));
    case "session.state":
      app.run(() => onState(ss, c, m, at));
      return ack(app, ws, needId(id));
    case "session.events":
      return ack(app, ws, needId(id), app.run(() => onEvents(ss, c, m, at)));
    case "session.ephemeral":
      app.run(() => onEphemeral(ss, c, m, at));
      return;
    case "session.create_failed":
      app.run(() => onCreateFailed(ss, c, m, at));
      return ack(app, ws, needId(id));
    case "session.trust_needed":
      return ack(app, ws, needId(id), app.run(() => onTrustNeeded(ss, c, m, at)));
    // power.md §10: what a laptop and a server say of an order. The record stores each before what follows leaves.
    case "machine.power_result":
    case "machine.key_result":
    case "device.poweroff_state": {
      if (d.kind !== (type === "device.poweroff_state" ? "machine" : "laptop")) throw new FilesError("forbidden", `${type} does not come from this device`);
      const msgId = needId(id);
      if (type === "device.poweroff_state") app.orders.offState(d.deviceId, takeOffState(m["state"]) ?? wrong("state"));
      else if (type === "machine.power_result") app.orders.result(d.deviceId, takeResult(m["result"]) ?? wrong("result"));
      else {
        app.orders.keyResult(d.deviceId, takeKeyResult(m["result"]) ?? wrong("result"));
        sendPlans(app);
      }
      return ack(app, ws, msgId);
    }
    case "forward.listening": {
      const { forwardId } = m;
      if (typeof forwardId !== "string") throw badMessage("forwardId");
      const localPort = takePort(m["localPort"]) ?? wrong("localPort");
      app.run(() => app.forwards.listening(d.deviceId, forwardId, localPort, info.openedAt));
      return ack(app, ws, needId(id));
    }
    case "job.ended": {
      if (!knowsJobs(d)) throw new FilesError("forbidden", `${type} does not come from this device`);
      const msgId = needId(id);
      app.run(() => app.jobs.ended(d.deviceId, m, at));
      return ack(app, ws, msgId);
    }
    // data-moves.md §3. In no transaction around it: the records store each part themselves.
    case "data.say":
    case "data.hold":
    case "data.report":
    case "data.only":
    case "data.moved": {
      if (!app.bigFilesOn) throw bigFilesAsleep();
      if (!app.data.knows(d)) throw new FilesError("forbidden", `${type} does not come from this device`);
      const msgId = needId(id);
      return ack(app, ws, msgId, app.data.message(d.deviceId, m));
    }
    default:
      if (id !== null) ack(app, ws, id);
  }
}

function wrong(field: string): never {
  throw badMessage(field);
}

function deviceHello(app: App, ws: WebSocket, info: SocketInfo, m: Record<string, unknown>, id: string, at: number): void {
  if (info.welcomed) throw badMessage("type", "second_hello");
  const d = deviceOf(app, info);
  if (m["role"] !== d.kind) {
    sendError(app, ws, id, new FilesError("forbidden", "hello.role does not match the device kind"));
    return app.hub.close(ws, 4403, "forbidden");
  }
  const instanceId = m["instanceId"];
  if (typeof instanceId !== "string" || !INSTANCE.test(instanceId)) throw badMessage("instanceId");
  const bootId = typeof m["bootId"] === "string" && BOOT_ID.test(m["bootId"]) ? m["bootId"] : null;
  // The device's connections until now. At most one is welcomed; `other` is that one when another process has it. One
  // from a time still to come is older too: the router's clock went back since, and must not keep the device out.
  const before = (openedAt: number) => openedAt <= info.openedAt || openedAt > at;
  const older = app.hub.deviceSockets(d.deviceId).filter((o) => o !== ws && before(app.hub.info(o)!.openedAt));
  const welcomed = app.hub.deviceSockets(d.deviceId).find((o) => app.hub.info(o)!.welcomed);
  // The newest connection wins, so a hello that arrives after the one of a newer connection counts for nothing.
  if (welcomed !== undefined && !older.includes(welcomed)) return app.hub.close(ws, 4409, "replaced");
  const other = welcomed !== undefined && app.hub.info(welcomed)!.instanceId !== instanceId ? welcomed : null;
  const seenAt = other === null ? 0 : app.hub.lastSeen(other);
  if (at - seenAt < DEFAULTS.duplicateCheckMs && !sameSystem(d.bootId, bootId)) return secondSystem(app, ws, d, instanceId, seenAt, id, at);
  for (const o of older) app.hub.close(o, 4409, "replaced");
  app.ask.gone(d.deviceId);
  app.tunnels.closeDevice(d.deviceId, 1001, "going_away");
  const { sealKey } = d;
  const wanted = app.computers.wants(d);
  const welcome = app.run(() => {
    d.appVersion = typeof m["appVersion"] === "string" ? m["appVersion"].slice(0, 64) : d.appVersion;
    d.os = typeof m["os"] === "string" ? m["os"].slice(0, 16) : d.os;
    d.arch = typeof m["arch"] === "string" ? m["arch"].slice(0, 16) : d.arch;
    d.paths = isRecord(m["paths"]) ? (m["paths"] as never) : d.paths;
    d.capabilities = Array.isArray(m["capabilities"]) ? app.devices.known([...new Set(m["capabilities"].filter((x): x is string => typeof x === "string" && x.length > 0 && x.length <= 64))].slice(0, DEFAULTS.deviceCapabilitiesMax)) : [];
    setAgents(app, d, m["agents"], at);
    if (d.kind === "machine") {
      // stream.md §5 (D-133): `setup: "running"` until the runner's set-up has ended in that process. A reconnect of
      // the same process keeps the time of its first such hello, so it does not move the set-up deadline.
      const running = m["setup"] === "running";
      if (!(running && d.instanceId === instanceId && d.settingUpSince != null)) {
        d.settingUpSince = running && !waitsForYes(d) ? at : null; // one that waits sets nothing up
        app.setupHeard(d);
      }
    }
    takeSealKey(app, d, m["sealKey"], at);
    if (d.kind === "laptop") app.computers.hello(d, info.network, m["valuesApart"], at);
    d.instanceId = instanceId;
    d.awake = true;
    delete d.sleeps;
    d.ownerActive = false;
    d.sleepDeadline = null;
    d.closedAt = null;
    delete d.lostAt;
    d.lastSeenAt = at;
    // Two run when the process that a newer one took the place of speaks again (D-1134). One that was killed stays silent, and
    // another system, whose first connection went silent, has started again, as after a power cut (D-942).
    if (other !== null) {
      if (d.replaced === instanceId && at - seenAt <= DEFAULTS.offlineAfterMs && sameSystem(d.bootId, bootId)) duplicateWarning(app, d, `two ${d.kind} processes use the token of ${d.name}`, at);
      d.replaced = app.hub.info(other)!.instanceId!;
    }
    const leases = onHello(app.sessions, { device: d, instanceId }, bootId, m["held"], at);
    d.bootId = bootId;
    app.devices.save(d);
    app.notify.close(`asleep:${d.deviceId}`);
    app.notify.back(d.deviceId, at);
    if (d.kind === "machine") app.adds.hello(d.deviceId, at);
    if (isTheMachine(app, d)) app.machine.onRunnerHello(at);
    info.welcomed = true;
    info.instanceId = instanceId;
    info.savedAt = at;
    app.hub.setInfo(ws, info);
    const heads: Record<string, number> = {};
    for (const n of heardOf(app, d)) heads[n.id] = n.head_seq;
    const primary = app.devices.primaryLaptop();
    const kept = app.keep.keptFor(d);
    return {
      type: "welcome",
      replyTo: id,
      deviceId: d.deviceId,
      deviceName: d.name,
      kind: d.kind,
      deploymentId: app.deployment()?.deploymentId ?? "",
      serverTime: at,
      protocol: PROTOCOL_VERSION,
      routerVersion: app.version,
      settings: app.settings(),
      caps: app.caps,
      spaces: app.files.spaces().map((s) => app.keep.sums({ kind: "device", deviceKind: d.kind }, s.spaceId, s)),
      leases: app.awake("agent_state") ? leases : [],
      heads,
      laptopPaths: d.kind === "machine" ? (primary?.paths ?? null) : null,
      owner: ownerProof(app, at),
      ...(app.data.knows(d) && { data: true }),
      ...(kept !== undefined && !waitsForYes(d) && { kept }), // it names folders
      ...(d.kind === "machine" && !waitsForYes(d) && { wholeFolder: true }),
    } satisfies OutMsg;
  });
  app.hub.send(ws, welcome);
  app.forwards.welcomed(d.deviceId);
  for (const msg of app.hub.pending(d.deviceId)) if (app.hub.hears(d.deviceId, msg.type)) app.hub.send(ws, msg);
  // values.md §4.3: the other computers seal for this one now, for a computer that joined from its first hello on.
  if (d.sealKey !== sealKey || (!wanted && app.computers.wants(d))) tellValuesChanged(app, (o) => o.kind === "laptop");
  // Before the sessions: a server that is there again is on.
  if (isOwnServer(app, d.deviceId)) app.orders.hello(d.deviceId);
  else if (d.kind === "laptop") {
    sendPlans(app, d.deviceId);
    app.orders.computerAwake(d.deviceId, true);
  }
  app.run(() => {
    app.sessions.evaluateAll(at);
    app.data.changed();
    app.statusChanged();
  });
}

/** The namespaces whose position `d` may know: without sessions of our own a server hears of no agent's (stream.md §5.1), and in this version nobody does. */
const heardOf = (app: App, d: StoredDevice): NsRow[] => app.files.namespaces().filter((n) => !isAgentNs(n.id) || (app.awake("agent_state") && (app.sessionsOn || d.kind === "laptop")));

/** modes.md §8: the oldest server is the machine of the lifecycle and of the sessions. The others have a state of their own. */
const isTheMachine = (app: App, d: StoredDevice): boolean => app.devices.machine()?.deviceId === d.deviceId;

export const duplicateKey = (deviceId: string): string => `duplicate_instance:${deviceId}`;

function duplicateWarning(app: App, d: StoredDevice, message: string, at: number): void {
  app.warnings.raise("duplicate_instance", message, { deviceId: d.deviceId }, at, { key: duplicateKey(d.deviceId) });
}

/**
 * modes.md §2 (D-403): a hello from another system less than `duplicateCheckMs` after a sign of life of the device's
 * connection. It has to wait. Once that connection was seen again since this process first came, two computers share one
 * identity: the first keeps it, and this one hears that it is a copy, a server with a code for an identity of its own.
 */
function secondSystem(app: App, ws: WebSocket, d: StoredDevice, instanceId: string, seenAt: number, id: string, at: number): void {
  const newcomers = d.newcomers ?? [];
  const first = newcomers.find((n) => n.instanceId === instanceId);
  if (first === undefined || seenAt <= first.at) {
    if (first === undefined) app.run(() => app.devices.save(Object.assign(d, { newcomers: [...newcomers, { instanceId, at }].slice(-DEFAULTS.newcomersMax) })));
    sendError(app, ws, id, new FilesError("unavailable", "another computer is connected with this identity", { retryAfterMs: DEFAULTS.duplicateCheckMs }));
    return app.hub.close(ws, 4429, "unavailable");
  }
  const code = app.run(() => {
    if (d.kind === "laptop") {
      duplicateWarning(app, d, `two computers use the identity of ${d.name}; the second one stopped`, at);
      return { enrollmentCode: null, expiresAt: null };
    }
    app.warnings.raise("security_event", `A copy of ${d.name} got a code to join as a server of its own`, { event: "enrollment_code_created", copyOf: d.deviceId }, at, { key: `copied:${d.deviceId}` });
    return mintEnrollmentCode(app, d.name, at, { copyOf: d.deviceId, instanceId });
  });
  app.hub.send(ws, { type: "device.copied", replyTo: id, deviceName: d.name, ...code });
  app.hub.close(ws, 4403, "forbidden");
}

/**
 * Agent credential reports; `ok: true` again clears paused(agent_auth_failed) for that agent (modes.md §3.2). Only the
 * device whose agent failed can say so, or the one that is to run the session now: at the reports of any other, which
 * come every minute, the prompt would fail and ring again.
 */
function setAgents(app: App, d: StoredDevice, said: unknown, at: number): void {
  const agents = (d.agents = takeAgents(said));
  const claude = agents.find((a) => a.agent === "claude");
  if (claude !== undefined && typeof claude.cliVersion === "string") d.claudeCodeVersion = claude.cliVersion;
  for (const s of app.sessions.store.list()) {
    if (s.stickyPause !== "agent_auth_failed" || !agents.some((a) => a.agent === s.agent && a.ok === true)) continue;
    const next = app.sessions.desired(s, at);
    if (d.deviceId === (s.lease?.holderDeviceId ?? s.lastHolderDeviceId) || (next.kind !== "paused" && next.device.deviceId === d.deviceId)) {
      s.stickyPause = null;
      app.sessions.touch(s, at);
    }
  }
}

function deviceStatus(app: App, ws: WebSocket, d: StoredDevice, status: unknown, at: number): void {
  if (!isRecord(status) || JSON.stringify(status).length > 256 * 1024) return;
  const { report, sync, agents } = d;
  const shown = syncShown(app, d);
  const next = takeReport(status, report, at);
  if (d.kind !== "laptop" || !knowsKeep(d)) delete next.keptHere;
  const same = sameReport(report, next);
  if (!same) d.report = next;
  const heads = new Map(heardOf(app, d).map((n) => [n.id, n]));
  const told = takeSync(status["sync"], (ns) => heads.get(ns) ?? null, at, d.kind);
  // A server that starts names no space before its file sync has begun: its projects there stay, and how its files stand, nobody knows.
  const silent = (sync?.namespaces ?? []).filter((n) => n.projects !== undefined && heads.has(n.ns) && !told.namespaces.some((m) => m.ns === n.ns));
  d.sync = { ...told, namespaces: [...told.namespaces, ...silent.map(({ state: _state, ...n }) => n)] };
  if (d.kind === "machine") for (const ns of otherLists(sync, d.sync)) if (heads.get(ns)?.kind === "space") app.projects.serversChanged(ns);
  d.runtime = null;
  d.lastSeenAt = at;
  if (Array.isArray(status["agents"])) setAgents(app, d, status["agents"], at);
  app.hub.keepReport(d.deviceId, d.sync, next.keptHere ?? null);
  const news = sameAgents(agents, d.agents) ? newsIn({ report, sync }, d) : "news";
  const wait = { news: 0, counts: DEFAULTS.deviceReportSaveIntervalMs, none: DEFAULTS.deviceSeenSaveIntervalMs }[news];
  // Nothing rings at the end of a job (D-833): the `rings` of this answer would go to `notify.jobEnded`. On a day without
  // free rows the list waits for the next status, as all that is stored does.
  let listed = false;
  if (knowsJobs(d)) app.db.note(() => void (listed = app.jobs.reported(d.deviceId, status, at).changed));
  const info = app.hub.info(ws)!;
  // On a day without free rows the report still counts: that its files cannot go up today is what it says (D-504).
  if (at - info.savedAt >= wait && app.db.note(() => app.devices.save(d))) app.hub.setInfo(ws, { ...info, savedAt: at });
  // One that counts nothing to fetch and stands behind has missed the word that something came.
  for (const n of told.namespaces) {
    const seq = heads.get(n.ns)?.head_seq ?? 0;
    if (n.applied < seq && n.down === 0) app.hub.send(ws, { type: "sync.head", namespace: n.ns, seq });
  }
  if (isOwnServer(app, d.deviceId)) app.orders.reported(d.deviceId);
  const said = (r: Report | undefined) => canonicalJson(d.kind === "machine" ? (r?.power?.plan ?? null) : (r?.powers ?? null));
  if (said(report) !== said(next)) {
    sendPlans(app, d.kind === "machine" ? undefined : d.deviceId);
    if (d.kind === "laptop") app.orders.computerAwake(d.deviceId);
  }
  filesCome(app.sessions, d, status["sync"], at);
  app.sessions.evaluateAll(at);
  app.lookAround(at);
  if (!same || !sameAgents(agents, d.agents) || listed || shown !== syncShown(app, d)) app.statusChanged();
}

/** What a page sees of a device's files, without the times that every report moves. */
function syncShown(app: App, d: StoredDevice): string {
  const { reportedAt: _at, lastSyncAt: _level, ...rest } = app.deviceSync(d, true) ?? {};
  return canonicalJson(rest);
}

// -- viewers ------------------------------------------------------------------------------------

function topicOk(app: App, t: unknown): t is string {
  if (t === "sessions" || t === "status") return true;
  if (typeof t !== "string" || !t.startsWith("files:")) return false;
  return app.files.nsRow(t.slice("files:".length))?.kind === "space";
}

function subscribe(app: App, ws: WebSocket, info: SocketInfo, topics: unknown, at: number): void {
  if (!Array.isArray(topics) || topics.length > 64 || !topics.every((t) => topicOk(app, t))) throw badMessage("topics");
  const fresh = (topics as string[]).filter((t) => !info.topics.includes(t));
  info.topics = [...info.topics, ...fresh];
  app.hub.setInfo(ws, info);
  for (const t of fresh) {
    if (t === "sessions") {
      for (const { spaceId } of app.files.spaces()) {
        const projects = app.projects.pushed(spaceId, at);
        if (projects !== null) app.hub.send(ws, { type: "projects.changed", spaceId, projects, ...app.keep.shown([spaceId]) });
      }
      for (const msg of app.sessions.snapshot(at)) app.hub.send(ws, msg);
    } else if (t === "status") app.hub.send(ws, { type: "status.changed", status: app.status(at, true) });
    else {
      const ns = t.slice("files:".length);
      app.hub.send(ws, { type: "files.changed", namespace: ns, seq: app.files.nsRow(ns)?.head_seq ?? 0 });
    }
  }
}

function viewerMessage(app: App, ws: WebSocket, info: SocketInfo, m: Record<string, unknown>, id: string | null, at: number): void {
  // The row is read on every message (a revoked session is gone at once), and its expiry checked (auth.md §5).
  const session = info.wssId === null ? null : app.auth.webSessionById(info.wssId);
  if (session === null || at >= sessionExpiresAt(session.session)) {
    if (session !== null) app.db.run("DELETE FROM websess WHERE hash = ?", session.hash);
    return app.hub.close(ws, 4401, "unauthorized");
  }
  if (!app.sessionsOn && !takenWhileOff("view", m)) return;
  switch (m["type"]) {
    case "hello": {
      if (info.welcomed) throw badMessage("type", "second_hello");
      info.welcomed = true;
      app.hub.setInfo(ws, info);
      app.hub.send(ws, {
        type: "welcome",
        replyTo: needId(id),
        serverTime: at,
        protocol: PROTOCOL_VERSION,
        routerVersion: app.version,
        deploymentId: app.deployment()?.deploymentId ?? "",
        webSessionId: info.wssId,
        caps: app.caps,
      });
      if (m["topics"] !== undefined) subscribe(app, ws, info, m["topics"], at);
      return;
    }
    case "subscribe":
      subscribe(app, ws, info, m["topics"], at);
      return ack(app, ws, needId(id));
    case "unsubscribe": {
      const topics = m["topics"];
      if (!Array.isArray(topics)) throw badMessage("topics");
      info.topics = info.topics.filter((t) => !topics.includes(t));
      app.hub.setInfo(ws, info);
      return ack(app, ws, needId(id));
    }
    case "session.subscribe":
      return sessionSubscribe(app, ws, info, m, needId(id), at);
    case "session.unsubscribe": {
      info.sessions = info.sessions.filter((s) => s !== m["sessionId"]);
      app.hub.setInfo(ws, info);
      return ack(app, ws, needId(id));
    }
    case "viewer.screen": {
      const { sessionId, visible, touchedAgoMs } = m;
      if (sessionId !== null && (typeof sessionId !== "string" || sessionId.length > 128)) throw badMessage("sessionId");
      if (typeof visible !== "boolean") throw badMessage("visible");
      if (typeof touchedAgoMs !== "number" || !Number.isSafeInteger(touchedAgoMs) || touchedAgoMs < 0) throw badMessage("touchedAgoMs");
      const screen: Screen = { sessionId, touchedAt: at - touchedAgoMs };
      const before = info.screen;
      if (visible) info.screen = screen;
      else delete info.screen;
      app.hub.setInfo(ws, info);
      const stays = visible && before?.sessionId === sessionId;
      app.run(() => {
        // The last touch of a page that shows something else now was where it was before.
        if (before !== undefined && !stays) app.notify.looked({ ...screen, sessionId: before.sessionId }, "leaves", at);
        if (visible) app.notify.looked(screen, stays ? "stays" : "arrives", at);
      });
      return;
    }
    default:
      if (id !== null) ack(app, ws, id);
  }
}

function sessionSubscribe(app: App, ws: WebSocket, info: SocketInfo, m: Record<string, unknown>, id: string, at: number): void {
  const sid = m["sessionId"];
  const since = m["sinceSeq"];
  if (typeof sid !== "string") throw badMessage("sessionId");
  if (typeof since !== "number" || !Number.isSafeInteger(since) || since < 0) throw badMessage("sinceSeq");
  const s = app.sessions.require(sid);
  if (!info.sessions.includes(sid) && info.sessions.length >= DEFAULTS.viewerMaxSessionSubscriptions) {
    throw new FilesError("rate_limited", "too many session subscriptions on this socket", { retryAfterMs: 1000, limit: DEFAULTS.viewerMaxSessionSubscriptions });
  }
  const reset = since > s.lastSeq || (since < s.oldestSeq - 1 && s.oldestSeq > 1);
  const from = reset ? s.oldestSeq - 1 : since;
  if (s.lastSeq - from > DEFAULTS.replayMaxEvents) throw new FilesError("replay_too_large", "load older events over HTTP", { lastSeq: s.lastSeq });
  if (!info.sessions.includes(sid)) info.sessions = [...info.sessions, sid];
  app.hub.setInfo(ws, info);
  ack(app, ws, id, reset ? { lastSeq: s.lastSeq, reset: true } : { lastSeq: s.lastSeq });
  let cursor = from;
  for (;;) {
    const page = app.sessions.events.since(s, cursor, DEFAULTS.eventsPageMax);
    const last = page[page.length - 1];
    const done = last === undefined || last.seq >= s.lastSeq;
    app.hub.send(ws, { type: "session.events", sessionId: sid, events: page, replay: { done } });
    if (done) break;
    cursor = last.seq;
  }
  s.derived = app.sessions.derive(s, at);
  app.hub.send(ws, { type: "session.changed", session: app.sessions.detail(s) });
  for (const msg of app.sessions.bufferedEphemeral(sid, at)) app.hub.send(ws, msg);
}

// -- close ----------------------------------------------------------------------------------------

export function onClose(app: App, ws: WebSocket, at: number): void {
  const info = app.hub.info(ws);
  // A phone can lose its connection as it goes dark, before it can say so.
  const { screen } = info ?? {};
  if (screen !== undefined) app.run(() => app.notify.looked(screen, "leaves", at));
  if (info === null || info.deviceId === null || !info.welcomed) return;
  const others = app.hub.deviceSockets(info.deviceId).filter((o) => o !== ws && app.hub.info(o)?.welcomed === true);
  if (others.length > 0) return;
  app.ask.gone(info.deviceId);
  app.tunnels.closeDevice(info.deviceId, 1001, "going_away");
  const d = app.devices.get(info.deviceId);
  if (d === null) return;
  app.devices.takeKept(d, info); // the hub may have slept since the last report, and nobody asks a closed connection again
  // The platform can give up a connection hours after the device fell silent (stream.md §3), also one that a newer
  // connection has replaced since: that brings nobody back.
  const seen = Math.max(app.hub.lastSeen(ws), d.lastSeenAt ?? 0);
  app.run(() => {
    d.closedAt = d.lastSeenAt = at - seen <= DEFAULTS.offlineAfterMs ? at : seen;
    app.devices.save(d);
    app.jobs.report(d.deviceId, undefined, d.closedAt);
    onSocketClosed(app.sessions, d, at);
    if (isTheMachine(app, d)) app.machine.onRunnerClosed(at);
    app.statusChanged();
  });
  app.data.changed();
  if (isOwnServer(app, d.deviceId)) app.orders.closed(d.deviceId);
}
