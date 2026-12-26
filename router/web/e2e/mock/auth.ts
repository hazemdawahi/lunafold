import { createHash, randomBytes } from "node:crypto";
import type { IncomingMessage } from "node:http";
import { OWNER_YES_MODES, ownerYesStatement, type OwnerYesStatement } from "../../src/contract.ts";
import { ownerKeyStatement, ownerKeyText, type OwnerKeyAsk } from "../../../../contracts/ts/src/values.ts";
import { b64url, fail, noContent, ok, parseCookies, ulid, type ApiReq, type Out } from "./util.ts";
import { TEST_USER_HANDLE, type Ceremony, type PasskeyRec, type State, type WebSessionRec } from "./state.ts";
import type { Viewers } from "./viewer.ts";

// Passkeys, web sessions and step-up (auth.md §2–§5) without signature checks: the mock checks the ceremony, the
// challenge, the origin and the credential id, which is what the page controls.

export const COOKIE = "lf_session";
const DAY = 86_400_000;
const STEP_UP_MAX_AGE_MS = 300_000;
const APPROVE_MAX_AGE_MS = 900_000;

export function sessionFor(st: State, cookieHeader: string | undefined): WebSessionRec | null {
  const secret = parseCookies(cookieHeader)[COOKIE];
  if (!secret) return null;
  const ws = st.webSessions.get(secret);
  return ws && ws.expiresAt > Date.now() ? ws : null;
}

export const reqSession = (st: State, req: IncomingMessage) => sessionFor(st, req.headers.cookie);

export function createWebSession(st: State, passkeyId: string, userAgent: string): { ws: WebSessionRec; cookie: string } {
  const now = Date.now();
  const secret = b64url(randomBytes(32));
  const ws: WebSessionRec = {
    webSessionId: `wss_${ulid(now)}`,
    secret,
    createdAt: now,
    lastUsedAt: now,
    expiresAt: now + 7 * DAY,
    passkeyId,
    userAgent: userAgent.slice(0, 200),
    stepUpAt: null,
  };
  st.webSessions.set(secret, ws);
  return { ws, cookie: `${COOKIE}=${secret}; Path=/; HttpOnly; SameSite=Strict; Max-Age=${7 * 86400}` };
}

export function publicSession(ws: WebSessionRec, current: boolean) {
  return {
    webSessionId: ws.webSessionId,
    createdAt: ws.createdAt,
    lastUsedAt: ws.lastUsedAt,
    expiresAt: ws.expiresAt,
    passkeyId: ws.passkeyId,
    userAgent: ws.userAgent,
    current,
    ...(ws.stepUpAt !== null ? { stepUpAt: ws.stepUpAt } : {}),
  };
}

export function publicPasskey(p: PasskeyRec) {
  return { passkeyId: p.passkeyId, name: p.name, createdAt: p.createdAt, lastUsedAt: p.lastUsedAt, backedUp: true, deviceType: "multiDevice", transports: ["internal", "hybrid"] };
}

/** 403 step_up_required unless the web session stepped up within `maxAgeMs`. */
export function requireStepUp(ws: WebSessionRec | null, maxAgeMs = STEP_UP_MAX_AGE_MS): void {
  if (!ws) fail(401, "unauthorized");
  if (ws!.stepUpAt === null || Date.now() - ws!.stepUpAt > maxAgeMs) fail(403, "step_up_required");
}

export const requireApproveStepUp = (ws: WebSessionRec | null) => requireStepUp(ws, APPROVE_MAX_AGE_MS);

const hashed = (text: string): string => b64url(createHash("sha256").update(text).digest());

/**
 * What the hub does about the asked passkey's own key (values.md §11.2): it offers one, takes the one that the page made,
 * whose name is the nonce, or has the page open it where that is of use (`opens`).
 */
export function aboutKey(st: State, passkey: PasskeyRec, offered: unknown, opens = false): { ownerKey?: OwnerKeyAsk; nonce: string; keep?: Ceremony["keep"] } {
  const nonce = b64url(randomBytes(32));
  if (!st.ownerKeys) return { nonce };
  if (passkey.ownerKey) {
    const { mix, sealKey, wrapped } = passkey.ownerKey;
    return opens ? { nonce, ownerKey: { do: "open", mix, sealKey, wrapped } } : { nonce };
  }
  if (typeof offered !== "string") return { nonce, ownerKey: { do: "offer" } };
  const mix = b64url(randomBytes(32));
  return { nonce: hashed(ownerKeyText(offered, mix)), ownerKey: { do: "keep", mix }, keep: { passkeyId: passkey.passkeyId, sealKey: offered, mix } };
}

