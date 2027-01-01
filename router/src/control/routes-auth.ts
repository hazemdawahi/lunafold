// Auth routes (files-api.md §15, auth.md §2–§7, §11): bootstrap, recovery, codes, passkeys, web sessions, app
// passwords, admin-token requests.
import {
  generateAuthenticationOptions,
  generateRegistrationOptions,
  verifyAuthenticationResponse,
  verifyRegistrationResponse,
} from "@simplewebauthn/server";
import { isoBase64URL } from "@simplewebauthn/server/helpers";
import { DEFAULTS, OWNER_YES_MODES, ownerYesStatement, type AdminTokenRequest, type AppPassword, type OwnerYes, type Passkey } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { ownerKeyStatement, ownerKeyText } from "../../../contracts/ts/src/values.ts";
import { base64url, fromBase64url, newAppPassword, newSecret, newUserCode, normalizeAppPassword, randomBytes, sha256Hex, timingSafeEqualString } from "../lib/crypto.ts";
import { newId } from "../lib/ids.ts";
import { clearSessionCookieHeader } from "../lib/http.ts";
import { isRecord } from "../lib/json.ts";
import { sha256HexSync } from "../lib/sha256.ts";
import type { App } from "./app.ts";
import { webSessionView, type StoredWebSession } from "./auth.ts";
import { sessionsOff } from "./background.ts";
import {
  bodyOf,
  DISPLAY_NAME,
  forbid,
  invalid,
  isAdmin,
  isDevice,
  isWeb,
  notFound,
  optBool,
  optStr,
  queryBool,
  reply,
  requireStepUp,
  route,
  str,
  type Req,
  type Route,
} from "./http.ts";
import { LIST_ANEW } from "./lists.ts";
import { endYes, giveYes, standingYes } from "./owner-yes.ts";
import { forgetServer } from "./power/host.ts";
import { removeDevice } from "./routes-misc.ts";
import { endOrders } from "./sessions/device.ts";
import { tellValuesChanged } from "./values.ts";

export interface StoredPasskey extends Passkey {
  credentialId: string;
  publicKey: string;
  counter: number;
  /** The computer whose code made it, also through another passkey: it ends with that computer (auth.md §13.1, D-1612). */
  madeBy?: string | undefined;
}

interface Ceremony {
  type: "register" | "login" | "values-yes" | "join-yes";
  challenge: string;
  createdAt: number;
  setupCodeHash?: string;
  sessionHash?: string;
  /** The text whose hash is the challenge, and the one passkey that is asked: its answer is a yes too (auth.md §4.6). */
  yes?: { statement: string; passkeyId: string };
  /** The owner's key that the text's nonce names (values.md §11.2). */
  names?: { sealKey: string; mix: string };
  /** The page got the wrapped key of this passkey, the one that is asked, to open it (values.md §11.4). */
  opens?: string;
}

/**
 * What a passkey signs a text about, by the text's `lunafold` field, and the ceremony that asks for it (auth.md §4.6).
 * askForYes and verifyAssertion serve every row, and the answer to one row never counts as the answer to another.
 */
const YES_CEREMONIES = { "owner-yes": "login", "values-yes": "values-yes", join: "join-yes", "owner-key": "login" } as const;
export type YesAbout = keyof typeof YES_CEREMONIES;
const aboutOf = (statement: string) => (JSON.parse(statement) as { lunafold: YesAbout }).lunafold;
const sha256 = async (text: string) => new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(text)));

interface StoredAppPassword extends AppPassword {}

const SUPPORTED_ALGS = [-8, -7, -257];
const codeInvalid = () => new FilesError("code_invalid", "the code is unknown, used or expired");

// -- shared helpers --------------------------------------------------------------------------

export function passkeys(app: App): StoredPasskey[] {
  return app.db
    .all<{ data: string }>("SELECT data FROM passkey")
    .map((r) => JSON.parse(r.data) as StoredPasskey)
    .sort((a, b) => a.createdAt - b.createdAt);
}

const passkeyView = (p: StoredPasskey): Passkey => ({
  passkeyId: p.passkeyId,
  name: p.name,
  createdAt: p.createdAt,
  lastUsedAt: p.lastUsedAt,
  backedUp: p.backedUp,
  deviceType: p.deviceType,
  transports: p.transports,
});

export function appPasswords(app: App): StoredAppPassword[] {
  return app.db
    .all<{ data: string }>("SELECT data FROM apppw")
    .map((r) => JSON.parse(r.data) as StoredAppPassword)
    .sort((a, b) => a.createdAt - b.createdAt);
}

/** A one-time code (setup or enrollment) by its hash, or null. It waits for nothing, so whoever uses it up at once is alone. */
export function findCode(app: App, code: string, kind: "setup" | "enroll", at: number): { hash: string; data: Record<string, unknown> } | null {
  const hash = sha256HexSync(code);
  const row = app.db.one<{ kind: string; expires_at: number; data: string }>("SELECT kind, expires_at, data FROM code WHERE hash = ?", hash);
  if (row === null || row.kind !== kind || row.expires_at <= at) return null;
  return { hash, data: JSON.parse(row.data) as Record<string, unknown> };
}

/**
 * Codes go with the passkey or the computer that made them, one for a server with that server, and that of a copy with the
 * server that it copied (auth.md §3).
 */
export function endCodesOf(app: App, id: string): void {
  app.db.run("DELETE FROM code WHERE ? IN (json_extract(data, '$.by'), json_extract(data, '$.server'), json_extract(data, '$.copyOf'))", id);
}

/**
 * `findCode`, or `code_invalid` (counted, auth.md §10) when unusable. A valid code always passes; only failing attempts
 * above `codeFailuresMax` get `429 rate_limited`.
 */
function takeCode(req: Req, code: string, kind: "setup" | "enroll"): { hash: string; data: Record<string, unknown> } {
  const found = findCode(req.app, code, kind, req.at);
  if (found === null) throw req.app.rate.fail("code", req.call.auth.ip, req.at, codeInvalid());
  return found;
}

