// The chaos-network rig: one harness stack whose laptop and runner reach the router through TCP fault proxies, plus a
// proxy for the phone, and the waits the network scenarios share.
import { Agent, request as httpsRequest } from "node:https";
import { afterAll } from "vitest";
import { DEFAULTS } from "../../../contracts/ts/src/index.ts";
import type { Binaries } from "../../src/binaries.ts";
import { requestJson } from "../../src/http.ts";
import type { HarnessEnv } from "../../src/paths.ts";
import { SESSION_COOKIE, type CanonicalEvent, type Phone, type SessionSummary } from "../../src/phone.ts";
import { startStack, type Stack, type StackOptions } from "../../src/stack.ts";
import { useStack } from "../../src/use-stack.ts";
import { Viewer } from "../../src/viewer.ts";
import { waitFor } from "../../src/wait.ts";
import { FaultProxy, startProxy } from "./proxy.ts";
import { recoverAfterFailure } from "./recover.ts";

/** Port slots of the proxies (offsets from the base; a stack uses 0-29). */
export const PROXY_SLOTS = { laptop: 30, runner: 31, phone: 32 } as const;

export interface NetworkRig {
  stack: Stack;
  /** Between the laptop daemon (config.json routerUrl) and the router. */
  laptopProxy: FaultProxy;
  /** Between the runner (LUNAFOLD_ROUTER_URL) and the router. */
  runnerProxy: FaultProxy;
  /** Between the phone (viewer sockets, HTTP) and the router, for the clients a test opens through it. */
  phoneProxy: FaultProxy;
}

/** One rig per describe block (without `binaries` a hub alone, with nobody on a list): proxies first (the devices dial them from the start), torn down after the stack. */
export function useNetworkRig(env: HarnessEnv, binaries: Binaries | null, more: Partial<StackOptions> = {}): () => NetworkRig {
  let proxies: { laptop: FaultProxy; runner: FaultProxy; phone: FaultProxy } | null = null;
  // Registered before useStack's hooks: after-hooks run in reverse, so the proxies close after the stack stopped.
  afterAll(async () => {
    if (proxies === null) return;
    for (const p of [proxies.laptop, proxies.runner, proxies.phone]) await p.close();
  });
  const stack = useStack(async () => {
    const routerPort = env.portBase;
    const mk = (slot: number) => startProxy({ port: env.portBase + slot, targetPort: routerPort });
    proxies = { laptop: await mk(PROXY_SLOTS.laptop), runner: await mk(PROXY_SLOTS.runner), phone: await mk(PROXY_SLOTS.phone) };
    return startStack({ ...more, env, binaries, laptopRouterUrl: proxies.laptop.httpsUrl(), runnerRouterUrl: proxies.runner.httpsUrl() });
  });
  recoverAfterFailure(stack, { proxies: () => (proxies === null ? [] : [proxies.laptop, proxies.runner, proxies.phone]) });
  return () => {
    const s = stack();
    if (proxies === null) throw new Error("the proxies did not start");
    return { stack: s, laptopProxy: proxies.laptop, runnerProxy: proxies.runner, phoneProxy: proxies.phone };
  };
}

/** A viewer socket of the phone's web session that goes through `proxy`; torn down with the stack. */
export async function viewerVia(s: Stack, proxy: FaultProxy, topics: string[] = ["sessions", "status"]): Promise<Viewer> {
  const cookie = s.phone.sessionCookie;
  if (cookie === null) throw new Error("the phone has no web session");
  const v = new Viewer(proxy.httpsUrl(), s.router.origin, cookie, s.certs.caPem);
  s.viewers.push(v);
  await v.connect();
  if (topics.length > 0) await v.subscribe(topics);
  return v;
}

export async function waitSession(phone: Phone, sessionId: string, what: string, pred: (s: SessionSummary & Record<string, unknown>) => boolean, timeoutMs = 60_000): Promise<SessionSummary & Record<string, unknown>> {
  return waitFor(
    what,
    async (seen) => {
      const ss = await phone.session(sessionId);
      seen.value = { state: ss.state, where: ss.where, runner: ss.runnerDeviceId, last: ss.lastHolderDeviceId, epoch: ss.epoch, paused: ss.pausedReason, error: ss.errorReason, queue: ss.queueLength };
      return pred(ss) ? ss : undefined;
    },
    { timeoutMs, intervalMs: 200 },
  );
}