/** Keeps the key that the answer brought. What an extension gave belongs to the page alone, so an answer that has it is refused. */
export function keepKey(st: State, c: Ceremony, body: Record<string, unknown>): void {
  const response = (body.response ?? {}) as { clientExtensionResults?: object; response?: { clientDataJSON: string; authenticatorData: string; signature: string } };
  if (Object.keys(response.clientExtensionResults ?? {}).length > 0) fail(422, "invalid_request", { field: "clientExtensionResults" });
  const wrapped = (body.ownerKey as { wrapped?: string } | undefined)?.wrapped;
  if (!c.keep || !wrapped) return;
  const { passkeyId, sealKey, mix } = c.keep;
  const { clientDataJSON, authenticatorData, signature } = response.response!;
  st.passkeys.find((p) => p.passkeyId === passkeyId)!.ownerKey = { sealKey, mix, wrapped, statement: c.statement!, clientDataJSON, authenticatorData, signature };
}

export function ceremony(st: State, c: Omit<Ceremony, "challenge" | "expiresAt">): { id: string; challenge: string } {
  const id = `cer_${ulid()}`;
  const challenge = c.statement ? hashed(c.statement) : b64url(randomBytes(32));
  st.ceremonies.set(id, { ...c, challenge, expiresAt: Date.now() + 300_000 });
  return { id, challenge };
}

export function takeCeremony(st: State, id: unknown, kind: Ceremony["kind"]): Ceremony {
  const c = typeof id === "string" ? st.ceremonies.get(id) : undefined;
  if (!c || c.kind !== kind || c.expiresAt < Date.now()) {
    // An unlock that was checked already does not count again (auth.md §4.4).
    if (kind === "login") fail(401, "unauthorized");
    fail(400, "invalid_request", { field: "ceremonyId" });
  }
  st.ceremonies.delete(id as string);
  return c!;
}

export function checkClientData(r: ApiReq, raw: unknown, type: string, challenge: string): void {
  let cd: { type?: string; challenge?: string; origin?: string };
  try {
    cd = JSON.parse(Buffer.from(String(raw), "base64url").toString("utf8")) as typeof cd;
  } catch {
    return fail(400, "invalid_request", { field: "clientDataJSON" });
  }
  if (cd.type !== type || cd.challenge !== challenge || cd.origin !== `http://${r.headers.host}`) fail(400, "invalid_request", { field: "clientDataJSON" });
}

