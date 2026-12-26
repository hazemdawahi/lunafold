import { addsRoutes } from "../e2e/mock/adds.ts";
import { agentsRoutes } from "../e2e/mock/agents.ts";
import { authRoutes, COOKIE, createWebSession, reqSession } from "../e2e/mock/auth.ts";
import { bigFilesRoutes } from "../e2e/mock/bigFiles.ts";
import { later } from "../e2e/mock/clock.ts";
import { filesRoutes, remoteWrite } from "../e2e/mock/files.ts";
import { setPicture } from "../e2e/mock/picture.ts";
import { joinsRoutes } from "../e2e/mock/joins.ts";
import { projectsRoutes, setProjects } from "../e2e/mock/projects.ts";
import { pushRoutes } from "../e2e/mock/push.ts";
import { sessionsRoutes } from "../e2e/mock/sessions.ts";
import { createState } from "../e2e/mock/state.ts";
import { currentStatus, statusRoutes } from "../e2e/mock/status.ts";
import { errorBody, HttpError, type ApiReq, type Out } from "../e2e/mock/util.ts";
import { valuesRoutes } from "../e2e/mock/values.ts";
import { Viewers } from "../e2e/mock/viewer.ts";
import { Buffer } from "./node.ts";
import { HOST } from "./policy.mjs";

// The browser tests' hub, beside the app in one page: the app's requests and its socket end here, and none leaves the page.
// What it answers is in e2e/mock; this file is the way there, as e2e/mock/server.ts is for the tests.

export const state = createState();
export const viewers = new Viewers(
  () => state,
  (req) => reqSession(state, req),
);
let cookie = "";
let before: (method: string, path: string) => void = () => {};

/** Calls `fn` right before the hub takes a request, in the same step. */
export function beforeRequest(fn: typeof before): void {
  before = fn;
}

/** The sample projects of the public pictures, at the moment where Claude asks, and a visitor who has just signed in. */
export function openHub(): void {
  setPicture(state, (ns, path, text) => remoteWrite(state, ns, path, text, viewers), "ask");
  setProjects(state);
  // The page that Claude says it wrote is there to open.
  remoteWrite(state, state.spaces[0]!.spaceId, "demo/index.html", '<!doctype html>\n<title>Search</title>\n<input type="search" autofocus>\n<ol></ol>\n<script type="module" src="src/search.ts"></script>\n', viewers);
  // The status says what is here now, not what the tests' seed had.
  const [space] = state.spaces;
  const files = [...state.ns.get(space!.spaceId)!.files.values()].filter((f) => f.entry.kind === "file");
  Object.assign(space!, { trackedFiles: files.length, totalBytes: files.reduce((n, f) => n + f.entry.size, 0) });
  const [now, day] = [Date.now(), 86_400_000];
  for (const one of [...state.spaces, ...state.devices, ...state.passkeys, ...state.appPasswords]) Object.assign(one, { createdAt: now - 12 * day }, "lastUsedAt" in one && { lastUsedAt: now - day });
  // As a hub says it of a server that its owner connected (router/src/control/machine.ts). So the app has no Stop for it,
  // which would stop nothing here.
  state.status.machine.alwaysOn = true;
  currentStatus(state);
  const { ws } = createWebSession(state, state.passkeys[0]!.passkeyId, navigator.userAgent);
  // The visitor's yes does not get old: nothing asks for a passkey, however long the page is open.
  ws.stepUpAt = ws.expiresAt;
  cookie = `${COOKIE}=${ws.secret}`;
}

const headersOf = (more: Record<string, string>): ApiReq["headers"] => ({ host: HOST, origin: `http://${HOST}`, cookie, "user-agent": navigator.userAgent, ...more });