export function storeCeremony(app: App, c: Ceremony): string {
  const id = newId("cer_", c.createdAt);
  app.db.tx(() => {
    app.db.run("DELETE FROM ceremony WHERE created_at <= ?", c.createdAt - DEFAULTS.webauthnChallengeTtlMs);
    const open = app.db.one<{ n: number }>("SELECT count(*) AS n FROM ceremony")!.n;
    if (open >= DEFAULTS.webauthnOpenCeremoniesMax) {
      // auth.md §10: open ceremonies are capped, oldest dropped, and first those that nobody signed in asked for.
      app.db.run(
        "DELETE FROM ceremony WHERE id IN (SELECT id FROM ceremony ORDER BY json_extract(data, '$.sessionHash') IS NOT NULL, created_at, id LIMIT ?)",
        open - DEFAULTS.webauthnOpenCeremoniesMax + 1,
      );
    }
    app.db.run("INSERT INTO ceremony (id, created_at, data) VALUES (?, ?, ?)", id, c.createdAt, JSON.stringify(c));
  });
  return id;
}

/** Ends the open ceremonies for a yes about this, or those of them whose text `which` picks: nobody can answer them now. */
export function dropYesCeremonies(app: App, about: YesAbout, which: (statement: string) => boolean = () => true): void {
  for (const { id, data } of app.db.all<{ id: string; data: string }>("SELECT id, data FROM ceremony")) {
    const { yes } = JSON.parse(data) as Ceremony;
    if (yes === undefined || aboutOf(yes.statement) !== about || !which(yes.statement)) continue;
    app.db.run("DELETE FROM ceremony WHERE id = ?", id);
  }
}

/** Single use: the ceremony is deleted whether verification succeeds or not. */
function takeCeremony(app: App, id: string, type: Ceremony["type"], at: number): Ceremony | null {
  const row = app.db.one<{ data: string }>("SELECT data FROM ceremony WHERE id = ?", id);
  if (row === null) return null;
  app.db.run("DELETE FROM ceremony WHERE id = ?", id);
  const c = JSON.parse(row.data) as Ceremony;
  if (c.type !== type || at - c.createdAt > DEFAULTS.webauthnChallengeTtlMs) return null;
  return c;
}

export function currentSession(req: Req) {
  const p = req.principal;
  if (!isWeb(p)) throw new FilesError("unauthorized", "a web session is required", { reason: "missing" });
  const s = req.app.auth.webSessionById(p.id);
  if (s === null) throw new FilesError("unauthorized", "the web session ended", { reason: "revoked" });
  return s;
}

// -- bootstrap and recovery (auth.md §6) ----------------------------------------------------------

async function bootstrap(req: Req) {
  const { app, at } = req;
  const secret = app.env.LUNAFOLD_BOOTSTRAP_SHA256 ?? "";
  if (!/^[0-9a-f]{64}$/.test(secret)) throw new FilesError("bootstrap_disabled", "no bootstrap token is configured");
  const token = req.bootstrapToken;
  if (token === undefined) throw new FilesError("unauthorized", "a bootstrap token is required", { reason: "missing" });
  // auth.md §10: the token is checked first; only failing attempts count (and get 429 above codeFailuresMax).
  const hash = await sha256Hex(token);
  if (!timingSafeEqualString(hash, secret)) throw app.rate.fail("code", req.call.auth.ip, at, codeInvalid());
  const b = bodyOf(req);
  const recover = optBool(b, "recover") === true;
  const laptop = isRecord(b["laptop"]) ? b["laptop"] : null;
  if (laptop === null) throw invalid("laptop", "required");
  const laptopInfo = {
    name: str(laptop, "name", { min: 1, max: DEFAULTS.deviceNameMaxChars }),
    appVersion: str(laptop, "appVersion", { max: 64 }),
    os: str(laptop, "os", { max: 16 }),
    arch: str(laptop, "arch", { max: 16 }),
  };
  const used = app.db.getMeta<string[]>("bootstrap_used") ?? [];
  const dep = app.deployment();
  if (!recover) {
    if (dep !== null) throw new FilesError("already_bootstrapped", "this deployment is already set up");
  } else {
    if (dep === null) throw new FilesError("invalid_state", "nothing to recover: the deployment is not set up", { state: "not_bootstrapped" });
    if (used.includes(hash)) throw app.rate.fail("code", req.call.auth.ip, at, codeInvalid());
    const those = optStr(b, "passkeys", { pattern: /^(none|delete)$/ });
    // Without `passkeys` it takes over, which setup does for `--recover` alone. "none" says that nobody has begun here.
    if (those === "none" && app.trustList() !== null) throw new FilesError("invalid_state", "a computer of this deployment made its list of machines", { state: "listed" });
    if (those === "none" && passkeys(app).length > 0) {
      throw new FilesError("invalid_state", "somebody has a passkey of this deployment", { state: "passkey_exists" });
    }
    return recoverDeployment(req, hash, used, laptopInfo, those === "delete");
  }
  const space = isRecord(b["space"]) ? b["space"] : null;
  const machine = isRecord(b["machine"]) ? b["machine"] : null;
  if (space === null) throw invalid("space", "required");
  if (machine === null) throw invalid("machine", "required");
  const spaceName = str(space, "name", DISPLAY_NAME);
  const caseInsensitive = space["caseInsensitive"] === undefined ? true : optBool(space, "caseInsensitive")!;
  const provider = str(machine, "provider", { pattern: /^(fly|own|none)$/ });
  const machineName = provider === "none" ? "" : str(machine, "name", { min: 1, max: DEFAULTS.deviceNameMaxChars });

  const deploymentId = newId("dep_", at);
  let created!: ReturnType<App["devices"]["create"]>;
  let spaceView!: ReturnType<App["files"]["createSpace"]>;
  let machineDevice: ReturnType<App["devices"]["create"]> | null = null;
  app.db.tx(() => {
    app.db.setMeta("deployment", { deploymentId, createdAt: at });
    app.db.setMeta("owner_user_id", base64url(randomBytes(32)));
    app.db.setMeta("bootstrap_used", [...used, hash]);
    spaceView = app.files.createSpace({ name: spaceName, caseInsensitive }, at);
    created = app.devices.create("laptop", laptopInfo.name, at, { ...laptopInfo, primary: true });
    if (provider === "fly") machineDevice = app.devices.create("machine", machineName, at, { wholeFolder: { at, by: created.deviceId } });
  });
  const laptopToken = await app.auth.issueDeviceToken(created.deviceId, at);
  const admin = await app.auth.issueAdminToken(created.deviceId, at);
  let machineOut: unknown = null;
  if (machineDevice !== null) {
    const md: ReturnType<App["devices"]["create"]> = machineDevice;
    machineOut = { device: app.deviceView(md), token: await app.auth.issueDeviceToken(md.deviceId, at) };
  } else if (provider === "own") {
    machineOut = mintEnrollmentCode(app, machineName, at, { by: created.deviceId, server: "none" });
  }
  app.warnings.security("bootstrap", { deviceId: created.deviceId }, at);
  app.statusChanged();
  return reply(201, {
    deploymentId,
    laptop: { device: app.deviceView(created), token: laptopToken },
    admin: { token: admin.token },
    machine: machineOut,
    space: spaceView,
  });
}

