// The router's HTTP API as setup uses it (files-api.md §1, §3.1, §12–§15).
import type { BootstrapResponse, DeviceTokenResponse } from "../contract.ts";
import { TOKEN_PREFIXES } from "../contract.ts";
import { ApiError } from "../errors.ts";
import { asObject, asString, type FetchFn, isRetryableStatus, request, retryAfterMs } from "./http.ts";
import type { RouterClient } from "./types.ts";

function invalid(what: string): ApiError {
  return new ApiError("router", 200, "invalid_response", `Router answered ${what} in an unexpected shape`, false);
}

function checkDeviceToken(v: unknown, what: string): DeviceTokenResponse {
  const o = asObject(v);
  const device = asObject(o.device);
  const token = asString(o.token);
  if (token === null || !token.startsWith(TOKEN_PREFIXES.device) || asString(device.deviceId) === null) {
    throw invalid(what);
  }
  return o as unknown as DeviceTokenResponse;
}

export function checkBootstrapResponse(v: unknown): BootstrapResponse {
  const o = asObject(v);
  const admin = asString(asObject(o.admin).token);
  const space = asObject(o.space);
  if (asString(o.deploymentId) === null || admin === null || !admin.startsWith(TOKEN_PREFIXES.admin)) {
    throw invalid("POST /v1/bootstrap");
  }
  if (asString(space.spaceId) === null) throw invalid("POST /v1/bootstrap");
  checkDeviceToken(o.laptop, "POST /v1/bootstrap");
  if (o.machine !== null && o.machine !== undefined) {
    const m = asObject(o.machine);
    if ("enrollmentCode" in m) {
      const code = asString(m.enrollmentCode);
      if (code === null || !code.startsWith(TOKEN_PREFIXES.enrollmentCode)) throw invalid("POST /v1/bootstrap");
    } else {
      checkDeviceToken(m, "POST /v1/bootstrap");
    }
  }
  return o as unknown as BootstrapResponse;
}

export function routerClient(fetchFn: FetchFn, routerUrl: string, userAgent: string): RouterClient {
  async function call(method: string, path: string, bearer: string | null, body?: unknown): Promise<unknown> {
    const headers: Record<string, string> = { "user-agent": userAgent };
    if (bearer !== null) headers.authorization = `Bearer ${bearer}`;
    const opts: { headers: Record<string, string>; body?: unknown } = { headers };
    if (body !== undefined) opts.body = body;
    const res = await request(fetchFn, "router", method, `${routerUrl}${path}`, opts);
    if (res.status >= 200 && res.status < 300) return res.json;
    const err = asObject(asObject(res.json).error);
    const code = asString(err.code);
    const retryable = typeof err.retryable === "boolean" ? err.retryable : isRetryableStatus(res.status);
    const hinted = typeof err.retryAfterMs === "number" ? err.retryAfterMs : retryAfterMs(res.headers);
    const message = asString(err.message) ?? `HTTP ${res.status}`;
    throw new ApiError("router", res.status, code, `Router ${method} ${path}: ${message}`, retryable, hinted, asObject(err.details));
  }

  return {
    async health() {
      try {
        const r = asObject(await call("GET", "/v1/health", null));
        return r.ok === true;
      } catch (e) {
        // A used-up day is an answer: neither the address nor another upload brings the hub back before the next one.
        if (e instanceof ApiError && e.code === "platform_quota_exceeded") throw e;
        return false;
      }
    },
    async clock() {
      const { status, headers, json } = await request(fetchFn, "router", "GET", `${routerUrl}/v1/health`, { headers: { "user-agent": userAgent } });
      const at = Date.parse(headers.get("date") ?? "");
      if (isRetryableStatus(status)) {
        const { code, details } = asObject(asObject(json).error);
        throw new ApiError("router", status, asString(code), `Router GET /v1/health: HTTP ${status}`, true, undefined, asObject(details));
      }
      if (status !== 200 || asObject(json).ok !== true) throw invalid("GET /v1/health");
      return Number.isNaN(at) ? Date.now() : at;
    },
    async version(admin) {
      return asString(asObject(await call("GET", "/v1/health", admin)).version);
    },
    async bootstrap(token, req) {
      return checkBootstrapResponse(await call("POST", "/v1/bootstrap", token, req));
    },
    async createSetupCode(admin) {
      const r = asObject(await call("POST", "/v1/setup-codes", admin, {}));
      if (asString(r.code) === null || asString(r.url) === null || typeof r.expiresAt !== "number") {
        throw invalid("POST /v1/setup-codes");
      }
      return { code: r.code as string, url: r.url as string, expiresAt: r.expiresAt };
    },
    async listPasskeys(admin) {
      const r = asObject(await call("GET", "/v1/passkeys", admin));
      if (!Array.isArray(r.passkeys)) throw invalid("GET /v1/passkeys");
      return r.passkeys as never;
    },
    async listDevices(admin) {
      const r = asObject(await call("GET", "/v1/devices", admin));
      if (!Array.isArray(r.devices)) throw invalid("GET /v1/devices");
      return r.devices as never;
    },
    async createDevice(admin, req) {
      return checkDeviceToken(await call("POST", "/v1/devices", admin, req), "POST /v1/devices");
    },
    async rotateDeviceToken(admin, deviceId) {
      const r = asObject(await call("POST", `/v1/devices/${encodeURIComponent(deviceId)}/rotate-token`, admin));
      const token = asString(r.token);
      if (token === null || !token.startsWith(TOKEN_PREFIXES.device)) throw invalid("POST /v1/devices/{id}/rotate-token");
      return token;
    },
    async createEnrollmentCode(admin, req) {
      const r = asObject(await call("POST", "/v1/enrollment-codes", admin, req));
      const code = asString(r.code);
      if (code === null || !code.startsWith(TOKEN_PREFIXES.enrollmentCode) || typeof r.expiresAt !== "number") {
        throw invalid("POST /v1/enrollment-codes");
      }
      return { code, expiresAt: r.expiresAt };
    },
    async stopMachine(admin) {
      await call("POST", "/v1/machine/stop", admin, {});
    },
    async machine(admin) {
      const r = asObject(await call("GET", "/v1/machine", admin));
      if (asString(r.state) === null || asString(r.provider) === null) throw invalid("GET /v1/machine");
      return r as never;
    },
    async status(deviceToken) {
      const r = asObject(await call("GET", "/v1/status", deviceToken));
      if (asString(r.deploymentId) === null || !Array.isArray(r.devices) || !Array.isArray(r.spaces)) throw invalid("GET /v1/status");
      return r as never;
    },
    async renameSpace(admin, spaceId, name) {
      const r = asObject(await call("PATCH", `/v1/spaces/${encodeURIComponent(spaceId)}`, admin, { name }));
      if (asString(r.spaceId) === null || asString(r.name) === null) throw invalid("PATCH /v1/spaces/{id}");
      return r as never;
    },
    call,
  };
}
