import { existsSync, readFileSync, statSync } from "node:fs";
import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import { extname, join, resolve, sep } from "node:path";
import { OWNER_YES_MODES } from "../../src/contract.ts";
import { authRoutes, COOKIE, createWebSession, reqSession } from "./auth.ts";
import { stopTimers } from "./clock.ts";
import { seedDemo } from "./demo.ts";
import { filesRoutes, remoteWrite } from "./files.ts";
import { projectsRoutes } from "./projects.ts";
import { emitEvent, forgetSession, sessionChanged, sessionsRoutes, setFolderCommands } from "./sessions.ts";
import { pushRoutes } from "./push.ts";
import { createState, TEST_CREDENTIAL_ID, type Failure, type State } from "./state.ts";
import { statusRoutes } from "./status.ts";
import { errorBody, HttpError, readBody, send, ulid, type ApiReq, type Out } from "./util.ts";
import { Viewers } from "./viewer.ts";

// The mock router the Playwright tests run against: the built page from dist/ with its _headers, the /v1 API and the
// viewer WebSocket built from contracts/examples, and /__mock/* control routes for the tests. Listens on 127.0.0.1 only.

const PORT = Number(process.env.LF_MOCK_PORT ?? 18510);
const DIST = resolve(import.meta.dirname, "../../dist");
if (!existsSync(join(DIST, "index.html"))) {
  console.error(`mock router: ${DIST}/index.html is missing; run npm run build first`);
  process.exit(1);
}

const TYPES: Record<string, string> = {
  ".html": "text/html; charset=utf-8",
  ".js": "text/javascript; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".json": "application/json",
  ".webmanifest": "application/manifest+json",
  ".png": "image/png",
  ".svg": "image/svg+xml",
  ".ico": "image/x-icon",
  ".woff2": "font/woff2",
  ".txt": "text/plain; charset=utf-8",
};

interface HeaderRule {
  pattern: string;
  headers: Record<string, string>;
}

/** Cloudflare `_headers`: a path pattern line, then indented `Name: value` lines (`*` matches any rest). */
function parseHeaders(text: string): HeaderRule[] {
  const rules: HeaderRule[] = [];
  for (const line of text.split("\n")) {
    if (!line.trim() || line.trim().startsWith("#")) continue;
    if (!/^\s/.test(line)) rules.push({ pattern: line.trim(), headers: {} });
    else {
      const i = line.indexOf(":");
      const rule = rules[rules.length - 1];
      if (rule && i > 0) rule.headers[line.slice(0, i).trim()] = line.slice(i + 1).trim();
    }
  }
  return rules;
}

const RULES = parseHeaders(readFileSync(join(DIST, "_headers"), "utf8"));
const matches = (pattern: string, path: string) => (pattern.endsWith("*") ? path.startsWith(pattern.slice(0, -1)) : pattern === path);
const headersFor = (path: string) => Object.assign({}, ...RULES.filter((r) => matches(r.pattern, path)).map((r) => r.headers)) as Record<string, string>;
/** auth.md §9: every Worker response carries the shell's security headers. */
const SECURITY = headersFor("/");

let state: State = createState();
const viewers = new Viewers(
  () => state,
  (req) => reqSession(state, req),
);

/** Routes that work without a web session (auth.md §3, §5). */
const PUBLIC = new Set(["POST /v1/auth/register/options", "POST /v1/auth/register/verify", "POST /v1/auth/login/options", "POST /v1/auth/login/verify", "GET /v1/health"]);

function serveStatic(req: IncomingMessage, res: ServerResponse, path: string): void {
  let file = resolve(DIST, `.${decodeURIComponent(path)}`);
  const inside = file === DIST || file.startsWith(DIST + sep);
  const isFile = inside && existsSync(file) && statSync(file).isFile() && !file.endsWith(`${sep}_headers`);
  // Single-page-application fallback (config.md §4): unknown paths get the shell.
  if (!isFile) file = join(DIST, "index.html");
  const rulePath = isFile ? path : "/index.html";
  const bytes = readFileSync(file);
  res.writeHead(200, { ...headersFor(rulePath), "Content-Type": TYPES[extname(file)] ?? "application/octet-stream", "Content-Length": String(bytes.length) });
  res.end(req.method === "HEAD" ? undefined : bytes);
}

function takeFailure(method: string, path: string): Failure | null {
  const f = state.failures.find((x) => x.method === method && (x.path.endsWith("*") ? path.startsWith(x.path.slice(0, -1)) : x.path === path) && x.times > 0);
  if (!f) return null;
  f.times--;
  return f;
}