/** `takeBack`: whoever had the deployment before keeps no passkey either, and nothing that he ordered runs any more (D-643). */
async function recoverDeployment(req: Req, hash: string, used: string[], laptopInfo: { name: string; appVersion: string; os: string; arch: string }, takeBack: boolean) {
  const { app, at } = req;
  const dep = app.deployment()!;
  let laptop = app.devices.primaryLaptop();
  app.db.tx(() => {
    app.db.setMeta("bootstrap_used", [...used, hash]);
    // SEC-5: every admin token, web session, app password and device token goes. Pending setup and enrollment codes and
    // open WebAuthn ceremonies are unredeemed grants of a passkey or a device token, so they go too.
    // The tokens of a removed device keep their rows: they open nothing and go on answering `revoked` (D-546).
    app.db.run("DELETE FROM cred WHERE kind <> 'device' OR subject NOT IN (SELECT id FROM device WHERE json_extract(data, '$.revokedAt') IS NOT NULL)");
    app.db.run("DELETE FROM websess");
    for (const pw of appPasswords(app)) app.files.dropPrincipalState("app_password", pw.appPasswordId);
    app.db.run("DELETE FROM apppw");
    app.db.run("DELETE FROM atr");
    app.db.run("DELETE FROM code");
    app.adds.endAll(at);
    app.db.run("DELETE FROM ceremony");
    app.db.setMeta(LIST_ANEW, at);
    app.notify.wipe();
    app.values.dropYeses(null);
    app.computers.dropYeses(null);
    app.ownerKeys.drop(null);
    app.joins.wipe(at);
    app.forwards.clear();
    if (laptop === null) laptop = app.devices.create("laptop", laptopInfo.name, at, { ...laptopInfo, primary: true });
    // The new computer gets the old one's identity, whose process may still run a reply: a `bootId` that is no one's
    // makes its sessions wait for that, also when the old one never named its system (modes.md §2).
    // Nothing that the old one had of the values is on it (values.md §10.2).
    else {
      app.computers.startsOver(laptop.deviceId);
      // Its private projects are on a computer that is no device here any more (keep-here.md §5).
      app.db.run("UPDATE kept SET data = json_set(data, '$.deviceId', ?) WHERE json_extract(data, '$.deviceId') = ?", newId("dev_", at), laptop.deviceId);
      app.keep.reset();
      const { sealKey: _key, valuesHeldUntil: _until, valuesApart: _apart, network: _network, ...rest } = laptop;
      app.devices.save({ ...rest, ...laptopInfo, primary: true, bootId: laptop.bootId ?? "", valuesSince: at });
    }
    if (takeBack) {
      app.db.run("DELETE FROM passkey");
      endOrders(app.sessions, at);
    }
    endYes(app, at);
  });
  app.hub.closeAll(4401, "unauthorized");
  for (const d of app.devices.active()) if (d.kind === "machine") forgetServer(app, d.deviceId, at);
  app.startKeys.removeAll(at);
  const device = app.devices.get(laptop!.deviceId)!;
  // The computer that recovers may have joined before. It is not that device any more, as when it joins again (§4.7).
  for (const d of app.devices.active()) if (d.kind === "laptop" && d.deviceId !== device.deviceId && d.name === device.name) removeDevice(app, d, at);
  // Now that its own name is free: a server, or another computer, keeps the one that it has (D-618).
  const name = app.devices.freeName(device.name, device);
  if (name !== device.name) app.devices.save(Object.assign(device, { name }));
  const token = await app.auth.issueDeviceToken(device.deviceId, at);
  const admin = await app.auth.issueAdminToken(device.deviceId, at, undefined, { recovery: true });
  app.warnings.security("recovery", { deviceId: device.deviceId }, at);
  app.statusChanged();
  return reply(201, {
    deploymentId: dep.deploymentId,
    laptop: { device: app.deviceView(device), token },
    admin: { token: admin.token },
    machine: null,
    space: app.files.firstSpace(),
  });
}

/**
 * `by`: the computer whose admin token makes it. `server`: the one that it gives a new token, or "none" for a new one
 * (D-615). `copyOf` (D-403): the code of a server that runs as `instanceId` on a copy of that machine; one code at a time.
 */
function mintEnrollmentCode(app: App, name: string, at: number, about: { by: string; server: string } | { copyOf: string; instanceId: string }) {
  const code = newSecret("lfe_");
  const expiresAt = at + DEFAULTS.enrollmentCodeTtlMs;
  if ("instanceId" in about) app.db.run("DELETE FROM code WHERE kind = 'enroll' AND json_extract(data, '$.instanceId') = ?", about.instanceId);
  app.db.run("INSERT INTO code (hash, kind, expires_at, data) VALUES (?, 'enroll', ?, ?)", sha256HexSync(code), expiresAt, JSON.stringify({ name, ...about }));
  return { enrollmentCode: code, expiresAt };
}

// -- setup codes, admin token rotation --------------------------------------------------------------

