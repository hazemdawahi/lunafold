import { randomBytes, randomInt } from "node:crypto";
import { D, joinText, type Device, type JoinRequest, type JoinState } from "../../src/contract.ts";
import { ceremony, checkClientData, requireStepUp, takeCeremony } from "./auth.ts";
import type { State, WebSessionRec } from "./state.ts";
import { currentStatus } from "./status.ts";
import { b64url, fail, noContent, ok, sha256Hex, ulid, type ApiReq, type Out } from "./util.ts";
import type { Viewers } from "./viewer.ts";

// A new computer that asks to join (auth.md §4.7): the page's routes, and what the computer does, which a test plays with
// /__mock/join, /__mock/join-check and /__mock/join-hello.

interface Asking extends JoinRequest {
  /** What the computer shows, and what the owner typed: neither is ever in the status. */
  number: string;
  typed: string | null;
}

const ALPHABET = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789";
const all = new WeakMap<State, Asking[]>();
const of = (st: State): Asking[] => all.get(st) ?? all.set(st, []).get(st)!;

function push(st: State, viewers: Viewers): void {
  const now = Date.now();
  const list = of(st).filter((j) => j.expiresAt > now);
  st.status.joins = list.length > 0 ? list.map(({ number: _number, typed: _typed, ...j }) => j).sort((a, b) => b.createdAt - a.createdAt) : undefined;
  viewers.statusChanged(currentStatus(st));
}

function find(st: State, id: string): Asking {
  return of(st).find((j) => j.requestId === id) ?? fail(404, "not_found");
}

function asks(j: Asking): void {
  if (j.expiresAt <= Date.now()) fail(410, "expired");
  if (j.state !== "asks") fail(409, "invalid_state", { state: j.state });
}

export function joinsRoutes(st: State, r: ApiReq, ws: WebSessionRec | null, viewers: Viewers): Out | null {
  const body = (r.body ?? {}) as Record<string, unknown>;
  const host = String(r.headers.host);
  if (`${r.method} ${r.path}` === "POST /v1/join-doors") {
    requireStepUp(ws);
    const letters = Array.from({ length: 8 }, () => ALPHABET[randomInt(ALPHABET.length)]).join("");
    const code = `${letters.slice(0, 4)}-${letters.slice(4)}`;
    return ok({ code, command: `npx lunafold join ${host}/${code}`, expiresAt: Date.now() + D.joinDoorTtlMs }, 201);
  }
  const m = /^\/v1\/join-requests\/([^/]+)\/(yes\/options|yes|deny)$/.exec(r.path);
  if (!m || r.method !== "POST") return null;
  const j = find(st, m[1]!);
  if (m[2] === "deny") {
    if (j.state === "joined") fail(409, "already_resolved");
    of(st).splice(of(st).indexOf(j), 1);
    push(st, viewers);
    return noContent();
  }
  asks(j);
  const rpId = host.replace(/:\d+$/, "");
  if (m[2] === "yes/options") {
    if (typeof body.number !== "string" || !/^\d{3}$/.test(body.number)) fail(422, "invalid_request", { field: "number" });
    // The passkey of the web session that asks, which is in the owner's hand.
    const passkey = st.passkeys.find((p) => p.passkeyId === ws!.passkeyId)!;
    const statement = joinText({ deploymentId: st.status.deploymentId, host: rpId, requestId: j.requestId, claimSha256: sha256Hex(j.requestId), name: j.name, number: String(body.number), passkeyId: passkey.passkeyId, at: Date.now(), nonce: b64url(randomBytes(32)) });
    const c = ceremony(st, { kind: "join", stepUp: true, statement, setup: false, webSessionId: ws!.webSessionId });
    return ok({ ceremonyId: c.id, optionsJSON: { challenge: c.challenge, timeout: 120000, rpId, allowCredentials: [{ id: passkey.credentialId, type: "public-key", transports: ["internal", "hybrid"] }], userVerification: "required" }, statement });
  }
  const c = takeCeremony(st, body.ceremonyId, "join");
  const said = JSON.parse(c.statement!) as { requestId: string; number: string };
  if (said.requestId !== j.requestId || c.webSessionId !== ws!.webSessionId) fail(401, "unauthorized");
  checkClientData(r, (body.response as { response?: { clientDataJSON?: string } } | undefined)?.response?.clientDataJSON, "webauthn.get", c.challenge);
  ws!.stepUpAt = Date.now();
  Object.assign(j, { state: "approved" satisfies JoinState, typed: said.number });
  push(st, viewers);
  return ok(st.status.joins!.find((x) => x.requestId === j.requestId));
}

/** What the new computer does; each gives what it shows afterwards. */
export function joinControl(st: State, viewers: Viewers, what: string, body: Record<string, unknown>): Record<string, unknown> | null {
  const now = Date.now();
  if (what === "join") {
    const createdAt = now - Number(body.agoMs ?? 0);
    const j: Asking = {
      requestId: `jrq_${ulid(now)}`,
      via: body.via === "line" ? "line" : "account",
      state: "asks",
      name: String(body.name ?? "MacBook-Air"),
      os: (body.os ?? "darwin") as JoinRequest["os"],
      arch: "arm64",
      ...(body.lineUsedTwice ? { lineUsedTwice: true as const } : {}),
      createdAt,
      expiresAt: createdAt + Number(body.ttlMs ?? D.joinRequestTtlMs),
      number: String(body.number ?? "482"),
      typed: null,
    };
    of(st).push(j);
    push(st, viewers);
    return { requestId: j.requestId };
  }
  const j = of(st).find((x) => x.requestId === body.requestId);
  if (!j) return null;
  if (what === "join-check") {
    if (j.state !== "approved") return { state: j.state };
    if (j.typed === j.number) {
      const names = new Set(st.devices.map((d) => d.name));
      let name = j.name;
      for (let n = 2; names.has(name); n++) name = `${j.name} ${n}`;
      const like = st.devices.find((d) => d.kind === "laptop")!;
      const device: Device = { ...structuredClone(like), deviceId: `dev_${ulid(now)}`, name, primary: false, createdAt: now, lastSeenAt: now, presence: "online" };
      st.devices.push(device);
      Object.assign(j, { state: "joined" satisfies JoinState, deviceId: device.deviceId });
    } else {
      j.wrongNumbers = (j.wrongNumbers ?? 0) + 1;
      if (j.wrongNumbers >= D.joinNumbersMax) j.state = "wrong_number";
      else Object.assign(j, { state: "asks" satisfies JoinState, typed: null, number: String(body.number ?? "739"), expiresAt: now + D.joinRequestTtlMs });
    }
  } else if (what === "join-hello") of(st).splice(of(st).indexOf(j), 1);
  else return null;
  push(st, viewers);
  return { state: j.state, typed: j.typed, deviceId: j.deviceId ?? null };
}