async function api(req: IncomingMessage, res: ServerResponse, url: URL): Promise<void> {
  const method = req.method ?? "GET";
  const base = { ...SECURITY, "Cache-Control": "no-store" };
  try {
    if (method === "OPTIONS") throw new HttpError(403, "forbidden");
    // auth.md §8: Origin on every non-GET (and on GET when present), Lunafold-Request on every non-GET.
    const origin = req.headers.origin;
    const self = `http://${req.headers.host}`;
    if ((method !== "GET" && method !== "HEAD" && origin !== self) || (origin !== undefined && origin !== self)) throw new HttpError(403, "origin_mismatch");
    if (method !== "GET" && method !== "HEAD" && req.headers["lunafold-request"] !== "1") throw new HttpError(403, "csrf_required");
    const raw = await readBody(req);
    let body: unknown = undefined;
    if (raw.length && String(req.headers["content-type"] ?? "").startsWith("application/json")) {
      try {
        body = JSON.parse(raw.toString("utf8"));
      } catch {
        throw new HttpError(400, "bad_request", "body is not JSON");
      }
    }
    const r: ApiReq = { method, path: url.pathname, query: url.searchParams, headers: req.headers, body, raw, cookie: req.headers.cookie ?? null };
    state.log.push({ method, path: r.path, query: url.search, csrf: (req.headers["lunafold-request"] as string | undefined) ?? null, body: body ?? (raw.length ? { bytes: raw.length } : null) });
    const injected = takeFailure(method, r.path);
    if (injected) throw new HttpError(injected.status, injected.code, injected.code, injected.details, injected.retryAfterMs);
    if (r.path === "/v1/health") return send(res, { status: 200, body: { ok: true } }, base);
    const ws = reqSession(state, req);
    if (!ws && !PUBLIC.has(`${method} ${r.path}`)) throw new HttpError(401, "unauthorized");
    if (ws) ws.lastUsedAt = Date.now();
    const out: Out | null =
      authRoutes(state, r, ws, viewers) ??
      filesRoutes(state, r, ws, viewers) ??
      projectsRoutes(state, r, viewers) ??
      sessionsRoutes(state, r, ws, viewers) ??
      statusRoutes(state, r, ws, viewers) ??
      pushRoutes(state, r, ws);
    if (!out) throw new HttpError(404, "not_found", `no route ${method} ${r.path}`);
    send(res, out, base);
  } catch (e) {
    if (!(e instanceof HttpError)) {
      console.error(e);
      return send(res, { status: 500, body: { error: { code: "internal", message: "mock router error", retryable: true, details: {} } } }, base);
    }
    const headers: Record<string, string> = e.retryAfterMs !== undefined ? { "Retry-After": String(Math.ceil(e.retryAfterMs / 1000)) } : {};
    send(res, { status: e.status, body: errorBody(e), headers }, base);
  }
}