function setupCode(req: Req) {
  const { app, at, principal: p } = req;
  // A computer of the list may ask at any time (auth.md §13.1). Without a list that is the page's and the admin's.
  if (isDevice(p) && app.lists.newest() === null) forbid("this hub has no list of machines", { required: ["web", "admin"] });
  if (isAdmin(p)) {
    if (passkeys(app).length > 0) forbid("admin tokens mint setup codes only while no passkey exists (auth.md §4.2)");
  } else {
    requireStepUp(req);
  }
  const by = isAdmin(p) ? p.issuer : isDevice(p) ? p.id : currentSession(req).session.passkeyId;
  // Who removes a computer from the list ends what it let in, also with an admin token of its own.
  const madeBy = isWeb(p) ? makerOf(app, by) : app.lists.newest() === null ? undefined : by;
  // A computer has one unused code at most: a new one takes the place of the last.
  if (isDevice(p)) app.db.run("DELETE FROM code WHERE kind = 'setup' AND json_extract(data, '$.by') = ?", by);
  const code = newSecret("lfs_");
  const expiresAt = at + DEFAULTS.setupCodeTtlMs;
  app.db.run("INSERT INTO code (hash, kind, expires_at, data) VALUES (?, 'setup', ?, ?)", sha256HexSync(code), expiresAt, JSON.stringify({ by, madeBy }));
  app.warnings.security("setup_code_created", {}, at, by);
  return reply(201, { code, url: `${app.origin}/setup#code=${code}`, expiresAt });
}

async function rotateAdminToken(req: Req) {
  const p = req.principal;
  if (!isAdmin(p)) forbid("admin token required");
  const next = await req.app.auth.issueAdminToken(p.issuer, req.at, p.expiresAt, { recovery: p.recovery === true });
  req.app.auth.revokeAdminToken(p.credHash);
  req.app.warnings.security("admin_token_rotated", { deviceId: p.issuer }, req.at);
  return reply(200, { token: next.token });
}

// -- passkeys (auth.md §2) --------------------------------------------------------------------

async function registerOptions(req: Req) {
  const { app, at } = req;
  const b = bodyOf(req);
  const setup = optStr(b, "setupCode", { max: 200 });
  const ceremony: Ceremony = { type: "register", challenge: "", createdAt: at };
  if (setup !== undefined) {
    ceremony.setupCodeHash = takeCode(req, setup, "setup").hash;
  } else {
    const s = currentSession(req);
    requireStepUp(req);
    ceremony.sessionHash = s.hash;
  }
  const userId = app.db.getMeta<string>("owner_user_id");
  if (userId === null) throw new FilesError("invalid_state", "the deployment is not set up", { state: "not_bootstrapped" });
  const options = await generateRegistrationOptions({
    rpName: "Lunafold",
    rpID: app.rpId,
    userName: "owner",
    userDisplayName: "Lunafold owner",
    userID: fromBase64url(userId) as Uint8Array<ArrayBuffer>,
    attestationType: "none",
    authenticatorSelection: { residentKey: "required", userVerification: "required" },
    supportedAlgorithmIDs: SUPPORTED_ALGS,
    excludeCredentials: passkeys(app).map((p) => ({ id: p.credentialId, transports: p.transports as never })),
    timeout: DEFAULTS.webauthnTimeoutMs,
    // Some passkeys have a `prf` only when it was asked for as they were made (values.md §11.2).
    ...(app.ownerKeys.max === 0 ? {} : { extensions: { prf: {} } }),
  });
  ceremony.challenge = options.challenge;
  return reply(200, { ceremonyId: storeCeremony(app, ceremony), optionsJSON: options });
}

async function registerVerify(req: Req) {
  const { app, at } = req;
  const b = bodyOf(req);
  const ceremonyId = str(b, "ceremonyId", { max: 64 });
  const name = optStr(b, "name", DISPLAY_NAME);
  if (!isRecord(b["response"])) throw invalid("response", "required");
  const c = takeCeremony(app, ceremonyId, "register", at);
  if (c === null) throw invalid("ceremonyId", "unknown_or_expired");
  if (c.sessionHash !== undefined) {
    const s = currentSession(req);
    if (s.hash !== c.sessionHash) forbid("the ceremony belongs to another web session");
    requireStepUp(req);
  }
  let verification;
  try {
    verification = await verifyRegistrationResponse({
      response: b["response"] as never,
      expectedChallenge: c.challenge,
      expectedOrigin: app.origin,
      expectedRPID: app.rpId,
      requireUserVerification: true,
      supportedAlgorithmIDs: SUPPORTED_ALGS,
    });
  } catch {
    throw invalid("response", "verification_failed");
  }
  if (!verification.verified || verification.registrationInfo === undefined) throw invalid("response", "verification_failed");
  const info = verification.registrationInfo;
  const existing = passkeys(app);
  const passkey: StoredPasskey = {
    passkeyId: newId("psk_", at),
    name: name ?? `Passkey ${existing.length + 1}`,
    createdAt: at,
    lastUsedAt: null,
    backedUp: info.credentialBackedUp,
    deviceType: info.credentialDeviceType,
    transports: (info.credential.transports ?? []) as string[],
    credentialId: info.credential.id,
    publicKey: base64url(info.credential.publicKey),
    counter: info.credential.counter,
  };
  app.db.tx(() => {
    if (c.setupCodeHash !== undefined) {
      // The setup code is consumed atomically with the passkey insert (auth.md §2).
      const code = app.db.one<{ data: string }>("SELECT data FROM code WHERE hash = ? AND kind = 'setup' AND expires_at > ?", c.setupCodeHash, at);
      if (code === null) throw codeInvalid();
      app.db.run("DELETE FROM code WHERE hash = ?", c.setupCodeHash);
      passkey.madeBy = (JSON.parse(code.data) as { madeBy?: string }).madeBy;
    } else passkey.madeBy = makerOf(app, currentSession(req).session.passkeyId);
    app.db.run("INSERT INTO passkey (id, cred_id, data) VALUES (?, ?, ?)", passkey.passkeyId, passkey.credentialId, JSON.stringify(passkey));
    // Every device learns the new key (auth.md §4.5). Inside the transaction: a key that cannot be told to them would
    // keep them all out at their next welcome, so it is not kept.
    app.settingsChanged();
  });
  app.warnings.security("passkey_registered", { passkeyId: passkey.passkeyId, name: passkey.name }, at);
  if (c.setupCodeHash === undefined) {
    const s = currentSession(req);
    return reply(201, { passkey: passkeyView(passkey), webSession: webSessionView(s.session, s.session.webSessionId) });
  }
  const created = await app.auth.createWebSession(passkey.passkeyId, req.call.auth.userAgent, at);
  req.cookies.push(created.cookie);
  return reply(201, { passkey: passkeyView(passkey), webSession: webSessionView(created.session, created.session.webSessionId) });
}

