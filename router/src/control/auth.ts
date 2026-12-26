// Credentials: device/admin tokens, web sessions, Origin/CSRF (auth.md §1, §4, §5, §8, §11).
import { DEFAULTS, REQUEST_HEADER_VALUE, SESSION_COOKIE, type WebSession } from "../../../contracts/ts/src/index.ts";
import { FilesError } from "../../../contracts/ts/src/files-service.ts";
import { DAY_MS } from "../lib/clock.ts";
import { newSecret, sha256Hex } from "../lib/crypto.ts";
import { newId } from "../lib/ids.ts";
import { parseCookies, sessionCookieHeader } from "../lib/http.ts";
import type { Db } from "./db.ts";
import type { RateLimiter } from "./ratelimit.ts";
import type { AuthInput, Principal } from "./types.ts";

export interface StoredWebSession {
  webSessionId: string;
  createdAt: number;
  lastUsedAt: number;
  passkeyId: string;
  userAgent: string;
  stepUpAt?: number;
  /** The passkey whose owner's key the page opened at a touch, and when (values.md §11.4). No view shows it. */
  opened?: { passkeyId: string; at: number };
}

export interface Resolved {
  principal: Principal | null;
  /** Bearer `lfb_…` token, only meaningful for POST /v1/bootstrap. */
  bootstrapToken?: string;
  /** Refreshed session cookie (auth.md §5) to send back. */
  setCookie?: string;
}

const unauthorized = (reason?: "expired" | "revoked" | "missing") =>
  new FilesError("unauthorized", "missing, invalid, expired or revoked credential", reason ? { reason } : undefined);

export function sessionExpiresAt(s: StoredWebSession): number {
  return Math.min(s.lastUsedAt + DEFAULTS.webSessionTtlDays * DAY_MS, s.createdAt + DEFAULTS.webSessionMaxAgeDays * DAY_MS);
}

export function webSessionView(s: StoredWebSession, currentId: string | null): WebSession {
  const view: WebSession = {
    webSessionId: s.webSessionId,
    createdAt: s.createdAt,
    lastUsedAt: s.lastUsedAt,
    expiresAt: sessionExpiresAt(s),
    passkeyId: s.passkeyId,
    userAgent: s.userAgent,
    current: s.webSessionId === currentId,
  };
  if (s.stepUpAt !== undefined) view.stepUpAt = s.stepUpAt;
  return view;
}

export class Auth {
  constructor(
    private readonly db: Db,
    private readonly rate: RateLimiter,
    private readonly origin: string,
  ) {}

  // -- issuing ------------------------------------------------------------------------------

  async issueDeviceToken(deviceId: string, at: number): Promise<string> {
    const token = newSecret("lfd_");
    this.db.run(
      "INSERT INTO cred (hash, kind, subject, state, created_at, expires_at) VALUES (?, 'device', ?, 'current', ?, NULL)",
      await sha256Hex(token),
      deviceId,
      at,
    );
    return token;
  }

  /** A pending token; the current one stays valid until the new one is used, at most tokenRotationOverlapMs (auth.md §11). */
  async rotateDeviceToken(deviceId: string, at: number): Promise<string> {
    const token = newSecret("lfd_");
    const hash = await sha256Hex(token);
    this.db.tx(() => {
      this.db.run("DELETE FROM cred WHERE kind = 'device' AND subject = ? AND state = 'pending'", deviceId);
      this.db.run(
        "UPDATE cred SET expires_at = MIN(COALESCE(expires_at, ?), ?) WHERE kind = 'device' AND subject = ? AND state = 'current'",
        at + DEFAULTS.tokenRotationOverlapMs,
        at + DEFAULTS.tokenRotationOverlapMs,
        deviceId,
      );
      this.db.run(
        "INSERT INTO cred (hash, kind, subject, state, created_at, expires_at) VALUES (?, 'device', ?, 'pending', ?, NULL)",
        hash,
        deviceId,
        at,
      );
    });
    return token;
  }