/** Test controls: reset the state, sign in, inject failures, push events. */
async function control(req: IncomingMessage, res: ServerResponse, url: URL): Promise<void> {
  const raw = await readBody(req);
  const body = (raw.length ? JSON.parse(raw.toString("utf8")) : {}) as Record<string, unknown>;
  const reply = (v: unknown) => send(res, { status: 200, body: v ?? { ok: true } }, { "Cache-Control": "no-store" });
  switch (url.pathname) {
    case "/__mock/health":
      return reply({ ok: true });
    case "/__mock/blank":
      // An empty page on the app's origin with the shell's headers, COOP included: the tests' way off the app
      // (fixtures.ts, leaveApp).
      return send(res, { status: 200, bytes: Buffer.from("<!doctype html><title>blank</title>"), headers: { "Content-Type": "text/html; charset=utf-8" } }, { ...SECURITY, "Cache-Control": "no-store" });
    case "/__mock/reset":
      stopTimers();
      viewers.closeAll(1001, "reset");
      state = createState({ fresh: body.fresh === true });
      return reply(null);
    case "/__mock/login": {
      const passkey = state.passkeys.find((p) => p.credentialId === TEST_CREDENTIAL_ID) ?? state.passkeys[0];
      if (!passkey) return send(res, { status: 409, body: { error: "no passkey" } }, {});
      const { ws } = createWebSession(state, passkey.passkeyId, String(req.headers["user-agent"] ?? "e2e"));
      if (body.stepUp === true) ws.stepUpAt = Date.now();
      return reply({ name: COOKIE, value: ws.secret, webSessionId: ws.webSessionId });
    }
    case "/__mock/owner-yes":
      // The owner's yes, as if he had given it before the test (auth.md §4.5), and a kind of device that refused it since.
      state.status.ownerYes = { at: Date.now(), modes: { claude: [...OWNER_YES_MODES] }, ...(body.refusedBy ? { refusedBy: state.devices.filter((d) => d.kind === body.refusedBy).map((d) => d.deviceId) } : {}) };
      viewers.statusChanged(state.status);
      return reply(null);
    case "/__mock/older-passkey":
      // A passkey made before the one this browser signs in with: the router asks it for the yes.
      state.passkeys.unshift({ ...state.passkeys[0]!, passkeyId: `psk_${ulid(1)}`, credentialId: "b2xkZXI", name: String(body.name), createdAt: state.passkeys[0]!.createdAt - 86_400_000 });
      return reply(null);
    case "/__mock/stale-step-up":
      for (const ws of state.webSessions.values()) ws.stepUpAt = null;
      return reply(null);
    case "/__mock/log":
      if (req.method === "DELETE") state.log = [];
      return reply(state.log);
    case "/__mock/frames":
      return reply(state.viewerFrames);
    case "/__mock/state":
      return reply({ setupCode: state.setupCode, passkeys: state.passkeys.length, webSessions: state.webSessions.size, viewers: viewers.conns.size });
    case "/__mock/remote-write":
      remoteWrite(state, String(body.ns), String(body.path), (body.text ?? null) as string | null, viewers);
      return reply(null);
    case "/__mock/close-viewers":
      viewers.closeAll(Number(body.code ?? 1001), String(body.reason ?? ""));
      return reply(null);
    case "/__mock/emit": {
      const e = emitEvent(state, viewers, String(body.sessionId), String(body.type), String(body.eventKey), (body.data ?? {}) as Record<string, unknown>);
      return reply(e);
    }
    case "/__mock/ephemeral": {
      const events = state.events.get(String(body.sessionId)) ?? [];
      viewers.sessionEphemeral(String(body.sessionId), events[events.length - 1]?.seq ?? 0, (body.events ?? []) as unknown[]);
      return reply(null);
    }
    case "/__mock/session": {
      const s = state.sessions.get(String(body.sessionId));
      if (!s) return send(res, { status: 404, body: { error: "no session" } }, {});
      sessionChanged(state, viewers, s, (body.patch ?? {}) as never);
      return reply(s);
    }
    case "/__mock/device": {
      // What a device's own reports would change, its presence above all: `{kind, patch}` for the first of that kind.
      const d = state.devices.find((x) => x.kind === String(body.kind ?? "laptop"));
      if (!d) return send(res, { status: 404, body: { error: "no device" } }, {});
      Object.assign(d, (body.patch ?? {}) as object);
      return reply(d);
    }
    case "/__mock/push":
      // What the router would know by itself: the last ring, other browsers, how a test push ends (mock/push.ts).
      return reply(Object.assign(state.push, body));
    case "/__mock/demo":
      return reply({ sessionId: seedDemo(state, viewers).sessionId });
    case "/__mock/folder-commands": {
      // D-344: a folder whose own files list commands (the card a device's trust_required gives), or none with no card.
      const spaceId = String(body.spaceId ?? [...state.ns.keys()][0] ?? "");
      setFolderCommands(state, spaceId, String(body.cwd ?? ""), (body.card ?? null) as never);
      return reply(null);
    }
    case "/__mock/forget-session":
      if (!forgetSession(state, String(body.sessionId))) return send(res, { status: 404, body: { error: "no session" } }, {});
      return reply(null);
    case "/__mock/fail":
      state.failures.push({
        method: String(body.method),
        path: String(body.path),
        status: Number(body.status),
        code: String(body.code),
        details: (body.details ?? {}) as Record<string, unknown>,
        times: Number(body.times ?? 1),
        retryAfterMs: typeof body.retryAfterMs === "number" ? body.retryAfterMs : undefined,
      });
      return reply(null);
    default:
      return send(res, { status: 404, body: { error: "unknown control" } }, {});
  }
}

const server = createServer((req, res) => {
  const url = new URL(req.url ?? "/", `http://${req.headers.host ?? "localhost"}`);
  const done = (p: Promise<void>) =>
    p.catch((e: unknown) => {
      console.error(e);
      if (!res.headersSent) res.writeHead(500).end();
    });
  if (url.pathname.startsWith("/__mock/")) return void done(control(req, res, url));
  if (url.pathname.startsWith("/v1/") || url.pathname.startsWith("/dav/")) return void done(api(req, res, url));
  if (req.method !== "GET" && req.method !== "HEAD") {
    res.writeHead(405, SECURITY).end();
    return;
  }
  serveStatic(req, res, url.pathname);
});

server.on("upgrade", (req, socket, head) => {
  const url = new URL(req.url ?? "/", "http://localhost");
  if (url.pathname !== "/v1/ws/view") return socket.destroy();
  viewers.upgrade(req, socket, head);
});

server.listen(PORT, "127.0.0.1", () => console.log(`mock router on http://127.0.0.1:${PORT}`));

const stop = () => {
  stopTimers();
  viewers.closeAll(1001, "shutdown");
  server.close(() => process.exit(0));
  setTimeout(() => process.exit(0), 1000).unref();
};
process.on("SIGTERM", stop);
process.on("SIGINT", stop);