async function loginOptions(req: Req) {
  const { app, at } = req;
  const b = bodyOf(req);
  const stepUp = b["stepUp"] === true;
  const { ownerKeys } = app;
  const offered = ownerKeys.offered(b);
  const opens = ownerKeys.max > 0 && b["openOwnerKey"] === true;
  if (offered !== undefined && !stepUp) throw invalid("ownerKey", "needs_step_up");
  if (opens && (!stepUp || offered !== undefined || b["ownerYes"] === true)) throw invalid("openOwnerKey", stepUp ? "alone" : "needs_step_up");
  if (b["ownerYes"] === true) {
    if (!stepUp) throw invalid("ownerYes", "needs_step_up");
    if (!app.sessionsOn && currentSession(req)) throw sessionsOff(); // without a web session it is still 401
    return reply(200, await askForYes(req, "owner-yes", (by) => ownerYesStatement({ ...by, modes: { claude: [...OWNER_YES_MODES] } })));
  }
  const ceremony: Ceremony = { type: "login", challenge: "", createdAt: at };
  const session = stepUp ? currentSession(req) : null;
  if (session !== null && offered !== undefined && ownerKeys.room(session.session.passkeyId)) return reply(200, await askForYes(req, "owner-key", ownerKeyStatement));
  if (session !== null) ceremony.sessionHash = session.hash;
  const toOpen = opens ? ownerKeys.first() : null;
  if (toOpen !== null) ceremony.opens = toOpen.passkeyId;
  const signer = passkeys(app).find((p) => p.passkeyId === toOpen?.passkeyId);
  const options = await generateAuthenticationOptions({
    rpID: app.rpId,
    ...(signer === undefined ? {} : { allowCredentials: [allowed(signer)] }),
    userVerification: "required",
    timeout: DEFAULTS.webauthnTimeoutMs,
  });
  ceremony.challenge = options.challenge;
  // At any other step-up the page may offer a key for the passkey of this session.
  const asked = toOpen?.passkeyId ?? (opens ? undefined : session?.session.passkeyId);
  const ask = asked === undefined ? undefined : ownerKeys.ask(asked, undefined, opens);
  return reply(200, { ceremonyId: storeCeremony(app, ceremony), optionsJSON: options, ...(ask === undefined ? {} : { ownerKey: ask }) });
}

const allowed = (p: StoredPasskey) => ({ id: p.credentialId, transports: p.transports as never });

/**
 * Asks for a yes of the owner (auth.md §4.6): this web session's next touch of the deployment's oldest passkey, which the
 * most devices know, signs the hash of the text that `write` makes. A new computer knows none of them, so for `join` it is
 * the one of the web session, which is in the owner's hand; so it is for `owner-key`. The text can name an owner's key that
 * the page offers (values.md §11.2). `opens`: the yes is for a computer's values, so the page may open that key with it.
 */
export async function askForYes(req: Req, about: YesAbout, write: (by: { deploymentId: string; passkeyId: string; at: number; nonce: string }) => string, opens = false) {
  const { app, at } = req;
  const { hash: sessionHash, session } = currentSession(req);
  const signer = passkeys(app).find((p) => (about !== "join" && about !== "owner-key") || p.passkeyId === session.passkeyId) ?? notFound("no passkey");
  const { passkeyId } = signer;
  const offered = app.ownerKeys.offered(bodyOf(req));
  const ask = app.ownerKeys.ask(passkeyId, offered, opens);
  const names = ask?.do === "keep" ? { sealKey: offered!, mix: ask.mix } : undefined;
  const nonce = base64url(names === undefined ? randomBytes(32) : await sha256(ownerKeyText(names.sealKey, names.mix)));
  const statement = write({ deploymentId: app.deployment()!.deploymentId, passkeyId, at, nonce });
  const optionsJSON = await generateAuthenticationOptions({
    rpID: app.rpId,
    challenge: await sha256(statement),
    allowCredentials: [allowed(signer)],
    userVerification: "required",
    timeout: DEFAULTS.webauthnTimeoutMs,
  });
  const more = { ...(names === undefined ? {} : { names }), ...(ask?.do === "open" ? { opens: passkeyId } : {}) };
  const ceremonyId = storeCeremony(app, { type: YES_CEREMONIES[about], challenge: optionsJSON.challenge, createdAt: at, sessionHash, yes: { statement, passkeyId }, ...more });
  return { ceremonyId, optionsJSON, statement, ...(ask === undefined ? {} : { ownerKey: ask }) };
}

/**
 * The one check of a passkey's assertion (a `LoginVerifyRequest`): against its open ceremony of this type, which it uses
 * up. Everything that is wrong with it is a failed sign-in (auth.md §10). One that a web session asked for counts only
 * there, and steps it up whatever it signed (§4.4). `yes` is the text that it signed, if the ceremony had one, with the
 * bytes that were checked in the one form the contracts have for them: base64url with no padding.
 */