/** Creates a session from the phone and waits until its first turn ran and it is idle on `deviceId`. */
export async function createSessionOn(phone: Phone, spaceId: string, prompt: string, deviceId: string): Promise<string> {
  const req = await phone.createSession(spaceId, prompt, "", undefined, deviceId);
  const id = await waitFor(
    "the session request is created",
    async (seen) => {
      const r = await phone.sessionRequest(req.requestId);
      seen.value = r;
      if (r.state === "failed" || r.state === "cancelled") throw new Error(`session request ${r.state}: ${JSON.stringify(r.error)}`);
      return r.state === "created" && r.sessionId !== null ? r.sessionId : undefined;
    },
    { timeoutMs: 60_000 },
  );
  await waitSession(phone, id, "the first turn ran", (ss) => ss.state === "idle" && ss.lastHolderDeviceId === deviceId);
  return id;
}

/** The `turn.started` of a viewer prompt (by its promptId), once the router has it. */
export async function waitTurnStarted(phone: Phone, sessionId: string, promptId: string, timeoutMs = 30_000): Promise<CanonicalEvent> {
  return waitFor(
    `turn.started for prompt ${promptId}`,
    async () => (await phone.allEvents(sessionId)).find((e) => e.type === "turn.started" && e.data.promptId === promptId),
    { timeoutMs, intervalMs: 200 },
  );
}

/** offlineAfterMs (config.md §9): a client closes a socket that brought nothing for this long (stream.md §3). */
export const OFFLINE_AFTER_MS = DEFAULTS.offlineAfterMs;

/** The highest seq up to which this viewer has every event of the session: its cursor for `session.subscribe`. */
export function lastContiguousSeq(v: Viewer, sessionId: string): number {
  const seqs = new Set(v.sessionEvents(sessionId).map((e) => e.seq as number));
  let n = 0;
  while (seqs.has(n + 1)) n++;
  return n;
}

/** POST /v1/sessions/{id}/prompt as the page sends it, through `proxy`, with the given idempotency key. */
export async function promptVia(s: Stack, proxy: FaultProxy, sessionId: string, key: string, text: string): Promise<{ prompt: { promptId: string }; position: number }> {
  const cookie = s.phone.sessionCookie;
  if (cookie === null) throw new Error("the phone has no web session");
  const res = await requestJson<{ prompt: { promptId: string }; position: number }>(`${proxy.httpsUrl()}/v1/sessions/${encodeURIComponent(sessionId)}/prompt`, {
    method: "POST",
    body: { idempotencyKey: key, content: [{ type: "text", text }] },
    headers: { origin: s.router.origin, cookie: `${SESSION_COOKIE}=${cookie}`, "lunafold-request": "1", "user-agent": s.phone.userAgent },
    timeoutMs: 60_000,
  });
  return res.body;
}

/**
 * The page's requests through `proxy` on one kept-alive connection. TLS needs both directions, so an answer can only be
 * held on a connection that is already up: a first request opens it, the next ones reuse it.
 */
export class KeptConnection {
  private readonly agent = new Agent({ keepAlive: true, maxSockets: 1 });

  constructor(
    private readonly s: Stack,
    private readonly proxy: FaultProxy,
  ) {}

  send<T>(method: string, path: string, body?: unknown): Promise<{ status: number; body: T }> {
    const cookie = this.s.phone.sessionCookie;
    if (cookie === null) return Promise.reject(new Error("the phone has no web session"));
    const data = body === undefined ? undefined : JSON.stringify(body);
    const headers: Record<string, string> = { accept: "application/json", origin: this.s.router.origin, cookie: `${SESSION_COOKIE}=${cookie}`, "lunafold-request": "1", "user-agent": this.s.phone.userAgent };
    if (data !== undefined) {
      headers["content-type"] = "application/json";
      headers["content-length"] = String(Buffer.byteLength(data));
    }
    return new Promise((resolve, reject) => {
      const req = httpsRequest(new URL(path, this.proxy.httpsUrl()), { method, agent: this.agent, headers }, (res) => {
        const chunks: Buffer[] = [];
        res.on("data", (c: Buffer) => chunks.push(c));
        res.on("error", reject);
        res.on("end", () => {
          const text = Buffer.concat(chunks).toString("utf8");
          try {
            resolve({ status: res.statusCode ?? 0, body: (text === "" ? null : JSON.parse(text)) as T });
          } catch (err) {
            reject(err instanceof Error ? err : new Error(String(err)));
          }
        });
      });
      req.on("error", reject);
      req.end(data);
    });
  }

  close(): void {
    this.agent.destroy();
  }
}

/** The `turn.ended` of a turn, once the router has it. */
export async function waitTurnEnded(phone: Phone, sessionId: string, turnId: string, timeoutMs = 60_000): Promise<CanonicalEvent> {
  return waitFor(
    `turn.ended for ${turnId}`,
    async () => (await phone.allEvents(sessionId)).find((e) => e.type === "turn.ended" && e.data.turnId === turnId),
    { timeoutMs, intervalMs: 250 },
  );
}