  /**
   * Admin tokens are never stored in clear and expire adminTokenTtlMs after issue (SEC-5). A recovery token (auth.md §6)
   * is stored with state `recovery`: until it expires it may also delete passkeys.
   */
  async issueAdminToken(
    issuer: string,
    at: number,
    expiresAt = at + DEFAULTS.adminTokenTtlMs,
    opts: { recovery?: boolean } = {},
  ): Promise<{ token: string; expiresAt: number }> {
    const token = newSecret("lfa_");
    this.db.run(
      "INSERT INTO cred (hash, kind, subject, state, created_at, expires_at) VALUES (?, 'admin', ?, ?, ?, ?)",
      await sha256Hex(token),
      issuer,
      opts.recovery === true ? "recovery" : "current",
      at,
      expiresAt,
    );
    return { token, expiresAt };
  }

  /** Revokes the tokens of a device that lives on, and the admin tokens issued to it (auth.md §4). */
  revokeDeviceCredentials(deviceId: string): void {
    this.db.run("DELETE FROM cred WHERE subject = ? AND kind IN ('device', 'admin')", deviceId);
  }

  /**
   * The same for a device that is removed. The hashes of its own tokens stay, without an expiry, so that each of them
   * answers `revoked` from now on (auth.md §11, D-546): only that word makes a machine take its values out.
   */
  removeDeviceCredentials(deviceId: string): void {
    this.db.run("DELETE FROM cred WHERE subject = ? AND kind = 'admin'", deviceId);
    this.db.run("UPDATE cred SET expires_at = NULL WHERE subject = ? AND kind = 'device'", deviceId);
  }

  revokeAdminToken(hash: string): void {
    this.db.run("DELETE FROM cred WHERE hash = ? AND kind = 'admin'", hash);
  }

  /** False once the token was revoked, for a handler that waited on something outside. */
  hasAdminToken(hash: string): boolean {
    return this.db.one("SELECT hash FROM cred WHERE hash = ? AND kind = 'admin'", hash) !== null;
  }

  async createWebSession(passkeyId: string, userAgent: string | null, at: number): Promise<{ cookie: string; session: StoredWebSession }> {
    const secret = newSecret("");
    const session: StoredWebSession = {
      webSessionId: newId("wss_", at),
      createdAt: at,
      lastUsedAt: at,
      passkeyId,
      userAgent: (userAgent ?? "").slice(0, 200),
    };
    this.db.run("INSERT INTO websess (hash, id, data) VALUES (?, ?, ?)", await sha256Hex(secret), session.webSessionId, JSON.stringify(session));
    return { cookie: sessionCookieHeader(secret, cookieMaxAgeS(session, at)), session };
  }

  saveWebSession(hash: string, s: StoredWebSession): void {
    this.db.run("UPDATE websess SET data = ? WHERE hash = ?", JSON.stringify(s), hash);
  }

  webSessions(): { hash: string; session: StoredWebSession }[] {
    return this.db
      .all<{ hash: string; data: string }>("SELECT hash, data FROM websess")
      .map((r) => ({ hash: r.hash, session: JSON.parse(r.data) as StoredWebSession }));
  }

  webSessionById(id: string): { hash: string; session: StoredWebSession } | null {
    const row = this.db.one<{ hash: string; data: string }>("SELECT hash, data FROM websess WHERE id = ?", id);
    return row === null ? null : { hash: row.hash, session: JSON.parse(row.data) as StoredWebSession };
  }

  // -- resolving ----------------------------------------------------------------------------