export async function verifyAssertion(req: Req, type: "login" | "values-yes" | "join-yes"): Promise<{ passkey: StoredPasskey; session: StoredWebSession | null; yes: OwnerYes | null }> {
  const { app, at } = req;
  const ip = req.call.auth.ip;
  const b = bodyOf(req);
  const ceremonyId = str(b, "ceremonyId", { max: 64 });
  const response = b["response"];
  if (!isRecord(response) || typeof response["id"] !== "string") throw invalid("response", "required");
  const wrapped = app.ownerKeys.wrapped(b);
  const failed = () => app.rate.fail("login", ip, at, new FilesError("unauthorized", "passkey sign-in failed"));
  const c = takeCeremony(app, ceremonyId, type, at);
  // The computer took a new number while the face was asked: the page asks for that one, and stays signed in.
  if (c === null && type === "join-yes") throw new FilesError("invalid_state", "this question is over", { state: "asks" });
  if (c === null) throw failed();
  const row = app.db.one<{ data: string }>("SELECT data FROM passkey WHERE cred_id = ?", response["id"]);
  if (row === null) throw failed();
  const passkey = JSON.parse(row.data) as StoredPasskey;
  if ((c.yes?.passkeyId ?? c.opens ?? passkey.passkeyId) !== passkey.passkeyId) throw failed();
  let result;
  try {
    result = await verifyAuthenticationResponse({
      response: response as never,
      expectedChallenge: c.challenge,
      expectedOrigin: app.origin,
      expectedRPID: app.rpId,
      credential: {
        id: passkey.credentialId,
        publicKey: fromBase64url(passkey.publicKey) as Uint8Array<ArrayBuffer>,
        counter: passkey.counter,
        transports: passkey.transports as never,
      },
      requireUserVerification: true,
    });
  } catch {
    throw failed();
  }
  if (!result.verified) throw failed();
  passkey.counter = result.authenticationInfo.newCounter;
  passkey.lastUsedAt = at;
  app.db.run("UPDATE passkey SET data = ? WHERE id = ?", JSON.stringify(passkey), passkey.passkeyId);
  let session: StoredWebSession | null = null;
  if (c.sessionHash !== undefined) {
    const s = currentSession(req);
    if (s.hash !== c.sessionHash) forbid("the ceremony belongs to another web session");
    session = s.session;
    session.stepUpAt = at;
    if (c.opens !== undefined) session.opened = { passkeyId: c.opens, at };
    app.auth.saveWebSession(s.hash, session);
  }
  if (c.yes === undefined) return { passkey, session, yes: null };
  const signed = response["response"] as Record<string, string>;
  const part = (name: string) => isoBase64URL.fromBuffer(isoBase64URL.toBuffer(signed[name]!));
  const yes = { statement: c.yes.statement, clientDataJSON: part("clientDataJSON"), authenticatorData: part("authenticatorData"), signature: part("signature") };
  // Without the wrapped half, as when the passkey gave no `prf`, there is no key, and the yes counts all the same.
  if (c.names !== undefined && wrapped !== undefined && app.run(() => app.ownerKeys.keep({ passkeyId: passkey.passkeyId, ...c.names!, wrapped }, yes))) {
    tellValuesChanged(app, (d) => d.kind === "laptop"); // values.md §4.3
  }
  return { passkey, session, yes };
}

async function loginVerify(req: Req) {
  const { app, at } = req;
  const { passkey, session, yes } = await verifyAssertion(req, "login");
  if (yes !== null && aboutOf(yes.statement) === "owner-yes") giveYes(app, yes, passkey);
  if (session !== null) return reply(200, { webSession: webSessionView(session, session.webSessionId) });
  const created = await app.auth.createWebSession(passkey.passkeyId, req.call.auth.userAgent, at);
  req.cookies.push(created.cookie);
  return reply(200, { webSession: webSessionView(created.session, created.session.webSessionId) });
}

function logout(req: Req) {
  const s = currentSession(req);
  req.app.db.run("DELETE FROM websess WHERE hash = ?", s.hash);
  req.app.notify.sender.drop((a) => a.wssId === s.session.webSessionId);
  req.app.hub.closeViewer(s.session.webSessionId, 4401, "unauthorized");
  req.cookies.push(clearSessionCookieHeader());
  // files-api.md §15: a file that was shown in the page can still be in the browser's own cache.
  return reply(204, undefined, { headers: [["Clear-Site-Data", '"cache"']] });
}

function me(req: Req) {
  const s = currentSession(req);
  return reply(200, { webSession: webSessionView(s.session, s.session.webSessionId), passkeyId: s.session.passkeyId });
}

function listPasskeys(req: Req) {
  const all = passkeys(req.app).map(passkeyView);
  if (all.length === 0 && isAdmin(req.principal)) req.app.quota.check(req.at); // setup waits for the first one, and none can come today (D-1126)
  return reply(200, { passkeys: all });
}

function renamePasskey(req: Req) {
  const name = str(bodyOf(req), "name", DISPLAY_NAME);
  const p = passkeys(req.app).find((x) => x.passkeyId === req.params["id"]) ?? notFound("no such passkey");
  p.name = name;
  req.app.db.run("UPDATE passkey SET data = ? WHERE id = ?", JSON.stringify(p), p.passkeyId);
  return reply(200, passkeyView(p));
}

function deletePasskey(req: Req) {
  const { app, at } = req;
  // auth.md §4.2, §6: a web session with a fresh step-up, or the admin token a recovery minted (until it expires).
  if (isAdmin(req.principal) && req.principal.recovery !== true) forbid("only a web session or a recovery admin token deletes passkeys", { required: ["web"] });
  requireStepUp(req);
  const all = passkeys(app);
  const p = all.find((x) => x.passkeyId === req.params["id"]) ?? notFound("no such passkey");
  if (all.length === 1 && !queryBool(req.query, "force")) {
    throw new FilesError("invalid_state", "deleting the last passkey needs force=1", { state: "last_passkey" });
  }
  // auth.md §4.5: devices drop its key, and a yes it gave stands. But a recovery deletes the passkeys that the owner
  // does not know, and whoever has one could sign in and give a yes until now: that yes goes with it.
  endPasskey(app, p, at, isAdmin(req.principal) && standingYes(app)?.passkey.passkeyId === p.passkeyId);
  return reply(204);
}