export function authRoutes(st: State, r: ApiReq, ws: WebSessionRec | null, viewers: Viewers): Out | null {
  const closeSession = (id: string) => viewers.closeSession(id);
  const host = String(r.headers.host ?? "").replace(/:\d+$/, "");
  const body = (r.body ?? {}) as Record<string, unknown>;
  const ua = String(r.headers["user-agent"] ?? "");
  switch (`${r.method} ${r.path}`) {
    case "GET /v1/auth/me":
      if (!ws) fail(401, "unauthorized");
      return ok({ webSession: publicSession(ws!, true), passkeyId: ws!.passkeyId });
    case "POST /v1/auth/register/options": {
      const setup = typeof body.setupCode === "string";
      if (setup) {
        if (body.setupCode !== st.setupCode) fail(401, "code_invalid");
      } else requireStepUp(ws);
      const c = ceremony(st, { kind: "register", stepUp: false, setup, webSessionId: ws?.webSessionId ?? null });
      return ok({
        ceremonyId: c.id,
        optionsJSON: {
          rp: { name: "Lunafold", id: host },
          user: { id: TEST_USER_HANDLE, name: "owner", displayName: "Lunafold owner" },
          challenge: c.challenge,
          pubKeyCredParams: [
            { alg: -7, type: "public-key" },
            { alg: -257, type: "public-key" },
          ],
          timeout: 120000,
          excludeCredentials: st.passkeys.map((p) => ({ id: p.credentialId, type: "public-key" })),
          authenticatorSelection: { residentKey: "required", userVerification: "required" },
          attestation: "none",
          // Some passkeys give `prf` only when they were made with it (values.md §11.2).
          ...(st.ownerKeys ? { extensions: { prf: {} } } : {}),
        },
      });
    }
    case "POST /v1/auth/register/verify": {
      const c = takeCeremony(st, body.ceremonyId, "register");
      const response = (body.response ?? {}) as { id?: string; response?: { clientDataJSON?: string } };
      checkClientData(r, response.response?.clientDataJSON, "webauthn.create", c.challenge);
      if (c.setup) st.setupCode = `used-${st.setupCode}`;
      const p: PasskeyRec = { passkeyId: `psk_${ulid()}`, credentialId: String(response.id), name: String(body.name ?? "Passkey").slice(0, 64), createdAt: Date.now(), lastUsedAt: null };
      st.passkeys.push(p);
      if (!c.setup && ws) return ok({ passkey: publicPasskey(p), webSession: publicSession(ws, true) }, 201);
      const s = createWebSession(st, p.passkeyId, ua);
      return ok({ passkey: publicPasskey(p), webSession: publicSession(s.ws, true) }, 201, { "Set-Cookie": s.cookie });
    }
    case "POST /v1/auth/login/options": {
      const stepUp = body.stepUp === true;
      if (stepUp && !ws) fail(401, "unauthorized");
      if (body.ownerYes === true && !stepUp) fail(422, "invalid_request", { field: "ownerYes" });
      // auth.md §4.5: the oldest passkey signs a text that names both modes; it alone may answer.
      const yes = body.ownerYes === true;
      const opens = body.openOwnerKey === true;
      const about = yes ? st.passkeys[0]! : opens ? st.passkeys.find((p) => p.ownerKey) : st.passkeys.find((p) => p.passkeyId === ws?.passkeyId);
      const { nonce, ownerKey, keep } = stepUp && about ? aboutKey(st, about, body.ownerKey, opens) : { nonce: "" };
      const asked = yes || keep || (opens && ownerKey) ? about! : null;
      const says = { deploymentId: st.status.deploymentId, passkeyId: asked?.passkeyId ?? "", at: Date.now(), nonce };
      const statement = yes ? ownerYesStatement({ ...says, modes: { claude: [...OWNER_YES_MODES] } }) : keep ? ownerKeyStatement(says) : undefined;
      const c = ceremony(st, { kind: "login", stepUp, statement, keep, setup: false, webSessionId: ws?.webSessionId ?? null });
      const allowCredentials = asked ? [{ id: asked.credentialId, type: "public-key", transports: ["internal", "hybrid"] }] : [];
      return ok({ ceremonyId: c.id, optionsJSON: { challenge: c.challenge, timeout: 120000, rpId: host, allowCredentials, userVerification: "required" }, statement, ownerKey });
    }
    case "POST /v1/auth/login/verify": {
      const c = takeCeremony(st, body.ceremonyId, "login");
      const response = (body.response ?? {}) as { id?: string; response?: { clientDataJSON?: string } };
      checkClientData(r, response.response?.clientDataJSON, "webauthn.get", c.challenge);
      const p = st.passkeys.find((x) => x.credentialId === response.id);
      if (!p) fail(401, "unauthorized", {}, "unknown credential");
      p!.lastUsedAt = Date.now();
      if (c.stepUp) {
        if (!ws || ws.webSessionId !== c.webSessionId) fail(401, "unauthorized");
        if (c.statement) {
          const { lunafold, passkeyId, at, modes } = JSON.parse(c.statement) as OwnerYesStatement;
          if (p!.passkeyId !== passkeyId) fail(401, "unauthorized", {}, "another passkey");
          if (lunafold === "owner-yes") {
            st.status.ownerYes = { at, modes };
            viewers.statusChanged(st.status);
          }
        }
        keepKey(st, c, body);
        ws!.stepUpAt = Date.now();
        return ok({ webSession: publicSession(ws!, true) });
      }
      const s = createWebSession(st, p!.passkeyId, ua);
      return ok({ webSession: publicSession(s.ws, true) }, 200, { "Set-Cookie": s.cookie });
    }
    case "POST /v1/auth/logout":
      if (ws) {
        st.webSessions.delete(ws.secret);
        closeSession(ws.webSessionId);
      }
      return noContent({ "Set-Cookie": `${COOKIE}=; Path=/; HttpOnly; SameSite=Strict; Max-Age=0` });
    case "GET /v1/passkeys":
      return ok({ passkeys: st.passkeys.map(publicPasskey) });
    case "POST /v1/setup-codes": {
      // auth.md §3: a signed-in owner with a step-up; the new code replaces the mock's single open one.
      requireStepUp(ws);
      st.setupCode = `lfs_${randomBytes(32).toString("base64url")}`;
      return ok({ code: st.setupCode, url: `http://${String(r.headers.host)}/setup#code=${st.setupCode}`, expiresAt: Date.now() + 600000 }, 201);
    }
    case "GET /v1/web-sessions":
      return ok({ webSessions: [...st.webSessions.values()].map((x) => publicSession(x, x.webSessionId === ws?.webSessionId)) });
    case "GET /v1/app-passwords":
      return ok({ appPasswords: st.appPasswords });
    case "POST /v1/app-passwords": {
      requireStepUp(ws);
      const name = String(body.name ?? "").trim();
      if (!name || name.length > 64) fail(422, "invalid_request", { field: "name" });
      if (Array.isArray(body.spaces) && body.spaces.length === 0) fail(422, "invalid_request", { field: "spaces" });
      const alphabet = "0123456789abcdefghjkmnpqrstvwxyz";
      // auth.md §1: `lfp-` + 7 groups of 4 Crockford base32 characters; the hint is the last group.
      const groups = Array.from({ length: 7 }, () => Array.from(randomBytes(4), (b) => alphabet[b % 32]).join(""));
      const password = `lfp-${groups.join("-")}`;
      const rec = {
        appPasswordId: `apw_${ulid()}`,
        name,
        hint: groups[6]!,
        spaces: Array.isArray(body.spaces) ? (body.spaces as string[]) : null,
        readOnly: body.readOnly === true,
        createdAt: Date.now(),
        lastUsedAt: null,
      };
      st.appPasswords.push(rec as never);
      return ok({ appPassword: rec, password }, 201);
    }
    default:
      break;
  }
  let m = /^\/v1\/passkeys\/([^/]+)$/.exec(r.path);
  if (m) {
    const p = st.passkeys.find((x) => x.passkeyId === decodeURIComponent(m![1]!));
    if (!p) fail(404, "not_found");
    if (r.method === "PATCH") {
      p!.name = String(body.name ?? p!.name).slice(0, 64);
      return ok(publicPasskey(p!));
    }
    if (r.method === "DELETE") {
      requireStepUp(ws);
      if (st.passkeys.length === 1 && r.query.get("force") !== "1") fail(409, "invalid_state", { state: "last_passkey" }, "last passkey");
      st.passkeys = st.passkeys.filter((x) => x !== p);
      // auth.md §5: deleting a passkey revokes the web sessions created with it.
      for (const w of [...st.webSessions.values()]) {
        if (w.passkeyId !== p!.passkeyId) continue;
        st.webSessions.delete(w.secret);
        closeSession(w.webSessionId);
      }
      return noContent();
    }
  }
  m = /^\/v1\/web-sessions\/([^/]+)$/.exec(r.path);
  if (m && r.method === "DELETE") {
    const target = [...st.webSessions.values()].find((x) => x.webSessionId === decodeURIComponent(m![1]!));
    if (!target) fail(404, "not_found");
    if (target!.webSessionId !== ws?.webSessionId) requireStepUp(ws);
    st.webSessions.delete(target!.secret);
    closeSession(target!.webSessionId);
    return noContent();
  }
  m = /^\/v1\/app-passwords\/([^/]+)$/.exec(r.path);
  if (m && r.method === "DELETE") {
    const before = st.appPasswords.length;
    st.appPasswords = st.appPasswords.filter((x) => x.appPasswordId !== decodeURIComponent(m![1]!));
    if (st.appPasswords.length === before) fail(404, "not_found");
    return noContent();
  }
  m = /^\/v1\/admin-token-requests\/([^/]+)$/.exec(r.path);
  if (m && r.method === "GET") {
    const req = st.adminRequests.get(decodeURIComponent(m[1]!));
    if (!req) fail(404, "not_found");
    return ok(webView(req!));
  }
  m = /^\/v1\/admin-token-requests\/([^/]+)\/(approve|deny)$/.exec(r.path);
  if (m && r.method === "POST") {
    const req = st.adminRequests.get(decodeURIComponent(m[1]!));
    if (!req) fail(404, "not_found");
    if (req!.state !== "pending") fail(409, "invalid_state");
    if (m[2] === "deny") {
      req!.state = "denied";
      return ok(webView(req!));
    }
    requireStepUp(ws);
    if (body.userCode !== req!.userCode) fail(401, "code_invalid");
    req!.state = "approved";
    return ok(webView(req!));
  }
  return null;
}

/** files-api.md §15: what the web sees of an admin-token request, never `userCode` or the token. */
function webView(req: { state: string; record: Record<string, unknown> }): Record<string, unknown> {
  const { userCode: _code, token: _token, tokenExpiresAt: _expires, ...rest } = req.record;
  return { ...rest, state: req.state };
}