  /**
   * Resolves the request's credential. `strict`: a presented but bad credential is an error (and a missing one
   * yields null for the caller to refuse). `lenient` (public routes): bad credentials are ignored.
   */
  async resolve(input: AuthInput, at: number, strict: boolean): Promise<Resolved> {
    if (input.origin !== null && input.origin !== this.origin) {
      throw new FilesError("origin_mismatch", "Origin is not this deployment's origin");
    }
    const bearer = /^Bearer\s+(\S+)$/i.exec(input.authorization ?? "")?.[1];
    if (bearer !== undefined) {
      if (bearer.startsWith("lfb_")) return { principal: null, bootstrapToken: bearer };
      try {
        return { principal: await this.fromToken(bearer, at) };
      } catch (err) {
        if (!strict) return { principal: null };
        throw err instanceof FilesError && err.code === "unauthorized" ? this.rate.fail("token", input.ip, at, err) : err;
      }
    }
    const cookie = parseCookies(input.cookie).get(SESSION_COOKIE);
    if (cookie === undefined) return { principal: null };
    const unsafe = input.method !== "GET" && input.method !== "HEAD";
    if (unsafe && input.origin === null) {
      if (!strict) return { principal: null };
      throw new FilesError("origin_mismatch", "Origin is required on cookie requests");
    }
    if (unsafe && input.csrf !== REQUEST_HEADER_VALUE) {
      if (!strict) return { principal: null };
      throw new FilesError("csrf_required", "the Lunafold-Request: 1 header is required");
    }
    try {
      return await this.fromCookie(cookie, at);
    } catch (err) {
      if (!strict) return { principal: null };
      throw err;
    }
  }

  private async fromToken(token: string, at: number): Promise<Principal> {
    if (!/^lf[da]_[A-Za-z0-9_-]{43}$/.test(token)) throw unauthorized();
    const hash = await sha256Hex(token);
    const row = this.db.one<{ kind: string; subject: string; state: string; expires_at: number | null }>(
      "SELECT kind, subject, state, expires_at FROM cred WHERE hash = ?",
      hash,
    );
    if (row === null) throw unauthorized();
    if (row.expires_at !== null && at >= row.expires_at) {
      this.db.run("DELETE FROM cred WHERE hash = ?", hash);
      throw unauthorized("expired");
    }
    if (row.kind === "admin") {
      const admin: Extract<Principal, { kind: "admin" }> = { kind: "admin", id: "admin", name: "admin", issuer: row.subject, credHash: hash, expiresAt: row.expires_at ?? at };
      if (row.state === "recovery") admin.recovery = true;
      return admin;
    }
    if (row.kind !== "device") throw unauthorized();
    const dev = this.db.one<{ data: string }>("SELECT data FROM device WHERE id = ?", row.subject);
    if (dev === null) throw unauthorized("revoked");
    const device = JSON.parse(dev.data) as { name: string; kind: "laptop" | "machine"; revokedAt: number | null };
    if (device.revokedAt !== null) throw unauthorized("revoked");
    if (row.state === "pending") {
      // First use of a rotated token ends the overlap (auth.md §11).
      this.db.tx(() => {
        this.db.run("DELETE FROM cred WHERE kind = 'device' AND subject = ? AND hash != ?", row.subject, hash);
        this.db.run("UPDATE cred SET state = 'current', expires_at = NULL WHERE hash = ?", hash);
      });
    }
    return { kind: "device", id: row.subject, name: device.name, deviceKind: device.kind };
  }

  private async fromCookie(secret: string, at: number): Promise<Resolved> {
    if (!/^[A-Za-z0-9_-]{43}$/.test(secret)) throw unauthorized();
    const hash = await sha256Hex(secret);
    const row = this.db.one<{ data: string }>("SELECT data FROM websess WHERE hash = ?", hash);
    if (row === null) throw unauthorized();
    const s = JSON.parse(row.data) as StoredWebSession;
    if (at >= sessionExpiresAt(s)) {
      this.db.run("DELETE FROM websess WHERE hash = ?", hash);
      throw unauthorized("expired");
    }
    let setCookie: string | undefined;
    if (at - s.lastUsedAt >= DEFAULTS.webSessionTouchIntervalMs) {
      s.lastUsedAt = at;
      if (this.db.note(() => this.saveWebSession(hash, s))) setCookie = sessionCookieHeader(secret, cookieMaxAgeS(s, at));
    }
    const principal: Principal = { kind: "web_session", id: s.webSessionId, name: "Web", passkeyId: s.passkeyId, sessionHash: hash };
    if (s.stepUpAt !== undefined) principal.stepUpAt = s.stepUpAt;
    return setCookie === undefined ? { principal } : { principal, setCookie };
  }
}

function cookieMaxAgeS(s: StoredWebSession, at: number): number {
  return Math.max(0, Math.floor((sessionExpiresAt(s) - at) / 1000));
}

export { unauthorized };