/** A passkey ends with all that was opened with it. All of it or nothing. */
function endPasskey(app: App, p: StoredPasskey, at: number, itsYesToo: boolean): void {
  const sessions = app.auth.webSessions().filter((s) => s.session.passkeyId === p.passkeyId);
  app.db.tx(() => {
    app.db.run("DELETE FROM passkey WHERE id = ?", p.passkeyId);
    for (const s of sessions) app.db.run("DELETE FROM websess WHERE hash = ?", s.hash);
    // Also the addresses of its web sessions that expired before (auth.md §5).
    app.notify.sender.drop((a) => a.passkeyId === p.passkeyId);
    if (itsYesToo) endYes(app, at);
    else app.settingsChanged();
    app.values.dropYeses(p.passkeyId); // values.md §5.3
    app.computers.dropYeses(p.passkeyId);
    app.ownerKeys.drop(p.passkeyId); // values.md §11.5
    app.joins.passkeyGone(p.passkeyId, at);
    app.adds.passkeyGone(p.passkeyId, at);
    endCodesOf(app, p.passkeyId);
  });
  for (const s of sessions) app.hub.closeViewer(s.session.webSessionId, 4401, "unauthorized");
  app.warnings.security("passkey_deleted", { passkeyId: p.passkeyId }, at);
}

const makerOf = (app: App, passkeyId: string): string | undefined => passkeys(app).find((p) => p.passkeyId === passkeyId)?.madeBy;

/** The passkeys of a computer that is removed: they would open the page as before (auth.md §13.1). */
export function endPasskeysOf(app: App, deviceId: string, at: number): void {
  for (const p of passkeys(app)) if (p.madeBy === deviceId) endPasskey(app, p, at, false);
}

/** Every sign-in of the page ends, and its passkeys stay (auth.md §13.1). */
export function endSignIns(app: App): void {
  for (const { hash, session } of app.auth.webSessions()) {
    app.db.run("DELETE FROM websess WHERE hash = ?", hash);
    app.notify.sender.drop((a) => a.wssId === session.webSessionId);
    app.hub.closeViewer(session.webSessionId, 4401, "unauthorized");
  }
}

/** auth.md §4.5 (D-373): the owner takes his yes back. That grants nothing, so it needs no step-up. */
function takeYesBack(req: Req) {
  req.app.run(() => endYes(req.app, req.at));
  return reply(204);
}

// -- web sessions (auth.md §5) ----------------------------------------------------------------

function listWebSessions(req: Req) {
  const currentId = isWeb(req.principal) ? req.principal.id : null;
  const list = req.app.auth
    .webSessions()
    .map((s) => s.session)
    .sort((a, b) => b.lastUsedAt - a.lastUsedAt)
    .map((s) => webSessionView(s, currentId));
  return reply(200, { webSessions: list });
}

function deleteWebSession(req: Req) {
  const { app, at } = req;
  const p = req.principal;
  const target = app.auth.webSessionById(req.params["id"]!) ?? notFound("no such web session");
  if (!isWeb(p) || target.session.webSessionId !== p.id) {
    requireStepUp(req);
    app.warnings.security("web_session_revoked", { webSessionId: target.session.webSessionId }, at);
  } else {
    req.cookies.push(clearSessionCookieHeader());
  }
  app.db.run("DELETE FROM websess WHERE hash = ?", target.hash);
  app.notify.sender.drop((a) => a.wssId === target.session.webSessionId);
  app.hub.closeViewer(target.session.webSessionId, 4401, "unauthorized");
  return reply(204);
}

// -- app passwords (auth.md §7) ---------------------------------------------------------------

function listAppPasswords(req: Req) {
  return reply(200, { appPasswords: appPasswords(req.app) });
}

async function createAppPassword(req: Req) {
  const { app, at } = req;
  requireStepUp(req);
  const b = bodyOf(req);
  const name = str(b, "name", DISPLAY_NAME);
  const readOnly = optBool(b, "readOnly") ?? false;
  const rawSpaces = b["spaces"];
  let spaces: string[] | null = null;
  if (rawSpaces !== null && rawSpaces !== undefined) {
    if (!Array.isArray(rawSpaces) || rawSpaces.some((s) => typeof s !== "string")) throw invalid("spaces", "type");
    const known = new Set(app.files.spaces().map((s) => s.spaceId));
    for (const s of rawSpaces as string[]) if (!known.has(s)) throw invalid("spaces", "unknown_space");
    spaces = [...new Set(rawSpaces as string[])];
  }
  const password = newAppPassword();
  const normalized = normalizeAppPassword(password)!;
  const ap: StoredAppPassword = {
    appPasswordId: newId("apw_", at),
    name,
    hint: password.slice(-4),
    spaces,
    readOnly,
    createdAt: at,
    lastUsedAt: null,
  };
  app.db.run("INSERT INTO apppw (id, hash, data) VALUES (?, ?, ?)", ap.appPasswordId, await sha256Hex(normalized), JSON.stringify(ap));
  app.warnings.security("app_password_created", { appPasswordId: ap.appPasswordId, name }, at);
  return reply(201, { appPassword: ap, password });
}

function deleteAppPassword(req: Req) {
  const { app } = req;
  const id = req.params["id"]!;
  const row = app.db.one("SELECT id FROM apppw WHERE id = ?", id) ?? notFound("no such app password");
  void row;
  app.db.tx(() => {
    app.db.run("DELETE FROM apppw WHERE id = ?", id);
    app.files.dropPrincipalState("app_password", id);
  });
  return reply(204);
}

// -- admin-token requests (auth.md §4.1) ------------------------------------------------------------

/** The stored row always has the user code; only the requesting laptop ever sees it (files-api.md §15). */
type AtrRow = AdminTokenRequest & { userCode: string };

function loadAtr(app: App, id: string): AtrRow | null {
  const row = app.db.one<{ data: string }>("SELECT data FROM atr WHERE id = ?", id);
  return row === null ? null : (JSON.parse(row.data) as AtrRow);
}

function saveAtr(app: App, r: AtrRow): void {
  app.db.run("INSERT INTO atr (id, device_id, data) VALUES (?, ?, ?) ON CONFLICT (id) DO UPDATE SET data = excluded.data", r.requestId, r.deviceId, JSON.stringify(r));
}

function expireAtr(r: AtrRow, at: number): AtrRow {
  if ((r.state === "pending" || r.state === "approved") && at >= r.expiresAt) r.state = "expired";
  return r;
}