/** The groups of routes, in the order of e2e/mock/server.ts. */
function routed(r: ApiReq): Out {
  if (r.path === "/v1/health") return { status: 200, body: { ok: true } };
  const ws = reqSession(state, r as never);
  if (!ws && !r.path.startsWith("/v1/auth/")) throw new HttpError(401, "unauthorized");
  if (ws) ws.lastUsedAt = Date.now();
  const out =
    authRoutes(state, r, ws, viewers) ??
    filesRoutes(state, r, ws, viewers) ??
    bigFilesRoutes(state, r, viewers) ??
    projectsRoutes(state, r, viewers) ??
    valuesRoutes(state, r, ws) ??
    agentsRoutes(state, r, ws, viewers) ??
    sessionsRoutes(state, r, ws, viewers) ??
    statusRoutes(state, r, ws, viewers) ??
    joinsRoutes(state, r, ws, viewers) ??
    addsRoutes(state, r, ws, viewers) ??
    pushRoutes(state, r, ws);
  if (!out) throw new HttpError(404, "not_found", `no route ${r.method} ${r.path}`);
  return out;
}

/** The hub's answer to a request of the app, after a moment as over a network. Takes the place of `fetch` (src/api/http.ts). */
export async function answer(input: string, init: RequestInit): Promise<Response> {
  await new Promise<void>((go) => later(60 + Math.random() * 140, go));
  const { pathname: path, searchParams: query } = new URL(input, `http://${HOST}`);
  const method = init.method ?? "GET";
  const raw = Buffer.from(await new Response(init.body).arrayBuffer());
  init.signal?.throwIfAborted();
  const headers = headersOf(Object.fromEntries(new Headers(init.headers)));
  let out: Out;
  try {
    const body: unknown = headers["content-type"]?.startsWith("application/json") ? JSON.parse(raw.toString()) : undefined;
    before(method, path);
    out = routed({ method, path, query, headers, body, raw: raw as unknown as ApiReq["raw"], cookie });
  } catch (e) {
    if (!(e instanceof HttpError)) throw e;
    out = { status: e.status, body: errorBody(e) };
  }
  const sent = new Headers();
  for (const [name, value] of Object.entries(out.headers ?? {})) {
    if (name === "Set-Cookie") cookie = String(value).split(";")[0]!;
    else if (value !== "") sent.set(name, String(value));
  }
  if (!out.bytes && out.body !== undefined) sent.set("Content-Type", "application/json; charset=utf-8");
  // The tests' hub has no certificate, and says so in a link to itself. A real one has.
  const text = JSON.stringify(out.body)?.replaceAll(`http://${HOST}`, `https://${HOST}`) ?? null;
  return new Response(out.bytes ? new Uint8Array(out.bytes) : text, { status: out.status, headers: sent });
}

/** Both ends of the app's socket. The app has this one, and the hub has `far`. What is sent arrives in its order, after the step that sent it. */
export class PageSocket {
  readyState = 0;
  onopen: ((e: unknown) => void) | null = null;
  onmessage: ((e: { data: string }) => void) | null = null;
  onclose: ((e: { code: number; reason: string }) => void) | null = null;
  onerror: ((e: unknown) => void) | null = null;
  private readonly hub = new Map<string, (...a: unknown[]) => void>();

  constructor(_url: string, protocols: string | string[] = []) {
    const app = this;
    const far = {
      OPEN: 1,
      get readyState() {
        return app.readyState;
      },
      on: (type: string, fn: (...a: unknown[]) => void) => void this.hub.set(type, fn),
      send: (data: string) => queueMicrotask(() => this.readyState === 1 && this.onmessage?.({ data })),
      close: (code = 1005, reason = "") => this.end(code, reason),
      terminate: () => this.end(1006, ""),
      write: () => true,
      destroy: () => this.end(1006, ""),
    };
    queueMicrotask(() => {
      if (this.readyState !== 0) return;
      viewers.upgrade({ headers: headersOf({ "sec-websocket-protocol": [protocols].flat().join(",") }) } as never, far as never, null as never);
      if (this.hub.size === 0) return; // refused, and closed
      this.readyState = 1;
      this.onopen?.({});
    });
  }

  private end(code: number, reason: string): void {
    if (this.readyState === 3) return;
    this.readyState = 3;
    this.hub.get("close")?.();
    queueMicrotask(() => this.onclose?.({ code, reason }));
  }

  send(data: string): void {
    queueMicrotask(() => this.readyState === 1 && this.hub.get("message")?.(data, false));
  }

  close(code = 1000, reason = ""): void {
    this.end(code, reason);
  }
}