/** What a web session sees: never the user code (the owner types it) and never a token. */
function webAtrView(r: AtrRow): AdminTokenRequest {
  const { userCode: _code, token: _token, tokenExpiresAt: _expires, ...rest } = r;
  return rest;
}

function createAtr(req: Req) {
  const { app, at } = req;
  const p = req.principal;
  if (!isDevice(p) || p.deviceKind !== "laptop") forbid("only a laptop requests admin tokens");
  const purpose = str(bodyOf(req), "purpose", { min: 1, max: 80 });
  const open = app.db
    .all<{ data: string }>("SELECT data FROM atr WHERE device_id = ?", p.id)
    .map((r) => expireAtr(JSON.parse(r.data) as AtrRow, at))
    // A denied one keeps its place until it expires: else a program that asks again after each no rings without end.
    .filter((r) => r.state === "pending" || r.state === "approved" || (r.state === "denied" && at < r.expiresAt));
  if (open.length >= 3) {
    const soonest = Math.min(...open.map((r) => r.expiresAt));
    throw new FilesError("rate_limited", "at most 3 admin-token requests per device, with those denied in the last minutes", { retryAfterMs: Math.max(1000, soonest - at) });
  }
  const requestId = newId("atr_", at);
  const r: AtrRow = {
    requestId,
    deviceId: p.id,
    purpose,
    userCode: newUserCode(),
    verifyUrl: `${app.origin}/approve#${requestId}`,
    state: "pending",
    createdAt: at,
    expiresAt: at + DEFAULTS.setupCodeTtlMs,
  };
  saveAtr(app, r);
  app.notify.deviceAsks(requestId, p.name, "computer", `/approve#${requestId}`, r.expiresAt, at);
  return reply(201, r);
}

async function getAtr(req: Req) {
  const { app, at } = req;
  const p = req.principal;
  const r = loadAtr(app, req.params["id"]!);
  if (r !== null && isWeb(p)) {
    // The approve screen's read (auth.md §4.1, SHOULD): read only, so an approved request stays approved. That screen is
    // the one page that shows it, so nothing has to ring any more (push.md §2).
    app.notify.close(r.requestId);
    const state = r.state;
    if (expireAtr(r, at).state !== state) saveAtr(app, r);
    return reply(200, webAtrView(r));
  }
  if (r === null || !isDevice(p) || r.deviceId !== p.id) notFound("no such admin-token request");
  expireAtr(r, at);
  if (r.state === "approved") {
    // The token exists only in this one response (SEC-5): minted now, stored as a hash.
    const minted = await app.auth.issueAdminToken(r.deviceId, at);
    r.state = "delivered";
    saveAtr(app, r);
    app.warnings.security("admin_token_issued", { deviceId: r.deviceId, requestId: r.requestId }, at);
    return reply(200, { ...r, token: minted.token, tokenExpiresAt: minted.expiresAt });
  }
  saveAtr(app, r);
  return reply(200, r);
}

function decideAtr(approve: boolean) {
  return (req: Req) => {
    const { app, at } = req;
    if (approve) requireStepUp(req);
    const r = loadAtr(app, req.params["id"]!) ?? notFound("no such admin-token request");
    expireAtr(r, at);
    if (r.state === "expired") {
      saveAtr(app, r);
      throw new FilesError("expired", "the request expired");
    }
    if (r.state !== "pending") throw new FilesError("already_resolved", "the request was already answered", { resolvedBy: r.state });
    if (approve) {
      const code = str(bodyOf(req), "userCode", { max: 32 }).toUpperCase().replace(/[^A-Z0-9]/g, "");
      if (!timingSafeEqualString(code, r.userCode.replace("-", ""))) throw app.rate.fail("code", req.call.auth.ip, at, codeInvalid());
      r.state = "approved";
      app.warnings.security("admin_token_approved", { deviceId: r.deviceId, requestId: r.requestId }, at);
    } else {
      r.state = "denied";
    }
    saveAtr(app, r);
    app.notify.close(r.requestId);
    return reply(200, webAtrView(r));
  };
}

export function authRoutes(): Route[] {
  return [
    route("POST", "/v1/bootstrap", ["bootstrap"], bootstrap),
    route("POST", "/v1/setup-codes", ["web", "admin", "laptop"], setupCode),
    route("POST", "/v1/admin/rotate-token", ["admin"], rotateAdminToken),
    route("POST", "/v1/auth/register/options", ["none"], registerOptions),
    route("POST", "/v1/auth/register/verify", ["none"], registerVerify),
    route("POST", "/v1/auth/login/options", ["none"], loginOptions),
    route("POST", "/v1/auth/login/verify", ["none"], loginVerify),
    route("POST", "/v1/auth/logout", ["web"], logout),
    route("GET", "/v1/auth/me", ["web"], me),
    route("GET", "/v1/passkeys", ["web", "admin"], listPasskeys),
    route("PATCH", "/v1/passkeys/{id}", ["web", "admin"], renamePasskey),
    route("DELETE", "/v1/passkeys/{id}", ["web", "admin"], deletePasskey),
    route("DELETE", "/v1/owner-yes", ["web", "admin"], takeYesBack),
    route("GET", "/v1/web-sessions", ["web", "admin"], listWebSessions),
    route("DELETE", "/v1/web-sessions/{id}", ["web"], deleteWebSession),
    route("GET", "/v1/app-passwords", ["web", "admin"], listAppPasswords),
    route("POST", "/v1/app-passwords", ["web", "admin"], createAppPassword),
    route("DELETE", "/v1/app-passwords/{id}", ["web", "admin"], deleteAppPassword),
    route("POST", "/v1/admin-token-requests", ["laptop"], createAtr),
    route("GET", "/v1/admin-token-requests/{id}", ["laptop", "web"], getAtr),
    route("POST", "/v1/admin-token-requests/{id}/approve", ["web"], decideAtr(true)),
    route("POST", "/v1/admin-token-requests/{id}/deny", ["web"], decideAtr(false)),
  ];
}

export { mintEnrollmentCode };
